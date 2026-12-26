package dashboard_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/clocktest"
	"github.com/hazptr/kei-kun/internal/dashboard"
	"github.com/hazptr/kei-kun/internal/gwext"
	"github.com/hazptr/kei-kun/internal/logtest"
)

var errNoDiscord = errors.New("no discord in this test")

// fakeSelfREST answers GET /users/@me with user, or err, counting calls.
type fakeSelfREST struct {
	mu    sync.Mutex
	user  *discord.OAuth2User
	err   error
	calls int
}

func (f *fakeSelfREST) GetCurrentUser(bearer string, _ ...rest.RequestOpt) (*discord.OAuth2User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if bearer != "" {
		return nil, errors.New("bearer token sent")
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.user, nil
}

// blockingSelfREST answers GET /users/@me only when the request's context ends, with its error.
type blockingSelfREST struct{}

func (blockingSelfREST) GetCurrentUser(_ string, opts ...rest.RequestOpt) (*discord.OAuth2User, error) {
	ctx := ctxOf(opts)
	<-ctx.Done()
	return nil, fmt.Errorf("get current user: %w", ctx.Err())
}

// ctxOf is the context rest.WithCtx put in opts (disgo's request config is unexported).
func ctxOf(opts []rest.RequestOpt) context.Context {
	ctx := context.Background()
	for _, o := range opts {
		fn := reflect.ValueOf(o)
		cfg := reflect.New(fn.Type().In(0).Elem())
		fn.Call([]reflect.Value{cfg})
		if c, ok := cfg.Elem().FieldByName("Ctx").Interface().(context.Context); ok && c != nil {
			ctx = c
		}
	}
	return ctx
}

func (f *fakeSelfREST) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// botUser is a bot on the new username system with the avatar hash avatar ("" none).
func botUser(name, avatar string) discord.OAuth2User {
	u := discord.User{ID: 1215000000012582914, Username: name, Discriminator: "0", Bot: true}
	if avatar != "" {
		u.Avatar = ptr(avatar)
	}
	return discord.OAuth2User{User: u}
}

// gatewayClient is a bot.Client with no self user cached, whose handlers are the ones the bot
// runs with (gwext's over disgo's).
func gatewayClient() *bot.Client {
	c := &bot.Client{Logger: slog.New(slog.DiscardHandler), Caches: cache.New()}
	c.EventManager = bot.NewEventManager(c, bot.WithGatewayHandlers(gwext.Handlers()))
	return c
}

// event runs the bot's handler of e on c, as the gateway would.
func event(c *bot.Client, t gateway.EventType, e gateway.EventData) {
	gwext.Handlers()[t].HandleGatewayEvent(c, 1, 0, e)
}

// brandDashboard is a dashboard reading the bot's user from c's caches and r, on clock k (nil:
// time.Now).
func brandDashboard(t *testing.T, c cache.SelfUserCache, r *fakeSelfREST, k *clocktest.Clock) *dashboard.Dashboard {
	t.Helper()
	cfg, err := dashboard.ParseConfig(dashboard.Vars{BaseURL: "http://" + testHost, Listen: "127.0.0.1:0", WebDir: fixture(t), ClientSecret: testSecret})
	if err != nil {
		t.Fatal(err)
	}
	deps := testDeps(t, slog.New(slog.DiscardHandler), noDB{}, &fakeAccess{})
	deps.SelfCache, deps.SelfREST = c, r
	if k != nil {
		deps.Now = k.Now
	}
	d, err := dashboard.New(cfg, deps)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// getAs sends GET target from addr, without a session.
func getAs(t *testing.T, d *dashboard.Dashboard, target, addr string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	r.Host = testHost
	r.RemoteAddr = addr
	rec := httptest.NewRecorder()
	dashboard.Handler(d).ServeHTTP(rec, r)
	return rec
}

const (
	brandUnknown  = `{"known":false,"id":"0","name":"","avatar":"","discriminator":"","privacy":false}`
	defaultAvatar = "https://cdn.discordapp.com/embed/avatars/0.png"
)

// TestBrandRoute: GET /api/brand needs no session and isn't cached; it names the bot from the
// cache, from GET /users/@me before READY, and nothing before either.
func TestBrandRoute(t *testing.T) {
	t.Parallel()
	withAvatar := botUser("helper", "abc123")
	withAvatar.GlobalName = ptr("Helper Bot")
	for _, tt := range []struct {
		name   string
		cached *discord.OAuth2User
		rest   *fakeSelfREST
		want   string
		calls  int
	}{
		{"nothing yet", nil, &fakeSelfREST{err: errNoDiscord}, brandUnknown, 1},
		{
			"before READY", nil, &fakeSelfREST{user: ptr(botUser("helper", "abc123"))},
			`{"known":true,"id":"1215000000012582914","name":"helper","avatar":"abc123","discriminator":"0","privacy":false}`, 1,
		},
		{
			"after READY", &withAvatar, &fakeSelfREST{err: errNoDiscord},
			`{"known":true,"id":"1215000000012582914","name":"Helper Bot","avatar":"abc123","discriminator":"0","privacy":false}`, 0,
		},
		{
			"no avatar", ptr(botUser("helper", "")), &fakeSelfREST{err: errNoDiscord},
			`{"known":true,"id":"1215000000012582914","name":"helper","avatar":"","discriminator":"0","privacy":false}`, 0,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := cache.NewSelfUserCache()
			if tt.cached != nil {
				c.SetSelfUser(*tt.cached)
			}
			d := brandDashboard(t, c, tt.rest, nil)
			if err := dashboard.FetchSelf(t.Context(), d); err != nil {
				t.Fatal(err)
			}
			if n := tt.rest.callCount(); n != tt.calls {
				t.Errorf("GET /users/@me %d times, want %d", n, tt.calls)
			}
			rec := getAs(t, d, dashboard.PathBrand, "192.0.2.1:1")
			if rec.Code != http.StatusOK || rec.Body.String() != tt.want {
				t.Errorf("%d %s, want %s", rec.Code, rec.Body, tt.want)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Errorf("Cache-Control %q", cc)
			}
			if sc := rec.Header().Get("Set-Cookie"); sc != "" {
				t.Errorf("Set-Cookie %q", sc)
			}
		})
	}
}

// TestBrandGateway: READY replaces what GET /users/@me gave, and USER_UPDATE changes the name
// and avatar without a restart, for the route and the favicon alike.
func TestBrandGateway(t *testing.T) {
	t.Parallel()
	c := gatewayClient()
	d := brandDashboard(t, c.Caches, &fakeSelfREST{user: ptr(botUser("old", "aaa"))}, nil)
	if err := dashboard.FetchSelf(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		name    string
		apply   func()
		body    string
		favicon string
	}{
		{
			"before READY", func() {},
			`"name":"old","avatar":"aaa"`, "https://cdn.discordapp.com/avatars/1215000000012582914/aaa.png?size=64",
		},
		{
			"READY", func() { event(c, gateway.EventTypeReady, gateway.EventReady{User: botUser("helper", "bbb")}) },
			`"name":"helper","avatar":"bbb"`, "https://cdn.discordapp.com/avatars/1215000000012582914/bbb.png?size=64",
		},
		{
			"USER_UPDATE", func() {
				event(c, gateway.EventTypeUserUpdate, gateway.EventUserUpdate{OAuth2User: botUser("renamed", "a_ccc")})
			},
			`"name":"renamed","avatar":"a_ccc"`, "https://cdn.discordapp.com/avatars/1215000000012582914/a_ccc.png?size=64",
		},
		{
			"avatar removed", func() {
				event(c, gateway.EventTypeUserUpdate, gateway.EventUserUpdate{OAuth2User: botUser("renamed", "")})
			},
			// (1215000000012582914 >> 22) % 6 == 3
			`"name":"renamed","avatar":""`, "https://cdn.discordapp.com/embed/avatars/3.png",
		},
	}
	for _, s := range steps {
		s.apply()
		if rec := getAs(t, d, dashboard.PathBrand, "192.0.2.1:1"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), s.body) {
			t.Errorf("%s: %d %s, want %s", s.name, rec.Code, rec.Body, s.body)
		}
		if loc := getAs(t, d, "/favicon.png", "192.0.2.1:1").Header().Get("Location"); loc != s.favicon {
			t.Errorf("%s: favicon %q, want %q", s.name, loc, s.favicon)
		}
	}
}

// TestFetchSelfFailure: a failed GET /users/@me is logged once at warn and not retried.
func TestFetchSelfFailure(t *testing.T) {
	t.Parallel()
	cfg, err := dashboard.ParseConfig(dashboard.Vars{BaseURL: "http://" + testHost, Listen: "127.0.0.1:0", WebDir: fixture(t), ClientSecret: testSecret})
	if err != nil {
		t.Fatal(err)
	}
	l := &logtest.Log{}
	deps := testDeps(t, slog.New(l), noDB{}, &fakeAccess{})
	r := &fakeSelfREST{err: errNoDiscord}
	deps.SelfREST = r
	d, err := dashboard.New(cfg, deps)
	if err != nil {
		t.Fatal(err)
	}
	if err := dashboard.FetchSelf(t.Context(), d); err != nil {
		t.Errorf("FetchSelf: %v", err)
	}
	if got := l.Find("fetch bot user"); len(got) != 1 || got[0].Level != slog.LevelWarn {
		t.Errorf("logs %+v", got)
	}
	if n := r.callCount(); n != 1 {
		t.Errorf("%d calls", n)
	}
}

// TestFetchSelfEnds: a fetch that times out is a warning; one cut short by the job's stop
// returns at once and logs nothing; an empty answer is a warning; none leaves the bot known.
func TestFetchSelfEnds(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		rest   dashboard.Deps
		cancel bool
		warns  int
	}{
		{"timeout", dashboard.Deps{SelfREST: blockingSelfREST{}}, false, 1},
		{"stopped", dashboard.Deps{SelfREST: blockingSelfREST{}}, true, 0},
		{"no user", dashboard.Deps{SelfREST: &fakeSelfREST{}}, false, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := dashboard.ParseConfig(dashboard.Vars{BaseURL: "http://" + testHost, Listen: "127.0.0.1:0", WebDir: fixture(t), ClientSecret: testSecret})
			if err != nil {
				t.Fatal(err)
			}
			l := &logtest.Log{}
			deps := testDeps(t, slog.New(l), noDB{}, &fakeAccess{})
			deps.SelfREST = tt.rest.SelfREST
			d, err := dashboard.New(cfg, deps)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tt.cancel {
				cancel()
			} else {
				dashboard.SetSelfTimeout(d, 10*time.Millisecond)
			}
			if err := dashboard.FetchSelf(ctx, d); err != nil {
				t.Errorf("FetchSelf: %v", err)
			}
			got := l.Find("fetch bot user")
			if len(got) != tt.warns || (tt.warns > 0 && got[0].Level != slog.LevelWarn) {
				t.Errorf("logs %+v", got)
			}
			if rec := getAs(t, d, dashboard.PathBrand, "192.0.2.1:1"); rec.Body.String() != brandUnknown {
				t.Errorf("brand %s", rec.Body)
			}
		})
	}
}

// TestFavicon: /favicon.png is a 302 to the bot's avatar at 64 px, its default avatar without
// one (legacy discriminator mod 5, else ID bits mod 6), the first default avatar while unknown;
// cached briefly (revalidated while unknown), any method but GET and HEAD refused.
func TestFavicon(t *testing.T) {
	t.Parallel()
	legacy := botUser("old", "")
	legacy.Discriminator = "1337" // 1337 % 5 == 2
	for _, tt := range []struct {
		name   string
		cached *discord.OAuth2User
		want   string
		cache  string
	}{
		{"avatar", ptr(botUser("helper", "abc123")), "https://cdn.discordapp.com/avatars/1215000000012582914/abc123.png?size=64", "public, max-age=300"},
		{"no avatar", ptr(botUser("helper", "")), "https://cdn.discordapp.com/embed/avatars/3.png", "public, max-age=300"},
		{"legacy discriminator", &legacy, "https://cdn.discordapp.com/embed/avatars/2.png", "public, max-age=300"},
		{"unknown", nil, defaultAvatar, "no-cache"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := cache.NewSelfUserCache()
			if tt.cached != nil {
				c.SetSelfUser(*tt.cached)
			}
			d := brandDashboard(t, c, &fakeSelfREST{err: errNoDiscord}, nil)
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				r := httptest.NewRequestWithContext(t.Context(), method, "/favicon.png", nil)
				r.Host = testHost
				rec := httptest.NewRecorder()
				dashboard.Handler(d).ServeHTTP(rec, r)
				if rec.Code != http.StatusFound || rec.Header().Get("Location") != tt.want {
					t.Errorf("%s: %d %v", method, rec.Code, rec.Header())
				}
				if cc := rec.Header().Get("Cache-Control"); cc != tt.cache {
					t.Errorf("%s: Cache-Control %q", method, cc)
				}
			}
		})
	}
	d := brandDashboard(t, cache.NewSelfUserCache(), &fakeSelfREST{err: errNoDiscord}, nil)
	if rec := do(t, d, http.MethodPost, "/favicon.png", nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", rec.Code)
	}
}

// TestBrandRouteRateLimit: 60 a minute from one address, counted apart from /api/setup.
func TestBrandRouteRateLimit(t *testing.T) {
	t.Parallel()
	k := newClock()
	d := brandDashboard(t, cache.NewSelfUserCache(), &fakeSelfREST{err: errNoDiscord}, k)
	for i := range 60 {
		if rec := getAs(t, d, dashboard.PathBrand, "192.0.2.1:1"); rec.Code != http.StatusOK {
			t.Fatalf("request %d: %d %s", i+1, rec.Code, rec.Body)
		}
	}
	if rec := getAs(t, d, dashboard.PathSetup, "192.0.2.1:1"); rec.Code != http.StatusOK {
		t.Errorf("setup: %d %s", rec.Code, rec.Body)
	}
	k.Advance(15 * time.Second)
	rec := getAs(t, d, dashboard.PathBrand, "192.0.2.1:1")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "45" {
		t.Errorf("61st: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	k.Advance(45 * time.Second)
	if rec := getAs(t, d, dashboard.PathBrand, "192.0.2.1:1"); rec.Code != http.StatusOK {
		t.Errorf("next window: %d %s", rec.Code, rec.Body)
	}
}
