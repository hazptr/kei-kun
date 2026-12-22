package main

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/cmdsync"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/permissions"
)

// records captures log records with their attributes.
type records struct {
	mu   sync.Mutex
	recs []slog.Record
}

func (r *records) Enabled(context.Context, slog.Level) bool { return true }

func (r *records) Handle(_ context.Context, rec slog.Record) error {
	r.mu.Lock()
	r.recs = append(r.recs, rec.Clone())
	r.mu.Unlock()
	return nil
}

func (r *records) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r *records) WithGroup(string) slog.Handler      { return r }

// find returns the attributes of the records with msg at level, as strings.
func (r *records) find(level slog.Level, msg string) []map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []map[string]string
	for i := range r.recs {
		rec := &r.recs[i]
		if rec.Level != level || rec.Message != msg {
			continue
		}
		attrs := map[string]string{}
		rec.Attrs(func(a slog.Attr) bool {
			attrs[a.Key] = a.Value.String()
			return true
		})
		out = append(out, attrs)
	}
	return out
}

// opener records that the gateway was opened.
type opener struct{ opened bool }

func (o *opener) OpenGateway(context.Context) error {
	o.opened = true
	return nil
}

// noReport is a permissions check that knows nothing yet.
type noReport struct{}

func (noReport) Report() permissions.Report { return permissions.Report{} }

// TestConnectNotInGuild: Discord refusing the commands with Missing Access (50001) is no fatal
// error: one warning with the guild and the invite link, the gateway opens, and the server's
// GUILD_CREATE (a join) wakes cmdsync's job, which registers the commands.
func TestConnectNotInGuild(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	refused := true
	r.FailWhere(discordtest.MethodSetGuildCommands, &rest.Error{Code: rest.JSONErrorCodeMissingAccess},
		func(discordtest.Call) bool { return refused })
	logs := &records{}
	log := slog.New(logs)
	h := host.New(host.Config{Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID, Intents: intents, Inline: true}, log)
	cs := cmdsync.New(r, discordtest.SelfID, discordtest.GuildID, h, noCaps{}, noReport{}, log)
	if err := h.Register(cs); err != nil {
		t.Fatal(err)
	}
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Shutdown(context.WithoutCancel(t.Context())) })

	if pending, denied := (commandsView{cs}).CommandsState(); pending || denied {
		t.Errorf("before the first result: pending %v, refused %v; want neither", pending, denied)
	}
	gw := &opener{}
	if err := connect(t.Context(), cs, gw, false); err != nil {
		t.Fatalf("connect = %v, want nil", err)
	}
	if !gw.opened {
		t.Error("gateway not opened")
	}
	warns := logs.find(slog.LevelWarn, "not in the server or the bot lacks the applications.commands scope")
	wantURL := "https://discord.com/oauth2/authorize?client_id=" + discordtest.SelfID.String()
	if len(warns) != 1 || warns[0]["guild_id"] != discordtest.GuildID.String() ||
		!strings.HasPrefix(warns[0]["invite_url"], wantURL) {
		t.Errorf("warnings = %v", warns)
	}
	if st := cmdsyncState(t, h); st != core.StateDegraded {
		t.Errorf("cmdsync state = %v, want degraded", st)
	}
	if pending, denied := (commandsView{cs}).CommandsState(); !pending || !denied {
		t.Errorf("dashboard's commands = pending %v, refused %v; want both", pending, denied)
	}

	refused = false // invited
	h.OnEvent(discordtest.GuildJoin(nil, discordtest.GuildID))
	waitFor(t, "the join's registration", func() bool { return len(logs.find(slog.LevelInfo, "commands registered")) == 1 })
	if n := setGuildCommands(r); n != 2 {
		t.Errorf("SetGuildCommands calls = %d, want 2 (start, then the join)", n)
	}
	if st := cmdsyncState(t, h); st != core.StateOK {
		t.Errorf("cmdsync state = %v, want ok", st)
	}
	if pending, denied := (commandsView{cs}).CommandsState(); pending || denied {
		t.Errorf("dashboard's commands = pending %v, refused %v; want neither", pending, denied)
	}
}

// TestShutdownDuringRetry: a shutdown while cmdsync waits between tries returns at once, well
// within drainTimeout, with nothing left running.
func TestShutdownDuringRetry(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	r.Fail(discordtest.MethodSetGuildCommands, &rest.Error{Code: rest.JSONErrorCodeInvalidFormBody})
	logs := &records{}
	log := slog.New(logs)
	h := host.New(host.Config{Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID, Intents: intents}, log)
	if err := h.Register(cmdsync.New(r, discordtest.SelfID, discordtest.GuildID, h, noCaps{}, noReport{}, log)); err != nil {
		t.Fatal(err)
	}
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.OnEvent(discordtest.GuildJoin(nil, discordtest.GuildID))
	waitFor(t, "the first failed try", func() bool { return len(logs.find(slog.LevelWarn, "register commands failed")) == 1 })

	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), drainTimeout)
	defer cancel()
	start := time.Now()
	if err := h.Shutdown(ctx); err != nil {
		t.Errorf("Shutdown = %v, want nil", err)
	}
	if d := time.Since(start); d > drainTimeout/10 {
		t.Errorf("Shutdown took %v, want well under %v", d, drainTimeout)
	}
	logs.mu.Lock()
	defer logs.mu.Unlock()
	for i := range logs.recs {
		if strings.Contains(logs.recs[i].Message, "still running") {
			t.Errorf("logged %q", logs.recs[i].Message)
		}
	}
}

// setGuildCommands counts r's SetGuildCommands calls.
func setGuildCommands(r *discordtest.Rest) int {
	n := 0
	calls := r.Calls()
	for i := range calls {
		if calls[i].Method == discordtest.MethodSetGuildCommands {
			n++
		}
	}
	return n
}

// waitFor waits up to five seconds for cond, failing the test with what.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// cmdsyncState is the cmdsync row's state in h's health report.
func cmdsyncState(t *testing.T, h *host.Host) core.State {
	t.Helper()
	rows := h.Health(t.Context())
	for i := range rows {
		if rows[i].Module == "cmdsync" {
			return rows[i].State
		}
	}
	t.Fatal("no cmdsync row")
	return 0
}

// noCaps knows no capability: no command is hidden from the picker.
type noCaps struct{}

func (noCaps) Capability(core.CapID) (core.Capability, bool) { return core.Capability{}, false }
