package modlog

import (
	"container/list"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

const (
	// copyRate is the bytes a minute all downloads together may take.
	copyRate = 200 << 20
	// copyBurst is what may start at once after a quiet time: a file of the largest size.
	copyBurst = maxAttachMaxSize << 20
	// authorQuotaBytes is what one author's files may take in quotaWindow; more are skipped.
	authorQuotaBytes = 50 << 20
	quotaWindow      = time.Hour
	// quotaAuthors is how many authors are counted at once, the oldest forgotten first.
	quotaAuthors = 10_000
)

// byteRate paces downloads to copyRate. The zero value is ready.
type byteRate struct {
	mu   sync.Mutex
	owed time.Time // when everything reserved so far has been paid for
}

// reserve takes n bytes at now and returns how long to wait before downloading them.
func (r *byteRate) reserve(n int64, now time.Time) time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	const burst = time.Duration(int64(time.Minute) * copyBurst / copyRate)
	if quiet := now.Add(-burst); r.owed.Before(quiet) {
		r.owed = quiet
	}
	r.owed = r.owed.Add(time.Duration(float64(n) / copyRate * float64(time.Minute)))
	return max(0, r.owed.Sub(now))
}

// authorQuota counts each author's bytes in a window that starts with their first file.
type authorQuota struct {
	max int

	mu    sync.Mutex
	byID  map[snowflake.ID]*list.Element
	order *list.List // of *authorUse, the oldest window first
}

type authorUse struct {
	id    snowflake.ID
	since time.Time
	bytes int64
}

func newAuthorQuota(maxAuthors int) *authorQuota {
	return &authorQuota{max: maxAuthors, byID: map[snowflake.ID]*list.Element{}, order: list.New()}
}

// take counts n bytes for the author; false, nothing counted, when that is over their quota.
func (q *authorQuota) take(id snowflake.ID, n int64, now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	el, ok := q.byID[id]
	if ok {
		use, _ := el.Value.(*authorUse) // the list holds only these
		if now.Sub(use.since) < quotaWindow {
			if use.bytes+n > authorQuotaBytes {
				return false
			}
			use.bytes += n
			return true
		}
		q.removeLocked(el)
	}
	q.byID[id] = q.order.PushBack(&authorUse{id: id, since: now, bytes: n})
	if q.order.Len() > q.max {
		q.removeLocked(q.order.Front())
	}
	return true
}

func (q *authorQuota) removeLocked(el *list.Element) {
	use, _ := q.order.Remove(el).(*authorUse) // the list holds only these
	delete(q.byID, use.id)
}
