package tags

import (
	"context"
	"fmt"
	"mime/multipart"
	"net/http"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's import and export (ADR 0016 §8): the import is Import's, the export /tags export's file.

// importTimeout bounds an import or export request: one transaction over at most 1,000 tags.
const importTimeout = time.Minute

// maxFormat bounds the import form's format part, in bytes.
const maxFormat = 64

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
func (m *Module) importTags(w http.ResponseWriter, r *http.Request) error {
	form := importForm{format: FormatAuto}
	if err := webapi.ReadForm(r, form.read, ImportFile); err != nil {
		return err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	f, warnings, err := ReadFile(form.file, form.format)
	if err != nil {
		return importRefused(msgImportUnreadable(err.Error()))
	}
	v := webapi.ViewerOf(r)
	rep, err := Import(r.Context(), m.pool, m.guild, &f, ImportOptions{DryRun: form.dryRun, Replace: form.replace, Owner: v.UserID})
	if err != nil {
		return err
	}
	out := rep.Wire(form.dryRun, warnings)
	summary := msgAuditImport
	if form.dryRun {
		summary = msgAuditImportDry
	} else {
		m.Reload(r.Context())
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(
		summary(out.Created, out.Replaced, out.Unchanged, out.Conflicts, out.Skipped, out.Aliases)))
	return webapi.WriteJSON(w, http.StatusOK, out) //nolint:wrapcheck // names the write
}

// read sets the form's part p: a file over MaxImportFile or an unknown format is 409 refused, a flag
// that isn't a bool or an unknown part 400.
func (form *importForm) read(p *multipart.Part) (err error) {
	switch p.FormName() {
	case ImportFile:
		form.file, err = webapi.ReadPart(p, MaxImportFile, importRefused(msgImportTooBig(core.Size(MaxImportFile))))
	case ImportFormat:
		var b []byte
		b, err = webapi.ReadPart(p, maxFormat, importRefused(msgImportFormat()))
		form.format = string(b)
		if err == nil && form.format != FormatAuto && form.format != FormatCarl && form.format != FormatKei {
			err = importRefused(msgImportFormat())
		}
	case ImportDryRun:
		form.dryRun, err = webapi.ReadFlag(p)
	case ImportReplace:
		form.replace, err = webapi.ReadFlag(p)
	default:
		err = webapi.BadRequest()
	}
	return err
}

// importRefused is a file that can't be imported, 409 with the reason.
func importRefused(msg core.Msg) error {
	return &webapi.Error{Status: http.StatusConflict, Code: CodeRefused, Msg: msg}
}

// exportTags answers GET /tags/export: every tag as /tags export's file, a download.
func (m *Module) exportTags(w http.ResponseWriter, r *http.Request) error {
	if err := webapi.Params(r); err != nil {
		return err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	body, _, err := m.export(r.Context())
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="tags.json"`)
	if _, err := w.Write(body); err != nil {
		return fmt.Errorf("write tags export: %w", err)
	}
	return nil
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

// Wire is r as the dashboard's ImportReport, with the file's warnings.
func (r *Report) Wire(dryRun bool, warnings []string) ImportReport {
	out := ImportReport{
		DryRun: dryRun, Lines: make([]ImportLine, len(r.Lines)), Warnings: warnings,
		Created: r.Count(ActCreated), Replaced: r.Count(ActReplaced), Unchanged: r.Count(ActUnchanged),
		Conflicts: r.Count(ActConflict), Skipped: r.Count(ActSkipped), Aliases: r.Count(ActAlias),
		NoAliases: r.Count(ActNoAlias),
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
