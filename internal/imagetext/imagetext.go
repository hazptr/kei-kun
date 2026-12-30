// Package imagetext reads the text in members' images and the start of their log files (ADR 0028 §3): as
// a step of the message chain it asks the features whether they want a message's files, downloads them
// from Discord, has an image read by the reader, a container of its own (ocr/) on a Unix socket, and hands
// them the text, one after the other until one answers. A shared service, registered as a module for its
// step, its jobs and its health; it knows no feature, has no settings, and keeps neither a file nor its
// text.
package imagetext

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cdnfetch"
	"github.com/hazptr/kei-kun/internal/core"
)

// Name is the service's module name.
const Name = "imagetext"

// The service's bounds (ADR 0028 §3).
const (
	maxQueued      = 20               // messages waiting
	authorEvery    = 15 * time.Second // one message per author in this time
	maxAuthors     = 1000             // authors remembered for it
	startWithin    = 30 * time.Second // of being posted, or the files are skipped
	answerWithin   = 60 * time.Second // of being posted, or the result is thrown away
	downloadBudget = 10 * time.Second
	readBudget     = 25 * time.Second
	turnWait       = 10 * time.Second // Read's wait for the reader
	checkEvery     = time.Minute
	checkBudget    = 5 * time.Second
)

var (
	// ErrNotRunning is a reader that isn't there or can't run on this CPU (State).
	ErrNotRunning = errors.New("image reader not running")
	// ErrBusy is a reader that stayed busy with other images.
	ErrBusy = errors.New("image reader busy")
	// ErrRefused is an image the reader doesn't take: too large, not a PNG, JPEG or WebP it reads,
	// damaged, or made to take long.
	ErrRefused = errors.New("image refused")
	// ErrLate is a file that was too old before it was read, or by the time it was.
	ErrLate = errors.New("file too old")

	errNotText = errors.New("not UTF-8 text")
)

// Source is the kind of file a text was read in.
type Source int

const (
	// FromImage is an image, read by the reader.
	FromImage Source = iota + 1
	// FromLog is a text file, read as it is.
	FromLog
)

// String names the source for logs; "" for none.
func (s Source) String() string {
	switch s {
	case FromImage:
		return "image"
	case FromLog:
		return "log"
	default:
		return ""
	}
}

// Taker may want the text in a message's files.
type Taker interface {
	// TakeText returns what it wants of msg's files. It runs in the message chain: it reads memory only.
	TakeText(msg *core.Message) Take
}

// Take is what a feature wants of a message's files; the zero Take is nothing.
type Take struct {
	Log, Image bool
	// Read is called with each file's text that was wanted, the log's first, and reports whether it
	// answered; then no later taker is asked and no other file is read. It runs on the service's worker,
	// which reads nothing else meanwhile: it may read the database under db.Bound, and waits for nothing
	// else.
	Read func(ctx context.Context, from Source, text Text) (answered bool)
}

// Line is one line of text and how sure the reader is of it, 0 to 1; 1 in a log.
type Line struct {
	Text       string  `json:"text"`
	Confidence float64 `json:"confidence"`
}

// Text is what a file says, its lines in reading order.
type Text struct {
	Lines []Line `json:"lines"`
}

// reader is the reader's HTTP API (client).
type reader interface {
	Read(ctx context.Context, img []byte) (Text, error)
	Check(ctx context.Context) (State, string, error)
}

// fetcher downloads files (cdnfetch.Fetcher).
type fetcher interface {
	FetchPrefix(ctx context.Context, rawURL string, n int64) ([]byte, error)
	Fetch(ctx context.Context, rawURL string, maxSize int64) ([]byte, error)
}

// Deps are what the service uses.
type Deps struct {
	Socket  string // the reader's Unix socket; "": the reader is never running
	Version string // the bot's, for the download's User-Agent
	Now     func() time.Time
	Log     *slog.Logger
}

// Service is the image reader's client and queue. Create it with New; it is safe for concurrent
// use.
type Service struct {
	reader reader // nil without a socket
	fetch  fetcher
	now    func() time.Time
	log    *slog.Logger
	queue  chan job
	turn   chan struct{} // holds one token while the reader reads
	takers []Taker       // in the order they are asked; set before the host starts

	mu      sync.Mutex
	state   State
	version string                     // the reader's, while it runs
	authors map[snowflake.ID]time.Time // when a file of theirs was last taken, at most maxAuthors
	stats   stats
}

// job is a message's files waiting and who gets their text, in order.
type job struct {
	author snowflake.ID
	posted time.Time
	// log and image are the URLs of the files to read; "" for none.
	log, image string
	// several: the message has more images that could be read; counted in the health.
	several bool
	takes   []Take
}

var (
	_ core.Trigger  = (*Service)(nil)
	_ core.Worker   = (*Service)(nil)
	_ core.Reporter = (*Service)(nil)
)

// New returns the service. Its reader counts as not running until the first check.
func New(d Deps) *Service {
	s := &Service{
		fetch: cdnfetch.New(cdnfetch.NewClient(), d.Version, cdnfetch.Options{Timeout: downloadBudget}),
		now:   d.Now, log: d.Log.With(slog.String("module", Name)),
		queue: make(chan job, maxQueued), turn: make(chan struct{}, 1), authors: make(map[snowflake.ID]time.Time),
	}
	if d.Socket != "" {
		s.reader = newClient(d.Socket)
	}
	return s
}

// SetTakers sets who may want a file's text, in the order they get it: the first that answers is
// the last asked. Called once, before the host starts the service.
func (s *Service) SetTakers(takers ...Taker) { s.takers = takers }

// Name implements core.Module.
func (*Service) Name() string { return Name }

// Jobs implements core.Worker: the one worker, and with a socket the reader's check once a minute.
func (s *Service) Jobs() []core.Job {
	jobs := []core.Job{{Name: "read", Run: s.work}}
	if s.reader != nil {
		jobs = append(jobs, core.Every("check", func() time.Duration { return checkEvery }, s.check))
	}
	return jobs
}

// OnMessage implements core.Trigger: it queues the files of a message no step before claimed, or only the
// text of, once for all the takers that want them, and always passes. An image counts only while the reader
// runs. Without a file it asks no taker.
func (s *Service) OnMessage(_ context.Context, msg *core.Message) (core.Verdict, error) {
	if msg.ClaimedWhole() {
		return core.Pass, nil
	}
	j := fromMessage(&msg.Event.Message)
	if s.State() != StateRunning {
		j.image = ""
	}
	if j.log == "" && j.image == "" {
		return core.Pass, nil
	}
	var log, image bool // wanted
	for _, t := range s.takers {
		take := t.TakeText(msg)
		take.Log, take.Image = take.Log && j.log != "", take.Image && j.image != ""
		if take.Log || take.Image {
			j.takes = append(j.takes, take)
		}
		log, image = log || take.Log, image || take.Image
	}
	if !log {
		j.log = ""
	}
	if !image {
		j.image = ""
	}
	if len(j.takes) > 0 {
		s.submit(&j)
	}
	return core.Pass, nil
}

// submit queues j and never blocks; false when it wasn't taken: its author had one taken in the last
// 15 s, or the queue is full.
func (s *Service) submit(j *job) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if now.Sub(s.authors[j.author]) < authorEvery {
		return false
	}
	if !s.authorRoomLocked(now) {
		s.stats.full++
		return false
	}
	select {
	case s.queue <- *j:
	default:
		s.stats.full++
		return false
	}
	s.authors[j.author] = now
	if j.image != "" && j.several {
		s.stats.several++
	}
	return true
}

// authorRoomLocked reports whether another author can be remembered, forgetting the expired ones
// when there is no room.
func (s *Service) authorRoomLocked(now time.Time) bool {
	if len(s.authors) < maxAuthors {
		return true
	}
	for id, at := range s.authors {
		if now.Sub(at) >= authorEvery {
			delete(s.authors, id)
		}
	}
	return len(s.authors) < maxAuthors
}

// work reads the queued files one message after the other until ctx ends; what still waits then is
// dropped.
func (s *Service) work(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case j := <-s.queue:
			s.handle(ctx, &j)
		}
	}
}

// handle reads j's files within its age limits, the log first, and hands each one's text to who wanted
// it. The image is read only when nobody answered the log, or it couldn't be read.
func (s *Service) handle(ctx context.Context, j *job) {
	age := max(0, s.now().Sub(j.posted)) // Discord's clock may be ahead
	if age > startWithin {
		from := FromLog
		if j.image != "" {
			from = FromImage
		}
		s.finish(ctx, j, from, Text{}, 0, ErrLate)
		return
	}
	jctx, cancel := context.WithTimeoutCause(ctx, answerWithin-age, ErrLate)
	defer cancel()
	if j.log != "" {
		text, err := s.readLog(jctx, j.log)
		if s.finish(ctx, j, FromLog, text, 0, ended(jctx, err)) {
			return
		}
	}
	if j.image != "" {
		text, took, err := s.readImage(jctx, j.image)
		s.finish(ctx, j, FromImage, text, took, ended(jctx, err))
	}
}

// finish hands the text of one of j's files to who wanted it, in order until one answers. One that failed,
// which is counted and logged, or that ctx's end cut off, reaches nobody. It reports whether j is over:
// answered, too old, or ctx has ended.
func (s *Service) finish(ctx context.Context, j *job, from Source, text Text, took time.Duration, err error) (over bool) {
	if ctx.Err() != nil {
		return true
	}
	s.mu.Lock()
	s.stats.add(from, took, err)
	s.mu.Unlock()
	attrs := []slog.Attr{slog.String("source", from.String()), slog.Uint64("user", uint64(j.author))}
	switch {
	case err == nil:
		s.log.LogAttrs(ctx, slog.LevelDebug, "file read", append(attrs, slog.Int64("ms", took.Milliseconds()), slog.Int("lines", len(text.Lines)))...)
	case errors.Is(err, ErrLate):
		s.log.LogAttrs(ctx, slog.LevelInfo, "file skipped, too old", attrs...)
		return true
	default:
		level := slog.LevelWarn
		if errors.Is(err, errNotText) { // the member's file, not a fault
			level = slog.LevelDebug
		}
		s.log.LogAttrs(ctx, level, "file not read", append(attrs, slog.Any("err", err))...)
		return false
	}
	for _, t := range j.takes {
		if (from == FromLog && t.Log || from == FromImage && t.Image) && t.Read(ctx, from, text) {
			return true
		}
	}
	return false
}

// readLog downloads the start of the text file at url and takes its text. It never takes the reader's turn.
func (s *Service) readLog(ctx context.Context, url string) (Text, error) {
	file, err := s.fetch.FetchPrefix(ctx, url, maxLogBytes)
	if err != nil {
		return Text{}, fmt.Errorf("download log: %w", err)
	}
	text, ok := ParseLog(file)
	if !ok {
		return Text{}, errNotText
	}
	return text, nil
}

// readImage downloads the image at url and has it read; took is the reader's time.
func (s *Service) readImage(ctx context.Context, url string) (text Text, took time.Duration, err error) {
	file, err := s.fetch.Fetch(ctx, url, MaxBytes)
	if err != nil {
		return Text{}, 0, fmt.Errorf("download image: %w", err)
	}
	select {
	case s.turn <- struct{}{}:
	case <-ctx.Done():
		return Text{}, 0, fmt.Errorf("wait for image reader: %w", context.Cause(ctx))
	}
	defer func() { <-s.turn }()
	start := s.now()
	text, err = s.read(ctx, file)
	return text, s.now().Sub(start), err
}

// ended is err, or ErrLate once ctx, a message's, ran out: a result is as late as a failure.
func ended(ctx context.Context, err error) error {
	if errors.Is(context.Cause(ctx), ErrLate) {
		return ErrLate
	}
	return err
}

// Read reads img now, for a request a person waits on: it waits up to 10 s for the reader, then
// ErrBusy. The error matches ErrNotRunning, ErrBusy or ErrRefused, or is the reader's failure.
func (s *Service) Read(ctx context.Context, img []byte) (Text, error) {
	if s.State() != StateRunning {
		return Text{}, ErrNotRunning
	}
	t := time.NewTimer(turnWait)
	defer t.Stop()
	select {
	case s.turn <- struct{}{}:
	case <-t.C:
		return Text{}, ErrBusy
	case <-ctx.Done():
		return Text{}, fmt.Errorf("wait for image reader: %w", context.Cause(ctx))
	}
	defer func() { <-s.turn }()
	return s.read(ctx, img)
}

// read asks the reader; its turn is the caller's.
func (s *Service) read(ctx context.Context, img []byte) (Text, error) {
	ctx, cancel := context.WithTimeout(ctx, readBudget)
	defer cancel()
	text, err := s.reader.Read(ctx, img)
	if err != nil {
		return Text{}, fmt.Errorf("read image: %w", err)
	}
	return text, nil
}
