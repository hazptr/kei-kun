package gwext_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/gateway"
	"github.com/gorilla/websocket"
)

// TestSendWhileReconnecting guards against a deadlock disgo had until v0.21.0: a Send met a close
// of the connection and both waited for good, so the bot never reconnected. The fake Discord asks
// for a reconnect on every presence, while several goroutines send them in a tight loop.
func TestSendWhileReconnecting(t *testing.T) {
	t.Parallel()
	var connects atomic.Int64
	gw := gateway.New("token", func(gateway.Gateway, gateway.EventType, int, gateway.EventData) {}, nil,
		gateway.WithURL(reconnecting(t, &connects)), gateway.WithCompression(gateway.CompressionNone),
		gateway.WithLogger(slog.New(slog.DiscardHandler)))
	if err := gw.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var senders sync.WaitGroup
	for range 2 {
		senders.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				// Short, as a send past the gateway's own rate limit holds the connection while it waits.
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
				_ = gw.Send(ctx, gateway.OpcodePresenceUpdate, gateway.MessageDataPresenceUpdate{}) // most fail: not ready
				cancel()
			}
		})
	}
	time.Sleep(3 * time.Second)
	close(stop)
	done := make(chan struct{})
	go func() {
		defer close(done)
		senders.Wait()
		gw.Close(t.Context())
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("deadlock after %d connections", connects.Load())
	}
	if n := connects.Load(); n < 10 {
		t.Errorf("%d connections, want many", n)
	}
}

// reconnecting is the URL of a gateway that answers each presence with a reconnect.
func reconnecting(t *testing.T, connects *atomic.Int64) string {
	t.Helper()
	up := websocket.Upgrader{}
	var url string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return // the client went away
		}
		defer func() { _ = conn.Close() }() // test server
		connects.Add(1)
		answer := `{"op":10,"d":{"heartbeat_interval":45000}}`
		for {
			if answer != "" && conn.WriteMessage(websocket.TextMessage, []byte(answer)) != nil {
				return
			}
			var f struct {
				Op gateway.Opcode `json:"op"`
			}
			if conn.ReadJSON(&f) != nil {
				return
			}
			switch f.Op {
			case gateway.OpcodeIdentify:
				answer = `{"op":0,"t":"READY","s":1,"d":{"v":10,"session_id":"s","resume_gateway_url":"` + url + `",` +
					`"user":{"id":"1","username":"bot"},"guilds":[],"application":{"id":"1","flags":0}}}`
			case gateway.OpcodeResume:
				answer = `{"op":0,"t":"RESUMED","s":2,"d":{}}`
			case gateway.OpcodePresenceUpdate:
				answer = `{"op":7,"d":null}`
			default:
				answer = ""
			}
		}
	}))
	t.Cleanup(srv.Close)
	url = "ws" + strings.TrimPrefix(srv.URL, "http")
	return url
}
