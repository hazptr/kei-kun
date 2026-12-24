package modlog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"syscall"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cdnfetch"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
)

// Attachment copies (ADR 0013 §16): onCreate queues a logged message's files, workers download them
// into the AttachmentStore, and a copy is kept while the message cache or the message log lists its
// file. Everything here but enqueue runs in the module's jobs, never on the gateway path.

const (
	// copyWorkers is how many files download at once.
	copyWorkers = 3
	// copyQueueMax is how many files wait at most; one more is dropped and counted.
	copyQueueMax = 2000
	// diskFloor stays free on the volume whatever the budget: under it downloads wait.
	diskFloor = 2 << 30
	// roomCheckEvery is how often a worker looks for room on a full disk.
	roomCheckEvery = 30 * time.Second
	// requeueSpan is how far back a start looks for files of cached messages without a row.
	requeueSpan = time.Hour
	// dropNoticeFor is how long a dropped file keeps the health row Degraded, and how often the
	// drops are logged.
	dropNoticeFor = 10 * time.Minute
	// evictPage is how many files one eviction query names.
	evictPage = 200
)

// CopyConfig is what the attachment copies run on besides the settings.
type CopyConfig struct {
	// Dir is MODLOG_ATTACHMENT_DIR; "" is no copies.
	Dir string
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
}

// copyJob is one file to copy.
type copyJob struct {
	meta      CopyMeta
	channelID snowflake.ID
	url       string // Discord's, checked by the fetcher
	size      int64  // Discord's; the download is capped whatever it says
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
			channelID: m.ChannelID, url: a.URL, size: int64(a.Size),
		})
	}
	return out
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

	jobs   chan copyJob
	rate   byteRate
	quota  *authorQuota
	free   func() (int64, error)                            // bytes free on the volume
	wait   func(ctx context.Context, d time.Duration) error // tests replace it so they don't wait
	opened *AttachmentStore                                 // the open job's own
	// ready is closed once the store is swept or refused; until then store is nil.
	ready chan struct{}

	evicting sync.Mutex // held by the one eviction pass running

	mu       sync.Mutex
	store    *AttachmentStore
	refused  error // why there is no store
	sweepErr error // why the last sweep failed; the host runs the job again
	dropped  int64
	failed   int64
	dropLast time.Time
	dropLog  time.Time
}

func newCopier(s *Module, cfg CopyConfig) *copier {
	return &copier{
		cfg: cfg, settings: s.settings, db: s.db, self: s.self, now: s.now, started: s.now(), log: s.log, batch: purgeBatch,
		recorded: func(id snowflake.ID) bool { return s.scope(id).record },
		jobs:     make(chan copyJob, copyQueueMax), quota: newAuthorQuota(quotaAuthors),
		free: func() (int64, error) { return diskFree(cfg.Dir) }, wait: waitFor, ready: make(chan struct{}),
	}
}

// diskFree is how many bytes the bot may still write on dir's volume.
func diskFree(dir string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, fmt.Errorf("read free disk space: %w", err)
	}
	return int64(st.Bavail) * st.Bsize, nil //nolint:gosec // a disk's blocks fit an int64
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

// on reports whether new files are copied: switched on, with a directory and a dashboard to show them.
func (c *copier) on() bool {
	return c.cfg.Dir != "" && c.cfg.Dashboard != "" && c.settings.Current().AttachmentCopies
}

// state is the store, nil while it is being swept or without one, and why there is none.
func (c *copier) state() (*AttachmentStore, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.store, c.refused
}

// enqueue queues m's files. It never blocks, so onCreate may call it: with the queue full a file is
// dropped and counted.
func (c *copier) enqueue(ctx context.Context, m *CachedMessage) {
	if len(m.Attachments) == 0 || !c.on() {
		return
	}
	if _, refused := c.state(); refused != nil {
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

// coreJobs are the copies' jobs: one that opens and sweeps the store, and the workers, which wait
// for it. None without a directory.
func (c *copier) coreJobs() []core.Job {
	if c.cfg.Dir == "" {
		return nil
	}
	jobs := []core.Job{{Name: "copies", Run: c.open}}
	for i := range copyWorkers {
		jobs = append(jobs, core.Job{Name: fmt.Sprintf("copy-%d", i+1), Run: c.work})
	}
	return jobs
}

// open opens the store, sweeps it, drops what ran out while the bot was off and queues the files of
// the last hour that have no row; then the workers start. A directory it can't use is final until
// the next start. A failed statement ends the job with it, and the host runs it again.
func (c *copier) open(ctx context.Context) error {
	if c.opened == nil {
		s, err := OpenAttachmentStore(c.cfg.Dir, c.db)
		if err != nil {
			c.log.ErrorContext(ctx, "attachment copies off", slog.Any("err", err))
			c.mu.Lock()
			c.refused = err
			c.mu.Unlock()
			close(c.ready)
			return nil
		}
		c.opened = s
	}
	res, err := c.opened.sweep(ctx, c.log)
	c.mu.Lock()
	c.sweepErr = err
	c.mu.Unlock()
	if err != nil {
		return err
	}
	files, bytes := c.opened.Totals()
	c.log.InfoContext(ctx, "attachment copies ready", slog.Int64("files", files), slog.Int64("bytes", bytes),
		slog.Int("deleted", res.deleted), slog.Int("missing", res.missing), slog.Int("foreign", res.foreign), slog.Int("stuck", res.stuck))
	c.mu.Lock()
	c.store = c.opened
	c.mu.Unlock()
	close(c.ready)
	c.expire(ctx)
	if !c.on() {
		return nil
	}
	if err := c.requeue(ctx); err != nil {
		// The next start would look again; new files don't wait for these.
		c.log.ErrorContext(ctx, "queue the files of cached messages", slog.Any("err", err))
	}
	return nil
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
	select {
	case <-ctx.Done():
		return nil
	case <-c.ready:
	}
	store, _ := c.state()
	if store == nil {
		return nil
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case j := <-c.jobs:
			c.copy(ctx, store, j)
		}
	}
}

// wanted reports whether j is still to be copied, as the settings are now.
func (c *copier) wanted(j copyJob) bool { return c.on() && c.recorded(j.channelID) }

// copy copies one file and records what became of it. A failure is logged and counted; one that
// comes from ctx ending leaves no row, so the next start tries again.
func (c *copier) copy(ctx context.Context, store *AttachmentStore, j copyJob) {
	err := c.copyFile(ctx, store, j)
	if err == nil || errors.Is(err, ErrCopyExists) || ctx.Err() != nil {
		return
	}
	c.mu.Lock()
	c.failed++
	c.mu.Unlock()
	c.log.WarnContext(ctx, "copy attachment", slog.Uint64("attachment", uint64(j.meta.AttachmentID)), slog.Any("err", err))
}

func (c *copier) copyFile(ctx context.Context, store *AttachmentStore, j copyJob) error {
	if err := c.room(ctx); err != nil {
		return err
	}
	if !c.wanted(j) {
		return nil
	}
	maxSize := c.settings.Current().AttachmentMaxBytes()
	if j.size > maxSize {
		return store.Record(ctx, j.meta, CopyTooLarge, j.size)
	}
	if !c.quota.take(j.meta.AuthorID, j.size, c.now()) {
		return store.Record(ctx, j.meta, CopySkipped, j.size)
	}
	if d := c.rate.reserve(j.size, c.now()); d > 0 {
		if err := c.wait(ctx, d); err != nil {
			return err
		}
		if !c.wanted(j) {
			return nil
		}
	}
	return c.download(ctx, store, j, maxSize)
}

// download fetches j into the store. A failed download is recorded as one, and returned.
func (c *copier) download(ctx context.Context, store *AttachmentStore, j copyJob, maxSize int64) error {
	f, err := store.Create()
	if err != nil {
		return err
	}
	err = c.cfg.Fetch.Fetch(ctx, j.url, maxSize, f)
	if err == nil {
		if _, cerr := f.Commit(ctx, j.meta); cerr != nil {
			return cerr
		}
		return c.trim(ctx, store)
	}
	err = errors.Join(err, f.Discard())
	switch {
	case ctx.Err() != nil:
		return err
	case errors.Is(err, cdnfetch.ErrGone):
		return store.Record(ctx, j.meta, CopyGone, j.size)
	case errors.Is(err, cdnfetch.ErrTooLarge):
		return store.Record(ctx, j.meta, CopyTooLarge, -1)
	}
	return errors.Join(err, store.Record(ctx, j.meta, CopyFailed, j.size))
}

// room waits while the volume has less than diskFloor free.
func (c *copier) room(ctx context.Context) error {
	for {
		free, err := c.free()
		if err != nil || free >= diskFloor {
			return err
		}
		if err := c.wait(ctx, roomCheckEvery); err != nil {
			return err
		}
	}
}

// trim keeps the copies within the budget as it is set now.
func (c *copier) trim(ctx context.Context, store *AttachmentStore) error {
	return c.trimTo(ctx, store, c.settings.Current().AttachmentBudgetBytes())
}

// trimTo drops whole files until the copies fit 95% of budget, once they are over it: the files of
// no logged message first, the oldest first. A file that can't be deleted loses its rows, counts as
// gone and is settle's. One pass runs at a time.
func (c *copier) trimTo(ctx context.Context, store *AttachmentStore, budget int64) error {
	if store.evictableBytes() <= budget || !c.evicting.TryLock() {
		return nil
	}
	defer c.evicting.Unlock()
	low := budget - budget/20
	files := 0
	for {
		page, err := evictionOrder(ctx, c.db, evictPage)
		if err != nil {
			return err
		}
		for _, f := range page {
			if store.evictableBytes() <= low {
				break
			}
			_, err := store.evict(ctx, f.sum)
			if err != nil && !errors.Is(err, errUnlink) {
				return err
			}
			if err != nil {
				store.strand(f.sum, f.size)
			}
			files++
		}
		if store.evictableBytes() <= low || len(page) < evictPage {
			c.log.InfoContext(ctx, "attachment copies over budget, oldest dropped", slog.Int("files", files))
			return nil
		}
	}
}

// expire drops the copies nothing lists any more, finishes what failed half-way before, then trims
// to the budget as it is now. It does nothing until the store is swept. A failure is logged and the
// next run tries again.
func (c *copier) expire(ctx context.Context) {
	store, refused := c.state()
	if c.cfg.Dir != "" && store == nil && refused == nil {
		return
	}
	n, err := c.dropUnkept(ctx, store)
	if n > 0 {
		c.log.InfoContext(ctx, "purged attachment copies", slog.Int("rows", n))
	}
	if store != nil {
		serr := store.settle(ctx) // before trim, which counts their bytes
		if err == nil {
			err = c.trim(ctx, store)
		}
		err = errors.Join(err, serr)
	}
	if err != nil && ctx.Err() == nil {
		c.log.ErrorContext(ctx, "purge attachment copies", slog.Any("err", err))
	}
}

// dropUnkept walks every copy in batches and drops those neither the cache nor the log lists: the
// row, and the file with its last row. Without a store only the rows go; the sweep of the next
// start that has one deletes their files.
func (c *copier) dropUnkept(ctx context.Context, store *AttachmentStore) (int, error) {
	total := 0
	for after := int64(0); ; {
		page, err := copiesPage(ctx, c.db, after, c.batch)
		if err != nil {
			return total, err
		}
		var rows []int64
		files := map[fileHash]*droppedFile{}
		for _, h := range page {
			after = h.id
			switch {
			case h.kept:
			case h.file && store != nil:
				f := files[fileHash(h.sum)]
				if f == nil {
					f = &droppedFile{size: h.size}
					files[fileHash(h.sum)] = f
				}
				f.ids = append(f.ids, h.id)
			default:
				rows = append(rows, h.id)
			}
		}
		n, err := c.dropPage(ctx, store, rows, files)
		total += n
		if err != nil {
			return total, err
		}
		if len(page) < int(c.batch) {
			return total, nil
		}
	}
}

// droppedFile is a file the purge drops rows of.
type droppedFile struct {
	ids  []int64
	size int64
}

// dropPage drops one page's rows and files, and returns how many rows went. A file that can't be
// deleted is settle's, and doesn't keep the others.
func (c *copier) dropPage(ctx context.Context, store *AttachmentStore, rows []int64, files map[fileHash]*droppedFile) (int, error) {
	if len(rows) > 0 {
		if err := deleteCopies(ctx, c.db, rows); err != nil {
			return 0, err
		}
	}
	total := len(rows)
	for sum, f := range files {
		err := store.drop(ctx, sum, f.ids)
		if err != nil && !errors.Is(err, errUnlink) {
			return total, err
		}
		if err != nil {
			store.strand(sum, f.size)
		}
		total += len(f.ids)
	}
	return total, nil
}

// health adds the copies' figures and problems to h: the disk they use while there are any or they
// are on, and what keeps files from being copied.
func (c *copier) health(ctx context.Context, h *core.Health) {
	store, refused := c.state()
	set := c.settings.Current()
	if store != nil {
		if files, n := store.Totals(); files > 0 || c.on() {
			h.Headline(msgHealthCopies(), msgHealthCopiesUsed(core.Size(n), core.Size(set.AttachmentBudgetBytes())))
		}
	}
	if !set.AttachmentCopies {
		return
	}
	c.mu.Lock()
	dropped, failed, dropLast, sweepErr := c.dropped, c.failed, c.dropLast, c.sweepErr
	c.mu.Unlock()
	if c.on() {
		h.Queues = append(h.Queues, core.QueueHealth{
			Label: msgHealthDownloads(), Waiting: len(c.jobs), Max: copyQueueMax, Dropped: dropped, Failed: failed,
		})
	}
	p := core.Problem{State: core.StateDegraded, Subject: msgHealthCopies(), Part: Name + "." + KeyAttachmentCopies}
	switch {
	case c.cfg.Dir == "":
		p.Text = msgHealthDirUnset()
	case refused != nil:
		p.Text = refusedText(refused)
	case sweepErr != nil && !errors.Is(sweepErr, context.Canceled):
		p.Text = msgHealthSweepFailed()
	case c.cfg.Dashboard == "":
		p.Text = msgHealthNoDashboard()
	case c.lowDisk(ctx):
		p.Text = msgHealthLowDisk(core.Size(diskFloor))
	case !dropLast.IsZero() && c.now().Sub(dropLast) < dropNoticeFor:
		p.Text = msgHealthFilesDropped()
	default:
		return
	}
	h.Add(p)
}

func (c *copier) lowDisk(ctx context.Context) bool {
	free, err := c.free()
	if err != nil {
		c.log.WarnContext(ctx, "free disk space for health", slog.Any("err", err))
		return false
	}
	return free < diskFloor
}

// refusedText is a directory's refusal for the health row.
func refusedText(err error) core.Msg {
	for _, r := range []struct {
		err  error
		text core.Msg
	}{
		{ErrAttachDirMissing, msgHealthDirMissing()},
		{ErrAttachDirNotDir, msgHealthDirNotDir()},
		{ErrAttachDirForeign, msgHealthDirForeign()},
		{ErrAttachDirNotWritable, msgHealthDirNotWritable()},
	} {
		if errors.Is(err, r.err) {
			return r.text
		}
	}
	return msgHealthDirUnusable()
}
