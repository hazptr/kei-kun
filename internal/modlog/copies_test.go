package modlog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/cdnfetch"
	"github.com/hazptr/kei-kun/internal/core"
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

func (f *fakeCDN) FetchOnce(ctx context.Context, url string, maxSize int64, dst cdnfetch.Sink) error {
	return f.Fetch(ctx, url, maxSize, dst)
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

// copyHarness is the module with copies on, over a database and a fake CDN.
type copyHarness struct {
	*harness
	m     *Module
	c     *copier
	cdn   *fakeCDN
	set   *liveSettings
	clock *time.Time // the module's; moved between steps, never while one runs
}

func newCopyHarness(tb testing.TB) *copyHarness {
	tb.Helper()
	cdn := &fakeCDN{bodies: map[string][]byte{}, errs: map[string]error{}}
	cfg := baseConfig()
	set := &liveSettings{s: DefaultSettings()}
	set.s = cfg.Channels.in(set.s)
	set.s.IgnoredChannels, set.s.AttachmentCopies, set.s.AttachmentUploads = cfg.IgnoredChannels, true, true
	pool := testdb.Pool(tb)
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	logs := &logRecorder{}
	log := slog.New(logs)
	posts := logpost.New(r, clock, log)
	addChannels(tb, c)
	at := clock()
	pages := Pages{GuildID: guildID, Read: readOn(pool), People: &fakeNamer{}, Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(tb).Printer()}}
	m := New(Deps{
		Settings: set, Shared: cfg.Channels.shared(), DB: pool, Posts: posts, Caches: c.Caches, Self: c,
		Native: nativeCases(false), Now: func() time.Time { return at }, Pages: pages,
		Copies: CopyConfig{
			DB: pool, Fetch: cdn, Dashboard: "https://bot.example",
			OnSince: func(context.Context) (time.Time, error) { return time.Time{}, nil },
		},
		Log: log,
	})
	m.copies.free = func(context.Context) (int64, error) { return 100 << 30, nil }
	m.copies.wait = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	m.pause = func(ctx context.Context) error { return ctx.Err() }
	return &copyHarness{
		harness: &harness{svc: newDispatcher(tb, cfg.GuildID, m, posts, log), rest: r, client: c, db: pool, logs: logs},
		m:       m, c: m.copies, cdn: cdn, set: set, clock: &at,
	}
}

// start runs the copies' first job, as a start of the bot does.
func (h *copyHarness) start(tb testing.TB) {
	tb.Helper()
	if err := h.c.start(tb.Context()); err != nil {
		tb.Fatal(err)
	}
}

// drain copies every file queued now, one after the other.
func (h *copyHarness) drain(tb testing.TB) {
	tb.Helper()
	for {
		select {
		case j := <-h.c.jobs:
			h.c.copy(tb.Context(), j)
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

// wantFiles checks that the stored files are bodies and nothing else.
func (h *copyHarness) wantFiles(tb testing.TB, step string, bodies ...[]byte) {
	tb.Helper()
	rows, err := h.db.Query(tb.Context(), `SELECT sha256, content FROM attachment_files`)
	if err != nil {
		tb.Fatal(err)
	}
	files := map[string][]byte{}
	var sum, content []byte
	if _, err := pgx.ForEachRow(rows, []any{&sum, &content}, func() error {
		files[string(sum)] = bytes.Clone(content)
		return nil
	}); err != nil {
		tb.Fatal(err)
	}
	if len(files) != len(bodies) {
		tb.Errorf("%s: %d files, want %d", step, len(files), len(bodies))
	}
	var total int64
	for _, b := range bodies {
		total += int64(len(b))
		if sum := hashOf(b); !bytes.Equal(files[string(sum[:])], b) {
			tb.Errorf("%s: a file is missing", step)
		}
	}
	if n, size, err := filesSize(tb.Context(), h.db); err != nil || n != int64(len(bodies)) || size != total {
		tb.Errorf("%s: measured %d files, %d bytes (%v), want %d, %d", step, n, size, err, len(bodies), total)
	}
}

// TestCopyLifecycle: a file is copied when its message comes, stays with the cache, then with the
// log, and goes with the last of them.
func TestCopyLifecycle(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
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
	h.start(t)
	h.drain(t)
	h.wantStates(t, "restarted", map[int]string{5: "stored"})

	h.c.cfg.OnSince = func(context.Context) (time.Time, error) { return time.Time{}, errors.New("no answer") }
	if err := h.c.start(t.Context()); err == nil || len(h.c.jobs) != 0 {
		t.Errorf("%d files queued without knowing since when, %v", len(h.c.jobs), err)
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
		{name: "no dashboard", ch: chanA, cfg: func(c *CopyConfig) { c.Dashboard = "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newCopyHarness(t)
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
			h.start(t)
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
	h.start(t)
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
	h.create(withFiles(message(1, chanA, "x"), h.file(1, pngBytes(1))))
	ctx, cancel := context.WithCancel(t.Context())
	h.cdn.during = func(string) { cancel() }
	h.c.copy(ctx, <-h.c.jobs)
	h.wantStates(t, "stopped", map[int]string{})
	h.wantFiles(t, "stopped")

	h.cdn.during = nil
	h.c.started = clock().Add(time.Minute)
	h.start(t)
	h.drain(t)
	h.wantStates(t, "next start", map[int]string{1: "stored"})
	// Another start finds nothing left to do.
	h.start(t)
	if n := len(h.c.jobs); n != 0 {
		t.Errorf("%d files queued again", n)
	}
}

// TestCopyBudget: over the budget whole files go, down to 95% of it, those of no logged message first,
// the oldest first; a file two messages share counts once.
func TestCopyBudget(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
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
		if err := h.c.trimTo(t.Context(), step.budget); err != nil {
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
	for i := 1; i <= 4; i++ {
		h.create(withFiles(message(i, chanA, "x"), h.file(i, png(i))))
	}
	h.create(withFiles(message(5, chanA, "x"), h.file(5, pngBytes(2)))) // file 2 again, newest now
	h.create(withFiles(message(6, chanA, "x"), h.file(6, pngBytes(3)))) // file 3 again, and logged
	h.drain(t)
	h.deleteMessage(chanA, 1)
	h.deleteMessage(chanA, 6)
	files, err := evictable(t.Context(), h.db, 1<<30, 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []int
	for _, sum := range files {
		for i := 1; i <= 4; i++ {
			if fileHash(sum) == hashOf(png(i)) {
				got = append(got, i)
			}
		}
	}
	if want := []int{4, 2, 1, 3}; !slices.Equal(got, want) {
		t.Errorf("order %v, want %v", got, want)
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

func (s slowCDN) FetchOnce(ctx context.Context, url string, maxSize int64, dst cdnfetch.Sink) error {
	return s.Fetch(ctx, url, maxSize, dst)
}

// TestRaid: the same file from 500 accounts in a minute, with the CDN hanging, then 1,000 more. Every
// message is cached at once, the queue stays within its bound, and what was queued ends as one file.
func TestRaid(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	cdn := slowCDN{release: make(chan struct{})}
	h.c.cfg.Fetch = cdn
	const room = 600 // a smaller queue than copyQueueMax: every copy is a transaction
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
	m := New(Deps{
		Settings: core.Fixed(set), Shared: baseConfig().Channels.shared(), DB: q, Posts: logpost.New(r, clock, log),
		Caches: c.Caches, Self: c, Native: nativeCases(false), Now: clock, Copies: CopyConfig{Dashboard: "https://bot.example"},
		Log: log,
	})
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
	h.c.low = true
	add("disk full")
	h.c.low, h.c.unread = false, clock()
	add("disk not readable")
	h.c.cfg.Dashboard = ""
	add("no dashboard")
	h.set.set(func(s *Settings) { s.AttachmentCopies = false })
	add("switched off")
	return out
}

// TestStartMissing: a stored copy whose file isn't there, as after a restore without the contents, reads
// failed from the start on, and its page answers 404; the others stay.
func TestStartMissing(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.create(withFiles(message(1, chanA, "x"), h.file(1, pngBytes(1)), h.file(2, pngBytes(2))))
	h.drain(t)
	h.deleteMessage(chanA, 1)
	sum := hashOf(pngBytes(1))
	if _, err := h.db.Exec(t.Context(), `DELETE FROM attachment_files WHERE sha256 = $1`, sum[:]); err != nil {
		t.Fatal(err)
	}
	h.start(t)
	h.wantStates(t, "started", map[int]string{1: "failed", 2: "stored"})
	h.wantFile(t, "without its file", 1, nil)
	h.wantFile(t, "with it", 2, pngBytes(2))
	if n := len(h.c.jobs); n != 0 {
		t.Errorf("%d files queued again", n)
	}
}

// TestCopyDisk: while the database's disk is nearly full nothing downloads, also when it doesn't say how
// full it is any more; it goes on once there is room. Copies switched off meanwhile end the wait.
func TestCopyDisk(t *testing.T) {
	t.Parallel()
	for _, off := range []bool{false, true} {
		t.Run(fmt.Sprintf("switched off: %v", off), func(t *testing.T) {
			t.Parallel()
			h := newCopyHarness(t)
			free, ferr, waits := int64(diskFloor-1), error(nil), 0
			h.c.free = func(context.Context) (int64, error) { return free, ferr }
			h.c.wait = func(context.Context, time.Duration) error {
				if n := h.cdn.requests(); n != 0 || !h.c.low {
					t.Errorf("%d downloads, low %v", n, h.c.low)
				}
				waits++
				switch waits {
				case 1:
					ferr = errors.New("connection lost")
				case 3:
					free, ferr = diskFloor, nil
					h.set.set(func(s *Settings) { s.AttachmentCopies = !off })
				}
				return nil
			}
			h.create(withFiles(message(1, chanA, "x"), h.file(1, pngBytes(1))))
			h.drain(t)
			want := map[int]string{1: "stored"}
			if off {
				want = map[int]string{}
			}
			h.wantStates(t, "after", want)
			if waits != 3 || h.c.failed != 0 {
				t.Errorf("%d waits, %d failed, want 3 and none", waits, h.c.failed)
			}
		})
	}
}

// TestDiskUnread: a database that doesn't say how much is free gets its copies, and is asked again only after
// unreadFor.
func TestDiskUnread(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	asked := 0
	h.c.free = func(context.Context) (int64, error) {
		asked++
		return 0, errors.New("permission denied")
	}
	copyOne := func(n, want int) {
		h.create(withFiles(message(n, chanA, "x"), h.file(n, pngBytes(byte(n)))))
		h.drain(t)
		if asked != want {
			t.Errorf("file %d: asked %d times, want %d", n, asked, want)
		}
	}
	copyOne(1, 1)
	copyOne(2, 1)
	*h.clock = h.clock.Add(unreadFor)
	copyOne(3, 2)
	h.wantStates(t, "all", map[int]string{1: "stored", 2: "stored", 3: "stored"})
}

// TestFreeDisk: the test server's superuser reads the free space; another role is refused.
func TestFreeDisk(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	if n, err := freeDisk(t.Context(), pool); err != nil || n <= 0 {
		t.Errorf("free: %d, %v", n, err)
	}
	conn, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(t.Context(), `SET SESSION AUTHORIZATION pg_monitor`); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Conn().Close(context.WithoutCancel(t.Context())) }() // not back to the pool as another role
	if n, err := freeDisk(t.Context(), conn); err == nil {
		t.Errorf("free as another role: %d, want an error", n)
	}
}

// webpBytes starts like a WebP of 640x480; n varies the content.
func webpBytes(n byte, size int) []byte {
	b := []byte("RIFF\x00\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x00\x00\x00\x00\x7f\x02\x00\xdf\x01\x00")
	b = append(b, bytes.Repeat([]byte{n}, size-len(b))...)
	binary.LittleEndian.PutUint32(b[4:], uint32(size-8))
	return b
}

// TestCopyWebP: a still PNG is kept as the smaller WebP the proxy makes of it, with a name to match; as it is
// when the WebP isn't smaller, is of another size, isn't one or doesn't come, and when it isn't a still PNG.
func TestCopyWebP(t *testing.T) {
	t.Parallel()
	const proxy = "https://media.discordapp.net/attachments/1/2/f?ex=1&"
	small, original := webpBytes(1, 100), pngBytes(1)
	for name, tt := range map[string]struct {
		contentType string // "" for one Discord didn't send
		change      func(*discord.Attachment)
		answer      []byte
		err         error
		asked       int // requests
		want        []byte
	}{
		"png":             {contentType: "image/png", answer: small, asked: 1, want: small},
		"larger":          {contentType: "image/png", answer: webpBytes(1, 700), asked: 2, want: original},
		"as large":        {contentType: "image/png", answer: webpBytes(1, len(original)), asked: 2, want: original},
		"not a webp":      {contentType: "image/png", answer: []byte("\x89PNG\r\n\x1a\n"), asked: 2, want: original},
		"proxy fails":     {contentType: "image/png", err: &cdnfetch.StatusError{Code: 503}, asked: 2, want: original},
		"scaled down":     {contentType: "image/png", change: func(a *discord.Attachment) { *a.Width = 1280 }, answer: small, asked: 2, want: original},
		"size not known":  {contentType: "image/png", change: func(a *discord.Attachment) { a.Height = nil }, answer: small, asked: 2, want: original},
		"animated png":    {contentType: "image/png", change: func(a *discord.Attachment) { a.Flags = discord.AttachmentFlagIsAnimated }, answer: small, asked: 1, want: original},
		"proxy not known": {contentType: "image/png", change: func(a *discord.Attachment) { a.ProxyURL = "" }, answer: small, asked: 1, want: original},
		"jpeg":            {contentType: "image/jpeg", answer: small, asked: 1, want: original},
		"gif":             {contentType: "image/gif", answer: small, asked: 1, want: original},
		"webp":            {contentType: "image/webp", answer: small, asked: 1, want: original},
		"video":           {contentType: "video/mp4", answer: small, asked: 1, want: original},
		"type not known":  {answer: small, asked: 1, want: original},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newCopyHarness(t)
			a := h.file(1, original)
			a.Filename, a.ProxyURL, a.Width, a.Height = "holiday.photo.png", proxy, new(640), new(480)
			if tt.contentType != "" {
				a.ContentType = &tt.contentType
			}
			if tt.change != nil {
				tt.change(&a)
			}
			h.cdn.bodies[proxy+"&format=webp"], h.cdn.errs[proxy+"&format=webp"] = tt.answer, tt.err
			h.create(withFiles(message(1, chanA, "x"), a))
			h.drain(t)
			h.wantFiles(t, "stored", tt.want)
			if n := h.cdn.requests(); n != tt.asked {
				t.Errorf("%d requests, want %d", n, tt.asked)
			}
			h.deleteMessage(chanA, 1)
			wantName, wantType := "holiday.photo.png", "image/png"
			if bytes.Equal(tt.want, small) {
				wantName, wantType = "holiday.photo.webp", "image/webp"
			}
			w := h.request(t, http.MethodGet, "/files/1")
			if got := w.Header().Get("Content-Disposition"); got != "inline; filename="+wantName || w.Header().Get("Content-Type") != wantType {
				t.Errorf("served as %s, %s", got, w.Header().Get("Content-Type"))
			}
			var size int
			if err := h.db.QueryRow(t.Context(), `SELECT size FROM attachment_copies`).Scan(&size); err != nil || size != len(tt.want) {
				t.Errorf("size %d, %v, want %d", size, err, len(tt.want))
			}
		})
	}
}

func hashOf(b []byte) fileHash { return sha256.Sum256(b) }

// pngBytes starts like a PNG, so it sniffs as image/png; n varies the content.
func pngBytes(n byte) []byte {
	return append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), bytes.Repeat([]byte{n}, 600)...)
}

// png is the test image n.
func png(n int) []byte { return pngBytes(byte(n)) }
