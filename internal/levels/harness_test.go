package levels

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logpost"
)

const (
	modLog   = snowflake.ID(1215000000000000900)
	chanA    = snowflake.ID(1215000000000000010)
	chanB    = snowflake.ID(1215000000000000011)
	forum    = snowflake.ID(1215000000000000012) // exempt in most tests
	thread   = snowflake.ID(1215000000000000013) // a thread under forum
	threadB  = snowflake.ID(1215000000000000014) // a thread under chanA
	uncached = snowflake.ID(1215000000000000015) // a thread missing from the cache
	quiet    = snowflake.ID(1215000000000000020) // an exempt role
	plain    = snowflake.ID(1215000000000000021)
	member1  = snowflake.ID(1215000000000000101)
	member2  = snowflake.ID(1215000000000000102)
	member3  = snowflake.ID(1215000000000000103)
	member4  = snowflake.ID(1215000000000000104)
	member5  = snowflake.ID(1215000000000000105)
)

// errDown is a failed transaction.
var errDown = errors.New("database down")

// fault is what the fake does to one transaction.
type fault int

const (
	faultNone   fault = iota
	faultBefore       // fails before anything is written
	faultCommit       // commits, then returns an error (a timed-out commit that landed)
	faultHang         // waits for its context to end
	faultBump         // the stored seq moves on by 10 first, as another writer's would
	faultAddXP        // adding the rows fails, after the seq advanced
)

// fakeDB is flushDB in memory: one guild's seq and xp rows, transactions applied whole on commit,
// faults queued per transaction.
type fakeDB struct {
	mu      sync.Mutex
	hasRow  bool
	seq     int64
	xp      map[snowflake.ID]int64
	msgs    map[snowflake.ID]int64
	last    map[snowflake.ID]int64
	landed  []int64 // the batches committed, in order
	txs     int     // transactions begun
	faults  []fault
	adds    int // AddXP statements committed
	rowsAdd int // rows they wrote
}

func newFakeDB() *fakeDB {
	return &fakeDB{xp: map[snowflake.ID]int64{}, msgs: map[snowflake.ID]int64{}, last: map[snowflake.ID]int64{}}
}

// fail queues faults for the next transactions.
func (f *fakeDB) fail(fs ...fault) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.faults = append(f.faults, fs...)
}

// setSeq sets the stored seq, as a restore or another instance would.
func (f *fakeDB) setSeq(n int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hasRow, f.seq = true, n
}

func (f *fakeDB) state() (seq int64, xp map[snowflake.ID]int64, landed []int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	xp = make(map[snowflake.ID]int64, len(f.xp))
	for k, v := range f.xp {
		xp[k] = v
	}
	return f.seq, xp, slices.Clone(f.landed)
}

func (f *fakeDB) transactions() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.txs
}

func (f *fakeDB) inTx(ctx context.Context, fn func(tx flushTx) error) error {
	f.mu.Lock()
	f.txs++
	ft := faultNone
	if len(f.faults) > 0 {
		ft, f.faults = f.faults[0], f.faults[1:]
	}
	if ft == faultBump {
		f.hasRow, f.seq = true, f.seq+10
	}
	tx := &fakeTx{db: f, hasRow: f.hasRow, seq: f.seq, failAdd: ft == faultAddXP}
	f.mu.Unlock()
	switch ft {
	case faultBefore:
		return errDown
	case faultHang:
		<-ctx.Done()
		return ctx.Err()
	default:
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	f.hasRow, f.seq = tx.hasRow, tx.seq
	f.landed = append(f.landed, tx.landed...)
	for _, r := range tx.rows {
		f.xp[r.user] = min(f.xp[r.user]+int64(r.xp), MaxXP)
		f.msgs[r.user] += int64(r.msgs)
		f.last[r.user] = max(f.last[r.user], r.last)
	}
	f.adds += tx.adds
	f.rowsAdd += len(tx.rows)
	f.mu.Unlock()
	if ft == faultCommit {
		return errDown
	}
	return nil
}

// fakeTx stages one transaction.
type fakeTx struct {
	db      *fakeDB
	staged  map[snowflake.ID]int64 // XP this transaction added, per member
	hasRow  bool
	failAdd bool
	seq     int64
	landed  []int64
	rows    []row
	adds    int
}

func (t *fakeTx) lockSeq(ctx context.Context) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if !t.hasRow {
		t.hasRow, t.seq = true, 0
	}
	return t.seq, nil
}

func (t *fakeTx) advance(ctx context.Context, n int64) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !t.hasRow || t.seq != n-1 {
		return false, nil
	}
	t.seq = n
	t.landed = append(t.landed, n)
	return true, nil
}

func (t *fakeTx) addXP(ctx context.Context, rows []row) ([]stored, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if t.failAdd {
		return nil, errDown
	}
	if !slices.IsSortedFunc(rows, func(a, b row) int { return cmp.Compare(a.user, b.user) }) {
		return nil, errors.New("rows not sorted by user")
	}
	if t.staged == nil {
		t.staged = map[snowflake.ID]int64{}
	}
	out := make([]stored, 0, len(rows))
	t.db.mu.Lock()
	for i := len(rows) - 1; i >= 0; i-- { // the database returns rows in no particular order
		r := &rows[i]
		base := t.db.xp[r.user]
		t.staged[r.user] = min(base+t.staged[r.user]+int64(r.xp), MaxXP) - base
		out = append(out, stored{user: r.user, xp: base + t.staged[r.user]})
	}
	t.db.mu.Unlock()
	t.rows = append(t.rows, rows...)
	t.adds += (len(rows) + upsertRows - 1) / upsertRows
	return out, nil
}

// setXP sets user's stored XP, as /xp or the import would.
func (f *fakeDB) setXP(user snowflake.ID, xp int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.xp[user] = xp
}

// fakePosts records the posts queued to log channels.
type fakePosts struct {
	mu    sync.Mutex
	posts []sentPost
}

type sentPost struct {
	channel snowflake.ID
	post    logpost.Post
}

func (p *fakePosts) Enqueue(_ context.Context, channelID snowflake.ID, post logpost.Post) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.posts = append(p.posts, sentPost{channelID, post})
}

func (p *fakePosts) all() []sentPost {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.posts)
}

// logs records log records' levels and messages.
type logs struct {
	mu   sync.Mutex
	recs []slog.Record
}

func (l *logs) Enabled(context.Context, slog.Level) bool { return true }
func (l *logs) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.recs = append(l.recs, r.Clone())
	return nil
}
func (l *logs) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *logs) WithGroup(string) slog.Handler      { return l }

// count is the records at level with message msg ("" any).
func (l *logs) count(level slog.Level, msg string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for i := range l.recs {
		if r := &l.recs[i]; r.Level == level && (msg == "" || r.Message == msg) {
			n++
		}
	}
	return n
}

// harness is a module over fakes, its clock now (time.Now inside a synctest bubble).
type harness struct {
	m       *Module
	db      *fakeDB
	members *fakeMembers
	posts   *fakePosts
	logs    *logs
	client  *bot.Client
	rest    *discordtest.Rest
	set     *liveSettings
	global  *fakeGlobal
}

// fakeGlobal is the global rate limit, its reset set by the test.
type fakeGlobal struct {
	mu    sync.Mutex
	until time.Time
}

// Until is the reset, or zero once it has passed, as restlimit.Limiter's.
func (g *fakeGlobal) Until() time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !time.Now().Before(g.until) {
		return time.Time{}
	}
	return g.until
}

func (g *fakeGlobal) set(until time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.until = until
}

// liveSettings is a settings source the test changes.
type liveSettings struct {
	mu sync.Mutex
	s  Settings
}

func (l *liveSettings) Current() Settings {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.s
}

// update changes the settings with fn.
func (l *liveSettings) update(fn func(s *Settings)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fn(&l.s)
}

// enabled are the defaults with levels on, forum exempt and quiet a no-XP role.
func enabled() Settings {
	s := DefaultSettings()
	s.Enabled = true
	s.ExemptChannels = []snowflake.ID{forum}
	s.ExemptRoles = []snowflake.ID{quiet}
	return s
}

func newHarness(t *testing.T, s Settings, now func() time.Time, maxEntries int) *harness {
	t.Helper()
	return newHarnessIn(t, s, now, maxEntries, i18ntest.Catalog(t).Printer())
}

// newHarnessIn is newHarness with the server's printer p.
func newHarnessIn(t *testing.T, s Settings, now func() time.Time, maxEntries int, p *i18n.Printer) *harness {
	t.Helper()
	h := &harness{
		db: newFakeDB(), members: newFakeMembers(), posts: &fakePosts{}, logs: &logs{}, set: &liveSettings{s: s},
		global: &fakeGlobal{},
	}
	h.rest = &discordtest.Rest{}
	h.client = discordtest.Client(h.rest)
	addThread(t, h.client, thread, forum)
	addThread(t, h.client, threadB, chanA)
	addChannel(t, h.client, chanA)
	addChannel(t, h.client, chanB)
	addChannel(t, h.client, forum)
	h.m = newModule(deps{
		settings: h.set, shared: core.Fixed(core.Shared{Logs: core.LogChannels{Mod: modLog}}),
		guild: discordtest.GuildID, db: h.db, members: h.members, caches: h.client.Caches, rest: h.rest,
		posts: h.posts, locales: i18ntest.Fixed{Printer: p}, global: h.global, now: now, log: slog.New(h.logs),
		seed: 1, maxHeld: maxEntries, pageSize: reconcilePage,
	})
	return h
}

func addThread(t *testing.T, c *bot.Client, id, parent snowflake.ID) {
	t.Helper()
	var th discord.GuildThread
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":%d,"guild_id":"%d","parent_id":"%d","name":"t"}`,
		id, discord.ChannelTypeGuildPublicThread, discordtest.GuildID, parent), &th); err != nil {
		t.Fatal(err)
	}
	c.Caches.AddChannel(th)
}

func addChannel(t *testing.T, c *bot.Client, id snowflake.ID) {
	t.Helper()
	var ch discord.GuildTextChannel
	if err := json.Unmarshal(fmt.Appendf(nil, `{"id":"%d","type":%d,"guild_id":"%d","name":"c"}`,
		id, discord.ChannelTypeGuildText, discordtest.GuildID), &ch); err != nil {
		t.Fatal(err)
	}
	c.Caches.AddChannel(ch)
}

// say sends a default message by user in ch through the chain step.
func (h *harness) say(t *testing.T, user, ch snowflake.ID) {
	t.Helper()
	h.send(t, discord.Message{ChannelID: ch, Author: discord.User{ID: user}})
}

// send sends msg through the chain step, which must pass.
func (h *harness) send(t *testing.T, msg discord.Message) {
	t.Helper()
	h.sendClaimed(t, msg, "")
}

func (h *harness) sendClaimed(t *testing.T, msg discord.Message, claimed string) {
	t.Helper()
	v, err := h.m.OnMessage(t.Context(), &core.Message{Event: discordtest.GuildMessage(h.client, msg), Claimed: claimed})
	if err != nil || v != core.Pass {
		t.Fatalf("OnMessage = %v, %v; want Pass, nil", v, err)
	}
}

// entry is user's buffer entry.
func (h *harness) entry(user snowflake.ID) (entry, bool) {
	h.m.buf.mu.Lock()
	defer h.m.buf.mu.Unlock()
	e, ok := h.m.buf.m[user]
	return e, ok
}

// noticeText is every embed's title and description of the posts to the mod log, joined.
func noticeText(posts []sentPost) string {
	var b strings.Builder
	for _, p := range posts {
		for i := range p.post.Embeds {
			b.WriteString(p.post.Embeds[i].Title + "\n" + p.post.Embeds[i].Description + "\n")
		}
	}
	return b.String()
}
