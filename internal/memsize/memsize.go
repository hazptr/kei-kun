// Package memsize estimates the heap a value holds (ADR 0014 G9, G9c): the struct sizes,
// string lengths and slice capacities reachable from it, interfaces followed to their dynamic
// type. The host sizes gateway events with it, anti-spam its queued actions. A leaf: the
// standard library only.
package memsize

import (
	"math/bits"
	"reflect"
	"sync"
	"time"
)

// Sizer estimates the heap a value holds. What a type holds is worked out once per
// reflect.Type and cached, so an estimate only visits the fields that can reach more memory.
// Reflection keeps it right when a dependency adds a field; a hand-written estimator would
// silently miss it. It is safe for concurrent use.
type Sizer struct {
	mu    sync.Mutex // held while working out types; never while sizing
	types sync.Map   // reflect.Type → *typeInfo, published once complete
	skip  map[reflect.Type]bool
}

// New returns a Sizer with its own type cache. Values of the skip types, and *time.Location
// always, count as shared with the rest of the process: their own size only, nothing they
// reach.
func New(skip ...reflect.Type) *Sizer {
	s := &Sizer{skip: map[reflect.Type]bool{reflect.TypeFor[*time.Location](): true}}
	for _, t := range skip {
		s.skip[t] = true
	}
	return s
}

// typeInfo is what the Sizer knows of one type.
type typeInfo struct {
	size  int64
	align int64
	kind  reflect.Kind
	// flat types reach no memory beyond their own size: no string, slice, map, interface
	// or followed pointer inside.
	flat bool
	// noscan types hold no pointer at all (shared ones included): the allocator packs small
	// ones together.
	noscan bool
	fields []fieldInfo // a struct's fields that aren't flat
	elem   *typeInfo   // a pointer's, slice's, array's or map's element
	key    *typeInfo   // a map's key
}

type fieldInfo struct {
	index int
	info  *typeInfo
}

// maxDepth and MaxVisits stop a walk that would never end or take too long. Decoded gateway
// events are trees a few levels deep (a reply's referenced message, a forward's snapshot) of a
// few thousand nodes (the host's corpus's largest under 6000, TestCorpusWithinVisitBudget), so
// neither is reached by an event or an action built from one. They guard against a cycle, and
// against a diamond or a cycle with fan-out, which the depth bound alone would let visit
// 2^maxDepth nodes: maxDepth bounds the stack, MaxVisits the work of one estimate (about a
// millisecond). Past either the walk stops and returns what it counted so far, so the estimate
// errs low only for a value past the budget. Shared pointers are counted on every path, so
// sharing below the budget errs high.
const (
	maxDepth = 64
	// MaxVisits is one estimate's visit budget.
	MaxVisits = 100_000
)

// Swiss table layout (internal/runtime/maps): a map header; up to 8 entries in one group
// (a control word, then 8 slots); past that, tables of up to 1024 slots behind a directory,
// grown by doubling at 7/8 full. Keys and elements over 128 bytes are stored behind pointers.
const (
	mapHeader       = 48
	mapTable        = 32
	mapGroupSlots   = 8
	mapMaxTableCap  = 1024
	mapMaxInlineKV  = 128
	mapMinTableCap  = 2 * mapGroupSlots
	mapCtrlWordSize = 8
)

// Of estimates the bytes v holds on the heap: a pointer's target and what it reaches, or a
// value boxed in the interface and what it reaches.
func (s *Sizer) Of(v any) int64 {
	return s.of(v, MaxVisits).size
}

// Visits is how many nodes an estimate of v visits without the visit budget, for tests that
// check a value stays well inside it.
func (s *Sizer) Visits(v any) int {
	const unbounded = 1 << 40
	return unbounded - s.of(v, unbounded).left
}

type estimate struct {
	size int64
	left int
}

func (s *Sizer) of(v any, budget int) estimate {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() {
		return estimate{left: budget}
	}
	ti := s.info(rv.Type())
	w := &walker{s: s, left: budget}
	n := w.walk(rv, ti, 0)
	if rv.Kind() != reflect.Pointer {
		n += alloc(ti.size, ti.noscan) // boxed in the interface
	}
	return estimate{size: n, left: w.left}
}

// info returns t's cached information, working it out on first use. Types are published only
// once complete, so a reader never sees one half built.
func (s *Sizer) info(t reflect.Type) *typeInfo {
	if ti, ok := s.cached(t); ok {
		return ti
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ti, ok := s.cached(t); ok {
		return ti
	}
	building := make(map[reflect.Type]*typeInfo)
	ti := s.build(t, building)
	for bt, bi := range building {
		s.types.Store(bt, bi)
	}
	return ti
}

// build works out t and every type it reaches statically. A recursive type (a message's
// referenced message) meets itself still in building; it counts as not flat, which only
// costs a visit.
func (s *Sizer) build(t reflect.Type, building map[reflect.Type]*typeInfo) *typeInfo {
	if ti, ok := s.cached(t); ok {
		return ti
	}
	if ti, ok := building[t]; ok {
		return ti
	}
	ti := &typeInfo{size: int64(t.Size()), align: int64(t.Align()), kind: t.Kind()} //nolint:gosec // a type's size fits an int64
	building[t] = ti
	switch t.Kind() {
	case reflect.String, reflect.Interface:
	case reflect.Pointer:
		if s.skip[t] {
			ti.flat = true
			break
		}
		ti.elem = s.build(t.Elem(), building)
	case reflect.Slice:
		ti.elem = s.build(t.Elem(), building)
	case reflect.Map:
		ti.key = s.build(t.Key(), building)
		ti.elem = s.build(t.Elem(), building)
	case reflect.Array:
		ti.elem = s.build(t.Elem(), building)
		ti.flat = ti.elem.flat || t.Len() == 0
		ti.noscan = ti.elem.noscan || t.Len() == 0
	case reflect.Struct:
		s.buildFields(ti, t, building)
	case reflect.Chan, reflect.Func, reflect.UnsafePointer: // their own size only
		ti.flat = true
	default: // numbers and booleans
		ti.flat = true
		ti.noscan = true
	}
	return ti
}

// buildFields keeps the struct t's fields that reach more memory.
func (s *Sizer) buildFields(ti *typeInfo, t reflect.Type, building map[reflect.Type]*typeInfo) {
	ti.noscan = true
	for i := range t.NumField() {
		fi := s.build(t.Field(i).Type, building)
		if !fi.flat {
			ti.fields = append(ti.fields, fieldInfo{index: i, info: fi})
		}
		ti.noscan = ti.noscan && fi.noscan
	}
	ti.flat = len(ti.fields) == 0
}

// cached returns t's published information.
func (s *Sizer) cached(t reflect.Type) (*typeInfo, bool) {
	v, ok := s.types.Load(t)
	if !ok {
		return nil, false
	}
	ti, ok := v.(*typeInfo)
	return ti, ok
}

// Allocation sizes: Go rounds each allocation up to a size class, and packs pointer-free
// allocations under 16 bytes together (the tiny allocator).
const (
	tinySize  = 16
	smallSize = 32 << 10
	pageSize  = 8 << 10
)

// alloc approximates the bytes an allocation of n takes: its size class (8-byte steps to 32,
// 16-byte steps to 128, then an eighth of the power of two below n), and whole pages past
// 32 KiB.
func alloc(n int64, noscan bool) int64 {
	switch {
	case n <= 0:
		return 0
	case noscan && n < tinySize:
		return n
	case n <= 32:
		return (n + 7) &^ 7
	case n <= 128:
		return (n + 15) &^ 15
	case n <= smallSize:
		step := int64(1) << (bits.Len64(uint64(n-1)) - 4)
		return (n + step - 1) &^ (step - 1)
	default:
		return (n + pageSize - 1) &^ (pageSize - 1)
	}
}

// walker is one estimate's walk: what is left of its visit budget.
type walker struct {
	s    *Sizer
	left int
}

// walk returns the bytes v reaches beyond its own size.
func (w *walker) walk(v reflect.Value, ti *typeInfo, depth int) int64 {
	if ti.flat || depth > maxDepth || w.left <= 0 {
		return 0
	}
	w.left--
	switch ti.kind {
	case reflect.String:
		return alloc(int64(v.Len()), true)
	case reflect.Pointer:
		if v.IsNil() {
			return 0
		}
		return alloc(ti.elem.size, ti.elem.noscan) + w.walk(v.Elem(), ti.elem, depth+1)
	case reflect.Slice:
		if v.IsNil() {
			return 0
		}
		return alloc(int64(v.Cap())*ti.elem.size, ti.elem.noscan) + w.elements(v, ti.elem, depth)
	case reflect.Array:
		return w.elements(v, ti.elem, depth)
	case reflect.Map:
		return w.mapSize(v, ti, depth)
	case reflect.Interface:
		return w.dynamic(v, depth)
	case reflect.Struct:
		var n int64
		for _, f := range ti.fields {
			n += w.walk(v.Field(f.index), f.info, depth+1)
		}
		return n
	default:
		return 0
	}
}

// elements sums what a slice's or array's elements reach.
func (w *walker) elements(v reflect.Value, elem *typeInfo, depth int) int64 {
	if elem.flat {
		return 0
	}
	var n int64
	for i := 0; i < v.Len() && w.left > 0; i++ {
		n += w.walk(v.Index(i), elem, depth+1)
	}
	return n
}

// dynamic follows an interface to its dynamic type. A pointer-shaped value is stored in the
// interface itself; any other is boxed on the heap.
func (w *walker) dynamic(v reflect.Value, depth int) int64 {
	if v.IsNil() {
		return 0
	}
	d := v.Elem()
	ti := w.s.info(d.Type())
	switch d.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Chan, reflect.Func, reflect.UnsafePointer:
		return w.walk(d, ti, depth+1)
	default:
		return alloc(ti.size, ti.noscan) + w.walk(d, ti, depth+1)
	}
}

// mapSize is a map's header and tables (mapTables), what its keys and elements reach, and
// the keys and elements stored behind pointers.
func (w *walker) mapSize(v reflect.Value, ti *typeInfo, depth int) int64 {
	if v.IsNil() {
		return 0
	}
	n := int64(v.Len())
	size := alloc(mapHeader, false) + mapTables(n, ti.key, ti.elem)
	for _, kv := range []*typeInfo{ti.key, ti.elem} {
		if kv.size > mapMaxInlineKV {
			size += n * alloc(kv.size, kv.noscan)
		}
	}
	if ti.key.flat && ti.elem.flat {
		return size
	}
	it := v.MapRange()
	for it.Next() && w.left > 0 {
		size += w.walk(it.Key(), ti.key, depth+1) + w.walk(it.Value(), ti.elem, depth+1)
	}
	return size
}

// mapTables approximates the groups of a map of n entries: none while empty, one group up to 8
// entries, else a power-of-two capacity at most 7/8 full, split into tables of 1024 slots.
func mapTables(n int64, key, elem *typeInfo) int64 {
	if n == 0 {
		return 0
	}
	slotOf := func(t *typeInfo) (size, align int64) {
		if t.size > mapMaxInlineKV {
			return 8, 8
		}
		return t.size, max(t.align, 1)
	}
	ks, ka := slotOf(key)
	es, ea := slotOf(elem)
	slot := roundUp(roundUp(ks, ea)+es, max(ka, ea))
	group := mapCtrlWordSize + mapGroupSlots*slot
	noscan := key.noscan && elem.noscan && key.size <= mapMaxInlineKV && elem.size <= mapMaxInlineKV
	if n <= mapGroupSlots {
		return alloc(group, noscan)
	}
	capacity := int64(mapMinTableCap)
	for capacity*7/8 < n {
		capacity *= 2
	}
	tables := max(1, capacity/mapMaxTableCap)
	perTable := min(capacity, mapMaxTableCap) / mapGroupSlots * group
	return alloc(8*tables, false) + tables*(alloc(mapTable, false)+alloc(perTable, noscan))
}

func roundUp(n, align int64) int64 { return (n + align - 1) / align * align }
