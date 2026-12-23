package mod

import (
	"crypto/rand"
	"encoding/hex"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// The previews waiting for their button (ADR 0025 §5, §8): a purge's Delete, a lockdown's Lock.
const (
	maxPreviews = 50 // of each kind; the oldest makes room. A purge's has at most MaxPurge IDs, some 200 KB together
	previewAge  = 10 * time.Minute
)

// preview is a plan its moderator was shown, in channel.
type preview[T any] struct {
	token   string
	member  snowflake.ID
	channel snowflake.ID
	plan    T
	until   time.Time
}

// previewStore holds the previews. It lives in memory: after a restart a preview is expired.
type previewStore[T any] struct {
	mu   sync.Mutex
	list []preview[T] // oldest first
}

// put keeps plan for member in channel and returns the token that takes it.
func (s *previewStore[T]) put(member, channel snowflake.ID, plan T, now time.Time) string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails (crypto/rand)
	token := hex.EncodeToString(b[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	s.list = slices.DeleteFunc(s.list, func(p preview[T]) bool { return !now.Before(p.until) })
	if len(s.list) == maxPreviews {
		s.list = slices.Delete(s.list, 0, 1)
	}
	s.list = append(s.list, preview[T]{token: token, member: member, channel: channel, plan: plan, until: now.Add(previewAge)})
	return token
}

// take gives token's plan once, to the member it was shown and in its channel; another's try leaves
// it there.
func (s *previewStore[T]) take(token string, member, channel snowflake.ID, now time.Time) (plan T, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.list, func(p preview[T]) bool {
		return p.token == token && p.member == member && p.channel == channel && now.Before(p.until)
	})
	if i < 0 {
		return plan, false
	}
	plan = s.list[i].plan
	s.list = slices.Delete(s.list, i, i+1)
	return plan, true
}
