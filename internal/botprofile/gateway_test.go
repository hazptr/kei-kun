package botprofile

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
)

// presenceOf is the status, and the activity's type and text, of a presence on the wire.
func presenceOf(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var p struct {
		Status     string `json:"status"`
		Activities []struct {
			Name  string `json:"name"`
			Type  int    `json:"type"`
			State string `json:"state"`
		} `json:"activities"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p.Activities == nil {
		t.Errorf("activities missing or null: %s", raw)
	}
	out := p.Status
	for _, a := range p.Activities {
		out += "|" + string(rune('0'+a.Type)) + "|" + a.Name + "|" + a.State
	}
	return out
}

func identified(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var d struct {
		Presence json.RawMessage `json:"presence"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	return presenceOf(t, d.Presence)
}

// TestPresenceOverGateway runs disgo's gateway and the module's job against a fake Discord: the
// identify carries the settings, a save goes out on the open connection, a new session identifies
// with the last save, and a resumed one gets the update once more.
func TestPresenceOverGateway(t *testing.T) {
	t.Parallel()
	fake := discordtest.NewGateway(t)
	set := newSource(core.BotProfile{StatusType: core.BotStatusWatching, StatusText: "the first", Presence: core.BotIdle})
	p := NewPresence()
	p.follow(set)
	onEvent := func(_ gateway.Gateway, typ gateway.EventType, _ int, _ gateway.EventData) {
		if typ == gateway.EventTypeResumed {
			p.OnEvent(&events.Resumed{})
		}
	}
	gw := gateway.New("token", onEvent, nil, append(p.GatewayOpts(gateway.NewNoopIdentifyRateLimiter()),
		gateway.WithURL(fake.URL), gateway.WithCompression(gateway.CompressionNone), gateway.WithLogger(slog.New(slog.DiscardHandler)))...)
	var ticks atomic.Int64
	m := New(Deps{
		Settings: set, Revision: set.revision, Presence: p, Gateway: gw, REST: noApplication{t},
		// Each reading is past the spacing, which TestPresenceQuickSaves covers.
		Now: func() time.Time { return time.Unix(ticks.Add(int64(presenceEvery/time.Second)+1), 0) },
		Log: slog.New(slog.DiscardHandler),
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = m.Jobs()[0].Run(ctx) // never fails
	}()
	if err := gw.Open(ctx); err != nil {
		t.Fatal(err)
	}

	if got, want := identified(t, fake.Next(t, gateway.OpcodeIdentify)), "idle|3|the first|"; got != want {
		t.Errorf("identify: %q, want %q", got, want)
	}
	set.save(core.BotProfile{StatusType: core.BotStatusCustom, StatusText: "saved 🎉", Presence: core.BotDND})
	const saved = "dnd|4|Custom Status|saved 🎉"
	if got := presenceOf(t, fake.Next(t, gateway.OpcodePresenceUpdate)); got != saved {
		t.Errorf("update: %q, want %q", got, saved)
	}

	fake.Drop(4000) // resumable
	fake.Next(t, gateway.OpcodeResume)
	if got := presenceOf(t, fake.Next(t, gateway.OpcodePresenceUpdate)); got != saved {
		t.Errorf("after the resume: %q, want %q", got, saved)
	}

	fake.Drop(4007) // invalid sequence: a new session
	if got := identified(t, fake.Next(t, gateway.OpcodeIdentify)); got != saved {
		t.Errorf("second identify: %q, want %q", got, saved)
	}
	// The new session has it: the next command is the next save's, with no status.
	set.save(core.BotProfile{StatusType: core.BotStatusNone, StatusText: "kept", Presence: core.BotOnline})
	if got := presenceOf(t, fake.Next(t, gateway.OpcodePresenceUpdate)); got != "online" {
		t.Errorf("status removed: %q, want online", got)
	}

	cancel()
	<-stopped
	gw.Close(t.Context())
}
