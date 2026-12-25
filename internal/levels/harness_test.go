package levels

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/posthere/postheretest"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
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
	weeks   map[snowflake.ID]weekXP
	styles  map[snowflake.ID]style
	landed  []int64 // the batches committed, in order
	txs     int     // transactions begun
	faults  []fault
	adds    int // AddXP statements committed
	rowsAdd int // rows they wrote
	// rewards are level_roles; syncs level_role_syncs, which committed level-ups merge into.
	rewards []reward
	syncs   map[snowflake.ID]*fakeSync
}

// weekXP is a row's week.
type weekXP struct {
	week week
	xp   int64
}

// fakeSync is one level_role_syncs row.
type fakeSync struct {
	full     bool
	from     int
	attempts int
	gen      int64
	due      time.Time
}

func newFakeDB() *fakeDB {
	return &fakeDB{
		xp: map[snowflake.ID]int64{}, msgs: map[snowflake.ID]int64{}, weeks: map[snowflake.ID]weekXP{},
		syncs: map[snowflake.ID]*fakeSync{}, styles: map[snowflake.ID]style{},
	}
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
		switch wk := f.weeks[r.user]; {
		case r.xp == 0 || r.week < wk.week:
		case r.week == wk.week:
			f.weeks[r.user] = weekXP{r.week, wk.xp + int64(r.xp)}
		default:
			f.weeks[r.user] = weekXP{r.week, int64(r.xp)}
		}
	}
	f.adds += tx.adds
	f.rowsAdd += len(tx.rows)
	for _, u := range tx.ups {
		f.mergeLocked(u.user, false, u.from, u.level)
	}
	f.mu.Unlock()
	if ft == faultCommit {
		return errDown
	}
	return nil
}

// mergeLocked merges a sync for user into syncs as the queries do: a level-up from from to level
// only when a reward lies in (from, level]; the lower from, a full sync winning; due now; gen
// bumped. f.mu must be held.
func (f *fakeDB) mergeLocked(user snowflake.ID, full bool, from, level int) {
	if !full && !slices.ContainsFunc(f.rewards, func(r reward) bool { return r.level > from && r.level <= level }) {
		return
	}
	s, ok := f.syncs[user]
	if !ok {
		f.syncs[user] = &fakeSync{full: full, from: from, due: time.Now()}
		return
	}
	s.full = s.full || full
	s.from = min(s.from, from)
	s.attempts, s.due = 0, time.Now()
	s.gen++
}

// setRewards sets level_roles.
func (f *fakeDB) setRewards(rs ...reward) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rewards = rs
}

// merge merges a sync for user, as a flush, a rejoin or a resync would.
func (f *fakeDB) merge(user snowflake.ID, full bool, from int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mergeLocked(user, full, from, MaxLevel)
}

// sync is user's level_role_syncs row; ok false without one.
func (f *fakeDB) sync(user snowflake.ID) (fakeSync, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.syncs[user]
	if !ok {
		return fakeSync{}, false
	}
	return *s, true
}

// fakeTx stages one transaction.
type fakeTx struct {
	ups     []levelUp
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

func (t *fakeTx) queueLevelUps(ctx context.Context, ups []levelUp) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if !slices.IsSortedFunc(ups, func(a, b levelUp) int { return cmp.Compare(a.user, b.user) }) {
		return 0, errors.New("level-ups not sorted by user")
	}
	t.ups = append(t.ups, ups...)
	t.db.mu.Lock()
	defer t.db.mu.Unlock()
	var n int64
	for _, u := range ups {
		if slices.ContainsFunc(t.db.rewards, func(r reward) bool { return r.level > u.from && r.level <= u.level }) {
			n++
		}
	}
	return n, nil
}

// fakeRoles is rolesDB over a fakeDB's rewards, syncs and stored XP, recording its statements.
type fakeRoles struct {
	db *fakeDB

	mu      sync.Mutex
	err     error // every call fails with it
	dues    int   // dueSyncs calls
	deletes []string
	backoff []time.Duration
	// beforeWrite, when set, runs before a delete or back-off is applied; beforeState before
	// syncState reads, with the member.
	beforeWrite func()
	beforeState func(user snowflake.ID)
}

func newFakeRoles(db *fakeDB) *fakeRoles { return &fakeRoles{db: db} }

// setBeforeWrite sets beforeWrite.
func (r *fakeRoles) setBeforeWrite(fn func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.beforeWrite = fn
}

// stats are the dueSyncs calls, and the deletes and back-offs applied.
func (r *fakeRoles) stats() (dues, deletes, backoffs int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.dues, len(r.deletes), len(r.backoff)
}

func (r *fakeRoles) fail() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

func (r *fakeRoles) dueSyncs(ctx context.Context, queued []snowflake.ID, limit int) ([]syncRow, error) {
	r.mu.Lock()
	r.dues++
	r.mu.Unlock()
	if err := cmp.Or(ctx.Err(), r.fail()); err != nil {
		return nil, err
	}
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	var out []syncRow
	now := time.Now()
	for u, s := range r.db.syncs {
		if !s.due.After(now) && !slices.Contains(queued, u) {
			out = append(out, syncRow{user: u, full: s.full, from: s.from, attempts: s.attempts, gen: s.gen})
		}
	}
	slices.SortFunc(out, func(a, b syncRow) int { return cmp.Compare(a.user, b.user) })
	return out[:min(len(out), limit)], nil
}

// setBeforeState sets beforeState.
func (r *fakeRoles) setBeforeState(fn func(user snowflake.ID)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.beforeState = fn
}

func (r *fakeRoles) syncState(ctx context.Context, user snowflake.ID) (int64, []reward, error) {
	r.mu.Lock()
	before := r.beforeState
	r.mu.Unlock()
	if before != nil {
		before(user)
	}
	if err := cmp.Or(ctx.Err(), r.fail()); err != nil {
		return 0, nil, err
	}
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	return r.db.xp[user], slices.Clone(r.db.rewards), nil
}

func (r *fakeRoles) rewards(ctx context.Context) ([]reward, error) {
	if err := cmp.Or(ctx.Err(), r.fail()); err != nil {
		return nil, err
	}
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	return slices.Clone(r.db.rewards), nil
}

func (r *fakeRoles) addReward(ctx context.Context, role snowflake.ID, level, limit int) (addOutcome, error) {
	if err := cmp.Or(ctx.Err(), r.fail()); err != nil {
		return addOutcome{}, err
	}
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	if i := slices.IndexFunc(r.db.rewards, func(rw reward) bool { return rw.role == role }); i >= 0 {
		return addOutcome{existing: r.db.rewards[i].level}, nil
	}
	if len(r.db.rewards) >= limit {
		return addOutcome{full: true}, nil
	}
	r.db.rewards = append(r.db.rewards, reward{role: role, level: level})
	slices.SortFunc(r.db.rewards, func(a, b reward) int { return cmp.Or(cmp.Compare(a.level, b.level), cmp.Compare(a.role, b.role)) })
	return addOutcome{}, nil
}

func (r *fakeRoles) removeReward(ctx context.Context, role snowflake.ID) (bool, error) {
	if err := cmp.Or(ctx.Err(), r.fail()); err != nil {
		return false, err
	}
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	n := len(r.db.rewards)
	r.db.rewards = slices.DeleteFunc(r.db.rewards, func(rw reward) bool { return rw.role == role })
	return len(r.db.rewards) < n, nil
}

// resync merges a full sync for every member whose XP reaches the lowest reward, as Resync
// does (the fake keeps no left_at).
func (r *fakeRoles) resync(ctx context.Context, member snowflake.ID) (int64, error) {
	return r.resyncWith(ctx, member, func(user snowflake.ID) { r.db.mergeLocked(user, true, 0, MaxLevel) })
}

// resyncCount counts the members resync would queue, through the same walk.
func (r *fakeRoles) resyncCount(ctx context.Context, member snowflake.ID) (int64, error) {
	return r.resyncWith(ctx, member, func(snowflake.ID) {})
}

func (r *fakeRoles) resyncWith(ctx context.Context, member snowflake.ID, queue func(user snowflake.ID)) (int64, error) {
	if err := cmp.Or(ctx.Err(), r.fail()); err != nil {
		return 0, err
	}
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	if member != 0 {
		queue(member)
		return 1, nil
	}
	if len(r.db.rewards) == 0 {
		return 0, nil
	}
	lowest := slices.MinFunc(r.db.rewards, func(a, b reward) int { return cmp.Compare(a.level, b.level) }).level
	var n int64
	for user, xp := range r.db.xp {
		if xp >= Cum(lowest) {
			queue(user)
			n++
		}
	}
	return n, nil
}

func (r *fakeRoles) outbox(ctx context.Context) (due, retrying int64, err error) {
	if err := cmp.Or(ctx.Err(), r.fail()); err != nil {
		return 0, 0, err
	}
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	now := time.Now()
	for _, s := range r.db.syncs {
		if s.due.After(now) {
			retrying++
		} else {
			due++
		}
	}
	return due, retrying, nil
}

func (r *fakeRoles) write(ctx context.Context, user snowflake.ID, gen int64, apply func(s *fakeSync)) (bool, error) {
	r.mu.Lock()
	before := r.beforeWrite
	r.mu.Unlock()
	if before != nil {
		before()
	}
	if err := cmp.Or(ctx.Err(), r.fail()); err != nil {
		return false, err
	}
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	s, ok := r.db.syncs[user]
	if !ok || s.gen != gen {
		return false, nil
	}
	if apply == nil {
		delete(r.db.syncs, user)
	} else {
		apply(s)
	}
	return true, nil
}

func (r *fakeRoles) deleteSync(ctx context.Context, user snowflake.ID, gen int64) (bool, error) {
	ok, err := r.write(ctx, user, gen, nil)
	if ok {
		r.mu.Lock()
		r.deletes = append(r.deletes, user.String())
		r.mu.Unlock()
	}
	return ok, err
}

func (r *fakeRoles) clearSyncs(ctx context.Context, queued []snowflake.ID) (int64, error) {
	if err := cmp.Or(ctx.Err(), r.fail()); err != nil {
		return 0, err
	}
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	n := len(r.db.syncs)
	maps.DeleteFunc(r.db.syncs, func(u snowflake.ID, _ *fakeSync) bool { return !slices.Contains(queued, u) })
	return int64(n - len(r.db.syncs)), nil
}

func (r *fakeRoles) backOff(ctx context.Context, user snowflake.ID, gen int64, delay time.Duration) (bool, error) {
	ok, err := r.write(ctx, user, gen, func(s *fakeSync) {
		s.attempts++
		s.due = time.Now().Add(delay)
	})
	if ok {
		r.mu.Lock()
		r.backoff = append(r.backoff, delay)
		r.mu.Unlock()
	}
	return ok, err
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

// testLocales is i18ntest.Fixed with no command description localisations.
type testLocales struct{ i18ntest.Fixed }

func (testLocales) Descriptions(core.Msg) map[discord.Locale]string { return nil }

// fixedLocales gives every output p.
func fixedLocales(p *i18n.Printer) testLocales { return testLocales{i18ntest.Fixed{Printer: p}} }

// rank is rankDB over the fake's stored XP: every member in the server, ranked as the query does.
func (f *fakeDB) rank(_ context.Context, user snowflake.ID, w week) (storedRank, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	xp, ok := f.xp[user]
	look, picked := f.styles[user]
	if !ok && !picked {
		return storedRank{}, false, nil
	}
	r := storedRank{xp: xp, messages: f.msgs[user], style: look}
	if wk := f.weeks[user]; wk.week == w {
		r.week = wk.xp
	}
	if xp > 0 {
		r.rank = 1
		for _, o := range f.xp {
			if o > xp {
				r.rank++
			}
		}
	}
	return r, true, nil
}

// pickBackground and pickColor are styleDB; a queued fault fails one.
func (f *fakeDB) pickBackground(_ context.Context, user snowflake.ID, name string) (style, error) {
	return f.pick(user, func(s *style) { s.background = name })
}

func (f *fakeDB) pickColor(_ context.Context, user snowflake.ID, name string) (style, error) {
	return f.pick(user, func(s *style) { s.color = name })
}

func (f *fakeDB) pick(user snowflake.ID, set func(*style)) (style, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.faults) > 0 {
		f.faults = f.faults[1:]
		return style{}, errDown
	}
	s := f.styles[user]
	set(&s)
	f.styles[user] = s
	return s, nil
}

// readBoard is leaderboardDB over the fake's stored XP: every member in the server.
func (f *fakeDB) readBoard(_ context.Context, fn func(r lbReader) error) error {
	f.mu.Lock()
	rows := make(fakeBoard, 0, len(f.xp))
	for u, xp := range f.xp {
		if xp > 0 {
			rows = append(rows, lbRow{user: u, xp: xp, total: xp})
		}
	}
	f.mu.Unlock()
	rows.sort()
	return fn(rows)
}

// readWeek is leaderboardDB over the fake's XP of week w.
func (f *fakeDB) readWeek(_ context.Context, w week, fn func(r pageReader) error) error {
	f.mu.Lock()
	var rows fakeBoard
	for u, wk := range f.weeks {
		if wk.week == w && wk.xp > 0 {
			rows = append(rows, lbRow{user: u, xp: wk.xp, total: f.xp[u]})
		}
	}
	f.mu.Unlock()
	rows.sort()
	return fn(rows)
}

// setWeek gives user xp of week w, out of all they have.
func (f *fakeDB) setWeek(user snowflake.ID, w week, xp int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.weeks[user] = weekXP{w, xp}
}

// fakeBoard is lbReader over rows in the leaderboard's order.
type fakeBoard []lbRow

func (b fakeBoard) sort() {
	slices.SortFunc(b, func(a, c lbRow) int { return cmp.Or(cmp.Compare(c.xp, a.xp), cmp.Compare(a.user, c.user)) })
}

// ahead reports whether a comes before (xp, user) in the leaderboard's order.
func ahead(a lbRow, xp int64, user snowflake.ID) bool {
	return a.xp > xp || (a.xp == xp && a.user < user)
}

func (b fakeBoard) top(_ context.Context, n int) ([]lbRow, error) {
	return slices.Clone(b[:min(n, len(b))]), nil
}

func (b fakeBoard) after(_ context.Context, xp int64, user snowflake.ID, n int) ([]lbRow, error) {
	var out []lbRow
	for _, r := range b {
		if !ahead(r, xp, user) && (r.xp != xp || r.user != user) && len(out) < n {
			out = append(out, r)
		}
	}
	return out, nil
}

func (b fakeBoard) before(_ context.Context, xp int64, user snowflake.ID, n int) ([]lbRow, error) {
	var out []lbRow
	for _, r := range slices.Backward(b) {
		if ahead(r, xp, user) && len(out) < n {
			out = append(out, r)
		}
	}
	return out, nil
}

func (b fakeBoard) bottom(_ context.Context, n int) ([]lbRow, error) {
	out := slices.Clone(b[len(b)-min(n, len(b)):])
	slices.Reverse(out)
	return out, nil
}

func (b fakeBoard) position(_ context.Context, xp int64, user snowflake.ID) (above, tied int64, err error) {
	for _, r := range b {
		switch {
		case r.xp > xp:
			above++
		case r.xp == xp && r.user < user:
			tied++
		}
	}
	return above, tied, nil
}

func (b fakeBoard) of(_ context.Context, ids []snowflake.ID, xp int64, user snowflake.ID, n int) ([]lbEntry, error) {
	var out []lbEntry
	for _, e := range placeRows(b, lbEntry{lbRow: lbRow{xp: -1}}) {
		if slices.Contains(ids, e.user) && !ahead(e.lbRow, xp, user) && (e.xp != xp || e.user != user) && len(out) < n {
			out = append(out, e)
		}
	}
	return out, nil
}

func (fakeBoard) messages(context.Context, []snowflake.ID) (map[snowflake.ID]int64, error) {
	return map[snowflake.ID]int64{}, nil
}

// harness is a module over fakes, its clock now (time.Now inside a synctest bubble).
type harness struct {
	files   postheretest.Files // the shown cards, on Discord's CDN
	m       *Module
	db      *fakeDB
	members *fakeMembers
	roles   *fakeRoles
	posts   *fakePosts
	logs    *logs
	would   shadowlogtest.Log
	client  *bot.Client
	rest    *discordtest.Rest
	set     *liveSettings
	global  *fakeGlobal
	draw    *fakeDrawer
	cards   *fakeLook
	people  *fakePeople
	avatars *fakeAvatars
	listing fakeListing
	reports fakeReports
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

// enabled are the defaults with forum exempt.
func enabled() Settings {
	s := DefaultSettings()
	s.ExemptChannels = []snowflake.ID{forum}
	return s
}

// noXPAccess is a real access service with quiet a group's assigned to levels.no_xp.
func noXPAccess(tb testing.TB) scopeChecker {
	tb.Helper()
	return accesstest.New(tb, accesstest.Settings{
		Groups: []accesstest.Group{{ID: "quiet", Name: "Quiet", Roles: []snowflake.ID{quiet}}},
		Scopes: []accesstest.ScopeRecord{{Scope: string(ScopeNoXP), Groups: []string{"quiet"}}},
	}, accesstest.Declaring("levels", Capabilities(), Scopes()))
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
		global: &fakeGlobal{}, draw: &fakeDrawer{}, cards: newFakeLook(),
		people: &fakePeople{known: map[snowflake.ID]people.Person{}}, avatars: &fakeAvatars{},
	}
	h.roles = newFakeRoles(h.db)
	h.rest = &discordtest.Rest{}
	h.client = discordtest.Client(h.rest)
	addThread(t, h.client, thread, forum)
	addThread(t, h.client, threadB, chanA)
	addChannel(t, h.client, chanA)
	addChannel(t, h.client, chanB)
	addChannel(t, h.client, forum)
	// The guild and roles levels.no_xp reads.
	h.client.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID}})
	h.client.Caches.AddRole(discord.Role{ID: quiet, GuildID: discordtest.GuildID})
	h.client.Caches.AddRole(discord.Role{ID: plain, GuildID: discordtest.GuildID})
	h.m = newModule(deps{
		Deps: Deps{
			Settings: h.set, Shared: core.Fixed(core.Shared{Logs: core.LogChannels{Mod: modLog}}), Access: noXPAccess(t),
			GuildID: discordtest.GuildID, Caches: h.client.Caches, Members: &h.listing, REST: h.rest, Self: h.client, Posts: h.posts, Locales: fixedLocales(p),
			Global: h.global, Would: &h.would, People: h.people, Draw: h.draw, Avatars: h.avatars, Look: h.cards, Fixed: h.reports.count,
			PostHere: postheretest.With(t, h.client, fixedLocales(p), &h.files, now), Now: now, Log: slog.New(h.logs),
		},
		db: h.db, members: h.members, roles: h.roles, rank: h.db, board: h.db, styles: h.db, imports: noImports{},
		seed: 1, maxHeld: maxEntries, pageSize: reconcilePage,
	})
	return h
}

// fakeReports is how many issues each member filed that were fixed, and the error of asking.
type fakeReports struct {
	fixed map[snowflake.ID]int
	err   error
}

func (f *fakeReports) count(_ context.Context, member snowflake.ID) (int, error) {
	return f.fixed[member], f.err
}

// fakeListing says that the member list has been read, unless unread is set.
type fakeListing struct{ unread atomic.Bool }

func (f *fakeListing) MembersListed() bool { return !f.unread.Load() }

// noImports is an importDB nothing was imported through; an import fails.
type noImports struct{}

func (noImports) importAmari(context.Context, *AmariFile, ImportOptions) (ImportReport, error) {
	return ImportReport{}, errDown
}
func (noImports) last(context.Context) (*LastImport, error) { return nil, nil } //nolint:nilnil // no import is no error
func (noImports) marked(context.Context, time.Time) error   { return errDown }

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
