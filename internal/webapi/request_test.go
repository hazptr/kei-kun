package webapi_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// refusedAs reports whether err is an *webapi.Error with this status.
func refusedAs(err error, status int) bool {
	we, ok := errors.AsType[*webapi.Error](err)
	return ok && we.Status == status
}

func TestOnce(t *testing.T) {
	t.Parallel()
	if err := webapi.Once(listRequest(t, "a=1&b=2&b=3"), "a", "c"); err != nil {
		t.Errorf("a and c: %v", err)
	}
	if err := webapi.Once(listRequest(t, "a=1&b=2&b=3"), "a", "b"); !refusedAs(err, 400) {
		t.Errorf("b twice: %v", err)
	}
}

func TestRange(t *testing.T) {
	t.Parallel()
	const day1, day2 = "2026-12-01T00:00:00Z", "2026-12-02T00:00:00Z"
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tt := range []struct{ query, from, to string }{
		{"", "", ""},
		{"from=" + day1, day1, ""},
		{"to=" + day2, "", day2},
		{"from=" + day1 + "&to=" + day2, day1, day2},
	} {
		from, to, err := webapi.Range(listRequest(t, tt.query))
		if err != nil || (from != nil) != (tt.from != "") || (to != nil) != (tt.to != "") ||
			from != nil && !from.Equal(at(tt.from)) || to != nil && !to.Equal(at(tt.to)) {
			t.Errorf("%q: %v, %v, %v", tt.query, from, to, err)
		}
	}
	for _, q := range []string{"from=", "to=yesterday", "from=" + day2 + "&to=" + day1, "from=" + day1 + "&to=" + day1} {
		if from, to, err := webapi.Range(listRequest(t, q)); !refusedAs(err, 400) || from != nil || to != nil {
			t.Errorf("%q: %v, %v, %v; want 400", q, from, to, err)
		}
	}
}

// TestIDs: an ID is a decimal from 1 to what a BIGINT holds: anything else is 400 as a parameter,
// 404 in a path.
func TestIDs(t *testing.T) {
	t.Parallel()
	const most = 9223372036854775807
	for v, want := range map[string]snowflake.ID{
		"1": 1, "9223372036854775807": most, "": 0, "0": 0, "-1": 0, "+1": 0, "abc": 0, "null": 0,
		"9223372036854775808": 0, "18446744073709551615": 0, "18446744073709551616": 0,
	} {
		r := listRequest(t, "id="+strings.ReplaceAll(v, "+", "%2B"))
		r.SetPathValue("id", v)
		id, err := webapi.ID(r, "id")
		if id != want || refusedAs(err, 400) != (want == 0) {
			t.Errorf("ID %q: %d, %v", v, id, err)
		}
		ids, err := webapi.IDs(r, "id", 2)
		if (len(ids) == 1 && ids[0] == want) != (want != 0) || refusedAs(err, 400) != (want == 0) {
			t.Errorf("IDs %q: %d, %v", v, ids, err)
		}
		id, err = webapi.PathID(r, "id")
		if id != want || refusedAs(err, 404) != (want == 0) {
			t.Errorf("PathID %q: %d, %v", v, id, err)
		}
		n, err := webapi.PathNumber(r, "id")
		if n != int64(want) || refusedAs(err, 404) != (want == 0) {
			t.Errorf("PathNumber %q: %d, %v", v, n, err)
		}
	}
	none := listRequest(t, "")
	if id, err := webapi.ID(none, "id"); id != 0 || err != nil {
		t.Errorf("absent: %d, %v", id, err)
	}
	if ids, err := webapi.IDs(none, "id", 2); ids != nil || err != nil {
		t.Errorf("absent: %d, %v", ids, err)
	}
	if _, err := webapi.ID(listRequest(t, "id=1&id=1"), "id"); !refusedAs(err, 400) {
		t.Errorf("twice: %v", err)
	}
	if ids, err := webapi.IDs(listRequest(t, "id=2&id=1&id=2"), "id", 2); err != nil || !slices.Equal(ids, []snowflake.ID{2, 1}) {
		t.Errorf("repeats: %d, %v", ids, err)
	}
	var many strings.Builder
	for i := range 101 {
		many.WriteString("&id=" + strconv.Itoa(i%2+1))
	}
	for _, q := range []string{"id=1&id=2&id=3", many.String()} {
		if _, err := webapi.IDs(listRequest(t, q), "id", 2); !refusedAs(err, 400) {
			t.Errorf("too many: %v", err)
		}
	}
}

func TestChanger(t *testing.T) {
	t.Parallel()
	r := listRequest(t, "")
	if _, err := webapi.Changer(r); err == nil || refusedAs(err, http.StatusForbidden) {
		t.Errorf("no viewer: %v, want a plain error", err)
	}
	r = r.WithContext(webapi.WithViewer(r.Context(), webapi.Viewer{UserID: 7}))
	if v, err := webapi.Changer(r); err != nil || v.UserID != 7 {
		t.Errorf("viewer %+v, %v", v, err)
	}
}

// TestGetPlain: a read without parameters refuses any, and the section keeps its Home and types.
func TestGetPlain(t *testing.T) {
	t.Parallel()
	s, err := webapi.Collect(provider{name: "cases", title: "Cases", api: func(r *webapi.Router) {
		r.Home("/cases")
		webapi.GetPlain(r.Need(webapi.CapUse), "/cases", ok)
		webapi.Patch(r.Need(webapi.CapUse), "/cases", okBody)
	}})
	if err != nil {
		t.Fatal(err)
	}
	if s.Home != "/cases" || s.Endpoints[0].Req != nil || s.Endpoints[1].Req == nil || s.Endpoints[1].Resp == nil {
		t.Errorf("section %+v", s)
	}
	for target, fails := range map[string]bool{"/cases": false, "/cases?x=1": true, "/cases?x": true} {
		err := s.Endpoints[0].Serve(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, http.NoBody))
		if e, refused := errors.AsType[*webapi.Error](err); refused != fails || refused && e.Status != http.StatusBadRequest {
			t.Errorf("%s: %v", target, err)
		}
	}
}
