package main

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/cmdsync"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/host"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/logtest"
	"github.com/hazptr/kei-kun/internal/permissions"
)

// noReport is a permissions check that knows nothing yet.
type noReport struct{}

func (noReport) Report() permissions.Report { return permissions.Report{} }

// syncHost starts a host with cmdsync alone over r, in a server whose roles are cached.
func syncHost(t *testing.T, r *discordtest.Rest) (*host.Host, *logtest.Log) {
	t.Helper()
	logs := &logtest.Log{}
	log := slog.New(logs)
	h := host.New(host.Config{Locales: i18ntest.Fixed{Printer: i18ntest.Catalog(t).Printer()}, GuildID: discordtest.GuildID, Intents: intents, Inline: true}, log)
	caches := discordtest.Caches()
	joinGuild(caches, discordtest.GuildID, 0)
	if err := h.Register(cmdsync.New(r, discordtest.SelfID, discordtest.GuildID, h, noCaps{}, caches, noReport{}, log)); err != nil {
		t.Fatal(err)
	}
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	return h, logs
}

// TestStartNoAccess: Discord refusing the commands with Missing Access (50001) ends no start: one warning
// with the guild and the invite link, the health with it, and the bot runs on.
func TestStartNoAccess(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	r.Fail(discordtest.MethodSetGuildCommands, &rest.Error{Code: rest.JSONErrorCodeMissingAccess})
	h, logs := syncHost(t, r)
	t.Cleanup(func() { _ = h.Shutdown(context.WithoutCancel(t.Context())) })
	const refused = "not in the server or the bot lacks the applications.commands scope"
	waitFor(t, "the warning", func() bool { return len(logs.At(slog.LevelWarn, refused)) == 1 })
	warn := logs.At(slog.LevelWarn, refused)[0]
	wantURL := "https://discord.com/oauth2/authorize?client_id=" + discordtest.SelfID.String()
	if warn.Attrs["guild_id"] != discordtest.GuildID.String() || !strings.HasPrefix(warn.Attrs["invite_url"], wantURL) {
		t.Errorf("warning = %v", warn)
	}
	rows := h.Health(t.Context())
	i := slices.IndexFunc(rows, func(r core.ModuleHealth) bool { return r.Module == "cmdsync" })
	if i < 0 || rows[i].State != core.StateDegraded || len(rows[i].Health.Problems) != 1 || rows[i].Health.Problems[0].Fix == nil {
		t.Errorf("health = %+v, want cmdsync Degraded with the invite", rows)
	}
}

// TestShutdownDuringRetry: a shutdown while cmdsync waits between tries returns at once, well
// within drainTimeout, with nothing left running.
func TestShutdownDuringRetry(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	r.Fail(discordtest.MethodSetGuildCommands, &rest.Error{Code: rest.JSONErrorCodeInvalidFormBody})
	h, logs := syncHost(t, r)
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

// noCaps knows no capability: no command is hidden from the picker.
type noCaps struct{}

func (noCaps) Capability(core.CapID) (core.Capability, bool) { return core.Capability{}, false }

func (noCaps) GrantedTo(core.CapID) (roles []snowflake.ID, everyone, hand bool) {
	return nil, false, false
}
