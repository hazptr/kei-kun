package gwext_test

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/gateway"

	"github.com/hazptr/kei-kun/internal/discordtest"
)

// TestSendWhileReconnecting guards against a deadlock disgo had until v0.21.0: a Send met a close
// of the connection and both waited for good, so the bot never reconnected. The fake Discord asks
// for a reconnect on every presence, while several goroutines send them in a tight loop.
func TestSendWhileReconnecting(t *testing.T) {
	t.Parallel()
	fake := discordtest.NewGateway(t)
	fake.Reply = func(_ int64, op gateway.Opcode) ([]string, bool) {
		return []string{discordtest.GatewayReconnect}, op == gateway.OpcodePresenceUpdate
	}
	gw := gateway.New("token", func(gateway.Gateway, gateway.EventType, int, gateway.EventData) {}, nil,
		gateway.WithURL(fake.URL), gateway.WithCompression(gateway.CompressionNone),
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
		t.Fatalf("deadlock after %d connections", fake.Connections())
	}
	if n := fake.Connections(); n < 10 {
		t.Errorf("%d connections, want many", n)
	}
}
