package antispam

import (
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
)

// TestHealthShadow: the health row flags shadow mode for the dashboard and names it for /status.
func TestHealthShadow(t *testing.T) {
	t.Parallel()
	for _, shadow := range []bool{true, false} {
		m := &Module{settings: core.Fixed(Settings{Shadow: shadow})}
		h := m.Health(t.Context())
		want := "off"
		if shadow {
			want = "on"
		}
		if h.Shadow != shadow || len(h.Fields) != 1 || h.Fields[0] != (core.Field{Name: "Shadow mode", Value: want}) {
			t.Errorf("shadow %v: %+v", shadow, h)
		}
	}
}
