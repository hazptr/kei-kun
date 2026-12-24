package modlog

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// Serving and removing attachment copies (ADR 0013 §16). A copy is shown exactly while the message
// list shows an entry that lists its file, so a live message's copy, an ignored channel's and one
// past the retention are all 404.

// fileTimeout bounds one download, a large file on a slow phone included.
const fileTimeout = 5 * time.Minute

// inlineKinds are the types a browser may show from our origin, as http.DetectContentType names
// them, and what they are. Everything else is only ever downloaded, HTML, SVG and PDF among it.
var inlineKinds = map[string]FileKind{ //nolint:gochecknoglobals // a constant table
	"image/png":  FileImage,
	"image/jpeg": FileImage,
	"image/gif":  FileImage,
	"image/webp": FileImage,
	"video/mp4":  FileVideo,
	"video/webm": FileVideo,
}

// kindOf is what a browser may do with a copy of this sniffed type.
func kindOf(contentType string) FileKind {
	if k, ok := inlineKinds[contentType]; ok {
		return k
	}
	return FileOther
}

// printers picks the printer of a request's viewer (i18n.Locales).
type printers interface {
	ForRequest(r *http.Request) *i18n.Printer
}

// withCopies adds what became of each file's copy to items. Without a store none can be served, so
// a stored one isn't named; a removed file stays marked.
func (s *Module) withCopies(items []MessageEntry, copies map[snowflake.ID]copyInfo) {
	store, _ := s.copies.state()
	for i := range items {
		e := &items[i]
		files := [][]MessageFile{e.Attachments}
		if e.AfterAttachments != nil {
			files = append(files, *e.AfterAttachments)
		}
		for _, list := range files {
			for j := range list {
				if c, ok := copies[list[j].ID]; ok && c.messageID == e.MessageID && (store != nil || c.state != CopyStored) {
					list[j].Copy = fileCopy(list[j].ID, c)
				}
			}
		}
	}
}

// fileCopy is c on the wire.
func fileCopy(id snowflake.ID, c copyInfo) *FileCopy {
	out := &FileCopy{State: string(c.state), Size: c.size, Kind: FileOther}
	if c.state == CopyStored {
		out.URL = "/api/m/modlog" + strings.Replace(PathFile, "{attachment}", id.String(), 1)
		out.Kind = kindOf(c.contentType)
	}
	return out
}

// fileIDs are the attachments of rows, each once.
func fileIDs(rows []logEntry) []snowflake.ID {
	var out []snowflake.ID
	seen := map[snowflake.ID]bool{}
	for i := range rows {
		for _, list := range [][]Attachment{rows[i].attachments, rows[i].afterAttachments} {
			for _, a := range list {
				if !seen[a.ID] {
					seen[a.ID] = true
					out = append(out, a.ID)
				}
			}
		}
	}
	return out
}

// shownFile reads the copy the request names, as far as the message list shows it now: 404 without
// a store, without a copy and without an entry that lists the file.
func (s *Module) shownFile(r *http.Request) (snowflake.ID, *AttachmentStore, shownCopy, error) {
	notFound := &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	store, _ := s.copies.state()
	id, err := idParam(r.PathValue("attachment"), "attachment")
	if err != nil || store == nil {
		return 0, nil, shownCopy{}, notFound
	}
	ctx := r.Context()
	since := s.now().Add(-s.settings.Current().LogTTL)
	var c shownCopy
	var ok bool
	if err := s.pages.Read(ctx, func(q db.DBTX) error {
		var readErr error
		c, ok, readErr = readShownCopy(ctx, q, id, s.pages.GuildID, since, s.hiddenChannels())
		return readErr
	}); err != nil {
		return 0, nil, shownCopy{}, fmt.Errorf("attachment copy: %w", err)
	}
	if !ok {
		return 0, nil, shownCopy{}, notFound
	}
	return id, store, c, nil
}

// getFile answers GET /files/{attachment}: the copy's bytes, shown in the page only for
// inlineKinds. The dashboard's no-store stays: a file removed or run out must not live on in a
// browser's cache.
func (s *Module) getFile(w http.ResponseWriter, r *http.Request) {
	_, store, c, err := s.shownFile(r)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	var f *os.File
	if c.state == CopyStored {
		f, err = store.open(c.sum)
	}
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	if f == nil {
		s.writeError(w, r, &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound})
		return
	}
	defer func() { _ = f.Close() }() // read-only
	contentType, disposition := "application/octet-stream", "attachment"
	if kindOf(c.contentType) != FileOther {
		contentType, disposition = c.contentType, "inline"
	}
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": downloadName(c.filename)}))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	http.ServeContent(w, r, "", time.Time{}, f)
}

// downloadName is a member's filename as the browser gets it: no path separators, control or
// format characters (a right-to-left override hides an extension).
func downloadName(name string) string {
	name = strings.Map(func(c rune) rune {
		switch {
		case c == '/' || c == '\\':
			return '_'
		case unicode.IsControl(c) || unicode.Is(unicode.Cf, c):
			return -1
		}
		return c
	}, strings.ToValidUTF8(name, "_"))
	if strings.Trim(name, ". ") == "" {
		return "file"
	}
	return name
}

// removeFile answers POST /files/{attachment}/remove: every copy of the file goes, whoever posted
// it, and its hash is refused from now on. The purge finishes a removal cut short.
func (s *Module) removeFile(r *http.Request, _ struct{}) (FileRemoved, error) {
	by := webapi.ViewerOf(r).UserID
	if by == 0 {
		return FileRemoved{}, errors.New("remove attachment copy: no viewer")
	}
	id, store, c, err := s.shownFile(r)
	if err != nil {
		return FileRemoved{}, err
	}
	if c.state != CopyStored && c.state != CopyRemoved {
		return FileRemoved{}, &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	}
	n, err := store.remove(r.Context(), c.sum, s.pages.GuildID, by)
	if err != nil {
		return FileRemoved{}, err
	}
	webapi.SetAuditSummary(r, fmt.Sprintf("file %d: removed (%d copies)", id, n))
	return FileRemoved{Copies: n}, nil
}

// writeError writes err's envelope in the viewer's language: a *webapi.Error as it is, anything else
// logged and answered 500 internal.
func (s *Module) writeError(w http.ResponseWriter, r *http.Request, err error) {
	we, ok := errors.AsType[*webapi.Error](err)
	if !ok {
		s.log.ErrorContext(r.Context(), "attachment copy", slog.Any("err", err))
		we = &webapi.Error{Status: http.StatusInternalServerError, Code: webapi.CodeInternal}
	}
	webapi.WriteError(w, s.pages.Locales.ForRequest(r), we, "")
}

// open opens sum's file for reading; nil when it isn't there (removed since the row was read).
func (s *AttachmentStore) open(sum fileHash) (*os.File, error) {
	f, err := s.root.Open(sum.finalName())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil //nolint:nilnil // no file is an answer here, not a failure
	}
	if err != nil {
		return nil, fmt.Errorf("open attachment file: %w", err)
	}
	return f, nil
}

// remove refuses sum from now on, marks its stored rows removed and deletes the file, under its
// lock. It returns the rows it changed.
func (s *AttachmentStore) remove(ctx context.Context, sum fileHash, guildID, by snowflake.ID) (int64, error) {
	l := s.lock(sum)
	l.Lock()
	defer l.Unlock()
	ctx, cancel := context.WithTimeout(ctx, s.lockTimeout) // from the lock, as in Commit
	defer cancel()
	n, err := removeAttachment(ctx, s.db, sum, guildID, by)
	if err != nil {
		return 0, s.mark(sum, err)
	}
	return n, s.mark(sum, s.unlinkPresent(sum))
}
