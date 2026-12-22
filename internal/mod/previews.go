package mod

import (
	"crypto/rand"
	"encoding/hex"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// The previews waiting for their Delete (ADR 0025 §5).
const (
	maxPreviews = 50 // the oldest makes room; at most MaxPurge IDs each, some 200 KB together
	previewAge  = 10 * time.Minute
)

// preview is a purge its moderator was shown.
type preview struct {
	token  string
	member snowflake.ID
	plan   purgePlan
	until  time.Time
}

// previewStore holds the previews. It lives in memory: after a restart a preview is expired.
type previewStore struct {
	mu   sync.Mutex
	list []preview // oldest first
}

// put keeps plan for member and returns the token that takes it.
func (s *previewStore) put(member snowflake.ID, plan purgePlan, now time.Time) string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails (crypto/rand)
	token := hex.EncodeToString(b[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	s.list = slices.DeleteFunc(s.list, func(p preview) bool { return !now.Before(p.until) })
	if len(s.list) == maxPreviews {
		s.list = slices.Delete(s.list, 0, 1)
	}
	s.list = append(s.list, preview{token: token, member: member, plan: plan, until: now.Add(previewAge)})
	return token
}

// take gives token's plan once, to the member it was shown and in its channel; another's try leaves
// it there.
func (s *previewStore) take(token string, member, channel snowflake.ID, now time.Time) (purgePlan, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.list, func(p preview) bool {
		return p.token == token && p.member == member && p.plan.channel == channel && now.Before(p.until)
	})
	if i < 0 {
		return purgePlan{}, false
	}
	plan := s.list[i].plan
	s.list = slices.Delete(s.list, i, i+1)
	return plan, true
}
