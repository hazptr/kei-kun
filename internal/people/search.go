package people

import (
	"bytes"
	"cmp"
	"iter"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/extmatch"
)

// Members returns at most limit members of the server whose username, global name or nickname
// contains q (ADR 0013 §3), both sides normalised as extmatch.Normalize does: format characters
// dropped, NFKC, case folded, Latin, Greek and Cyrillic accents stripped, words of letters and
// digits joined by single spaces. Those where a name starts with q come first, then the rest;
// within each, the shorter matching name (in characters) first, then by that name and the ID. A
// q with no letters or digits matches nobody. It scans the member cache once without copying
// it, keeping only the best limit; any q length.
func (r *Resolver) Members(q string, limit int) []Person {
	r.norms.begin(r.now())
	return search(r.guildID, r.members.Members(r.guildID), q, limit, r.norms)
}

// MatchIDs returns every member of the server whom Members would find for q, in no order: for a list
// that shows only the people a search names. nil when q has no letters or digits.
func (r *Resolver) MatchIDs(q string) []snowflake.ID {
	r.norms.begin(r.now())
	s := newScanner(q, r.norms)
	if s == nil {
		return nil
	}
	var ids []snowflake.ID
	for m := range r.members.Members(r.guildID) {
		if s.match(&m) != tierNone {
			ids = append(ids, m.User.ID)
		}
	}
	return ids
}

// Snowflakes typed into a search are 17 to 19 digits (snowflakes stay below MaxInt64): every
// Discord ID since 2015 has at least 17.
const (
	snowflakeMin = 17
	snowflakeMax = 19
)

// ParseID reads q as a user ID: snowflakeMin to snowflakeMax ASCII digits without a
// leading zero, at most math.MaxInt64 (the database stores IDs as BIGINT), bare or as a pasted
// mention (<@id> or <@!id>).
func ParseID(q string) (snowflake.ID, bool) {
	if inner, ok := strings.CutPrefix(q, "<@"); ok {
		inner, ok = strings.CutSuffix(inner, ">")
		if !ok {
			return 0, false
		}
		q = strings.TrimPrefix(inner, "!")
	}
	if len(q) < snowflakeMin || len(q) > snowflakeMax || q[0] == '0' {
		return 0, false
	}
	for _, c := range []byte(q) {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(q, 10, 63) // 63 bits: at most math.MaxInt64
	if err != nil {
		return 0, false
	}
	return snowflake.ID(n), true
}

// The store of normalised non-ASCII names: normalising one costs about a microsecond and
// several allocations, too much to repeat for every such name on every keystroke.
const (
	// maxNormBytes bounds the store: each entry counts its name, its normal form and
	// normOverhead.
	maxNormBytes = 8 << 20
	// normOverhead is an entry's cost beyond its bytes: two string headers and its map slot.
	normOverhead = 64
	// maxNormEntry skips names whose name and normal form together pass it (NFKC can expand a
	// character to 18): those are normalised on every search instead.
	maxNormEntry = 512
	// normsRefresh is how long a full store is kept before the next search empties it, so names
	// of members who left or renamed don't hold its room for good.
	normsRefresh = time.Hour
)

// norms remembers extmatch.Normalize of non-ASCII names, at most maxNormBytes. Once full it
// stores nothing more: a scan never empties it, so a search over more names than it holds
// normalises only the rest, every time, into the scan's buffers (no allocation). A search starting normsRefresh after it filled empties
// it first, before the scan takes the member cache's lock. Normalising is a pure function of the
// name, so an entry is never wrong. Safe for concurrent use.
type norms struct {
	mu     sync.Mutex
	m      map[string]string
	bytes  int
	full   bool      // an entry was refused for room
	fullAt time.Time // the first search that found it full; zero before
}

func newNorms() *norms { return &norms{m: make(map[string]string)} }

// begin starts a search at now: a store full for normsRefresh is emptied.
func (c *norms) begin(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case !c.full:
	case c.fullAt.IsZero():
		c.fullAt = now
	case now.Sub(c.fullAt) >= normsRefresh:
		clear(c.m)
		c.bytes, c.full, c.fullAt = 0, false, time.Time{}
	}
}

// get returns the stored normal form of s.
func (c *norms) get(s string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[s]
	return v, ok
}

// put stores v, the normal form of s, while there is room and the pair isn't over maxNormEntry;
// only a stored v is copied.
func (c *norms) put(s string, v []byte) {
	size := len(s) + len(v)
	if size > maxNormEntry {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.m[s]; ok {
		return
	}
	if c.bytes+size+normOverhead > maxNormBytes {
		c.full = true
		return
	}
	c.m[s] = string(v)
	c.bytes += size + normOverhead
}

// Match tiers: one of the names starts with the query, or only contains it; tierNone neither.
const (
	tierPrefix = iota
	tierSubstring
	tierNone
)

// candidate is a member that matches, with what orders it.
type candidate struct {
	tier  int
	runes int    // the best matching name's length in characters
	name  string // the best matching name, normalised
	m     discord.Member
}

// compare orders candidates: tier, then the shorter name, then the name, then the ID.
func (a *candidate) compare(b *candidate) int {
	return cmp.Or(cmp.Compare(a.tier, b.tier), cmp.Compare(a.runes, b.runes),
		strings.Compare(a.name, b.name), cmp.Compare(a.m.User.ID, b.m.User.ID))
}

// scanner holds one search's normalised query and the buffers its scan reuses, so an ASCII
// name is normalised and compared without allocating.
type scanner struct {
	q      []byte
	qASCII bool
	norms  *norms               // normal forms of non-ASCII names kept between searches
	nz     *extmatch.Normalizer // the rest normalised here
	buf    []byte               // the name being matched, normalised
	best   []byte               // the member's best matching name so far, normalised
}

// newScanner is a search for q; nil when q has no letters or digits, which matches nobody.
func newScanner(q string, store *norms) *scanner {
	nq := extmatch.Normalize(q)
	if nq == "" {
		return nil
	}
	return &scanner{q: []byte(nq), qASCII: isASCII(nq), norms: store, nz: extmatch.NewNormalizer()}
}

// search is Members over any sequence of members.
func search(guildID snowflake.ID, members iter.Seq[discord.Member], q string, limit int, store *norms) []Person {
	s := newScanner(q, store)
	if s == nil || limit <= 0 {
		return []Person{}
	}
	best := make([]candidate, 0, limit+1)
	for m := range members {
		tier := s.match(&m)
		if tier == tierNone {
			continue
		}
		runes := utf8.RuneCount(s.best)
		if len(best) == limit && s.compare(tier, runes, &m, &best[limit-1]) >= 0 {
			continue
		}
		c := candidate{tier: tier, runes: runes, name: string(s.best), m: m}
		i, _ := slices.BinarySearchFunc(best, &c, func(e candidate, t *candidate) int { return e.compare(t) })
		best = slices.Insert(best, i, c)
		if len(best) > limit {
			best = best[:limit]
		}
	}
	out := make([]Person, len(best))
	for i := range best {
		out[i] = FromMember(guildID, best[i].m)
	}
	return out
}

// compare orders the member just matched (its tier, s.best of runes characters) against c, as
// candidate.compare does, without making a candidate.
func (s *scanner) compare(tier, runes int, m *discord.Member, c *candidate) int {
	return cmp.Or(cmp.Compare(tier, c.tier), cmp.Compare(runes, c.runes),
		compareBytes(s.best, c.name), cmp.Compare(m.User.ID, c.m.User.ID))
}

// match reports how m matches the query: the best tier over the username, global name and
// nickname, that tier's shortest name left in s.best. ASCII names can't match a query that
// isn't ASCII once normalised, and are skipped then.
func (s *scanner) match(m *discord.Member) int {
	tier := tierNone
	s.best = s.best[:0]
	for _, n := range [...]*string{&m.User.Username, m.User.GlobalName, m.Nick} {
		if n == nil || *n == "" {
			continue
		}
		if isASCII(*n) {
			if !s.qASCII {
				continue
			}
			s.buf = appendNormalASCII(s.buf[:0], *n)
		} else {
			s.normalize(*n)
		}
		t := tierNone
		switch {
		case bytes.HasPrefix(s.buf, s.q):
			t = tierPrefix
		case bytes.Contains(s.buf, s.q):
			t = tierSubstring
		}
		if t < tier || (t == tier && t != tierNone && utf8.RuneCount(s.buf) < utf8.RuneCount(s.best)) {
			tier = t
			s.best = append(s.best[:0], s.buf...)
		}
	}
	return tier
}

// normalize leaves the normal form of the non-ASCII name n in s.buf: from the store, else
// normalised and offered to it.
func (s *scanner) normalize(n string) {
	if v, ok := s.norms.get(n); ok {
		s.buf = append(s.buf[:0], v...)
		return
	}
	s.buf = s.nz.Append(s.buf[:0], n)
	s.norms.put(n, s.buf)
}

// appendNormalASCII appends extmatch.Normalize(s) of an ASCII s to dst without allocating: its
// runs of letters and digits, lower-cased, joined by single spaces.
func appendNormalASCII(dst []byte, s string) []byte {
	start := len(dst)
	inWord := false
	for i := range len(s) {
		c := s[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if ('a' <= c && c <= 'z') || ('0' <= c && c <= '9') {
			if !inWord && len(dst) > start {
				dst = append(dst, ' ')
			}
			dst = append(dst, c)
			inWord = true
		} else {
			inWord = false
		}
	}
	return dst
}

// compareBytes is strings.Compare(string(b), s) without the copy.
func compareBytes(b []byte, s string) int {
	for i := range min(len(b), len(s)) {
		if b[i] != s[i] {
			return cmp.Compare(b[i], s[i])
		}
	}
	return cmp.Compare(len(b), len(s))
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}
