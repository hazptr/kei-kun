package settingsapi_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/goldentest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/settingsapi"
)

// auditRow reaches one audit summary of PATCH /groups/{group}: set (nil: never called) is the
// group's Set, given the group so it can install another stored version as Set does; args are
// the summary's argument values as the pseudo-locale renders them, in order.
type auditRow struct {
	site, group, body string
	set               func(g *fakeGroup) func(settings.Patch) (settings.Doc, error)
	args              []string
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
		{site: "group: no such group", group: "nope", body: `{"baseVersion":1}`, args: []string{"nope"}},
		{site: "group: no such group, escaped", group: "a\"b\\c", body: `{"baseVersion":1}`, args: []string{`a\"b\\c`}},
		{site: "patch: bad request", group: "sample", body: `{"baseVersion":"x"}`, args: []string{"sample"}},
		{
			site: "patch: refused", group: "sample", body: `{"baseVersion":4,"values":{"count":0},"reset":["wait"]}`,
			args: []string{"sample", "count, wait"},
			set: func(*fakeGroup) func(settings.Patch) (settings.Doc, error) {
				return func(settings.Patch) (settings.Doc, error) {
					return settings.Doc{}, settings.ValidationError{Fields: []core.FieldError{core.ErrAboveZero("count")}}
				}
			},
		},
		{
			site: "patch: refused, another revision installed", group: "sample", body: `{"baseVersion":4,"values":{"count":7}}`,
			args: []string{"sample", "count", "6", "cli"},
			set: func(g *fakeGroup) func(settings.Patch) (settings.Doc, error) {
				return func(settings.Patch) (settings.Doc, error) {
					g.snap = settings.Doc{Exists: true, Version: 6, Via: settings.ViaCLI, Values: raw("count", "9")}
					return g.snap, settings.ErrConflict
				}
			},
		},
		{
			site: "patch: no change", group: "sample", body: `{"baseVersion":4,"values":{"count":5}}`,
			args: []string{"sample"},
			set: func(g *fakeGroup) func(settings.Patch) (settings.Doc, error) {
				return func(settings.Patch) (settings.Doc, error) { return g.snap, nil }
			},
		},
		{
			site: "patch: saved", group: "sample", body: `{"baseVersion":4,"values":{"count":7},"reset":["wait"]}`,
			args: []string{"sample", "5", "count, wait"},
			set:  saved,
		},
		{
			site: "patch: saved, normalised", group: "sample", body: `{"baseVersion":4,"values":{"wait":"60s"}}`,
			args: []string{"sample", "5"},
			set: func(g *fakeGroup) func(settings.Patch) (settings.Doc, error) {
				return func(settings.Patch) (settings.Doc, error) {
					d := g.snap
					d.Version = 5
					return d, nil
				}
			},
		},
		{
			site: "patch: refused, odd key", group: "sample",
			body: `{"baseVersion":4,"values":{"a\"b\u0001c\ue000d":1}}`,
			args: []string{"sample", "a\"b c\ufffdd"},
		},
		{
			site: "patch: refused, empty", group: "sample", body: `{"baseVersion":3}`,
			args: []string{"sample"},
			set: func(g *fakeGroup) func(settings.Patch) (settings.Doc, error) {
				return func(settings.Patch) (settings.Doc, error) { return g.snap, settings.ErrConflict }
			},
		},
		{
			site: "patch: saved, revision 12345", group: "sample", body: `{"baseVersion":4,"values":{"count":7},"reset":["wait"]}`,
			args: []string{"sample", "12345", "count, wait"},
			set: func(g *fakeGroup) func(settings.Patch) (settings.Doc, error) {
				return func(p settings.Patch) (settings.Doc, error) {
					d, err := saved(g)(p)
					d.Version = 12345
					return d, err
				}
			},
		},
		{
			site: "patch: saved over a stale base", group: "sample", body: `{"baseVersion":3,"values":{"mode":"b"}}`,
			args: []string{"sample", "5", "mode"},
			set:  saved,
		},
	}
}

// auditSummary serves row's request, with header (nil: none), on the section over a fresh
// sample group and the locale picker l, and returns the audit summary it set.
func auditSummary(t *testing.T, row auditRow, l localePicker, header http.Header) string {
	t.Helper()
	staff, _ := viewers()
	g := sampleGroup(t)
	if row.set != nil {
		g.set = row.set(g)
	}
	_, summary := callWith(t, newAPIWith(t, testCache(t), l, g), staff, http.MethodPatch, settingsapi.PathGroup,
		row.group, row.body, header)
	return summary
}

// TestAuditGolden: each audit summary the section writes, in English, against
// testdata/audit.golden (GOLDEN_UPDATE=1 rewrites it).
func TestAuditGolden(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for _, row := range auditRows() {
		summary := auditSummary(t, row, i18ntest.Fixed{Printer: english(t)}, nil)
		fmt.Fprintf(&b, "%s\n  summary: %q\n", row.site, summary)
	}
	goldentest.Check(t, "audit.golden", b.String())
}
