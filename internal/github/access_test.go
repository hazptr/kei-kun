package github

import (
	"fmt"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
)

// testAccess is a real access service over the module's declarations, staff as Staff's roles.
func testAccess(tb testing.TB, staff ...snowflake.ID) accessChecker {
	tb.Helper()
	return accesstest.New(tb, accesstest.Roles(staff, nil), declarations())
}

// declarations are the module's, for a service built before the module.
func declarations() core.Module { return accesstest.Declaring("github", Capabilities(), Scopes()) }

// hostAccess is the access service a test host gates with: the module's declarations, no roles.
func hostAccess(tb testing.TB) *accesstest.Access {
	tb.Helper()
	return accesstest.New(tb, accesstest.Roles(nil, nil), declarations())
}

// TestDeclarations pins the module's IDs, defaults and gates: grants are stored by ID.
func TestDeclarations(t *testing.T) {
	t.Parallel()
	caps := Capabilities()
	if len(caps) != 2 || caps[0].ID != "github.dismiss" || fmt.Sprint(caps[0].Default) != "{[staff] [] false}" ||
		caps[0].Permission != 0 || caps[0].Required || caps[0].Dangerous || caps[0].Sensitive || caps[0].Locked {
		t.Errorf("capabilities %+v", caps)
	}
	// Connecting an account is for Administrators until granted, and dangerous.
	if c := caps[1]; c.ID != "github.connect" || fmt.Sprint(c.Default) != "{[] [] false}" || !c.Dangerous || c.EveryoneOK {
		t.Errorf("capability %+v", c)
	}
	scopes := Scopes()
	if len(scopes) != 2 || scopes[0].ID != "github.hint_exempt" || scopes[1].ID != "github.reference_limit_exempt" {
		t.Fatalf("scopes %+v", scopes)
	}
	for _, sc := range scopes {
		if fmt.Sprint(sc.Default) != "[staff]" || sc.Editor != "" {
			t.Errorf("scope %s: default %v, editor %q; want Staff, settings.github", sc.ID, sc.Default, sc.Editor)
		}
	}
	m := &Module{}
	if got := fmt.Sprint(m.ComponentCaps()); got != "map[/dismiss/{author}/{thread}:public]" {
		t.Errorf("ComponentCaps %s", got)
	}
	if got := fmt.Sprint(m.Commands()[0].Caps); got != "map[/issue/search:public]" {
		t.Errorf("Caps %s", got)
	}
}
