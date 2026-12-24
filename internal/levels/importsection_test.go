package levels

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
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

// importState is GET /import as decoded.
func (h *harness) importState(t *testing.T) ImportState {
	t.Helper()
	r := httptest.NewRequestWithContext(webapi.WithViewer(t.Context(), ownerViewer()), http.MethodGet, "/x", nil)
	rec := httptest.NewRecorder()
	if err := endpoint(t, h.m, http.MethodGet, PathImport).Serve(rec, r); err != nil {
		t.Fatal(err)
	}
	return decodeAs[ImportState](t, rec, http.StatusOK)
}

// TestImportState: GET /import, under levels.import, has no last import at first, then what the last
// written one did (a dry run and a refused one change nothing); it is marked once a reconcile that
// started after it ran through, synced once every member's roles were queued (one member's don't
// count), and neither again after the next import.
func TestImportState(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	pool, guild := testdb.Pool(t), snowflake.ID(1215000000000000015)
	h.m.imports = pgImport{pool: pool, guild: guild}
	if ep := endpoint(t, h.m, http.MethodGet, PathImport); ep.Cap != CapImport {
		t.Errorf("cap %s", ep.Cap)
	}
	if st := h.importState(t); st.Last != nil || st.Running != nil || st.Syncs != SyncsOff {
		t.Errorf("at first %+v", st)
	}
	doc := amariDoc(guild, "", amari(0, 1655), amari(1, 40))
	importOf(t, pool, guild, doc, ImportOptions{DryRun: true})
	if st := h.importState(t); st.Last != nil {
		t.Errorf("after a dry run %+v", st.Last)
	}
	importOf(t, pool, guild, doc, ImportOptions{})
	importOf(t, pool, guild, doc, ImportOptions{}) // refused
	st := h.importState(t)
	if l := st.Last; l == nil || l.Insert != 2 || l.Change != 0 || l.Marked || l.Synced || time.Since(l.At).Abs() > time.Hour {
		t.Fatalf("after the import %+v", l)
	}

	cacheMembers(h, 1, member1)
	h.m.reconcile(t.Context())
	if l := h.importState(t).Last; !l.Marked || l.Synced || !l.At.Equal(st.Last.At) {
		t.Errorf("after reconcile %+v", l)
	}
	for _, c := range []struct {
		member snowflake.ID
		synced bool
	}{{member1, false}, {0, true}} {
		if _, err := Resync(t.Context(), pool, guild, c.member); err != nil {
			t.Fatal(err)
		}
		if l := h.importState(t).Last; l.Synced != c.synced {
			t.Errorf("resync of %d: %+v", c.member, l)
		}
	}
	importOf(t, pool, guild, amariDoc(guild, "", amari(0, 1700)), ImportOptions{Replace: true})
	if l := h.importState(t).Last; l.Insert != 0 || l.Change != 1 || l.Marked || l.Synced {
		t.Errorf("after the next import %+v", l)
	}
}

// TestResyncOfItsImport: an import written while a resync goes through its pages isn't noted as synced.
func TestResyncOfItsImport(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	pool, guild := testdb.Pool(t), snowflake.ID(1215000000000000017)
	h.m.imports = pgImport{pool: pool, guild: guild}
	addReward(t, pool, guild, snowflake.ID(1215000000000000018), 1)
	importOf(t, pool, guild, amariDoc(guild, "", amari(0, 1655)), ImportOptions{})
	// The other import, at the first page.
	if _, err := pool.Exec(t.Context(), `
		CREATE FUNCTION later_import() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			UPDATE levels_imports SET imported_at = imported_at + interval '1 second' WHERE guild_id = NEW.guild_id;
			RETURN NEW;
		END $$;
		CREATE TRIGGER later_import AFTER INSERT ON level_role_syncs FOR EACH ROW EXECUTE FUNCTION later_import()`); err != nil {
		t.Fatal(err)
	}
	if n, err := Resync(t.Context(), pool, guild, 0); err != nil || n != 1 {
		t.Fatalf("resync queued %d, %v", n, err)
	}
	if l := h.importState(t).Last; l.Synced {
		t.Errorf("the later import is synced: %+v", l)
	}
}

// TestImportEndsWithJobs: an import that runs ends with the module's jobs, or with the bot while
// levels is Off, so a shutdown doesn't wait for it.
func TestImportEndsWithJobs(t *testing.T) {
	t.Parallel()
	for _, off := range []bool{false, true} {
		t.Run(fmt.Sprintf("off %v", off), func(t *testing.T) {
			t.Parallel()
			importEndsWithJobs(t, off)
		})
	}
}

func importEndsWithJobs(t *testing.T, off bool) {
	t.Helper()
	h := newSectionHarness(t)
	b := &blockedImport{started: make(chan struct{}), release: make(chan struct{})}
	h.m.imports = b
	h.m.locales = fixedLocales(i18ntest.Catalog(t).Printer())
	jobs, stop := context.WithCancel(t.Context())
	stopped := make(chan error, 1)
	if off {
		h.m.EnterOff(jobs)
		stopped <- nil
	} else {
		flush := h.m.Jobs()[0]
		go func() { stopped <- flush.Run(jobs) }()
		for *h.m.jobs.Load() != jobs {
			time.Sleep(time.Millisecond)
		}
	}
	body, ct := form(t, []byte(amariDoc(discordtest.GuildID, "", amari(0, 1655))))
	r := httptest.NewRequestWithContext(webapi.WithViewer(t.Context(), ownerViewer()), http.MethodPost, "/x", bytes.NewReader(body))
	r.Header.Set("Content-Type", ct)
	rec := httptest.NewRecorder()
	done := make(chan error, 1)
	ep := endpoint(t, h.m, http.MethodPost, PathImport)
	go func() { done <- ep.Serve(rec, r) }()
	<-b.started
	stop()
	select {
	case err := <-done:
		if err != nil || rec.Code != http.StatusServiceUnavailable {
			t.Errorf("served %v, status %d", err, rec.Code)
		}
	case <-time.After(20 * time.Second):
		t.Error("the import goes on")
		close(b.release)
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if err := <-stopped; err != nil {
		t.Errorf("flush: %v", err)
	}
}

// TestReconcileMarksItsImport: a reconcile that began before an import, failed or was skipped
// doesn't mark it.
func TestReconcileMarksItsImport(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	pool, guild := testdb.Pool(t), snowflake.ID(1215000000000000016)
	h.m.imports = pgImport{pool: pool, guild: guild}
	doc := amariDoc(guild, "", amari(0, 1655))
	importOf(t, pool, guild, doc, ImportOptions{})
	marked := func() bool { return h.importState(t).Last.Marked }

	h.members.left[member1] = false
	cacheMembers(h, 1, member1)
	h.members.err = errDown
	h.m.reconcile(t.Context())
	if marked() {
		t.Error("a failed run marked it")
	}
	h.members.err = nil
	h.m.testBeforeWrites = func() {
		h.m.testBeforeWrites = nil
		importOf(t, pool, guild, doc, ImportOptions{Replace: true})
	}
	h.m.reconcile(t.Context())
	if marked() {
		t.Error("the run it came into marked it")
	}
	cacheMembers(h, 100, member1)
	h.m.reconcile(t.Context())
	if marked() {
		t.Error("a skipped run marked it")
	}
	cacheMembers(h, 1, member1)
	h.m.reconcile(t.Context())
	if !marked() {
		t.Error("the next run didn't mark it")
	}
}

// blockedImport is an importDB whose import says it started and waits for release.
type blockedImport struct {
	noImports
	started, release chan struct{}
	err              error // the import's context error once released
}

func (b *blockedImport) importAmari(ctx context.Context, _ *AmariFile, _ ImportOptions) (ImportReport, error) {
	close(b.started)
	select {
	case <-b.release:
	case <-ctx.Done():
	}
	b.err = ctx.Err()
	return ImportReport{Written: true}, b.err
}

// TestImportOutlivesItsRequest: GET /import shows the import that runs with its members, and the
// import goes on when its request ends.
func TestImportOutlivesItsRequest(t *testing.T) {
	t.Parallel()
	h := newSectionHarness(t)
	b := &blockedImport{started: make(chan struct{}), release: make(chan struct{})}
	h.m.imports = b
	body, ct := form(t, []byte(amariDoc(discordtest.GuildID, "", amari(0, 1655), amari(1, 40))))
	ctx, cancel := context.WithCancel(webapi.WithViewer(t.Context(), ownerViewer()))
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/x", bytes.NewReader(body))
	r.Header.Set("Content-Type", ct)
	h.m.locales = fixedLocales(i18ntest.Catalog(t).Printer())
	done := make(chan error, 1)
	ep := endpoint(t, h.m, http.MethodPost, PathImport)
	go func() { done <- ep.Serve(httptest.NewRecorder(), r) }()
	<-b.started
	if run := h.importState(t).Running; run == nil || run.Members != 2 {
		t.Errorf("running %+v", run)
	}
	cancel()
	close(b.release)
	if err := <-done; err != nil || b.err != nil {
		t.Errorf("served %v, import %v", err, b.err)
	}
	if run := h.importState(t).Running; run != nil {
		t.Errorf("still running %+v", run)
	}
}

// TestPreparedOff: a reward and an import made while levels is Off queue no role sync, and the next
// run On gives nobody a role; its reconcile marks the member who left, and the import with it.
func TestPreparedOff(t *testing.T) {
	t.Parallel()
	pool, guild := testdb.Pool(t), discordtest.GuildID
	stays, gone := amari(0, 1655), amari(1, 40)
	run := func() *harness {
		h := pgModule(t, pool, guild, newClock())
		h.set.update(func(s *Settings) { s.RewardRoles = true })
		cacheRoles(h)
		cacheMembers(h, 2, stays.id)
		return h
	}
	noSync := func(when string) {
		t.Helper()
		for _, u := range []snowflake.ID{stays.id, gone.id} {
			if s, ok := storedSync(t, pool, guild, u); ok {
				t.Errorf("%s: a role sync of %d queued: %+v", when, u, s)
			}
		}
	}

	off := run()
	off.m.EnterOff(t.Context())
	rec, _ := off.serve(t, sectionCall{method: http.MethodPost, pattern: PathRewards, body: AddReward{Role: rLow, Level: 1}, viewer: ownerViewer()})
	decodeAs[Rewards](t, rec, http.StatusOK)
	body, ct := form(t, []byte(amariDoc(guild, "", stays, gone)))
	if rep := decodeAs[ImportReport](t, first(off.upload(t, PathImport, body, ct, nil)), http.StatusOK); !rep.Written {
		t.Fatalf("import %+v", rep)
	}
	noSync("while Off")

	on := run()
	on.m.reconcile(t.Context())
	on.m.rolesync(t.Context())
	noSync("On")
	if got := on.rest.RoleChanges(); len(got) != 0 {
		t.Errorf("roles changed: %+v", got)
	}
	if xp := allXP(t, pool, guild); xp[stays.id][2] != 0 || xp[gone.id][2] != 1 {
		t.Errorf("xp, messages, left: %v; want only %d left", xp, gone.id)
	}
	if last := on.importState(t).Last; last == nil || !last.Marked || last.Synced {
		t.Errorf("import %+v, want its leavers marked, not synced", last)
	}
	// Sync roles then finds the reward and the member.
	rec, _ = on.serve(t, sectionCall{method: http.MethodPost, pattern: PathResync, body: ResyncRequest{}, viewer: ownerViewer()})
	if got := decodeAs[Resynced](t, rec, http.StatusOK); got.Queued != 1 {
		t.Errorf("resync queued %d, want 1", got.Queued)
	}
}
