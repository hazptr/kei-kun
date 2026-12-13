package modlog

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// TestEnvelopesGolden: every place the Messages section builds an *webapi.Error, one row each
// (ADR 0007, the i18n-settings amendment's inventory), with its Error() and the envelope the
// dashboard writes for it in English, against testdata/envelopes.golden (GOLDEN_UPDATE=1
// rewrites it). now is clock(); the retention is the default.
func TestEnvelopesGolden(t *testing.T) {
	t.Parallel()
	set := DefaultSettings()
	set.IgnoredChannels = []snowflake.ID{ignoredCh}
	m := pagesModule(t, nil, set, &fakeNamer{})
	authors := make([]string, MaxFilterIDs+1)
	for i := range authors {
		authors[i] = fmt.Sprintf("author=%d", 1000+i)
	}
	rows := []struct {
		site, query string
	}{
		{"pages.go parsePage: cursor at 0", "before=" + webapi.Cursor(msgCursor{ID: 0})},
		{"pages.go parseRange: from after to", "from=2026-11-20T00:00:00Z&to=2026-11-19T00:00:00Z"},
		{"pages.go rangeTooLong", "from=2026-10-01T00:00:00Z"},
		{"pages.go tooManyIDs", strings.Join(authors, "&")},
		{"pages.go badParam", "author=me"},
	}
	var b strings.Builder
	for _, row := range rows {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/m/modlog/messages?"+row.query, nil)
		_, err := m.parseMessages(r)
		var ae *webapi.Error
		if !errors.As(err, &ae) {
			t.Fatalf("%s: err = %v, want an *webapi.Error", row.site, err)
		}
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
