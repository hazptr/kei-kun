package github

import (
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
)

func TestHealth(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		s     Settings
		token string
		want  core.Health
	}{
		{"no repositories, no token", DefaultSettings(), "", core.Health{Detail: "Off"}},
		{"no repositories, token", DefaultSettings(), "x", core.Health{Detail: "Off"}},
		{"repositories, no token", validSettings(), "", core.Health{State: core.StateDegraded, Detail: "No token"}},
		{"repositories, token", validSettings(), "x", core.Health{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := New(core.Fixed(tt.s), tt.token)
			if got := m.Health(t.Context()); got.State != tt.want.State || got.Detail != tt.want.Detail || got.Fields != nil {
				t.Errorf("Health = %+v, want %+v", got, tt.want)
			}
		})
	}
}
