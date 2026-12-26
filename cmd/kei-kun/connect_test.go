package main

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/cmdsync"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logtest"
	"github.com/hazptr/kei-kun/internal/permissions"
)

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
	logs := &logtest.Log{}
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

	gw := &opener{}
	if err := connect(t.Context(), cs, gw, false); err != nil {
		t.Fatalf("connect = %v, want nil", err)
	}
	if !gw.opened {
		t.Error("gateway not opened")
	}
	warns := logs.At(slog.LevelWarn, "not in the server or the bot lacks the applications.commands scope")
	wantURL := "https://discord.com/oauth2/authorize?client_id=" + discordtest.SelfID.String()
	if len(warns) != 1 || warns[0].Attrs["guild_id"] != discordtest.GuildID.String() ||
		!strings.HasPrefix(warns[0].Attrs["invite_url"], wantURL) {
		t.Errorf("warnings = %v", warns)
	}
	if st := cmdsyncState(t, h); st != core.StateDegraded {
		t.Errorf("cmdsync state = %v, want degraded", st)
	}

	refused = false // invited
	h.OnEvent(discordtest.GuildJoin(nil, discordtest.GuildID))
	waitFor(t, "the join's registration", func() bool { return len(logs.At(slog.LevelInfo, "commands registered")) == 1 })
	if n := setGuildCommands(r); n != 2 {
		t.Errorf("SetGuildCommands calls = %d, want 2 (start, then the join)", n)
	}
	if st := cmdsyncState(t, h); st != core.StateOK {
		t.Errorf("cmdsync state = %v, want ok", st)
	}
}

// TestShutdownDuringRetry: a shutdown while cmdsync waits between tries returns at once, well
// within drainTimeout, with nothing left running.
func TestShutdownDuringRetry(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	r.Fail(discordtest.MethodSetGuildCommands, &rest.Error{Code: rest.JSONErrorCodeInvalidFormBody})
	logs := &logtest.Log{}
	log := slog.New(logs)
	h := host.New(host.Config{Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID, Intents: intents}, log)
	if err := h.Register(cmdsync.New(r, discordtest.SelfID, discordtest.GuildID, h, noCaps{}, noReport{}, log)); err != nil {
		t.Fatal(err)
	}
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.OnEvent(discordtest.GuildJoin(nil, discordtest.GuildID))
	waitFor(t, "the first failed try", func() bool { return len(logs.At(slog.LevelWarn, "register commands failed")) == 1 })

	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), drainTimeout)
	defer cancel()
	start := time.Now()
	if err := h.Shutdown(ctx); err != nil {
		t.Errorf("Shutdown = %v, want nil", err)
	}
	if d := time.Since(start); d > drainTimeout/10 {
		t.Errorf("Shutdown took %v, want well under %v", d, drainTimeout)
	}
	for _, r := range logs.All() {
		if strings.Contains(r.Message, "still running") {
			t.Errorf("logged %q", r)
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
	for deadline := time.Now().Add(10 * time.Second); !cond(); {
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
