package webapi_test

import (
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// caseKey and eventKey are keys as lists use them: a number, and a time with an identity as
// tie-break.
type caseKey struct {
	Number int64 `json:"n"`
}

type eventKey struct {
	At time.Time `json:"at"`
	ID int64     `json:"id"`
}

func TestCursorRoundTrip(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 12, 23, 59, 58, 123456789, time.UTC)
	tests := []struct {
		name string
		key  any
		into func() (any, func() any) // a pointer to decode into, and what it then holds
	}{
		{"number", caseKey{Number: 42}, func() (any, func() any) {
			var k caseKey
			return &k, func() any { return k }
		}},
		{"zero number", caseKey{}, func() (any, func() any) {
			var k caseKey
			return &k, func() any { return k }
		}},
		{"time and id", eventKey{At: at, ID: 1 << 60}, func() (any, func() any) {
			var k eventKey
			return &k, func() any { return k }
		}},
		{"time in another zone", eventKey{At: at.In(time.FixedZone("x", 3600)), ID: 7}, func() (any, func() any) {
			var k eventKey
			return &k, func() any { return k }
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := webapi.Cursor(tt.key)
			if c == "" || strings.ContainsAny(c, "+/=") {
				t.Fatalf("cursor %q: want non-empty base64url without padding", c)
			}
			ptr, got := tt.into()
			if err := webapi.DecodeCursor(c, ptr); err != nil {
				t.Fatalf("decode %q: %v", c, err)
			}
			want := tt.key
			if k, ok := want.(eventKey); ok {
				g, _ := got().(eventKey)
				if !g.At.Equal(k.At) || g.ID != k.ID {
					t.Errorf("decoded %+v, want %+v", g, k)
				}
				return
			}
			if got() != want {
				t.Errorf("decoded %+v, want %+v", got(), want)
			}
		})
	}
}

func TestCursorIsStable(t *testing.T) {
	t.Parallel()
	a, b := webapi.Cursor(caseKey{Number: 9}), webapi.Cursor(caseKey{Number: 9})
	if a != b {
		t.Errorf("%q != %q", a, b)
	}
	if got, want := a, base64.RawURLEncoding.EncodeToString([]byte(`{"n":9}`)); got != want {
		t.Errorf("cursor %q, want %q", got, want)
	}
}

// mustPanic fails tb unless f panics.
func mustPanic(tb testing.TB, name string, f func()) {
	tb.Helper()
	defer func() {
		if recover() == nil {
			tb.Errorf("%s: no panic", name)
		}
	}()
	f()
}

// TestCursorEndpointBugs: a key that can't be a cursor, and a decode target that isn't a pointer,
// are bugs in the endpoint, not cursors.
func TestCursorEndpointBugs(t *testing.T) {
	t.Parallel()
	type textKey struct {
		S string `json:"s"`
	}
	mustPanic(t, "func", func() { webapi.Cursor(func() {}) })
	mustPanic(t, "invalid UTF-8", func() { webapi.Cursor(textKey{S: "\xff"}) })
	mustPanic(t, "year 10000", func() { webapi.Cursor(eventKey{At: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}) })
	mustPanic(t, "too long", func() { webapi.Cursor(textKey{S: strings.Repeat("a", 400)}) })
	mustPanic(t, "non-pointer", func() { _ = webapi.DecodeCursor(webapi.Cursor(caseKey{Number: 1}), caseKey{}) })
	mustPanic(t, "nil pointer", func() { _ = webapi.DecodeCursor(webapi.Cursor(caseKey{Number: 1}), (*caseKey)(nil)) })
}

// TestCursorLengthAgrees: the longest cursor Cursor writes, DecodeCursor reads; one character
// more, Cursor refuses to write.
func TestCursorLengthAgrees(t *testing.T) {
	t.Parallel()
	type textKey struct {
		S string `json:"s"`
	}
	// {"s":"…"} is 8 bytes around the text; 384 bytes encode to exactly 512 characters.
	longest := textKey{S: strings.Repeat("a", 384-8)}
	c := webapi.Cursor(longest)
	if len(c) != 512 {
		t.Fatalf("cursor of %d characters, want 512", len(c))
	}
	var back textKey
	if err := webapi.DecodeCursor(c, &back); err != nil || back != longest {
		t.Errorf("longest cursor: %v", err)
	}
	mustPanic(t, "one more", func() { webapi.Cursor(textKey{S: longest.S + "a"}) })
}

func TestDecodeCursorRefuses(t *testing.T) {
	t.Parallel()
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	valid := webapi.Cursor(eventKey{At: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), ID: 5})
	tests := []struct {
		name, cursor string
	}{
		{"empty", ""},
		{"too long", strings.Repeat("A", 513)},
		{"not base64", "!!!"},
		{"padded", base64.URLEncoding.EncodeToString([]byte(`{"n":1}`))},
		{"standard alphabet", "eyJu+j/x"},
		{"tampered", valid[:len(valid)-2] + "zz"},
		{"truncated", valid[:len(valid)-3]},
		{"not json", enc("hello")},
		{"null", enc("null")},
		{"array", enc("[1]")},
		{"string", enc(`"5"`)},
		{"number", enc("5")},
		{"empty object", enc("{}")},
		{"missing member", enc(`{"at":"2026-01-02T03:04:05Z"}`)},
		{"unknown member", enc(`{"at":"2026-01-02T03:04:05Z","id":5,"x":1}`)},
		{"wrong type", enc(`{"at":"2026-01-02T03:04:05Z","id":"5"}`)},
		{"fraction", enc(`{"at":"2026-01-02T03:04:05Z","id":5.5}`)},
		{"bad time", enc(`{"at":"yesterday","id":5}`)},
		{"member null", enc(`{"at":null,"id":5}`)},
		{"members reordered", enc(`{"id":5,"at":"2026-01-02T03:04:05Z"}`)},
		{"spaces", enc(`{"at": "2026-01-02T03:04:05Z", "id": 5}`)},
		{"duplicate member", enc(`{"at":"2026-01-02T03:04:05Z","id":5,"id":6}`)},
		{"trailing data", enc(`{"at":"2026-01-02T03:04:05Z","id":5}{}`)},
		{"another list's key", webapi.Cursor(caseKey{Number: 5})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var k eventKey
			err := webapi.DecodeCursor(tt.cursor, &k)
			var ae *webapi.Error
			if !errors.As(err, &ae) || ae.Status != http.StatusBadRequest || ae.Code != webapi.CodeBadCursor ||
				ae.Error() != "bad_cursor: Invalid cursor." {
				t.Errorf("DecodeCursor(%q) = %v, want 400 bad_cursor", tt.cursor, err)
			}
		})
	}
	var k eventKey
	if err := webapi.DecodeCursor(valid, &k); err != nil || k.ID != 5 {
		t.Errorf("valid cursor: %+v, %v", k, err)
	}
}

func TestLimit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		query string
		want  int // 0: refused
	}{
		{"", 50},
		{"?other=1", 50},
		{"?limit=1", 1},
		{"?limit=50", 50},
		{"?limit=100", 100},
		{"?limit=007", 7},
		{"?limit=0", 0},
		{"?limit=101", 0},
		{"?limit=1000", 0},
		{"?limit=-1", 0},
		{"?limit=%2B5", 0},
		{"?limit=+5", 0},
		{"?limit=5.0", 0},
		{"?limit=1e1", 0},
		{"?limit=", 0},
		{"?limit", 0},
		{"?limit=ten", 0},
		{"?limit=%205", 0},
		{"?limit=99999999999999999999", 0},
		{"?limit=5&limit=5", 0},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			t.Parallel()
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/cases"+tt.query, http.NoBody)
			got, err := webapi.Limit(r)
			if tt.want != 0 {
				if err != nil || got != tt.want {
					t.Errorf("Limit = %d, %v; want %d", got, err, tt.want)
				}
				return
			}
			var ae *webapi.Error
			if got != 0 || !errors.As(err, &ae) || ae.Status != http.StatusBadRequest ||
				ae.Code != webapi.CodeBadRequest || ae.Error() != "bad_request: Limit must be 1 to 100." {
				t.Errorf("Limit = %d, %v; want 400 bad_request", got, err)
			}
		})
	}
}

func TestErrTooBroad(t *testing.T) {
	t.Parallel()
	e := webapi.ErrTooBroad
	if e.Status != http.StatusUnprocessableEntity || e.Code != "too_broad" || e.Error() != "too_broad: Too broad. Narrow the search." {
		t.Errorf("ErrTooBroad = %+v", e)
	}
}

// TestPageWire: an empty page is {"items":[],"next":""}, never null items.
func TestPageWire(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	if err := webapi.WriteJSON(rec, http.StatusOK, webapi.Page[caseKey]{}); err != nil {
		t.Fatal(err)
	}
	if got := rec.Body.String(); got != `{"items":[],"next":""}` {
		t.Errorf("empty page %s", got)
	}
	rec = httptest.NewRecorder()
	p := webapi.Page[caseKey]{Items: []caseKey{{Number: 2}, {Number: 1}}, Next: webapi.Cursor(caseKey{Number: 1})}
	if err := webapi.WriteJSON(rec, http.StatusOK, p); err != nil {
		t.Fatal(err)
	}
	var back struct {
		Items []caseKey `json:"items"`
		Next  string    `json:"next"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &back); err != nil || len(back.Items) != 2 || back.Next != p.Next {
		t.Errorf("page %s (%v)", rec.Body, err)
	}
}

func TestParams(t *testing.T) {
	t.Parallel()
	tests := []struct {
		query   string
		unknown string // "": accepted
	}{
		{"", ""},
		{"?q=ann", ""},
		{"?q=ann&limit=5", ""},
		{"?q=a&q=b", ""},
		{"?Q=ann", "Q"},
		{"?q=ann&member=1", "member"},
		{"?=1", ""},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			t.Parallel()
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/members"+tt.query, http.NoBody)
			err := webapi.Params(r, "q", "limit", "")
			if tt.unknown == "" {
				if err != nil {
					t.Errorf("Params = %v; want nil", err)
				}
				return
			}
			var ae *webapi.Error
			if !errors.As(err, &ae) || ae.Status != http.StatusBadRequest || ae.Code != webapi.CodeBadRequest ||
				ae.Error() != "bad_request: Unknown parameter: "+tt.unknown+"." {
				t.Errorf("Params = %v; want 400 naming %q", err, tt.unknown)
			}
		})
	}
}

func TestText(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", webapi.MaxText)
	tests := []struct {
		name    string
		query   string
		want    string
		present bool
		refused bool
	}{
		{"absent", "", "", false, false},
		{"other parameter", "?limit=5", "", false, false},
		{"plain", "?q=ann", "ann", true, false},
		{"trimmed", "?q=%20%20ann%09", "ann", true, false},
		{"inner space kept", "?q=a%20b", "a b", true, false},
		{"one character", "?q=x", "x", true, false},
		{"100 characters", "?q=" + long, long, true, false},
		{"101 characters", "?q=" + long + "e", "", false, true},
		{"empty", "?q=", "", false, true},
		{"spaces only", "?q=%20%20", "", false, true},
		{"bare", "?q", "", false, true},
		{"twice", "?q=a&q=b", "", false, true},
		{"invalid UTF-8", "?q=%FF", "", false, true},
		{"percent kept", "?q=50%25_", "50%_", true, false},
		{"NUL", "?q=a%00b", "", false, true},
		{"inner tab", "?q=a%09b", "", false, true},
		{"C1 control", "?q=a%C2%85b", "", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/members"+tt.query, http.NoBody)
			got, ok, err := webapi.Text(r, "q")
			if !tt.refused {
				if err != nil || got != tt.want || ok != tt.present {
					t.Errorf("Text = %q, %v, %v; want %q, %v", got, ok, err, tt.want, tt.present)
				}
				return
			}
			var ae *webapi.Error
			if got != "" || ok || !errors.As(err, &ae) || ae.Status != http.StatusBadRequest ||
				ae.Code != webapi.CodeBadRequest || ae.Error() != "bad_request: Search must be 1 to 100 characters." {
				t.Errorf("Text = %q, %v, %v; want 400 bad_request", got, ok, err)
			}
		})
	}
}
