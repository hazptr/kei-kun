package antispam

// ring is a FIFO queue whose buffer grows by doubling as it fills, never past limit. It isn't
// safe for concurrent use; its owner's mutex guards it.
type ring[T any] struct {
	buf   []T
	head  int // index of the oldest item
	n     int
	limit int
}

func newRing[T any](limit int) ring[T] { return ring[T]{limit: limit} }

func (r *ring[T]) len() int { return r.n }

func (r *ring[T]) full() bool { return r.n >= r.limit }

// push appends v. The caller pops first when the ring is full.
func (r *ring[T]) push(v T) {
	if r.n == len(r.buf) {
		r.grow()
	}
	r.buf[(r.head+r.n)%len(r.buf)] = v
	r.n++
}

// front returns the oldest item. The ring must not be empty.
func (r *ring[T]) front() T { return r.buf[r.head] }

// pop removes the oldest item, clearing its slot so it holds no references.
func (r *ring[T]) pop() {
	var zero T
	r.buf[r.head] = zero
	r.head = (r.head + 1) % len(r.buf)
	r.n--
}

func (r *ring[T]) grow() {
	size := min(max(2*len(r.buf), 64), max(r.limit, 1))
	buf := make([]T, size)
	for i := range r.n {
		buf[i] = r.buf[(r.head+i)%len(r.buf)]
	}
	r.buf, r.head = buf, 0
}
