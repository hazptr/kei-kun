package antispam

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/banlock"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/shadowlog/shadowlogtest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// The characterisation tests below pin what the module does on Discord and in the database
// for each path. They drive it the way the bot does, through a host's OnEvent (Inline, so each
// event runs to completion) with events built on discordtest.Client, then flush the log posts;
// only newHarness knows how the module is built.

const (
	guildID      = discordtest.GuildID
	ownerID      = snowflake.ID(1215000000000000010)
	userID       = snowflake.ID(1215000000000000020)
	staffRole    = snowflake.ID(1215000000000000030)
	modRole      = snowflake.ID(1215000000000000031) // moderator permissions, not a staff role
	plainRole    = snowflake.ID(1215000000000000032)
	adminRole    = snowflake.ID(1215000000000000033) // grants Administrator
	exemptRole   = snowflake.ID(1215000000000000034) // anti-spam exempt, not staff
	honeypotCh   = snowflake.ID(1215000000000000040)
	chanA        = snowflake.ID(1215000000000000041)
	chanB        = snowflake.ID(1215000000000000042)
	chanC        = snowflake.ID(1215000000000000043)
	alertCh      = snowflake.ID(1215000000000000050)
	alertRole    = snowflake.ID(1215000000000000060)
	otherGuildID = snowflake.ID(1215000000000000070)
	username     = "spam_bot"
)

// sentAt is when test message n was sent: n seconds after a fixed time. Message IDs carry it.
func sentAt(n int) time.Time {
	return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).Add(time.Duration(n) * time.Second)
}

// messageID returns the ID of test message n.
func messageID(n int) snowflake.ID { return snowflake.New(sentAt(n)) }

// clock is the module's clock in tests: a fixed time after every test message.
func clock() time.Time { return time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC) }

// Config is the tests' view of what configures the module: newHarness splits it into the
// module's Settings, the shared settings and the host's guild.
type Config struct {
	GuildID    snowflake.ID
	Shadow     bool
	StaffRoles []snowflake.ID
	// ExemptRoles are a custom group's, assigned to antispam.exempt besides Staff.
	ExemptRoles []snowflake.ID

	HoneypotChannel    snowflake.ID
	HoneypotAction     Action
	HoneypotDeleteSpan time.Duration
	HoneypotDM         bool // off in baseConfig: the other tests count the alerts
	// HoneypotNotice: off in baseConfig, so the other tests' channels see no notice.
	HoneypotNotice     bool
	HoneypotNoticeText string
	Locale             string

	Dup           DupConfig
	DupMinTextLen int
	DupTimeout    time.Duration
	AlertChannel  snowflake.ID
	AlertRoleID   snowflake.ID
}

func baseConfig() Config {
	return Config{
		GuildID:            guildID,
		StaffRoles:         []snowflake.ID{staffRole},
		ExemptRoles:        []snowflake.ID{exemptRole},
		HoneypotChannel:    honeypotCh,
		HoneypotAction:     ActionBan,
		HoneypotDeleteSpan: 24 * time.Hour,
		Dup:                DupConfig{Channels: 3, Copies: 5, Window: time.Minute},
		DupMinTextLen:      10,
		DupTimeout:         10 * time.Minute,
		AlertChannel:       alertCh,
		AlertRoleID:        alertRole,
	}
}

type harness struct {
	svc    *dispatcher
	rest   *discordtest.Rest
	gates  *gatedRest // the module's REST: h.rest, with calls held at a gate
	live   *liveSettings
	access *accesstest.Doc // the access document: Staff's roles, the exempt group's
	staff  []snowflake.ID
	client *bot.Client
	db     dbtx
	logs   *logRecorder
	clock  *testClock
	would  *shadowlogtest.Log
}

// testClock is the module's clock: clock() until a test moves it on.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// dbtx is what the tests need from the database to inspect and break it.
type dbtx interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// newHarness builds the service on a fresh database, with a guild owned by ownerID and roles
// cached for the staff check. Rest failures are set on h.rest before sending. opts adjust the
// module before the host starts.
func newHarness(tb testing.TB, cfg Config, opts ...func(*Module)) *harness {
	tb.Helper()
	h, m, posts := buildHarness(tb, cfg, opts...)
	h.svc = newDispatcher(tb, cfg.GuildID, m, slog.New(h.logs), posts)
	return h
}

// buildHarness builds the module and everything newHarness returns but the dispatcher.
func buildHarness(tb testing.TB, cfg Config, opts ...func(*Module)) (*harness, *Module, *logpost.Poster) {
	tb.Helper()
	pool := testdb.Pool(tb)
	r := &discordtest.Rest{}
	c := discordtest.Client(r)
	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: guildID, OwnerID: ownerID}})
	c.Caches.AddRole(discord.Role{ID: staffRole, GuildID: guildID})
	c.Caches.AddRole(discord.Role{ID: modRole, GuildID: guildID, Permissions: discord.PermissionManageGuild |
		discord.PermissionBanMembers | discord.PermissionKickMembers | discord.PermissionModerateMembers |
		discord.PermissionManageMessages})
	c.Caches.AddRole(discord.Role{ID: adminRole, GuildID: guildID, Permissions: discord.PermissionAdministrator})
	c.Caches.AddRole(discord.Role{ID: exemptRole, GuildID: guildID})
	c.Caches.AddRole(discord.Role{ID: plainRole, GuildID: guildID, Permissions: discord.PermissionSendMessages})
	logs := &logRecorder{}
	log := slog.New(logs)
	tc := &testClock{t: clock()}
	posts := logpost.New(r, tc.now, log)
	settings := Settings{
		HoneypotChannel: cfg.HoneypotChannel, HoneypotAction: cfg.HoneypotAction, HoneypotDeleteSpan: cfg.HoneypotDeleteSpan,
		HoneypotDM:     cfg.HoneypotDM,
		HoneypotNotice: cfg.HoneypotNotice, HoneypotNoticeText: cfg.HoneypotNoticeText,
		Dup: cfg.Dup, DupMinTextLen: cfg.DupMinTextLen, DupTimeout: cfg.DupTimeout, AlertRoleID: cfg.AlertRoleID,
	}
	shared := core.Shared{Locale: cfg.Locale, Logs: core.LogChannels{Mod: cfg.AlertChannel}}
	gates := &gatedRest{Rest: r}
	would := &shadowlogtest.Log{}
	live := &liveSettings{v: settings}
	doc, acc := liveAccess(tb, cfg.StaffRoles, cfg.ExemptRoles)
	m := New(Deps{
		GuildID: guildID, Settings: live, Shared: core.Fixed(shared), LogChannels: noLogs,
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(tb).Printer()}, Access: acc, DB: pool,
		Cases: cases.NewService(pool, core.Fixed(shared), posts, r, time.Now, log), REST: gates, Caches: c.Caches, Self: c,
		BanLocks: banlock.New(), Posts: posts, Would: would, Now: tc.now, Log: log,
	})
	m.readWait, m.leftTick = 0, time.Hour // the tests run what is due themselves
	if cfg.Shadow {
		m.EnterShadow()
	}
	for _, o := range opts {
		o(m)
	}
	// Registered before the dispatcher's, so it runs after the host's shutdown drained the queue.
	tb.Cleanup(func() { checkObserved(tb, m.queue, gates) })
	return &harness{
		rest:   r,
		gates:  gates,
		live:   live,
		access: doc,
		staff:  cfg.StaffRoles,
		client: c,
		db:     pool,
		logs:   logs,
		clock:  tc,
		would:  would,
	}, m, posts
}

// setExempt makes roles the exempt group's, as an access change does.
func (h *harness) setExempt(roles ...snowflake.ID) {
	h.access.Set(accesstest.InScope(h.staff, ScopeExempt, roles...))
}

// dispatcher delivers events the way the bot does: a host with the module as its only chain
// step, run inline, then the queued actions awaited and the log posts flushed. Cleanup shuts
// the host down, which drains the module, as shutdown does.
type dispatcher struct {
	tb    testing.TB
	m     *Module
	host  *host.Host
	posts []*logpost.Poster
}

func newDispatcher(tb testing.TB, guildID snowflake.ID, m *Module, log *slog.Logger, posts ...*logpost.Poster) *dispatcher {
	tb.Helper()
	h := host.New(host.Config{
		Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(tb).Printer()}, GuildID: guildID,
		Intents: gateway.IntentGuildMessages | gateway.IntentGuilds, Inline: true, Access: hostAccess(tb),
	}, log)
	if err := h.Register(m); err != nil {
		tb.Fatal(err)
	}
	if err := h.Chain(m); err != nil {
		tb.Fatal(err)
	}
	if err := h.Start(tb.Context()); err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		ctx := context.WithoutCancel(tb.Context())
		if err := h.Shutdown(ctx); err != nil { // drains the module (core.Drainer)
			tb.Error(err)
		}
	})
	return &dispatcher{tb: tb, m: m, host: h, posts: posts}
}

// OnEvent runs ev through the host, waits for the actions it queued and sends what they posted.
func (d *dispatcher) OnEvent(ev bot.Event) {
	d.host.OnEvent(ev)
	d.flush()
}

// flush waits until the module's action queue is idle, then sends what the module and its
// cases posted.
func (d *dispatcher) flush() {
	d.tb.Helper()
	select {
	case <-d.m.queue.Settled():
	case <-time.After(30 * time.Second):
		d.tb.Fatal("action queue not idle after 30s")
	}
	for _, p := range d.posts {
		p.Flush(d.tb.Context())
	}
}

// send delivers m as a MESSAGE_CREATE.
func (h *harness) send(m discord.Message) { h.svc.OnEvent(discordtest.GuildMessage(h.client, m)) }

// rejectWrites makes inserts into table fail from now on.
func (h *harness) rejectWrites(tb testing.TB, table string) {
	tb.Helper()
	if _, err := h.db.Exec(tb.Context(),
		`ALTER TABLE `+pgx.Identifier{table}.Sanitize()+` ADD CONSTRAINT test_reject CHECK (false) NOT VALID`); err != nil {
		tb.Fatalf("break %s: %v", table, err)
	}
}

// message is a plain member's message, with a role that makes nobody staff.
func message(n int, channelID snowflake.ID, content string) discord.Message {
	return discord.Message{
		ID:        messageID(n),
		ChannelID: channelID,
		Content:   content,
		Author:    discord.User{ID: userID, Username: username},
		Member:    &discord.Member{RoleIDs: []snowflake.ID{plainRole}},
	}
}

type caseRow struct {
	ID          int64
	Number      int
	Action      string
	TargetID    int64
	ModeratorID int64
	Reason      *string
	Source      string
	ExpiresAt   *time.Time
	LogChannel  *int64
	LogMessage  *int64
	Active      bool
	AuditEntry  *int64
	Extra       string
}

func (h *harness) cases(tb testing.TB) []caseRow {
	tb.Helper()
	rows, err := h.db.Query(tb.Context(), `
		SELECT id, number, action, target_id, moderator_id, reason, source, expires_at,
		       log_channel_id, log_message_id, active, audit_entry_id, extra::text
		FROM cases ORDER BY id`)
	if err != nil {
		tb.Fatalf("read cases: %v", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[caseRow])
	if err != nil {
		tb.Fatalf("read cases: %v", err)
	}
	return out
}

type hitRow struct {
	GuildID     int64
	UserID      int64
	UserTag     string
	Content     string
	Attachments string
	Action      string
	Shadow      bool
	Error       *string
	CaseID      *int64
	AppID       *int64
	DeleteError *string
}

func (h *harness) hits(tb testing.TB) []hitRow {
	tb.Helper()
	rows, err := h.db.Query(tb.Context(), `
		SELECT guild_id, user_id, user_tag, content, attachments::text,
		       action, shadow, error, case_id, app_id, delete_error
		FROM honeypot_hits ORDER BY id`)
	if err != nil {
		tb.Fatalf("read honeypot hits: %v", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[hitRow])
	if err != nil {
		tb.Fatalf("read honeypot hits: %v", err)
	}
	return out
}

// checkEmbed compares got with want; the timestamp must be the clock's.
func checkEmbed(tb testing.TB, got, want discord.Embed) {
	tb.Helper()
	if got.Timestamp == nil || !got.Timestamp.Equal(clock()) {
		tb.Errorf("embed timestamp = %v, want the clock's %v", got.Timestamp, clock())
	}
	got.Timestamp, want.Timestamp = nil, nil
	if !reflect.DeepEqual(got, want) {
		tb.Errorf("embed:\n got %s\nwant %s", embedString(got), embedString(want))
	}
}

func embedString(e discord.Embed) string {
	s := "title=" + e.Title + " color=" + slog.IntValue(e.Color).String() + " desc=" + e.Description
	for _, f := range e.Fields {
		inline := f.Inline != nil && *f.Inline
		s += " | " + f.Name + "=" + f.Value + " inline=" + slog.BoolValue(inline).String()
	}
	return s
}

func strPtr(s string) *string { return &s }

func int64Ptr(n int64) *int64 { return &n }

// logRecorder is a slog handler that keeps the level and message of every record.
type logRecorder struct {
	mu      sync.Mutex
	records []slog.Record
}

func (l *logRecorder) Enabled(context.Context, slog.Level) bool { return true }

func (l *logRecorder) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.records = append(l.records, r)
	return nil
}

func (l *logRecorder) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *logRecorder) WithGroup(string) slog.Handler      { return l }

// count counts the records at level.
func (l *logRecorder) count(level slog.Level) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for i := range l.records {
		if l.records[i].Level == level {
			n++
		}
	}
	return n
}

// find counts the records logged with msg.
func (l *logRecorder) find(msg string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for i := range l.records {
		if l.records[i].Message == msg {
			n++
		}
	}
	return n
}

// errors counts the error-level records.
func (l *logRecorder) errors() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for i := range l.records {
		if l.records[i].Level >= slog.LevelError {
			n++
		}
	}
	return n
}

// gatedRest is the module's REST in tests: discordtest.Rest, except that a method with a gate
// waits for the gate to open (or the call's context to end, failing with its error) before
// the call is made, like a request held on Discord's rate limit that then goes through. It
// counts every call per route for checkObserved.
type gatedRest struct {
	*discordtest.Rest

	mu    sync.Mutex
	gates map[string]*gate
	calls map[actionq.Route]int64
}

// count counts one call of the module's on route.
func (g *gatedRest) count(route actionq.Route) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.calls == nil {
		g.calls = map[actionq.Route]int64{}
	}
	g.calls[route]++
}

// checkObserved is the seam test of ADR 0014 G3c: every REST call the module made, an answered GetBan aside, is observed
// under its route, inside the action that made it. The chain step makes none
// (TestChainStepNeverCallsDiscord), so every call counted is an action's, and the queue's
// observations per route, whatever their outcome, equal the calls.
func checkObserved(tb testing.TB, q *actionq.Queue, g *gatedRest) {
	tb.Helper()
	stats := q.Stats().Routes
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, route := range []actionq.Route{routeBan, routeTimeout, routeMessages, routeMember, routeNotice} {
		st := stats[route]
		if seen := st.Successes + st.Answers + st.Failures + st.Ignored; seen != g.calls[route] {
			tb.Errorf("route %s: %d calls, %d observed (%+v); want every call observed", route, g.calls[route], seen, st)
		}
	}
}

// deleteAll runs the module's deleteAll of refs as an action on its queue, as a delete batch
// runs, and returns its error.
func (h *harness) deleteAll(tb testing.TB, refs []pendingDelete) error {
	tb.Helper()
	var err error
	done := make(chan struct{})
	h.svc.m.queue.Enqueue(tb.Context(), actionq.Item{Key: userID, Name: "deletes", Run: func(ctx context.Context) error {
		defer close(done)
		err = h.svc.m.deleteAll(ctx, refs)
		return nil // the test reads it: no "action failed" line
	}})
	waitFor(tb, done, "deleteAll's action")
	return err
}

type gate struct {
	open    chan struct{}
	waiting chan struct{} // one send per call that starts waiting
}

// hold makes later calls of method (AddBan or UpdateMember) wait at a gate until the returned
// open function runs; each waiting call sends on waiting.
func (g *gatedRest) hold(method string) (waiting <-chan struct{}, open func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.gates == nil {
		g.gates = map[string]*gate{}
	}
	gt := &gate{open: make(chan struct{}), waiting: make(chan struct{}, 64)}
	g.gates[method] = gt
	return gt.waiting, sync.OnceFunc(func() { close(gt.open) })
}

func (g *gatedRest) wait(method string, opts []rest.RequestOpt) error {
	g.mu.Lock()
	gt := g.gates[method]
	g.mu.Unlock()
	if gt == nil {
		return nil
	}
	ctx := discordtest.RequestContext(opts)
	if ctx == nil {
		return errors.New("gated call without a context")
	}
	gt.waiting <- struct{}{}
	select {
	case <-gt.open:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait at gate: %w", ctx.Err())
	}
}

func (g *gatedRest) AddBan(guildID, userID snowflake.ID, deleteSpan time.Duration, opts ...rest.RequestOpt) error {
	g.count(routeBan)
	if err := g.wait(discordtest.MethodAddBan, opts); err != nil {
		return err
	}
	return g.Rest.AddBan(guildID, userID, deleteSpan, opts...)
}

func (g *gatedRest) UpdateMember(guildID, userID snowflake.ID, mu discord.MemberUpdate, opts ...rest.RequestOpt,
) (*discord.Member, error) {
	g.count(routeTimeout)
	if err := g.wait(discordtest.MethodUpdateMember, opts); err != nil {
		return nil, err
	}
	return g.Rest.UpdateMember(guildID, userID, mu, opts...)
}

func (g *gatedRest) GetBan(guildID, userID snowflake.ID, opts ...rest.RequestOpt) (*discord.Ban, error) {
	err := g.wait(discordtest.MethodGetBan, opts)
	var b *discord.Ban
	if err == nil {
		b, err = g.Rest.GetBan(guildID, userID, opts...)
	}
	if err != nil && !errors.Is(err, discordtest.ErrUnknownBan) {
		g.count(routeBan) // an answered read isn't observed: it says nothing about bans
	}
	return b, err
}

func (g *gatedRest) DeleteBan(guildID, userID snowflake.ID, opts ...rest.RequestOpt) error {
	g.count(routeBan)
	if err := g.wait(discordtest.MethodDeleteBan, opts); err != nil {
		return err
	}
	return g.Rest.DeleteBan(guildID, userID, opts...)
}

// DeleteMessage counts an action's delete (with an audit log reason) under messages, the
// notice's (without one) under notice.
func (g *gatedRest) DeleteMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) error {
	if discordtest.RequestReason(opts) == "" {
		g.count(routeNotice)
	} else {
		g.count(routeMessages)
	}
	return g.Rest.DeleteMessage(channelID, messageID, opts...)
}

func (g *gatedRest) CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt,
) (*discord.Message, error) {
	g.count(routeNotice)
	if err := g.wait(discordtest.MethodCreateMessage, opts); err != nil {
		return nil, err
	}
	return g.Rest.CreateMessage(channelID, mc, opts...)
}

func (g *gatedRest) UpdateMessage(channelID, messageID snowflake.ID, mu discord.MessageUpdate, opts ...rest.RequestOpt,
) (*discord.Message, error) {
	g.count(routeNotice)
	return g.Rest.UpdateMessage(channelID, messageID, mu, opts...)
}

func (g *gatedRest) GetMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) (*discord.Message, error) {
	g.count(routeNotice)
	return g.Rest.GetMessage(channelID, messageID, opts...)
}

func (g *gatedRest) GetMessages(channelID, around, before, after snowflake.ID, limit int, opts ...rest.RequestOpt,
) ([]discord.Message, error) {
	g.count(routeNotice)
	return g.Rest.GetMessages(channelID, around, before, after, limit, opts...)
}

func (g *gatedRest) BulkDeleteMessages(channelID snowflake.ID, messageIDs []snowflake.ID, opts ...rest.RequestOpt) error {
	g.count(routeMessages)
	return g.Rest.BulkDeleteMessages(channelID, messageIDs, opts...)
}

func (g *gatedRest) GetMember(guildID, userID snowflake.ID, opts ...rest.RequestOpt) (*discord.Member, error) {
	g.count(routeMember)
	return g.Rest.GetMember(guildID, userID, opts...)
}

// liveSettings is the module's settings source in tests; set changes it, as a saved setting
// would.
type liveSettings struct {
	mu sync.Mutex
	v  Settings
}

func (l *liveSettings) Current() Settings {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.v
}

func (l *liveSettings) set(f func(*Settings)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f(&l.v)
}

// noLogs is a bot that logs nowhere.
func noLogs() []snowflake.ID { return nil }
