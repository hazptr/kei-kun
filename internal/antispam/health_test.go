package antispam

import (
	"log/slog"
	"reflect"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
)

// TestHealthShadow: the health row flags shadow mode for the dashboard and names it for /status,
// followed by the action queue's counters and its paused routes.
func TestHealthShadow(t *testing.T) {
	t.Parallel()
	for _, shadow := range []bool{true, false} {
		m := &Module{
			settings: core.Fixed(Settings{Shadow: shadow}), queue: newActionQueue(clock, actionQueueBytes, nil, nil, slog.New(&logRecorder{})),
			now: clock, dup: NewDetector(DupConfig{}),
		}
		h := m.Health(t.Context())
		want := "off"
		if shadow {
			want = "on"
		}
		wantFields := []core.Field{
			{Name: "Shadow mode", Value: want},
			{Name: "Queued actions", Value: "0"},
			{Name: "Queued size", Value: "0.0 KiB"},
			{Name: "Oldest queued action", Value: "0"},
			{Name: "Dropped actions", Value: "0"},
			{Name: "Failed actions", Value: "0"},
			{Name: "Paused routes", Value: "none"}, // G3c: the queue pauses per route
			{Name: "Tracked posts", Value: "0"},
		}
		if h.Shadow != shadow || h.State != core.StateOK || !reflect.DeepEqual(h.Fields, wantFields) {
			t.Errorf("shadow %v: %+v", shadow, h)
		}
	}
}
