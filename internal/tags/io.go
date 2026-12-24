package tags

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"strconv"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's import and export (ADR 0016 tags-io): the import reads the same formats as the
// CLI through the same core (Import), the export is /tags export's file.

// importTimeout bounds an import or export request: one transaction over at most 1,000 tags.
const importTimeout = time.Minute

// maxFormPart bounds the import form's small parts (format, dryRun, replace).
const maxFormPart = 64

// importForm is the import's form.
type importForm struct {
	file    []byte
	format  string
	dryRun  bool
	replace bool
}

// importTags answers POST /tags/import: the file read in its format (detected when none) and imported
// with the viewer as the owner of tags the file names none for; the report, the warnings and the
// counts. A file that doesn't read is 409 refused; a dry run writes nothing.
func (m *Module) importTags(w http.ResponseWriter, r *http.Request) {
	form, err := readImportForm(r)
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	f, warnings, err := ReadFile(form.file, form.format)
	if err != nil {
		m.writeError(w, r, &webapi.Error{Status: http.StatusConflict, Code: CodeRefused, Msg: msgImportUnreadable(err.Error())})
		return
	}
	v := webapi.ViewerOf(r)
	rep, err := Import(r.Context(), m.pool, m.guild, &f, ImportOptions{DryRun: form.dryRun, Replace: form.replace, Owner: v.UserID})
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	out := rep.Wire(form.dryRun, warnings)
	summary := fmt.Sprintf("tags import: %d created, %d replaced, %d unchanged, %d conflicts, %d skipped, %d aliases added",
		out.Created, out.Replaced, out.Unchanged, out.Conflicts, out.Skipped, out.Aliases)
	if form.dryRun {
		summary += "; preview"
	} else {
		m.Reload(r.Context())
	}
	webapi.SetAuditSummary(r, summary)
	if err := webapi.WriteJSON(w, http.StatusOK, out); err != nil {
		m.log.WarnContext(r.Context(), "write tags import answer", slog.Any("err", err))
	}
}

// readImportForm reads the import's multipart form: one file part and the optional format,
// dryRun and replace parts; anything else is 400, a file over MaxImportFile 409 refused.
func readImportForm(r *http.Request) (importForm, error) {
	bad := &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest}
	mr, err := r.MultipartReader()
	if err != nil {
		return importForm{}, bad
	}
	form := importForm{format: FormatAuto}
	seen := map[string]bool{}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return importForm{}, readError(err, bad)
		}
		name := part.FormName()
		if seen[name] {
			return importForm{}, bad
		}
		seen[name] = true
		limit := int64(maxFormPart)
		if name == ImportFile {
			limit = MaxImportFile
		}
		b, err := readPart(part, limit)
		if err != nil {
			return importForm{}, readError(err, bad)
		}
		if err := form.set(name, b, bad); err != nil {
			return importForm{}, err
		}
	}
	if !seen[ImportFile] {
		return importForm{}, bad
	}
	return form, nil
}

// set sets the form's part name to b: a file over MaxImportFile or an unknown format is 409
// refused, a flag that isn't a bool or an unknown part bad.
func (form *importForm) set(name string, b []byte, bad error) error {
	switch name {
	case ImportFile:
		if len(b) > MaxImportFile {
			return &webapi.Error{Status: http.StatusConflict, Code: CodeRefused, Msg: msgImportTooBig(core.Size(MaxImportFile))}
		}
		form.file = b
	case ImportFormat:
		form.format = string(b)
		if form.format != FormatAuto && form.format != FormatCarl && form.format != FormatKei {
			return &webapi.Error{Status: http.StatusConflict, Code: CodeRefused, Msg: msgImportFormat()}
		}
	case ImportDryRun, ImportReplace:
		v, err := strconv.ParseBool(string(b))
		if err != nil {
			return bad
		}
		if name == ImportDryRun {
			form.dryRun = v
		} else {
			form.replace = v
		}
	default:
		return bad
	}
	return nil
}

// readPart reads at most limit+1 bytes of p, so a longer part shows by its length.
func readPart(p *multipart.Part, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(p, limit+1))
	if err != nil {
		return nil, err //nolint:wrapcheck // readError reads it
	}
	return b, nil
}

// readError is the answer to a failed body read: 413 past the body limit, else bad.
func readError(err, bad error) error {
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		return &webapi.Error{Status: http.StatusRequestEntityTooLarge, Code: webapi.CodeTooLarge}
	}
	return bad
}

// exportTags answers GET /tags/export: every tag as /tags export's file, a download.
func (m *Module) exportTags(w http.ResponseWriter, r *http.Request) {
	body, _, err := m.export(r.Context())
	if err != nil {
		m.writeError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="tags.json"`)
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, bytes.NewReader(body)); err != nil {
		m.log.WarnContext(r.Context(), "write tags export", slog.Any("err", err))
	}
}

// export is every tag as the import shape's JSON, in one bounded read, and how many.
func (m *Module) export(ctx context.Context) ([]byte, int, error) {
	var rows []stored
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	if err := m.read(ctx, func(q db.DBTX) error {
		var err error
		rows, err = allTags(ctx, q, m.guild)
		return err
	}); err != nil {
		return nil, 0, fmt.Errorf("export tags: %w", err)
	}
	body, err := exportJSON(rows)
	return body, len(rows), err
}

// writeError writes err as the dashboard's error envelope: a *webapi.Error as it is, anything
// else logged and 500.
func (m *Module) writeError(w http.ResponseWriter, r *http.Request, err error) {
	we, ok := errors.AsType[*webapi.Error](err)
	if !ok {
		m.log.ErrorContext(r.Context(), "tags route", slog.String("path", r.URL.Path), slog.Any("err", err))
		we = &webapi.Error{Status: http.StatusInternalServerError, Code: webapi.CodeInternal}
	}
	webapi.WriteError(w, m.locales.ForRequest(r), we, "")
}

// Wire is r as the dashboard's ImportReport, with the file's warnings.
func (r *Report) Wire(dryRun bool, warnings []string) ImportReport {
	out := ImportReport{
		DryRun: dryRun, Lines: make([]ImportLine, len(r.Lines)), Warnings: warnings,
		Created: r.Count(ActCreated), Replaced: r.Count(ActReplaced), Unchanged: r.Count(ActUnchanged),
		Conflicts: r.Count(ActConflict), Skipped: r.Count(ActSkipped), Aliases: r.Count(ActAlias),
	}
	if out.Warnings == nil {
		out.Warnings = []string{}
	}
	for i, l := range r.Lines {
		out.Lines[i] = ImportLine{
			Action: l.Action, Name: l.Name, Detail: l.Detail, Translated: nonNil(l.Translated), Review: nonNil(l.Notes),
		}
	}
	return out
}

// nonNil is s, or an empty list for nil (the wire's lists are never null).
func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
