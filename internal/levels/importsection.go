package levels

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's Import page (ADR 0015 §12 and its 2026-12-22 amendment): Amari's leaderboard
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
	o := webapi.RawOpts{BodyLimit: MaxImportFile + formSlack, Timeout: importTimeout, Multipart: true}
	dry := o
	dry.Query = true
	webapi.Raw(r, http.MethodPost, PathImportDryRun, http.HandlerFunc(m.postImportDryRun), dry)
	webapi.Raw(r, http.MethodPost, PathImport, http.HandlerFunc(m.postImport), o)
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
func (m *Module) postImportDryRun(w http.ResponseWriter, r *http.Request) { m.runImport(w, r, true) }

// postImport answers POST /import: the report, the rows written unless it has refusals.
func (m *Module) postImport(w http.ResponseWriter, r *http.Request) { m.runImport(w, r, false) }

// runImport reads the form, runs the import as the viewer and writes the report, the reward
// roles named from the cache where it has them; a write's summary goes to the audit trail.
// One upload is read at a time (importBusy, 409 import_running), so parallel uploads don't each
// hold a decoded file; the advisory lock then orders it against the CLI's. A written import wakes
// reconcile, which marks the imported members who have left. Once the file is read a write no longer
// depends on the request: closing the page doesn't stop it, and GET /import tells how it went. The
// module's jobs ending do, so no shutdown waits for it.
func (m *Module) runImport(w http.ResponseWriter, r *http.Request, dry bool) {
	if !m.importBusy.CompareAndSwap(false, true) {
		m.writeError(w, r, &webapi.Error{Status: http.StatusConflict, Code: CodeImportRunning, Msg: msgImportRunning()})
		return
	}
	defer m.importBusy.Store(false)
	f, o, err := readImportForm(r)
	if err != nil {
		m.writeError(w, r, err)
		return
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
		m.writeError(w, r, &webapi.Error{Status: http.StatusConflict, Code: CodeImportRunning, Msg: msgImportRunning()})
		return
	case err != nil:
		m.writeError(w, r, err)
		return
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
	if werr := webapi.WriteJSON(w, http.StatusOK, rep); werr != nil {
		m.log.DebugContext(ctx, "write import report", slog.Any("err", werr))
	}
}

// readImportForm reads the upload: one "file" part, decoded as it streams, and at most one each
// of "map", "replace" and "allowIncomplete"; any other part is refused.
func readImportForm(r *http.Request) (AmariFile, ImportOptions, error) {
	var bad error = &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest}
	mr, err := r.MultipartReader()
	if err != nil {
		return AmariFile{}, ImportOptions{}, bad
	}
	var (
		f    AmariFile
		o    ImportOptions
		seen = map[string]bool{}
	)
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return AmariFile{}, ImportOptions{}, uploadError(err, bad)
		}
		name := part.FormName()
		if seen[name] {
			return AmariFile{}, ImportOptions{}, bad
		}
		seen[name] = true
		if name == "file" {
			if f, err = ReadAmari(part); err != nil {
				return AmariFile{}, ImportOptions{}, uploadError(err, &webapi.Error{
					Status: http.StatusBadRequest, Code: webapi.CodeBadRequest, Msg: msgImportBadFile(err.Error()),
				})
			}
			continue
		}
		if err := setOption(&o, name, part); err != nil {
			return AmariFile{}, ImportOptions{}, uploadError(err, bad)
		}
	}
	if !seen["file"] {
		return AmariFile{}, ImportOptions{}, bad
	}
	return f, o, nil
}

// setOption reads the small field name into o; an unknown field or value is an error.
func setOption(o *ImportOptions, name string, p *multipart.Part) error {
	b, err := io.ReadAll(io.LimitReader(p, maxField+1))
	if err != nil {
		return err //nolint:wrapcheck // uploadError reads it
	}
	v := string(b)
	flag := func(dst *bool) error {
		switch v {
		case "true":
			*dst = true
		case "false", "":
		default:
			return errors.New("not a flag")
		}
		return nil
	}
	switch name {
	case "map":
		if v != MapLevels && v != MapRaw {
			return errors.New("not a mapping")
		}
		o.Map = v
		return nil
	case "replace":
		return flag(&o.Replace)
	case "allowIncomplete":
		return flag(&o.AllowIncomplete)
	}
	return errors.New("unknown field")
}

// uploadError is the answer to a failed read of the upload: 413 past the body limit, else bad.
func uploadError(err, bad error) error {
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		return &webapi.Error{Status: http.StatusRequestEntityTooLarge, Code: webapi.CodeTooLarge}
	}
	return bad
}

// writeError writes err's envelope for a raw route, as the dashboard does for the typed ones: a
// *webapi.Error as it is, a query past db.ReadTimeout 422 too_broad, a timeout or a shutdown 503 timeout, nothing
// to a client that went away, anything else logged and 500.
func (m *Module) writeError(w http.ResponseWriter, r *http.Request, err error) {
	we, ok := errors.AsType[*webapi.Error](err)
	attrs := []any{slog.String("path", r.URL.Path), slog.Any("err", err)}
	switch {
	case ok:
	case errors.Is(err, context.Canceled) && r.Context().Err() != nil:
		m.log.DebugContext(r.Context(), "raw route cancelled", attrs...)
		return
	case errors.Is(err, db.ErrReadTimeout):
		m.log.InfoContext(r.Context(), "raw route too broad", attrs...)
		we = webapi.ErrTooBroad
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled): // too slow, or the bot is stopping
		m.log.WarnContext(r.Context(), "raw route timed out", attrs...)
		we = &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeTimeout}
	default:
		m.log.ErrorContext(r.Context(), "raw route", attrs...)
		we = &webapi.Error{Status: http.StatusInternalServerError, Code: webapi.CodeInternal}
	}
	webapi.WriteError(w, m.locales.ForRequest(r), we, "")
}
