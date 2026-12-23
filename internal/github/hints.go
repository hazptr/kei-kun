package github

import (
	"maps"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extmatch"
)

// The support hints' limits (ADR 0011 §9; docs/github.md#support-hints). The per-thread ones
// are stored (github_hint_threads, github_hint_dismissals); the rest are settings (hintWaits), kept
// in memory, so a restart forgets them.
const (
	// maxHintExtensions is how many extensions a message may name and get a hint: three or more
	// read as a list, not a report.
	maxHintExtensions = 2
	// maxThreadHints is how many hints one thread gets in total.
	maxThreadHints = 3
	// maxHintMembers, maxHintMemberPkgs and maxHintChannelPkgs bound the maps: past them, expired
	// entries are dropped; a hint whose entries still find no room isn't given.
	maxHintMembers     = 10000
	maxHintMemberPkgs  = 10000
	maxHintChannelPkgs = 10000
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

// channelPkg is a channel with a hint about an extension.
type channelPkg struct {
	channel snowflake.ID
	pkg     string
}

// hintWaits are the settings the in-memory limits apply: the waits after a hint (0 none), and
// whether hints are only logged (Module.trialHints).
type hintWaits struct {
	member, memberPkg, channelPkg time.Duration
	trial                         bool
}

// hintWaits are s's.
func (m *Module) hintWaits(s *Settings) hintWaits {
	return hintWaits{
		member: s.HintWaitMember, memberPkg: s.HintWaitMemberPkg, channelPkg: s.HintWaitChannelPkg, trial: m.trialHints(s),
	}
}

// hintLimits are the hints' in-memory limits (§9): when each member was last hinted, each member
// about each extension, and each channel, threads aside, about each extension. The waits come with
// each call, so a changed setting holds for the hints already given. Staff never trigger hints, so
// no one is exempt.
type hintLimits struct {
	mu          sync.Mutex
	members     lastHints[snowflake.ID]
	memberPkgs  lastHints[memberPkg]
	channelPkgs lastHints[channelPkg]
	trial       bool // the last call was in trial
}

func newHintLimits() *hintLimits {
	return &hintLimits{
		members:     lastHints[snowflake.ID]{limit: maxHintMembers, at: map[snowflake.ID]time.Time{}},
		memberPkgs:  lastHints[memberPkg]{limit: maxHintMemberPkgs, at: map[memberPkg]time.Time{}},
		channelPkgs: lastHints[channelPkg]{limit: maxHintChannelPkgs, at: map[channelPkg]time.Time{}},
	}
}

// mayAdmit returns the extensions of pkgs a hint by author in ch could still be about at now,
// counting nothing: those past the waits of the member and, outside a thread, of the channel. None
// when the member's own wait runs or a map has no room for the hint, so a message the limits would
// refuse costs no database read.
func (l *hintLimits) mayAdmit(ch, author snowflake.ID, pkgs []string, thread bool, w hintWaits, now time.Time) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.free(ch, author, pkgs, thread, w, now)
}

// admit takes the limits for a hint by author in ch about pkgs at now: false, counting nothing,
// when mayAdmit would no longer admit every one of pkgs (a message took the room meanwhile).
func (l *hintLimits) admit(ch, author snowflake.ID, pkgs []string, thread bool, w hintWaits, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(pkgs) == 0 || len(l.free(ch, author, pkgs, thread, w, now)) != len(pkgs) {
		return false
	}
	l.members.at[author] = now
	for _, p := range pkgs {
		l.memberPkgs.at[memberPkg{author, p}] = now
		if !thread {
			l.channelPkgs.at[channelPkg{ch, p}] = now
		}
	}
	return true
}

// unsent gives back what admit took at at for a hint that went out to no one, unless a later
// hint took its place.
func (l *hintLimits) unsent(ch, author snowflake.ID, pkgs []string, thread bool, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.members.undo(author, at)
	for _, p := range pkgs {
		l.memberPkgs.undo(memberPkg{author, p}, at)
		if !thread {
			l.channelPkgs.undo(channelPkg{ch, p}, at)
		}
	}
}

// free is mayAdmit. The first call after trial forgets every entry: a would-be hint holds back no
// real one. l.mu must be held.
func (l *hintLimits) free(ch, author snowflake.ID, pkgs []string, thread bool, w hintWaits, now time.Time) []string {
	if l.trial && !w.trial {
		clear(l.members.at)
		clear(l.memberPkgs.at)
		clear(l.channelPkgs.at)
	}
	l.trial = w.trial
	if l.members.held(author, w.member, now) {
		return nil
	}
	var out []string
	var byMember []memberPkg
	var byChannel []channelPkg
	for _, p := range pkgs {
		mp, cp := memberPkg{author, p}, channelPkg{ch, p}
		if l.memberPkgs.held(mp, w.memberPkg, now) || (!thread && l.channelPkgs.held(cp, w.channelPkg, now)) {
			continue
		}
		out, byMember = append(out, p), append(byMember, mp)
		if !thread {
			byChannel = append(byChannel, cp)
		}
	}
	if !l.members.room([]snowflake.ID{author}, w.member, now) || !l.memberPkgs.room(byMember, w.memberPkg, now) ||
		!l.channelPkgs.room(byChannel, w.channelPkg, now) {
		return nil
	}
	return out
}

// lastHints is when each key last had a hint, for at most limit keys.
type lastHints[K comparable] struct {
	limit int
	at    map[K]time.Time
}

// held reports whether k had a hint less than wait before now.
func (l *lastHints[K]) held(k K, wait time.Duration, now time.Time) bool {
	t, ok := l.at[k]
	return ok && now.Sub(t) < wait
}

// room reports whether keys fit, dropping the entries past wait when they don't.
func (l *lastHints[K]) room(keys []K, wait time.Duration, now time.Time) bool {
	if l.fits(keys) {
		return true
	}
	maps.DeleteFunc(l.at, func(_ K, t time.Time) bool { return now.Sub(t) >= wait })
	return l.fits(keys)
}

// fits reports whether keys, those not held yet added, are within the limit.
func (l *lastHints[K]) fits(keys []K) bool {
	n := len(l.at)
	for _, k := range keys {
		if _, ok := l.at[k]; !ok {
			n++
		}
	}
	return n <= l.limit
}

// undo drops k's entry if it is the hint given at at.
func (l *lastHints[K]) undo(k K, at time.Time) {
	if t, ok := l.at[k]; ok && t.Equal(at) {
		delete(l.at, k)
	}
}
