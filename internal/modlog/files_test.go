package modlog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// request sends one request to the section as moderatorID, with the errors of typed routes written
// as the dashboard writes them, headers set by the dashboard among them.
func (h *copyHarness) request(tb testing.TB, method, path string, header ...string) *httptest.ResponseRecorder {
	tb.Helper()
	sec, err := webapi.Collect(h.m)
	if err != nil {
		tb.Fatal(err)
	}
	mux := http.NewServeMux()
	for _, e := range sec.Endpoints {
		mux.HandleFunc(e.Method+" "+e.Path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if err := e.Serve(w, r); err != nil {
				we, ok := errors.AsType[*webapi.Error](err)
				if !ok {
					tb.Errorf("%s %s: %v", method, path, err)
					we = &webapi.Error{Status: http.StatusInternalServerError, Code: webapi.CodeInternal}
				}
				writeEnvelope(w, we)
			}
		})
	}
	ctx := webapi.WithViewer(tb.Context(), webapi.Viewer{UserID: moderatorID})
	r := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader("{}"))
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

// wantFile checks that attachment n is served with body, or refused with 404 for nil.
func (h *copyHarness) wantFile(tb testing.TB, step string, n int, body []byte) {
	tb.Helper()
	w := h.request(tb, http.MethodGet, fmt.Sprintf("/files/%d", n))
	switch {
	case body == nil && (w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), webapi.CodeNotFound)):
		tb.Errorf("%s: file %d: %d %q, want 404", step, n, w.Code, w.Body)
	case body != nil && (w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), body)):
		tb.Errorf("%s: file %d: %d, %d bytes, want it", step, n, w.Code, w.Body.Len())
	}
}

// listed are the copies of the list, by file, as state and URL.
func (h *copyHarness) listed(tb testing.TB) map[int]string {
	tb.Helper()
	w := h.request(tb, http.MethodGet, "/messages")
	var page Messages
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != http.StatusOK {
		tb.Fatalf("list: %d %s %v", w.Code, w.Body, err)
	}
	out := map[int]string{}
	for i := range page.Items {
		files := page.Items[i].Attachments
		if a := page.Items[i].AfterAttachments; a != nil {
			files = append(files, *a...)
		}
		for _, f := range files {
			out[int(f.ID)] = "none"
			if f.Copy != nil {
				out[int(f.ID)] = strings.TrimSpace(f.Copy.State + " " + f.Copy.URL)
			}
		}
	}
	return out
}

// TestFileShown: a copy is served only while the list shows an entry with it: never of a live
// message, of an ignored channel, past the retention, or for a file no entry lists.
func TestFileShown(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.wantFile(t, "no store yet", 1, nil)
	h.open(t)
	body := pngBytes(1)
	h.create(withFiles(message(1, chanA, "a"), h.file(1, body)))
	h.create(withFiles(message(2, threadA, "b"), h.file(2, body)))
	h.create(withFiles(message(3, chanA, "c"), h.file(3, body), h.file(4, body)))
	h.drain(t)
	for n := range 4 {
		h.wantFile(t, "live message", n+1, nil)
	}
	h.wantFile(t, "unknown", 99, nil)
	for _, path := range []string{"/files/x", "/files/0", "/files/..%2f1", "/files/99999999999999999999"} {
		if w := h.request(t, http.MethodGet, path); w.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d", path, w.Code)
		}
	}

	h.deleteMessage(chanA, 1)
	h.deleteMessage(threadA, 2)
	h.edit(message(3, chanA, "c"), "c, one file less", withFiles(message(3, chanA, ""), h.file(3, body)).Attachments...)
	for n := range 4 {
		h.wantFile(t, "logged", n+1, body)
	}
	want := map[int]string{}
	for n := 1; n <= 4; n++ {
		want[n] = fmt.Sprintf("stored /api/m/modlog/files/%d", n)
	}
	if got := h.listed(t); !maps.Equal(got, want) {
		t.Errorf("list %v, want %v", got, want)
	}

	ignored := h.set.Current().IgnoredChannels
	h.set.set(func(s *Settings) { s.IgnoredChannels = append(slices.Clone(ignored), chanA) })
	h.wantFile(t, "channel ignored", 1, nil)
	h.wantFile(t, "its thread", 2, nil)
	h.set.set(func(s *Settings) { s.IgnoredChannels = ignored })
	h.wantFile(t, "logged again", 1, body)

	h.set.set(func(s *Settings) { s.AttachmentCopies = false })
	h.wantFile(t, "switched off", 1, body) // what is there stays until it runs out
	*h.clock = time.Now().Add(h.set.Current().LogTTL + time.Hour)
	h.wantFile(t, "past the retention, before the purge", 1, nil)
}

// TestFileOfAnotherEntry: a logged message's entry doesn't open a file it doesn't list, though the
// file is its message's (an unlogged edit took it away before).
func TestFileOfAnotherEntry(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.open(t)
	h.create(withFiles(message(1, chanA, "a"), h.file(1, pngBytes(1))))
	h.drain(t)
	if _, err := h.db.Exec(t.Context(), `UPDATE message_cache SET attachments = '[]'`); err != nil {
		t.Fatal(err)
	}
	h.deleteMessage(chanA, 1)
	h.wantFile(t, "not listed", 1, nil)
}

// TestFileHeaders: only what the bytes show to be an image or a video opens in the page; the name a
// member gave the file changes nothing but the download's name.
func TestFileHeaders(t *testing.T) {
	t.Parallel()
	const inline, download = "inline", "attachment"
	mp4 := append([]byte{0, 0, 0, 24}, "ftypmp42\x00\x00\x00\x00mp42isom"...)
	for i, tt := range []struct {
		name, body, contentType, disposition string
		kind                                 FileKind
	}{
		{"a.png", string(pngBytes(1)), "image/png", inline + `; filename=a.png`, FileImage},
		{"a.html", string(pngBytes(1)), "image/png", inline + `; filename=a.html`, FileImage},
		{"a.jpg", "\xff\xd8\xff\xe0", "image/jpeg", inline + `; filename=a.jpg`, FileImage},
		{"a.gif", "GIF89a", "image/gif", inline + `; filename=a.gif`, FileImage},
		{"a.webp", "RIFF\x00\x00\x00\x00WEBPVP", "image/webp", inline + `; filename=a.webp`, FileImage},
		{"a.mp4", string(mp4), "video/mp4", inline + `; filename=a.mp4`, FileVideo},
		{"a.webm", "\x1aE\xdf\xa3", "video/webm", inline + `; filename=a.webm`, FileVideo},
		{"cat.png", "<html><script>alert(1)</script>", "application/octet-stream", download + `; filename=cat.png`, FileOther},
		{"a.svg", `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`, "application/octet-stream", download + `; filename=a.svg`, FileOther},
		{"a.pdf", "%PDF-1.7", "application/octet-stream", download + `; filename=a.pdf`, FileOther},
		{"a.ogg", "OggS\x00", "application/octet-stream", download + `; filename=a.ogg`, FileOther},
		{"a.bmp", "BM", "application/octet-stream", download + `; filename=a.bmp`, FileOther},
		{"empty", "", "application/octet-stream", download + `; filename=empty`, FileOther},
		{"../../e \"q\"\r\nX: 1.txt", "text", "application/octet-stream", download + `; filename=".._.._e \"q\"X: 1.txt"`, FileOther},
		{"猫.txt", "text", "application/octet-stream", download + `; filename*=utf-8''%E7%8C%AB.txt`, FileOther},
		{"a\u202egnp.exe", "MZ", "application/octet-stream", download + `; filename=agnp.exe`, FileOther},
		{"..", "text", "application/octet-stream", download + `; filename=file`, FileOther},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newCopyHarness(t)
			h.open(t)
			f := h.file(i+1, []byte(tt.body))
			f.Filename = tt.name
			h.create(withFiles(message(1, chanA, "a"), f))
			h.drain(t)
			h.deleteMessage(chanA, 1)
			w := h.request(t, http.MethodGet, fmt.Sprintf("/files/%d", i+1))
			for name, want := range map[string]string{
				"Content-Type": tt.contentType, "Content-Disposition": tt.disposition, "X-Content-Type-Options": "nosniff",
				"Content-Security-Policy": "default-src 'none'; sandbox", "Cross-Origin-Resource-Policy": "same-origin",
				"Cache-Control": "no-store", "Accept-Ranges": "bytes",
			} {
				if got := w.Header().Get(name); got != want {
					t.Errorf("%s: %q, want %q", name, got, want)
				}
			}
			if w.Code != http.StatusOK || w.Body.String() != tt.body {
				t.Errorf("%d, %q", w.Code, w.Body)
			}
			if got := kindOf(w.Header().Get("Content-Type")); got != tt.kind {
				t.Errorf("kind %q, want %q", got, tt.kind)
			}
			if len(tt.body) < 2 {
				return
			}
			w = h.request(t, http.MethodGet, fmt.Sprintf("/files/%d", i+1), "Range", "bytes=1-1")
			if w.Code != http.StatusPartialContent || w.Body.String() != tt.body[1:2] {
				t.Errorf("range: %d, %q", w.Code, w.Body)
			}
		})
	}
}

// TestRemoveFile: the file goes wherever it was posted, is refused from then on, and stays marked.
func TestRemoveFile(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.open(t)
	bad, other := pngBytes(1), pngBytes(2)
	h.create(withFiles(message(1, chanA, "a"), h.file(1, bad), h.file(3, other)))
	h.create(withFiles(message(2, chanA, "b"), h.file(2, bad)))
	h.drain(t)
	remove := func(n int) *httptest.ResponseRecorder {
		return h.request(t, http.MethodPost, fmt.Sprintf("/files/%d/remove", n))
	}
	if w := remove(1); w.Code != http.StatusNotFound {
		t.Errorf("remove a live message's file: %d", w.Code)
	}
	h.deleteMessage(chanA, 1)
	for step, copies := range []int{2, 0} { // again: nothing left to do, and no failure
		w := remove(1)
		if want := fmt.Sprintf(`{"copies":%d}`, copies); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != want {
			t.Errorf("remove %d: %d %s, want %s", step, w.Code, w.Body, want)
		}
	}
	h.wantStates(t, "removed", map[int]string{1: "removed", 2: "removed", 3: "stored"})
	h.wantFiles(t, "removed", other)
	h.wantFile(t, "removed", 1, nil)
	h.wantFile(t, "another file of the message", 3, other)

	h.create(withFiles(message(4, chanA, "again"), h.file(4, bad)))
	h.drain(t)
	h.deleteMessage(chanA, 4)
	h.wantFiles(t, "posted again", other)
	h.wantFile(t, "posted again", 4, nil)
	want := map[int]string{1: "removed", 3: "stored /api/m/modlog/files/3", 4: "removed"}
	if got := h.listed(t); !maps.Equal(got, want) {
		t.Errorf("list %v, want %v", got, want)
	}
	var by int64
	if err := h.db.QueryRow(t.Context(), `SELECT removed_by FROM attachment_removed`).Scan(&by); err != nil || by != int64(moderatorID) {
		t.Errorf("removed by %d, %v", by, err)
	}
}

// TestRemoveHalfDone: a removal whose answer or whose file delete failed is finished by the next purge,
// though the page offers no second try.
func TestRemoveHalfDone(t *testing.T) {
	t.Parallel()
	for name, broken := range map[string]func(t *testing.T, h *copyHarness) (mend func()){
		"answer lost": func(_ *testing.T, h *copyHarness) func() {
			h.c.opened.db = &failOnce{DBTX: h.db, text: "name: RemoveAttachment ", ran: true}
			return func() {}
		},
		"file stuck": func(t *testing.T, h *copyHarness) func() {
			t.Helper()
			if os.Getuid() == 0 {
				t.Skip("root may write anything")
			}
			dir := filepath.Join(h.dir, hashOf(pngBytes(1)).finalName()[:2])
			mode := func(m os.FileMode) {
				if err := os.Chmod(dir, m); err != nil {
					t.Error(err)
				}
			}
			mode(0o500)
			t.Cleanup(func() { mode(0o700) })
			return func() { mode(0o700) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newCopyHarness(t)
			h.open(t)
			h.create(withFiles(message(1, chanA, "a"), h.file(1, pngBytes(1))))
			h.drain(t)
			h.deleteMessage(chanA, 1)
			mend := broken(t, h)
			if _, err := h.c.opened.remove(t.Context(), hashOf(pngBytes(1)), guildID, moderatorID); err == nil {
				t.Error("no error")
			}
			h.wantStates(t, "half done", map[int]string{1: "removed"})
			mend()
			h.purge(t)
			h.wantStates(t, "after the purge", map[int]string{1: "removed"})
			h.wantFiles(t, "after the purge")
		})
	}
}

// TestListWithoutStore: with no directory a stored copy isn't offered, and a removed file still
// shows as removed.
func TestListWithoutStore(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.open(t)
	h.create(withFiles(message(1, chanA, "a"), h.file(1, pngBytes(1)), h.file(2, pngBytes(2))))
	h.drain(t)
	h.deleteMessage(chanA, 1)
	h.request(t, http.MethodPost, "/files/2/remove")
	h.c.store = nil
	if got, want := h.listed(t), map[int]string{1: "none", 2: "removed"}; !maps.Equal(got, want) {
		t.Errorf("list %v, want %v", got, want)
	}
	h.wantFile(t, "no store", 1, nil)
}

// TestPostLinksCopies: the mod log's post of a delete, or of a file taken off, says so when a file of the
// message is copied and an entry shows it, with a link to its page and no file of its own.
func TestPostLinksCopies(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.open(t)
	h.create(withFiles(message(1, chanA, "copied"), h.file(1, pngBytes(1))))
	h.create(withFiles(message(3, chanA, "same"), h.file(3, pngBytes(3)), h.file(4, pngBytes(4))))
	h.create(withFiles(message(4, chanA, "uncached channel"), h.file(5, pngBytes(5)), h.file(6, pngBytes(6))))
	h.drain(t)
	h.create(withFiles(message(2, chanA, "not copied"), h.file(2, pngBytes(2))))
	h.deleteMessage(chanA, 1)
	h.deleteMessage(chanA, 2)
	h.edit(message(3, chanA, ""), "same, another text", h.file(3, pngBytes(3)), h.file(4, pngBytes(4)))
	h.edit(message(3, chanA, ""), "same, another text", h.file(4, pngBytes(4)))
	h.client.Caches.RemoveChannel(chanA)
	// No entry shows these: the channel's rules can't be read.
	h.edit(message(4, chanA, ""), "uncached channel", h.file(5, pngBytes(5)))
	h.deleteMessage(chanA, 4)
	posts := h.rest.Created()
	if len(posts) != 6 {
		t.Fatalf("%d posts", len(posts))
	}
	got := map[string]string{}
	for i, p := range posts {
		for _, f := range p.Message.Embeds[0].Fields {
			if f.Name == "Copies" {
				got[fmt.Sprint(i)] = f.Value
			}
		}
		if len(p.Files) != 0 {
			t.Error("a post carries a file")
		}
	}
	want := map[string]string{
		"0": fmt.Sprintf("[Open](https://bot.example/m/modlog/messages?message=%d)", messageID(1)),
		"3": fmt.Sprintf("[Open](https://bot.example/m/modlog/messages?message=%d)", messageID(3)),
	}
	if !maps.Equal(got, want) {
		t.Errorf("copies %v, want %v", got, want)
	}
}
