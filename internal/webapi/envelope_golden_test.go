package webapi_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// failingReader fails every read with a reason the client never sees.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("connection reset") }

// listRequest is a GET with query.
func listRequest(t *testing.T, query string) *http.Request {
	t.Helper()
	return httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/x?"+query, http.NoBody)
}

// decodeInto is Decode of body into a small request type.
func decodeInto(body io.Reader) error {
	var v struct {
		Name string `json:"name"`
	}
	return webapi.Decode(body, &v)
}

// TestEnvelopesGolden: every place webapi builds an *Error, one row each (ADR 0007
// §6), with its Error() and the envelope the dashboard writes
// for it in English, against testdata/envelopes.golden (GOLDEN_UPDATE=1 rewrites it). Decode's
// fourth site words three failures; its row has each.
func TestEnvelopesGolden(t *testing.T) {
	t.Parallel()
	rows := []struct {
		site  string
		reach []func() error
	}{
		{"json.go Decode: body too large", []func() error{func() error {
			return decodeInto(http.MaxBytesReader(httptest.NewRecorder(), io.NopCloser(strings.NewReader(`{"name":"long"}`)), 4))
		}}},
		{"json.go Decode: body unreadable", []func() error{func() error {
			return decodeInto(failingReader{})
		}}},
		{"json.go Decode: body null", []func() error{func() error {
			return decodeInto(strings.NewReader("null"))
		}}},
		{"json.go Decode: body refused", []func() error{
			func() error { return decodeInto(strings.NewReader(`{"nope":1}`)) },
			func() error { return decodeInto(strings.NewReader(`{"name":1}`)) },
			func() error { return decodeInto(strings.NewReader(`{"name":`)) },
		}},
		{"list.go ErrTooBroad", []func() error{func() error {
			return webapi.ErrTooBroad
		}}},
		{"list.go DecodeCursor", []func() error{func() error {
			var key struct{ ID int }
			return webapi.DecodeCursor("!", &key)
		}}},
		{"list.go Limit", []func() error{func() error {
			_, err := webapi.Limit(listRequest(t, "limit=0"))
			return err
		}}},
		{"list.go Params", []func() error{func() error {
			return webapi.Params(listRequest(t, "sort=new"), "q")
		}}},
		{"list.go Text", []func() error{func() error {
			_, _, err := webapi.Text(listRequest(t, "q=+"), "q")
			return err
		}}},
		{"list.go Once, BadParam", []func() error{func() error {
			return webapi.Once(listRequest(t, "from=a&from=b"), "from")
		}}},
		{"list.go Range", []func() error{func() error {
			_, _, err := webapi.Range(listRequest(t, "from=2026-12-03T00:00:00Z&to=2026-12-02T00:00:00Z"))
			return err
		}}},
		{"list.go IDs", []func() error{func() error {
			_, err := webapi.IDs(listRequest(t, "member=1&member=2"), "member", 1)
			return err
		}}},
		{"list.go PathID, NotFound", []func() error{func() error {
			_, err := webapi.PathID(listRequest(t, ""), "user")
			return err
		}}},
		{"form.go ReadForm, BadRequest", []func() error{func() error {
			return webapi.ReadForm(listRequest(t, ""), nil)
		}}},
	}
	var b strings.Builder
	for _, row := range rows {
		fmt.Fprintf(&b, "%s\n", row.site)
		for _, reach := range row.reach {
			err := reach()
			var ae *webapi.Error
			if !errors.As(err, &ae) {
				t.Fatalf("%s: err = %v, want an *webapi.Error", row.site, err)
			}
			status, body := envelope(t, ae)
			fmt.Fprintf(&b, "  error:    %q\n  envelope: %d %s\n", ae.Error(), status, body)
		}
	}
	golden(t, filepath.Join("testdata", "envelopes.golden"), b.String())
}

// golden compares got with the file at p, or writes it with GOLDEN_UPDATE=1.
func golden(t *testing.T, p, got string) {
	t.Helper()
	if os.Getenv("GOLDEN_UPDATE") == "1" {
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs:\n%s", p, got)
	}
}
