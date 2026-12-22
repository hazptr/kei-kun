package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"
	"github.com/gorilla/websocket"
)

// fakeGateway answers one connection with Hello, reads the Identify into identified, answers
// READY and acknowledges the heartbeats: without that, or with an interval a busy host misses,
// disgo takes the connection for dead and reconnects against the test's own Open.
func fakeGateway(t *testing.T, identified chan<- []byte) *httptest.Server {
	t.Helper()
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		defer func() { _ = conn.Close() }() // test server
		send := func(msg string) bool {
			if werr := conn.WriteMessage(websocket.TextMessage, []byte(msg)); werr != nil {
				t.Errorf("write: %v", werr)
				return false
			}
			return true
		}
		if !send(`{"op":10,"d":{"heartbeat_interval":1000}}`) {
			return
		}
		_, data, err := conn.ReadMessage()
		if err != nil {
			t.Errorf("read identify: %v", err)
			return
		}
		identified <- data
		if !send(`{"op":0,"t":"READY","s":1,"d":{"v":10,"session_id":"s","resume_gateway_url":"ws://x",` +
			`"user":{"id":"1","username":"bot"},"guilds":[],"application":{"id":"1","flags":0}}}`) {
			return
		}
		for {
			if _, _, err := conn.ReadMessage(); err != nil || !send(`{"op":11}`) {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// lockedBuffer is a log destination the gateway's goroutines and the test share.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// waitFor polls b until it contains s.
func (b *lockedBuffer) waitFor(t *testing.T, s string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(b.String(), s); {
		if time.Now().After(deadline) {
			t.Fatalf("no %q in log:\n%s", s, b.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestLoggerRedacts runs the client as main builds it (newClient, newLogger, the secrets
// LoadConfig reads) at debug against a fake gateway and REST API: the Identify, the REST
// request and the rate limiter's bucket cleanup are logged without the token or the
// interaction token.
func TestLoggerRedacts(t *testing.T) {
	t.Parallel()
	// Joined so the source isn't token-shaped (GitHub's push protection refuses those).
	const token = "MTE0NTE0MTkxOTgxMDkzMTE0" + "." + "GaBcDe" + "." + "abcdefghijklmnopqrstuvwxyz012345"
	const itoken = "aW50ZXJhY3Rpb246MTIzNDU2Nzg5OnNlY3JldA"
	for _, format := range []string{"json", "text"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			identified := make(chan []byte, 1)
			gw := fakeGateway(t, identified)
			paths := make(chan string, 1)
			wsURL := "ws" + strings.TrimPrefix(gw.URL, "http")
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/gateway" { // building the client asks for the gateway's URL
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"url":"` + wsURL + `"}`)) // test server
					return
				}
				select {
				case paths <- r.URL.Path:
				default:
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			t.Cleanup(api.Close)

			m := base()
			m["DISCORD_TOKEN"] = token
			m["DATABASE_URL"] = "postgres://kei:db-pass-word@db/kei"
			m["DASHBOARD_CLIENT_SECRET"] = "client-secret-value"
			m["LOG_LEVEL"], m["LOG_FORMAT"] = "debug", format
			cfg, err := LoadConfig(env(m))
			if err != nil {
				t.Fatal(err)
			}
			var buf lockedBuffer
			log := newLogger(cfg, &buf)
			limiter := newRateLimiter(log, rest.WithCleanupInterval(10*time.Millisecond))
			client, err := newClient(cfg, bot.MemberChunkingFilterIncludeGuildIDs(testGuild), limiter, log,
				bot.WithGatewayConfigOpts(
					gateway.WithAutoReconnect(false),
					// Plain frames for the fake; every transport logs what it sends the same way.
					gateway.WithCompression(gateway.CompressionNone)),
				bot.WithRestClientConfigOpts(rest.WithURL(api.URL)))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			if err = client.OpenGateway(ctx); err != nil {
				t.Fatalf("open: %v", err)
			}
			err = client.Rest.CreateInteractionResponse(123, itoken,
				discord.InteractionResponse{Type: discord.InteractionResponseTypeDeferredCreateMessage}, rest.WithCtx(ctx))
			if err != nil {
				t.Fatalf("interaction response: %v", err)
			}
			// The interaction's bucket, not GET /gateway's from building the client.
			buf.waitFor(t, "{interaction.token}/callback+interaction.token=")
			// disgo's heartbeat goroutine sets the cancel func Close reads without a lock; seeing
			// its log line through buf's mutex orders that write before Close (-race).
			buf.waitFor(t, "sending heartbeat")
			client.Close(ctx)

			if sent := <-identified; !bytes.Contains(sent, []byte(token)) {
				t.Fatalf("identify sent without the token: %s", sent)
			}
			if p := <-paths; !strings.Contains(p, itoken) {
				t.Fatalf("request path %q without the interaction token", p)
			}
			out := buf.String()
			for _, secret := range append([]string{itoken}, cfg.Secrets...) {
				if strings.Contains(out, secret) {
					t.Fatalf("%q in log:\n%s", secret, out)
				}
			}
			for _, want := range []string{`"intents`, "interaction.token=[redacted]", "/123/[redacted]/callback"} {
				if !strings.Contains(out, want) {
					t.Errorf("no %s in log:\n%s", want, out)
				}
			}
			for l := range strings.Lines(out) {
				if strings.Contains(l, "sending gateway message") && strings.Contains(l, "intents") &&
					!strings.Contains(l, "[redacted]") {
					t.Errorf("identify not redacted: %s", l)
				}
			}
		})
	}
}
