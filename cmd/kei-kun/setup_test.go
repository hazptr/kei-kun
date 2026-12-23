package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/gwwatch"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// privateCheck answers every application check private, at Discord's time date.
type privateCheck struct{ date time.Time }

func (c privateCheck) Check(ctx context.Context) (binding.Answer, error) {
	if err := ctx.Err(); err != nil {
		return binding.Answer{}, err
	}
	return binding.Answer{Date: c.date}, nil
}

// noLeaves accepts every leave.
type noLeaves struct{}

func (noLeaves) LeaveGuild(snowflake.ID, ...rest.RequestOpt) error { return nil }

// noMembers answers every member request with none.
type noMembers struct{}

func (noMembers) RequestMembersWithQuery(context.Context, snowflake.ID, bool, string, int) ([]discord.Member, error) {
	return nil, nil
}

// noBinds refuses binding: a guard built bound never binds.
type noBinds struct{}

func (noBinds) Bind(context.Context, snowflake.ID) (binding.Binding, bool, error) {
	return binding.Binding{}, false, errors.New("bind: not expected")
}

// boundGuard is a guard bound to guild over fakes.
func boundGuard(tb testing.TB, guild snowflake.ID) *binding.Guard {
	tb.Helper()
	g, err := binding.NewGuard(binding.GuardDeps{
		Log: slog.New(slog.DiscardHandler), Bound: guild, Store: noBinds{}, Check: privateCheck{},
		Rest: noLeaves{}, Caches: discordtest.Caches(), Members: noMembers{},
	})
	if err != nil {
		tb.Fatal(err)
	}
	return g
}

// gatewayFake opens and closes as a step of o; open runs onOpen, then returns err.
type gatewayFake struct {
	o      *order
	err    error
	onOpen func(ctx context.Context)
	opens  int
}

func (g *gatewayFake) OpenGateway(ctx context.Context) error {
	g.opens++
	g.o.add("open")
	if g.onOpen != nil {
		g.onOpen(ctx)
	}
	return g.err
}

func (g *gatewayFake) Close(context.Context) { g.o.add("gateway") }

// hostFake is a host whose Start and Shutdown are steps of o, named name.
type hostFake struct {
	o                     *order
	name                  string
	startErr, shutdownErr error
}

func (h hostFake) Start(context.Context) error {
	h.o.add(h.name + " start")
	return h.startErr
}

func (h hostFake) Shutdown(context.Context) error {
	h.o.add(h.name)
	return h.shutdownErr
}

// stepHost wraps a real host, recording its shutdown as a step of o.
type stepHost struct {
	runHost
	o    *order
	name string
}

func (h stepHost) Shutdown(ctx context.Context) error {
	h.o.add(h.name)
	return h.runHost.Shutdown(ctx)
}

// syncFake is a command sync failing with err.
type syncFake struct{ err error }

func (s syncFake) Sync(context.Context) error { return s.err }

// postsFake closes as a step of o.
type postsFake struct{ o *order }

func (p postsFake) Close(context.Context) error {
	p.o.add("logpost")
	return nil
}

type shadowFake struct{ o *order }

func (s shadowFake) Close(context.Context) error {
	s.o.add("shadowlog")
	return nil
}

// waiter binds when bound is closed, to guild.
type waiter struct {
	bound chan struct{}
	guild snowflake.ID
}

func (w waiter) Bound(ctx context.Context) (snowflake.ID, error) {
	select {
	case <-w.bound:
		return w.guild, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// testProcess is a process over fakes recording into o; unbound, its setup host binds to
// discordtest.GuildID when the gateway opens, and the store holds that binding.
func testProcess(o *order, gw *gatewayFake, unbound bool, build func(context.Context, binding.Binding) (fullBot, error),
) process {
	p := process{
		open: gw, gateway: gw, rest: restStep{o: o}, pool: poolStep{o: o}, build: build,
		log:   slog.New(slog.DiscardHandler),
		store: &fakeBindings{b: binding.Binding{Guild: discordtest.GuildID, Via: binding.ViaJoin}, bound: true},
	}
	if unbound {
		w := waiter{bound: make(chan struct{}), guild: discordtest.GuildID}
		p.setup, p.guard = hostFake{o: o, name: "setup host"}, w
		if gw.onOpen == nil {
			gw.onOpen = func(context.Context) { close(w.bound) }
		}
	}
	return p
}

// TestConnectOpensGatewayUnlessOpened: the gateway is opened once unless the setup mode opened
// it; an already connected gateway counts as opened, any other error is returned.
func TestConnectOpensGatewayUnlessOpened(t *testing.T) {
	t.Parallel()
	failed := errors.New("dial: refused")
	tests := []struct {
		name   string
		opened bool
		err    error
		opens  int
		want   error
	}{
		{"opened by setup", true, nil, 0, nil},
		{"not opened", false, nil, 1, nil},
		{"already connected", false, discord.ErrGatewayAlreadyConnected, 1, nil},
		{"open fails", false, failed, 1, failed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gw := &gatewayFake{o: &order{}, err: tt.err}
			err := connect(t.Context(), syncFake{}, gw, tt.opened)
			if gw.opens != tt.opens || !errors.Is(err, tt.want) || (tt.want == nil) != (err == nil) {
				t.Errorf("connect = %v with %d opens; want %v with %d", err, gw.opens, tt.want, tt.opens)
			}
		})
	}
}

// TestSetupSignal: a signal in setup mode closes the gateway, then shuts the setup host down,
// then closes the REST client and the pool; a clean stop.
func TestSetupSignal(t *testing.T) {
	t.Parallel()
	o := &order{}
	ctx, cancel := context.WithCancel(t.Context())
	gw := &gatewayFake{o: o, onOpen: func(context.Context) { cancel() }} // the signal, once open
	p := testProcess(o, gw, true, func(context.Context, binding.Binding) (fullBot, error) {
		t.Error("full bot built")
		return fullBot{}, errors.New("not expected")
	})
	if err := p.run(ctx, binding.Binding{}, func() { o.add("stop") }); err != nil {
		t.Errorf("run = %v, want nil", err)
	}
	// stop first: a second signal kills the process while it shuts down.
	if want := []string{"setup host start", "open", "stop", "gateway", "setup host", "rest", "pool"}; !slices.Equal(o.get(), want) {
		t.Errorf("steps = %q, want %q", o.get(), want)
	}
}

// TestSetupFailures: a setup host that fails to start ends the start before the gateway opens;
// a handover whose setup host doesn't drain in time, or whose stored binding isn't the bound
// server, closes the gateway and ends it without building the full host (one live host).
func TestSetupFailures(t *testing.T) {
	t.Parallel()
	failed := errors.New("boom")
	tests := []struct {
		name  string
		setup hostFake
		store *fakeBindings
		want  []string
		err   string
	}{
		{
			"start",
			hostFake{name: "setup host", startErr: failed},
			nil,
			[]string{"setup host start", "rest", "pool"},
			"start setup host: boom",
		},
		{
			"drain timeout",
			hostFake{name: "setup host", shutdownErr: context.DeadlineExceeded},
			nil,
			[]string{"setup host start", "open", "setup host", "gateway", "rest", "pool"},
			"shut down setup host: context deadline exceeded",
		},
		{
			"other binding",
			hostFake{name: "setup host"},
			&fakeBindings{b: binding.Binding{Guild: testGuild, Via: binding.ViaJoin}, bound: true},
			[]string{"setup host start", "open", "setup host", "gateway", "rest", "pool"},
			"load binding: stored 349436576037732353, bound 1215000000000000001",
		},
		{
			"store down",
			hostFake{name: "setup host"},
			&fakeBindings{err: failed},
			[]string{"setup host start", "open", "setup host", "gateway", "rest", "pool"},
			"load binding: boom",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			o := &order{}
			p := testProcess(o, &gatewayFake{o: o}, true, func(context.Context, binding.Binding) (fullBot, error) {
				t.Error("full bot built")
				return fullBot{}, errors.New("not expected")
			})
			tt.setup.o = o
			p.setup = tt.setup
			if tt.store != nil {
				p.store = tt.store
			}
			err := p.run(t.Context(), binding.Binding{}, func() {})
			if err == nil || err.Error() != tt.err {
				t.Errorf("run = %v, want %q", err, tt.err)
			}
			if !slices.Equal(o.get(), tt.want) {
				t.Errorf("steps = %q, want %q", o.get(), tt.want)
			}
		})
	}
}

// TestSetupGatewayFails: a gateway that fails to open in setup mode shuts the setup host down,
// closes the REST client and the pool, and ends the start with the error.
func TestSetupGatewayFails(t *testing.T) {
	t.Parallel()
	o := &order{}
	gw := &gatewayFake{o: o, err: errors.New("authentication failed"), onOpen: func(context.Context) {}}
	p := testProcess(o, gw, true, nil)
	err := p.run(t.Context(), binding.Binding{}, func() {})
	if err == nil || err.Error() != "open gateway: authentication failed" {
		t.Errorf("run = %v", err)
	}
	if want := []string{"setup host start", "open", "setup host", "rest", "pool"}; !slices.Equal(o.get(), want) {
		t.Errorf("steps = %q, want %q", o.get(), want)
	}
}

// TestFailuresAfterBind: with no live host (settings load, building or starting the full host
// failing), the gateway the setup mode opened, the REST client and the pool are closed and the
// error ends the start; a failed Sync takes the full shutdown path. A step failing on a signal
// during the handover is a clean stop. Bound at start, the gateway was never opened.
func TestFailuresAfterBind(t *testing.T) {
	t.Parallel()
	failed := errors.New("boom")
	full := func(o *order, startErr, syncErr error) func(context.Context, binding.Binding) (fullBot, error) {
		return func(context.Context, binding.Binding) (fullBot, error) {
			o.add("build")
			return fullBot{
				host: hostFake{o: o, name: "host", startErr: startErr}, posts: postsFake{o: o}, shadow: shadowFake{o: o},
				sync: syncFake{err: syncErr},
			}, nil
		}
	}
	tests := []struct {
		name    string
		unbound bool
		build   func(o *order) func(context.Context, binding.Binding) (fullBot, error)
		want    []string
		err     string
	}{
		{
			"settings load", true,
			func(o *order) func(context.Context, binding.Binding) (fullBot, error) {
				return func(context.Context, binding.Binding) (fullBot, error) {
					o.add("build")
					return fullBot{}, errors.New("load settings: connection reset")
				}
			},
			[]string{"build", "gateway", "rest", "pool"},
			"load settings: connection reset",
		},
		{
			"buildHost", true,
			func(o *order) func(context.Context, binding.Binding) (fullBot, error) {
				return func(context.Context, binding.Binding) (fullBot, error) {
					o.add("build")
					return fullBot{}, errors.New("register modules: boom")
				}
			},
			[]string{"build", "gateway", "rest", "pool"},
			"register modules: boom",
		},
		{
			"host start", true,
			func(o *order) func(context.Context, binding.Binding) (fullBot, error) { return full(o, failed, nil) },
			[]string{"build", "host start", "gateway", "rest", "pool"},
			"start host: boom",
		},
		{
			"sync", true,
			func(o *order) func(context.Context, binding.Binding) (fullBot, error) { return full(o, nil, failed) },
			[]string{"build", "host start", "gateway", "host", "shadowlog", "logpost", "rest", "pool"},
			"boom",
		},
		{
			"bound at start", false,
			func(o *order) func(context.Context, binding.Binding) (fullBot, error) { return full(o, failed, nil) },
			[]string{"build", "host start", "rest", "pool"},
			"start host: boom",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			o := &order{}
			gw := &gatewayFake{o: o}
			p := testProcess(o, gw, tt.unbound, tt.build(o))
			err := p.run(t.Context(), binding.Binding{Guild: discordtest.GuildID, Via: binding.ViaAdopt}, func() {})
			if err == nil || err.Error() != tt.err {
				t.Errorf("run = %v, want %q", err, tt.err)
			}
			steps := o.get()
			if tt.unbound {
				steps = slices.DeleteFunc(steps, func(s string) bool {
					return s == "setup host start" || s == "open" || s == "setup host"
				})
			}
			if !slices.Equal(steps, tt.want) {
				t.Errorf("steps = %q, want %q", o.get(), tt.want)
			}
			if tt.unbound && gw.opens != 1 {
				t.Errorf("gateway opened %d times, want once", gw.opens)
			}
		})
	}
}

// TestSignalDuringHandover: a step failing on the signal's cancelled context after the bind is
// a clean stop: no live host, gateway, REST client and pool closed.
func TestSignalDuringHandover(t *testing.T) {
	t.Parallel()
	o := &order{}
	ctx, cancel := context.WithCancel(t.Context())
	gw := &gatewayFake{o: o}
	p := testProcess(o, gw, true, func(ctx context.Context, _ binding.Binding) (fullBot, error) {
		cancel()
		return fullBot{}, ctx.Err()
	})
	if err := p.run(ctx, binding.Binding{}, func() {}); err != nil {
		t.Errorf("run = %v, want nil", err)
	}
	if want := []string{"setup host start", "open", "setup host", "gateway", "rest", "pool"}; !slices.Equal(o.get(), want) {
		t.Errorf("steps = %q, want %q", o.get(), want)
	}
}

// listenerTypes are the client's event listeners' types in dispatch order, read from disgo
// v0.20.0's event manager, which has no accessor.
func listenerTypes(t *testing.T, em bot.EventManager) []string {
	t.Helper()
	v := reflect.ValueOf(em).Elem().FieldByName("eventListeners")
	if !v.IsValid() {
		t.Fatal("disgo's event manager has no eventListeners field")
	}
	out := make([]string, 0, v.Len())
	for i := range v.Len() {
		out = append(out, v.Index(i).Elem().Type().String())
	}
	return out
}

// fakeAPI is Discord's REST API as the start uses it: the gateway's URL (building the client)
// and the guild commands' PUT, counted.
func fakeAPI(t *testing.T, puts *atomic.Int32) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/gateway":
			_, _ = w.Write([]byte(`{"url":"ws://127.0.0.1:1"}`)) // test server
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/commands"):
			puts.Add(1)
			_, _ = w.Write([]byte(`[]`)) // test server
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":0,"message":"404: Not Found"}`)) // test server
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestSetupSequence runs the setup mode as run wires it (newBot, newSetupHost, fullBuilder) on
// a real store and a real disgo client whose REST is a fake, with READY and the operator's add
// dispatched through the client's event manager: the guard is the client's first listener and
// its Chunk the client's chunking filter; a join after the first private check binds; the setup
// host shuts down before the full host is built with the bound server and added after the
// guard; the full host then receives the client's events; the gateway the setup mode opened
// isn't opened again.
func TestSetupSequence(t *testing.T) {
	t.Parallel()
	m := base()
	m["DISCORD_TOKEN"] = inviteToken
	cfg, err := LoadConfig(env(m))
	if err != nil {
		t.Fatal(err)
	}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	pool := testdb.Pool(t)
	logs := &records{}
	log := slog.New(logs)
	var puts atomic.Int32
	date := time.Now().Truncate(time.Second)
	client, guard, presence, err := newBot(cfg, 0, binding.NewStore(pool), privateCheck{date: date}, newRateLimiter(log), gwwatch.New(log), log,
		bot.WithRestClientConfigOpts(rest.WithURL(fakeAPI(t, &puts))))
	if err != nil {
		t.Fatal(err)
	}
	const guild = discordtest.GuildID
	chunk := client.MemberChunkingManager.MemberChunkingFilter()
	if chunk(guild) {
		t.Error("chunking a server before the bind")
	}
	if got := listenerTypes(t, client.EventManager); !slices.Equal(got, []string{"*binding.Guard", "*botprofile.Presence"}) {
		t.Errorf("listeners before the handover = %q", got)
	}
	sh, err := newSetupHost(cfg, setupHostDeps{guard: guard, gateway: client.Gateway, appID: client.ApplicationID}, log)
	if err != nil {
		t.Fatal(err)
	}
	wantURL := "https://discord.com/oauth2/authorize?client_id=123456789012345678" +
		"&scope=bot+applications.commands&permissions=10292083944598"
	if w := logs.find(slog.LevelWarn, "binding: not bound"); len(w) != 1 || w[0]["invite_url"] != wantURL {
		t.Errorf("setup warnings = %v", w)
	}

	join := func() *events.GuildJoin {
		return &events.GuildJoin{
			GenericGuild: &events.GenericGuild{GenericEvent: events.NewGenericEvent(client, 0, 0), GuildID: guild},
			Guild:        discord.CacheGuild{Guild: discord.Guild{ID: guild}, JoinedAt: date.Add(time.Minute)},
		}
	}
	o := &order{}
	gw := &gatewayFake{o: o, onOpen: func(context.Context) { // READY, then the operator's add
		client.EventManager.DispatchEvent(&events.Ready{GenericEvent: events.NewGenericEvent(client, 0, 0)})
		client.EventManager.DispatchEvent(join())
	}}
	build := fullBuilder(cfg, pool, i18ntest.Catalog(t), client, guard, nil, env(nil), nil, log, nil, presence)
	built := make(chan binding.Binding, 1)
	p := process{
		open: gw, gateway: gw, rest: client.Rest, pool: poolStep{o: o}, log: log, store: binding.NewStore(pool),
		setup: stepHost{runHost: sh, o: o, name: "setup host"}, guard: guard,
		build: func(ctx context.Context, b binding.Binding) (fullBot, error) {
			o.add("build")
			built <- b
			return build(ctx, b)
		},
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- p.run(ctx, binding.Binding{}, func() {}) }()

	select {
	case b := <-built:
		if want := (binding.Binding{Guild: guild, Via: binding.ViaJoin}); b != want {
			t.Errorf("full bot built for %+v, want %+v", b, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no binding")
	}
	waitFor(t, "running", func() bool { return len(logs.find(slog.LevelInfo, "running")) == 1 })
	if got := listenerTypes(t, client.EventManager); !slices.Equal(got, []string{"*binding.Guard", "*botprofile.Presence", "*host.Host"}) {
		t.Errorf("listeners = %q, want the guard, the presence, then the host", got)
	}
	if !chunk(guild) || chunk(testGuild) {
		t.Errorf("chunking filter: bound %v, other %v; want only the bound server", chunk(guild), chunk(testGuild))
	}
	if s := logs.find(slog.LevelInfo, "binding: server"); len(s) != 1 || s[0]["guild_id"] != guild.String() {
		t.Errorf("binding: server records = %v", s)
	}
	if n := puts.Load(); n != 1 {
		t.Errorf("commands registered %d times at start, want once", n)
	}
	client.EventManager.DispatchEvent(join()) // reaches the full host: cmdsync registers again
	waitFor(t, "the full host's registration", func() bool { return puts.Load() == 2 })

	cancel()
	if err := <-done; err != nil {
		t.Errorf("run = %v, want nil", err)
	}
	if want := []string{"open", "setup host", "build", "gateway", "pool"}; !slices.Equal(o.get(), want) {
		t.Errorf("steps = %q, want %q", o.get(), want)
	}
	if gw.opens != 1 {
		t.Errorf("gateway opened %d times, want once", gw.opens)
	}
	for _, msg := range []string{"shut down setup host", "shut down host"} {
		if e := logs.find(slog.LevelError, msg); len(e) != 0 {
			t.Errorf("%s: %v", msg, e)
		}
	}
}

// TestBotGateway: newBot's client has the caches that refill in one step and a watched gateway,
// which logs a message it can't read on a resume as its end.
func TestBotGateway(t *testing.T) {
	t.Parallel()
	fake := discordtest.NewGateway(t)
	fake.Reply = func(_ int64, op gateway.Opcode) ([]string, bool) {
		return []string{`{"op":0,"t":"MESSAGE_CREATE","s":2,"d":{"id":[]}}`}, op == gateway.OpcodeResume
	}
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
	logs := &records{}
	log := slog.New(logs)
	client, _, _, err := newBot(cfg, discordtest.GuildID, binding.NewStore(testdb.Pool(t)), privateCheck{}, newRateLimiter(log), gwwatch.New(log), log,
		bot.WithGatewayConfigOpts(gateway.WithCompression(gateway.CompressionNone)),
		bot.WithRestClientConfigOpts(rest.WithURL(api.URL)))
	if err != nil {
		t.Fatal(err)
	}
	client.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: discordtest.GuildID}})
	client.Caches.AddRole(discord.Role{ID: 1, GuildID: discordtest.GuildID})
	discordtest.Refill(client.Caches, discordtest.Snapshot(client.Caches), func() {
		if _, ok := client.Caches.Role(discordtest.GuildID, 1); !ok {
			t.Error("role missing during a refill")
		}
	})
	if err = client.OpenGateway(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer client.Gateway.Close(context.WithoutCancel(t.Context()))
	fake.Drop(4000)
	waitFor(t, "the gateway's end", func() bool { return len(logs.find(slog.LevelError, "gateway closed for good")) == 1 })
}

// TestSetupHostDashboard: with the dashboard on, the setup host carries its setup variant after
// the guard and healthcheck, and the setup link isn't logged.
func TestSetupHostDashboard(t *testing.T) {
	t.Parallel()
	m := base()
	m["DASHBOARD_BASE_URL"] = "http://localhost:8080"
	m["DASHBOARD_LISTEN"] = "127.0.0.1:0"
	m["DASHBOARD_WEB_DIR"] = t.TempDir()
	m["DASHBOARD_CLIENT_SECRET"] = "test-client-secret"
	cfg, err := LoadConfig(env(m))
	if err != nil {
		t.Fatal(err)
	}
	cfg.HealthFile = filepath.Join(t.TempDir(), "health.json")
	logs := &records{}
	log := slog.New(logs)
	client := discordtest.Client(&discordtest.Rest{})
	guard, err := binding.NewGuard(binding.GuardDeps{
		Log: log, Store: noBinds{}, Check: privateCheck{}, Rest: noLeaves{}, Caches: client.Caches, Members: noMembers{},
	})
	if err != nil {
		t.Fatal(err)
	}
	sh, err := newSetupHost(cfg, setupHostDeps{
		guard: guard, gateway: readyGateway{}, appID: client.ApplicationID, caches: client.Caches, rest: client.Rest,
		locales: i18n.NewLocales(i18ntest.Catalog(t), core.Fixed(core.Shared{})),
	}, log)
	if err != nil {
		t.Fatal(err)
	}
	rows := sh.Health(t.Context())
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.Module)
	}
	if want := []string{"binding", "healthcheck", "dashboard", "router"}; !slices.Equal(names, want) {
		t.Errorf("health rows = %v, want %v", names, want)
	}
	if w := logs.find(slog.LevelWarn, "binding: not bound"); len(w) != 0 {
		t.Errorf("setup link logged with the dashboard on: %v", w)
	}
}

// fixedState is a guard state.
type fixedState binding.State

func (s fixedState) State() binding.State { return binding.State(s) }

// TestSetupView: unbound, the guard's known and Public Bot; once bound, not known and not
// public, so the setup dashboard serves no setup link until it closes. A real guard bound and
// past READY reads the same.
func TestSetupView(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name                  string
		st                    binding.State
		wantKnown, wantPublic bool
	}{
		{"not known", binding.State{}, false, false},
		{"private", binding.State{Known: true}, true, false},
		{"public", binding.State{Known: true, PublicBot: true}, true, true},
		{"bound", binding.State{Known: true, Bound: discordtest.GuildID}, false, false},
	} {
		if known, public := (setupView{fixedState(tt.st)}).SetupState(); known != tt.wantKnown || public != tt.wantPublic {
			t.Errorf("%s: known %v public %v, want %v %v", tt.name, known, public, tt.wantKnown, tt.wantPublic)
		}
	}
	g := boundGuard(t, discordtest.GuildID)
	g.OnEvent(&events.Ready{})
	if st := g.State(); !st.Known || st.Bound != discordtest.GuildID {
		t.Fatalf("guard state = %+v", st)
	}
	if known, public := (setupView{g}).SetupState(); known || public {
		t.Errorf("bound guard: known %v public %v", known, public)
	}
}
