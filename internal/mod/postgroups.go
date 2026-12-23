package mod

import (
	"cmp"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// The posts of native cases (ADR 0025 §9): another bot can ban hundreds in a minute, each with a case,
// but not each with a post.

const (
	// groupSpan is how long a group counts, from its first case.
	groupSpan = time.Minute
	// groupPosts is how many cases of a group have a post of their own.
	groupPosts = 5
	// maxGroups is how many moderators' groups there are at once; the others share one per action.
	maxGroups = 64
)

type groupKey struct {
	moderator snowflake.ID
	action    string
}

// postGroup counts one moderator's cases of one action, from the first within groupSpan.
type postGroup struct {
	action      string
	ends        time.Time
	posts       int // cases with a post of their own
	cases       int // the rest, numbered first to last
	first, last int
}

// postGroups are the groups counting. The zero value is ready; it is safe for concurrent use.
type postGroups struct {
	mu sync.Mutex
	m  map[groupKey]*postGroup
}

// own reports whether the case has a post of its own, else counts it in its group.
func (g *postGroups) own(moderator snowflake.ID, action string, number int, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	k := groupKey{moderator: moderator, action: action}
	e, ok := g.m[k]
	if !ok && len(g.m) >= maxGroups {
		k.moderator = 0
		e, ok = g.m[k]
	}
	if !ok {
		e = &postGroup{action: action, ends: now.Add(groupSpan)}
		if g.m == nil {
			g.m = map[groupKey]*postGroup{}
		}
		g.m[k] = e
	}
	if e.posts < groupPosts {
		e.posts++
		return true
	}
	if e.cases == 0 {
		e.first, e.last = number, number
	}
	e.cases++
	e.first, e.last = min(e.first, number), max(e.last, number)
	return false
}

// take removes the groups that ended by now, or all, and returns those with cases left to post, by
// their first.
func (g *postGroups) take(now time.Time, all bool) []postGroup {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []postGroup
	for k, e := range g.m {
		if !all && now.Before(e.ends) {
			continue
		}
		delete(g.m, k)
		if e.cases > 0 {
			out = append(out, *e)
		}
	}
	slices.SortFunc(out, func(a, b postGroup) int { return cmp.Compare(a.first, b.first) })
	return out
}
