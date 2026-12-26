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
	"strconv"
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

// get serves a GET of target (a section path with its query) through a mux of the section's
// GET routes, so path values resolve, as a viewer holding caps.
func (e *env) get(target string, caps ...core.CapID) *httptest.ResponseRecorder {
	e.t.Helper()
	s, err := webapi.Collect(e.m)
	if err != nil {
		e.t.Fatal(err)
	}
	mux := http.NewServeMux()
	for _, ep := range s.Endpoints {
		if ep.Method != http.MethodGet {
			continue
		}
		mux.HandleFunc("GET "+ep.Path, func(w http.ResponseWriter, r *http.Request) {
			if err := ep.Serve(w, r); err != nil {
				var we *webapi.Error
				if !errors.As(err, &we) {
					e.t.Errorf("GET %s: %v", target, err)
					return
				}
				webapi.WriteError(w, i18ntest.Catalog(e.t).Printer(), we, "")
			}
		})
	}
	r := httptest.NewRequestWithContext(e.t.Context(), http.MethodGet, target, http.NoBody)
	slices.Sort(caps)
	r = r.WithContext(webapi.WithViewer(r.Context(), webapi.Viewer{UserID: actorID, Name: "someone", Caps: caps}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, r)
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
	if s.Cap != webapi.CapUse || len(got) != 16 {
		t.Fatalf("section %+v", s)
	}
	for route, want := range map[string]core.CapID{
		"GET /emoji": webapi.CapUse, "POST /emoji/resolve": CapAdd, "POST /emoji": CapAdd, "POST /emoji/upload": CapAdd,
		"GET /emoji/search": CapAdd, "GET /emoji/preview/{source}/{id}": CapAdd,
		"PATCH /emoji/{id}": CapManage, "POST /emoji/delete": CapManage, "GET /emoji/roles": CapManage,
		"GET /suggestions": CapAdd, "DELETE /suggestions/{id}": CapAdd, "GET /suggestions/{id}/image/{hash}": CapAdd,
		"POST /suggestions/decline": CapAdd, "POST /suggestions/{id}/add": CapAdd, "POST /votes": CapAdd, "POST /votes/{id}/stop": CapAdd,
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
	for _, route := range []string{"PATCH /emoji/{id}", "POST /emoji/delete", "POST /suggestions/{id}/add", "POST /votes", "POST /votes/{id}/stop"} {
		if ep := got[route]; ep.Kind != webapi.KindChange || ep.Timeout != addRouteTimeout || ep.Multipart {
			t.Errorf("%s %+v", route, ep)
		}
	}
	if got["POST /emoji/resolve"].Kind != webapi.KindQuery {
		t.Error("resolve is audited")
	}
	if ep := got["GET /emoji/preview/{source}/{id}"]; !ep.Files || ep.Kind != webapi.KindRead {
		t.Errorf("preview route %+v", ep)
	}
	if ep := got["GET /suggestions/{id}/image/{hash}"]; !ep.Files || ep.Kind != webapi.KindRead {
		t.Errorf("image route %+v", ep)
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
	down.rest.Fail(discordtest.MethodGetEmojis, discordtest.RESTError(http.StatusInternalServerError, 0))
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
		Source: SourceDiscord, Ref: fmt.Sprintf("a:%d:party", emojiA), ID: emojiA.String(), Animated: true, Name: "party",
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
	down.rest.Fail(discordtest.MethodGetEmojis, discordtest.RESTError(http.StatusBadGateway, 0))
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
	we, _ := errors.AsType[*webapi.Error](e.endpoint(http.MethodPost, PathUpload).Serve(big, r))
	if we == nil || we.Status != http.StatusRequestEntityTooLarge || we.Code != webapi.CodeTooLarge {
		t.Errorf("past the body limit: %v", we)
	}
	if len(e.http.urls()) != 0 {
		t.Errorf("downloads %v", e.http.urls())
	}
}

// TestSectionPseudo: the section's refusals in en-XA come from the catalog.
func TestSectionPseudo(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOpts{printer: i18ntest.Pseudo(t)})
	rec := e.endpointWithLocale(http.MethodPost, PathResolve, strings.NewReader(`{"text":"hello"}`), "application/json")
	var env webapi.Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	body, ct := form(t, [3]string{"name", "", "x"}, [3]string{"file", "a.png", "<html>"})
	up := e.endpointWithLocale(http.MethodPost, PathUpload, body, ct)
	var upEnv webapi.Envelope
	if err := json.Unmarshal(up.Body.Bytes(), &upEnv); err != nil {
		t.Fatal(err)
	}
	i18ntest.NoEnglish(t, upEnv.Error.Message, env.Error.Message)
	if env.Error.Code != CodeRefused {
		t.Errorf("resolve %+v", env)
	}
}

// endpointWithLocale calls a route and writes its error in the module's locale.
func (e *env) endpointWithLocale(method, path string, body io.Reader, contentType string) *httptest.ResponseRecorder {
	e.t.Helper()
	r := httptest.NewRequestWithContext(e.t.Context(), method, "/api/m/emoji"+path, body)
	r.Header.Set("Content-Type", contentType)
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

// TestSearchRoute: a page of 7TV results with their previews and the rendition an add would
// take; the cache answers the same page again; 409 source_off while 7TV is off; 503
// source_busy while the budget's reserve holds; 503 source_unavailable while 7TV fails; bad
// pages and queries refused.
func TestSearchRoute(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := e.with7TV()
	res := decode[SearchResults](t, e.get(PathSearch+"?q=cat&page=2", CapAdd), http.StatusOK)
	if res.Page != 2 || res.Pages != 100 || len(res.Items) != 3 {
		t.Fatalf("results %+v", res)
	}
	want := SearchItem{ID: catID, Name: "Cat", Animated: true, Px: 96, Bytes: 195257, Fits: true, Preview: "/api/m/emoji/emoji/preview/7tv/" + catID}
	if res.Items[0] != want {
		t.Errorf("item %+v, want %+v", res.Items[0], want)
	}
	if q := f.requests[0]; q.Variables["page"] != float64(2) || q.Variables["perPage"] != float64(SearchPageSize) {
		t.Errorf("request %+v", q.Variables)
	}
	decode[SearchResults](t, e.get(PathSearch+"?q=CAT&page=2", CapAdd), http.StatusOK)
	if f.count("Search") != 1 {
		t.Errorf("%d searches", f.count("Search"))
	}
	for _, q := range []string{"?page=0", "?page=101", "?page=x", "?q=" + strings.Repeat("a", MaxQuery+1)} {
		errorOf(t, e.get(PathSearch+q, CapAdd), http.StatusBadRequest, webapi.CodeBadRequest)
	}
	limited := served{body: fixture(t, "search-ratelimited.json.gz"), header: headerFixture(t, "search-ratelimited.headers")}
	f.set(func(f *fake7TV) { f.search = func(map[string]any) served { return limited } })
	errorOf(t, e.get(PathSearch+"?q=dog", CapAdd), http.StatusServiceUnavailable, CodeSourceBusy)
	errorOf(t, e.get(PathSearch+"?q=dog2", CapAdd), http.StatusServiceUnavailable, CodeSourceBusy)
	down := newEnv(t)
	df := down.with7TV()
	df.set(func(f *fake7TV) {
		f.search = func(map[string]any) served { return served{status: http.StatusBadGateway} }
	})
	errorOf(t, down.get(PathSearch+"?q=dog", CapAdd), http.StatusServiceUnavailable, CodeSourceUnavailable)
	list := decode[List](t, down.get(PathEmoji, webapi.CapUse), http.StatusOK)
	if list.SevenTVDownUntil == "" || !list.Sources.SevenTV || !list.Sources.BTTV {
		t.Errorf("list %+v", list)
	}
	e.set.Change(func(s *Settings) { s.SevenTV = false })
	errorOf(t, e.get(PathSearch+"?q=cat&page=2", CapAdd), http.StatusConflict, CodeSourceOff)
}

// TestPreviewRoute: a preview is served only for an emote the section listed or resolved in the
// last 10 minutes: the first rendition within 64 KiB (one too large, missing or refused skipped)
// with the type its bytes say whatever the CDN claimed; bytes that aren't an image, an ID never
// shown (an NSFW one among them), a bad ID, another source, an expired one or a source switched
// off are 404 with nothing fetched.
func TestPreviewRoute(t *testing.T) {
	t.Parallel()
	c := newClock()
	e := newEnv(t, envOpts{now: c.Now})
	e.with7TV()
	preview := func(p string) *httptest.ResponseRecorder { return e.get(PathPreview+p, CapAdd) }
	before := len(e.http.urls())
	for _, p := range []string{"/7tv/" + catID, "/7tv/" + nsfwID, "/bttv/" + bttvA} {
		if rec := preview(p); rec.Code != http.StatusNotFound {
			t.Errorf("never shown %s: %d", p, rec.Code)
		}
	}
	if got := e.http.urls()[before:]; len(got) != 0 {
		t.Fatalf("fetched before shown: %v", got)
	}
	decode[SearchResults](t, e.get(PathSearch+"?q=cat", CapAdd), http.StatusOK)
	e.http.serve(catFile("1x.avif"), served{body: pad(avifImage("avis", "avif"), maxPreview+1), ctype: "image/avif"})
	e.http.serve(catFile("1x.webp"), served{body: webpImage(true, 2000), ctype: "text/html"})
	rec := preview("/7tv/" + catID)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/webp" ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Cache-Control") != "private, max-age=86400" ||
		rec.Body.Len() != 2000 {
		t.Errorf("preview %d %v %d bytes", rec.Code, rec.Header(), rec.Body.Len())
	}
	for _, status := range []int{http.StatusForbidden, http.StatusBadGateway} {
		e.http.serve(catFile("1x.avif"), served{status: status})
		if rec := preview("/7tv/" + catID); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/webp" {
			t.Errorf("avif %d: %d %v", status, rec.Code, rec.Header())
		}
	}
	decode[Resolved](t, e.serve(http.MethodPost, PathResolve, ResolveText{Text: "https://cdn.betterttv.net/emote/" + bttvA + "/3x"}, "application/json", CapAdd), http.StatusOK)
	e.http.serve(bttvFileURL("1x.webp"), served{status: http.StatusNotFound})
	e.http.serve(bttvFileURL("1x"), served{body: gifImage(300)})
	if rec := preview("/bttv/" + bttvA); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/gif" {
		t.Errorf("bttv preview %d %v", rec.Code, rec.Header())
	}
	e.http.serve(bttvFileURL("1x.webp"), served{body: []byte("<svg onload=alert(1)>")})
	if rec := preview("/bttv/" + bttvA); rec.Code != http.StatusNotFound {
		t.Errorf("not an image: %d", rec.Code)
	}
	before = len(e.http.urls())
	for _, p := range []string{"/7tv/" + strings.ToLower(catID), "/7tv/" + nsfwID, "/bttv/" + catID, "/discord/123", "/7tv/" + bttvA + "x"} {
		if rec := preview(p); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
	e.set.Change(func(s *Settings) { s.BTTV = false })
	if rec := preview("/bttv/" + bttvA); rec.Code != http.StatusNotFound {
		t.Errorf("off: %d", rec.Code)
	}
	c.Advance(shownTTL)
	if rec := preview("/7tv/" + catID); rec.Code != http.StatusNotFound {
		t.Errorf("expired: %d", rec.Code)
	}
	if got := e.http.urls()[before:]; len(got) != 0 {
		t.Errorf("fetched %v", got)
	}
}

// TestShownSet: the set keeps the most recently shown shownSize emotes, each shownTTL.
func TestShownSet(t *testing.T) {
	t.Parallel()
	c := newClock()
	s := newShownSet(c.Now)
	for i := range shownSize + 1 {
		s.add(Source7TV, strconv.Itoa(i))
	}
	if s.has(Source7TV, "0") || !s.has(Source7TV, "1") || !s.has(Source7TV, strconv.Itoa(shownSize)) || s.has(SourceBTTV, "1") {
		t.Error("eviction")
	}
	c.Advance(shownTTL - time.Second)
	s.add(Source7TV, "1")
	c.Advance(time.Second)
	if !s.has(Source7TV, "1") || s.has(Source7TV, "2") {
		t.Error("ttl")
	}
}

// TestResolveSources: a 7TV link resolves by its emote read (name, kind, preview route); a BTTV
// link without a name; a 7TV link to an NSFW emote is refused; a source switched off refuses its
// links. Nothing is downloaded.
func TestResolveSources(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	f := e.with7TV()
	res := decode[Resolved](t, e.serve(http.MethodPost, PathResolve, ResolveText{Text: "https://7tv.app/emotes/" + catID}, "application/json", CapAdd), http.StatusOK)
	want := ResolvedEmoji{Source: Source7TV, Ref: catID, ID: catID, Animated: true, Name: "Cat", Preview: "/api/m/emoji/emoji/preview/7tv/" + catID}
	if len(res.Candidates) != 1 || res.Candidates[0] != want {
		t.Errorf("7tv %+v", res)
	}
	res = decode[Resolved](t, e.serve(http.MethodPost, PathResolve, ResolveText{Text: "https://cdn.betterttv.net/emote/" + bttvA + "/3x"}, "application/json", CapAdd), http.StatusOK)
	want = ResolvedEmoji{Source: SourceBTTV, Ref: bttvA, ID: bttvA, Preview: "/api/m/emoji/emoji/preview/bttv/" + bttvA}
	if len(res.Candidates) != 1 || res.Candidates[0] != want {
		t.Errorf("bttv %+v", res)
	}
	body := errorOf(t, e.serve(http.MethodPost, PathResolve, ResolveText{Text: "https://cdn.7tv.app/emote/" + nsfwID + "/1x.webp"}, "application/json", CapAdd), http.StatusConflict, CodeRefused)
	if body.Message != "Not available." {
		t.Errorf("nsfw %q", body.Message)
	}
	e.set.Change(func(s *Settings) { s.SevenTV = false })
	errorOf(t, e.serve(http.MethodPost, PathResolve, ResolveText{Text: "https://7tv.app/emotes/" + catID}, "application/json", CapAdd), http.StatusConflict, CodeSourceOff)
	if len(e.http.urls()) != 0 || f.count("Emote") != 2 {
		t.Errorf("downloads %v, %d reads", e.http.urls(), f.count("Emote"))
	}
	// The adds by source: a BTTV ref of the wrong form is a bad request.
	errorOf(t, e.serve(http.MethodPost, PathEmoji, AddEmoji{Source: SourceBTTV, Ref: "x", Name: "ab"}, "application/json", CapAdd), http.StatusBadRequest, webapi.CodeBadRequest)
	errorOf(t, e.serve(http.MethodPost, PathEmoji, AddEmoji{Source: "other", Ref: bttvA, Name: "ab"}, "application/json", CapAdd), http.StatusBadRequest, webapi.CodeBadRequest)
	e.http.serve(bttvFileURL("3x.webp"), served{body: webpImage(true, 500)})
	added := decode[Added](t, e.serve(http.MethodPost, PathEmoji, AddEmoji{Source: SourceBTTV, Ref: bttvA, Name: "feels"}, "application/json", CapAdd), http.StatusCreated)
	if added.Emoji.Name != "feels" {
		t.Errorf("added %+v", added)
	}
}
