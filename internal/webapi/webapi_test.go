package webapi_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n/i18ntest"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// provider is a test Provider whose API is api.
type provider struct {
	name, title string
	cap         core.CapID // "" is webapi.CapUse
	api         func(r *webapi.Router)
}

func (p provider) Name() string    { return p.name }
func (p provider) Title() core.Msg { return core.Literal(p.title) }
func (p provider) Cap() core.CapID {
	if p.cap == "" {
		return webapi.CapUse
	}
	return p.cap
}
func (p provider) API(r *webapi.Router) { p.api(r) }

const capEdit core.CapID = "cases.edit"

func ok(*http.Request) (struct{}, error)               { return struct{}{}, nil }
func okBody(*http.Request, struct{}) (struct{}, error) { return struct{}{}, nil }
func okRaw(http.ResponseWriter, *http.Request) error   { return nil }

func TestCollect(t *testing.T) {
	t.Parallel()
	s, err := webapi.Collect(provider{name: "cases", title: "Cases", api: func(r *webapi.Router) {
		webapi.Get(r.Need(webapi.CapUse), "/cases/{id}", ok)
		webapi.Query(r.Need(webapi.CapUse), "/cases/search", okBody)
		webapi.Post(r.Need(webapi.CapUse), "/cases", okBody)
		webapi.Patch(r.Need(capEdit), "/cases/{id}", okBody)
		webapi.Delete(r.Need(capEdit), "/cases/{id}", ok)
		webapi.Raw(r.Need(webapi.CapUse), http.MethodGet, "/export", okRaw, webapi.RawOpts{})
		webapi.Raw(r.Need(webapi.CapUse), http.MethodPost, "/import", okRaw, webapi.RawOpts{BodyLimit: 1 << 20})
		webapi.Raw(r.Need(webapi.CapUse), http.MethodPost, "/preview", okRaw, webapi.RawOpts{Query: true})
		webapi.Raw(r.Need(webapi.CapUse), http.MethodPut, "/stream", okRaw, webapi.RawOpts{Timeout: time.Minute})
		webapi.Raw(r.Need(webapi.CapUse), http.MethodGet, "/files/{id}", okRaw, webapi.RawOpts{Files: true})
	}})
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "cases" || s.Title.English() != "Cases" || s.Cap != webapi.CapUse {
		t.Errorf("section %q %q", s.Name, s.Title.English())
	}
	want := []string{
		"GET /cases/{id} read cap=dashboard.use limit=0 timeout=0s files=false",
		"POST /cases/search query cap=dashboard.use limit=0 timeout=0s files=false",
		"POST /cases change cap=dashboard.use limit=0 timeout=0s files=false",
		"PATCH /cases/{id} change cap=cases.edit limit=0 timeout=0s files=false",
		"DELETE /cases/{id} change cap=cases.edit limit=0 timeout=0s files=false",
		"GET /export read cap=dashboard.use limit=0 timeout=0s files=false",
		"POST /import change cap=dashboard.use limit=1048576 timeout=0s files=false",
		"POST /preview query cap=dashboard.use limit=0 timeout=0s files=false",
		"PUT /stream change cap=dashboard.use limit=0 timeout=1m0s files=false",
		"GET /files/{id} read cap=dashboard.use limit=0 timeout=0s files=true",
	}
	if len(s.Endpoints) != len(want) {
		t.Fatalf("%d endpoints, want %d", len(s.Endpoints), len(want))
	}
	for i, e := range s.Endpoints {
		got := fmt.Sprintf("%s %s %s cap=%s limit=%d timeout=%s files=%t", e.Method, e.Path, e.Kind, e.Cap, e.BodyLimit, e.Timeout, e.Files)
		if got != want[i] {
			t.Errorf("endpoint %d = %s, want %s", i, got, want[i])
		}
	}
}

// TestWithin: a router's time limit goes to its typed routes and to a Raw one without its own.
func TestWithin(t *testing.T) {
	t.Parallel()
	s, err := webapi.Collect(provider{name: "cases", title: "Cases", api: func(r *webapi.Router) {
		slow := r.Need(webapi.CapUse).Within(time.Minute)
		webapi.Get(slow, "/get", ok)
		webapi.Post(slow.Need(capEdit), "/post", okBody)
		webapi.Raw(slow, http.MethodGet, "/raw", okRaw, webapi.RawOpts{})
		webapi.Raw(slow, http.MethodGet, "/raw-own", okRaw, webapi.RawOpts{Timeout: time.Hour})
		webapi.Get(r.Need(webapi.CapUse), "/default", ok)
	}})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []time.Duration{time.Minute, time.Minute, time.Minute, time.Hour, 0} {
		if e := s.Endpoints[i]; e.Timeout != want {
			t.Errorf("%s: timeout %s, want %s", e.Path, e.Timeout, want)
		}
	}
	if c := s.Endpoints[1].Cap; c != capEdit {
		t.Errorf("Need after Within: cap %s", c)
	}
	if _, err := webapi.Collect(provider{name: "a", title: "T", api: func(r *webapi.Router) {
		webapi.Get(r.Need(webapi.CapUse).Within(-1), "/x", ok)
	}}); err == nil || !strings.Contains(err.Error(), "negative body limit or timeout") {
		t.Errorf("negative: %v", err)
	}
}

func TestCollectErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		p    provider
		want string // in the error
	}{
		{"empty name", provider{title: "T", api: func(*webapi.Router) {}}, "section name"},
		{"upper case name", provider{name: "Cases", title: "T", api: func(*webapi.Router) {}}, "section name"},
		{"slash in name", provider{name: "a/b", title: "T", api: func(*webapi.Router) {}}, "section name"},
		{"blank title", provider{name: "a", title: " ", api: func(*webapi.Router) {}}, "empty title"},
		{"API panics", provider{name: "a", title: "T", api: func(*webapi.Router) {
			panic("boom") //nolint:forbidigo // the panic under test
		}}, "API panicked: boom"},
		{"route outside Need", provider{name: "a", title: "T", api: func(r *webapi.Router) {
			webapi.Get(r, "/read", ok)
			webapi.Post(r, "/write", okBody)
			webapi.Raw(r, http.MethodGet, "/raw", okRaw, webapi.RawOpts{})
		}}, "GET /read: registered outside Need\nPOST /write: registered outside Need\nGET /raw: registered outside Need"},
		{"Need(core.Public)", provider{name: "a", title: "T", api: func(r *webapi.Router) {
			webapi.Get(r.Need(core.Public), "/x", ok)
		}}, "GET /x: a section route needs a capability, not public"},
		{"Need(webapi.Public)", provider{name: "a", title: "T", api: func(r *webapi.Router) {
			webapi.Get(r.Need(webapi.Public), "/x", ok)
		}}, "a section route needs a capability"},
		{"Need(webapi.SessionOnly)", provider{name: "a", title: "T", api: func(r *webapi.Router) {
			webapi.Get(r.Need(webapi.SessionOnly), "/x", ok)
		}}, "a section route needs a capability"},
		{
			"section Cap core.Public",
			provider{name: "a", title: "T", cap: core.Public, api: func(*webapi.Router) {}},
			`section "a": Cap "public": want a capability`,
		},
		{
			"section Cap webapi.Public",
			provider{name: "a", title: "T", cap: webapi.Public, api: func(*webapi.Router) {}},
			"want a capability",
		},
		{
			"section Cap SessionOnly",
			provider{name: "a", title: "T", cap: webapi.SessionOnly, api: func(*webapi.Router) {}},
			"want a capability",
		},
		{"duplicate method and path", provider{name: "a", title: "T", api: func(r *webapi.Router) {
			webapi.Get(r.Need(webapi.CapUse), "/x", ok)
			webapi.Get(r.Need(capEdit), "/x", ok)
		}}, "GET /x: registered twice"},
		{"negative body limit", provider{name: "a", title: "T", api: func(r *webapi.Router) {
			webapi.Raw(r.Need(webapi.CapUse), http.MethodPost, "/x", okRaw, webapi.RawOpts{BodyLimit: -1})
		}}, "negative body limit or timeout"},
		{"negative timeout", provider{name: "a", title: "T", api: func(r *webapi.Router) {
			webapi.Raw(r.Need(webapi.CapUse), http.MethodGet, "/x", okRaw, webapi.RawOpts{Timeout: -1})
		}}, "negative body limit or timeout"},
		{"file bucket on a POST", provider{name: "a", title: "T", api: func(r *webapi.Router) {
			webapi.Raw(r.Need(webapi.CapUse), http.MethodPost, "/x", okRaw, webapi.RawOpts{Files: true})
		}}, "POST /x: file bucket only on a GET"},
		{"file bucket on a HEAD", provider{name: "a", title: "T", api: func(r *webapi.Router) {
			webapi.Raw(r.Need(webapi.CapUse), http.MethodHead, "/x", okRaw, webapi.RawOpts{Files: true})
		}}, "HEAD /x: file bucket only on a GET"},
		{"multipart on a GET", provider{name: "a", title: "T", api: func(r *webapi.Router) {
			webapi.Raw(r.Need(webapi.CapUse), http.MethodGet, "/x", okRaw, webapi.RawOpts{Multipart: true})
		}}, "GET /x: multipart only on an unsafe method"},
		{"lower-case method", provider{name: "a", title: "T", api: func(r *webapi.Router) {
			webapi.Raw(r.Need(webapi.CapUse), "get", "/x", okRaw, webapi.RawOpts{})
		}}, "get /x: method not one of GET, HEAD, POST, PUT, PATCH, DELETE"},
		{"unknown method", provider{name: "a", title: "T", api: func(r *webapi.Router) {
			webapi.Raw(r.Need(webapi.CapUse), "PROPFIND", "/x", okRaw, webapi.RawOpts{})
		}}, "PROPFIND /x: method not one of"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, err := webapi.Collect(tt.p)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to contain %q", err, tt.want)
			}
			if s != nil {
				t.Errorf("section %+v with an error", s)
			}
		})
	}
}

func TestCollectBadPaths(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"", "/", "x", "/x/", "//x", "/a//b", "/a/./b", "/a/../b", "/a?b", "/a#b", "/a b", "/a%2fb", "/a\\b", "/a\x00"} {
		s, err := webapi.Collect(provider{name: "a", title: "T", api: func(r *webapi.Router) { webapi.Get(r.Need(webapi.CapUse), path, ok) }})
		if err == nil || !strings.Contains(err.Error(), "GET "+path+":") || s != nil {
			t.Errorf("path %q: %v", path, err)
		}
	}
}

// TestRegistrationOutsideAPI: a router kept past API refuses later registrations, and the
// section reports them; a zero Router drops them.
func TestRegistrationOutsideAPI(t *testing.T) {
	t.Parallel()
	var kept *webapi.Router
	s, err := webapi.Collect(provider{name: "a", title: "T", api: func(r *webapi.Router) { kept = r }})
	if err != nil {
		t.Fatal(err)
	}
	webapi.Get(kept, "/late", ok)
	if len(s.Endpoints) != 0 {
		t.Errorf("endpoints %+v, want none", s.Endpoints)
	}
	if err := s.Err(); err == nil || !strings.Contains(err.Error(), "GET /late: registered outside API") {
		t.Errorf("Err = %v", err)
	}
	webapi.Get(&webapi.Router{}, "/zero", ok) // nothing to record it on; must not panic
}

func endpoint(tb testing.TB, register func(r *webapi.Router)) webapi.Endpoint {
	tb.Helper()
	s, err := webapi.Collect(provider{name: "t", title: "T", api: register})
	if err != nil {
		tb.Fatal(err)
	}
	if len(s.Endpoints) != 1 {
		tb.Fatalf("%d endpoints", len(s.Endpoints))
	}
	return s.Endpoints[0]
}

type item struct {
	ID   string   `json:"id"`
	Tags []string `json:"tags"`
}

// TestTypedHandlers calls typed endpoints the way a provider's tests do: httptest and
// WithViewer, no server.
func TestTypedHandlers(t *testing.T) {
	t.Parallel()
	get := endpoint(t, func(r *webapi.Router) {
		webapi.Get(r.Need(webapi.CapUse), "/items/{id}", func(r *http.Request) (item, error) {
			return item{ID: r.PathValue("id") + " for " + webapi.ViewerOf(r).Name}, nil
		})
	})
	mux := http.NewServeMux()
	mux.HandleFunc("/items/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := get.Serve(w, r); err != nil {
			t.Error(err)
		}
	})
	req := httptest.NewRequestWithContext(webapi.WithViewer(t.Context(), webapi.Viewer{UserID: 7, Name: "ann"}),
		http.MethodGet, "/items/42", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != `{"id":"42 for ann","tags":[]}` {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("content type %q", ct)
	}

	post := endpoint(t, func(r *webapi.Router) {
		webapi.Post(r.Need(webapi.CapUse), "/items", func(_ *http.Request, in item) (item, error) {
			in.Tags = append(in.Tags, "saved")
			return in, nil
		})
	})
	rec = httptest.NewRecorder()
	err := post.Serve(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/items", strings.NewReader(`{"id":"1"}`)))
	if err != nil || rec.Body.String() != `{"id":"1","tags":["saved"]}` {
		t.Errorf("%v %s", err, rec.Body)
	}
}

// TestHandlerErrors: a failing typed endpoint writes nothing and returns the error as it is,
// for the dashboard's envelope.
func TestHandlerErrors(t *testing.T) {
	t.Parallel()
	conflict := &webapi.Error{Status: http.StatusConflict, Code: webapi.CodeConflict, Msg: core.Literal("Changed meanwhile.")}
	e := endpoint(t, func(r *webapi.Router) {
		webapi.Delete(r.Need(webapi.CapUse), "/x", func(*http.Request) (struct{}, error) { return struct{}{}, fmt.Errorf("delete: %w", conflict) })
	})
	rec := httptest.NewRecorder()
	err := e.Serve(rec, httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/x", nil))
	if !errors.Is(err, conflict) {
		t.Errorf("err = %v", err)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("wrote %q", rec.Body)
	}
}

func TestDecode(t *testing.T) {
	t.Parallel()
	type in struct {
		N    int    `json:"n"`
		Name string `json:"name"`
	}
	tests := []struct {
		name   string
		body   io.Reader
		status int
		msg    string
	}{
		{"valid", strings.NewReader(`{"n":1,"name":"x"}`), 0, ""},
		{"unknown member", strings.NewReader(`{"n":1,"extra":true}`), 400, "Unknown field: /extra."},
		{"wrong type", strings.NewReader(`{"n":"one"}`), 400, "Wrong value at /n."},
		{"case-insensitive name", strings.NewReader(`{"N":1}`), 400, "Unknown field: /N."},
		{"duplicate name", strings.NewReader(`{"n":1,"n":2}`), 400, "Request body is not valid JSON."},
		{"syntax", strings.NewReader(`{"n":`), 400, "Request body is not valid JSON."},
		{"empty", strings.NewReader(``), 400, "Request body is not valid JSON."},
		{"null", strings.NewReader(` null `), 400, "Request body is null."},
		{"null member", strings.NewReader(`{"name":null}`), 0, ""},
		{"trailing data", strings.NewReader(`{"n":1} {}`), 400, "Request body is not valid JSON."},
		{"too large", http.MaxBytesReader(httptest.NewRecorder(), io.NopCloser(strings.NewReader(`{"name":"`+strings.Repeat("x", 100)+`"}`)), 10), 413, "Request body too large."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var v in
			err := webapi.Decode(tt.body, &v)
			if tt.status == 0 {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var ae *webapi.Error
			if !errors.As(err, &ae) || ae.Status != tt.status || ae.Error() != ae.Code+": "+tt.msg {
				t.Errorf("err = %#v, want %d %q", err, tt.status, tt.msg)
			}
		})
	}
}

// TestNilAsEmpty pins the encoding rule: nil slices and maps are [] and {} at the top level,
// in nested structs and behind pointers, so the TypeScript types can declare them non-null.
func TestNilAsEmpty(t *testing.T) {
	t.Parallel()
	type inner struct {
		List []int          `json:"list"`
		Map  map[string]int `json:"map"`
	}
	type outer struct {
		List  []inner        `json:"list"`
		Map   map[string]int `json:"map"`
		Inner inner          `json:"inner"`
		Ptr   *inner         `json:"ptr"`
	}
	tests := []struct {
		name string
		v    any
		want string
	}{
		{"nil slice", []int(nil), `[]`},
		{"nil map", map[string]int(nil), `{}`},
		{"nested", outer{Ptr: &inner{}}, `{"list":[],"map":{},"inner":{"list":[],"map":{}},"ptr":{"list":[],"map":{}}}`},
		{"nil pointer", outer{}, `{"list":[],"map":{},"inner":{"list":[],"map":{}},"ptr":null}`},
		{"in a slice", []inner{{}}, `[{"list":[],"map":{}}]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rec := httptest.NewRecorder()
			err := webapi.WriteJSON(rec, http.StatusOK, tt.v)
			if err != nil || rec.Body.String() != tt.want {
				t.Errorf("%s, %v; want %s", rec.Body, err, tt.want)
			}
		})
	}
}

func TestWriteError(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		e    *webapi.Error
		id   string
		want string
	}{
		{
			"the code's message", &webapi.Error{Status: 404, Code: "not_found"}, "",
			`{"error":{"code":"not_found","message":"Not found.","fields":[]}}`,
		},
		{
			"its own message", &webapi.Error{Status: 400, Code: "bad_request", Msg: webapi.MsgBadParam("from")}, "",
			`{"error":{"code":"bad_request","message":"Invalid parameter: from.","fields":[]}}`,
		},
		{
			"fields", &webapi.Error{Status: 422, Code: "validation", Msg: core.Literal("Invalid."), Fields: []webapi.FieldError{{Field: "n", Code: "invalid_value", Message: "too big"}}}, "",
			`{"error":{"code":"validation","message":"Invalid.","fields":[{"field":"n","code":"invalid_value","message":"too big"}]}}`,
		},
		{
			"request ID", &webapi.Error{Status: 500, Code: "internal"}, "abc",
			`{"error":{"code":"internal","message":"Internal error.","fields":[],"requestId":"abc"}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rec := httptest.NewRecorder()
			webapi.WriteError(rec, i18ntest.Catalog(t).Printer(), tt.e, tt.id)
			if rec.Code != tt.e.Status || rec.Body.String() != tt.want {
				t.Errorf("%d %s, want %d %s", rec.Code, rec.Body, tt.e.Status, tt.want)
			}
		})
	}
}

func TestFieldErrors(t *testing.T) {
	t.Parallel()
	err := fmt.Errorf("check: %w", errors.Join(
		core.ErrText("a", "bad"),
		errors.New("not a field"),
		errors.Join(core.TextError("group"), core.ErrAboveZero("b")),
	))
	english := core.FieldError.Error
	got := fmt.Sprint(webapi.FieldErrors(err, english))
	if want := "[{a core.field_text a: bad} { core.text group} {b core.above_zero b: must be above 0}]"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if fe := webapi.FieldErrors(core.ErrText("x", "y"), english); len(fe) != 1 || fe[0].Field != "x" {
		t.Errorf("single: %v", fe)
	}
	if fe := webapi.FieldErrors(nil, english); fe != nil {
		t.Errorf("nil: %v", fe)
	}
}

func TestViewerOf(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	if v := webapi.ViewerOf(r); v.UserID != 0 || v.Caps != nil || v.Admin {
		t.Errorf("no viewer: %+v", v)
	}
	want := webapi.Viewer{UserID: 1, Name: "a", Admin: true, Caps: []core.CapID{"a.x", "b.y"}}
	v := webapi.ViewerOf(r.WithContext(webapi.WithViewer(r.Context(), want)))
	if fmt.Sprint(v) != fmt.Sprint(want) || !v.Can("a.x") || !v.Can("b.y") || v.Can("a.y") || v.Can("") {
		t.Errorf("%+v", v)
	}
}

// TestSetAuditSummary: one line, cut at 500 runes, the last call wins, nothing without a slot.
func TestSetAuditSummary(t *testing.T) {
	t.Parallel()
	ctx, summary := webapi.WithAuditSlot(t.Context())
	r := httptest.NewRequestWithContext(ctx, "POST", "/", nil)
	webapi.SetAuditSummary(r, "first")
	webapi.SetAuditSummary(r, "set\na\tb\x00c")
	if got := summary(); got != "set a b c" {
		t.Errorf("summary %q", got)
	}
	webapi.SetAuditSummary(r, "a\u202eb\u2028c\u2029d\u200be\u00adf\u0085g ok")
	if got := summary(); got != "a b c d e f g ok" {
		t.Errorf("summary %q", got)
	}
	webapi.SetAuditSummary(r, strings.Repeat("é", 600))
	if got := []rune(summary()); len(got) != webapi.MaxAuditSummary {
		t.Errorf("%d runes", len(got))
	}
	webapi.SetAuditSummary(httptest.NewRequestWithContext(t.Context(), "POST", "/", nil), "no slot") // no panic
}
