package settings

import (
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
)

// describeSample returns the sample group on a registry without a database.
func describeSample(t *testing.T) *Group {
	t.Helper()
	g, err := Describe(NewRegistry(nil, 1, testEnglish(t), slog.New(slog.DiscardHandler)), sampleSpec())
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestDescribe(t *testing.T) {
	t.Parallel()
	r := NewRegistry(nil, 1, testEnglish(t), slog.New(slog.DiscardHandler))
	g, err := Describe(r, sampleSpec())
	if err != nil {
		t.Fatal(err)
	}
	if g.Name() != "sample" || g.Module() != "sample" || !reflect.DeepEqual(g.Title(), core.Msg{ID: "sample.settings.title", Pattern: "Sample"}) ||
		len(g.Fields()) != len(sampleSpec().Fields) {
		t.Errorf("group %s/%s/%+v with %d fields", g.Name(), g.Module(), g.Title(), len(g.Fields()))
	}
	if f := g.Fields()[6]; f.Label.English() != "Mode" || f.Choices[1].Label.English() != "B" || f.Section.English() != "Main" {
		t.Errorf("Fields()[6] = %+v, want its text resolved", f)
	}
	g.Fields()[6].Choices[0].Value = "changed"
	if g.Fields()[6].Choices[0].Value != "a" {
		t.Error("Fields shares its choices with the caller")
	}
	if _, err := Describe(r, sampleSpec()); err == nil || !strings.Contains(err.Error(), "added twice") {
		t.Errorf("second Describe: %v, want added twice", err)
	}
	bad := sampleSpec()
	bad.Name = "Bad"
	if _, err := Describe(r, bad); err == nil {
		t.Error("Describe accepted a bad spec")
	}
	noText := NewRegistry(nil, 1, func(core.MsgID) (string, bool) { return "", false }, slog.New(slog.DiscardHandler))
	if _, err := Describe(noText, sampleSpec()); err == nil || !strings.Contains(err.Error(), "message sample.settings.title: not in the English catalog") {
		t.Errorf("Describe without the messages: %v", err)
	}
	if got, ok := r.Group("sample"); !ok || got != g {
		t.Errorf("Group(sample) = %v, %v", got, ok)
	}
	if _, ok := r.Group("bad"); ok {
		t.Error("Group(bad) found a group")
	}
	if got := r.Groups(); len(got) != 1 || got[0] != g {
		t.Errorf("Groups = %v", got)
	}
	// Described groups have no snapshot.
	if d := g.Snapshot(); d.Exists || d.Values != nil || d.Restart {
		t.Errorf("Snapshot of a described group = %+v", d)
	}
	if _, err := g.Set(t.Context(), Actor{Via: ViaCLI}, Patch{}); err == nil {
		t.Error("Set on a described group succeeded")
	}
}

func TestApplyPatch(t *testing.T) {
	t.Parallel()
	g := describeSample(t)
	stored := map[string]json.RawMessage{"count": json.RawMessage(`4`), "room": json.RawMessage(`"7"`), "old": json.RawMessage(`1`)}
	tests := []struct {
		name    string
		p       Patch
		want    string // the document, keys sorted
		wantErr string
	}{
		{
			"set keeps the rest",
			Patch{Values: map[string]json.RawMessage{"count": json.RawMessage(`5`)}},
			`{"count":5,"old":1,"room":"7"}`, "",
		},
		{
			"null clears an ID",
			Patch{Values: map[string]json.RawMessage{"room": json.RawMessage(`null`)}},
			`{"count":4,"old":1,"room":null}`, "",
		},
		{"reset removes the key", Patch{Reset: []string{"count", "wait"}}, `{"old":1,"room":"7"}`, ""},
		{"reset of a stored unknown key", Patch{Reset: []string{"old"}}, `{"count":4,"room":"7"}`, ""},
		{"set of an unknown key", Patch{Values: map[string]json.RawMessage{"old": json.RawMessage(`2`)}}, "", `unknown setting "old"`},
		{"reset of an absent unknown key", Patch{Reset: []string{"gone"}}, "", `unknown setting "gone"`},
		{
			"set and reset",
			Patch{Values: map[string]json.RawMessage{"count": json.RawMessage(`5`)}, Reset: []string{"count"}},
			"", `setting "count" both set and reset`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := g.applyPatch(stored, tt.p)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				if strings.Contains(tt.wantErr, "unknown") && !errors.Is(err, ErrUnknownKey) {
					t.Errorf("err = %v, want ErrUnknownKey", err)
				}
				return
			}
			b, err := json.Marshal(got)
			if err != nil || string(b) != tt.want {
				t.Errorf("patched = %s (err %v), want %s", b, err, tt.want)
			}
		})
	}
	if string(stored["count"]) != "4" || len(stored) != 3 {
		t.Errorf("applyPatch changed the stored document: %v", stored)
	}
}

func TestDiffers(t *testing.T) {
	t.Parallel()
	s := sampleSpec()
	seed := sampleDefault()
	seed.Wait = time.Hour
	seed.Room = 7
	tests := []struct {
		name, stored string
		want         []string
	}{
		{"absent keys are defaults", `{}`, []string{"wait", "room"}},
		{"same values written differently", `{"wait": "60m", "room": "7"}`, nil},
		{"stored differs", `{"wait": "1h", "room": "8", "count": 4}`, []string{"count", "room"}},
		{"broken stored value differs", `{"wait": "1h", "room": "7", "name": 5}`, []string{"name"}},
		{"unknown keys don't count", `{"wait": "1h", "room": "7", "old": 1}`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := differs(s, parseDoc(t, tt.stored), seed)
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("differs = %v (err %v), want %v", got, err, tt.want)
			}
		})
	}
}

func TestValidationError(t *testing.T) {
	t.Parallel()
	err := error(ValidationError{Fields: []core.FieldError{core.ErrText("count", "bad"), core.TextError("group")}})
	if got, want := err.Error(), "invalid settings: count: bad; group"; got != want {
		t.Errorf("Error = %q, want %q", got, want)
	}
	var ve ValidationError
	if !errors.As(errors.Join(err), &ve) || len(ve.Fields) != 2 {
		t.Errorf("errors.As = %+v", ve)
	}
}

// TestStandIn: a stand-in keeps the module's name, permissions and access declarations in
// every mode; Down with its problems On or Shadow (settings problems "invalid settings: …", one
// naming no field as it is), OK with no detail when Off whatever its problems.
func TestStandIn(t *testing.T) {
	t.Parallel()
	problems := []core.FieldError{core.ErrText("count", "must not be negative"), core.TextError("plain")}
	caps := []core.Capability{{ID: "sample.use"}}
	scopes := []core.Scope{{ID: "sample.exempt"}}
	st := Static{Permissions: discord.PermissionBanMembers, Capabilities: caps, Scopes: scopes}
	m := StandIn("sample", st, core.ModeOn, problems)
	problems[0] = core.TextError("changed")
	if m.Name() != "sample" {
		t.Errorf("Name = %q", m.Name())
	}
	if p, ok := m.(core.Permissioned); !ok || p.Permissions() != discord.PermissionBanMembers {
		t.Errorf("Permissions = %v, want the replaced module's", m)
	}
	if c, ok := m.(core.Capable); !ok || len(c.Capabilities()) != 1 || c.Capabilities()[0].ID != "sample.use" {
		t.Errorf("Capabilities = %v, want the replaced module's", m)
	}
	if sc, ok := m.(core.Scoped); !ok || len(sc.Scopes()) != 1 || sc.Scopes()[0].ID != "sample.exempt" {
		t.Errorf("Scopes = %v, want the replaced module's", m)
	}
	rep, ok := m.(core.Reporter)
	if !ok {
		t.Fatal("not a Reporter")
	}
	h := rep.Health(t.Context())
	want := core.Health{
		State:  core.StateDown,
		Detail: "invalid settings: count: must not be negative; plain",
		Fields: []core.Field{{Name: "count", Value: "count must not be negative"}, {Name: "error", Value: "plain"}},
	}
	if h.State != want.State || h.Detail != want.Detail || !slices.Equal(h.Fields, want.Fields) {
		t.Errorf("Health = %+v, want %+v", h, want)
	}
	resume := StandIn("sample", st, core.ModeShadow, []core.FieldError{core.TextError("resume: db down")})
	if h := standInHealth(t, resume); h.State != core.StateDown || h.Detail != "resume: db down" {
		t.Errorf("resume failed: Health = %+v", h)
	}
	off := StandIn("sample", st, core.ModeOff, problems)
	if p, ok := off.(core.Permissioned); !ok || p.Permissions() != discord.PermissionBanMembers {
		t.Errorf("Off: Permissions = %v, want the replaced module's", off)
	}
	if h := standInHealth(t, off); h.State != core.StateOK || h.Detail != "" || len(h.Fields) != 0 {
		t.Errorf("Off: Health = %+v, want OK Off", h)
	}
}

// standInHealth is m's report; m must be a core.Reporter.
func standInHealth(t *testing.T, m core.Module) core.Health {
	t.Helper()
	r, ok := m.(core.Reporter)
	if !ok {
		t.Fatalf("%T reports no health", m)
	}
	return r.Health(t.Context())
}
