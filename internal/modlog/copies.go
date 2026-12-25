package modlog

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/image/webp"

	"github.com/hazptr/kei-kun/internal/cdnfetch"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
)

// Attachment copies (ADR 0013 §16): onCreate queues a logged message's files, workers download them
// into attachment_files, and a copy is kept while the message cache or the message log lists its
// file. Everything here but enqueue runs in the module's jobs, never on the gateway path.

const (
	// copyWorkers is how many files download at once.
	copyWorkers = 3
	// copyQueueMax is how many files wait at most; one more is dropped and counted.
	copyQueueMax = 2000
	// diskFloor stays free on the database's disk whatever the budget: under it downloads wait. Postgres
	// stops when it can't write its log, which grows by up to 1 GB (max_wal_size) in a burst.
	diskFloor = 2 << 30
	// unreadFor is how long a database that didn't say how much is free isn't asked again: the downloads'
	// limit doesn't write more than diskFloor in that time.
	unreadFor = 10 * time.Minute
	// roomCheckEvery is how often a worker looks for room on a full disk.
	roomCheckEvery = 30 * time.Second
	// requeueSpan is how far back a start looks for files of cached messages without a row.
	requeueSpan = time.Hour
	// dropNoticeFor is how long a dropped file keeps the health row Degraded, and how often the
	// drops are logged.
	dropNoticeFor = 10 * time.Minute
	// evictPage is how many files one round of an eviction drops at most.
	evictPage = 200
)

// CopyConfig is what the attachment copies run on besides the settings.
type CopyConfig struct {
	// DB is the pool, for the transactions on the files.
	DB filesDB
	// Fetch downloads from Discord's CDN and nowhere else (cdnfetch.Fetcher).
	Fetch fetcher
	// OnSince is when the copies were last switched on: a start doesn't look for files from before.
	OnSince func(ctx context.Context) (time.Time, error)
	// Dashboard is the dashboard's origin; "" without one: nothing would show a copy, so nothing
	// is copied.
	Dashboard string
}

// fetcher downloads one file (cdnfetch.Fetcher).
type fetcher interface {
	Fetch(ctx context.Context, rawURL string, maxSize int64, dst cdnfetch.Sink) error
	FetchOnce(ctx context.Context, rawURL string, maxSize int64, dst cdnfetch.Sink) error
}

// copyJob is one file to copy.
type copyJob struct {
	meta      CopyMeta
	channelID snowflake.ID
	url       string // Discord's, checked by the fetcher
	size      int64  // Discord's; the download is capped whatever it says
	webp      string // its URL as WebP; "" for what isn't a still PNG
	width     int    // of the image
	height    int
}

// copyJobs are the files of m to copy: not those of a message it forwards.
func copyJobs(m *CachedMessage) []copyJob {
	var out []copyJob
	for i := range m.Attachments {
		a := &m.Attachments[i]
		if a.Forwarded {
			continue
		}
		out = append(out, copyJob{
			meta: CopyMeta{
				AttachmentID: a.ID, GuildID: m.GuildID, MessageID: m.MessageID, AuthorID: m.AuthorID, Filename: a.Filename,
			},
			channelID: m.ChannelID, url: a.URL, size: int64(a.Size), webp: webpURL(a), width: a.Width, height: a.Height,
		})
	}
	return out
}

// webpURL is where Discord's media proxy serves a as WebP; "" for anything but a still PNG: a JPEG hardly
// gets smaller, and an animated image would stand still.
func webpURL(a *Attachment) string {
	if a.ProxyURL == "" || a.Animated || a.ContentType != "image/png" {
		return ""
	}
	sep := "?"
	if strings.Contains(a.ProxyURL, "?") {
		sep = "&"
	}
	return a.ProxyURL + sep + "format=webp"
}

// copier runs the attachment copies of one Module.
type copier struct {
	cfg      CopyConfig
	settings core.Source[Settings]
	db       db.DBTX
	self     identity
	// recorded is the recording rule for a channel as it is now: a file waiting while its channel
	// is ignored isn't downloaded.
	recorded func(channelID snowflake.ID) bool
	now      func() time.Time
	started  time.Time
	log      *slog.Logger
	batch    int32
	posts    poster

	jobs    chan copyJob
	uploads chan upload // uploads.go
	rate    byteRate
	quota   *authorQuota
	free    func(ctx context.Context) (int64, error)         // bytes free on the database's disk
	wait    func(ctx context.Context, d time.Duration) error // tests replace it so they don't wait

	evicting sync.Mutex // held by the one eviction pass running

	mu       sync.Mutex
	low      bool      // the disk has less than diskFloor free
	unread   time.Time // when the free space couldn't be read; zero: it was
	dropped  int64
	failed   int64
	dropLast time.Time
	dropLog  time.Time
}

func newCopier(s *Module, cfg CopyConfig) *copier {
	return &copier{
		cfg: cfg, settings: s.settings, db: s.db, self: s.self, now: s.now, started: s.now(), log: s.log, batch: purgeBatch, posts: s.posts,
		recorded: func(id snowflake.ID) bool { return s.scope(id).record },
		jobs:     make(chan copyJob, copyQueueMax), uploads: make(chan upload, uploadQueueMax), quota: newAuthorQuota(quotaAuthors),
		free: func(ctx context.Context) (int64, error) { return freeDisk(ctx, cfg.DB) }, wait: waitFor,
	}
}

// waitFor waits d, or until ctx ends.
func waitFor(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("wait: %w", ctx.Err())
	case <-t.C:
		return nil
	}
}

// on reports whether new files are copied: switched on, with a dashboard to show them.
func (c *copier) on() bool {
	return c.cfg.Dashboard != "" && c.settings.Current().AttachmentCopies
}

// enqueue queues m's files. It never blocks, so onCreate may call it: with the queue full a file is
// dropped and counted.
func (c *copier) enqueue(ctx context.Context, m *CachedMessage) {
	if len(m.Attachments) == 0 || !c.on() {
		return
	}
	for _, j := range copyJobs(m) {
		c.offer(ctx, j)
	}
}

// page is the dashboard's page of one message, which shows its copies; "" without a dashboard.
func (c *copier) page(messageID snowflake.ID) string {
	if c.cfg.Dashboard == "" {
		return ""
	}
	return fmt.Sprintf("%s/m/modlog/messages?message=%d", c.cfg.Dashboard, messageID)
}

func (c *copier) offer(ctx context.Context, j copyJob) {
	select {
	case c.jobs <- j:
		return
	default:
	}
	now := c.now()
	c.mu.Lock()
	c.dropped++
	c.dropLast = now
	n, due := c.dropped, now.Sub(c.dropLog) >= dropNoticeFor
	if due {
		c.dropLog = now
	}
	c.mu.Unlock()
	if due {
		c.log.WarnContext(ctx, "attachment queue full, files not copied", slog.Int64("dropped", n))
	}
}

// coreJobs are the copies' jobs: the start's look at what is there, the uploads and the workers.
func (c *copier) coreJobs() []core.Job {
	jobs := make([]core.Job, 0, 2+copyWorkers)
	jobs = append(jobs, core.Job{Name: "copies", Run: c.start}, core.Job{Name: "uploads", Run: c.upload})
	for i := range copyWorkers {
		jobs = append(jobs, core.Job{Name: fmt.Sprintf("copy-%d", i+1), Run: c.work})
	}
	return jobs
}

// start marks the copies whose file isn't there failed and queues the files of the last hour that
// have no row. A failed statement ends the job with it, and the host runs it again.
func (c *copier) start(ctx context.Context) error {
	n, err := failMissing(ctx, c.db)
	if err != nil {
		return err
	}
	if n > 0 {
		c.log.WarnContext(ctx, "attachment copies without a file", slog.Int64("rows", n))
	}
	if !c.on() {
		return nil
	}
	return c.requeue(ctx)
}

// requeue queues the files of the last hour that have no row, but none from before the copies were
// switched on.
func (c *copier) requeue(ctx context.Context) error {
	from, err := c.cfg.OnSince(ctx)
	if err != nil {
		return err
	}
	if hour := c.started.Add(-requeueSpan); from.Before(hour) {
		from = hour
	}
	jobs, err := uncopiedFiles(ctx, c.db, from, c.started, c.self.ID(), copyQueueMax)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		c.offer(ctx, j)
	}
	return nil
}

// work copies queued files until ctx ends.
func (c *copier) work(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case j := <-c.jobs:
			c.copy(ctx, j)
		}
	}
}

// wanted reports whether j is still to be copied, as the settings are now.
func (c *copier) wanted(j copyJob) bool { return c.on() && c.recorded(j.channelID) }

// copy copies one file and records what became of it. A failure is logged and counted; one that
// comes from ctx ending leaves no row, so the next start tries again.
func (c *copier) copy(ctx context.Context, j copyJob) {
	err := c.copyFile(ctx, j)
	if err == nil || ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	c.failed++
	c.mu.Unlock()
	c.log.WarnContext(ctx, "copy attachment", slog.Uint64("attachment", uint64(j.meta.AttachmentID)), slog.Any("err", err))
}

func (c *copier) copyFile(ctx context.Context, j copyJob) error {
	if err := c.room(ctx, j); err != nil {
		return err
	}
	if !c.wanted(j) {
		return nil
	}
	maxSize := c.settings.Current().AttachmentMaxBytes()
	if j.size > maxSize {
		return insertCopy(ctx, c.db, j.meta, CopyTooLarge, j.size)
	}
	if !c.quota.take(j.meta.AuthorID, j.size, c.now()) {
		return insertCopy(ctx, c.db, j.meta, CopySkipped, j.size)
	}
	if d := c.rate.reserve(j.size, c.now()); d > 0 {
		if err := c.wait(ctx, d); err != nil {
			return err
		}
		if !c.wanted(j) {
			return nil
		}
	}
	return c.download(ctx, j, maxSize)
}

// download fetches j and stores it. A failed download is recorded as one, and returned.
func (c *copier) download(ctx context.Context, j copyJob, maxSize int64) error {
	var b cdnfetch.Buffer
	b.Grow(int(min(j.size, maxSize))) // Discord's size is the file's, so the buffer needn't grow by doubling
	if c.fetchWebP(ctx, j, &b) {
		j.meta.Filename = strings.TrimSuffix(j.meta.Filename, path.Ext(j.meta.Filename)) + ".webp"
	} else {
		b.Buffer.Reset()
		if err := c.cfg.Fetch.Fetch(ctx, j.url, maxSize, &b); err != nil {
			switch {
			case ctx.Err() != nil:
				return fmt.Errorf("download: %w", err)
			case errors.Is(err, cdnfetch.ErrGone):
				return insertCopy(ctx, c.db, j.meta, CopyGone, j.size)
			case errors.Is(err, cdnfetch.ErrTooLarge):
				return insertCopy(ctx, c.db, j.meta, CopyTooLarge, -1)
			}
			return errors.Join(err, insertCopy(ctx, c.db, j.meta, CopyFailed, j.size))
		}
	}
	if err := store(ctx, c.cfg.DB, j.meta, b.Bytes()); err != nil {
		return err
	}
	return c.trim(ctx)
}

// fetchWebP fetches a still PNG as WebP into b, and reports whether that is what to keep: not when it isn't
// smaller than the file, the picture was scaled down, or the proxy doesn't answer with a WebP.
func (c *copier) fetchWebP(ctx context.Context, j copyJob, b *cdnfetch.Buffer) bool {
	if j.webp == "" || j.size < 2 || c.cfg.Fetch.FetchOnce(ctx, j.webp, j.size-1, b) != nil {
		return false
	}
	img, err := webp.DecodeConfig(bytes.NewReader(b.Bytes()))
	return err == nil && img.Width == j.width && img.Height == j.height
}

// room waits while the database's disk has less than diskFloor free: a full one loses messages. It ends
// early once j isn't wanted any more. When the free space can't be read (askDisk) only the budget bounds the copies.
func (c *copier) room(ctx context.Context, j copyJob) error {
	for c.wanted(j) {
		low, err := c.askDisk(ctx)
		if err != nil {
			return err
		}
		if !low {
			return nil
		}
		if err := c.wait(ctx, roomCheckEvery); err != nil {
			return err
		}
	}
	return nil
}

// askDisk reports whether the database's disk is nearly full. One that doesn't say is as it was last known, and
// isn't asked again for unreadFor unless that is full: Postgres logs every refusal.
func (c *copier) askDisk(ctx context.Context) (low bool, err error) {
	c.mu.Lock()
	known := !c.low && !c.unread.IsZero() && c.now().Sub(c.unread) < unreadFor
	c.mu.Unlock()
	if known {
		return false, nil
	}
	free, err := c.free(ctx)
	if ctx.Err() != nil {
		return false, fmt.Errorf("wait for room: %w", ctx.Err())
	}
	c.mu.Lock()
	wasLow, wasUnread := c.low, !c.unread.IsZero()
	if err == nil {
		c.low, c.unread = free < diskFloor, time.Time{}
	} else {
		c.unread = c.now()
	}
	low = c.low
	c.mu.Unlock()
	if low && !wasLow {
		c.log.ErrorContext(ctx, "database disk nearly full, attachment copies paused", slog.Int64("free", free))
	}
	if err != nil && !wasUnread {
		c.log.WarnContext(ctx, "free disk space unknown, attachment copies bounded by their budget only", slog.Any("err", err))
	}
	return low, nil
}

// trim keeps the copies within the budget as it is set now.
func (c *copier) trim(ctx context.Context) error {
	return c.trimTo(ctx, c.settings.Current().AttachmentBudgetBytes())
}

// trimTo drops whole files until the copies fit 95% of budget, once they are over it: the files of
// no logged message first, the oldest first. One pass runs at a time.
func (c *copier) trimTo(ctx context.Context, budget int64) error {
	if !c.evicting.TryLock() {
		return nil
	}
	defer c.evicting.Unlock()
	low, goal := budget-budget/20, budget
	files := 0
	for {
		_, size, err := filesSize(ctx, c.db)
		if err != nil {
			return err
		}
		if size <= goal {
			break
		}
		goal = low
		sums, err := evictable(ctx, c.db, size-low, evictPage)
		if err != nil {
			return err
		}
		if len(sums) == 0 {
			break
		}
		if err := locked(ctx, c.cfg.DB, func(q db.DBTX) error { return deleteStoredCopies(ctx, q, sums) }); err != nil {
			return err
		}
		if err := dropFiles(ctx, c.cfg.DB); err != nil {
			return err
		}
		files += len(sums)
	}
	if files > 0 {
		c.log.InfoContext(ctx, "attachment copies over budget, oldest dropped", slog.Int("files", files))
	}
	return nil
}

// expire drops the copies nothing lists any more, then trims to the budget as it is now. A failure is
// logged and the next run tries again.
func (c *copier) expire(ctx context.Context) {
	n, err := c.dropUnkept(ctx)
	if n > 0 {
		c.log.InfoContext(ctx, "purged attachment copies", slog.Int("rows", n))
	}
	if err == nil {
		err = dropFiles(ctx, c.cfg.DB)
	}
	if err == nil {
		err = c.trim(ctx)
	}
	if err != nil && ctx.Err() == nil {
		c.log.ErrorContext(ctx, "purge attachment copies", slog.Any("err", err))
	}
}

// dropUnkept walks every copy in batches and deletes the rows of those neither the cache nor the log
// lists.
func (c *copier) dropUnkept(ctx context.Context) (int, error) {
	total := 0
	for after := int64(0); ; {
		n, last, unkept, err := unkeptCopies(ctx, c.db, after, c.batch)
		if err != nil {
			return total, err
		}
		if len(unkept) > 0 {
			if err := locked(ctx, c.cfg.DB, func(q db.DBTX) error { return deleteCopies(ctx, q, unkept) }); err != nil {
				return total, err
			}
		}
		total += len(unkept)
		if n < int(c.batch) {
			return total, nil
		}
		after = last
	}
}

// health adds the copies' figures and problems to h: the room they take while there are any or they
// are on, and what keeps files from being copied.
func (c *copier) health(ctx context.Context, h *core.Health) {
	set := c.settings.Current()
	files, size, err := filesSize(ctx, c.db)
	switch {
	case err != nil:
		c.log.WarnContext(ctx, "measure attachment copies for health", slog.Any("err", err))
	case files > 0 || c.on():
		h.Headline(msgHealthCopies(), msgHealthCopiesUsed(core.Size(size), core.Size(set.AttachmentBudgetBytes())))
	}
	if !set.AttachmentCopies {
		return
	}
	c.mu.Lock()
	dropped, failed, dropLast, low, unread := c.dropped, c.failed, c.dropLast, c.low, !c.unread.IsZero()
	c.mu.Unlock()
	if unread {
		h.Figure(msgHealthFreeDisk(), msgHealthUnread())
	}
	if c.on() {
		h.Queues = append(h.Queues, core.QueueHealth{
			Label: msgHealthDownloads(), Waiting: len(c.jobs), Max: copyQueueMax, Dropped: dropped, Failed: failed,
		})
	}
	p := core.Problem{State: core.StateDegraded, Subject: msgHealthCopies(), Part: Name + "." + KeyAttachmentCopies}
	switch {
	case c.cfg.Dashboard == "":
		p.Text = msgHealthNoDashboard()
	case low:
		p.Text = msgHealthLowDisk(core.Size(diskFloor))
	case !dropLast.IsZero() && c.now().Sub(dropLast) < dropNoticeFor:
		p.Text = msgHealthFilesDropped()
	default:
		return
	}
	h.Add(p)
}
