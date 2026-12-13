package settingsapi_test

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingsapi"
)

// auditRow reaches one audit summary of PATCH /groups/{group}: set (nil: never called) is the
// group's Set, given the group so it can install another stored version as Set does.
type auditRow struct {
	site, group, body string
	set               func(g *fakeGroup) func(settings.Patch) (settings.Doc, error)
}

// auditRows are the section's audit summaries, one row each format and variant.
func auditRows() []auditRow {
	// saved returns the group's snapshot at version 5: the change saved.
	saved := func(g *fakeGroup) func(settings.Patch) (settings.Doc, error) {
		return func(settings.Patch) (settings.Doc, error) {
			d := g.snap
			d.Version = 5
			d.Values = raw("count", "7", "room", `"11"`)
			return d, nil
		}
	}
	return []auditRow{
		{site: "group: no such group", group: "nope", body: `{"baseVersion":1}`},
		{site: "group: no such group, escaped", group: "a\"b\\c", body: `{"baseVersion":1}`},
		{site: "patch: bad request", group: "sample", body: `{"baseVersion":"x"}`},
		{
			site: "patch: refused", group: "sample", body: `{"baseVersion":4,"values":{"count":0},"reset":["wait"]}`,
			set: func(*fakeGroup) func(settings.Patch) (settings.Doc, error) {
				return func(settings.Patch) (settings.Doc, error) {
					return settings.Doc{}, settings.ValidationError{Fields: []core.FieldError{core.ErrAboveZero("count")}}
				}
			},
		},
		{
			site: "patch: refused, another revision installed", group: "sample", body: `{"baseVersion":4,"values":{"count":7}}`,
			set: func(g *fakeGroup) func(settings.Patch) (settings.Doc, error) {
				return func(settings.Patch) (settings.Doc, error) {
					g.snap = settings.Doc{Exists: true, Version: 6, Via: settings.ViaCLI, Values: raw("count", "9")}
					return g.snap, settings.ErrConflict
				}
			},
		},
		{
			site: "patch: no change", group: "sample", body: `{"baseVersion":4,"values":{"count":5}}`,
			set: func(g *fakeGroup) func(settings.Patch) (settings.Doc, error) {
				return func(settings.Patch) (settings.Doc, error) { return g.snap, nil }
			},
		},
		{
			site: "patch: saved", group: "sample", body: `{"baseVersion":4,"values":{"count":7},"reset":["wait"]}`,
			set: saved,
		},
		{
			site: "patch: saved, normalised", group: "sample", body: `{"baseVersion":4,"values":{"wait":"60s"}}`,
			set: func(g *fakeGroup) func(settings.Patch) (settings.Doc, error) {
				return func(settings.Patch) (settings.Doc, error) {
					d := g.snap
					d.Version = 5
					return d, nil
				}
			},
		},
	}
}

// auditSummary serves row's request on the API build makes over a fresh sample group, and
// returns the audit summary it set.
func auditSummary(t *testing.T, row auditRow, build func(groups ...settingsapi.Editor) *settingsapi.API) string {
	t.Helper()
	staff, _ := viewers()
	g := sampleGroup(t)
	if row.set != nil {
		g.set = row.set(g)
	}
	_, summary := call(t, build(g), staff, http.MethodPatch, settingsapi.PathGroup, row.group, row.body)
	return summary
}

// TestAuditGolden: each audit summary the section writes, in English, against
// testdata/audit.golden (GOLDEN_UPDATE=1 rewrites it).
func TestAuditGolden(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for _, row := range auditRows() {
		summary := auditSummary(t, row, func(groups ...settingsapi.Editor) *settingsapi.API {
			return newAPI(t, english(t), groups...)
		})
		fmt.Fprintf(&b, "%s\n  summary: %q\n", row.site, summary)
	}
	golden(t, filepath.Join("testdata", "audit.golden"), b.String())
}
