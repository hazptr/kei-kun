package cmdsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/omit"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/healthtest"
	"github.com/hazptr/kei-kun/internal/permissions"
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

// noCaps knows no capability.
type noCaps struct{}

func (noCaps) Capability(core.CapID) (core.Capability, bool) { return core.Capability{}, false }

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
type gatedCaps struct{}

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
// permission, subcommands requiring different permissions (ADR 0018 §6, ADR 0022 §1).
func TestCommandsPickerVisibility(t *testing.T) {
	t.Parallel()
	m := New(&discordtest.Rest{}, discordtest.SelfID, discordtest.GuildID, gatedHost{}, gatedCaps{}, in{}, slog.New(slog.DiscardHandler))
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
	m := New(&discordtest.Rest{}, discordtest.SelfID, discordtest.GuildID, gatedHost{}, gatedCaps{}, in{}, slog.New(slog.DiscardHandler))
	if got, want := m.PickerCaps(), map[core.CapID]bool{"m.ban": true}; !maps.Equal(got, want) {
		t.Errorf("PickerCaps = %v, want %v", got, want)
	}
}

// TestSyncPayload: the commands go to Discord with their type and, for a command a Required
// capability gates, default_member_permissions as Discord reads it; the others without the
// field.
func TestSyncPayload(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	m := New(r, discordtest.SelfID, discordtest.GuildID, gatedHost{}, gatedCaps{}, in{}, slog.New(slog.DiscardHandler))
	if err := m.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range r.GuildCommands(discordtest.GuildID) {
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
		"warn":       {`"type":1`},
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

// logs records each record's level and message.
type logs struct {
	mu  sync.Mutex
	all []string
}

func (l *logs) Enabled(context.Context, slog.Level) bool { return true }
func (l *logs) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	l.all = append(l.all, r.Level.String()+" "+r.Message)
	l.mu.Unlock()
	return nil
}
func (l *logs) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *logs) WithGroup(string) slog.Handler      { return l }

func (l *logs) count(entry string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, e := range l.all {
		if e == entry {
			n++
		}
	}
	return n
}

const accessWarning = "WARN not in the server or the bot lacks the applications.commands scope"

// env is a module on a fake REST client whose SetGuildCommands fails while fail returns an
// error, with its waits recorded instead of slept.
type env struct {
	m     *Module
	r     *discordtest.Rest
	logs  *logs
	mu    sync.Mutex
	fail  []error // the next calls' errors, in order; nil or empty: success
	waits []time.Duration
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{r: &discordtest.Rest{}, logs: &logs{}}
	for _, err := range []error{errAccess, errOther} {
		e.r.FailWhere(discordtest.MethodSetGuildCommands, err, func(discordtest.Call) bool { return e.pop(err) })
	}
	e.m = New(e.r, discordtest.SelfID, discordtest.GuildID, fakeHost{}, noCaps{}, in{}, slog.New(e.logs))
	e.m.sleep = func(_ context.Context, d time.Duration) error {
		e.mu.Lock()
		e.waits = append(e.waits, d)
		e.mu.Unlock()
		return nil
	}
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
type in struct{ out bool }

func (m in) Report() permissions.Report {
	if m.out {
		return permissions.Report{Server: permissions.MembershipOut}
	}
	return permissions.Report{Server: permissions.MembershipIn}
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
// server or not, and refused or unanswered for another reason.
func TestHealth(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	pending := e.health(t)
	e.failNext(errAccess)
	_ = e.m.Sync(t.Context())
	noAccess := e.health(t)
	e.m.perms = in{out: true}
	notIn := e.health(t)
	e.failNext(errOther)
	_ = e.m.Sync(t.Context())
	refused := e.health(t)
	e.m.mu.Lock()
	e.m.state.Cause = ""
	e.m.mu.Unlock()
	noAnswer := e.health(t)
	_ = e.m.Sync(t.Context())
	healthtest.Golden(t, []healthtest.Case{
		{Name: "registered", Health: e.health(t)},
		{Name: "not yet", Health: pending},
		{Name: "no access", Health: noAccess},
		{Name: "not in the server", Health: notIn},
		{Name: "refused", Health: refused},
		{Name: "no answer", Health: noAnswer},
	})
}

var (
	errAccess = &rest.Error{Code: rest.JSONErrorCodeMissingAccess, Message: "Missing Access"}
	errOther  = &rest.Error{Code: rest.JSONErrorCodeInvalidFormBody, Message: "Invalid Form Body"}
)

const detailOther = "Commands not registered. Discord says: Invalid Form Body"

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

func TestSync(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if e.m.Name() != "cmdsync" {
		t.Errorf("Name = %q", e.m.Name())
	}
	wantHealth(t, e.health(t), "Commands not registered")
	if err := e.m.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if e.syncs() != 1 || len(e.r.GuildCommands(discordtest.GuildID)) != 1 {
		t.Errorf("syncs = %d, commands = %v", e.syncs(), e.r.GuildCommands(discordtest.GuildID))
	}
	if st := e.m.State(); st != (State{Registered: true}) {
		t.Errorf("State = %+v", st)
	}
	wantHealth(t, e.health(t), "ok")
}

// TestSyncAtStart: an access refusal is no error, warns once over repeated refusals and leaves
// the bot not in the server; another failure is returned.
func TestSyncAtStart(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.failNext(errAccess, errAccess, errAccess)
	for range 3 {
		if err := e.m.Sync(t.Context()); err != nil {
			t.Fatalf("refused Sync = %v, want nil", err)
		}
	}
	if n := e.logs.count(accessWarning); n != 1 {
		t.Errorf("access warnings = %d, want 1", n)
	}
	if st := e.m.State(); st != (State{NotInServer: true}) {
		t.Errorf("State = %+v", st)
	}
	wantHealth(t, e.health(t), "invite")

	e2 := newEnv(t)
	e2.failNext(errOther)
	if err := e2.m.Sync(t.Context()); err == nil {
		t.Error("Sync = nil, want the error")
	}
	if st := e2.m.State(); st != (State{Failed: true, Cause: "Invalid Form Body"}) {
		t.Errorf("State = %+v", st)
	}
	wantHealth(t, e2.health(t), detailOther)
}

// TestJoinRetries: a GuildJoin wakes the job, which tries three times over a minute, logging
// each try; a later try that works ends it.
func TestJoinRetries(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.startJob(t)
		e.failNext(errOther)
		join := handler[*events.GuildJoin](t, e.m)
		if err := join(discordtest.GuildJoin(nil, discordtest.GuildID)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if e.syncs() != 2 || !slices.Equal(e.waits, []time.Duration{20 * time.Second}) {
			t.Errorf("syncs, waits = %d, %v", e.syncs(), e.waits)
		}
		if e.logs.count("WARN register commands failed") != 1 || e.logs.count("INFO commands registered") != 1 {
			t.Errorf("logs = %q", e.logs.all)
		}
		wantHealth(t, e.health(t), "ok")
	})
}

// TestJoinFailsThenReady: a failure on every try of a GuildJoin is logged and leaves the
// commands pending with the cause; every GuildReady registers them again.
func TestJoinFailsThenReady(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.startJob(t)
		if err := e.m.Sync(t.Context()); err != nil {
			t.Fatal(err)
		}
		e.failNext(errOther, errOther, errOther)
		join := handler[*events.GuildJoin](t, e.m)
		ready := handler[*events.GuildReady](t, e.m)
		if err := join(discordtest.GuildJoin(nil, discordtest.GuildID)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if e.syncs() != 4 || !slices.Equal(e.waits, []time.Duration{20 * time.Second, 40 * time.Second}) {
			t.Errorf("syncs, waits = %d, %v; want 4, [20s 40s]", e.syncs(), e.waits)
		}
		if e.logs.count("WARN register commands failed") != 2 || e.logs.count("ERROR register commands failed") != 1 {
			t.Errorf("logs = %q", e.logs.all)
		}
		wantHealth(t, e.health(t), detailOther)
		for want := 5; want <= 6; want++ { // registered or not, each READY registers them
			if err := ready(discordtest.GuildReady(nil, discordtest.GuildID)); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if e.syncs() != want {
				t.Errorf("syncs = %d, want %d", e.syncs(), want)
			}
			wantHealth(t, e.health(t), "ok")
		}
	})
}

// TestKickThenReinvite: a GuildLeave marks the bot not in the server (Degraded, the invite
// link) without a registration; the re-invite arriving as a GuildReady registers them.
func TestKickThenReinvite(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.startJob(t)
		if err := e.m.Sync(t.Context()); err != nil {
			t.Fatal(err)
		}
		wantHealth(t, e.health(t), "ok")
		leave := handler[*events.GuildLeave](t, e.m)
		ready := handler[*events.GuildReady](t, e.m)
		if err := leave(discordtest.GuildLeave(nil, discordtest.GuildID)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if e.logs.count("WARN removed from the server") != 1 || e.syncs() != 1 {
			t.Errorf("syncs = %d, logs = %q", e.syncs(), e.logs.all)
		}
		if st := e.m.State(); st != (State{NotInServer: true}) {
			t.Errorf("State = %+v", st)
		}
		wantHealth(t, e.health(t), "invite")
		if err := ready(discordtest.GuildReady(nil, discordtest.GuildID)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if e.syncs() != 2 || e.logs.count("INFO commands registered") != 1 {
			t.Errorf("syncs = %d, logs = %q", e.syncs(), e.logs.all)
		}
		wantHealth(t, e.health(t), "ok")
	})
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

// TestJobStopsInWait: the job's context ending during a wait between tries ends the job at
// once, with no error and no failure logged.
func TestJobStopsInWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.m.sleep = sleep
		e.failNext(errOther)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error)
		go func() { done <- e.m.Jobs()[0].Run(ctx) }()
		e.m.wakeJob("guild_join")
		synctest.Wait() // the job sleeps its 20 s
		start := time.Now()
		cancel()
		if err := <-done; err != nil {
			t.Errorf("job = %v, want nil", err)
		}
		if d := time.Since(start); d != 0 {
			t.Errorf("job ended after %v, want at once", d)
		}
		if e.syncs() != 1 || e.logs.count("ERROR register commands failed") != 0 {
			t.Errorf("syncs = %d, logs = %q", e.syncs(), e.logs.all)
		}
		wantHealth(t, e.health(t), detailOther)
	})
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
