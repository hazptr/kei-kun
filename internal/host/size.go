package host

import (
	"math/bits"
	"reflect"
	"sync"
	"time"

	"github.com/disgoorg/disgo/bot"
)

// sizer estimates the heap an event holds (ADR 0014 G9): the struct sizes, string lengths and
// slice capacities reachable from it, interfaces followed to their dynamic type. What a type
// holds is worked out once per reflect.Type and cached, so an estimate only visits the fields
// that can reach more memory. Reflection keeps it right when disgo adds a field; a
// hand-written estimator would silently miss it.
type sizer struct {
	mu    sync.Mutex // held while working out types; never while sizing
	types sync.Map   // reflect.Type → *typeInfo, published once complete
}

// typeInfo is what the sizer knows of one type.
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

// maxDepth and maxVisits stop a walk that would never end or take too long. Decoded gateway
// events are trees a few levels deep (a reply's referenced message, a forward's snapshot) of a
// few thousand nodes (the corpus's largest under 6000, TestCorpusWithinVisitBudget), so
// neither is reached by an event. They guard the gateway loop against a cycle, and against a
// diamond or a cycle with fan-out, which the depth bound alone would let visit 2^maxDepth
// nodes: maxDepth bounds the stack, maxVisits the work of one estimate (about a millisecond).
// Past either the walk stops and returns what it counted so far, so the estimate errs low
// only for a value past the budget.
const (
	maxDepth  = 64
	maxVisits = 100_000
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

// shared reports whether a pointer type leads to memory the event shares with the rest of
// the process rather than holding: the client every event points at and time zones.
func shared(t reflect.Type) bool {
	return t == reflect.TypeFor[*bot.Client]() || t == reflect.TypeFor[*time.Location]()
}

// size estimates the bytes ev holds on the heap.
func (s *sizer) size(ev any) int64 {
	v := reflect.ValueOf(ev)
	if !v.IsValid() {
		return 0
	}
	ti := s.info(v.Type())
	w := &walker{s: s, left: maxVisits}
	if v.Kind() == reflect.Pointer {
		return w.walk(v, ti, 0)
	}
	return alloc(ti.size, ti.noscan) + w.walk(v, ti, 0) // boxed in the interface
}

// info returns t's cached information, working it out on first use. Types are published only
// once complete, so a reader never sees one half built.
func (s *sizer) info(t reflect.Type) *typeInfo {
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
func (s *sizer) build(t reflect.Type, building map[reflect.Type]*typeInfo) *typeInfo {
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
		if shared(t) {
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
func (s *sizer) buildFields(ti *typeInfo, t reflect.Type, building map[reflect.Type]*typeInfo) {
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
func (s *sizer) cached(t reflect.Type) (*typeInfo, bool) {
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
	s    *sizer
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
