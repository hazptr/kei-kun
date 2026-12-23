package tags

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
)

// entry is one tag as the index holds it.
type entry struct {
	id      int64
	name    string // the primary name
	content string
	embed   *Embed    // nil: none
	updated time.Time // the last change: the edit modal's version
	review  bool
	roles   []snowflake.ID // the allowed roles, ascending; empty: everyone
	// deleteCall deletes a prefix call the tag answered.
	deleteCall bool
}

// snapshot is the index at one version: every name's tag, keyed by SQL's lower() of the name.
// Never changed once published.
type snapshot struct {
	version int64
	byName  map[string]*entry
	byID    map[int64]*entry
	names   []name // every name as stored with its tag, sorted by its key: autocomplete's order
	// primaries are the tags, sorted by their primary name's key: /tags list's order
	primaries []*entry
	tags      int
}

// name is one name of a tag, as stored.
type name struct {
	name string
	tag  *entry
}

// index keeps every tag of the server in memory, so the prefix step and autocomplete read no
// database (ADR 0016). Readers take the published snapshot without a lock; load builds a new one
// from one read and swaps it in whole. Safe for concurrent use.
type index struct {
	cur  atomic.Pointer[snapshot] // nil until the first load
	mu   sync.Mutex               // one load at a time, so an older read never replaces a newer
	read func(ctx context.Context, fn func(q db.DBTX) error) error
	gid  snowflake.ID
}

func newIndex(guild snowflake.ID, read func(ctx context.Context, fn func(q db.DBTX) error) error) *index {
	return &index{gid: guild, read: read}
}

// get returns the snapshot; nil before the first load.
func (x *index) get() *snapshot { return x.cur.Load() }

// body is t's text and embed.
func (t *entry) body() Body { return Body{Content: t.content, Embed: t.embed} }

// lookup returns the tag a typed name (folded with foldKey) belongs to.
func (s *snapshot) lookup(name string) (*entry, bool) {
	if s == nil {
		return nil, false
	}
	e, ok := s.byName[foldKey(name)]
	return e, ok
}

// tag returns the tag with the ID id.
func (s *snapshot) tag(id int64) (*entry, bool) {
	if s == nil {
		return nil, false
	}
	e, ok := s.byID[id]
	return e, ok
}

// load reads the version and every tag in one read and publishes them, unless the published
// snapshot has that version already.
func (x *index) load(ctx context.Context) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	var (
		v    int64
		rows []stored
	)
	err := x.read(ctx, func(q db.DBTX) error {
		var err error
		if v, err = version(ctx, q, x.gid); err != nil {
			return err
		}
		if cur := x.cur.Load(); cur != nil && cur.version == v {
			return nil
		}
		rows, err = allTags(ctx, q, x.gid)
		return err
	})
	if err != nil {
		return fmt.Errorf("load tags: %w", err)
	}
	if cur := x.cur.Load(); cur != nil && cur.version == v {
		return nil
	}
	x.cur.Store(build(v, rows))
	return nil
}

// stale reports whether the stored version differs from the published one (or none is).
func (x *index) stale(ctx context.Context) (bool, error) {
	cur := x.cur.Load()
	if cur == nil {
		return true, nil
	}
	var v int64
	err := x.read(ctx, func(q db.DBTX) error {
		var err error
		v, err = version(ctx, q, x.gid)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("check tag version: %w", err)
	}
	return v != cur.version, nil
}

// build makes the snapshot of rows at version v.
func build(v int64, rows []stored) *snapshot {
	s := &snapshot{version: v, byName: make(map[string]*entry, 2*len(rows)), byID: make(map[int64]*entry, len(rows)), tags: len(rows)}
	type named struct {
		key, name string
		tag       *entry
		primary   bool
	}
	all := make([]named, 0, 2*len(rows))
	for i := range rows {
		t := &rows[i]
		e := &entry{
			id: t.ID, name: t.Name, content: t.Content, embed: t.Embed, updated: t.UpdatedAt, review: t.Review,
			roles: sortedRoles(t.AllowedRoles), deleteCall: t.DeleteCall,
		}
		s.byID[e.id] = e
		names := append([]string{t.Name}, t.Aliases...)
		for j, key := range t.Folds {
			s.byName[key] = e
			all = append(all, named{key: key, name: names[j], tag: e, primary: j == 0})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].key < all[j].key })
	s.names = make([]name, len(all))
	s.primaries = make([]*entry, 0, len(rows))
	for i, n := range all {
		s.names[i] = name{name: n.name, tag: n.tag}
		if n.primary {
			s.primaries = append(s.primaries, n.tag)
		}
	}
	return s
}

// match returns up to limit names (as stored) of the tags keep accepts (nil: every tag) whose
// key starts with typed's, then those that contain it, each group in key order; every name for
// "" (up to limit).
func (s *snapshot) match(typed string, limit int, keep func(*entry) bool) []string {
	if s == nil {
		return nil
	}
	key := foldKey(strings.TrimSpace(typed))
	out := make([]string, 0, min(limit, len(s.names)))
	var rest []string
	for _, nm := range s.names {
		n := nm.name
		k := foldKey(n)
		if !strings.Contains(k, key) || keep != nil && !keep(nm.tag) {
			continue
		}
		switch {
		case strings.HasPrefix(k, key):
			out = append(out, n)
		case len(rest) < limit:
			rest = append(rest, n)
		}
		if len(out) == limit {
			return out
		}
	}
	return append(out, rest[:min(len(rest), limit-len(out))]...)
}

// sortedRoles is roles ascending, as user.may searches them, whatever order the writer stored.
func sortedRoles(roles []snowflake.ID) []snowflake.ID {
	if slices.IsSorted(roles) {
		return roles
	}
	return slices.Sorted(slices.Values(roles))
}
