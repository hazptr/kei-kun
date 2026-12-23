package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/antispam"
	"github.com/hazptr/kei-kun/internal/autoresp"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/levels"
	"github.com/hazptr/kei-kun/internal/mod"
	"github.com/hazptr/kei-kun/internal/modlog"
	"github.com/hazptr/kei-kun/internal/settingsapi"
	"github.com/hazptr/kei-kun/internal/shadowlog"
	"github.com/hazptr/kei-kun/internal/sticky"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// titleOnly is a shipped provider's name and title, with no endpoints.
type titleOnly struct{ webapi.Provider }

func (titleOnly) API(*webapi.Router) {}

// shippedSections are the dashboard's sections main mounts, collected, in navigation order.
func shippedSections(t *testing.T) []*webapi.Section {
	t.Helper()
	shipped := []webapi.Provider{&modlog.Module{}, &mod.Module{}, &autoresp.Module{}, &sticky.Module{}, &levels.Module{}, &antispam.Page{}, &shadowlog.Service{}, &settingsapi.API{}}
	out := make([]*webapi.Section, 0, len(shipped))
	for _, p := range shipped {
		s, err := webapi.Collect(titleOnly{p})
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// TestSectionsGolden: each shipped section's name and English navigation heading, against
// testdata/sections.golden (GOLDEN_UPDATE=1 rewrites it).
func TestSectionsGolden(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	english := i18ntest.Catalog(t).Printer()
	for _, s := range shippedSections(t) {
		fmt.Fprintf(&b, "%s: %s\n", s.Name, english.Text(s.Title))
	}
	p := filepath.Join("testdata", "sections.golden")
	if os.Getenv("GOLDEN_UPDATE") == "1" {
		if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if b.String() != string(want) {
		t.Errorf("%s differs:\n%s", p, b.String())
	}
}

// TestSectionsPseudo: each shipped section's heading comes from the catalog: in en-XA, nothing
// in English.
func TestSectionsPseudo(t *testing.T) {
	t.Parallel()
	pseudo := i18ntest.Pseudo(t)
	for _, s := range shippedSections(t) {
		title := pseudo.Text(s.Title)
		if !strings.ContainsRune(title, '⟦') {
			t.Errorf("%s: %q not rendered by the pseudo-locale", s.Name, title)
		}
		i18ntest.NoEnglish(t, title)
	}
}
