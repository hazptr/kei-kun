package levels

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/testdb"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// importHarness is the section harness with the import on a database of its own; the import lock
// is the database's, so the section's tests import into discordtest.GuildID one at a time, in
// TestImportSection.
func importHarness(t *testing.T) (*harness, *pgxpool.Pool) {
	t.Helper()
	h := newSectionHarness(t)
	pool := testdb.Pool(t)
	h.m.imports = pgImport{pool: pool, guild: discordtest.GuildID}
	return h, pool
}

// form is a multipart body: the file under "file" when file isn't nil, then fields in order.
func form(t *testing.T, file []byte, fields ...string) (body []byte, contentType string) {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	if file != nil {
		fw, err := w.CreateFormFile("file", "amari.json")
		if err == nil {
			_, err = fw.Write(file)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i+1 < len(fields); i += 2 {
		if err := w.WriteField(fields[i], fields[i+1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes(), w.FormDataContentType()
}

// upload sends body to the import route pattern as the dashboard would once its gate passed (its
// body limit included), returning the recorder and the audit summary.
func (h *harness) upload(t *testing.T, pattern string, body []byte, contentType string, p *i18n.Printer) (*httptest.ResponseRecorder, string) {
	t.Helper()
	ep := endpoint(t, h.m, http.MethodPost, pattern)
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/x", bytes.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	r.Body = http.MaxBytesReader(rec, r.Body, ep.BodyLimit)
	ctx, summary := webapi.WithAuditSlot(webapi.WithViewer(r.Context(), ownerViewer()))
	r = r.WithContext(ctx)
	if p == nil {
		p = i18ntest.Catalog(t).Printer()
	}
	h.m.locales = fixedLocales(p)
	if err := ep.Serve(rec, r); err != nil {
		t.Fatal(err)
	}
	return rec, summary()
}

// TestImportEndpoints: the dry run is a query, the import a change, both multipart under
// levels.import with the import's body limit and timeout.
func TestImportEndpoints(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	for _, c := range []struct {
		path string
		kind webapi.Kind
	}{{PathImportDryRun, webapi.KindQuery}, {PathImport, webapi.KindChange}} {
		ep := endpoint(t, h.m, http.MethodPost, c.path)
		if ep.Kind != c.kind || ep.Cap != CapImport || !ep.Multipart || ep.BodyLimit != MaxImportFile+formSlack || ep.Timeout != importTimeout {
			t.Errorf("%s: %+v", c.path, ep)
		}
	}
	i := slices.IndexFunc(Capabilities(), func(c core.Capability) bool { return c.ID == CapImport })
	if i < 0 || !Capabilities()[i].Dangerous || len(Capabilities()[i].Default.Groups) != 0 || Capabilities()[i].Default.Hand {
		t.Errorf("levels.import declared as %+v", Capabilities())
	}
}

// TestImportSection: the dry run answers the report and writes nothing, the reward roles named
// from the cache; the import writes as the viewer, audited; a second import is refused, audited;
// another upload being read, or another import holding the lock, is 409; the form's refusals. A
// written import wakes reconcile.
func TestImportSection(t *testing.T) {
	t.Parallel()
	h, pool := importHarness(t)
	doc := strings.ReplaceAll(amariDoc(discordtest.GuildID, "", amari(0, 1655), amari(1, 40)),
		impRole2.String(), rFree.String()) // rFree is cached as "Free"

	importDryRun(t, h, pool, doc)
	importWrite(t, h, pool, doc)
	importRunning(t, h, pool, doc)
	importForm(t, h, doc)
}

// importDryRun: TestImportSection's dry run.
func importDryRun(t *testing.T, h *harness, pool *pgxpool.Pool, doc string) {
	t.Helper()
	{
		body, ct := form(t, []byte(doc), "map", MapLevels, "replace", "false")
		rec, summary := h.upload(t, PathImportDryRun, body, ct, nil)
		rep := decodeAs[ImportReport](t, rec, http.StatusOK)
		if !rep.DryRun || rep.Written || rep.Insert != 2 || rep.File.Bound != discordtest.GuildID || summary != "" {
			t.Errorf("dry run %+v, summary %q", rep, summary)
		}
		if len(rep.Rewards) != 2 || rep.Rewards[0].Role != rFree || rep.Rewards[0].Name != "Free" || rep.Rewards[0].Color != 0xabcdef ||
			rep.Rewards[1].Role != impRole {
			t.Errorf("rewards %+v", rep.Rewards)
		}
		if len(allXP(t, pool, discordtest.GuildID)) != 0 || len(h.m.reconcileWake) != 0 {
			t.Error("dry run wrote or woke reconcile")
		}
	}
}

// importWrite: TestImportSection's imports.
func importWrite(t *testing.T, h *harness, pool *pgxpool.Pool, doc string) {
	t.Helper()
	{
		body, ct := form(t, []byte(doc))
		rec, summary := h.upload(t, PathImport, body, ct, nil)
		rep := decodeAs[ImportReport](t, rec, http.StatusOK)
		if !rep.Written || summary != "Amari import: 2 members, 2 added, 0 changed" {
			t.Errorf("import %+v, summary %q", rep, summary)
		}
		got := importChanges(t, pool, discordtest.GuildID)
		if len(got) != 2 || got[0].actor == nil || *got[0].actor != db.ID64(owner) || got[0].reason == nil || *got[0].reason != "Amari import" {
			t.Errorf("changes %+v", got)
		}
		if len(h.m.reconcileWake) != 1 {
			t.Error("written import didn't wake reconcile")
		}
		<-h.m.reconcileWake
		rec, summary = h.upload(t, PathImport, body, ct, nil)
		rep = decodeAs[ImportReport](t, rec, http.StatusOK)
		if rep.Written || !slices.Equal(rep.Refusals, []ImportProblem{ProblemImported}) || summary != "Amari import refused: imported" {
			t.Errorf("again %+v, summary %q", rep, summary)
		}
		if len(h.m.reconcileWake) != 0 {
			t.Error("refused import woke reconcile")
		}
		body, ct = form(t, []byte(doc), "replace", "true", "map", MapRaw)
		rep = decodeAs[ImportReport](t, first(h.upload(t, PathImport, body, ct, nil)), http.StatusOK)
		if !rep.Written || rep.Map != MapRaw || rep.Change != 2 {
			t.Errorf("replace, raw: %+v", rep)
		}
	}
}

// importRunning: TestImportSection's run against another upload being read here, then against
// another import's lock.
func importRunning(t *testing.T, h *harness, pool *pgxpool.Pool, doc string) {
	t.Helper()
	{
		h.m.importBusy.Store(true)
		body, ct := form(t, []byte(doc))
		for _, path := range []string{PathImportDryRun, PathImport} {
			rec, _ := h.upload(t, path, body, ct, nil)
			if env := decodeAs[webapi.Envelope](t, rec, http.StatusConflict); env.Error.Code != CodeImportRunning {
				t.Errorf("busy %s: %s", path, rec.Body)
			}
		}
		h.m.importBusy.Store(false)
	}
	{
		release := holdImportLock(t, pool, discordtest.GuildID)
		defer release()
		body, ct := form(t, []byte(doc))
		for _, path := range []string{PathImportDryRun, PathImport} {
			rec, _ := h.upload(t, path, body, ct, i18ntest.Pseudo(t))
			env := decodeAs[webapi.Envelope](t, rec, http.StatusConflict)
			if env.Error.Code != CodeImportRunning {
				t.Errorf("%s: %s", path, rec.Body)
			}
			i18ntest.NoEnglish(t, env.Error.Message)
		}
	}
}

// importForm: TestImportSection's refused forms.
func importForm(t *testing.T, h *harness, doc string) {
	t.Helper()
	{
		big := []byte(`{"guild":"1","x":"` + strings.Repeat("a", MaxImportFile+formSlack) + `"}`)
		for _, c := range []struct {
			name   string
			file   []byte
			fields []string
			status int
			msg    string
		}{
			{"no file", nil, []string{"map", MapLevels}, http.StatusBadRequest, ""},
			{"not an export", []byte("{}"), nil, http.StatusBadRequest, "Not an Amari leaderboard export: "},
			{"bad map", []byte(doc), []string{"map", "exp"}, http.StatusBadRequest, ""},
			{"bad flag", []byte(doc), []string{"replace", "yes"}, http.StatusBadRequest, ""},
			{"unknown field", []byte(doc), []string{"owner", "1"}, http.StatusBadRequest, ""},
			{"field twice", []byte(doc), []string{"replace", "true", "replace", "true"}, http.StatusBadRequest, ""},
			{"too large", big, nil, http.StatusRequestEntityTooLarge, ""},
		} {
			body, ct := form(t, c.file, c.fields...)
			rec, _ := h.upload(t, PathImportDryRun, body, ct, nil)
			env := decodeAs[webapi.Envelope](t, rec, c.status)
			if !strings.HasPrefix(env.Error.Message, c.msg) {
				t.Errorf("%s: %s", c.name, rec.Body)
			}
		}
		rec, _ := h.upload(t, PathImportDryRun, []byte(doc), "application/json", nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("JSON body: %d", rec.Code)
		}
		body, ct := form(t, []byte("{}"))
		rec, _ = h.upload(t, PathImportDryRun, body, ct, i18ntest.Pseudo(t))
		i18ntest.NoEnglish(t, decodeAs[webapi.Envelope](t, rec, http.StatusBadRequest).Error.Message)
	}
}

// first is the first of two results.
func first[A, B any](a A, _ B) A { return a }

// TestUploadError: past the body limit is 413, any other read error the given one.
func TestUploadError(t *testing.T) {
	t.Parallel()
	bad := errors.New("bad")
	var we *webapi.Error
	if err := uploadError(&http.MaxBytesError{Limit: 1}, bad); !errors.As(err, &we) || we.Status != http.StatusRequestEntityTooLarge {
		t.Errorf("max bytes: %v", err)
	}
	if err := uploadError(io.ErrUnexpectedEOF, bad); !errors.Is(err, bad) {
		t.Errorf("other: %v", err)
	}
}
