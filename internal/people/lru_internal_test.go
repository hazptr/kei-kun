package people

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/extmatch"
)

// TestLRU: entries until their expiry, the least recently used evicted past the cap, a get
// marking an entry used, a put replacing an entry without growing.
func TestLRU(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	until := t0.Add(time.Hour)
	c := newLRU(3)
	for id := snowflake.ID(1); id <= 3; id++ {
		c.put(id, Person{Name: id.String()}, until)
	}
	if _, ok := c.get(1, t0); !ok { // 1 is now the most recently used
		t.Fatal("1 missing")
	}
	c.put(4, Person{Name: "4"}, until) // evicts 2, the least recently used
	if _, ok := c.get(2, t0); ok {
		t.Error("2 kept past the cap")
	}
	for _, id := range []snowflake.ID{1, 3, 4} {
		if p, ok := c.get(id, t0); !ok || p.ID != id || p.Name != id.String() {
			t.Errorf("get(%d) = %+v, %v", id, p, ok)
		}
	}
	c.put(3, Person{Name: "three"}, until)
	if p, _ := c.get(3, t0); p.Name != "three" || c.len() != 3 {
		t.Errorf("replace: %+v, len %d", p, c.len())
	}
	if _, ok := c.get(4, until.Add(-time.Nanosecond)); !ok {
		t.Error("4 gone before its expiry")
	}
	if _, ok := c.get(4, until); ok || c.len() != 2 {
		t.Errorf("4 kept at its expiry: len %d", c.len())
	}
}

// TestLRUCap: the cap of the resolver's cache holds at 5,000 entries.
func TestLRUCap(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	c := newLRU(cacheSize)
	for id := snowflake.ID(1); id <= cacheSize+100; id++ {
		c.put(id, Person{}, t0.Add(time.Hour))
	}
	if c.len() != cacheSize {
		t.Errorf("len %d, want %d", c.len(), cacheSize)
	}
	if _, ok := c.get(100, t0); ok {
		t.Error("an early entry kept past the cap")
	}
	if _, ok := c.get(cacheSize+100, t0); !ok {
		t.Error("the newest entry evicted")
	}
}

// TestNorms: normalised names are remembered up to the byte bound, oversized ones never; a
// full store takes nothing more and is emptied only by a search starting an hour after it was
// found full.
func TestNorms(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	c := newNorms()
	c.begin(t0)
	put := func(s string) { c.put(s, []byte(extmatch.Normalize(s))) }
	put("Café")
	if got, ok := c.get("Café"); !ok || got != "cafe" || len(c.m) != 1 {
		t.Errorf("get = %q, %v, %d kept", got, ok, len(c.m))
	}
	// U+FDFA expands to 18 characters under NFKC: 20 of them are 60 bytes in, about 670 out.
	put(strings.Repeat("\uFDFA", 20))
	if len(c.m) != 1 {
		t.Errorf("oversized name kept: %d entries", len(c.m))
	}
	for i := 0; !c.full; i++ {
		put("é" + strconv.Itoa(i))
	}
	n := len(c.m)
	if c.bytes > maxNormBytes || c.bytes < maxNormBytes-maxNormEntry-normOverhead {
		t.Errorf("full at %d bytes, want just under %d", c.bytes, maxNormBytes)
	}
	put("ü-new")
	if len(c.m) != n {
		t.Error("a full store took another entry")
	}
	c.begin(t0.Add(time.Minute)) // found full
	c.begin(t0.Add(time.Minute + normsRefresh - time.Nanosecond))
	if len(c.m) != n {
		t.Error("emptied before normsRefresh")
	}
	c.begin(t0.Add(time.Minute + normsRefresh))
	if len(c.m) != 0 || c.bytes != 0 || c.full {
		t.Errorf("not emptied after normsRefresh: %d entries, %d bytes", len(c.m), c.bytes)
	}
}

// len is the number of entries, expired ones included until a get drops them or they're
// evicted.
func (c *lru) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}
