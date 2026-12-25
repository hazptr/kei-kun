package antispam

import (
	"fmt"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access/accesstest"
	"github.com/hazptr/kei-kun/internal/core"
)

// testAccess is a real access service over the module's declarations, staff as Staff's roles.
func testAccess(staff ...snowflake.ID) scopeChecker {
	s, err := accesstest.Service(accesstest.Roles(staff, nil), declarations(), manager())
	if err != nil {
		panic(err) //nolint:forbidigo // a broken test fixture
	}
	return s
}

// declarations are the module's, for a service built before the module.
func declarations() core.Module { return accesstest.Declaring("antispam", Capabilities(), Scopes()) }

// manager declares the exemption's editor, which internal/access does in the bot.
func manager() core.Module {
	return accesstest.Declaring("access", []core.Capability{{ID: "access.manage", Label: msgCapHits(), Help: msgCapHitsHelp()}}, nil)
}

// liveAccess is a real access service over a document the test may replace: staff as Staff's
// roles and exempt as a group's assigned to antispam.exempt besides Staff.
func liveAccess(tb testing.TB, staff, exempt []snowflake.ID) (*accesstest.Doc, scopeChecker) {
	tb.Helper()
	doc := accesstest.NewDoc(accesstest.InScope(staff, ScopeExempt, exempt...))
	return doc, accesstest.Live(tb, doc, declarations(), manager())
}

// hostAccess is the access service a test host gates with: the module's declarations, no roles.
func hostAccess(tb testing.TB) *accesstest.Access {
	tb.Helper()
	return accesstest.New(tb, accesstest.Roles(nil, nil), declarations(), manager())
}

// TestDeclarations pins the module's IDs and defaults: grants are stored by ID.
func TestDeclarations(t *testing.T) {
	t.Parallel()
	c := Capabilities()
	if len(c) != 1 || c[0].ID != "antispam.hits" || fmt.Sprint(c[0].Default) != "{[staff] [] false}" || !c[0].Sensitive ||
		c[0].Dangerous || c[0].Permission != 0 {
		t.Errorf("capabilities %+v", c)
	}
	sc := Scopes()
	if len(sc) != 1 || sc[0].ID != "antispam.exempt" || fmt.Sprint(sc[0].Default) != "[staff]" || sc[0].Editor != "access.manage" {
		t.Errorf("scopes %+v", sc)
	}
}
