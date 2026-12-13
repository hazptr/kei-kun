package extannounce

import (
	"errors"
	"slices"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
)

func TestSettingsSpec(t *testing.T) {
	t.Parallel()
	if err := settings.CheckSpec(SettingsSpec(), i18ntest.English(t)); err != nil {
		t.Fatal(err)
	}
	if d := DefaultSettings(); d.Enabled || d.Channel != 0 || len(d.Routes) != 0 {
		t.Errorf("defaults = %+v, want off", d)
	}
	routes := SettingsSpec().Fields[2].Info()
	if routes.Key != keyRoutes || routes.MaxItems != maxRoutes || !routes.Items[0].NaturalKey || routes.Items[0].Key != fieldURL {
		t.Errorf("routes = %+v", routes)
	}
	const text = "'https://example.org/repo/index.json' channel=123"
	raw, err := settings.ParseText(routes, text)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := settings.FormatText(routes, raw); err != nil || back != text {
		t.Errorf("FormatText = %q, %v; want %q", back, err, text)
	}
}

// TestSettingsValidate: each broken setting gives exactly one FieldError naming what to change.
func TestSettingsValidate(t *testing.T) {
	t.Parallel()
	route := func(u string, ch snowflake.ID) Route { return Route{URL: u, Channel: ch} }
	tests := []struct {
		name string
		s    Settings
		keys []string
	}{
		{"defaults", DefaultSettings(), nil},
		{"off without a channel", Settings{Routes: nil}, nil},
		{"on with a channel", Settings{Enabled: true, Channel: 7}, nil},
		{"on with a route only", Settings{Enabled: true, Routes: []Route{route("https://a.example/i.json", 8)}}, nil},
		{"on with neither", Settings{Enabled: true}, []string{keyChannel}},
		{"route http", Settings{Routes: []Route{route("http://a.example/i.json", 8)}}, []string{"routes.1.url"}},
		{"route without a channel", Settings{Routes: []Route{route("https://a.example/i.json", 0)}}, []string{"routes.1.channel"}},
		{"same route after normalising", Settings{Routes: []Route{
			route("https://a.example/i.json", 8), route("HTTPS://A.example:443/i.json", 9),
		}}, []string{"routes.2.url"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var keys []string
			for _, e := range unwrap(tt.s.Validate()) {
				fe, ok := errors.AsType[core.FieldError](e)
				if !ok {
					t.Fatalf("%v is not a FieldError", e)
				}
				keys = append(keys, fe.Field())
			}
			if !slices.Equal(keys, tt.keys) {
				t.Errorf("fields = %v, want %v", keys, tt.keys)
			}
		})
	}
}

func unwrap(err error) []error {
	if err == nil {
		return nil
	}
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		return j.Unwrap()
	}
	return []error{err}
}

// channelFor: a route's channel, else the default; an invalid route URL is no route.
func TestChannelFor(t *testing.T) {
	t.Parallel()
	s := Settings{Channel: 1, Routes: []Route{
		{URL: "HTTPS://A.example/i.json", Channel: 2}, {URL: "not a url", Channel: 3},
	}}
	routes := s.routes()
	if got := s.channelFor(routes, "https://a.example/i.json"); got != 2 {
		t.Errorf("routed = %d", got)
	}
	if got := s.channelFor(routes, "https://b.example/i.json"); got != 1 || len(routes) != 1 {
		t.Errorf("default = %d, routes %v", got, routes)
	}
}
