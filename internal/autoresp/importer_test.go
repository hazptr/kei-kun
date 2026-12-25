package autoresp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// upload serves POST /import with the multipart form parts (name, value), by the owner, and returns the
// answer and the audit summary.
func (e *env) upload(parts ...[2]string) (*httptest.ResponseRecorder, string) {
	e.t.Helper()
	return e.uploadBy(ownerID, parts...)
}

func (e *env) uploadBy(viewer snowflake.ID, parts ...[2]string) (*httptest.ResponseRecorder, string) {
	e.t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for _, p := range parts {
		var err error
		if p[0] == ImportFile {
			var w interface{ Write([]byte) (int, error) }
			w, err = mw.CreateFormFile(ImportFile, "triggers.json")
			if err == nil {
				_, err = w.Write([]byte(p[1]))
			}
		} else {
			err = mw.WriteField(p[0], p[1])
		}
		if err != nil {
			e.t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		e.t.Fatal(err)
	}
	s, err := webapi.Collect(e.m)
	if err != nil {
		e.t.Fatal(err)
	}
	i := slices.IndexFunc(s.Endpoints, func(ep webapi.Endpoint) bool { return ep.Path == PathImport })
	r := httptest.NewRequestWithContext(e.t.Context(), http.MethodPost, "/x", &b)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	ctx, summary := webapi.WithAuditSlot(webapi.WithViewer(r.Context(), e.viewer(viewer)))
	rec := httptest.NewRecorder()
	if err := s.Endpoints[i].Serve(rec, r.WithContext(ctx)); err != nil {
		e.t.Fatal(err)
	}
	return rec, summary()
}

// importFile imports file as staff and returns the report.
func (e *env) importFile(file []byte, o importOptions) ImportReport {
	e.t.Helper()
	rules, _, err := readCarl(e.t.Context(), file, discordtest.GuildID)
	if err != nil {
		e.t.Fatal(err)
	}
	rep, err := e.m.importRules(e.t.Context(), staffID, rules, o)
	if err != nil {
		e.t.Fatal(err)
	}
	return rep
}

// stored is every rule in the database.
func (e *env) stored() []stored {
	e.t.Helper()
	var rows []stored
	if err := db.Read(e.t.Context(), e.pool, func(q db.DBTX) error {
		var err error
		rows, err = allRules(e.t.Context(), q, discordtest.GuildID)
		return err
	}); err != nil {
		e.t.Fatal(err)
	}
	return rows
}

func reportLines(rep ImportReport) []string {
	out := make([]string, len(rep.Lines))
	for i, l := range rep.Lines {
		out[i] = string(l.Action) + " " + l.Name
	}
	return out
}

func TestImportRoute(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	file := string(carlFile(t,
		carlTrig(1, "guide", "{blacklist:Staff}{delete} {mention}, read the guide", carlObj{"channel_bl": []string{chanB.String()}}),
		carlTrig(1, "guide", "{require:Staff}twice", nil),
		carlTrig(1, "card", "x", carlObj{"embed": `{"title":"Card"}`}),
		carlTrig(1, " ", "x", nil),
	))
	want := []string{"created guide", "created guide 2", "skipped card"}
	rec, summary := e.upload([2]string{ImportFile, file}, [2]string{ImportDryRun, "true"})
	dry := decode[ImportReport](t, rec, http.StatusOK)
	if !dry.DryRun || !slices.Equal(reportLines(dry), want) || dry.Created != 2 || dry.Skipped != 1 || dry.Off != 1 ||
		!slices.Equal(dry.Warnings, []string{"entry 4: no trigger text, skipped"}) {
		t.Fatalf("dry run %+v", dry)
	}
	if summary != "auto responses import: 2 created, 0 replaced, 0 unchanged, 0 conflicts, 1 skipped; preview" {
		t.Errorf("dry run audited as %q", summary)
	}
	if rows := e.stored(); len(rows) != 0 {
		t.Fatalf("dry run wrote %+v", rows)
	}
	e.wantActive("after a dry run")

	rec, summary = e.upload([2]string{ImportFile, file}, [2]string{ImportDryRun, "false"}, [2]string{ImportReplace, "false"})
	done := decode[ImportReport](t, rec, http.StatusOK)
	if done.DryRun || !slices.Equal(reportLines(done), want) {
		t.Fatalf("import %+v", done)
	}
	if summary != "auto responses import: 2 created, 0 replaced, 0 unchanged, 0 conflicts, 1 skipped" {
		t.Errorf("audited as %q", summary)
	}
	guide, second, card := done.Lines[0], done.Lines[1], done.Lines[2]
	if !slices.Equal(guide.Translated, []string{"{blacklist}: Not for roles", "{delete}: Delete message"}) || len(guide.Off) != 0 ||
		len(second.Off) != 1 || !strings.HasPrefix(card.Detail, "embed") || len(card.Translated) != 0 {
		t.Errorf("lines %+v", done.Lines)
	}
	// The rules answer at once; the one switched off doesn't.
	e.wantActive("after the import", "guide")
	r := e.stored()[0]
	if r.Response != "{mention}, read the guide" || !r.DeleteMessage || r.Reply || !slices.Equal(r.NotIn, []snowflake.ID{chanB}) ||
		!slices.Equal(r.NotForRoles, []snowflake.ID{staffRole}) || r.CreatedBy == nil || *r.CreatedBy != ownerID || r.UpdatedBy != nil {
		t.Errorf("stored %+v", r)
	}

	rec, _ = e.upload([2]string{ImportFile, file})
	if again := decode[ImportReport](t, rec, http.StatusOK); again.Unchanged != 2 || again.Created+again.Replaced+again.Conflicts+again.Off != 0 {
		t.Errorf("second import %+v", again)
	}
}

func TestImportRouteRefusals(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for _, c := range []struct {
		name   string
		parts  [][2]string
		status int
		code   string
	}{
		{"no file", [][2]string{{ImportDryRun, "true"}}, http.StatusBadRequest, webapi.CodeBadRequest},
		{"two files", [][2]string{{ImportFile, "{}"}, {ImportFile, "{}"}}, http.StatusBadRequest, webapi.CodeBadRequest},
		{"unknown part", [][2]string{{ImportFile, "{}"}, {"format", "true"}}, http.StatusBadRequest, webapi.CodeBadRequest},
		{"bad flag", [][2]string{{ImportFile, "{}"}, {ImportReplace, "maybe"}}, http.StatusBadRequest, webapi.CodeBadRequest},
		{"unreadable", [][2]string{{ImportFile, "{"}}, http.StatusConflict, CodeRefused},
		{"too big", [][2]string{{ImportFile, strings.Repeat(" ", MaxImportFile+1)}}, http.StatusConflict, CodeRefused},
	} {
		rec, summary := e.upload(c.parts...)
		if body := decode[webapi.Envelope](t, rec, c.status).Error; body.Code != c.code || summary != "" {
			t.Errorf("%s: code %q, summary %q", c.name, body.Code, summary)
		}
	}
}

func TestImportReplace(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.add(input("GUIDE", "guide", "old"))
	version := e.base(id)
	file := carlFile(t, carlTrig(2, "guide", "new", nil), carlTrig(1, "other", "x", nil))
	rep := e.importFile(file, importOptions{})
	if !slices.Equal(reportLines(rep), []string{"conflict guide", "created other"}) ||
		rep.Lines[0].Detail != "differs: match type, ignore case, response, cooldown" {
		t.Errorf("without replace %+v", rep.Lines)
	}
	if r, _ := e.rule(id); r.Response != "old" || !r.UpdatedAt.Equal(version) {
		t.Errorf("conflict changed %+v", r)
	}
	// A dry run of it replaces nothing.
	if rep := e.importFile(file, importOptions{dryRun: true, replace: true}); rep.Replaced != 1 || rep.Unchanged != 1 {
		t.Errorf("dry run %+v", rep)
	}
	if r, _ := e.rule(id); r.Response != "old" {
		t.Errorf("dry run changed %+v", r)
	}
	if rep := e.importFile(file, importOptions{replace: true}); !slices.Equal(reportLines(rep), []string{"replaced guide", "unchanged other"}) {
		t.Errorf("with replace %q", reportLines(rep))
	}
	if r, _ := e.rule(id); r.Name != "guide" || r.Response != "new" || r.MatchType != MatchWord || r.UpdatedBy == nil || *r.UpdatedBy != staffID {
		t.Errorf("replaced %+v", r)
	}
	e.wantActive("after the replace", "guide", "other")
	if rep := e.importFile(file, importOptions{replace: true}); rep.Unchanged != 2 {
		t.Errorf("again %q", reportLines(rep))
	}
}

// A request past its timeout stops the import, also when nothing is left to write.
func TestImportCanceled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	im := newImporter(nil, discordtest.GuildID, staffID, importOptions{}, nil)
	cancel()
	if err := im.all(ctx, []imported{{skip: []string{"x"}}}); !errors.Is(err, context.Canceled) {
		t.Errorf("import went on: %v", err)
	}
}

func TestImportRuleLimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	triggers := make([]carlObj, 0, MaxRules+1)
	for i := range MaxRules + 1 {
		triggers = append(triggers, carlTrig(1, fmt.Sprintf("word %d", i), "x", nil))
	}
	rep := e.importFile(carlFile(t, triggers...), importOptions{})
	last := rep.Lines[MaxRules]
	if rep.Created != MaxRules || rep.Skipped != 1 || last.Action != ActionSkipped || last.Detail != "Rule limit reached: 200." {
		t.Errorf("created %d, skipped %d, last %+v", rep.Created, rep.Skipped, last)
	}
	if again := e.importFile(carlFile(t, triggers...), importOptions{}); again.Unchanged != MaxRules || again.Skipped != 1 {
		t.Errorf("again: unchanged %d, skipped %d", again.Unchanged, again.Skipped)
	}
}

// The enabled rules' instructions are capped together, as a save caps them; a rule that comes
// switched off adds none.
func TestImportInstructionLimit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	const heavy = "a{900}"
	m, _ := compile(MatchRegex, heavy, true)
	fit := maxTotalInsts / m.insts
	triggers := make([]carlObj, 0, fit+3)
	triggers = append(triggers, carlTrig(7, "a{1000}", "x", nil), carlTrig(7, heavy, "{require:Staff}x", nil))
	for i := range fit + 1 {
		triggers = append(triggers, carlTrig(7, fmt.Sprintf("%s%c", heavy, 'b'+i), "x", nil))
	}
	rep := e.importFile(carlFile(t, triggers...), importOptions{})
	first, last := rep.Lines[0], rep.Lines[len(rep.Lines)-1]
	// Each has a letter more than heavy, so one fewer may fit.
	if rep.Created < fit || first.Action != ActionSkipped || last.Action != ActionSkipped ||
		!strings.Contains(last.Detail, "10,000") || rep.Lines[1].Action != ActionCreated {
		t.Errorf("fit %d, report %+v", fit, rep)
	}
	total := 0
	for _, r := range e.stored() {
		total += activeInsts(&r.fields)
	}
	if total > maxTotalInsts {
		t.Errorf("enabled rules at %d instructions", total)
	}
}
