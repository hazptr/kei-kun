// Package imagetext reads the text in members' images (ADR 0028 §3): as a step of the message chain it
// asks the features whether they want a message's image, downloads it from Discord, asks the reader, a
// container of its own (ocr/) on a Unix socket, and hands them the text, one after the other until one
// answers. A shared service, registered as a module for its step, its jobs and its health; it knows no
// feature, has no settings, and keeps neither an image nor its text.
package imagetext

import (
	"bytes"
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
	maxQueued      = 20               // images waiting
	authorEvery    = 15 * time.Second // one image per author in this time
	maxAuthors     = 1000             // authors remembered for it
	startWithin    = 30 * time.Second // of being posted, or the image is skipped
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
	// ErrLate is an image that was too old before it was read, or by the time it was.
	ErrLate = errors.New("image too old")
)

// Taker may want the text in a message's image.
type Taker interface {
	// TakeImage returns what to call with the text, nil when msg's image isn't wanted. That reports
	// whether it answered; then no later taker is asked. TakeImage runs in the message chain: it reads
	// memory only. What it returns runs on the service's worker, which reads no other image meanwhile:
	// it may read the database under db.Bound, and waits for nothing else.
	TakeImage(msg *core.Message) func(ctx context.Context, text Text) (answered bool)
}

// image is a message's image to read (fromMessage).
type image struct {
	url    string
	author snowflake.ID
	posted time.Time
	// several: its message has more images that could be read; counted in the health.
	several bool
}

// Line is one line of text and how sure the reader is of it, 0 to 1.
type Line struct {
	Text       string  `json:"text"`
	Confidence float64 `json:"confidence"`
}

// Text is what an image says, its lines in reading order.
type Text struct {
	Lines []Line `json:"lines"`
}

// reader is the reader's HTTP API (client).
type reader interface {
	Read(ctx context.Context, img []byte) (Text, error)
	Check(ctx context.Context) (State, string, error)
}

// fetcher downloads an image (cdnfetch.Fetcher).
type fetcher interface {
	Fetch(ctx context.Context, rawURL string, maxSize int64, dst cdnfetch.Sink) error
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
	authors map[snowflake.ID]time.Time // when an image of theirs was last taken, at most maxAuthors
	stats   stats
}

// job is an image waiting and who gets its text, in order.
type job struct {
	img   image
	takes []func(context.Context, Text) bool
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

// SetTakers sets who may want an image's text, in the order they get it: the first that answers is
// the last asked. Called once, before the host starts the service.
func (s *Service) SetTakers(takers ...Taker) { s.takers = takers }

// Name implements core.Module.
func (*Service) Name() string { return Name }

// Jobs implements core.Worker: the one worker, and the reader's check once a minute; none without
// a socket.
func (s *Service) Jobs() []core.Job {
	if s.reader == nil {
		return nil
	}
	return []core.Job{
		core.Every("check", func() time.Duration { return checkEvery }, s.check),
		{Name: "read", Run: s.work},
	}
}

// OnMessage implements core.Trigger: it queues the image of a message no step before answered, once
// for all the takers that want it, and always passes. Without a running reader or an image it asks no
// taker.
func (s *Service) OnMessage(_ context.Context, msg *core.Message) (core.Verdict, error) {
	if msg.Claimed != "" || s.State() != StateRunning {
		return core.Pass, nil
	}
	img, ok := fromMessage(&msg.Event.Message)
	if !ok {
		return core.Pass, nil
	}
	var takes []func(context.Context, Text) bool
	for _, t := range s.takers {
		if take := t.TakeImage(msg); take != nil {
			takes = append(takes, take)
		}
	}
	if len(takes) > 0 {
		s.submit(&job{img: img, takes: takes})
	}
	return core.Pass, nil
}

// submit queues j and never blocks; false when it wasn't taken: the reader isn't running, its
// author had one taken in the last 15 s, or the queue is full.
func (s *Service) submit(j *job) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.state != StateRunning || now.Sub(s.authors[j.img.author]) < authorEvery {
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
	s.authors[j.img.author] = now
	if j.img.several {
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

// work reads the queued images one after the other until ctx ends; what still waits then is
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

// handle reads one image and hands its text to who wanted it, in order until one answers; none when it
// failed, which is counted and logged, or ctx has ended.
func (s *Service) handle(ctx context.Context, j *job) {
	text, took, err := s.process(ctx, &j.img)
	if ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	s.stats.add(took, err)
	s.mu.Unlock()
	user := slog.Uint64("user", uint64(j.img.author))
	switch {
	case err == nil:
		s.log.DebugContext(ctx, "image read", user, slog.Int64("ms", took.Milliseconds()), slog.Int("lines", len(text.Lines)))
	case errors.Is(err, ErrLate):
		s.log.InfoContext(ctx, "image skipped, too old", user)
		return
	default:
		s.log.WarnContext(ctx, "image not read", user, slog.Any("err", err))
		return
	}
	for _, take := range j.takes {
		if take(ctx, text) {
			return
		}
	}
}

// process downloads img and reads it, within its age limits; took is the reader's time.
func (s *Service) process(ctx context.Context, img *image) (text Text, took time.Duration, err error) {
	age := max(0, s.now().Sub(img.posted)) // Discord's clock may be ahead
	if age > startWithin {
		return Text{}, 0, ErrLate
	}
	ctx, cancel := context.WithTimeoutCause(ctx, answerWithin-age, ErrLate)
	defer cancel()
	var file buffer
	if err = s.fetch.Fetch(ctx, img.url, MaxBytes, &file); err != nil {
		return Text{}, 0, ended(ctx, fmt.Errorf("download image: %w", err))
	}
	select {
	case s.turn <- struct{}{}:
	case <-ctx.Done():
		return Text{}, 0, ended(ctx, context.Cause(ctx))
	}
	defer func() { <-s.turn }()
	start := s.now()
	text, err = s.read(ctx, file.Bytes())
	took = s.now().Sub(start)
	err = ended(ctx, err)
	if err != nil {
		return Text{}, took, err
	}
	return text, took, nil
}

// ended is err, or ErrLate once ctx, an image's, ran out: a result is as late as a failure.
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

// buffer is a download in memory.
type buffer struct{ bytes.Buffer }

// Reset implements cdnfetch.Sink.
func (b *buffer) Reset() error {
	b.Buffer.Reset()
	return nil
}
