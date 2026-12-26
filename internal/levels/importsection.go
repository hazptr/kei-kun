package levels

import (
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's Import page (ADR 0015 §12): Amari's leaderboard
// export uploaded to the dry run, then to the import, each answering the report. Both run under
// levels.import, synchronously: the file bounds the work.

const (
	// importTimeout bounds one upload and its run: reading 20 MiB and writing 100,000 rows take
	// seconds.
	importTimeout = 2 * time.Minute
	// formSlack is the multipart form's room besides the file: the boundaries, headers and the
	// small fields.
	formSlack = 64 << 10
	// maxField bounds a small field's value.
	maxField = 16
)

// importRoutes registers the import's state, the dry run and the import on r (levels.import).
func (m *Module) importRoutes(r *webapi.Router) {
	o := webapi.RawOpts{
		BodyLimit: MaxImportFile + formSlack, Timeout: importTimeout, Multipart: true,
		Req: reflect.TypeFor[ImportForm](), Resp: reflect.TypeFor[ImportReport](),
	}
	dry := o
	dry.Query = true
	webapi.Raw(r, http.MethodPost, PathImportDryRun, m.postImportDryRun, dry)
	webapi.Raw(r, http.MethodPost, PathImport, m.postImport, o)
	webapi.Get(r, PathImport, m.getImport)
}

// getImport answers GET /import.
func (m *Module) getImport(r *http.Request) (ImportState, error) {
	if err := webapi.Params(r); err != nil {
		return ImportState{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	// Read before the last import: one that ends in between shows as last, not as none.
	running := m.importing.Load()
	last, err := m.imports.last(r.Context())
	if err != nil {
		return ImportState{}, err
	}
	s := m.settings.Current()
	return ImportState{Running: running, Last: last, Syncs: m.syncsState(&s)}, nil
}

// postImportDryRun answers POST /import/dry-run: the report, nothing written.
func (m *Module) postImportDryRun(w http.ResponseWriter, r *http.Request) error {
	return m.runImport(w, r, true)
}

// postImport answers POST /import: the report, the rows written unless it has refusals.
func (m *Module) postImport(w http.ResponseWriter, r *http.Request) error {
	return m.runImport(w, r, false)
}

// runImport reads the form, runs the import as the viewer and writes the report, the reward
// roles named from the cache where it has them; a write's summary goes to the audit trail.
// One upload is read at a time (importBusy, 409 import_running), so parallel uploads don't each
// hold a decoded file; the advisory lock then orders it against another bot's. A written import wakes
// reconcile, which marks the imported members who have left. Once the file is read a write no longer
// depends on the request: closing the page doesn't stop it, and GET /import tells how it went. The
// module's jobs ending do, so no shutdown waits for it.
func (m *Module) runImport(w http.ResponseWriter, r *http.Request, dry bool) error {
	running := &webapi.Error{Status: http.StatusConflict, Code: CodeImportRunning, Msg: msgImportRunning()}
	if !m.importBusy.CompareAndSwap(false, true) {
		return running
	}
	defer m.importBusy.Store(false)
	f, o, err := readImportForm(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	p := m.locales.ForServer()
	o.DryRun, o.Actor, o.Reason = dry, webapi.ViewerOf(r).UserID, p.Text(msgImportReason())
	if !dry {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), importTimeout)
		defer cancel()
		defer context.AfterFunc(*m.jobs.Load(), cancel)() //nolint:contextcheck // the jobs' context, on purpose
		m.importing.Store(&ImportRun{Members: len(f.Members)})
		defer m.importing.Store(nil)
	}
	rep, err := m.imports.importAmari(ctx, &f, o)
	switch {
	case errors.Is(err, ErrImportRunning):
		return running
	case err != nil:
		return err
	}
	for i := range rep.Rewards {
		if role, ok := m.roleCache.Role(m.guild, rep.Rewards[i].Role); ok {
			rep.Rewards[i].Name, rep.Rewards[i].Color = role.Name, role.Color
		}
	}
	if rep.Written {
		m.wakeReconcile()
	}
	if !dry {
		summary := msgAuditImport(rep.Rows, rep.Insert, rep.Change)
		if !rep.Written {
			reasons := make([]string, len(rep.Refusals))
			for i, pr := range rep.Refusals {
				reasons[i] = string(pr)
			}
			summary = msgAuditImportRefused(strings.Join(reasons, ", "))
		}
		webapi.SetAuditSummary(r, p.Text(summary))
	}
	return webapi.WriteJSON(w, http.StatusOK, rep) //nolint:wrapcheck // names the write
}

// readImportForm reads the upload: one "file" part, decoded as it streams, and at most one each
// of "map", "replace" and "allowIncomplete"; any other part is refused.
func readImportForm(r *http.Request) (f AmariFile, o ImportOptions, err error) {
	err = webapi.ReadForm(r, func(p *multipart.Part) (err error) {
		if p.FormName() != "file" {
			return setOption(&o, p)
		}
		f, err = ReadAmari(p)
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); err != nil && !tooLarge {
			return &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: msgImportBadFile(err.Error())}
		}
		return err
	}, "file")
	return f, o, err //nolint:wrapcheck // a *webapi.Error for the viewer
}

// setOption reads the small field p into o; an unknown field or value is 400.
func setOption(o *ImportOptions, p *multipart.Part) error {
	b, err := webapi.ReadPart(p, maxField, webapi.BadRequest())
	if err != nil {
		return err //nolint:wrapcheck // webapi.ReadForm's
	}
	v := string(b)
	flag := v == "true"
	switch name := p.FormName(); {
	case name == "map" && (v == MapLevels || v == MapRaw):
		o.Map = v
	case name == "replace" && (flag || v == "false" || v == ""):
		o.Replace = flag
	case name == "allowIncomplete" && (flag || v == "false" || v == ""):
		o.AllowIncomplete = flag
	default:
		return webapi.BadRequest()
	}
	return nil
}
