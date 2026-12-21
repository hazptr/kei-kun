package antispam

import (
	"log/slog"
	"reflect"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
)

// TestHealth: the health row is the action queue's counters and its paused routes, then the
// detector's posts; the mode is the host's to report, in Shadow too.
func TestHealth(t *testing.T) {
	t.Parallel()
	for _, shadow := range []bool{true, false} {
		m := &Module{
			settings: core.Fixed(Settings{}), queue: newActionQueue(clock, actionQueueBytes, nil, nil, slog.New(&logRecorder{})),
			now: clock, dup: NewDetector(DupConfig{}), notice: newNoticeState(),
		}
		if shadow {
			m.EnterShadow()
		}
		h := m.Health(t.Context())
		wantFields := []core.Field{
			{Name: "Queued actions", Value: "0"},
			{Name: "Queued size", Value: "0.0 KiB"},
			{Name: "Oldest queued action", Value: "0"},
			{Name: "Dropped actions", Value: "0"},
			{Name: "Failed actions", Value: "0"},
			{Name: "Paused routes", Value: "none"}, // G3c: the queue pauses per route
			{Name: "Tracked posts", Value: "0"},
			{Name: "Honeypot notice", Value: "Pending"}, // ADR 0021: no item has run yet
		}
		if h.State != core.StateOK || h.Silent != nil || !reflect.DeepEqual(h.Fields, wantFields) {
			t.Errorf("shadow %v: %+v", shadow, h)
		}
	}
}
