package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/botprofile"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/gwwatch"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// testOps are the hostOps of a host whose client opens no gateway.
func testOps() hostOps { return hostOps{presence: botprofile.NewPresence()} }

// savedShared is a shared group a test saves.
type savedShared struct{ v atomic.Pointer[core.Shared] }

func (s *savedShared) Current() core.Shared { return *s.v.Load() }

func (s *savedShared) save(b core.BotProfile) { s.v.Store(&core.Shared{Bot: b}) }

// TestProfileWiring runs the client newBot builds and the host built on it against a fake Discord:
// the identify carries the stored status, a save goes out, and goes out again after a resume.
func TestProfileWiring(t *testing.T) {
	t.Parallel()
	gw := discordtest.NewGateway(t)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/gateway":
			_, _ = w.Write([]byte(`{"url":"` + gw.URL + `"}`)) // test server
		case r.Method == http.MethodPut:
			_, _ = w.Write([]byte(`[]`)) // test server
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":0,"message":"404: Not Found"}`)) // test server
		}
	}))
	t.Cleanup(api.Close)
	m := base()
	m["DISCORD_TOKEN"] = inviteToken
	cfg, err := LoadConfig(env(m))
	if err != nil {
		t.Fatal(err)
	}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	log, pool := slog.New(slog.DiscardHandler), testdb.Pool(t)
	client, guard, presence, err := newBot(cfg, discordtest.GuildID, binding.NewStore(pool), privateCheck{}, newRateLimiter(log), gwwatch.New(log), log,
		bot.WithGatewayConfigOpts(gateway.WithCompression(gateway.CompressionNone)),
		bot.WithRestClientConfigOpts(rest.WithURL(api.URL)))
	if err != nil {
		t.Fatal(err)
	}
	shared := &savedShared{}
	shared.save(core.BotProfile{StatusType: core.BotStatusWatching, StatusText: "the logs", Presence: core.BotIdle})
	set := defaultSettings()
	set.shared.src = shared
	built, err := buildHost(t.Context(), cfg, discordtest.GuildID, set, pool, i18ntest.Catalog(t), client, client.Gateway,
		guard, nil, log, hostOps{presence: presence})
	if err != nil {
		t.Fatal(err)
	}
	if err = built.host.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer stopHost(t, built.host, built.posts)
	if err = client.OpenGateway(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer client.Gateway.Close(context.WithoutCancel(t.Context()))

	check := func(step string, sent []byte, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(string(sent), w) {
				t.Errorf("%s without %s: %s", step, w, sent)
			}
		}
	}
	check("identify", gw.Next(t, gateway.OpcodeIdentify), `"presence":{`, `"name":"the logs"`, `"type":3`, `"status":"idle"`)
	shared.save(core.BotProfile{StatusType: core.BotStatusPlaying, StatusText: "saved", Presence: core.BotDND})
	saved := []string{`"name":"saved"`, `"type":0`, `"status":"dnd"`}
	check("update", gw.Next(t, gateway.OpcodePresenceUpdate), saved...)
	gw.Drop(4000)
	gw.Next(t, gateway.OpcodeResume)
	check("after the resume", gw.Next(t, gateway.OpcodePresenceUpdate), saved...)
}

// TestLoginsWatched: newBot's gateway logs in through the watch as well as the presence: once the
// logins are used up, an open waits and makes no connection.
func TestLoginsWatched(t *testing.T) {
	t.Parallel()
	fake := discordtest.NewGateway(t)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"url":"` + fake.URL + `"}`)) // test server
	}))
	t.Cleanup(api.Close)
	m := base()
	m["DISCORD_TOKEN"] = inviteToken
	cfg, err := LoadConfig(env(m))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	watch := gwwatch.New(log)
	client, _, _, err := newBot(cfg, discordtest.GuildID, binding.NewStore(testdb.Pool(t)), privateCheck{}, newRateLimiter(log), watch, log,
		bot.WithGatewayConfigOpts(gateway.WithCompression(gateway.CompressionNone)),
		bot.WithRestClientConfigOpts(rest.WithURL(api.URL)))
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if err = watch.Logins().Wait(t.Context(), 0); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if err = client.OpenGateway(ctx); !errors.Is(err, context.DeadlineExceeded) || fake.Connections() != 0 {
		t.Errorf("open = %v after %d connections, want it to wait", err, fake.Connections())
	}
}

// TestHostNeedsPresence: a host without the client's presence isn't built; its status would be
// missing without a sign.
func TestHostNeedsPresence(t *testing.T) {
	t.Parallel()
	cfg, err := LoadConfig(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = buildHost(t.Context(), cfg, discordtest.GuildID, defaultSettings(), testdb.Pool(t), i18ntest.Catalog(t),
		discordtest.Client(&discordtest.Rest{}), readyGateway{}, boundGuard(t, discordtest.GuildID), nil,
		slog.New(slog.DiscardHandler), hostOps{}); err == nil || !strings.Contains(err.Error(), "presence") {
		t.Errorf("buildHost = %v, want no presence", err)
	}
}

// TestSharedRevision: a save of the registered shared group changes the revision a refused
// description waits for.
func TestSharedRevision(t *testing.T) {
	t.Parallel()
	set, _ := load(t, testdb.Pool(t), base())
	revision := sharedRevision(set)
	before := revision()
	g, ok := set.registry.Group("shared")
	if !ok {
		t.Fatal("no shared group")
	}
	if _, err := g.Set(t.Context(), settings.Actor{Via: settings.ViaDashboard, UserID: 42},
		settings.Patch{BaseVersion: before, Values: map[string]json.RawMessage{"bot_status_text": json.RawMessage(`"x"`)}}); err != nil {
		t.Fatal(err)
	}
	if after := revision(); before == 0 || after <= before {
		t.Errorf("revision %d, then %d after a save", before, after)
	}
}

// TestStoredProfileInvalid: a stored status type the bot doesn't know makes shared invalid; the
// profile's service still runs, online without a status, and leaves the description alone.
func TestStoredProfileInvalid(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	load(t, pool, base())
	setStored(t, pool, "shared", `{"bot_status_type": "streaming", "bot_status_text": "x", "bot_description": "x"}`)
	set, _ := load(t, pool, base())
	if set.shared.src != nil || len(set.shared.problems) != 1 || set.shared.problems[0].Field() != "shared.bot_status_type" {
		t.Fatalf("shared = %+v", set.shared)
	}
	// Any call to Discord panics: discordtest.Rest has no application.
	m := newBotProfile(set, botprofile.NewPresence(), discordtest.Client(&discordtest.Rest{}), &discordtest.Rest{}, slog.New(slog.DiscardHandler))
	jobs := m.Jobs()
	if i := slices.IndexFunc(jobs, func(j core.Job) bool { return j.Name == "description" }); i < 0 {
		t.Fatalf("jobs %+v", jobs)
	}
	for _, j := range jobs {
		ctx, cancel := context.WithCancel(t.Context())
		cancel() // each job runs once before it looks
		if err := j.Run(ctx); err != nil {
			t.Errorf("%s: %v", j.Name, err)
		}
	}
	if h := m.Health(t.Context()); len(h.Problems) != 0 {
		t.Errorf("health %+v", h.Problems)
	}
}
