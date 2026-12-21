package emoji

import (
	"bytes"
	"encoding/json"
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

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discordtest"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// endpoint is the section's route method path.
func (e *env) endpoint(method, path string) webapi.Endpoint {
	e.t.Helper()
	s, err := webapi.Collect(e.m)
	if err != nil {
		e.t.Fatal(err)
	}
	i := slices.IndexFunc(s.Endpoints, func(ep webapi.Endpoint) bool { return ep.Path == path && ep.Method == method })
	if i < 0 {
		e.t.Fatalf("no endpoint %s %s", method, path)
	}
	return s.Endpoints[i]
}

// serve calls the route with body (JSON unless a reader) and contentType, as a viewer holding
// caps, and records the answer; a typed route's error is written as the dashboard would.
func (e *env) serve(method, path string, body any, contentType string, caps ...core.CapID) *httptest.ResponseRecorder {
	e.t.Helper()
	ep := e.endpoint(method, path)
	var rd io.Reader = http.NoBody
	switch b := body.(type) {
	case nil:
	case io.Reader:
		rd = b
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	r := httptest.NewRequestWithContext(e.t.Context(), method, "/api/m/emoji"+path, rd)
	r.Header.Set("Content-Type", contentType)
	slices.Sort(caps)
	r = r.WithContext(webapi.WithViewer(r.Context(), webapi.Viewer{UserID: actorID, Name: "someone", Caps: caps}))
	rec := httptest.NewRecorder()
	if err := ep.Serve(rec, r); err != nil {
		var we *webapi.Error
		if !errors.As(err, &we) {
			e.t.Fatalf("%s %s: %v", method, path, err)
		}
		webapi.WriteError(rec, i18ntest.Catalog(e.t).Printer(), we, "")
	}
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder, status int) T {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body)
	}
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func errorOf(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) webapi.ErrorBody {
	t.Helper()
	env := decode[webapi.Envelope](t, rec, status)
	if env.Error.Code != code {
		t.Errorf("code %q, want %q: %s", env.Error.Code, code, rec.Body)
	}
	return env.Error
}

// TestSectionRoutes: the list under dashboard.use; resolving and adding under emoji.add, the adds
// Raw with room for an add's worst case and the upload's body limit.
func TestSectionRoutes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	s, err := webapi.Collect(e.m)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]webapi.Endpoint{}
	for _, ep := range s.Endpoints {
		got[ep.Method+" "+ep.Path] = ep
	}
	if s.Cap != webapi.CapUse || len(got) != 4 {
		t.Fatalf("section %+v", s)
	}
	for route, want := range map[string]core.CapID{
		"GET /emoji": webapi.CapUse, "POST /emoji/resolve": CapAdd, "POST /emoji": CapAdd, "POST /emoji/upload": CapAdd,
	} {
		if got[route].Cap != want {
			t.Errorf("%s: %s, want %s", route, got[route].Cap, want)
		}
	}
	if ep := got["POST /emoji"]; ep.Kind != webapi.KindChange || ep.Timeout < addWorst || ep.Multipart {
		t.Errorf("add route %+v", ep)
	}
	if ep := got["POST /emoji/upload"]; ep.BodyLimit != MaxUploadBody || ep.Timeout < addWorst || !ep.Multipart {
		t.Errorf("upload route %+v", ep)
	}
	if got["POST /emoji/resolve"].Kind != webapi.KindQuery {
		t.Error("resolve is audited")
	}
}

// TestGetEmoji: the server's emoji by name with the slots, the backoff and the viewer's say.
func TestGetEmoji(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.rest.SetEmojis(discordtest.GuildID, append(emojis("s", 3, false, 5000),
		discord.Emoji{ID: emojiA, Name: "Animated", Animated: true, Available: true},
		discord.Emoji{ID: emojiB, Name: "twitch", Managed: true, Available: true}))
	list := decode[List](t, e.serve(http.MethodGet, PathEmoji, nil, ""), http.StatusOK)
	if len(list.Emoji) != 5 || list.Emoji[0].Name != "Animated" || list.Emoji[1].CreatorID != otherBot {
		t.Errorf("emoji %+v", list.Emoji)
	}
	if list.Static != (SlotCount{Used: 3, Max: 50}) || list.Animated != (SlotCount{Used: 1, Max: 50}) || list.CanAdd || list.PausedUntil != "" {
		t.Errorf("list %+v", list)
	}
	// A minute's cache: no second list.
	list = decode[List](t, e.serve(http.MethodGet, PathEmoji, nil, "", CapAdd), http.StatusOK)
	if !list.CanAdd || len(e.methods()) != 1 {
		t.Errorf("can add %v, calls %v", list.CanAdd, e.methods())
	}
	// Discord failing with no cache: 503; with the old cache, the old list.
	down := newEnv(t)
	down.rest.Fail(discordtest.MethodGetEmojis, discordError(http.StatusInternalServerError, 0))
	errorOf(t, down.serve(http.MethodGet, PathEmoji, nil, ""), http.StatusServiceUnavailable, webapi.CodeDiscordUnavailable)
	// A 429 pauses: 503 paused (not the viewer's own rate_limited), then nothing is asked of
	// Discord while the pause runs; an old cache is served as it is.
	limited := newEnv(t)
	limited.rest.Fail(discordtest.MethodGetEmojis, tooMany("5", ""))
	body := errorOf(t, limited.serve(http.MethodGet, PathEmoji, nil, ""), http.StatusServiceUnavailable, CodePaused)
	if d, ok := body.Data.(map[string]any); !ok || d["pausedUntil"] == nil {
		t.Errorf("paused data %s", body.Data)
	}
	errorOf(t, limited.serve(http.MethodGet, PathEmoji, nil, ""), http.StatusServiceUnavailable, CodePaused)
	if n := len(limited.methods()); n != 1 {
		t.Errorf("%d list calls while paused, want the first only", n)
	}
	limited.m.mu.Lock()
	limited.m.slots = slotCache{list: emojis("old", 2, false, 7000), at: time.Now().Add(-time.Hour)}
	limited.m.mu.Unlock()
	list = decode[List](t, limited.serve(http.MethodGet, PathEmoji, nil, ""), http.StatusOK)
	if len(list.Emoji) != 2 || list.PausedUntil == "" || len(limited.methods()) != 1 {
		t.Errorf("stale list %+v, calls %v", list, limited.methods())
	}
}

// TestResolve: pasted text resolved to candidates with their refs and previews; the parser's
// refusals are 409 refused; nothing is downloaded.
func TestResolve(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	res := decode[Resolved](t, e.serve(http.MethodPost, PathResolve, ResolveText{Text: fmt.Sprintf("<a:party:%d>", emojiA)}, "application/json", CapAdd), http.StatusOK)
	want := ResolvedEmoji{
		Ref: fmt.Sprintf("a:%d:party", emojiA), ID: emojiA, Animated: true, Name: "party",
		Preview: fmt.Sprintf("https://cdn.discordapp.com/emojis/%d.webp?size=64&animated=true", emojiA),
	}
	if len(res.Candidates) != 1 || res.Candidates[0] != want {
		t.Errorf("resolved %+v", res)
	}
	body := errorOf(t, e.serve(http.MethodPost, PathResolve, ResolveText{Text: "hello"}, "application/json", CapAdd), http.StatusConflict, CodeRefused)
	if body.Message != unrec("hello").English() {
		t.Errorf("message %q", body.Message)
	}
	errorOf(t, e.serve(http.MethodPost, PathResolve, ResolveText{Text: strings.Repeat("x", MaxText+1)}, "application/json", CapAdd), http.StatusConflict, CodeRefused)
	errorOf(t, e.serve(http.MethodPost, PathResolve, map[string]any{"text": "x", "extra": 1}, "application/json", CapAdd), http.StatusBadRequest, webapi.CodeBadRequest)
	if len(e.http.urls()) != 0 || len(e.methods()) != 0 {
		t.Errorf("downloads %v calls %v", e.http.urls(), e.methods())
	}
}

// TestPostEmoji: an add by ref, re-read as untrusted; the refusals' status codes.
func TestPostEmoji(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.http.serve(rendition(emojiA, true, 128), served{body: gifImage(500)})
	added := decode[Added](t, e.serve(http.MethodPost, PathEmoji, AddEmoji{Source: SourceDiscord, Ref: fmt.Sprintf("a:%d:party", emojiA), Name: " dance "}, "application/json", CapAdd), http.StatusCreated)
	if added.Emoji.Name != "dance" || !added.Emoji.Animated {
		t.Errorf("added %+v", added)
	}
	if c := e.rest.Calls()[1]; !strings.Contains(c.Reason, "via dashboard") {
		t.Errorf("reason %q", c.Reason)
	}
	if p := e.posts.all(); len(p) != 1 || !strings.HasSuffix(p[0].post.Content, "(Dashboard)") {
		t.Errorf("posts %+v", p)
	}
	body := errorOf(t, e.serve(http.MethodPost, PathEmoji, AddEmoji{Source: SourceDiscord, Ref: fmt.Sprintf("a:%d:party", emojiA), Name: "DANCE"}, "application/json", CapAdd), http.StatusConflict, CodeRefused)
	if !strings.HasPrefix(body.Message, "Name in use: ") {
		t.Errorf("taken %q", body.Message)
	}
	for _, bad := range []AddEmoji{
		{Source: "7tv", Ref: "a:1:x"}, {Source: SourceDiscord, Ref: "https://evil.test/x.png"}, {Source: SourceDiscord, Ref: "x:1:y"},
	} {
		errorOf(t, e.serve(http.MethodPost, PathEmoji, bad, "application/json", CapAdd), http.StatusBadRequest, webapi.CodeBadRequest)
	}
	// Rate limited: 409 refused with the backoff's end.
	e.rest.Fail(discordtest.MethodCreateEmoji, tooMany("20", ""))
	e.http.serve(rendition(emojiB, false, 128), served{body: pngImage(100)})
	body = errorOf(t, e.serve(http.MethodPost, PathEmoji, AddEmoji{Source: SourceDiscord, Ref: fmt.Sprintf("s:%d:blob", emojiB)}, "application/json", CapAdd), http.StatusConflict, CodeRefused)
	data, _ := json.Marshal(body.Data)
	if body.Message != msgRateLimited().English() || !strings.Contains(string(data), "pausedUntil") {
		t.Errorf("rate limited %+v", body)
	}
	// Busy: every admission slot held.
	busy := newEnv(t)
	if !busy.m.admit.TryAcquire(admissions) {
		t.Fatal("admit")
	}
	errorOf(t, busy.serve(http.MethodPost, PathEmoji, AddEmoji{Source: SourceDiscord, Ref: fmt.Sprintf("s:%d:blob", emojiB)}, "application/json", CapAdd), http.StatusServiceUnavailable, CodeBusy)
	// Discord down: 503.
	down := newEnv(t)
	down.rest.Fail(discordtest.MethodGetEmojis, discordError(http.StatusBadGateway, 0))
	down.http.serve(rendition(emojiB, false, 128), served{body: pngImage(100)})
	errorOf(t, down.serve(http.MethodPost, PathEmoji, AddEmoji{Source: SourceDiscord, Ref: fmt.Sprintf("s:%d:blob", emojiB)}, "application/json", CapAdd), http.StatusServiceUnavailable, webapi.CodeDiscordUnavailable)
}

// form is a multipart body of parts (name, filename or "", content).
func form(t *testing.T, parts ...[3]string) (io.Reader, string) {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for _, p := range parts {
		var (
			pw  io.Writer
			err error
		)
		if p[1] != "" {
			pw, err = w.CreateFormFile(p[0], p[1])
		} else {
			pw, err = w.CreateFormField(p[0])
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pw.Write([]byte(p[2])); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &b, w.FormDataContentType()
}

// TestPostUpload: the form's file under its name, never downloaded; over 256 KiB refused before
// any Discord call; a malformed form 400.
func TestPostUpload(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	body, ct := form(t, [3]string{"name", "", "kitty"}, [3]string{"file", "kitty.webp", string(webpImage(true, 2000))})
	added := decode[Added](t, e.serve(http.MethodPost, PathUpload, body, ct, CapAdd), http.StatusCreated)
	if added.Emoji.Name != "kitty" {
		t.Errorf("added %+v", added)
	}
	if c := e.rest.Calls()[1]; !strings.HasSuffix(c.Reason, "upload kitty.webp") || !strings.HasPrefix(e.rest.EmojiCreates()[0].Image.String(), "data:image/webp;") {
		t.Errorf("create %q", c.Reason)
	}
	calls := len(e.methods())
	body, ct = form(t, [3]string{"name", "", "huge"}, [3]string{"file", "huge.png", string(pngImage(maxImage + 1))})
	if msg := errorOf(t, e.serve(http.MethodPost, PathUpload, body, ct, CapAdd), http.StatusConflict, CodeRefused); msg.Message != msgTooLarge().English() {
		t.Errorf("huge %q", msg.Message)
	}
	if len(e.methods()) != calls {
		t.Errorf("calls %v", e.methods())
	}
	body, ct = form(t, [3]string{"name", "", "page"}, [3]string{"file", "page.png", "<html>"})
	if msg := errorOf(t, e.serve(http.MethodPost, PathUpload, body, ct, CapAdd), http.StatusConflict, CodeRefused); msg.Message != msgNotImage().English() {
		t.Errorf("html %q", msg.Message)
	}
	for _, bad := range [][][3]string{
		{{"name", "", "nofile"}},
		{{"file", "a.png", string(pngImage(10))}, {"file", "b.png", string(pngImage(10))}},
		{{"name", "", "x"}, {"other", "", "y"}, {"file", "a.png", string(pngImage(10))}},
		{{"name", "", strings.Repeat("n", maxNamePart+1)}, {"file", "a.png", string(pngImage(10))}},
	} {
		parts, partsType := form(t, bad...)
		errorOf(t, e.serve(http.MethodPost, PathUpload, parts, partsType, CapAdd), http.StatusBadRequest, webapi.CodeBadRequest)
	}
	errorOf(t, e.serve(http.MethodPost, PathUpload, strings.NewReader("{}"), "application/json", CapAdd), http.StatusBadRequest, webapi.CodeBadRequest)
	big := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/m/emoji/upload", nil)
	body, ct = form(t, [3]string{"name", "", "x"}, [3]string{"file", "a.png", string(pngImage(MaxUploadBody))})
	r.Body = http.MaxBytesReader(big, io.NopCloser(body), MaxUploadBody)
	r.Header.Set("Content-Type", ct)
	e.endpoint(http.MethodPost, PathUpload).Serve(big, r) //nolint:errcheck // Raw: writes its own answer
	errorOf(t, big, http.StatusRequestEntityTooLarge, webapi.CodeTooLarge)
	if len(e.http.urls()) != 0 {
		t.Errorf("downloads %v", e.http.urls())
	}
}

// TestSectionPseudo: the section's refusals in en-XA come from the catalog.
func TestSectionPseudo(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOpts{printer: i18ntest.Pseudo(t)})
	rec := e.endpointWithLocale(http.MethodPost, PathResolve, ResolveText{Text: "hello"})
	var env webapi.Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	body, ct := form(t, [3]string{"name", "", "x"}, [3]string{"file", "a.png", "<html>"})
	up := e.serveRaw(http.MethodPost, PathUpload, body, ct)
	var upEnv webapi.Envelope
	if err := json.Unmarshal(up.Body.Bytes(), &upEnv); err != nil {
		t.Fatal(err)
	}
	i18ntest.NoEnglish(t, upEnv.Error.Message, env.Error.Message)
	if env.Error.Code != CodeRefused {
		t.Errorf("resolve %+v", env)
	}
}

// endpointWithLocale calls a typed route and writes its error in the module's locale.
func (e *env) endpointWithLocale(method, path string, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		e.t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(e.t.Context(), method, "/api/m/emoji"+path, bytes.NewReader(raw))
	r = r.WithContext(webapi.WithViewer(r.Context(), webapi.Viewer{UserID: actorID, Caps: []core.CapID{CapAdd}}))
	rec := httptest.NewRecorder()
	if err := e.endpoint(method, path).Serve(rec, r); err != nil {
		var we *webapi.Error
		if !errors.As(err, &we) {
			e.t.Fatal(err)
		}
		webapi.WriteError(rec, e.m.locales.ForRequest(r), we, "")
	}
	return rec
}

// serveRaw calls a Raw route as a viewer holding emoji.add.
func (e *env) serveRaw(method, path string, body io.Reader, contentType string) *httptest.ResponseRecorder {
	e.t.Helper()
	r := httptest.NewRequestWithContext(e.t.Context(), method, "/api/m/emoji"+path, body)
	r.Header.Set("Content-Type", contentType)
	r = r.WithContext(webapi.WithViewer(r.Context(), webapi.Viewer{UserID: actorID, Caps: []core.CapID{CapAdd}}))
	rec := httptest.NewRecorder()
	if err := e.endpoint(method, path).Serve(rec, r); err != nil {
		e.t.Fatal(err)
	}
	return rec
}
