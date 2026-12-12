package settings

import (
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/duration"
)

// TestFormMessage renders one message both ways: keys and values for the CLI (Error), labels
// and choice labels for the dashboard (FormMessage).
func TestFormMessage(t *testing.T) {
	t.Parallel()
	fields := sampleFields()
	names := func(kind Kind, id snowflake.ID) (string, bool) {
		if kind == KindRoles && id == 5 {
			return "@Mods", true
		}
		return "", false
	}
	tests := []struct {
		name      string
		err       core.FieldError
		cli       string
		dashboard string
	}{
		{
			"cross-field rule", core.ErrAboveZeroWhen("wait", "mode", "b"),
			"wait: must be above 0 when mode is b", "Wait must be above 0 when Mode is B.",
		},
		{"choices", core.ErrNotChoice("mode", "a", "b"), "mode: must be one of a, b", "Mode must be one of A, B."},
		{"quoted input", core.ErrListNotID("roles", "x"), `roles: contains "x", not an ID`, `Roles contains "x", not an ID.`},
		{"role by name", core.ErrListedTwice("roles", 5), "roles: lists 5 twice", "Roles lists @Mods twice."},
		{"role without a name", core.ErrListedTwice("roles", 6), "roles: lists 6 twice", "Roles lists 6 twice."},
		{
			"unknown keys", core.ErrAboveZeroWhen("gone", "old", "z"),
			"gone: must be above 0 when old is z", "gone must be above 0 when old is z.",
		},
		{
			"duration", core.ErrBetween("wait", time.Second, 28*duration.Day-time.Minute),
			"wait: must be between 1s and 27d23h59m", "Wait must be between 1s and 27d23h59m.",
		},
		{"group-level", core.TextError("bad"), "bad", "bad."},
		{"no double period", core.TextError("bad."), "bad.", "bad."},
		{"field text", core.ErrText("count", "bad"), "count: bad", "Count bad."},
		{"empty", core.TextError(""), "", ""},
	}
	for _, tt := range tests {
		if got := tt.err.Error(); got != tt.cli {
			t.Errorf("%s: Error() = %q, want %q", tt.name, got, tt.cli)
		}
		if got := FormMessage(fields, tt.err, names); got != tt.dashboard {
			t.Errorf("%s: FormMessage = %q, want %q", tt.name, got, tt.dashboard)
		}
	}
}

// TestFormMessageDecode: decode and parse errors render in both forms too.
func TestFormMessageDecode(t *testing.T) {
	t.Parallel()
	fields := sampleFields()
	info := fields[0]
	for _, f := range fields {
		if f.Key == "mode" {
			info = f
		}
	}
	_, err := ParseText(info, "c")
	fe, ok := err.(core.FieldError) //nolint:errorlint // ParseText returns the FieldError itself
	if !ok {
		t.Fatalf("ParseText = %v, want a FieldError", err)
	}
	if got, want := fe.Error(), "mode: must be one of a, b"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	if got, want := FormMessage(fields, fe, nil), "Mode must be one of A, B."; got != want {
		t.Errorf("FormMessage = %q, want %q", got, want)
	}
}

func sampleFields() []FieldInfo {
	s := sampleSpec()
	out := make([]FieldInfo, len(s.Fields))
	for i, f := range s.Fields {
		out[i] = f.Info()
	}
	return out
}
