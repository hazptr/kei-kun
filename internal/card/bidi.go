package card

import (
	"slices"

	"github.com/go-text/typesetting/unicodedata"
	"golang.org/x/text/unicode/bidi"
)

// The order in which mixed text reads: Unicode's bidirectional algorithm (UAX #9) for a line of text. The
// typesetting library orders runs by their direction alone, which puts a number after right-to-left
// words on their wrong side in a left-to-right line. Characters that set a direction count as they
// do in Discord's apps, or the picture would say something else than the message.

// object is the class of a picture or bar in a text: neutral, like an emoji.
const object = rune(0xfffc)

// maxDepth is how deep directions are set inside each other.
const maxDepth = 125

// opens reports the start of an isolate: text whose direction is its own.
func opens(c bidi.Class) bool { return c == bidi.LRI || c == bidi.RLI || c == bidi.FSI }

// rightToLeft reports the direction of a text by its classes: its first letter's outside isolates (P2, P3).
func rightToLeft(text []bidi.Class) bool {
	depth := 0
	for _, c := range text {
		switch {
		case opens(c):
			depth++
		case c == bidi.PDI:
			depth = max(depth-1, 0) // one that ends nothing doesn't count
		case depth > 0:
		case c == bidi.L:
			return false
		case c == bidi.R, c == bidi.AL:
			return true
		}
	}
	return false
}

func classOf(r rune) bidi.Class {
	p, _ := bidi.LookupRune(r)
	return p.Class()
}

func classes(text []rune) []bidi.Class {
	out := make([]bidi.Class, len(text))
	for i, r := range text {
		out[i] = classOf(r)
	}
	return out
}

// levels are the embedding levels of text, whose lines run right to left if rtl: odd ones run right to
// left, and an even one inside them (a number, a foreign word) left to right again.
func levels(text []rune, rtl bool) []uint8 {
	e := newEmbedding(text, rtl)
	level := slices.Clone(e.level)
	for _, sequence := range e.sequences() {
		e.resolve(sequence, level)
	}
	for i, out := range e.out {
		switch {
		case classOf(text[i]) == bidi.S: // a tab parts what is beside it (L1)
			level[i] = e.base
		case out: // what sets directions goes with what is before it
			level[i] = e.base
			if i > 0 {
				level[i] = level[i-1]
			}
		}
	}
	return level
}

// embedding is a line whose explicit directions are read (X1 to X9).
type embedding struct {
	base  uint8
	text  []rune
	class []bidi.Class
	level []uint8
	out   []bool // takes no part
	match []int  // the end of the isolate that opens here, its start where it ends; -1 without one
}

// state is a direction set in the line.
type state struct {
	level    uint8
	override bidi.Class // ON for none
	isolate  bool
}

func newEmbedding(text []rune, rtl bool) *embedding {
	n := len(text)
	e := &embedding{text: text, class: classes(text), level: make([]uint8, n), out: make([]bool, n), match: make([]int, n)}
	if rtl {
		e.base = 1
	}
	var open []int
	for i := range text {
		e.match[i] = -1
		if opens(e.class[i]) {
			open = append(open, i)
		} else if k := len(open); e.class[i] == bidi.PDI && k > 0 {
			e.match[i], e.match[open[k-1]] = open[k-1], i
			open = open[:k-1]
		}
	}
	w := walk{embedding: e, stack: []state{{level: e.base, override: bidi.ON}}}
	for i := range text {
		w.step(i)
	}
	return e
}

// walk is the way through a line with the directions set so far, and how many more of them were too deep.
type walk struct {
	*embedding
	stack                []state
	deepIsolates, deeper int
}

func (w *walk) top() *state { return &w.stack[len(w.stack)-1] }

// step gives the character at i its level.
func (w *walk) step(i int) {
	c := w.class[i]
	switch {
	case opens(c):
		w.take(i)
		rtl := c == bidi.RLI || c == bidi.FSI && rightToLeft(w.inside(i))
		w.push(rtl, bidi.ON, true)
	case c == bidi.PDI:
		w.close(w.match[i] >= 0)
		w.take(i)
	case c == bidi.LRE, c == bidi.RLE:
		w.out[i] = true
		w.push(c == bidi.RLE, bidi.ON, false)
	case c == bidi.LRO:
		w.out[i] = true
		w.push(false, bidi.L, false)
	case c == bidi.RLO:
		w.out[i] = true
		w.push(true, bidi.R, false)
	case c == bidi.PDF:
		w.out[i] = true
		switch {
		case w.deepIsolates > 0:
		case w.deeper > 0:
			w.deeper--
		case !w.top().isolate && len(w.stack) > 1:
			w.stack = w.stack[:len(w.stack)-1]
		}
	case c == bidi.BN:
		w.out[i] = true
	default:
		w.take(i)
	}
}

// inside are the classes in the isolate that opens at i.
func (w *walk) inside(i int) []bidi.Class {
	if end := w.match[i]; end > i {
		return w.class[i+1 : end]
	}
	return w.class[i+1:]
}

// take sets the character at i in the direction around it.
func (w *walk) take(i int) {
	w.level[i] = w.top().level
	switch {
	case w.top().override != bidi.ON:
		w.class[i] = w.top().override
	case opens(w.class[i]), w.class[i] == bidi.PDI, w.class[i] == bidi.B, w.class[i] == bidi.S, w.class[i] == bidi.WS:
		w.class[i] = bidi.ON
	}
}

// push sets a direction.
func (w *walk) push(rtl bool, override bidi.Class, isolate bool) {
	next := w.top().level + 1
	if (next%2 == 1) != rtl {
		next++
	}
	if next <= maxDepth && w.deepIsolates == 0 && w.deeper == 0 {
		w.stack = append(w.stack, state{next, override, isolate})
		return
	}
	if isolate {
		w.deepIsolates++
	} else if w.deepIsolates == 0 {
		w.deeper++
	}
}

// close ends an isolate and what was set in it, if one is open.
func (w *walk) close(matched bool) {
	if w.deepIsolates > 0 {
		w.deepIsolates--
		return
	}
	if !matched {
		return
	}
	w.deeper = 0
	for !w.top().isolate {
		w.stack = w.stack[:len(w.stack)-1]
	}
	w.stack = w.stack[:len(w.stack)-1]
}

// sequences are the characters that are ordered together: runs of a level, going on after an isolate in
// them (BD13).
func (e *embedding) sequences() [][]int {
	var out [][]int
	paused := map[int]int{} // the sequence that goes on at an isolate's end
	last, now := -1, 0
	for i := range e.text {
		if e.out[i] {
			continue
		}
		if start := e.match[i]; last < 0 || e.level[last] != e.level[i] || start >= 0 && start < i && last == start {
			if n, ok := paused[i]; ok {
				now = n
			} else {
				now = len(out)
				out = append(out, nil)
			}
		}
		out[now] = append(out[now], i)
		if end := e.match[i]; end > i {
			paused[end] = now
		}
		last = i
	}
	return out
}

// around is the direction a sequence meets at its start or end: that of the higher level of its own and that
// of the character next to i in steps of step, the line's at its ends.
func (e *embedding) around(i, step int, cut bool) bidi.Class {
	next := e.base
	for at := i + step; !cut && at >= 0 && at < len(e.text); at += step {
		if !e.out[at] {
			next = e.level[at]
			break
		}
	}
	return directionAt(max(next, e.level[i]))
}

func directionAt(level uint8) bidi.Class {
	if level%2 == 1 {
		return bidi.R
	}
	return bidi.L
}

// resolve sets the levels of a sequence in out.
func (e *embedding) resolve(sequence []int, out []uint8) {
	first, last := sequence[0], sequence[len(sequence)-1]
	level := e.level[first]
	o := ordering{
		outer: directionAt(level), start: e.around(first, -1, false),
		end: e.around(last, 1, opens(classOf(e.text[last])) && e.match[last] < 0),
	}
	for _, i := range sequence {
		o.text = append(o.text, e.text[i])
		o.first = append(o.first, classOf(e.text[i]))
		o.class = append(o.class, e.class[i])
	}
	o.weak()
	o.numbers()
	o.brackets()
	o.neutral()
	for n, i := range sequence { // I1, I2
		switch c := o.class[n]; {
		case level%2 == 1 && c != bidi.R, level%2 == 0 && c == bidi.R:
			out[i]++
		case level%2 == 0 && c != bidi.L: // a number
			out[i] += 2
		}
	}
}

// ordering is the work on a sequence: its direction and those it meets at its ends, its characters, and
// their classes at first and now.
type ordering struct {
	outer, start, end bidi.Class
	text              []rune
	first             []bidi.Class
	class             []bidi.Class
}

// weak resolves marks and tells European from Arabic numbers (W1 to W3).
func (o *ordering) weak() {
	before, strong := o.start, o.start
	for i, c := range o.class {
		if c == bidi.NSM {
			c = before
		}
		before = c
		switch c { //nolint:exhaustive // the others stay
		case bidi.L, bidi.R, bidi.AL:
			strong = c
		case bidi.EN:
			if strong == bidi.AL {
				c = bidi.AN
			}
		}
		o.class[i] = c
	}
	for i, c := range o.class {
		if c == bidi.AL {
			o.class[i] = bidi.R
		}
	}
}

// numbers takes separators and signs to the numbers they belong to, and those to the words before
// them in left-to-right text (W4 to W7).
func (o *ordering) numbers() {
	c := o.class
	for i := 1; i+1 < len(c); i++ {
		if (c[i] == bidi.CS || c[i] == bidi.ES && c[i-1] == bidi.EN) && c[i-1] == c[i+1] && (c[i-1] == bidi.EN || c[i-1] == bidi.AN) {
			c[i] = c[i-1]
		}
	}
	o.signs()
	strong := o.start
	for i := range c {
		switch c[i] { //nolint:exhaustive // the others stay
		case bidi.ES, bidi.CS:
			c[i] = bidi.ON
		case bidi.L, bidi.R:
			strong = c[i]
		case bidi.EN:
			if strong == bidi.L {
				c[i] = bidi.L
			}
		}
	}
}

// signs takes a row of signs such as "$" or "%" to the number beside it (W5).
func (o *ordering) signs() {
	c := o.class
	for i := 0; i < len(c); i++ {
		if c[i] != bidi.ET {
			continue
		}
		end := i
		for end < len(c) && c[end] == bidi.ET {
			end++
		}
		to := bidi.ON
		if i > 0 && c[i-1] == bidi.EN || end < len(c) && c[end] == bidi.EN {
			to = bidi.EN
		}
		for ; i < end; i++ {
			c[i] = to
		}
	}
}

// side is the direction a class counts for among neutrals, ON for a neutral.
func side(c bidi.Class) bidi.Class {
	if c == bidi.EN || c == bidi.AN {
		return bidi.R
	}
	return c
}

// maxOpen is how many open brackets the algorithm follows.
const maxOpen = 63

// pairs are the pairs of brackets, by where they open.
func (o *ordering) pairs() [][2]int {
	type opened struct {
		closer rune
		at     int
	}
	var open []opened
	var out [][2]int
	for i, r := range o.text {
		p, _ := bidi.LookupRune(r)
		if !p.IsBracket() || o.class[i] != bidi.ON {
			continue
		}
		if p.IsOpeningBracket() {
			if len(open) == maxOpen {
				break
			}
			closer, _ := unicodedata.LookupMirrorChar(r)
			open = append(open, opened{sameBracket(closer), i})
			continue
		}
		for j := len(open) - 1; j >= 0; j-- {
			if open[j].closer == sameBracket(r) {
				out = append(out, [2]int{open[j].at, i})
				open = open[:j]
				break
			}
		}
	}
	slices.SortFunc(out, func(a, b [2]int) int { return a[0] - b[0] })
	return out
}

// sameBracket is one of the two characters the angle bracket has.
func sameBracket(r rune) rune {
	if r == 0x232a {
		return 0x3009
	}
	return r
}

// brackets gives both brackets of a pair one direction: the sequence's when it is in them, else that
// of the text in them if the text before runs that way too (N0).
func (o *ordering) brackets() {
	for _, p := range o.pairs() {
		found := o.within(p)
		if found == bidi.ON {
			continue
		}
		if found != o.outer && o.before(p[0]) != found {
			found = o.outer
		}
		for _, at := range p {
			o.class[at] = found
			for i := at + 1; i < len(o.class) && o.first[i] == bidi.NSM; i++ {
				o.class[i] = found
			}
		}
	}
}

// within is the direction of the text in a pair of brackets: the sequence's when that is in them, else the
// other, ON without any.
func (o *ordering) within(pair [2]int) bidi.Class {
	found := bidi.ON
	for i := pair[0] + 1; i < pair[1] && found != o.outer; i++ {
		if s := side(o.class[i]); s == bidi.L || s == bidi.R {
			found = s
		}
	}
	return found
}

// before is the direction of the text before i.
func (o *ordering) before(i int) bidi.Class {
	for i--; i >= 0; i-- {
		if s := side(o.class[i]); s == bidi.L || s == bidi.R {
			return s
		}
	}
	return o.start
}

// neutral gives neutrals the direction of the text on both sides, the sequence's between two different
// ones (N1, N2).
func (o *ordering) neutral() {
	before := o.start
	for i := 0; i < len(o.class); i++ {
		if o.class[i] != bidi.ON {
			before = side(o.class[i])
			continue
		}
		end := i
		for end < len(o.class) && o.class[end] == bidi.ON {
			end++
		}
		after := o.end
		if end < len(o.class) {
			after = side(o.class[end])
		}
		to := o.outer
		if before == after {
			to = before
		}
		for ; i < end; i++ {
			o.class[i] = to
		}
		i--
	}
}

// visual orders items from left to right by their levels, the highest turned first (L2).
func visual[T any](items []T, level func(*T) uint8) {
	top := uint8(0)
	for i := range items {
		top = max(top, level(&items[i]))
	}
	for l := top; l > 0; l-- {
		for i := 0; i < len(items); i++ {
			from := i
			for i < len(items) && level(&items[i]) >= l {
				i++
			}
			slices.Reverse(items[from:i])
		}
	}
}
