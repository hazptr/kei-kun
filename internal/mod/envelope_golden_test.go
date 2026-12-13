package mod

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// endpointError serves GET path?query through the section's endpoint for pattern, as
// serveSection does, and returns the *webapi.Error it answers with.
func endpointError(t *testing.T, m *Module, pattern, value, query string) *webapi.Error {
	t.Helper()
	s, err := webapi.Collect(m)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(s.Endpoints, func(e webapi.Endpoint) bool { return e.Path == pattern })
	if i < 0 {
		t.Fatalf("no endpoint %s", pattern)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x?"+query, nil)
	r = r.WithContext(webapi.WithViewer(r.Context(), webapi.Viewer{UserID: staffID, Name: "staff"}))
	if value != "" {
		r.SetPathValue("n", value)
	}
	var ae *webapi.Error
	if err := s.Endpoints[i].Serve(httptest.NewRecorder(), r); !errors.As(err, &ae) {
		t.Fatalf("%s?%s: err = %v, want an *webapi.Error", pattern, query, err)
	}
	return ae
}

// TestEnvelopesGolden: every place the Moderation section builds an *webapi.Error, one row each
// (ADR 0007, the i18n-settings amendment's inventory: badRequest and the three calls that word
// it), with its Error() and the envelope the dashboard writes for it in English, against
// testdata/envelopes.golden (GOLDEN_UPDATE=1 rewrites it).
func TestEnvelopesGolden(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	members := make([]string, MaxFilterIDs+1)
	for i := range members {
		members[i] = "member=" + strconv.Itoa(i+1)
	}
	rows := []struct {
		site, pattern, value, query string
	}{
		{"section.go listCases: search too short", PathCases, "", "q=ab"},
		{"section.go getCase: not found", PathCase, "abc", ""},
		{"section.go parseCaseFilter: cursor before case 1", PathCases, "", "before=" + webapi.Cursor(caseCursor{Number: 0})},
		{"section.go tooManyIDs", PathCases, "", strings.Join(members, "&")},
		{"section.go parseRange: from after to", PathCases, "", "from=2026-02-01T00:00:00Z&to=2026-01-01T00:00:00Z"},
		{"section.go badParam", PathCases, "", "member=abc"},
		{"section.go badRequest", PathCases, "", "active=yes"},
	}
	var b strings.Builder
	for _, row := range rows {
		ae := endpointError(t, e.mod, row.pattern, row.value, row.query)
		rec := httptest.NewRecorder()
		writeEnvelope(rec, ae)
		fmt.Fprintf(&b, "%s\n  error:    %q\n  envelope: %d %s\n", row.site, ae.Error(), rec.Code, rec.Body)
	}
	golden(t, filepath.Join("testdata", "envelopes.golden"), b.String())
}

// golden compares got with the file at p, or writes it with GOLDEN_UPDATE=1.
func golden(t *testing.T, p, got string) {
	t.Helper()
	if os.Getenv("GOLDEN_UPDATE") == "1" {
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs:\n%s", p, got)
	}
}
