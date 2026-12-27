package cmdsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/omit"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/logtest"
	"github.com/hazptr/kei-kun/internal/permissions"
	"github.com/hazptr/kei-kun/internal/restlimit"
)

// fakeHost is a host with one command and a required set.
type fakeHost struct{}

func (fakeHost) Commands() []discord.ApplicationCommandCreate {
	return []discord.ApplicationCommandCreate{discord.SlashCommandCreate{Name: "status"}}
}
func (fakeHost) Permissions() discord.Permissions { return discord.PermissionBanMembers }

func (fakeHost) CommandCap(p string) (core.CapID, bool) {
	return core.Public, p == "/status"
}

func (fakeHost) Offered(string) bool { return true }

// noCaps knows no capability.
type noCaps struct{}

func (noCaps) Capability(core.CapID) (core.Capability, bool) { return core.Capability{}, false }

func (noCaps) GrantedTo(core.CapID) (roles []snowflake.ID, everyone, hand bool) {
	return nil, false, false
}

// gatedHost has commands gated every way a root path or a set of subcommands can be.
type gatedHost struct{ fakeHost }

func (gatedHost) Commands() []discord.ApplicationCommandCreate {
	return []discord.ApplicationCommandCreate{
		discord.SlashCommandCreate{Name: "ban"},
		discord.SlashCommandCreate{Name: "warn"},
		discord.SlashCommandCreate{Name: "tag"},
		discord.SlashCommandCreate{Name: "info"},
		discord.SlashCommandCreate{Name: "tags", Options: []discord.ApplicationCommandOption{
			discord.ApplicationCommandOptionSubCommand{Name: "create"},
			discord.ApplicationCommandOptionSubCommand{Name: "info"},
		}},
		discord.SlashCommandCreate{Name: "emoji", Options: []discord.ApplicationCommandOption{
			discord.ApplicationCommandOptionSubCommand{Name: "add"},
			discord.ApplicationCommandOptionSubCommandGroup{Name: "pack", Options: []discord.ApplicationCommandOptionSubCommand{
				{Name: "upload"},
			}},
		}},
		discord.SlashCommandCreate{Name: "mixed", Options: []discord.ApplicationCommandOption{
			discord.ApplicationCommandOptionSubCommand{Name: "ban"},
			discord.ApplicationCommandOptionSubCommand{Name: "kick"},
		}},
		discord.SlashCommandCreate{Name: "partial", Options: []discord.ApplicationCommandOption{
			discord.ApplicationCommandOptionSubCommand{Name: "ban"},
			discord.ApplicationCommandOptionSubCommand{Name: "warn"},
		}},
		discord.SlashCommandCreate{Name: "ungated", Options: []discord.ApplicationCommandOption{
			discord.ApplicationCommandOptionSubCommand{Name: "ban"},
			discord.ApplicationCommandOptionSubCommand{Name: "none"},
		}},
		discord.SlashCommandCreate{Name: "odd"},
		discord.MessageCommandCreate{Name: "Ban author"},
		discord.MessageCommandCreate{Name: "Note"},
		discord.MessageCommandCreate{Name: "Quote"},
	}
}

func (gatedHost) CommandCap(p string) (core.CapID, bool) {
	c, ok := map[string]core.CapID{
		"/ban": "m.ban", "/warn": "m.warn", "/tag": "m.manage", "/info": core.Public, "/tags/create": "m.ban",
		"/tags/info": core.Public, "/emoji/add": "m.ban", "/emoji/pack/upload": "m.ban",
		"/mixed/ban": "m.ban", "/mixed/kick": "m.kick", "/partial/ban": "m.ban", "/partial/warn": "m.warn",
		"/ungated/ban": "m.ban",
		"/odd":         "m.gone", "/Ban author": "m.ban", "/Note": "m.manage", "/Quote": core.Public,
	}[p]
	return c, ok
}

// gatedCaps declares m.ban (Required Ban Members), m.warn (no permission) and m.manage (Manage
// Messages, not required).
type gatedCaps struct{ noCaps }

func (gatedCaps) Capability(c core.CapID) (core.Capability, bool) {
	cp, ok := map[core.CapID]core.Capability{
		"m.ban":    {ID: "m.ban", Permission: discord.PermissionBanMembers, Required: true},
		"m.warn":   {ID: "m.warn"},
		"m.kick":   {ID: "m.kick", Permission: discord.PermissionKickMembers, Required: true},
		"m.manage": {ID: "m.manage", Permission: discord.PermissionManageMessages},
	}[c]
	return cp, ok
}

// TestCommandsPickerVisibility: a slash or message command's default_member_permissions is the
// one Permission of the Required capabilities gating every path it has (its root, or each
// subcommand, in groups too), unset otherwise: no permission, a permission that only grants,
// Public, an undeclared capability, a subcommand Public, ungated or without a required
// permission, subcommands requiring different permissions (ADR 0018 §6, ADR 0022 §1). The roles aren't
// cached, so no other command has a stand-in (TestStandIn).
func TestCommandsPickerVisibility(t *testing.T) {
	t.Parallel()
	m := New(&discordtest.Rest{}, discordtest.SelfID, discordtest.GuildID, gatedHost{}, gatedCaps{}, discordtest.Caches(), in{}, slog.New(slog.DiscardHandler))
	got := map[string]string{}
	for _, c := range m.Commands() {
		var p omit.Omit[*discord.Permissions]
		switch c := c.(type) {
		case discord.SlashCommandCreate:
			p = c.DefaultMemberPermissions
		case discord.MessageCommandCreate:
			p = c.DefaultMemberPermissions
		default:
			t.Fatalf("%T", c)
		}
		v := "unset"
		if !p.IsZero() && p.Value != nil {
			v = p.Value.String()
		}
		got[c.CommandName()] = v
	}
	want := map[string]string{
		"ban": discord.PermissionBanMembers.String(), "warn": "unset", "tag": "unset", "info": "unset", "tags": "unset",
		"emoji": discord.PermissionBanMembers.String(), "mixed": "unset", "partial": "unset", "ungated": "unset",
		"odd": "unset", "Ban author": discord.PermissionBanMembers.String(), "Note": "unset", "Quote": "unset",
	}
	if !maps.Equal(got, want) {
		t.Errorf("default_member_permissions = %v, want %v", got, want)
	}
	// The host's commands are untouched.
	if sc, ok := (gatedHost{}).Commands()[0].(discord.SlashCommandCreate); !ok || !sc.DefaultMemberPermissions.IsZero() {
		t.Error("host command changed")
	}
}

// TestPickerCaps: the capabilities gating a command registered with default_member_permissions
// (m.ban: /ban, /emoji, Ban author), none of a command left visible.
func TestPickerCaps(t *testing.T) {
	t.Parallel()
	m := New(&discordtest.Rest{}, discordtest.SelfID, discordtest.GuildID, gatedHost{}, gatedCaps{}, discordtest.Caches(), in{}, slog.New(slog.DiscardHandler))
	if got, want := m.PickerCaps(), map[core.CapID][]discord.Permissions{"m.ban": {discord.PermissionBanMembers}}; !reflect.DeepEqual(got, want) {
		t.Errorf("PickerCaps = %v, want %v", got, want)
	}
}

// TestSyncPayload: the commands go to Discord with their type and, for a command a Required
// capability gates, default_member_permissions as Discord reads it; the others without the
// field; a command nobody is granted is for administrators.
func TestSyncPayload(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.m.host, e.m.caps = gatedHost{}, gatedCaps{}
	e.m.check(t.Context(), &changes{})
	got := map[string]string{}
	for _, c := range e.r.GuildCommands(discordtest.GuildID) {
		b, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		got[c.CommandName()] = string(b)
	}
	ban := fmt.Sprintf(`"default_member_permissions":"%d"`, discord.PermissionBanMembers)
	for name, want := range map[string][]string{
		"Ban author": {`"type":3`, ban},
		"ban":        {`"type":1`, ban},
		"Quote":      {`"type":3`},
		"warn":       {`"type":1`, `"default_member_permissions":"0"`},
		"info":       {`"type":1`},
	} {
		for _, w := range want {
			if !strings.Contains(got[name], w) {
				t.Errorf("%s: %s, want %s", name, got[name], w)
			}
		}
		if len(want) == 1 && strings.Contains(got[name], "default_member_permissions") {
			t.Errorf("%s: %s, want no default_member_permissions", name, got[name])
		}
	}
}

const accessWarning = "not in the server or the bot lacks the applications.commands scope"

// env is a module on a fake REST client whose SetGuildCommands fails while fail returns an
// error, in a server whose roles are cached.
type env struct {
	m      *Module
	r      *discordtest.Rest
	logs   *logtest.Log
	caches cache.Caches
	server *membershipFake
	mu     sync.Mutex
	fail   []error // the next calls' errors, in order; nil or empty: success
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{r: &discordtest.Rest{}, logs: &logtest.Log{}, caches: discordtest.Caches(), server: &membershipFake{}}
	setRole(e.caches, discordtest.GuildID, 0)
	for _, err := range []error{errAccess, errOther, errForm, errDown} {
		e.r.FailWhere(discordtest.MethodSetGuildCommands, err, func(discordtest.Call) bool { return e.pop(err) })
	}
	e.m = New(e.r, discordtest.SelfID, discordtest.GuildID, fakeHost{}, noCaps{}, e.caches, e.server, slog.New(e.logs))
	return e
}

// pop reports whether the next queued failure is err, and takes it.
func (e *env) pop(err error) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.fail) == 0 || !errors.Is(e.fail[0], err) {
		return false
	}
	e.fail = e.fail[1:]
	return true
}

func (e *env) failNext(errs ...error) {
	e.mu.Lock()
	e.fail = append(e.fail, errs...)
	e.mu.Unlock()
}

func (e *env) syncs() int {
	n := 0
	calls := e.r.Calls()
	for i := range calls {
		if calls[i].Method == discordtest.MethodSetGuildCommands {
			n++
		}
	}
	return n
}

// handler returns the subscription's handler for E, run on the test's context.
func handler[E bot.Event](t *testing.T, m *Module) func(e E) error {
	t.Helper()
	s := &core.Subscriptions{}
	m.Listen(s)
	for _, sub := range s.List() {
		if sub.Event == reflect.TypeFor[E]() {
			return func(e E) error { return sub.Handle(t.Context(), e) }
		}
	}
	t.Fatalf("no handler for %v", reflect.TypeFor[E]())
	return nil
}

func (e *env) health(t *testing.T) core.Health {
	t.Helper()
	return e.m.Health(t.Context())
}

// in is a permissions check that finds the bot in the server.
type in struct{}

func (in) Report() permissions.Report { return permissions.Report{Server: permissions.MembershipIn} }

// membershipFake is one that finds the bot out of the server while out is set.
type membershipFake struct{ out atomic.Bool }

func (m *membershipFake) Report() permissions.Report {
	if m.out.Load() {
		return permissions.Report{Server: permissions.MembershipOut}
	}
	return in{}.Report()
}

// wantHealth checks h's only problem, "" for none; the invite link fixes one that Discord refused the
// bot access for (invite).
func wantHealth(t *testing.T, h core.Health, want string) {
	t.Helper()
	switch want {
	case "ok":
		if len(h.Problems) != 0 {
			t.Errorf("Health = %s, want OK", healthtest.Text(&h))
		}
	case "invite":
		if healthtest.Problems(&h) != "Commands not registered" || h.Problems[0].Fix == nil ||
			!strings.Contains(h.Problems[0].Fix.Invite, "&permissions=4&") {
			t.Errorf("Health = %s, want the invite", healthtest.Text(&h))
		}
	default:
		if h.Worst() != core.StateDegraded || healthtest.Problems(&h) != want || h.Problems[0].Fix != nil {
			t.Errorf("Health = %s, want Degraded %q", healthtest.Text(&h), want)
		}
	}
}

// TestHealth: the commands registered, not yet, refused for want of access while the bot is in the
// server or not, refused or unanswered for another reason, and a change that failed or waits, each with
// the next try.
func TestHealth(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		after := func(accepted map[string]entry, err error) core.Health {
			e := newEnv(t)
			e.failNext(err)
			c := changes{seen: map[string]entry{"status": {paths: "/status"}}}
			e.m.sent = accepted
			e.m.check(t.Context(), &c)
			return e.health(t)
		}
		old := map[string]entry{"gone": {}}
		out := newEnv(t)
		out.server.out.Store(true)
		out.m.check(t.Context(), &changes{})
		limited := newEnv(t)
		limited.m.sent = old
		limited.m.check(t.Context(), &changes{
			seen: map[string]entry{"status": {paths: "/status"}}, made: slices.Repeat([]time.Time{time.Now()}, maxChanges),
		})
		healthtest.Golden(t, []healthtest.Case{
			{Name: "registered", Health: after(nil, nil)},
			{Name: "not yet", Health: newEnv(t).health(t)},
			{Name: "no access", Health: after(nil, errAccess)},
			{Name: "not in the server", Health: out.health(t)},
			{Name: "failed", Health: after(nil, errOther)},
			{Name: "refused", Health: after(nil, errForm)},
			{Name: "no answer", Health: after(nil, errDown)},
			{Name: "change failed", Health: after(old, errOther)},
			{Name: "change refused", Health: after(old, errForm)},
			{Name: "change without an answer", Health: after(old, errDown)},
			{Name: "daily limit", Health: limited.health(t)},
		})
	})
}

var (
	errAccess = &rest.Error{Code: rest.JSONErrorCodeMissingAccess, Message: "Missing Access"}
	errOther  = &rest.Error{Response: &http.Response{StatusCode: http.StatusInternalServerError}, Message: "Internal Server Error"}
	errForm   = discordtest.FormError(`{"0":{"options":{"2":{"description":{"_errors":[{"code":"BASE_TYPE_BAD_LENGTH","message":"Must be between 1 and 100 in length."}]}}}}}`)
	errDown   = errors.New("connection reset")
)

const detailOther = "Commands not registered. Discord says: Internal Server Error"

// startJob runs the module's job until the test ends.
func (e *env) startJob(t *testing.T) {
	t.Helper()
	jobs := e.m.Jobs()
	if len(jobs) != 1 || jobs[0].Name != "sync" {
		t.Fatalf("Jobs = %+v, want sync", jobs)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error)
	go func() { done <- jobs[0].Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("job = %v, want nil", err)
		}
	})
}

// ready handles a new session's GUILD_CREATE.
func (e *env) ready(t *testing.T) {
	t.Helper()
	if err := handler[*events.GuildReady](t, e.m)(discordtest.GuildReady(nil, discordtest.GuildID)); err != nil {
		t.Fatal(err)
	}
	synctest.Wait()
}

// wantSyncs checks how many registrations were tried, d from now.
func (e *env) wantSyncs(t *testing.T, d time.Duration, want int) {
	t.Helper()
	time.Sleep(d)
	synctest.Wait()
	if n := e.syncs(); n != want {
		t.Errorf("%d registrations tried after %v more, want %d", n, d, want)
	}
}

// TestSync: with the roles cached at the start (after the setup mode) the job registers at once, once.
func TestSync(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		if e.m.Name() != "cmdsync" {
			t.Errorf("Name = %q", e.m.Name())
		}
		wantHealth(t, e.health(t), "Commands not registered")
		e.startJob(t)
		e.wantSyncs(t, 0, 1)
		if n := len(e.r.GuildCommands(discordtest.GuildID)); n != 1 {
			t.Errorf("%d commands, want 1", n)
		}
		if st := e.m.State(); st != (State{Registered: true}) {
			t.Errorf("State = %+v", st)
		}
		wantHealth(t, e.health(t), "ok")
		e.wantSyncs(t, time.Hour, 1)
	})
}

// TestRefused: Discord refusing the bot access warns once with the invite link, however often it is
// tried again, and ends once Discord lets it.
func TestRefused(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.failNext(errAccess, errAccess, errAccess, errAccess)
		e.startJob(t)
		e.wantSyncs(t, failedGap, 3)
		if n := len(e.logs.At(slog.LevelWarn, accessWarning)); n != 1 {
			t.Errorf("access warnings = %d, want 1", n)
		}
		if !e.m.State().NotInServer {
			t.Errorf("State = %+v", e.m.State())
		}
		wantHealth(t, e.health(t), "invite")
		e.wantSyncs(t, 2*failedGap, 5)
		wantHealth(t, e.health(t), "ok")
	})
}

// TestNotInServer: out of the server at the start nothing is sent; it is said once with the invite link,
// and the commands are registered once the bot is added.
func TestNotInServer(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.server.out.Store(true)
		e.startJob(t)
		e.wantSyncs(t, time.Hour, 0)
		if n := len(e.logs.At(slog.LevelWarn, accessWarning)); n != 1 {
			t.Errorf("access warnings = %d, want 1", n)
		}
		wantHealth(t, e.health(t), "invite")
		e.server.out.Store(false)
		if err := handler[*events.GuildJoin](t, e.m)(discordtest.GuildJoin(nil, discordtest.GuildID)); err != nil {
			t.Fatal(err)
		}
		e.wantSyncs(t, 0, 1)
		wantHealth(t, e.health(t), "ok")
	})
}

// TestRetries: a registration that fails is tried again until it lands, after 20 s, 40 s and then every
// failedGap, new sessions meanwhile or not, each try logged and health saying so.
func TestRetries(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.failNext(errOther, errOther, errOther, errOther)
		e.startJob(t)
		time.Sleep(time.Second) // so no step below meets a check
		e.wantSyncs(t, 0, 1)
		wantHealth(t, e.health(t), detailOther)
		e.ready(t)
		e.wantSyncs(t, 18*time.Second, 1)
		e.wantSyncs(t, 5*time.Second, 2)
		e.wantSyncs(t, 32*time.Second, 2)
		e.wantSyncs(t, 10*time.Second, 3)
		e.ready(t)
		e.wantSyncs(t, failedGap-20*time.Second, 3)
		wantHealth(t, e.health(t), detailOther)
		e.wantSyncs(t, 20*time.Second, 4)
		e.wantSyncs(t, failedGap+10*time.Second, 5)
		wantHealth(t, e.health(t), "ok")
		if w, x := len(e.logs.At(slog.LevelWarn, "register commands failed")), len(e.logs.At(slog.LevelError, "register commands failed")); w != 3 || x != 1 {
			t.Errorf("%d warnings and %d errors, want 3 and 1", w, x)
		}
		e.wantSyncs(t, 24*time.Hour, 5)
	})
}

// TestRefusedList: a list Discord refuses for what is in it is Down, naming the command and the reason, and
// an error in the log on every try; it is OK again once Discord takes one.
func TestRefusedList(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.failNext(errForm, errForm, errForm, errForm, errOther)
		e.startJob(t)
		e.wantSyncs(t, 3*failedGap/2, 4)
		h := e.health(t)
		const want = "Commands not registered. Discord says: status.options.2.description: Must be between 1 and 100 in length."
		if h.Worst() != core.StateDown || healthtest.Problems(&h) != want {
			t.Errorf("Health = %s, want Down %q", healthtest.Text(&h), want)
		}
		if w, x := len(e.logs.At(slog.LevelWarn, "register commands failed")), len(e.logs.At(slog.LevelError, "register commands failed")); w != 0 || x != 4 {
			t.Errorf("%d warnings and %d errors, want 0 and 4", w, x)
		}
		e.wantSyncs(t, failedGap, 5)
		wantHealth(t, e.health(t), detailOther) // Degraded
		e.wantSyncs(t, failedGap, 6)
		wantHealth(t, e.health(t), "ok")
	})
}

// TestRefusal: Discord's reason, whatever its answer looks like.
func TestRefusal(t *testing.T) {
	t.Parallel()
	cmds := []discord.ApplicationCommandCreate{discord.SlashCommandCreate{Name: "tags"}}
	for errs, want := range map[string]string{
		`{"0":{"name":{"_errors":[{"message":"Bad name"}]}}}`: "tags.name: Bad name",
		`{"7":{"name":{"_errors":[{"message":"Bad name"}]}}}`: "7.name: Bad name",
		`{"_errors":[{"message":"Too many"}]}`:                "Too many",
		`{"0":{"_errors":[]}}`:                                "HTTP 400",
		`{"0":"x"}`:                                           "HTTP 400",
		`[`:                                                   "HTTP 400",
	} {
		if got := refusal(discordtest.FormError(errs), cmds); got != want {
			t.Errorf("%s: %q, want %q", errs, got, want)
		}
	}
	if got := refusal(discordtest.ErrInvalidForm, cmds); got != "Invalid Form Body" {
		t.Errorf("without fields: %q", got)
	}
}

// TestNewSession: a new session registers only what Discord hasn't accepted yet, or everything when the bot was
// removed and added again while there was none.
func TestNewSession(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		joined := func(at time.Time) {
			e.caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID}, JoinedAt: at})
			e.ready(t)
		}
		first := time.Now()
		e.startJob(t)
		joined(first)
		joined(first)
		joined(time.Time{}) // a cache that doesn't say
		e.wantSyncs(t, time.Hour, 1)
		joined(first.Add(time.Hour))
		e.wantSyncs(t, 0, 2)
		joined(first.Add(time.Hour))
		e.wantSyncs(t, time.Hour, 2)
	})
}

// TestKickThenReinvite: a GuildLeave marks the bot not in the server (Degraded, the invite
// link) without a registration; the re-invite arriving as a GuildReady registers them.
func TestKickThenReinvite(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.startJob(t)
		e.wantSyncs(t, 0, 1)
		e.server.out.Store(true)
		if err := handler[*events.GuildLeave](t, e.m)(discordtest.GuildLeave(nil, discordtest.GuildID)); err != nil {
			t.Fatal(err)
		}
		e.wantSyncs(t, time.Hour, 1)
		if len(e.logs.At(slog.LevelWarn, "removed from the server")) != 1 || len(e.logs.At(slog.LevelWarn, accessWarning)) != 0 {
			t.Errorf("logs = %q", e.logs.All())
		}
		if st := e.m.State(); st != (State{NotInServer: true}) {
			t.Errorf("State = %+v", st)
		}
		wantHealth(t, e.health(t), "invite")
		e.server.out.Store(false)
		e.ready(t)
		e.wantSyncs(t, 0, 2)
		wantHealth(t, e.health(t), "ok")
	})
}

// TestRemovedMeanwhile: a registration that ends after the bot was removed doesn't count as one.
func TestRemovedMeanwhile(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	leave := handler[*events.GuildLeave](t, e.m)
	e.r.FailWhere(discordtest.MethodSetGuildCommands, errOther, func(discordtest.Call) bool {
		if err := leave(discordtest.GuildLeave(nil, discordtest.GuildID)); err != nil {
			t.Error(err)
		}
		return false
	})
	e.m.check(t.Context(), &changes{})
	if st := e.m.State(); e.syncs() != 1 || st != (State{NotInServer: true}) || e.m.sent != nil {
		t.Errorf("%d registrations, state %+v, sent %v", e.syncs(), st, e.m.sent)
	}
}

// TestDiscordsWait: after a 429 nothing is sent before the wait Discord named is over, health says why
// meanwhile, and the call never holds the job up.
func TestDiscordsWait(t *testing.T) {
	t.Parallel()
	limiter := discordsLimiter()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		api := &limitedAPI{until: time.Now().Add(45 * time.Minute)}
		e.m.rest = clientOver(api, limiter)
		e.startJob(t)
		time.Sleep(44 * time.Minute)
		synctest.Wait()
		if n := api.hits.Load(); n != 1 {
			t.Errorf("%d requests during the wait, want 1", n)
		}
		wantHealth(t, e.health(t), "Commands not registered. Discord says: Too many")
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if n := api.hits.Load(); n != 2 {
			t.Errorf("%d requests, want 2", n)
		}
		wantHealth(t, e.health(t), "ok")
	})
}

// limitedAPI answers 429 until until, and an empty list after.
type limitedAPI struct {
	until time.Time
	hits  atomic.Int32
}

func (a *limitedAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		_ = r.Body.Close()
	}
	a.hits.Add(1)
	w := httptest.NewRecorder()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Via", "1.1 google")
	if wait := time.Until(a.until); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())))
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.WriteString(`{"message":"Too many","code":30034}`)
	} else {
		_, _ = w.WriteString("[]")
	}
	return w.Result(), nil
}

// TestWakeCoalesces: wakes while the job is busy leave one more registration, not one each.
func TestWakeCoalesces(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	join := handler[*events.GuildJoin](t, e.m)
	for range 3 {
		if err := join(discordtest.GuildJoin(nil, discordtest.GuildID)); err != nil {
			t.Fatal(err)
		}
	}
	if len(e.m.wake) != 1 {
		t.Errorf("queued wakes = %d, want 1", len(e.m.wake))
	}
}

// TestJobStopsInWait: the job's context ending while a try waits ends the job at once, with no error
// and no failure logged.
func TestJobStopsInWait(t *testing.T) {
	t.Parallel()
	limiter := discordsLimiter()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		api := &heldAPI{}
		e.m.rest = clientOver(api, limiter)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error)
		go func() { done <- e.m.Jobs()[0].Run(ctx) }()
		synctest.Wait()
		start := time.Now()
		cancel()
		if err := <-done; err != nil {
			t.Errorf("job = %v, want nil", err)
		}
		if d := time.Since(start); d != 0 || api.hits.Load() != 1 || len(e.logs.All()) != 0 {
			t.Errorf("job ended after %v and %d calls, want at once and 1; logs %q", d, api.hits.Load(), e.logs.All())
		}
	})
}

// TestNoAnswer: a try Discord doesn't answer ends after callTimeout, and another follows.
func TestNoAnswer(t *testing.T) {
	t.Parallel()
	limiter := discordsLimiter()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		api := &heldAPI{}
		e.m.rest = clientOver(api, limiter)
		e.startJob(t)
		time.Sleep(callTimeout + time.Second)
		synctest.Wait()
		wantHealth(t, e.health(t), "Commands not registered: no answer from Discord")
		time.Sleep(30 * time.Second)
		synctest.Wait()
		if n := api.hits.Load(); n != 2 {
			t.Errorf("%d requests, want 2", n)
		}
	})
}

// heldAPI never answers.
type heldAPI struct{ hits atomic.Int32 }

func (a *heldAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	a.hits.Add(1)
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// discordsLimiter is disgo's limiter, built outside a synctest bubble: it has a goroutine that never stops.
func discordsLimiter() rest.RateLimiter {
	return rest.NewRateLimiter(rest.WithRateLimiterLogger(slog.New(slog.DiscardHandler)), rest.WithCleanupInterval(24*time.Hour))
}

// clientOver is a REST client as cmdsync gets it, over api.
func clientOver(api http.RoundTripper, l rest.RateLimiter) rest.Rest {
	log := slog.New(slog.DiscardHandler)
	return rest.New(rest.NewClient("t", rest.WithHTTPClient(&http.Client{Transport: api}), rest.WithLogger(log),
		rest.WithRateLimiter(restlimit.NoRetry(restlimit.New(l, time.Now, log)))))
}

func TestNotInGuild(t *testing.T) {
	t.Parallel()
	tests := []struct {
		err  error
		want bool
	}{
		{&rest.Error{Code: rest.JSONErrorCodeMissingAccess}, true},
		{fmt.Errorf("wrapped: %w", &rest.Error{Code: rest.JSONErrorCodeUnknownGuild}), true},
		{&rest.Error{Code: rest.JSONErrorCodeLackPermissionsToPerformAction}, false},
		{errors.New("plain"), false},
	}
	for _, tt := range tests {
		if got := NotInGuild(tt.err); got != tt.want {
			t.Errorf("NotInGuild(%v) = %v, want %v", tt.err, got, tt.want)
		}
	}
}

// TestLimits pins the queue byte budget ADR 0014 G9 gives the module: 512 KiB a shard.
func TestLimits(t *testing.T) {
	t.Parallel()
	if got := (&Module{}).Limits(); got != (core.Limits{QueueBytes: 4 << 20}) {
		t.Errorf("Limits() = %+v, want QueueBytes 4 MiB and the host's other defaults", got)
	}
}
