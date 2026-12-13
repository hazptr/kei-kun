package settingsapi_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingsapi"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// patchError serves PATCH /groups/{group} with body as viewer v, as call does, and returns the
// *webapi.Error it answers with.
func patchError(t *testing.T, a *settingsapi.API, v webapi.Viewer, group, body string) *webapi.Error {
	t.Helper()
	e := endpoint(t, a, http.MethodPatch, settingsapi.PathGroup)
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPatch, "/x", strings.NewReader(body))
	r.SetPathValue("group", group)
	ctx, _ := webapi.WithAuditSlot(webapi.WithViewer(r.Context(), v))
	var ae *webapi.Error
	if err := e.Serve(httptest.NewRecorder(), r.WithContext(ctx)); !errors.As(err, &ae) {
		t.Fatalf("PATCH %s %s: err = %v, want an *webapi.Error", group, body, err)
	}
	return ae
}

// TestEnvelopesGolden: every place the settings section builds an *webapi.Error, one row each
// (ADR 0007, the i18n-settings amendment's inventory), with its Error() and the envelope the
// dashboard writes for it in English, against testdata/envelopes.golden (GOLDEN_UPDATE=1
// rewrites it).
func TestEnvelopesGolden(t *testing.T) {
	t.Parallel()
	staff, _ := viewers()
	reader := viewer(503, nil, 0, settingsapi.CapView)
	rows := []struct {
		site, group, body string
		set               func(settings.Patch) (settings.Doc, error)
		viewer            *webapi.Viewer // nil: staff
	}{
		{site: "settingsapi.go group: no such group", group: "nope", body: `{"baseVersion":1}`},
		{
			site: "settingsapi.go patch: conflict", group: "sample", body: `{"baseVersion":4,"values":{"count":7}}`,
			set: func(settings.Patch) (settings.Doc, error) {
				return settings.Doc{Exists: true, Version: 6, Values: raw("count", "9")}, settings.ErrConflict
			},
		},
		{
			site: "settingsapi.go patch: invalid", group: "sample", body: `{"baseVersion":4,"values":{"count":0}}`,
			set: func(settings.Patch) (settings.Doc, error) {
				return settings.Doc{}, settings.ValidationError{Fields: []core.FieldError{
					core.ErrAboveZero("count"), core.TextError("broken"),
				}}
			},
		},
		{site: "settingsapi.go checkKeys: unknown setting", group: "sample", body: `{"baseVersion":4,"values":{"gone":1}}`},
		{site: "settingsapi.go checkKeys: set and reset", group: "sample", body: `{"baseVersion":4,"values":{"count":1},"reset":["count"]}`},
		{site: "settingsapi.go checkKeys: protected", group: "shared", body: `{"baseVersion":1,"values":{"log_mod":"5"}}`},
		{site: "settingsapi.go checkKeys: group", group: "sample", body: `{"baseVersion":4,"values":{"count":4}}`, viewer: &reader},
	}
	var b strings.Builder
	for _, row := range rows {
		s, sh := sampleGroup(t), sharedGroup(t)
		s.set = row.set
		a := newAPI(t, english(t), s, sh)
		v := staff
		if row.viewer != nil {
			v = *row.viewer
		}
		ae := patchError(t, a, v, row.group, row.body)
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
