package antispam

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/banlock"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/dropnote"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/memsize"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
)

// The byte bound from the module's side (ADR 0014 G9c): what each action is charged, delete
// batches growing and releasing, and the design raid. These run the module on fakes, without a
// database, so a raid of a thousand bans fits a synctest bubble.

// releasedTwice counts the action queue's released-twice errors.
func (l *logRecorder) releasedTwice() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for i := range l.records {
		if l.records[i].Message == "action queue bytes released twice" {
			n++
		}
	}
	return n
}

// queueBytes is the action queue's byte counter.
func queueBytes(q *actionq.Queue) int64 { return q.Stats().Bytes }

// dropState is what the action queue has counted of its drops.
type dropState struct {
	dropped, protected int64
	why, protWhy       string
}

func drops(q *actionq.Queue) dropState {
	st := q.Stats()
	return dropState{st.Dropped, st.Protected, st.Reason, st.ProtectedReason}
}

var errNoDB = errors.New("no database in this test")

// nopDB fails every statement at once: the actions' hit rows are only logged.
type nopDB struct{}

func (nopDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errNoDB
}
func (nopDB) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, errNoDB }
func (nopDB) QueryRow(context.Context, string, ...any) pgx.Row        { return errRow{} }

type errRow struct{}

func (errRow) Scan(...any) error { return errNoDB }

// nopCases opens every case as case 1 and posts nothing.
type nopCases struct{}

func (nopCases) Create(context.Context, db.DBTX, cases.New) (cases.Case, error) {
	return cases.Case{ID: 1}, nil
}
func (nopCases) Post(context.Context, int64, logpost.Post) {}
func (nopCases) SendDM(context.Context, snowflake.ID, cases.DMClass, discord.Embed) cases.DM {
	return cases.DMSent
}

type nopPoster struct{}

func (nopPoster) Enqueue(context.Context, snowflake.ID, logpost.Post) {}

// fakeREST is Discord for these tests: ban, bulk, member, timeout and del, when set, decide
// those calls (GetMember is a 10007 without member). It records the users of successful bans and, in
// order, each ban and member fetch as "<method> <user>" when it is made.
type fakeREST struct {
	ban    func(ctx context.Context) error
	bulk   func(ctx context.Context) error
	member func(ctx context.Context, userID snowflake.ID) (*discord.Member, error)
	// timeout and del decide UpdateMember and DeleteMessage (G3c's route tests).
	timeout func(ctx context.Context) error
	del     func(ctx context.Context) error

	mu      sync.Mutex
	deleted []snowflake.ID
	banned  []snowflake.ID
	calls   []string
	bulks   int // BulkDeleteMessages calls, failed ones included
	dels    int // DeleteMessage calls, failed ones included
}

func (f *fakeREST) bulkCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bulks
}

func (f *fakeREST) delCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dels
}

func (f *fakeREST) note(method string, userID snowflake.ID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, method+" "+userID.String())
}

func (f *fakeREST) AddBan(_, userID snowflake.ID, _ time.Duration, opts ...rest.RequestOpt) error {
	f.note(discordtest.MethodAddBan, userID)
	if f.ban != nil {
		if err := f.ban(discordtest.RequestContext(opts)); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.banned = append(f.banned, userID)
	return nil
}

func (*fakeREST) GetBan(snowflake.ID, snowflake.ID, ...rest.RequestOpt) (*discord.Ban, error) {
	return nil, discordtest.ErrUnknownBan
}

func (*fakeREST) DeleteBan(snowflake.ID, snowflake.ID, ...rest.RequestOpt) error { return nil }

func (f *fakeREST) UpdateMember(_, userID snowflake.ID, _ discord.MemberUpdate, opts ...rest.RequestOpt) (*discord.Member, error) {
	if f.timeout != nil {
		f.note(discordtest.MethodUpdateMember, userID)
		if err := f.timeout(discordtest.RequestContext(opts)); err != nil {
			return nil, err
		}
	}
	return &discord.Member{}, nil
}

func (f *fakeREST) DeleteMessage(_, messageID snowflake.ID, opts ...rest.RequestOpt) error {
	f.mu.Lock()
	f.dels++
	f.mu.Unlock()
	if f.del != nil {
		if err := f.del(discordtest.RequestContext(opts)); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, messageID)
	return nil
}

func (f *fakeREST) BulkDeleteMessages(_ snowflake.ID, ids []snowflake.ID, opts ...rest.RequestOpt) error {
	f.mu.Lock()
	f.bulks++
	f.mu.Unlock()
	if f.bulk != nil {
		if err := f.bulk(discordtest.RequestContext(opts)); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, ids...)
	return nil
}

func (f *fakeREST) GetMember(_, userID snowflake.ID, opts ...rest.RequestOpt) (*discord.Member, error) {
	f.note(discordtest.MethodGetMember, userID)
	if f.member == nil {
		return nil, discordtest.ErrUnknownMember
	}
	return f.member(discordtest.RequestContext(opts), userID)
}

// The notice's calls: these tests never start its job.

func (*fakeREST) CreateMessage(snowflake.ID, discord.MessageCreate, ...rest.RequestOpt) (*discord.Message, error) {
	return nil, errors.New("fakeREST: CreateMessage")
}

func (*fakeREST) UpdateMessage(snowflake.ID, snowflake.ID, discord.MessageUpdate, ...rest.RequestOpt) (*discord.Message, error) {
	return nil, errors.New("fakeREST: UpdateMessage")
}

func (*fakeREST) GetMessage(snowflake.ID, snowflake.ID, ...rest.RequestOpt) (*discord.Message, error) {
	return nil, errors.New("fakeREST: GetMessage")
}

func (*fakeREST) GetMessages(snowflake.ID, snowflake.ID, snowflake.ID, snowflake.ID, int, ...rest.RequestOpt) ([]discord.Message, error) {
	return nil, errors.New("fakeREST: GetMessages")
}

func (f *fakeREST) deletedIDs() []snowflake.ID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.deleted)
}

func (f *fakeREST) bannedIDs() []snowflake.ID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.banned)
}

func (f *fakeREST) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// fakeModule is the module on fakes, its honeypot banning, on now: time.Now inside a synctest
// bubble (the bubble's clock), clock outside, where the real clock would leave the test messages'
// IDs behind. size replaces the estimate unless nil.
func fakeModule(r *fakeREST, size func(any) int64, now func() time.Time) (*Module, *logRecorder) {
	m, logs, _ := fakeModuleClient(r, size, now)
	return m, logs
}

// fakeModuleClient is fakeModule, also returning the client whose caches the module reads.
func fakeModuleClient(r *fakeREST, size func(any) int64, now func() time.Time) (*Module, *logRecorder, *bot.Client) {
	c := discordtest.Client(&discordtest.Rest{})
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: guildID, OwnerID: ownerID}})
	c.Caches.AddRole(discord.Role{ID: staffRole, GuildID: guildID})
	c.Caches.AddRole(discord.Role{ID: plainRole, GuildID: guildID, Permissions: discord.PermissionSendMessages})
	logs := &logRecorder{}
	settings := core.Fixed(Settings{
		HoneypotChannel: honeypotCh, HoneypotAction: ActionBan, HoneypotDeleteSpan: time.Hour,
		Dup: DupConfig{Channels: 3, Copies: 5, Window: time.Minute}, DupMinTextLen: 10, DupTimeout: 10 * time.Minute,
	})
	// No printer: these tests never start the notice's job.
	m := New(Deps{
		GuildID: guildID, Settings: settings, Shared: core.Fixed(core.Shared{}), LogChannels: noLogs, Locales: i18ntest.Fixed{},
		Access: testAccess(staffRole), DB: nopDB{}, Cases: nopCases{}, REST: r, Caches: c.Caches, Self: c, BanLocks: banlock.New(),
		Posts: nopPoster{}, Would: &shadowlogtest.Log{}, Now: now, Log: slog.New(logs),
	})
	m.readWait = 0
	if size != nil {
		m.size = size
	}
	return m, logs, c
}

// shapeSize stubs the estimate: shape bytes for a message or a pending delete (which holds one),
// nothing for the rest, so an action is charged the shape plus its fixed parts.
func shapeSize(shape int64) func(any) int64 {
	return func(v any) int64 {
		switch v.(type) {
		case discord.Message, pendingDelete:
			return shape
		}
		return 0
	}
}

// hit sends message n of user to the honeypot through the chain step.
func hit(tb testing.TB, m *Module, n int, user snowflake.ID) {
	tb.Helper()
	ev := discordtest.GuildMessage(nil, messageFrom(n, user, honeypotCh, spamText))
	if _, err := m.OnMessage(tb.Context(), &core.Message{Event: ev}); err != nil {
		tb.Fatal(err)
	}
}

const (
	stub          = 1000
	stubBan       = stub + actionOverhead // the message; the sender is stubbed to 0
	stubDelete    = stub + deleteRefsCharge
	stubBatchItem = stubDelete + actionOverhead
)

// TestDeleteBatchCharges: a delete joining a batch is charged, refs capacity included; a refused
// charge drops only that delete, as one low unit; the batch's charges are held until deleteAll
// returns, then released once.
func TestDeleteBatchCharges(t *testing.T) {
	t.Parallel()
	banHeld, openBan := make(chan struct{}), make(chan struct{})
	bulkHeld, openBulk := make(chan struct{}), make(chan struct{})
	r := &fakeREST{
		ban:  func(context.Context) error { close(banHeld); <-openBan; return nil },
		bulk: func(context.Context) error { close(bulkHeld); <-openBulk; return nil },
	}
	m, logs := fakeModule(r, func(any) int64 { return stub }, clock)
	// The ban, the batch and one more delete fit the low share; the third delete doesn't.
	m.queue = newActionQueue(m.now, 2*(stub+stub+actionOverhead+stubBatchItem+stubDelete+stubDelete/2), nil, nil, m.log)
	startQueue(t, m.queue)
	hit(t, m, 1, userID)
	waitFor(t, banHeld, "the ban")
	const ban = stub + stub + actionOverhead // message and sender, each stubbed
	if got := queueBytes(m.queue); got != ban {
		t.Fatalf("bytes with the ban running = %d, want %d", got, ban)
	}
	for n := 2; n <= 4; n++ { // repeats: a batch, a delete joining it, one refused
		hit(t, m, n, userID)
	}
	if got, want := queueBytes(m.queue), ban+stubBatchItem+stubDelete; got != want {
		t.Errorf("bytes with the batch = %d, want %d", got, want)
	}
	if d := drops(m.queue); d.dropped != 1 || d.protected != 0 || d.why != "low-priority share full" {
		t.Errorf("drops = %+v, want the third delete at the low share", d)
	}
	close(openBan)
	waitFor(t, bulkHeld, "the batch's bulk delete")
	if got, want := queueBytes(m.queue), stubBatchItem+stubDelete; got != want {
		t.Errorf("bytes during deleteAll = %d, want the batch and its charge, %d", got, want)
	}
	close(openBulk)
	waitFor(t, m.queue.Settled(), "idle queue")
	if got := queueBytes(m.queue); got != 0 || logs.releasedTwice() != 0 {
		t.Errorf("bytes after the batch = %d (released twice %d), want 0", got, logs.releasedTwice())
	}
	if got, want := r.deletedIDs(), []snowflake.ID{messageID(2), messageID(3)}; !slices.Equal(got, want) {
		t.Errorf("deleted = %v, want %v: the refused delete stays", got, want)
	}
}

// panickingSettings is a settings source that panics, so deleteAll does.
type panickingSettings struct{}

func (panickingSettings) Current() Settings {
	panic("settings") //nolint:forbidigo // the panic deleteAll must survive
}

// TestDeleteBatchReleases: a batch's charges are released once when deleteAll panics and once
// when the batch is dropped.
func TestDeleteBatchReleases(t *testing.T) {
	t.Parallel()
	queueBatch := func(t *testing.T) (*Module, *logRecorder) {
		t.Helper()
		m, logs := fakeModule(&fakeREST{}, func(any) int64 { return stub }, clock)
		for n := 1; n <= 3; n++ { // the queue isn't started: the batch waits
			m.queueDelete(t.Context(), userID, testDelete(n, honeypotCh, honeypotReason))
		}
		if got, want := queueBytes(m.queue), stubBatchItem+2*stubDelete; got != want {
			t.Fatalf("bytes = %d, want %d", got, want)
		}
		return m, logs
	}
	t.Run("deleteAll panics", func(t *testing.T) {
		t.Parallel()
		m, logs := queueBatch(t)
		m.settings = panickingSettings{}
		if err := m.queue.Drain(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := queueBytes(m.queue); got != 0 || logs.releasedTwice() != 0 {
			t.Errorf("bytes = %d (released twice %d), want 0", got, logs.releasedTwice())
		}
		if logs.errors() != 1 {
			t.Errorf("errors = %d, want the panic's", logs.errors())
		}
	})
	t.Run("dropped", func(t *testing.T) {
		t.Parallel()
		m, logs := queueBatch(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := m.queue.Drain(ctx); err == nil {
			t.Error("drain = nil, want the batch abandoned")
		}
		if d := drops(m.queue); d.dropped != 3 || d.protected != 0 || d.why != "shutdown" {
			t.Errorf("drops = %+v, want the batch's 3 deletes at shutdown, low", d)
		}
		if got := queueBytes(m.queue); got != 0 || logs.releasedTwice() != 0 {
			t.Errorf("bytes = %d (released twice %d), want 0", got, logs.releasedTwice())
		}
	})
}

// TestDeleteBatchConcurrent: deletes for a few members queued from several goroutines against a
// running queue, batches charged, refused, run and closed while they grow; after drain the counter
// is 0 and no release came twice.
func TestDeleteBatchConcurrent(t *testing.T) {
	t.Parallel()
	r := &fakeREST{}
	m, logs := fakeModule(r, func(any) int64 { return stub }, clock)
	m.queue = newActionQueue(m.now, 200*stubBatchItem, nil, nil, m.log) // the low share refuses some joins
	endJob := startQueue(t, m.queue)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			for i := range 300 {
				member := userID + snowflake.ID(i%3)
				m.queueDelete(t.Context(), member, testDelete(g*1000+i+1, honeypotCh, honeypotReason))
			}
		})
	}
	wg.Wait()
	endJob()
	if err := m.queue.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := queueBytes(m.queue); got != 0 || logs.releasedTwice() != 0 {
		t.Errorf("bytes after drain = %d (released twice %d), want 0", got, logs.releasedTwice())
	}
	d := drops(m.queue)
	t.Logf("deleted %d, dropped %d", len(r.deletedIDs()), d.dropped)
	if d.dropped == 0 || len(r.deletedIDs()) == 0 || len(r.deletedIDs())+int(d.dropped) != 8*300 {
		t.Errorf("deleted %d and dropped %d, want both and all %d accounted for", len(r.deletedIDs()), d.dropped, 8*300)
	}
	m.delMu.Lock()
	defer m.delMu.Unlock()
	if len(m.deletes) != 0 {
		t.Errorf("open batches after drain: %d", len(m.deletes))
	}
}

// raidStats is what a raid left: drops per reason, low and protected, the counter's peak, and
// the raiders whose ban was dropped and not queued again after.
type raidStats struct {
	low, protected map[string]int64
	peak           int64
	left           map[snowflake.ID]bool
}

// honeypotToken is user's honeypot claim token, 0 if none: a new one means a ban was queued.
func honeypotToken(m *Module, user snowflake.ID) uint64 {
	m.recent.mu.Lock()
	defer m.recent.mu.Unlock()
	if u := m.recent.users[user]; u != nil {
		return u.honeypot.token
	}
	return 0
}

// banBucket is the server's ban bucket: one ban at a time, each taking a second.
func banBucket() func(ctx context.Context) error {
	bucket := make(chan struct{}, 1)
	return func(ctx context.Context) error {
		select {
		case bucket <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		defer func() { <-bucket }()
		select {
		case <-time.After(time.Second):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// raid has raiders post perRaider honeypot messages each, one raider every gap, and counts
// what each message's step dropped.
func raid(t *testing.T, m *Module, raiders, perRaider int, gap time.Duration) raidStats {
	t.Helper()
	st := raidStats{low: map[string]int64{}, protected: map[string]int64{}, left: map[snowflake.ID]bool{}}
	for i := range raiders {
		user := snowflake.ID(1215000000000100000 + i)
		for j := range perRaider {
			before, token := drops(m.queue), honeypotToken(m, user)
			hit(t, m, i*perRaider+j+1, user)
			after := drops(m.queue)
			if n := after.protected - before.protected; n > 0 {
				st.protected[after.protWhy] += n
				st.left[user] = true
			} else if now := honeypotToken(m, user); now != 0 && now != token {
				delete(st.left, user) // their ban queued again: admitted
			}
			if n := (after.dropped - after.protected) - (before.dropped - before.protected); n > 0 {
				st.low[after.why] += n
			}
			st.peak = max(st.peak, queueBytes(m.queue))
		}
		time.Sleep(gap)
	}
	return st
}

func sum(m map[string]int64) int64 {
	var n int64
	for _, v := range m {
		n += v
	}
	return n
}

// TestRaidBytes: the design raid at the measured shapes, bans at one a second (ADR 0014
// G9c).
func TestRaidBytes(t *testing.T) {
	t.Parallel()
	const kib = 1 << 10
	t.Run("once each at 523 KiB", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			m, logs := fakeModule(&fakeREST{ban: banBucket()}, shapeSize(523*kib), time.Now)
			startQueue(t, m.queue)
			start := time.Now()
			st := raid(t, m, 1000, 1, 60*time.Millisecond)
			if sum(st.low)+sum(st.protected) != 0 || st.peak >= actionQueueBytes {
				t.Errorf("drops %v %v, peak %d MiB; want none, under 512 MiB", st.low, st.protected, st.peak>>20)
			}
			if state, detail, _ := healthtest.Queue(t, m.queue); state != core.StateDegraded || !strings.HasPrefix(detail, "Busy: ") {
				t.Errorf("health after the minute = %v %q, want Degraded by the backlog", state, detail)
			}
			<-m.queue.Settled()
			took := time.Since(start)
			t.Logf("peak %d MiB, empty after %v", st.peak>>20, took)
			if took < 990*time.Second || took > 1010*time.Second || queueBytes(m.queue) != 0 || logs.releasedTwice() != 0 {
				t.Errorf("empty after %v with %d bytes; want ~1000 s and 0", took, queueBytes(m.queue))
			}
		})
	})
	t.Run("two repeats each at 194 KiB", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			m, _ := fakeModule(&fakeREST{ban: banBucket()}, shapeSize(194*kib), time.Now)
			startQueue(t, m.queue)
			st := raid(t, m, 1000, 3, 60*time.Millisecond)
			t.Logf("low drops %v, protected drops %v, peak %d MiB", st.low, st.protected, st.peak>>20)
			if st.low["low-priority share full"] == 0 || len(st.low) != 1 {
				t.Errorf("low drops %v, want them all at the low share", st.low)
			}
			if st.protected["queue full"] == 0 || len(st.protected) != 1 {
				t.Errorf("protected drops %v, want them all at queue full: the count binds", st.protected)
			}
		})
	})
	t.Run("two repeats each at 523 KiB", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			m, logs := fakeModule(&fakeREST{ban: banBucket()}, shapeSize(523*kib), time.Now)
			posts := &recordingPoster{}
			m.posts, m.shared = posts, core.Fixed(core.Shared{Logs: core.LogChannels{Mod: alertCh}})
			startQueue(t, m.queue)
			st := raid(t, m, 1000, 3, 60*time.Millisecond)
			t.Logf("low drops %v, protected drops %v, peak %d MiB", st.low, st.protected, st.peak>>20)
			if st.low["low-priority share full"] == 0 || len(st.low) != 1 {
				t.Errorf("low drops %v, want them all at the low share", st.low)
			}
			if st.protected["queue bytes full"] == 0 || len(st.protected) != 1 {
				t.Errorf("protected drops %v, want them all at queue bytes full: the bytes bind", st.protected)
			}
			if st.peak > actionQueueBytes {
				t.Errorf("peak %d, past the bound", st.peak)
			}
			// The notice (ADR 0014 G5b): one post once the period closes, a minute after the
			// raid's last drop, naming the raiders left, not the units.
			time.Sleep(dropnote.Quiet)
			synctest.Wait()
			firsts := posts.firsts()
			units := sum(st.protected)
			t.Logf("%d raiders left of %d units dropped", len(st.left), units)
			if len(firsts) != 1 || len(firsts[0].post.Embeds) != 1 {
				t.Fatalf("notices = %d, want one with one embed", len(firsts))
			}
			want := fmt.Sprintf("Actions dropped for %d members", len(st.left))
			if got := firsts[0].post.Embeds[0].Title; got != want || int64(len(st.left)) >= units {
				t.Errorf("title %q, want %q (fewer than the %d units)", got, want, units)
			}
			w := logs.warnings("members with dropped actions")
			if len(w) != 1 || w[0]["members"] != strconv.Itoa(len(st.left)) || w[0]["reason"] != "queue bytes full" {
				t.Errorf("warnings = %v, want one for %d members at queue bytes full", w, len(st.left))
			}
			for id := range strings.FieldsSeq(w[0]["ids"]) {
				if n, _ := snowflake.Parse(id); !st.left[n] {
					t.Errorf("listed %s, not a raider left", id)
				}
			}
		})
	})
}

// TestOutageBytes: Discord holding every call. A held call failed at once (a timeout) pauses the
// ban route (ADR 0014 G3): the rest stay held with their claims and bytes, so the queue fills
// and drops what comes in at its bound. One that blocks keeps the counter at the bound and drops
// what comes in.
func TestOutageBytes(t *testing.T) {
	t.Parallel()
	const shape = 523 << 10
	// Before G3c every ban failed and released its claim and bytes, so nothing was dropped; now
	// at most 8 fail before the route pauses, and the held bans fill the queue's 1000 slots.
	t.Run("deadline at once", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			r := &fakeREST{ban: func(context.Context) error {
				return fmt.Errorf("error locking bucket in rest client: %w", context.DeadlineExceeded)
			}}
			m, logs := fakeModule(r, shapeSize(shape), time.Now)
			endJob := startQueue(t, m.queue)
			const raiders = 1200
			st := raid(t, m, raiders, 1, 10*time.Millisecond)
			synctest.Wait()
			failed := failedActions(t, m)
			if failed < 5 || failed > 8 || len(r.callLog()) != failed {
				t.Errorf("%d bans failed of %d made, want 5 to 8 before the route paused", failed, len(r.callLog()))
			}
			if got, want := st.protected["queue full"], int64(raiders-actionQueueSize-failed); got != want || len(st.protected) != 1 {
				t.Errorf("drops %v, want %d at queue full: the held bans keep their slots", st.protected, want)
			}
			if got := queueBytes(m.queue); got >= actionQueueBytes || got < actionQueueSize*(shape+actionOverhead) {
				t.Errorf("bytes %d, want the 1000 held bans' under the bound", got)
			}
			if _, ok := m.recent.claimHoneypot(1215000000000100000, time.Now()); !ok {
				t.Error("a failed ban kept its claim")
			}
			if _, ok := m.recent.claimHoneypot(1215000000000100000+raiders/2, time.Now()); ok {
				t.Error("a held ban released its claim")
			}
			endJob()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err := m.queue.Drain(ctx); err == nil || !strings.HasPrefix(err.Error(), "routes paused (ban); ") {
				t.Errorf("drain = %v, want the held bans dropped for the paused route", err)
			}
			if got := queueBytes(m.queue); got != 0 || logs.releasedTwice() != 0 {
				t.Errorf("bytes after drain = %d, want 0", got)
			}
		})
	})
	t.Run("calls block", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			r := &fakeREST{ban: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }}
			m, logs := fakeModule(r, shapeSize(shape), time.Now)
			endJob := startQueue(t, m.queue)
			st := raid(t, m, 1200, 1, 10*time.Millisecond)
			got := queueBytes(m.queue)
			t.Logf("protected drops %v, bytes %d MiB", st.protected, got>>20)
			if st.protected["queue bytes full"] == 0 || st.peak > actionQueueBytes || got < actionQueueBytes-2*(shape+actionOverhead) {
				t.Errorf("drops %v, bytes %d, peak %d; want drops at the bytes and the counter at the bound", st.protected, got, st.peak)
			}
			endJob()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err := m.queue.Drain(ctx); err == nil {
				t.Error("drain = nil, want the backlog abandoned")
			}
			if got := queueBytes(m.queue); got != 0 || logs.releasedTwice() != 0 {
				t.Errorf("bytes after drain = %d, want 0", got)
			}
		})
	})
}

// worstMessage is the corpus's worst message event (ADR 0014 G9), decoded.
func worstMessage(tb testing.TB, seed uint64) discord.Message {
	tb.Helper()
	return discordtest.DecodeMessage(tb, discordtest.NewCorpus(seed).EmbedReply(1))
}

// TestWorstItems: every action built from the corpus's worst message is under 1/100 of the low
// limit, a full batch of them under 1/4, and no part reaches the walker's visit budget.
func TestWorstItems(t *testing.T) {
	t.Parallel()
	m, _ := fakeModule(&fakeREST{}, nil, clock)
	msg := worstMessage(t, 1)
	who := sender{User: msg.Author, Member: msg.Member}
	refs := make([]MessageRef, 25)
	channels := make([]snowflake.ID, 25)
	for i := range refs {
		refs[i] = MessageRef{ChannelID: snowflake.ID(i + 1), MessageID: snowflake.ID(i + 100)}
		channels[i] = snowflake.ID(i + 1)
	}
	keys := MessageKeys(contentOf(msg), nil, 10)
	v := Verdict{Triggered: true, Key: keys[0], Channels: channels, Messages: refs}
	run := dupRun{token: 1, reason: dupReason(v, DupConfig{Channels: 25, Window: time.Hour})}
	d := pendingDelete{guildID: guildID, who: who, msg: msg, reason: honeypotReason, honeypot: true, what: "worst"}
	if deleteRefsCharge != 1584 {
		t.Errorf("deleteRefsCharge = %d, want 1584 (two 792 B pendingDelete structs, the sender flags of ADR 0014 G2 included)", deleteRefsCharge)
	}
	const low = actionQueueBytes / 2 // actionq keeps half the bytes from low-priority items
	items := map[string]int64{
		"honeypot":   m.sizeOf(msg, who),
		"duplicates": m.sizeOf(msg, who, v, run),
		"deletes":    m.size(d) + deleteRefsCharge + actionOverhead,
	}
	for name, size := range items {
		t.Logf("%-10s %6.1f KiB", name, float64(size)/(1<<10))
		if size >= low/100 {
			t.Errorf("%s: %d B, want under 1/100 of the low limit (%d)", name, size, low/100)
		}
	}
	batch := items["deletes"] + (maxDeleteBatch-1)*(m.size(d)+deleteRefsCharge)
	t.Logf("full batch %.1f MiB", float64(batch)/(1<<20))
	if batch >= low/4 {
		t.Errorf("full batch: %d B, want under 1/4 of the low limit (%d)", batch, low/4)
	}
	sizer := memsize.New()
	for _, part := range []any{msg, who, v, run, d} {
		if n := sizer.Visits(part); n >= memsize.MaxVisits {
			t.Errorf("%T: %d visits, reaches the budget", part, n)
		}
	}
}
