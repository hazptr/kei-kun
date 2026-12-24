package modlog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hazptr/kei-kun/internal/cdnfetch"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// fakeCDN is Discord's CDN: a body or an error by URL; any other URL is gone.
type fakeCDN struct {
	mu     sync.Mutex
	bodies map[string][]byte
	errs   map[string]error
	asked  []string
	during func(url string) // called while a file downloads
}

func (f *fakeCDN) Fetch(ctx context.Context, url string, maxSize int64, dst cdnfetch.Sink) error {
	f.mu.Lock()
	f.asked = append(f.asked, url)
	body, ok := f.bodies[url]
	err, during := f.errs[url], f.during
	f.mu.Unlock()
	if during != nil {
		during(url)
	}
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		return err
	case !ok:
		return cdnfetch.ErrGone
	case int64(len(body)) > maxSize:
		return cdnfetch.ErrTooLarge
	}
	_, err = dst.Write(body)
	return err
}

func (f *fakeCDN) requests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.asked)
}

// liveSettings are settings a test changes while the module runs.
type liveSettings struct {
	mu sync.Mutex
	s  Settings
}

func (l *liveSettings) Current() Settings {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.s
}

func (l *liveSettings) set(change func(*Settings)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	change(&l.s)
}

// copyHarness is the module with copies on, over a database, a directory and a fake CDN.
type copyHarness struct {
	*harness
	m     *Module
	c     *copier
	cdn   *fakeCDN
	set   *liveSettings
	dir   string
	clock *time.Time // the module's; moved between steps, never while one runs
}

func newCopyHarness(tb testing.TB) *copyHarness {
	tb.Helper()
	return copyHarnessOn(tb, tb.TempDir(), &fakeCDN{bodies: map[string][]byte{}, errs: map[string]error{}})
}

func copyHarnessOn(tb testing.TB, dir string, cdn *fakeCDN) *copyHarness {
	tb.Helper()
	cfg := baseConfig()
	set := &liveSettings{s: DefaultSettings()}
	set.s = cfg.Channels.in(set.s)
	set.s.IgnoredChannels, set.s.AttachmentCopies = cfg.IgnoredChannels, true
	pool := testdb.Pool(tb)
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	logs := &logRecorder{}
	log := slog.New(logs)
	posts := logpost.New(r, clock, log)
	addChannels(tb, c)
	at := clock()
	var fetch fetcher = cdn
	pages := Pages{GuildID: guildID, Read: readOn(pool), People: &fakeNamer{}, Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(tb).Printer()}}
	m := New(set, cfg.Channels.shared(), pool, posts, c.Caches, c, nativeCases(false), func() time.Time { return at },
		pages, CopyConfig{
			Dir: dir, Fetch: fetch, Dashboard: "https://bot.example",
			OnSince: func(context.Context) (time.Time, error) { return time.Time{}, nil },
		}, log)
	m.copies.free = func() (int64, error) { return 100 << 30, nil }
	m.copies.wait = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	m.pause = func(ctx context.Context) error { return ctx.Err() }
	return &copyHarness{
		harness: &harness{svc: newDispatcher(tb, cfg.GuildID, m, posts, log), rest: r, client: c, db: pool, logs: logs},
		m:       m, c: m.copies, cdn: cdn, set: set, dir: dir, clock: &at,
	}
}

// open opens and sweeps the store, as the copies' first job does.
func (h *copyHarness) open(tb testing.TB) {
	tb.Helper()
	if err := h.c.open(tb.Context()); err != nil {
		tb.Fatal(err)
	}
	if s, err := h.c.state(); s == nil {
		tb.Fatalf("no store: %v", err)
	}
	tb.Cleanup(func() { _ = h.c.opened.Close() })
}

// drain copies every file queued now, one after the other.
func (h *copyHarness) drain(tb testing.TB) {
	tb.Helper()
	for {
		select {
		case j := <-h.c.jobs:
			h.c.copy(tb.Context(), h.c.opened, j)
		default:
			return
		}
	}
}

func (h *copyHarness) purge(tb testing.TB) {
	tb.Helper()
	if err := h.m.purge(tb.Context()); err != nil {
		tb.Fatal(err)
	}
}

const cdnURL = "https://cdn.discordapp.com/attachments/1/%d/f.png?ex=1&hm=1"

// file is attachment n of a message, with body on the fake CDN.
func (h *copyHarness) file(n int, body []byte) discord.Attachment {
	url := fmt.Sprintf(cdnURL, n)
	h.cdn.mu.Lock()
	h.cdn.bodies[url] = body
	h.cdn.mu.Unlock()
	return discord.Attachment{ID: snowflake.ID(n), Filename: fmt.Sprintf("f%d.png", n), URL: url, Size: len(body)}
}

func withFiles(m discord.Message, atts ...discord.Attachment) discord.Message {
	m.Attachments = atts
	return m
}

func (h *copyHarness) deleteMessage(ch snowflake.ID, n int) {
	h.svc.OnEvent(discordtest.GuildMessageDelete(h.client, guildID, ch, messageID(n)))
}

func (h *copyHarness) edit(m discord.Message, content string, atts ...discord.Attachment) {
	at := *h.clock
	m.Content, m.EditedTimestamp, m.Attachments = content, &at, atts
	h.svc.OnEvent(discordtest.GuildMessageUpdate(h.client, m, discord.Message{}))
}

// states are the rows' states by attachment.
func (h *copyHarness) states(tb testing.TB) map[int]string {
	tb.Helper()
	rows, err := h.db.Query(tb.Context(), `SELECT attachment_id, state FROM attachment_copies`)
	if err != nil {
		tb.Fatal(err)
	}
	defer rows.Close()
	out := map[int]string{}
	for rows.Next() {
		var id int
		var st string
		if err := rows.Scan(&id, &st); err != nil {
			tb.Fatal(err)
		}
		out[id] = st
	}
	if err := rows.Err(); err != nil {
		tb.Fatal(err)
	}
	return out
}

func (h *copyHarness) wantStates(tb testing.TB, step string, want map[int]string) {
	tb.Helper()
	if got := h.states(tb); fmt.Sprint(got) != fmt.Sprint(want) {
		tb.Errorf("%s: rows %v, want %v", step, got, want)
	}
}

func (h *copyHarness) wantFiles(tb testing.TB, step string, bodies ...[]byte) {
	tb.Helper()
	files, temps := storedFiles(tb, h.dir)
	if len(files) != len(bodies) || len(temps) != 0 {
		tb.Errorf("%s: %d files, %d temp files, want %d and 0", step, len(files), len(temps), len(bodies))
	}
	var total int64
	for _, b := range bodies {
		total += int64(len(b))
		found := slices.ContainsFunc(files, func(f string) bool {
			got, err := os.ReadFile(filepath.Join(h.dir, f))
			return err == nil && bytes.Equal(got, b)
		})
		if !found {
			tb.Errorf("%s: a file is missing", step)
		}
	}
	if n, size := h.c.opened.Totals(); n != int64(len(bodies)) || size != total {
		tb.Errorf("%s: totals %d files, %d bytes, want %d, %d", step, n, size, len(bodies), total)
	}
}

// TestCopyLifecycle: a file is copied when its message comes, stays with the cache, then with the
// log, and goes with the last of them.
func TestCopyLifecycle(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.open(t)
	gone, live := pngBytes(1), pngBytes(2)
	h.create(withFiles(message(1, chanA, "a"), h.file(1, gone)))
	h.create(withFiles(message(2, threadA, "b"), h.file(2, live)))
	h.drain(t)
	h.wantStates(t, "copied", map[int]string{1: "stored", 2: "stored"})
	h.deleteMessage(chanA, 1)
	h.purge(t)
	h.wantFiles(t, "deleted", gone, live)

	*h.clock = clock().Add(8 * 24 * time.Hour) // past the cache, within the log
	if _, err := h.db.Exec(t.Context(), `UPDATE message_log SET at = $1`, clock()); err != nil {
		t.Fatal(err)
	}
	h.purge(t)
	h.wantStates(t, "cache over", map[int]string{1: "stored"})
	h.wantFiles(t, "cache over", gone)

	// A shorter retention takes the file with the row, at once.
	h.set.set(func(s *Settings) { s.LogTTL = 24 * time.Hour })
	h.purge(t)
	h.wantStates(t, "log over", map[int]string{})
	h.wantFiles(t, "log over")
}

// TestCopyFollowsLists: a copy is kept by the row that lists its file, not by its message: a file taken
// off with the text left as it was stays with the log, and so does one of a changed text.
func TestCopyFollowsLists(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.open(t)
	a, b := h.file(1, pngBytes(1)), h.file(2, pngBytes(2))
	c := h.file(3, pngBytes(3))
	h.create(withFiles(message(1, chanA, "same"), a, b))
	h.create(withFiles(message(2, chanA, "before"), c))
	h.drain(t)
	h.edit(message(1, chanA, ""), "same", b)
	h.edit(message(2, chanA, ""), "after")
	h.purge(t)
	h.wantStates(t, "edited", map[int]string{1: "stored", 2: "stored", 3: "stored"})
	// Deleted without a record: nothing may show it, so nothing keeps it.
	h.set.set(func(s *Settings) { s.IgnoredChannels = append(s.IgnoredChannels, chanA) })
	h.deleteMessage(chanA, 1)
	h.purge(t)
	h.wantStates(t, "deleted unlogged", map[int]string{1: "stored", 2: "stored", 3: "stored"})
	chanB := snowflake.ID(1215000000000000046)
	h.create(withFiles(message(3, chanB, "x"), h.file(4, pngBytes(4))))
	h.drain(t)
	h.set.set(func(s *Settings) { s.IgnoredChannels = append(s.IgnoredChannels, chanB) })
	h.deleteMessage(chanB, 3)
	h.purge(t)
	h.wantStates(t, "never logged", map[int]string{1: "stored", 2: "stored", 3: "stored"})
	h.wantFiles(t, "never logged", pngBytes(1), pngBytes(2), pngBytes(3))
}

// TestCopyPace: a file waits for the byte bucket before its download, and the switch and the ignored
// channels are read again after that wait.
func TestCopyPace(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*Settings){
		"":        nil,
		"off":     func(s *Settings) { s.AttachmentCopies = false },
		"ignored": func(s *Settings) { s.IgnoredChannels = []snowflake.ID{chanA} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newCopyHarness(t)
			h.open(t)
			h.set.set(func(s *Settings) { s.AttachmentMaxSize = maxAttachMaxSize })
			var waited []time.Duration
			h.c.wait = func(_ context.Context, d time.Duration) error {
				waited = append(waited, d)
				if change != nil {
					h.set.set(change)
				}
				return nil
			}
			for n := 1; n <= 3; n++ { // the burst is one file of the largest size
				a := h.file(n, png(n))
				a.Size = maxAttachMaxSize << 20
				m := withFiles(message(n, chanA, "x"), a)
				m.Author.ID = snowflake.ID(5000 + n)
				h.create(m)
			}
			h.drain(t)
			// 25 MiB at 200 MiB a minute is 7.5 s.
			want, stored := []time.Duration{7500 * time.Millisecond, 15 * time.Second}, 3
			if change != nil {
				want, stored = want[:1], 1
			}
			if fmt.Sprint(waited) != fmt.Sprint(want) {
				t.Errorf("waited %v, want %v", waited, want)
			}
			if n := h.cdn.requests(); n != stored {
				t.Errorf("%d downloads, want %d", n, stored)
			}
		})
	}
}

// failOnce is a database whose next statement holding text fails, before or after it ran.
type failOnce struct {
	db.DBTX
	text string
	ran  bool // run it, then lose its answer
}

func (f *failOnce) hit(sql string) bool {
	hit := f.text != "" && strings.Contains(sql, f.text)
	if hit {
		f.text = ""
	}
	return hit
}

func (f *failOnce) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if !f.hit(sql) {
		return f.DBTX.Exec(ctx, sql, args...)
	}
	if f.ran {
		if _, err := f.DBTX.Exec(ctx, sql, args...); err != nil {
			return pgconn.CommandTag{}, err
		}
	}
	return pgconn.CommandTag{}, errors.New("connection lost")
}

func (f *failOnce) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if f.hit(sql) {
		return nil, errors.New("connection lost")
	}
	return f.DBTX.Query(ctx, sql, args...)
}

func (f *failOnce) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if f.hit(sql) {
		return boolRow{err: errors.New("connection lost")}
	}
	return f.DBTX.QueryRow(ctx, sql, args...)
}

// TestHalfDone: a file whose rows went without it, or that got none, is deleted by the next purge
// and leaves the totals with it.
func TestHalfDone(t *testing.T) {
	t.Parallel()
	for name, step := range map[string]struct {
		fail failOnce
		run  func(t *testing.T, h *copyHarness)
	}{
		"purge": {failOnce{text: "name: AttachmentStored "}, func(t *testing.T, h *copyHarness) {
			t.Helper()
			*h.clock = clock().Add(8 * 24 * time.Hour)
			h.purge(t)
		}},
		"evict": {failOnce{text: "name: DeleteStoredAttachments ", ran: true}, func(t *testing.T, h *copyHarness) {
			t.Helper()
			if err := h.c.trimTo(t.Context(), h.c.opened, 1); err == nil {
				t.Error("no error")
			}
		}},
		"insert": {failOnce{text: "INSERT INTO attachment_copies"}, func(t *testing.T, h *copyHarness) {
			t.Helper()
			h.set.set(func(s *Settings) { s.CacheTTL = time.Hour })
			h.create(withFiles(message(2, chanA, "y"), h.file(2, pngBytes(1))))
			h.drain(t)
			*h.clock = clock().Add(8 * 24 * time.Hour)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newCopyHarness(t)
			h.open(t)
			if name != "insert" {
				h.create(withFiles(message(1, chanA, "x"), h.file(1, pngBytes(1))))
				h.drain(t)
			}
			step.fail.DBTX = h.db
			h.c.opened.db = &step.fail
			step.run(t, h)
			if step.fail.text != "" {
				t.Error("the statement never failed")
			}
			h.purge(t)
			h.wantStates(t, "after the purge", map[int]string{})
			h.wantFiles(t, "after the purge")
			if n := len(h.c.opened.loose); n != 0 {
				t.Errorf("%d files still loose", n)
			}
		})
	}
}

// TestRequeueSince: a start doesn't look for files from before the copies were switched on.
func TestRequeueSince(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.set.set(func(s *Settings) { s.AttachmentCopies = false })
	h.create(withFiles(message(1, chanA, "x"), h.file(1, pngBytes(1))))
	h.set.set(func(s *Settings) { s.AttachmentCopies = true })
	h.create(withFiles(message(5, chanA, "x"), h.file(5, pngBytes(5))))
	<-h.c.jobs // lost with the restart
	h.c.cfg.OnSince = func(context.Context) (time.Time, error) { return sentAt(3), nil }
	h.open(t)
	h.drain(t)
	h.wantStates(t, "restarted", map[int]string{5: "stored"})

	h.c.ready = make(chan struct{})
	h.c.cfg.OnSince = func(context.Context) (time.Time, error) { return time.Time{}, errors.New("no answer") }
	h.open(t)
	if n := len(h.c.jobs); n != 0 {
		t.Errorf("%d files queued without knowing since when", n)
	}
}

// TestSweepStuck: what can't be deleted at the start doesn't keep the copies from starting, and an
// old copy still runs out.
func TestSweepStuck(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root may write anything")
	}
	h := newCopyHarness(t)
	h.open(t)
	h.create(withFiles(message(1, chanA, "x"), h.file(1, pngBytes(1))))
	h.drain(t)
	orphan := hashOf(pngBytes(9)).finalName()
	dir := filepath.Join(h.dir, orphan[:2])
	_ = os.Mkdir(dir, 0o700)
	mustWrite(t, filepath.Join(h.dir, orphan), "left by a crash")
	mustWrite(t, filepath.Join(dir, ".tmp-0123456789abcdef"), "half a file")
	mode := func(m os.FileMode) {
		if err := os.Chmod(dir, m); err != nil {
			t.Error(err)
		}
	}
	mode(0o500)
	t.Cleanup(func() { mode(0o700) })
	h.c.ready, h.c.store = make(chan struct{}), nil
	h.open(t)
	*h.clock = clock().Add(8 * 24 * time.Hour)
	h.purge(t)
	h.wantStates(t, "expired", map[int]string{})
	mode(0o700)
	h.purge(t)
	if _, err := os.Stat(filepath.Join(h.dir, orphan)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the leftover is still there: %v", err)
	}
	if n, size := h.c.opened.Totals(); n != 0 || size != 0 {
		t.Errorf("totals %d files, %d bytes", n, size)
	}
}

// TestStuckFiles: files that can't be deleted keep neither the purge nor the budget from the others,
// cost no other copy, and go once they can be.
func TestStuckFiles(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root may write anything")
	}
	each := int64(len(png(1)))
	for name, run := range map[string]struct {
		drop func(t *testing.T, h *copyHarness)
		left []int
	}{
		"purge": {func(t *testing.T, h *copyHarness) {
			t.Helper()
			*h.clock = clock().Add(8 * 24 * time.Hour)
			h.purge(t)
		}, nil},
		// 95% of 3 files is 2, so 6 of 8 go. The second pass has nothing to make up for.
		"budget": {func(t *testing.T, h *copyHarness) {
			t.Helper()
			for range 2 {
				if err := h.c.trimTo(t.Context(), h.c.opened, 3*each); err != nil {
					t.Error(err)
				}
			}
		}, []int{7, 8}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newCopyHarness(t)
			h.open(t)
			for i := 1; i <= 8; i++ {
				h.create(withFiles(message(i, chanA, "x"), h.file(i, png(i))))
			}
			h.drain(t)
			mode := func(m os.FileMode) {
				for i := 1; i <= 4; i++ {
					if err := os.Chmod(filepath.Join(h.dir, hashOf(png(i)).finalName()[:2]), m); err != nil {
						t.Error(err)
					}
				}
			}
			mode(0o500)
			t.Cleanup(func() { mode(0o700) })
			run.drop(t, h)
			states := map[int]string{}
			bodies := make([][]byte, 0, len(run.left))
			for _, i := range run.left {
				states[i] = "stored"
				bodies = append(bodies, png(i))
			}
			h.wantStates(t, "four stuck", states)
			h.wantFiles(t, "four stuck", append([][]byte{png(1), png(2), png(3), png(4)}, bodies...)...)
			mode(0o700)
			h.purge(t)
			h.wantStates(t, "mended", states)
			h.wantFiles(t, "mended", bodies...)
		})
	}
}

// TestNotCopied: whose files are never asked for.
func TestNotCopied(t *testing.T) {
	t.Parallel()
	webhook := snowflake.ID(77)
	tests := []struct {
		name string
		ch   snowflake.ID
		mod  func(*discord.Message)
		set  func(*Settings)
		cfg  func(*CopyConfig)
	}{
		{name: "ignored channel", ch: ignoredCh},
		{name: "thread of an ignored channel", ch: threadIgn},
		{name: "log channel", ch: messagesLog},
		{name: "thread of a log channel", ch: threadLog},
		{name: "channel not known", ch: uncachedCh},
		{name: "a bot's", ch: chanA, mod: func(m *discord.Message) { m.Author.Bot = true }},
		{name: "a webhook's", ch: chanA, mod: func(m *discord.Message) { m.WebhookID = &webhook }},
		{name: "this bot's", ch: chanA, mod: func(m *discord.Message) { m.Author.ID = discordtest.SelfID }},
		{name: "forwarded", ch: chanA, mod: func(m *discord.Message) {
			m.MessageSnapshots = []discord.MessageSnapshot{{Message: discord.PartialMessage{Attachments: m.Attachments}}}
			m.Attachments = nil
		}},
		{name: "switched off", ch: chanA, set: func(s *Settings) { s.AttachmentCopies = false }},
		{name: "no directory", ch: chanA, cfg: func(c *CopyConfig) { c.Dir = "" }},
		{name: "no dashboard", ch: chanA, cfg: func(c *CopyConfig) { c.Dashboard = "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newCopyHarness(t)
			h.open(t)
			if tt.set != nil {
				h.set.set(tt.set)
			}
			if tt.cfg != nil {
				tt.cfg(&h.c.cfg)
			}
			m := withFiles(message(1, tt.ch, "x"), h.file(1, pngBytes(1)))
			if tt.mod != nil {
				tt.mod(&m)
			}
			h.create(m)
			h.drain(t)
			// Nor does the next start's second look find it.
			*h.clock = clock().Add(-20 * time.Minute)
			h.c.started = clock()
			h.c.ready = make(chan struct{})
			h.open(t)
			h.drain(t)
			if n := h.cdn.requests(); n != 0 {
				t.Errorf("%d downloads, want none", n)
			}
			h.wantStates(t, "after", map[int]string{})
		})
	}
}

// TestNotCopiedAnyMore: the switch and the ignored channels are read when a file's turn comes.
func TestNotCopiedAnyMore(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*Settings){
		"off":     func(s *Settings) { s.AttachmentCopies = false },
		"ignored": func(s *Settings) { s.IgnoredChannels = []snowflake.ID{chanA} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newCopyHarness(t)
			h.open(t)
			h.create(withFiles(message(1, threadA, "x"), h.file(1, pngBytes(1))))
			h.set.set(change)
			h.drain(t)
			if n := h.cdn.requests(); n != 0 {
				t.Errorf("%d downloads, want none", n)
			}
		})
	}
}

// noNetwork is the HTTP client of a fetcher that must not send anything.
type noNetwork struct{ tb testing.TB }

func (n noNetwork) Do(r *http.Request) (*http.Response, error) {
	n.tb.Errorf("request to %s", r.URL.Host)
	return nil, errors.New("no network")
}

// TestOnlyDiscordFetched: a URL that isn't Discord's CDN is never requested, whatever the payload
// says; its row reads failed.
func TestOnlyDiscordFetched(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.c.cfg.Fetch = cdnfetch.New(noNetwork{t}, "test", cdnfetch.Options{Timeout: time.Minute})
	h.open(t)
	want := map[int]string{}
	for i, url := range []string{
		"https://example.com/a.png", "http://cdn.discordapp.com/a.png", "https://cdn.discordapp.com.example.com/a.png",
		"https://cdn.discordapp.com:8443/a.png", "https://me@cdn.discordapp.com/a.png", "file:///etc/passwd", "https://127.0.0.1/a",
	} {
		h.create(withFiles(message(i, chanA, "x"), discord.Attachment{ID: snowflake.ID(i + 1), URL: url, Size: 1}))
		want[i+1] = "failed"
	}
	h.drain(t)
	h.wantStates(t, "foreign URLs", want)
}

func TestCopyOutcomes(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.open(t)
	h.set.set(func(s *Settings) { s.AttachmentMaxSize = 1 })
	big := h.file(1, pngBytes(1))
	big.Size = 1<<20 + 1
	lied := h.file(2, make([]byte, 1<<20+1))
	lied.Size = 10
	deleted := h.file(3, nil)
	delete(h.cdn.bodies, deleted.URL)
	broken := h.file(4, nil)
	h.cdn.errs[broken.URL] = &cdnfetch.StatusError{Code: 500}
	h.create(withFiles(message(1, chanA, "x"), big, lied, deleted, broken, h.file(5, pngBytes(5))))
	h.drain(t)
	h.wantStates(t, "outcomes", map[int]string{1: "too_large", 2: "too_large", 3: "gone", 4: "failed", 5: "stored"})
	h.wantFiles(t, "outcomes", pngBytes(5))
	if n := h.cdn.requests(); n != 4 {
		t.Errorf("%d downloads, want 4: none for the file over the limit", n)
	}
	if h.c.failed != 1 {
		t.Errorf("%d failed, want 1", h.c.failed)
	}
	// Someone's files past their quota are skipped, another author's aren't.
	h.set.set(func(s *Settings) { s.AttachmentMaxSize = maxAttachMaxSize })
	var atts []discord.Attachment
	for i := 10; i < 13; i++ {
		a := h.file(i, png(i))
		a.Size = 20 << 20
		atts = append(atts, a)
	}
	h.create(withFiles(message(2, chanA, "y"), atts...))
	other := withFiles(message(3, chanA, "z"), h.file(13, pngBytes(13)))
	other.Author.ID = author2ID
	h.create(other)
	h.drain(t)
	got := h.states(t)
	if got[10] != "stored" || got[11] != "stored" || got[12] != "skipped" || got[13] != "stored" {
		t.Errorf("quota: rows %v", got)
	}
}

// TestCopyStopped: a download the shutdown cuts leaves nothing, and the next start takes the file.
func TestCopyStopped(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.open(t)
	h.create(withFiles(message(1, chanA, "x"), h.file(1, pngBytes(1))))
	ctx, cancel := context.WithCancel(t.Context())
	h.cdn.during = func(string) { cancel() }
	h.c.copy(ctx, h.c.opened, <-h.c.jobs)
	h.wantStates(t, "stopped", map[int]string{})
	h.wantFiles(t, "stopped")

	h.cdn.during = nil
	h.c.ready, h.c.started = make(chan struct{}), clock().Add(time.Minute)
	h.open(t)
	h.drain(t)
	h.wantStates(t, "next start", map[int]string{1: "stored"})
	// Another start finds nothing left to do.
	h.c.ready = make(chan struct{})
	h.open(t)
	if n := len(h.c.jobs); n != 0 {
		t.Errorf("%d files queued again", n)
	}
}

// TestCopyLowDisk: under the floor nothing downloads until there is room.
func TestCopyLowDisk(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.open(t)
	free := int64(diskFloor - 1)
	h.c.free = func() (int64, error) { return free, nil }
	waits := 0
	h.c.wait = func(context.Context, time.Duration) error {
		if n := h.cdn.requests(); n != 0 {
			t.Errorf("%d downloads on a full disk", n)
		}
		waits++
		if waits == 3 {
			free = diskFloor
		}
		return nil
	}
	h.create(withFiles(message(1, chanA, "x"), h.file(1, pngBytes(1))))
	h.drain(t)
	h.wantStates(t, "room again", map[int]string{1: "stored"})
	if waits != 3 {
		t.Errorf("%d waits, want 3", waits)
	}
}

// TestCopyBudget: over the budget whole files go, down to 95% of it, those of no logged message first,
// the oldest first; a file two messages share counts once.
func TestCopyBudget(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.open(t)
	each := int64(len(pngBytes(1)))
	for i := 1; i <= 10; i++ {
		h.create(withFiles(message(i, chanA, "x"), h.file(i, png(i))))
	}
	h.create(withFiles(message(11, chanA, "x"), h.file(11, pngBytes(2)))) // file 2 again
	h.drain(t)
	h.deleteMessage(chanA, 1)
	for _, step := range []struct {
		budget int64
		want   []int // the files left
	}{
		{10 * each, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}},
		{10*each - 1, []int{1, 2, 4, 5, 6, 7, 8, 9, 10}},
		{2 * each, []int{1}}, // 95% of two files is one
		{1, nil},             // the logged one goes last
	} {
		if err := h.c.trimTo(t.Context(), h.c.opened, step.budget); err != nil {
			t.Fatal(err)
		}
		bodies := make([][]byte, 0, len(step.want))
		for _, i := range step.want {
			bodies = append(bodies, png(i))
		}
		h.wantFiles(t, fmt.Sprintf("budget of %d bytes", step.budget), bodies...)
	}
	h.wantStates(t, "all gone", map[int]string{})
}

// TestEvictionOrder: the files of no logged message first, by their newest attachment.
func TestEvictionOrder(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.open(t)
	for i := 1; i <= 4; i++ {
		h.create(withFiles(message(i, chanA, "x"), h.file(i, png(i))))
	}
	h.create(withFiles(message(5, chanA, "x"), h.file(5, pngBytes(2)))) // file 2 again, newest now
	h.create(withFiles(message(6, chanA, "x"), h.file(6, pngBytes(3)))) // file 3 again, and logged
	h.drain(t)
	h.deleteMessage(chanA, 1)
	h.deleteMessage(chanA, 6)
	files, err := evictionOrder(t.Context(), h.db, 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []int
	for _, f := range files {
		for i := 1; i <= 4; i++ {
			if f.sum == hashOf(png(i)) {
				got = append(got, i)
			}
		}
	}
	if want := []int{4, 2, 1, 3}; !slices.Equal(got, want) {
		t.Errorf("order %v, want %v", got, want)
	}
}

// TestSweep: a start deletes what no row names, marks rows without a file, counts the rest and leaves
// other people's files alone.
func TestSweep(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.open(t)
	h.create(withFiles(message(1, chanA, "x"), h.file(1, pngBytes(1)), h.file(2, pngBytes(2))))
	h.create(withFiles(message(2, chanA, "x"), h.file(3, pngBytes(1))))
	h.drain(t)
	path := func(name string) string { return filepath.Join(h.dir, name) }
	if err := os.Remove(path(hashOf(pngBytes(2)).finalName())); err != nil {
		t.Fatal(err)
	}
	orphan := hashOf(pngBytes(9)).finalName()
	_ = os.Mkdir(path(orphan[:2]), 0o700) // may be there already
	_ = os.Mkdir(path("ab"), 0o700)
	mustWrite(t, path(orphan), "left by a crash")
	mustWrite(t, path("ab/.tmp-0123456789abcdef"), "half a file")
	mustWrite(t, path("ab/notes.txt"), "someone's")
	mustWrite(t, path("README"), "someone's")
	h.c.ready = make(chan struct{})
	h.open(t)
	h.wantStates(t, "swept", map[int]string{1: "stored", 2: "failed", 3: "stored"})
	if n, size := h.c.opened.Totals(); n != 1 || size != int64(len(pngBytes(1))) {
		t.Errorf("totals %d files, %d bytes", n, size)
	}
	for name, want := range map[string]bool{
		orphan: false, "ab/.tmp-0123456789abcdef": false, "ab/notes.txt": true, "README": true,
	} {
		if _, err := os.Stat(path(name)); (err == nil) != want {
			t.Errorf("%s there: %v, want %v", name, err == nil, want)
		}
	}
}

// TestCopiesWithoutDirectory: a directory that can't be used stops the copies and the rows still go
// with their messages.
func TestCopiesWithoutDirectory(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.open(t)
	h.create(withFiles(message(1, chanA, "x"), h.file(1, pngBytes(1))))
	h.drain(t)
	*h.clock = clock().Add(8 * 24 * time.Hour)
	// Not swept yet: the purge leaves the copies to the store.
	h.c.store = nil
	h.purge(t)
	h.wantStates(t, "before the sweep", map[int]string{1: "stored"})
	h.c.refused = ErrAttachDirMissing
	h.purge(t)
	h.wantStates(t, "refused", map[int]string{})
	h.create(withFiles(message(2, chanA, "x"), h.file(2, pngBytes(2))))
	if n := len(h.c.jobs); n != 0 {
		t.Errorf("%d files queued without a directory", n)
	}
}

// slowCDN holds every download until released.
type slowCDN struct{ release chan struct{} }

func (s slowCDN) Fetch(ctx context.Context, _ string, _ int64, dst cdnfetch.Sink) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.release:
	}
	_, err := io.Copy(dst, bytes.NewReader(pngBytes(1)))
	return err
}

// TestRaid: the same file from 500 accounts in a minute, with the CDN hanging, then 1,000 more. Every
// message is cached at once, the queue stays within its bound, and what was queued ends as one file.
func TestRaid(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	cdn := slowCDN{release: make(chan struct{})}
	h.c.cfg.Fetch = cdn
	const room = 600 // a smaller queue than copyQueueMax: every stored file is synced to disk
	h.c.jobs = make(chan copyJob, room)
	h.c.started = sentAt(-1) // the raid comes after the start: its re-enqueue isn't to find it
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	for _, j := range h.c.coreJobs() {
		wg.Go(func() {
			if err := j.Run(ctx); err != nil {
				t.Errorf("%s: %v", j.Name, err)
			}
		})
	}
	defer wg.Wait()
	defer cancel()
	<-h.c.ready
	post := func(from, to int) {
		for i := from; i < to; i++ {
			m := withFiles(message(i, chanA, "raid"), discord.Attachment{ID: snowflake.ID(i + 1), URL: "x", Size: 7 << 20})
			m.Author.ID = snowflake.ID(5000 + i)
			h.svc.host.OnEvent(discordtest.GuildMessage(h.client, m))
		}
	}
	post(0, 500)
	if h.c.dropped != 0 {
		t.Errorf("%d files dropped of 500", h.c.dropped)
	}
	post(500, 1500)
	var cached int
	if err := h.db.QueryRow(t.Context(), `SELECT count(*) FROM message_cache`).Scan(&cached); err != nil || cached != 1500 {
		t.Errorf("%d messages cached, %v, want 1500", cached, err)
	}
	h.c.mu.Lock()
	dropped := int(h.c.dropped)
	h.c.mu.Unlock()
	if n := len(h.c.jobs); n != room || dropped != 1500-room-copyWorkers {
		t.Errorf("%d waiting, %d dropped", n, dropped)
	}
	close(cdn.release)
	for {
		var n int
		if err := h.db.QueryRow(t.Context(), `SELECT count(*) FROM attachment_copies WHERE state = 'stored'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 1500-dropped {
			break
		}
		if t.Context().Err() != nil {
			t.Fatal("the queue never emptied")
		}
	}
	h.wantFiles(t, "raid", pngBytes(1))
}

// TestCreateOneStatement: a message with ten files costs the gateway one statement, as any other.
func TestCreateOneStatement(t *testing.T) {
	t.Parallel()
	q := &hungDB{answer: true}
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	addChannels(t, c)
	set := DefaultSettings()
	set.AttachmentCopies = true
	log := slog.New(slog.DiscardHandler)
	m := New(core.Fixed(set), baseConfig().Channels.shared(), q, logpost.New(r, clock, log), c.Caches, c, nativeCases(false),
		clock, Pages{}, CopyConfig{Dir: t.TempDir(), Dashboard: "https://bot.example"}, log)
	msg := message(1, chanA, "x")
	for i := range 10 {
		msg.Attachments = append(msg.Attachments, discord.Attachment{ID: snowflake.ID(i + 1), URL: "x"})
	}
	if err := m.onCreate(t.Context(), discordtest.GuildMessage(c, msg)); err != nil {
		t.Fatal(err)
	}
	if len(q.deadlines) != 1 || len(m.copies.jobs) != 10 {
		t.Errorf("%d statements, %d files queued, want 1 and 10", len(q.deadlines), len(m.copies.jobs))
	}
}

func TestByteRate(t *testing.T) {
	t.Parallel()
	var r byteRate
	now := clock()
	if d := r.reserve(copyBurst, now); d != 0 {
		t.Errorf("first file waits %s", d)
	}
	// From here on a minute takes copyRate.
	for i := 1; i <= 4; i++ {
		want := time.Duration(i) * 15 * time.Second
		if d := r.reserve(copyRate/4, now); (d - want).Abs() > time.Millisecond {
			t.Errorf("file %d waits %s, want %s", i, d, want)
		}
	}
	if d := r.reserve(copyBurst, now.Add(time.Hour)); d != 0 {
		t.Errorf("after an hour: waits %s", d)
	}
}

func TestAuthorQuota(t *testing.T) {
	t.Parallel()
	q := newAuthorQuota(2)
	now := clock()
	take := func(id snowflake.ID, n int64, at time.Time, want bool) {
		t.Helper()
		if got := q.take(id, n, at); got != want {
			t.Errorf("take(%d, %d) = %v, want %v", id, n, got, want)
		}
	}
	take(1, authorQuotaBytes, now, true)
	take(1, 1, now.Add(59*time.Minute), false)
	take(1, 1, now.Add(time.Hour), true)
	take(1, authorQuotaBytes, now.Add(time.Hour), false)
	take(2, 1, now.Add(time.Hour), true)
	take(3, 1, now.Add(time.Hour), true) // forgets 1
	take(1, authorQuotaBytes, now.Add(time.Hour), true)
	if q.order.Len() != 2 || len(q.byID) != 2 {
		t.Errorf("%d and %d authors kept, want 2", q.order.Len(), len(q.byID))
	}
}

// copyHealth are the copies' health reports.
func copyHealth(t *testing.T) []healthtest.Case {
	t.Helper()
	h := newCopyHarness(t)
	h.open(t)
	h.create(withFiles(message(1, chanA, "x"), h.file(1, pngBytes(1))))
	h.drain(t)
	var out []healthtest.Case
	add := func(name string) {
		rep := core.Health{}
		h.c.health(t.Context(), &rep)
		out = append(out, healthtest.Case{Name: "copies: " + name, Health: rep})
	}
	add("on")
	h.c.dropped, h.c.failed, h.c.dropLast = 3, 1, clock()
	add("queue full")
	*h.clock = clock().Add(dropNoticeFor)
	add("queue full a while ago")
	h.c.free = func() (int64, error) { return 1 << 30, nil }
	add("disk full")
	h.c.cfg.Dashboard = ""
	add("no dashboard")
	h.c.cfg.Dashboard = "https://bot.example"
	h.c.free = func() (int64, error) { return 100 << 30, nil }
	h.c.ready, h.c.store = make(chan struct{}), nil
	h.c.opened.db = &failOnce{DBTX: h.db, text: "name: StoredHashes "}
	if err := h.c.open(t.Context()); err == nil {
		t.Error("the sweep didn't fail")
	}
	add("sweep failed")
	h.c.store = nil
	for _, err := range []error{
		ErrAttachDirMissing, ErrAttachDirNotDir, ErrAttachDirForeign, ErrAttachDirNotWritable, errors.New("input/output error"),
	} {
		h.c.refused = err
		add(err.Error())
	}
	h.c.cfg.Dir = ""
	add("no directory")
	h.set.set(func(s *Settings) { s.AttachmentCopies = false })
	add("switched off")
	return out
}

func hashOf(b []byte) fileHash { return sha256.Sum256(b) }

// png is the test image n.
func png(n int) []byte { return pngBytes(byte(n)) }

// TestDropFilesNotReady: without a directory, or before the start's sweep is done, DropFiles fails at once
// instead of waiting for a store that may never come; without files it has nothing to do.
func TestDropFilesNotReady(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for _, dir := range []string{"", t.TempDir()} {
		h := copyHarnessOn(t, dir, &fakeCDN{})
		if err := h.m.DropFiles(ctx, Files{{1}}); err == nil || ctx.Err() != nil {
			t.Errorf("%q: DropFiles = %v, context %v; want an error at once", dir, err, ctx.Err())
		}
		if err := h.m.DropFiles(ctx, nil); err != nil {
			t.Errorf("%q without files: %v", dir, err)
		}
	}
}
