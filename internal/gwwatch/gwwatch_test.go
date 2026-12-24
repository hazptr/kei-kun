package gwwatch

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/disgoorg/disgo"
	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/discordtest"
)

// status is a gateway whose status the test sets.
type status struct{ v atomic.Int64 }

func (s *status) Status() gateway.Status { return gateway.Status(s.v.Load()) }
func (s *status) set(v gateway.Status)   { s.v.Store(int64(v)) }

type restarts struct {
	policy bool
	n      atomic.Int64
}

func (r *restarts) Available() bool { return r.policy }
func (r *restarts) Restart() error  { r.n.Add(1); return nil }

func reachable(context.Context) error { return nil }

// records keeps the log's error lines.
type records struct {
	slog.Handler
	mu   sync.Mutex
	errs []string
}

func newRecords() *records { return &records{Handler: slog.DiscardHandler} }

func (*records) Enabled(context.Context, slog.Level) bool { return true }

func (r *records) Handle(_ context.Context, rec slog.Record) error {
	if rec.Level < slog.LevelError {
		return nil
	}
	line := rec.Message
	rec.Attrs(func(a slog.Attr) bool { line += " " + a.String(); return true })
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errs = append(r.errs, line)
	return nil
}

func (r *records) lines() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.errs, "\n")
}

// TestRunRestarts: five minutes off Ready without a break restart the process, once, whichever
// status it is; a moment of Ready starts them over.
func TestRunRestarts(t *testing.T) {
	t.Parallel()
	for _, st := range []gateway.Status{
		gateway.StatusUnconnected, gateway.StatusConnecting, gateway.StatusWaitingForHello, gateway.StatusIdentifying,
		gateway.StatusResuming, gateway.StatusWaitingForReady, gateway.StatusDisconnected,
	} {
		t.Run(st.String(), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				logs, gw, r := newRecords(), &status{}, &restarts{policy: true}
				w := New(slog.New(logs))
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				gw.set(gateway.StatusReady)
				go w.Run(ctx, gw, reachable, r)
				time.Sleep(24 * time.Hour)
				gw.set(st)
				time.Sleep(grace - 2*checkEvery)
				gw.set(gateway.StatusReady)
				time.Sleep(2 * checkEvery)
				gw.set(st)
				w.closed(errors.New("boom"))
				time.Sleep(grace - 2*checkEvery)
				if n := r.n.Load(); n != 0 {
					t.Fatalf("%d restarts within five minutes", n)
				}
				time.Sleep(4 * checkEvery)
				if n := r.n.Load(); n != 1 {
					t.Errorf("%d restarts, want 1", n)
				}
				for _, want := range []string{"gateway not ready, restarting", "status=" + st.String(), "err=boom"} {
					if !strings.Contains(logs.lines(), want) {
						t.Errorf("log lacks %q:\n%s", want, logs.lines())
					}
				}
			})
		})
	}
}

// TestRunStaysUp: without a policy that starts the bot again it stays up and says so once; while
// Discord can't be reached it waits, and restarts when it can.
func TestRunStaysUp(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		logs, gw, r := newRecords(), &status{}, &restarts{}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go New(slog.New(logs)).Run(ctx, gw, reachable, r)
		time.Sleep(24 * time.Hour)
		if n := strings.Count(logs.lines(), "no restart, the restart policy"); r.n.Load() != 0 || n != 1 {
			t.Errorf("no policy: %d restarts, said %d times", r.n.Load(), n)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		gw, r := &status{}, &restarts{policy: true}
		var up atomic.Bool
		reach := func(context.Context) error {
			if up.Load() {
				return nil
			}
			return errors.New("no route to host")
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go New(slog.New(slog.DiscardHandler)).Run(ctx, gw, reach, r)
		time.Sleep(24 * time.Hour)
		if n := r.n.Load(); n != 0 {
			t.Errorf("unreachable: %d restarts", n)
		}
		up.Store(true)
		time.Sleep(reachEvery + checkEvery)
		if n := r.n.Load(); n != 1 {
			t.Errorf("reachable again: %d restarts", n)
		}
	})
}

// TestLoginsPerDay: whatever goes wrong, all the processes of a day log in far fewer than Discord's
// 1,000 times. A process here logs in as disgo does, or once and then hangs.
func TestLoginsPerDay(t *testing.T) {
	t.Parallel()
	retry := func(ctx context.Context, l gateway.IdentifyRateLimiter, count func()) {
		for delay := time.Second; l.Wait(ctx, 0) == nil; delay = min(2*delay, time.Minute) {
			count()
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
	}
	for name, tt := range map[string]struct {
		login            func(ctx context.Context, l gateway.IdentifyRateLimiter, count func())
		minExits, logins int
	}{
		"refused for good": {func(ctx context.Context, l gateway.IdentifyRateLimiter, count func()) {
			if l.Wait(ctx, 0) == nil {
				count()
			}
		}, 280, 290},
		"every login fails": {retry, 0, 500},
		"three fail, then no hello": {func(ctx context.Context, l gateway.IdentifyRateLimiter, count func()) {
			for range 3 {
				if l.Wait(ctx, 0) == nil {
					count()
				}
			}
		}, 150, 500},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				day, cancel := context.WithTimeout(t.Context(), 24*time.Hour)
				defer cancel()
				var logins atomic.Int64
				exits := 0
				for day.Err() == nil {
					w, r := New(slog.New(slog.DiscardHandler)), &restarts{policy: true}
					ctx, stop := context.WithCancel(day)
					var wg sync.WaitGroup
					wg.Go(func() { tt.login(ctx, w.Logins(), func() { logins.Add(1) }) })
					w.Run(ctx, &status{}, reachable, r)
					stop()
					wg.Wait()
					exits += int(r.n.Load())
				}
				t.Logf("%d logins, %d restarts", logins.Load(), exits)
				if n := int(logins.Load()); n > tt.logins {
					t.Errorf("%d logins a day, want at most %d", n, tt.logins)
				}
				if exits < tt.minExits {
					t.Errorf("%d restarts, want at least %d", exits, tt.minExits)
				}
			})
		})
	}
}

// TestLoginsUnspaced: logins far enough apart, and the first few of an outage, don't wait.
func TestLoginsUnspaced(t *testing.T) {
	t.Parallel()
	w, now := New(slog.New(slog.DiscardHandler)), time.Now()
	for range 3 {
		now = now.Add(24 * time.Hour)
		for i := range loginBurst {
			if d := w.login(now); d != 0 {
				t.Errorf("login %d waits %s", i, d)
			}
		}
		if d := w.login(now); d != loginEvery {
			t.Errorf("after a burst: waits %s, want %s", d, loginEvery)
		}
	}
}

// gatewayTest is a real client on the fake gateway, opened with a watch of a second's grace.
func gatewayTest(t *testing.T, fake *discordtest.Gateway) (*bot.Client, *restarts, *records, error) {
	t.Helper()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"url":"` + fake.URL + `"}`)) // test server
	}))
	t.Cleanup(api.Close)
	logs, r := newRecords(), &restarts{policy: true}
	w := New(slog.New(logs))
	w.grace, w.start = time.Second, time.Now().Add(-time.Hour)
	// The token's first part is the application's ID.
	client, err := disgo.New("MTIzNDU2Nzg5MDEyMzQ1Njc4.x.x", append(w.ConfigOpts(),
		bot.WithLogger(slog.New(slog.DiscardHandler)),
		bot.WithRestClientConfigOpts(rest.WithURL(api.URL)),
		bot.WithGatewayConfigOpts(gateway.WithCompression(gateway.CompressionNone)))...)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	open := w.Opener(client, r)
	t.Cleanup(func() {
		cancel()
		open.Close()
		client.Gateway.Close(context.WithoutCancel(ctx))
	})
	opened := make(chan error, 1)
	go func() { opened <- open.OpenGateway(ctx) }()
	select {
	case err = <-opened:
	case <-time.After(3 * time.Second): // an open that hangs
		err = context.DeadlineExceeded
	}
	return client, r, logs, err
}

func (r *restarts) wait(t *testing.T) {
	t.Helper()
	for range 1000 {
		if r.n.Load() > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("no restart")
}

// TestResumePayload: a message disgo can't read among those Discord sends again on a resume ends
// the connection for good (disgo skipped it until v0.21.0); the watch restarts the process.
func TestResumePayload(t *testing.T) {
	t.Parallel()
	fake := discordtest.NewGateway(t)
	fake.Reply = func(_ int64, op gateway.Opcode) ([]string, bool) {
		return []string{`{"op":0,"t":"MESSAGE_CREATE","s":2,"d":{"id":[]}}`, discordtest.GatewayResumed}, op == gateway.OpcodeResume
	}
	client, r, logs, err := gatewayTest(t, fake)
	if err != nil {
		t.Fatal(err)
	}
	fake.Drop(4000)
	r.wait(t)
	if st := client.Gateway.Status(); st != gateway.StatusDisconnected || fake.Connections() != 2 {
		t.Errorf("status %s after %d connections", st, fake.Connections())
	}
	if !strings.Contains(logs.lines(), discord.ErrGatewayPayload.Error()) {
		t.Errorf("log without the reason:\n%s", logs.lines())
	}
	if !strings.Contains(logs.lines(), "logins=1") {
		t.Errorf("the login wasn't counted:\n%s", logs.lines())
	}
}

// TestNoHello: a connection that never says hello hangs the open, with a status that tells.
func TestNoHello(t *testing.T) {
	t.Parallel()
	fake := discordtest.NewGateway(t)
	fake.Reply = func(_ int64, op gateway.Opcode) ([]string, bool) { return nil, op == discordtest.OpHello }
	client, r, _, err := gatewayTest(t, fake)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("open = %v, want it to hang", err)
	}
	r.wait(t)
	if st := client.Gateway.Status(); st != gateway.StatusWaitingForHello {
		t.Errorf("status %s", st)
	}
}

// TestFirstOpenRefused: a login Discord refuses doesn't end the start; the watch restarts later.
func TestFirstOpenRefused(t *testing.T) {
	t.Parallel()
	fake := discordtest.NewGateway(t)
	fake.Reply = func(_ int64, op gateway.Opcode) ([]string, bool) { return nil, op == gateway.OpcodeIdentify }
	go fake.Drop(4014) // disallowed intents
	_, r, logs, err := gatewayTest(t, fake)
	if err != nil {
		t.Errorf("open = %v, want the start to go on", err)
	}
	r.wait(t)
	if fake.Connections() != 1 || !strings.Contains(logs.lines(), "4014") {
		t.Errorf("%d connections, log:\n%s", fake.Connections(), logs.lines())
	}
}

// TestAlreadyConnected: of two racing reconnects the second fails as already connected; the bot is
// Ready, so nothing is logged and nothing restarts.
func TestAlreadyConnected(t *testing.T) {
	t.Parallel()
	logs := newRecords()
	w := New(slog.New(logs))
	w.closed(discord.ErrGatewayAlreadyConnected)
	if logs.lines() != "" || w.last != nil {
		t.Errorf("logged %q", logs.lines())
	}
}
