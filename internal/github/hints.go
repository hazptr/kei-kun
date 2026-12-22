package github

import (
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extmatch"
)

// The support hints' limits (ADR 0011 §9; docs/github.md#support-hints). The per-thread ones
// are stored (github_hint_threads, github_hint_dismissals); the rest are in memory, so a restart
// forgets them.
const (
	// maxHintExtensions is how many extensions a message may name and get a hint: three or more
	// read as a list, not a report.
	maxHintExtensions = 2
	// maxThreadHints is how many hints one thread gets in total.
	maxThreadHints = 3
	// memberHints hints per memberHintWindow per member, across channels.
	memberHints      = 3
	memberHintWindow = time.Hour
	// memberPkgEvery is how often one member may be hinted about the same extension.
	memberPkgEvery = 6 * time.Hour
	// channelHintEvery is a channel's hint limit outside threads.
	channelHintEvery = 2 * time.Minute
	// maxHintMembers, maxHintMemberPkgs and maxHintChannels bound the maps: past them, expired
	// entries are dropped; a member, extension or channel that still finds no room gets no hint.
	maxHintMembers    = 10000
	maxHintMemberPkgs = 10000
	maxHintChannels   = 1000
	// maxTrialShown is how many would-be hints health shows in trial.
	maxTrialShown = 5
)

// issueURLPattern is a link to a GitHub issue or pull request of any repository: a message
// with one already points at an issue (§9 step 4).
var issueURLPattern = regexp.MustCompile(`(?i:https?://(?:www\.)?github\.com)/[A-Za-z0-9-]+/[A-Za-z0-9._-]+/(?:issues|pull)/[0-9]+`)

// pointsAtIssue reports whether content already points at an issue (§9 step 4): a link to an
// issue or pull request of any GitHub repository, found in the raw content (inside code and
// quotes too), or a reference (§6 syntax) to one of repos, whether or not the index holds it.
// Pure.
func pointsAtIssue(content string, repos refRepos) bool {
	return issueURLPattern.MatchString(content) || len(findRefs(content, repos)) > 0
}

// hintText is the text a hint matches extension names in (§9 step 1): content without §6's
// skipped text, after threadName, the name of the forum post the message starts ("" for any
// other message). Pure.
func hintText(content, threadName string) string {
	text := extmatch.SkipText(content)
	if threadName != "" {
		text = threadName + "\n" + text
	}
	return text
}

// hintIssue is an open issue a hint shows, with the named extensions it is listed under: their
// packages and, in the same order, their display names.
type hintIssue struct {
	issue extissues.Issue
	pkgs  []string
	names []string
}

// pickIssues are the open issues s lists under pkgs (§9 step 3), each once, newest updated
// first (a tie keeps the order of pkgs, then of each extension's top), at most maxHintIssues.
// Pure.
func pickIssues(s *extissues.Snapshot, pkgs []string) []hintIssue {
	var out []hintIssue
	for _, p := range pkgs {
		e, _ := s.Extension(p) // one it doesn't hold has no issues
		for _, it := range e.Issues.Top {
			i := slices.IndexFunc(out, func(h hintIssue) bool { return h.issue.Key == it.Key && h.issue.Number == it.Number })
			if i < 0 {
				i = len(out)
				out = append(out, hintIssue{issue: it})
			}
			out[i].pkgs, out[i].names = append(out[i].pkgs, p), append(out[i].names, e.Name)
		}
	}
	slices.SortStableFunc(out, func(a, b hintIssue) int { return b.issue.Updated.Compare(a.issue.Updated) })
	return out[:min(len(out), maxHintIssues)]
}

// hintedPkgs are the extensions issues show at least one issue for, in order of first
// appearance, and for each the configured repository of its first issue: what a hint counts
// against (the per-member and per-thread extension limits) and stores. Pure.
func hintedPkgs(issues []hintIssue) (pkgs, repos []string) {
	for i := range issues {
		for _, p := range issues[i].pkgs {
			if !slices.Contains(pkgs, p) {
				pkgs, repos = append(pkgs, p), append(repos, issues[i].issue.Key)
			}
		}
	}
	return pkgs, repos
}

// withoutPkgs is pkgs less those in drop.
func withoutPkgs(pkgs, drop []string) []string {
	return slices.DeleteFunc(slices.Clone(pkgs), func(p string) bool { return slices.Contains(drop, p) })
}

// memberPkg is a member hinted about an extension.
type memberPkg struct {
	member snowflake.ID
	pkg    string
}

// hintLimits are the hints' in-memory limits (§9): per member (memberHints an hour, each
// extension once per memberPkgEvery) and per channel outside threads (one per
// channelHintEvery). Staff never trigger hints, so no one is exempt.
type hintLimits struct {
	mu         sync.Mutex
	members    map[snowflake.ID][]time.Time // each member's hints in the window, oldest first
	memberPkgs map[memberPkg]time.Time      // when each member was last hinted about each extension
	channels   map[snowflake.ID]time.Time   // each channel's last hint, threads aside
}

func newHintLimits() *hintLimits {
	return &hintLimits{
		members: map[snowflake.ID][]time.Time{}, memberPkgs: map[memberPkg]time.Time{}, channels: map[snowflake.ID]time.Time{},
	}
}

// mayAdmit returns the extensions of pkgs a hint by author in ch could still be about at now,
// counting nothing: those the member wasn't hinted about within memberPkgEvery. None when the
// member is at memberHints, ch, outside a thread, had a hint within channelHintEvery, or a map
// has no room for the hint (expired entries are dropped to make it), so a message the limits
// would refuse costs no database read.
func (l *hintLimits) mayAdmit(ch, author snowflake.ID, pkgs []string, thread bool, now time.Time) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.ready(ch, author, thread, now) {
		return nil
	}
	pkgs = slices.DeleteFunc(slices.Clone(pkgs), func(p string) bool { return !l.freshPkg(author, p, now) })
	if len(pkgs) == 0 || !l.roomForMember(author, now) || !l.roomForPkgs(len(pkgs), now) ||
		(!thread && !l.roomForChannel(ch, now)) {
		return nil
	}
	return pkgs
}

// admit takes the limits for a hint by author in ch about pkgs at now: false, counting nothing,
// when mayAdmit would no longer admit every one of pkgs (a message took the room meanwhile) or
// a map has no room.
func (l *hintLimits) admit(ch, author snowflake.ID, pkgs []string, thread bool, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(pkgs) == 0 || !l.ready(ch, author, thread, now) {
		return false
	}
	for _, p := range pkgs {
		if !l.freshPkg(author, p, now) {
			return false
		}
	}
	if !l.roomForMember(author, now) || !l.roomForPkgs(len(pkgs), now) || (!thread && !l.roomForChannel(ch, now)) {
		return false
	}
	l.members[author] = append(recentHints(l.members[author], now), now)
	for _, p := range pkgs {
		l.memberPkgs[memberPkg{author, p}] = now
	}
	if !thread {
		l.channels[ch] = now
	}
	return true
}

// unsent gives back what admit took at at for a hint that went out to no one, unless a later
// hint took its place.
func (l *hintLimits) unsent(ch, author snowflake.ID, pkgs []string, thread bool, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if times := l.members[author]; len(times) > 0 {
		if i := slices.IndexFunc(times, at.Equal); i >= 0 {
			l.members[author] = slices.Delete(times, i, i+1)
		}
	}
	for _, p := range pkgs {
		if t, ok := l.memberPkgs[memberPkg{author, p}]; ok && t.Equal(at) {
			delete(l.memberPkgs, memberPkg{author, p})
		}
	}
	if t, ok := l.channels[ch]; !thread && ok && t.Equal(at) {
		delete(l.channels, ch)
	}
}

// ready reports whether author is under memberHints and ch, outside a thread, is past its
// channel limit at now. l.mu must be held.
func (l *hintLimits) ready(ch, author snowflake.ID, thread bool, now time.Time) bool {
	if len(recentHints(l.members[author], now)) >= memberHints {
		return false
	}
	if t, ok := l.channels[ch]; !thread && ok && now.Sub(t) < channelHintEvery {
		return false
	}
	return true
}

// freshPkg reports whether author wasn't hinted about pkg within memberPkgEvery. l.mu must be
// held.
func (l *hintLimits) freshPkg(author snowflake.ID, pkg string, now time.Time) bool {
	t, ok := l.memberPkgs[memberPkg{author, pkg}]
	return !ok || now.Sub(t) >= memberPkgEvery
}

// recentHints is times within memberHintWindow before now.
func recentHints(times []time.Time, now time.Time) []time.Time {
	i := 0
	for i < len(times) && now.Sub(times[i]) >= memberHintWindow {
		i++
	}
	return times[i:]
}

// roomForMember reports whether author is tracked or one more member fits, dropping those with
// nothing in the window when full. l.mu must be held.
func (l *hintLimits) roomForMember(author snowflake.ID, now time.Time) bool {
	if _, ok := l.members[author]; ok || len(l.members) < maxHintMembers {
		return true
	}
	for id, times := range l.members {
		if len(recentHints(times, now)) == 0 {
			delete(l.members, id)
		}
	}
	return len(l.members) < maxHintMembers
}

// roomForPkgs reports whether n more member-extension entries fit, dropping expired ones when
// full. l.mu must be held.
func (l *hintLimits) roomForPkgs(n int, now time.Time) bool {
	if len(l.memberPkgs)+n <= maxHintMemberPkgs {
		return true
	}
	for k, t := range l.memberPkgs {
		if now.Sub(t) >= memberPkgEvery {
			delete(l.memberPkgs, k)
		}
	}
	return len(l.memberPkgs)+n <= maxHintMemberPkgs
}

// roomForChannel reports whether ch is tracked or one more channel fits, dropping expired ones
// when full. l.mu must be held.
func (l *hintLimits) roomForChannel(ch snowflake.ID, now time.Time) bool {
	if _, ok := l.channels[ch]; ok || len(l.channels) < maxHintChannels {
		return true
	}
	for id, t := range l.channels {
		if now.Sub(t) >= channelHintEvery {
			delete(l.channels, id)
		}
	}
	return len(l.channels) < maxHintChannels
}
