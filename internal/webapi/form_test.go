package webapi_test

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// formRequest is a POST of parts (name, value) as multipart/form-data, its body limited to limit.
func formRequest(t *testing.T, limit int64, parts ...string) *http.Request {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for i := 0; i < len(parts); i += 2 {
		if err := w.WriteField(parts[i], parts[i+1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/x", nil)
	r.Body = http.MaxBytesReader(httptest.NewRecorder(), io.NopCloser(&b), limit)
	r.Header.Set("Content-Type", w.FormDataContentType())
	return r
}

func TestReadForm(t *testing.T) {
	t.Parallel()
	tooLong := &webapi.Error{Status: http.StatusConflict, Code: "refused"}
	const room = 1 << 20
	for _, tt := range []struct {
		name   string
		limit  int64
		parts  []string
		status int // 0: read
	}{
		{"all parts", room, []string{"file", "abcd", "flag", "true"}, 0},
		{"any order", room, []string{"flag", "false", "file", ""}, 0},
		{"optional part missing", room, []string{"file", "ab"}, 0},
		{"required part missing", room, []string{"flag", "true"}, 400},
		{"nothing", room, nil, 400},
		{"part twice", room, []string{"file", "a", "file", "a"}, 400},
		{"unknown part", room, []string{"file", "a", "other", "a"}, 400},
		{"part too long", room, []string{"file", "abcde"}, 409},
		{"not a flag", room, []string{"file", "a", "flag", "yes"}, 400},
		{"flag too long", room, []string{"file", "a", "flag", strings.Repeat("t", 100)}, 400},
		{"a plain error", room, []string{"file", "a", "fails", "a"}, 400},
		{"past the body limit", 100, []string{"file", "abcd", "flag", strings.Repeat("t", 200)}, 413},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var file []byte
			err := webapi.ReadForm(formRequest(t, tt.limit, tt.parts...), func(p *multipart.Part) (err error) {
				switch p.FormName() {
				case "file":
					file, err = webapi.ReadPart(p, 4, tooLong)
				case "flag":
					_, err = webapi.ReadFlag(p)
				case "fails":
					err = errors.New("plain")
				default:
					err = webapi.BadRequest()
				}
				return err
			}, "file")
			if tt.status == 0 && (err != nil || file == nil) || tt.status != 0 && !refusedAs(err, tt.status) {
				t.Errorf("%q, %v; want %d", file, err, tt.status)
			}
		})
	}
	whole, err := io.ReadAll(formRequest(t, room, "flag", "true", "file", "abcd").Body)
	if err != nil {
		t.Fatal(err)
	}
	for n := range len(whole) - len("--\r\n") { // a connection that ends early, wherever: never a form without its last parts
		r := formRequest(t, room)
		_, boundary, _ := bytes.Cut(whole[:bytes.IndexByte(whole, '\r')], []byte("--"))
		r.Header.Set("Content-Type", "multipart/form-data; boundary="+string(boundary))
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(whole[:n]), iotest.ErrReader(io.ErrUnexpectedEOF)))
		if err := webapi.ReadForm(r, func(p *multipart.Part) error { _, err := io.ReadAll(p); return err }); !refusedAs(err, 400) {
			t.Errorf("cut at %d of %d: %v", n, len(whole), err)
		}
	}
	json := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/x", strings.NewReader("{}"))
	json.Header.Set("Content-Type", "application/json")
	if err := webapi.ReadForm(json, nil); !refusedAs(err, 400) {
		t.Errorf("JSON body: %v", err)
	}
}
