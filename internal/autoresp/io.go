package autoresp

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's import of Carl-bot's triggers (ADR 0023, amendment autoresp-import).

// importTimeout bounds an import request: one transaction over at most 200 rules and the upload.
const importTimeout = time.Minute

// maxFormPart bounds the import form's small parts (dryRun, replace).
const maxFormPart = 64

// importForm is the import's form.
type importForm struct {
	file []byte
	opts importOptions
}

// importTriggers answers POST /import: the file's triggers imported as the viewer's rules, and the
// report. A file that doesn't read is 409 refused; a dry run writes nothing.
func (m *Module) importTriggers(w http.ResponseWriter, r *http.Request) {
	rep, err := m.runImport(r)
	if err != nil {
		m.writeError(w, r, m.answer(r, err))
		return
	}
	summary := msgAuditImport
	if rep.DryRun {
		summary = msgAuditImportDry
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(summary(rep.Created, rep.Replaced, rep.Unchanged, rep.Conflicts, rep.Skipped)))
	if err := webapi.WriteJSON(w, http.StatusOK, rep); err != nil {
		m.log.WarnContext(r.Context(), "write auto responses import answer", slog.Any("err", err))
	}
}

func (m *Module) runImport(r *http.Request) (ImportReport, error) {
	by, err := viewer(r)
	if err != nil {
		return ImportReport{}, err
	}
	form, err := readImportForm(r)
	if err != nil {
		return ImportReport{}, err
	}
	rules, warnings, err := readCarl(r.Context(), form.file, m.guild)
	if ctxErr := r.Context().Err(); ctxErr != nil {
		return ImportReport{}, fmt.Errorf("read import file: %w", ctxErr)
	}
	if err != nil {
		return ImportReport{}, &webapi.Error{Status: http.StatusConflict, Code: CodeRefused, Msg: msgImportUnreadable(err.Error())}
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

// readImportForm reads the import's multipart form: one file part and the optional dryRun and
// replace parts; anything else is 400, a file over MaxImportFile 409 refused.
func readImportForm(r *http.Request) (importForm, error) {
	bad := &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest}
	mr, err := r.MultipartReader()
	if err != nil {
		return importForm{}, bad
	}
	var form importForm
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
		b, err := io.ReadAll(io.LimitReader(part, limit+1)) // one more, so a longer part shows by its length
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

// set sets the form's part name to b: a file over MaxImportFile is 409 refused, a flag that isn't a
// bool or an unknown part bad.
func (form *importForm) set(name string, b []byte, bad error) error {
	if name == ImportFile {
		if len(b) > MaxImportFile {
			return &webapi.Error{Status: http.StatusConflict, Code: CodeRefused, Msg: msgImportTooBig(core.Size(MaxImportFile))}
		}
		form.file = b
		return nil
	}
	v, err := strconv.ParseBool(string(b))
	switch {
	case err != nil:
		return bad
	case name == ImportDryRun:
		form.opts.dryRun = v
	case name == ImportReplace:
		form.opts.replace = v
	default:
		return bad
	}
	return nil
}

// readError is the answer to a failed body read: 413 past the body limit, else bad.
func readError(err, bad error) error {
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		return &webapi.Error{Status: http.StatusRequestEntityTooLarge, Code: webapi.CodeTooLarge}
	}
	return bad
}

// writeError writes err as the dashboard's error envelope: a *webapi.Error as it is, anything
// else logged and 500.
func (m *Module) writeError(w http.ResponseWriter, r *http.Request, err error) {
	we, ok := errors.AsType[*webapi.Error](err)
	if !ok {
		m.log.ErrorContext(r.Context(), "auto responses import", slog.Any("err", err))
		we = &webapi.Error{Status: http.StatusInternalServerError, Code: webapi.CodeInternal}
	}
	webapi.WriteError(w, m.locales.ForRequest(r), we, "")
}
