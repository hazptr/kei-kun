package binding

import (
	"slices"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestLog: a server's log reads newest first, only its own rows, and pages by id: each page
// continues below the last id of the one before, and together they are the server's log once.
func TestLog(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	s := NewStore(pool)
	ctx := t.Context()
	// bound 5, unbound 5, adopted 6, unbound 6, bound 5
	if _, _, err := s.Bind(ctx, 5); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Unbind(ctx, 5); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Adopt(ctx, 6); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Unbind(ctx, 6); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Bind(ctx, 5); err != nil {
		t.Fatal(err)
	}
	type entry struct {
		action string
		guild  snowflake.ID
	}
	want := []entry{{actionBound, 5}, {actionUnbound, 5}, {actionBound, 5}}

	all, err := s.Log(ctx, 5, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]entry, 0, len(all))
	for i, e := range all {
		got = append(got, entry{e.Action, e.Guild})
		if i > 0 && (e.ID >= all[i-1].ID || e.At.After(all[i-1].At)) {
			t.Errorf("row %d (id %d, %v) not older than row %d (id %d, %v)", i, e.ID, e.At, i-1, all[i-1].ID, all[i-1].At)
		}
		if e.At.IsZero() {
			t.Errorf("row %d has no time", i)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Log = %+v, want %+v", got, want)
	}

	var paged []LogEntry
	before := int64(0)
	for range 10 {
		page, err := s.Log(ctx, 5, before, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) > 2 {
			t.Fatalf("page of %d rows, limit 2", len(page))
		}
		if len(page) == 0 {
			break
		}
		paged = append(paged, page...)
		before = page[len(page)-1].ID
	}
	if !slices.Equal(paged, all) {
		t.Errorf("pages = %+v, want %+v", paged, all)
	}
	if rest, err := s.Log(ctx, 5, all[len(all)-1].ID, 2); err != nil || len(rest) != 0 {
		t.Errorf("below the oldest: %+v, %v", rest, err)
	}
	if other, err := s.Log(ctx, 6, 0, 100); err != nil || len(other) != 2 || other[0].Action != actionUnbound ||
		other[1].Action != actionAdopted || other[0].Guild != 6 || other[1].Guild != 6 {
		t.Errorf("server 6: %+v, %v", other, err)
	}
	if none, err := s.Log(ctx, 7, 0, 100); err != nil || len(none) != 0 {
		t.Errorf("a server never bound: %+v, %v", none, err)
	}
}
