package mod

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// clock is a clock the test moves.
type clock struct {
	mu sync.Mutex
	at time.Time
}

func newClock() *clock { return &clock{at: testNow()} }

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

// points calls at before and after every step of an action that something can come between: the
// calls of Discord and of the case store. An error from at after a call is what the call returns,
// its effect standing: a lost answer.
type points struct {
	mu sync.Mutex
	at func(point string) error
}

func (p *points) set(at func(point string) error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.at = at
}

func (p *points) reach(point string) error {
	p.mu.Lock()
	at := p.at
	p.mu.Unlock()
	if at == nil {
		return nil
	}
	return at(point)
}

const before, after = "before ", "after "

func (p *points) around(name string, fn func() error) error {
	if err := p.reach(before + name); err != nil {
		return err
	}
	if err := fn(); err != nil {
		return err
	}
	return p.reach(after + name)
}

type pointREST struct {
	discordREST
	p *points
}

func (r pointREST) AddBan(guild, user snowflake.ID, span time.Duration, opts ...rest.RequestOpt) error {
	return r.p.around(discordtest.MethodAddBan, func() error { return r.discordREST.AddBan(guild, user, span, opts...) })
}

func (r pointREST) DeleteBan(guild, user snowflake.ID, opts ...rest.RequestOpt) error {
	return r.p.around(discordtest.MethodDeleteBan, func() error { return r.discordREST.DeleteBan(guild, user, opts...) })
}

func (r pointREST) GetBan(guild, user snowflake.ID, opts ...rest.RequestOpt) (b *discord.Ban, err error) {
	err = r.p.around(discordtest.MethodGetBan, func() (err error) {
		b, err = r.discordREST.GetBan(guild, user, opts...)
		if errors.Is(err, discordtest.ErrUnknownBan) {
			if perr := r.p.reach(after + discordtest.MethodGetBan); perr != nil {
				return perr
			}
		}
		return err
	})
	return b, err
}

func (r pointREST) GetAuditLog(guild, user snowflake.ID, kind discord.AuditLogEvent, before, last snowflake.ID, limit int,
	opts ...rest.RequestOpt,
) (l *discord.AuditLog, err error) {
	err = r.p.around(discordtest.MethodGetAuditLog, func() (err error) {
		l, err = r.discordREST.GetAuditLog(guild, user, kind, before, last, limit, opts...)
		return err
	})
	return l, err
}

type pointStore struct {
	caseStore
	p *points
}

func (s pointStore) CreateAudit(ctx context.Context, q db.DBTX, a cases.AuditAction) (c cases.Case, ok bool, err error) {
	err = s.p.around("CreateAudit", func() (err error) { c, ok, err = s.caseStore.CreateAudit(ctx, q, a); return err })
	return c, ok, err
}

func (s pointStore) Create(ctx context.Context, q db.DBTX, n cases.New) (c cases.Case, err error) {
	err = s.p.around("Create", func() (err error) { c, err = s.caseStore.Create(ctx, q, n); return err })
	return c, err
}

func (s pointStore) Close(ctx context.Context, q db.DBTX, id int64, end cases.End) (c cases.Case, ok bool, err error) {
	err = s.p.around("Close", func() (err error) { c, ok, err = s.caseStore.Close(ctx, q, id, end); return err })
	return c, ok, err
}

func (s pointStore) BanSince(ctx context.Context, q db.DBTX, guild, user snowflake.ID, since time.Time) (c cases.Case, ok bool, err error) {
	err = s.p.around("BanSince", func() (err error) { c, ok, err = s.caseStore.BanSince(ctx, q, guild, user, since); return err })
	return c, ok, err
}

func (s pointStore) SendDM(ctx context.Context, user snowflake.ID, class cases.DMClass, embed discord.Embed) (dm cases.DM) {
	_ = s.p.around("SendDM", func() error { dm = s.caseStore.SendDM(ctx, user, class, embed); return nil })
	return dm
}

func (s pointStore) Post(ctx context.Context, id int64, with logpost.Post) {
	_ = s.p.around("Post", func() error { s.caseStore.Post(ctx, id, with); return nil })
}

func (s pointStore) RefreshPost(ctx context.Context, c cases.Case) {
	_ = s.p.around("RefreshPost", func() error { s.caseStore.RefreshPost(ctx, c); return nil })
}

// banEnv is testEnv with a clock and points.
type banEnv struct {
	testEnv
	clock *clock
	p     *points
}

func newBanEnv(t *testing.T) banEnv {
	t.Helper()
	return newBanEnvWith(t, envOpts{})
}

func newBanEnvWith(t *testing.T, o envOpts) banEnv {
	t.Helper()
	c, p := newClock(), &points{}
	o.now = c.now
	o.wrap = func(s caseStore) caseStore { return pointStore{caseStore: s, p: p} }
	o.rest = func(r discordREST) discordREST { return pointREST{discordREST: r, p: p} }
	return banEnv{testEnv: newEnvWith(t, o), clock: c, p: p}
}

// restarted is e after a restart: a new module on the same database, Discord and clock.
func (e banEnv) restarted() banEnv {
	e.testEnv = e.testEnv.restarted()
	return e
}

// onCall runs fn once, at when (before or after) the first call of method.
func onCall(method, when string, fn func(*discordtest.Rest)) func(discordREST) discordREST {
	return func(r discordREST) discordREST {
		p := &points{}
		p.set(func(point string) error {
			if point == when+method {
				p.set(nil)
				fake, _ := r.(*discordtest.Rest) // newEnvWith passes no other
				fn(fake)
			}
			return nil
		})
		return pointREST{discordREST: r, p: p}
	}
}

// staff is the moderator of the tests' actions.
func staff() Actor {
	return Actor{
		Username: callerName, Via: cases.SourceBot,
		Member: core.Member{UserID: staffID, RoleIDs: []snowflake.ID{staffRole}, Permissions: botPermissions},
	}
}

// run runs prepare on memberID, a member, and returns the answer: the refusal's or the outcome's.
func (e testEnv) run(ctx context.Context, t *testing.T, prepare prepareFunc, o Options) (string, error) {
	t.Helper()
	p, refusal, err := prepare(ctx, staff(), Target{ID: memberID, Member: &discord.Member{}}, o)
	if err != nil || refused(refusal) {
		t.Fatalf("prepare: %v %v", refusal, err)
	}
	out, refusal, err := p.Run(ctx)
	switch {
	case err != nil:
		return "", err
	case refused(refusal):
		return refusal.English(), nil
	default:
		return out.Answer().English(), nil
	}
}

// must is run for an action that has to answer want.
func (e testEnv) must(t *testing.T, prepare prepareFunc, o Options, want string) {
	t.Helper()
	if got, err := e.run(t.Context(), t, prepare, o); err != nil || got != want {
		t.Fatalf("answer %q (err %v), want %q", got, err, want)
	}
}

// tempban bans memberID for d, as case 1.
func (e testEnv) tempban(t *testing.T, d time.Duration) {
	t.Helper()
	e.must(t, e.mod.PrepareTempban, Options{Reason: "spam", Duration: d.String()}, "Case 1: temporary ban, DM sent.")
}

// looks takes the loop's steps until it would sleep, and returns for how long.
func (e testEnv) looks(t *testing.T) time.Duration {
	t.Helper()
	for range 20 {
		wait, err := e.mod.unbanStep(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if wait > 0 {
			return wait
		}
	}
	t.Fatal("the loop spins")
	return 0
}

// row is a stored scheduled unban.
type row struct {
	id            int64
	state         string
	hasCase       bool
	runAt, wakeAt time.Time
	started       bool
	attempts      int
}

func (e testEnv) rows(t *testing.T) []row {
	t.Helper()
	rs, err := e.pool.Query(t.Context(), `SELECT id, state, case_id IS NOT NULL, run_at, wake_at, started_at IS NOT NULL, attempts
		FROM scheduled_actions ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var out []row
	for rs.Next() {
		var r row
		if err := rs.Scan(&r.id, &r.state, &r.hasCase, &r.runAt, &r.wakeAt, &r.started, &r.attempts); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// pending is the one pending row.
func (e testEnv) pending(t *testing.T) row {
	t.Helper()
	var out []row
	for _, r := range e.rows(t) {
		if r.state == "pending" {
			out = append(out, r)
		}
	}
	if len(out) != 1 {
		t.Fatalf("pending rows %+v, want one", out)
	}
	return out[0]
}

// state is what is left of everything: whether memberID is banned, the rows' states and the cases with
// how they ended ("tempban:over/2" by case 2, "tempban:open").
func (e testEnv) state(t *testing.T) string {
	t.Helper()
	b := "free"
	if _, ok := e.rest.Banned(memberID); ok {
		b = "banned"
	}
	rows := e.rows(t)
	parts := append(make([]string, 0, 1+len(rows)), b)
	for _, r := range rows {
		parts = append(parts, r.state)
	}
	for n := range e.countCases(t) {
		c := e.getCase(t, n+1)
		s := c.Action
		if c.Source != cases.SourceBot {
			s += "(" + c.Source + ")"
		}
		if c.Action == cmdTempban {
			s += ":open"
			if !c.Active {
				s = fmt.Sprintf("%s:%s/%d", c.Action, c.End.How, c.End.Case)
			}
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " ")
}

func (e testEnv) wantState(t *testing.T, want string) {
	t.Helper()
	if got := e.state(t); got != want {
		t.Errorf("state %q, want %q", got, want)
	}
}

// logLines are the mod log's plain lines.
func (e testEnv) logLines(t *testing.T) []string {
	t.Helper()
	e.posts.Flush(t.Context())
	out := []string{}
	created := e.rest.Created()
	for i := range created {
		if created[i].ChannelID == modLog && created[i].Message.Content != "" {
			out = append(out, created[i].Message.Content)
		}
	}
	return out
}

// casePosts is how many cases were posted to the mod log.
func (e testEnv) casePosts(t *testing.T) int {
	t.Helper()
	e.posts.Flush(t.Context())
	n := 0
	created := e.rest.Created()
	for i := range created {
		if created[i].ChannelID == modLog && len(created[i].Message.Embeds) > 0 {
			n += len(created[i].Message.Embeds)
		}
	}
	return n
}

func permanentLine(number int) string {
	return fmt.Sprintf("Temporary ban now permanent: <@%d> (`%d`), case %d.", memberID, memberID, number)
}

// TestBanCommands: every cell of ADR 0025 §2's table, a ban that can't be read included.
func TestBanCommands(t *testing.T) {
	t.Parallel()
	setups := []struct {
		name string
		do   func(t *testing.T, e banEnv)
	}{
		{"none", func(*testing.T, banEnv) {}},
		{"ours", func(t *testing.T, e banEnv) { t.Helper(); e.tempban(t, time.Hour) }},
		{"another", func(_ *testing.T, e banEnv) { e.rest.SetBan(memberID, "by hand") }},
		// A marker without its row is no temporary ban of ours, whoever wrote it.
		{"stale marker", func(_ *testing.T, e banEnv) { e.rest.SetBan(memberID, "Tempban 7 · By x") }},
		{"unreadable", func(t *testing.T, e banEnv) {
			t.Helper()
			e.tempban(t, time.Hour)
			e.rest.Fail(discordtest.MethodGetBan, discordError(http.StatusBadGateway, 0))
		}},
	}
	type cell struct{ answer, state string }
	const alreadyBanned = "Already banned."
	untouched := cell{alreadyBanned, "banned"}
	unread := cell{"", "banned pending tempban:open"}
	for _, tt := range []struct {
		cmd  string
		want []cell // per setup
	}{
		{"tempban", []cell{
			{"Case 1: temporary ban, DM sent.", "banned pending tempban:open"},
			{"Case 2: temporary ban, end changed.", "banned pending tempban:changed/2 tempban:open"},
			untouched, untouched, unread,
		}},
		{"ban", []cell{
			{"Case 1: ban, DM sent.", "banned ban"},
			{"Case 2: ban, was temporary.", "banned cancelled tempban:permanent/2 ban"},
			untouched, untouched, unread,
		}},
		{"softban", []cell{
			{"Case 1: softban, DM sent.", "free softban"},
			{alreadyBanned, "banned pending tempban:open"},
			untouched, untouched, unread,
		}},
		{"unban", []cell{
			{"Not banned.", "free"},
			{"Case 2: unban.", "free cancelled tempban:lifted/2 unban"},
			{"Case 1: unban.", "free unban"},
			{"Case 1: unban.", "free unban"},
			unread,
		}},
	} {
		for i, s := range setups {
			t.Run(tt.cmd+"/"+s.name, func(t *testing.T) {
				t.Parallel()
				e := newBanEnv(t)
				s.do(t, e)
				calls := len(e.rest.Calls())
				prepare := map[string]prepareFunc{
					"tempban": e.mod.PrepareTempban, "ban": e.mod.PrepareBan, "softban": e.mod.PrepareSoftban, "unban": e.mod.PrepareUnban,
				}[tt.cmd]
				got, err := e.run(t.Context(), t, prepare, Options{Reason: "again", Duration: "2h"})
				if got != tt.want[i].answer || errors.Is(err, errDiscordUnavailable) != (s.name == "unreadable") {
					t.Errorf("answer %q (err %v), want %q", got, err, tt.want[i].answer)
				}
				e.wantState(t, tt.want[i].state)
				if posts, n := e.casePosts(t), e.countCases(t); posts != n {
					t.Errorf("%d cases posted to the mod log, want each of the %d once", posts, n)
				}
				// A ban there already costs one read, and nobody is sent anything.
				if s.name != "none" && tt.cmd != "unban" {
					if m := methods(e.rest.Calls()[calls:]); !slices.Contains(m, discordtest.MethodGetBan) ||
						slices.Contains(m, discordtest.MethodAddBan) || slices.Contains(m, discordtest.MethodDeleteBan) ||
						slices.Contains(m, discordtest.MethodCreateDMChannel) {
						t.Errorf("calls %v, want the ban read only", m)
					}
				}
			})
		}
	}
}

// TestTempban: the row, the marker, the DM and the case of a temporary ban, and a moved end.
func TestTempban(t *testing.T) {
	t.Parallel()
	e := newBanEnv(t)
	e.tempban(t, time.Hour)
	end := testNow().Add(time.Hour)
	if reason, _ := e.rest.Banned(memberID); reason != "Tempban 1 · By someone: spam" {
		t.Errorf("ban reason %q", reason)
	}
	if r := e.pending(t); !r.runAt.Equal(end) || !r.wakeAt.Equal(end) || !r.hasCase || r.started || r.id != 1 {
		t.Errorf("row %+v, want its end and next look %v", r, end)
	}
	c := e.getCase(t, 1)
	if c.Action != "tempban" || c.ExpiresAt == nil || !c.ExpiresAt.Equal(end) || !c.Active || c.DM != cases.DMSent || c.Reason != "spam" {
		t.Errorf("case %+v", c)
	}
	dms := e.dms(memberID)
	if len(dms) != 1 {
		t.Fatalf("DMs %+v", dms)
	}
	if ends, _ := field(dms[0].Embeds[0], "Ends"); ends != endsText(end) {
		t.Errorf("DM's Ends %q, want %q", ends, endsText(end))
	}

	// A failure and a start of the old end don't count for the new one.
	if _, err := e.pool.Exec(t.Context(), `UPDATE scheduled_actions SET attempts = 5, started_at = now(), last_error = 'x'`); err != nil {
		t.Fatal(err)
	}
	e.clock.add(10 * time.Minute)
	e.must(t, e.mod.PrepareTempban, Options{Duration: "1d"}, "Case 2: temporary ban, end changed.")
	end = testNow().Add(24*time.Hour + 10*time.Minute)
	if r := e.pending(t); !r.runAt.Equal(end) || !r.wakeAt.Equal(end) || r.started || r.attempts != 0 {
		t.Errorf("row %+v, want the new end %v", r, end)
	}
	if c := e.getCase(t, 2); c.ExpiresAt == nil || !c.ExpiresAt.Equal(end) || c.DM != cases.DMNone || c.Reason != "" {
		t.Errorf("case %+v", c)
	}
	if n := len(e.dms(memberID)); n != 1 {
		t.Errorf("%d DMs, want the first only", n)
	}
	// The old end passes without a look.
	e.clock.add(time.Hour)
	calls := len(e.rest.Calls())
	e.looks(t)
	if n := len(e.rest.Calls()); n != calls {
		t.Errorf("%d calls at the old end", n-calls)
	}
	e.wantState(t, "banned pending tempban:changed/2 tempban:open")
	e.clock.add(24 * time.Hour)
	e.looks(t)
	e.wantState(t, "free done tempban:changed/2 tempban:over/3 unban(expiry)")
}

// TestTempbanMarkerCap: a long reason is cut behind the marker, and the ban is still ours.
func TestTempbanMarkerCap(t *testing.T) {
	t.Parallel()
	e := newBanEnv(t)
	e.must(t, e.mod.PrepareTempban, Options{Reason: strings.Repeat("é", cases.MaxReason), Duration: "1h"}, "Case 1: temporary ban, DM sent.")
	if reason, _ := e.rest.Banned(memberID); len([]rune(reason)) != maxAuditReason || !strings.HasPrefix(reason, "Tempban 1 · By someone: é") {
		t.Errorf("reason %q", reason)
	}
}

// TestBanMarker: which reasons make a ban the row's.
func TestBanMarker(t *testing.T) {
	t.Parallel()
	e := newBanEnv(t)
	for reason, want := range map[string]banState{
		"Tempban 1": banOurs, "Tempban 1 · By x": banOurs, "Tempban 1 ": banOurs,
		"Tempban 12": banOther, "Tempban 12 · By x": banOther, "tempban 1": banOther, " Tempban 1": banOther, "By x": banOther, "": banOther,
	} {
		e.rest.SetBan(memberID, reason)
		if got, err := e.mod.readBan(t.Context(), memberID, "Tempban 1"); err != nil || got != want {
			t.Errorf("%q: %v (err %v), want %v", reason, got, err, want)
		}
		if got, err := e.mod.readBan(t.Context(), memberID, ""); err != nil || got != banOther {
			t.Errorf("%q without a row: %v (err %v)", reason, got, err)
		}
	}
}

// TestTempbanUnanswered: a ban, or the read after it, without a clear answer is left to the loop,
// which opens the case with the DM's fate or finds no ban.
func TestTempbanUnanswered(t *testing.T) {
	t.Parallel()
	lost := errors.New("connection reset")
	for _, tt := range []struct {
		name  string
		point string
		err   error
		want  string // after the first look
	}{
		{"ban landed", after + "AddBan", lost, "banned pending tempban:open"},
		{"ban didn't", before + "AddBan", lost, "free cancelled"},
		{"read back lost", after + "GetBan", lost, "banned pending tempban:open"},
		// Refused or not, a read tells nothing about the ban.
		{"read back refused", after + "GetBan", discordError(http.StatusForbidden, 0), "banned pending tempban:open"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newBanEnv(t)
			seen := 0
			e.p.set(func(point string) error {
				if point != tt.point {
					return nil
				}
				seen++
				if strings.HasSuffix(tt.point, "GetBan") && seen == 1 { // the read before
					return nil
				}
				e.p.set(nil)
				return tt.err
			})
			e.must(t, e.mod.PrepareTempban, Options{Reason: "spam", Duration: "1h"}, "No answer from Discord. Checking. DM already sent.")
			if n := e.countCases(t); n != 0 {
				t.Errorf("%d cases before the look", n)
			}
			if wait := e.looks(t); wait != firstLook {
				t.Errorf("first look in %v, want %v", wait, firstLook)
			}
			e.clock.add(firstLook)
			e.looks(t)
			e.wantState(t, tt.want)
			if !strings.HasPrefix(tt.want, "banned") {
				return
			}
			end := testNow().Add(time.Hour)
			if c := e.getCase(t, 1); c.DM != cases.DMSent || c.Reason != "spam" || c.ModeratorID != staffID || c.ExpiresAt == nil || !c.ExpiresAt.Equal(end) {
				t.Errorf("case %+v", c)
			}
			if r := e.pending(t); !r.wakeAt.Equal(end) {
				t.Errorf("next look %v, want the end", r.wakeAt)
			}
		})
	}
}

// TestTempbanNoRow: without its row, nothing is sent and nobody banned.
func TestTempbanNoRow(t *testing.T) {
	t.Parallel()
	e := newBanEnv(t)
	if _, err := e.pool.Exec(t.Context(), `ALTER TABLE scheduled_actions ADD CONSTRAINT none_fit CHECK (target_id = 0)`); err != nil {
		t.Fatal(err)
	}
	if got, err := e.run(t.Context(), t, e.mod.PrepareTempban, Options{Duration: "1h"}); err == nil {
		t.Errorf("answer %q, want an error", got)
	}
	if m := methods(actionCalls(e.testEnv)); !reflect.DeepEqual(m, []string{discordtest.MethodGetBan}) {
		t.Errorf("calls %v, want the read only", m)
	}
}

// TestSecondBan: another ban landing around ours is told from it, wherever it comes.
func TestSecondBan(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, point string
		do          func(e banEnv)
		answer      string
		state       string // at the end's look
	}{
		{"before ours", before + "AddBan", func(e banEnv) { e.rest.SetBan(memberID, "by hand") }, "Already banned. DM sent.", "banned cancelled"},
		{"instead of ours", after + "AddBan", func(e banEnv) { e.rest.SetBan(memberID, "by hand") }, "Already banned. DM sent.", "banned cancelled"},
		{"lifted at once", after + "AddBan", func(e banEnv) { e.rest.Unban(memberID) }, "No answer from Discord. Checking. DM already sent.", "free cancelled"},
		{
			"while the case is opened", before + "Create", func(e banEnv) { e.rest.SetBan(memberID, "by hand") },
			"Case 1: temporary ban, DM sent.", "banned cancelled tempban:permanent/0",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newBanEnv(t)
			e.p.set(func(point string) error {
				if point == tt.point {
					e.p.set(nil)
					tt.do(e)
				}
				return nil
			})
			e.must(t, e.mod.PrepareTempban, Options{Duration: "1h"}, tt.answer)
			e.clock.add(time.Hour)
			e.looks(t)
			e.wantState(t, tt.state)
		})
	}
}

// TestWaitsForBanLock: /softban behind a /tempban under way does nothing until that is recorded,
// and then finds its ban; the loop leaves the user alone meanwhile; a caller whose time runs out
// waiting has done nothing.
func TestWaitsForBanLock(t *testing.T) {
	t.Parallel()
	e := newBanEnv(t)
	reached, release := make(chan struct{}), make(chan struct{})
	e.p.set(func(point string) error {
		if point == before+"AddBan" {
			e.p.set(nil)
			close(reached)
			<-release
		}
		return nil
	})
	type answer struct {
		text string
		err  error
	}
	first, second := make(chan answer, 1), make(chan answer, 1)
	go func() {
		text, err := e.run(t.Context(), t, e.mod.PrepareTempban, Options{Duration: "1h"})
		first <- answer{text, err}
	}()
	<-reached
	calls := len(e.rest.Calls())

	short, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	for name, prepare := range map[string]prepareFunc{"ban": e.mod.PrepareBan, "unban": e.mod.PrepareUnban} {
		if _, err := e.run(short, t, prepare, Options{}); !errors.Is(err, errDiscordUnavailable) {
			t.Errorf("%s out of time: %v, want errDiscordUnavailable", name, err)
		}
	}
	// The row's first look comes due meanwhile: put off.
	e.clock.add(firstLook)
	if wait := e.looks(t); wait != busyDelay {
		t.Errorf("next look in %v, want %v", wait, busyDelay)
	}
	go func() {
		text, err := e.run(t.Context(), t, e.mod.PrepareSoftban, Options{})
		second <- answer{text, err}
	}()
	time.Sleep(20 * time.Millisecond) // time to get past the lock, were it open
	if n := len(e.rest.Calls()); n != calls {
		t.Errorf("%d calls of Discord while another held the lock", n-calls)
	}
	close(release)
	if a := <-first; a.err != nil || a.text != "Case 1: temporary ban, DM sent." {
		t.Errorf("tempban: %+v", a)
	}
	if a := <-second; a.err != nil || a.text != "Already banned." {
		t.Errorf("softban: %+v", a)
	}
	e.wantState(t, "banned pending tempban:open")
	if unlock, ok := e.mod.locks.TryLock(memberID); !ok {
		t.Error("lock kept")
	} else {
		unlock()
	}
}
