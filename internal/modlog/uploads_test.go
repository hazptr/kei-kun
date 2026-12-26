package modlog

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/modes"
)

// addFiles adds the files to every post waiting for some.
func (h *copyHarness) addFiles(tb testing.TB) {
	tb.Helper()
	for {
		select {
		case u := <-h.c.uploads:
			if err := h.c.addFiles(tb.Context(), u); err != nil {
				tb.Logf("add files: %v", err)
			}
		default:
			return
		}
	}
}

// posted is the one log post as it stands: its files, and its embed's fields that list some.
func (h *copyHarness) posted(tb testing.TB) (files []discordtest.File, listed string) {
	tb.Helper()
	created := h.rest.Created()
	if len(created) != 1 || len(created[0].Files) != 0 {
		tb.Fatalf("%d posts, want one, sent without files", len(created))
	}
	embeds := created[0].Message.Embeds
	updated := h.rest.Updated()
	for i := range updated {
		u := &updated[i]
		if u.ChannelID != messagesLog || !u.HasDeadline {
			tb.Errorf("edit in %d, deadline %v", u.ChannelID, u.HasDeadline)
		}
		files, embeds = append(files, u.Files...), *u.Update.Embeds
		if u.Update.Attachments == nil || len(*u.Update.Attachments) != len(u.Files) {
			tb.Errorf("attachments %+v, want an entry for each of %d files", u.Update.Attachments, len(u.Files))
			continue
		}
		for i, a := range *u.Update.Attachments {
			if c, ok := a.(discord.AttachmentCreate); !ok || c.ID != i {
				tb.Errorf("attachment %d: %+v", i, a)
			}
		}
	}
	for _, f := range embeds[0].Fields {
		if f.Name == "Attachments" || f.Name == "Files removed" {
			listed += f.Value
		}
	}
	return files, listed
}

// wantPosted checks the post: files n of the message as uploads, with f<n>.png's bodies, and only the others listed.
func (h *copyHarness) wantPosted(tb testing.TB, uploaded, listed []int) {
	tb.Helper()
	files, lines := h.posted(tb)
	want := make([]discordtest.File, 0, len(uploaded))
	for _, n := range uploaded {
		want = append(want, discordtest.File{Name: fmt.Sprintf("f%d.png", n), Content: string(h.cdn.bodies[fmt.Sprintf(cdnURL, n)])})
	}
	if !slices.Equal(files, want) {
		tb.Errorf("%d files uploaded, want %v", len(files), uploaded)
	}
	if n := strings.Count(lines, "\n"); n != len(listed) {
		tb.Errorf("%d files listed, want %v: %q", n, listed, lines)
	}
	for _, n := range listed {
		if !strings.Contains(lines, fmt.Sprintf(cdnURL, n)) {
			tb.Errorf("file %d isn't listed: %q", n, lines)
		}
	}
}

// TestPostFiles: the post of a deleted message gets the copies as files, and lists the others as before.
func TestPostFiles(t *testing.T) {
	t.Parallel()
	const mb = 1 << 20
	sized := func(n, size int) []byte { return append(pngBytes(byte(n)), make([]byte, size)...) }
	refused := &rest.Error{Code: rest.JSONErrorCodeRequestEntityTooLarge, Response: &http.Response{StatusCode: http.StatusRequestEntityTooLarge}}
	for _, tt := range []struct {
		name             string
		sizes            []int                          // of files 1, 2, ... of the message
		before           func(*copyHarness)             // before the message
		copied           func(*testing.T, *copyHarness) // after its files are copied
		deleted          func(*testing.T, *copyHarness) // after its delete is posted
		uploaded, listed []int
	}{
		{name: "copied", sizes: []int{0, 3 * mb}, uploaded: []int{1, 2}},
		{
			name: "one gone, one over the size copied", sizes: []int{0, 0, 9 * mb},
			before:   func(h *copyHarness) { h.cdn.errs[fmt.Sprintf(cdnURL, 1)] = fmt.Errorf("no route") },
			uploaded: []int{2}, listed: []int{1, 3},
		},
		{
			name: "more than a request holds", sizes: []int{9 * mb, 9 * mb, 9 * mb, mb},
			before:   func(h *copyHarness) { h.set.Change(func(s *Settings) { s.AttachmentMaxSize = 25 }) },
			uploaded: []int{1, 2, 4}, listed: []int{3},
		},
		{
			name: "one over Discord's size", sizes: []int{21 * mb, 0},
			before:   func(h *copyHarness) { h.set.Change(func(s *Settings) { s.AttachmentMaxSize = 25 }) },
			uploaded: []int{2}, listed: []int{1},
		},
		{name: "more than a message holds", sizes: make([]int, 11), uploaded: []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, listed: []int{11}},
		{
			name: "refused by Discord", sizes: []int{0},
			before: func(h *copyHarness) { h.rest.Fail(discordtest.MethodUpdateMessage, refused) }, listed: []int{1},
		},
		{
			name: "removed by staff before the upload", sizes: []int{0, 0},
			deleted: func(t *testing.T, h *copyHarness) {
				t.Helper()
				if w := h.request(t, http.MethodPost, "/files/1/remove"); w.Code != http.StatusOK {
					t.Errorf("remove: %d", w.Code)
				}
			},
			uploaded: []int{2}, listed: []int{1},
		},
		{
			name: "copies turned off", sizes: []int{0},
			copied: func(_ *testing.T, h *copyHarness) { h.set.Change(func(s *Settings) { s.AttachmentCopies = false }) },
			listed: []int{1},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newCopyHarness(t)
			if tt.before != nil {
				tt.before(h)
			}
			atts := make([]discord.Attachment, 0, len(tt.sizes))
			for i, size := range tt.sizes {
				atts = append(atts, h.file(i+1, sized(i+1, size)))
			}
			h.create(withFiles(message(1, chanA, "a"), atts...))
			h.drain(t)
			if tt.copied != nil {
				tt.copied(t, h)
			}
			h.deleteMessage(chanA, 1)
			if tt.deleted != nil {
				tt.deleted(t, h)
			}
			h.addFiles(t)
			h.wantPosted(t, tt.uploaded, tt.listed)
		})
	}
}

// TestPostFilesTakenOff: the post of an edit gets the files it took off, not those still there.
func TestPostFilesTakenOff(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.create(withFiles(message(1, chanA, "a"), h.file(1, pngBytes(1)), h.file(2, pngBytes(2))))
	h.drain(t)
	h.edit(message(1, chanA, ""), "a", h.file(2, pngBytes(2)))
	h.addFiles(t)
	files, listed := h.posted(t)
	if len(files) != 1 || files[0].Name != "f1.png" {
		t.Errorf("uploaded %+v, want f1.png", files)
	}
	if want := fmt.Sprintf("f1.png (%d B)\n", len(pngBytes(1))); listed != want {
		t.Errorf("files removed %q, want %q", listed, want)
	}
}

// TestPostFilesSpoiler: a file marked as a spoiler is uploaded as one, whatever its name, and no other is.
func TestPostFilesSpoiler(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	hidden := h.file(2, pngBytes(2))
	hidden.Flags = discord.AttachmentFlagIsSpoiler
	h.create(withFiles(message(1, chanA, "a"), h.file(1, pngBytes(1)), hidden))
	h.drain(t)
	h.deleteMessage(chanA, 1)
	h.addFiles(t)
	h.wantPosted(t, []int{1, 2}, nil)
	up := h.rest.Updated()
	if len(up) != 1 {
		t.Fatalf("%d edits, want one", len(up))
	}
	body, err := up[0].Update.ToBody()
	if err != nil {
		t.Fatal(err)
	}
	b, ok := body.(*discord.MultipartBuffer)
	if want := `"attachments":[{"id":0},{"id":1,"is_spoiler":true}]`; !ok || !bytes.Contains(b.Buffer.Bytes(), []byte(want)) {
		t.Errorf("body lacks %s", want)
	}
}

// TestPostFilesEarly: a message deleted before its files are stored is posted at once; the files follow when
// they are stored, and those that never are stop being waited for a minute after the message was sent.
func TestPostFilesEarly(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name             string
		copied           bool
		uploaded, listed []int
		waits            int
	}{
		{name: "stored later", copied: true, uploaded: []int{1}, waits: 3},
		{name: "never stored", listed: []int{1}, waits: 58},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newCopyHarness(t)
			*h.clock = sentAt(3)
			h.create(withFiles(message(1, chanA, "a"), h.file(1, pngBytes(1))))
			h.deleteMessage(chanA, 1)
			h.wantPosted(t, nil, []int{1})
			waits := 0
			h.c.wait = func(_ context.Context, d time.Duration) error {
				*h.clock = h.clock.Add(d)
				waits++
				if waits == 3 && tt.copied {
					h.drain(t) //nolint:contextcheck // the test's context, as every step's
				}
				return nil
			}
			h.addFiles(t)
			h.wantPosted(t, tt.uploaded, tt.listed)
			if waits != tt.waits {
				t.Errorf("waited %d times, want %d", waits, tt.waits)
			}
		})
	}
}

// TestPostFilesShadow: in Shadow only a post in the mod log goes out, and gets its files.
func TestPostFilesShadow(t *testing.T) {
	t.Parallel()
	for ch, want := range map[string]int{"message log": 0, "mod log": 1} {
		t.Run(ch, func(t *testing.T) {
			t.Parallel()
			h := newCopyHarness(t)
			mod := modLog
			if want == 1 {
				mod = messagesLog
			}
			p := modes.NewShadowPoster(h.svc.posts, core.Fixed(core.Shared{Logs: core.LogChannels{Mod: mod}}), slog.New(slog.DiscardHandler))
			h.m.posts, h.c.posts = p, p
			h.create(withFiles(message(1, chanA, "a"), h.file(1, pngBytes(1))))
			h.drain(t)
			h.deleteMessage(chanA, 1)
			h.addFiles(t)
			if posts, edits := len(h.rest.Created()), len(h.rest.Updated()); posts != want || edits != want {
				t.Errorf("%d posts, %d uploads, want %d of each", posts, edits, want)
			}
		})
	}
}

// TestUploadQueueFull: with the queue full a post stays without its files; nothing waits.
func TestUploadQueueFull(t *testing.T) {
	t.Parallel()
	c := &copier{uploads: make(chan upload, 1), log: slog.New(slog.DiscardHandler)}
	c.enqueueUpload(t.Context(), upload{postID: 1})
	c.enqueueUpload(t.Context(), upload{postID: 2})
	if u := <-c.uploads; u.postID != 1 || len(c.uploads) != 0 {
		t.Errorf("queued %d, %d more", u.postID, len(c.uploads))
	}
}

// TestUploadName: a member's file name can't end the upload's header.
func TestUploadName(t *testing.T) {
	t.Parallel()
	mu := discord.MessageUpdate{Files: []*discord.File{discord.NewFile(uploadName("a\"; name=\"payload_json\"\r\nX: y.png"), "", strings.NewReader(""))}}
	body, err := mu.ToBody()
	if err != nil {
		t.Fatal(err)
	}
	b, ok := body.(*discord.MultipartBuffer)
	if want := `filename="a_; name=_payload_json_X: y.png"` + "\r\n"; !ok || !bytes.Contains(b.Buffer.Bytes(), []byte(want)) {
		t.Errorf("body %s", b.Buffer)
	}
}

// TestPostFilesOff: with uploads off the files are copied all the same, for the dashboard, and the post
// of the deleted message lists them and links the page, but gets none.
func TestPostFilesOff(t *testing.T) {
	t.Parallel()
	h := newCopyHarness(t)
	h.set.Change(func(s *Settings) { s.AttachmentUploads = false })
	h.create(withFiles(message(1, chanA, "a"), h.file(1, pngBytes(1))))
	h.drain(t)
	h.deleteMessage(chanA, 1)
	h.addFiles(t)
	h.wantPosted(t, nil, []int{1})
	var state string
	if err := h.db.QueryRow(t.Context(), `SELECT state FROM attachment_copies`).Scan(&state); err != nil || state != "stored" {
		t.Errorf("copy %q, %v, want it stored", state, err)
	}
}
