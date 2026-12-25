package welcome

import (
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// Who is welcomed (ADR 0037): a member who can take part, so at the join, or once they accepted the
// server's rules where Discord asks for that first.

const (
	// maxRecent welcomes at most in recentFor.
	maxRecent = 10
	recentFor = 10 * time.Minute
)

// joined reports whether m, who just joined, can take part already.
func joined(m *discord.Member) bool { return !m.User.Bot && !m.Pending }

// accepted reports whether the update from old to cur is m accepting the rules. An old that wasn't
// cached (zero) tells nothing: the member may have been here for years.
func accepted(old, cur *discord.Member) bool {
	return old.User.ID != 0 && old.Pending && joined(cur)
}

// verdict is what recent says of a welcome.
type verdict int

const (
	verdictPost verdict = iota
	verdictAgain
	verdictFull
)

// recent is the last welcomes, at most maxRecent. Safe for concurrent use.
type recent struct {
	mu   sync.Mutex
	last []welcomed // oldest first
}

type welcomed struct {
	user snowflake.ID
	at   time.Time
}

// take counts a welcome of user at now, unless they are among the last ones (verdictAgain) or
// maxRecent came within recentFor (verdictFull).
func (r *recent) take(user snowflake.ID, now time.Time) verdict {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last = slices.DeleteFunc(r.last, func(w welcomed) bool { return now.Sub(w.at) >= recentFor })
	switch {
	case slices.ContainsFunc(r.last, func(w welcomed) bool { return w.user == user }):
		return verdictAgain
	case len(r.last) >= maxRecent:
		return verdictFull
	}
	r.last = append(r.last, welcomed{user: user, at: now})
	return verdictPost
}

// giveBack uncounts user's welcome, which was never sent.
func (r *recent) giveBack(user snowflake.ID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last = slices.DeleteFunc(r.last, func(w welcomed) bool { return w.user == user })
}
