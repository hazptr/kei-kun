package autoresp

import (
	"fmt"
	"mime/multipart"
	"net/http"
	"slices"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's import of Carl-bot's triggers (ADR 0023, amendment autoresp-import).

// importTimeout bounds an import request: one transaction over at most 200 rules and the upload.
const importTimeout = time.Minute

// importForm is the import's form.
type importForm struct {
	file []byte
	opts importOptions
}

// importTriggers answers POST /import: the file's triggers imported as the viewer's rules, and the
// report. A file that doesn't read is 409 refused; a dry run writes nothing.
func (m *Module) importTriggers(w http.ResponseWriter, r *http.Request) error {
	rep, err := m.runImport(r)
	if err != nil {
		return m.answer(r, err)
	}
	summary := msgAuditImport
	if rep.DryRun {
		summary = msgAuditImportDry
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(summary(rep.Created, rep.Replaced, rep.Unchanged, rep.Conflicts, rep.Skipped)))
	return webapi.WriteJSON(w, http.StatusOK, rep) //nolint:wrapcheck // names the write
}

func (m *Module) runImport(r *http.Request) (ImportReport, error) {
	by, err := viewer(r)
	if err != nil {
		return ImportReport{}, err
	}
	var form importForm
	err = webapi.ReadForm(r, form.read, ImportFile)
	if err != nil {
		return ImportReport{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	rules, warnings, err := readCarl(r.Context(), form.file, m.guild)
	if ctxErr := r.Context().Err(); ctxErr != nil {
		return ImportReport{}, fmt.Errorf("read import file: %w", ctxErr)
	}
	if err != nil {
		return ImportReport{}, conflict(msgImportUnreadable(err.Error()))
	}
	deletes := slices.ContainsFunc(rules, func(im imported) bool { return im.rule.DeleteMessage && len(im.skip) == 0 })
	if refused := mayDelete(r, deletes); refused != nil {
		return ImportReport{}, refused
	}
	rep, err := m.importRules(r.Context(), by, rules, form.opts)
	if err != nil {
		return ImportReport{}, err
	}
	rep.Warnings = nonNil(warnings)
	return rep, nil
}

// read sets the form's part p: a file over MaxImportFile is 409 refused, a flag that isn't a bool or
// an unknown part 400.
func (form *importForm) read(p *multipart.Part) (err error) {
	switch p.FormName() {
	case ImportFile:
		form.file, err = webapi.ReadPart(p, MaxImportFile, conflict(msgImportTooBig(core.Size(MaxImportFile))))
	case ImportDryRun:
		form.opts.dryRun, err = webapi.ReadFlag(p)
	case ImportReplace:
		form.opts.replace, err = webapi.ReadFlag(p)
	default:
		err = webapi.BadRequest()
	}
	return err
}
