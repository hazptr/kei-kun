package github

import (
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/extissues"
	"github.com/hazptr/kei-kun/internal/extmatch"
	"github.com/hazptr/kei-kun/internal/extstatus"
)

// The support hints' limits (ADR 0011 §9; docs/github.md#support-hints). The per-thread ones
// are stored (github_hint_threads); the rest are settings (hintWaits), kept
// in memory, so a restart forgets them.
const (
	// maxHintExtensions is how many extensions a message may name and get a hint: three or more
	// read as a list, not a report.
	maxHintExtensions = 2
	// maxThreadHints is how many hints one thread gets in total.
	maxThreadHints = 3
	// maxHintMembers, maxHintMemberPkgs and maxHintChannelPkgs bound the maps: a new entry in a
	// full one drops its oldest hintDropShare-th, the expired ones first among them.
	maxHintMembers     = 10000
	maxHintMemberPkgs  = 10000
	maxHintChannelPkgs = 10000
	hintDropShare      = 10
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

// hintIssue is an issue a hint shows, with the named extensions it is listed under: their
// packages and, in the same order, their display names and, for a fixed issue, their versions, or for
// removed extensions, when they were.
type hintIssue struct {
	issue    extissues.Issue
	pkgs     []string
	names    []string
	versions []string    // nil but for a fixed issue
	removed  []time.Time // nil but for removed extensions
}

// open reports whether h is an open issue of a listed extension: one someone may still fix.
func (h *hintIssue) open() bool { return h.issue.Closed.IsZero() && h.removed == nil }

// known is what hints are made of: the extensions with their issues, and the status updates.
type known struct {
	issues  *extissues.Snapshot
	updates *extstatus.Snapshot
}

// known is what is published now.
func (m *Module) known() known {
	return known{issues: m.issues.Current(), updates: m.updates.Current()}
}

// none reports whether there is nothing to hint at: no catalog yet, or neither an extension nor an update.
func (k known) none() bool {
	return !k.issues.HasCatalog() || k.issues.Len()+k.updates.Len() == 0
}

// namedIn are the extensions text names in k: the listed ones, else those only updates are about, else the
// removed ones.
func (k known) namedIn(text string) []extstatus.Named {
	if named := k.updates.Find(k.issues, text); len(named) > 0 {
		return k.withGone(named)
	}
	return goneNames(k.issues.Gone().Find(text))
}

// screenedIn is namedIn for the lines of a screen.
func (k known) screenedIn(lines []string) []extstatus.Named {
	if named := k.updates.Screen(k.issues, lines); len(named) > 0 {
		return k.withGone(named)
	}
	return goneNames(k.issues.Gone().Screen(lines))
}

// withGone is named with the removed extensions that have a name typed for an update, for their issues.
func (k known) withGone(named []extstatus.Named) []extstatus.Named {
	for i := range named {
		n := &named[i]
		if n.Listed {
			continue
		}
		for _, p := range k.issues.Gone().Find(n.Name) {
			if r, _ := k.issues.Removed(p); extmatch.Key(r.Name) == extmatch.Key(n.Name) && !slices.Contains(n.Pkgs, p) {
				n.Pkgs = append(n.Pkgs, p)
			}
		}
	}
	return named
}

// goneNames are pkgs, removed extensions.
func goneNames(pkgs []string) []extstatus.Named {
	out := make([]extstatus.Named, len(pkgs))
	for i, p := range pkgs {
		out[i].Pkgs = []string{p}
	}
	return out
}

// decides reports whether text alone decides on a hint, its image left unread: it names a listed extension,
// one an update is about, or a removed one with an issue to show.
func (k known) decides(text string) bool {
	return len(k.updates.Find(k.issues, text)) > 0 || len(aboutPkgs(k.issues, k.issues.Gone().Find(text))) > 0
}

// packages are the packages of named.
func packages(named []extstatus.Named) []string {
	var out []string
	for i := range named {
		out = append(out, named[i].Pkgs...)
	}
	return out
}

// hintUpdate is a status update a hint tells of, and the names of the extensions it is told for.
type hintUpdate struct {
	id    string
	names []string
}

// key is what the limits count u as. An update holds back as an open issue does.
func (u *hintUpdate) key() hintPkg { return hintPkg{pkg: "update:" + u.id, open: true} }

// updatesOf are the updates about named, each once.
func updatesOf(named []extstatus.Named) []hintUpdate {
	var out []hintUpdate
	for i := range named {
		n := &named[i]
		if n.Update == nil {
			continue
		}
		at := slices.IndexFunc(out, func(u hintUpdate) bool { return u.id == n.Update.ID })
		if at < 0 {
			at = len(out)
			out = append(out, hintUpdate{id: n.Update.ID})
		}
		out[at].names = append(out[at].names, n.Name)
	}
	return out
}

// updateKeys are what the limits count updates as.
func updateKeys(updates []hintUpdate) []hintPkg {
	out := make([]hintPkg, len(updates))
	for i := range updates {
		out[i] = updates[i].key()
	}
	return out
}

// keepUpdates are those of updates whose key is in keys.
func keepUpdates(updates []hintUpdate, keys []hintPkg) []hintUpdate {
	return slices.DeleteFunc(slices.Clone(updates), func(u hintUpdate) bool { return !slices.Contains(keys, u.key()) })
}

// pickIssues are the issues s lists under pkgs (§9 step 3), each once: the open ones, then the site
// problems, then the fixed ones, or those of removed extensions, which are never named beside listed ones;
// of each group the open first, newest updated, then the newest closing (a tie keeps the order of pkgs, then
// of each extension's top), at most maxHintIssues in all. So an extension with an open issue is never shown
// with closed ones alone. Pure.
func pickIssues(s *extissues.Snapshot, pkgs []string) []hintIssue {
	var open, site, fixed, removed []hintIssue
	add := func(list *[]hintIssue, it *extissues.Issue, pkg, name string) *hintIssue {
		h := listIssue(list, it)
		h.pkgs, h.names = append(h.pkgs, pkg), append(h.names, name)
		return h
	}
	for _, p := range pkgs {
		e, _ := s.Extension(p) // one it doesn't hold has no issues
		for i := range e.Issues.Top {
			list := &open
			if e.Issues.Top[i].Site {
				list = &site
			}
			add(list, &e.Issues.Top[i], p, e.Name)
		}
		for i := range e.Site {
			add(&site, &e.Site[i], p, e.Name)
		}
		for i := range e.Fixed {
			h := add(&fixed, &e.Fixed[i], p, e.Name)
			h.versions = append(h.versions, e.Version)
		}
		r, _ := s.Removed(p)
		for i := range r.Issues {
			h := add(&removed, &r.Issues[i], p, r.Name)
			h.removed = append(h.removed, r.At)
		}
	}
	for _, list := range [][]hintIssue{open, site, fixed, removed} {
		slices.SortStableFunc(list, newestFirst)
	}
	out := slices.Concat(open, site, fixed, removed)
	return out[:min(len(out), maxHintIssues)]
}

// newestFirst orders open issues by their update, then closed ones by their closing.
func newestFirst(a, b hintIssue) int {
	x, y := &a.issue, &b.issue
	switch {
	case x.Closed.IsZero() && y.Closed.IsZero():
		return y.Updated.Compare(x.Updated)
	case x.Closed.IsZero():
		return -1
	case y.Closed.IsZero():
		return 1
	}
	return y.Closed.Compare(x.Closed)
}

// listIssue is it's entry in list, added when it has none.
func listIssue(list *[]hintIssue, it *extissues.Issue) *hintIssue {
	i := slices.IndexFunc(*list, func(h hintIssue) bool { return h.issue.Key == it.Key && h.issue.Number == it.Number })
	if i < 0 {
		i = len(*list)
		*list = append(*list, hintIssue{issue: *it})
	}
	return &(*list)[i]
}

// hintPkg is an extension a hint is about, and whether with an open issue: one with only closed issues, or
// removed, holds back only its like. Or it is a status update (hintUpdate.key).
type hintPkg struct {
	pkg  string
	open bool
}

// aboutPkgs are pkgs as a hint would show them from s, without those that have no issue. Pure.
func aboutPkgs(s *extissues.Snapshot, pkgs []string) []hintPkg {
	out := make([]hintPkg, 0, len(pkgs))
	for _, p := range pkgs {
		e, _ := s.Extension(p)
		r, _ := s.Removed(p)
		if len(e.Issues.Top)+len(e.Site)+len(e.Fixed)+len(r.Issues) > 0 {
			out = append(out, hintPkg{p, len(e.Issues.Top) > 0})
		}
	}
	return out
}

// pkgNames are the packages of pkgs.
func pkgNames(pkgs []hintPkg) []string {
	out := make([]string, len(pkgs))
	for i := range pkgs {
		out[i] = pkgs[i].pkg
	}
	return out
}

// hintedPkgs are the extensions issues, open ones first, show at least one issue for, in order of
// first appearance, and for each the configured repository of its first issue: what a hint counts
// against (the per-member and per-thread extension limits) and stores. Pure.
func hintedPkgs(issues []hintIssue) (pkgs []hintPkg, repos []string) {
	for i := range issues {
		for _, p := range issues[i].pkgs {
			if !slices.ContainsFunc(pkgs, func(h hintPkg) bool { return h.pkg == p }) {
				pkgs, repos = append(pkgs, hintPkg{p, issues[i].open()}), append(repos, issues[i].issue.Key)
			}
		}
	}
	return pkgs, repos
}

// memberPkg is a member hinted about an extension.
type memberPkg struct {
	member snowflake.ID
	hintPkg
}

// channelPkg is a channel with a hint about an extension.
type channelPkg struct {
	channel snowflake.ID
	hintPkg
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
// each call, so a changed setting holds for the hints already given.
type hintLimits struct {
	mu          sync.Mutex
	members     lastHints[snowflake.ID]
	memberPkgs  lastHints[memberPkg]
	channelPkgs lastHints[channelPkg]
	trial       bool // the last call was in trial
}

func newHintLimits() *hintLimits {
	return &hintLimits{
		members:     lastHints[snowflake.ID]{limit: maxHintMembers, at: map[snowflake.ID]hintTimes{}},
		memberPkgs:  lastHints[memberPkg]{limit: maxHintMemberPkgs, at: map[memberPkg]hintTimes{}},
		channelPkgs: lastHints[channelPkg]{limit: maxHintChannelPkgs, at: map[channelPkg]hintTimes{}},
	}
}

// mayAdmit returns the extensions of pkgs a hint by author in ch could still be about at now,
// counting nothing: those past the waits of the member and, outside a thread, of the channel. None
// while the member's own wait runs. A hint with only fixed issues of an extension doesn't hold back one
// with an open issue. So a message the limits would refuse costs no database read.
func (l *hintLimits) mayAdmit(ch, author snowflake.ID, pkgs []hintPkg, thread bool, w hintWaits, now time.Time) []hintPkg {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.free(ch, author, pkgs, thread, w, now)
}

// admit takes the limits for a hint by author in ch about pkgs at now: false, counting nothing,
// when mayAdmit would no longer admit every one of pkgs (another message was admitted meanwhile).
func (l *hintLimits) admit(ch, author snowflake.ID, pkgs []hintPkg, thread bool, w hintWaits, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(pkgs) == 0 || len(l.free(ch, author, pkgs, thread, w, now)) != len(pkgs) {
		return false
	}
	l.members.put(author, now)
	for _, p := range pkgs {
		l.memberPkgs.put(memberPkg{author, p}, now)
		if !thread {
			l.channelPkgs.put(channelPkg{ch, p}, now)
		}
	}
	return true
}

// unsent gives back what admit took at at for a hint that went out to no one, unless a later
// hint took its place: the hint before it counts again, which a wait raised meanwhile may reach.
func (l *hintLimits) unsent(ch, author snowflake.ID, pkgs []hintPkg, thread bool, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.members.undo(author, at)
	l.undo(ch, author, pkgs, thread, at)
}

// untold is unsent for pkgs that dropped out of a hint that was sent.
func (l *hintLimits) untold(ch, author snowflake.ID, pkgs []hintPkg, thread bool, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.undo(ch, author, pkgs, thread, at)
}

// undo takes pkgs back. l.mu must be held.
func (l *hintLimits) undo(ch, author snowflake.ID, pkgs []hintPkg, thread bool, at time.Time) {
	for _, p := range pkgs {
		l.memberPkgs.undo(memberPkg{author, p}, at)
		if !thread {
			l.channelPkgs.undo(channelPkg{ch, p}, at)
		}
	}
}

// free is mayAdmit. The first call after trial forgets every entry: a would-be hint holds back no
// real one. l.mu must be held.
func (l *hintLimits) free(ch, author snowflake.ID, pkgs []hintPkg, thread bool, w hintWaits, now time.Time) []hintPkg {
	if l.trial && !w.trial {
		clear(l.members.at)
		clear(l.memberPkgs.at)
		clear(l.channelPkgs.at)
	}
	l.trial = w.trial
	if l.members.held(author, w.member, now) {
		return nil
	}
	held := func(p hintPkg) bool {
		return l.memberPkgs.held(memberPkg{author, p}, w.memberPkg, now) ||
			(!thread && l.channelPkgs.held(channelPkg{ch, p}, w.channelPkg, now))
	}
	return slices.DeleteFunc(slices.Clone(pkgs), func(p hintPkg) bool {
		return held(hintPkg{p.pkg, true}) || (!p.open && held(p))
	})
}

// hintTimes are when a key last had a hint, and the one before it (zero: none known), which counts
// again should the last go out to no one.
type hintTimes struct{ last, before time.Time }

// lastHints are the hint times of at most limit keys.
type lastHints[K comparable] struct {
	limit int
	at    map[K]hintTimes
}

// held reports whether k had a hint less than wait before now; with no wait, never.
func (l *lastHints[K]) held(k K, wait time.Duration, now time.Time) bool {
	t, ok := l.at[k]
	return ok && wait > 0 && now.Sub(t.last) < wait
}

// put records a hint for k at now, making room for a new key in a full map.
func (l *lastHints[K]) put(k K, now time.Time) {
	t, ok := l.at[k]
	if !ok && len(l.at) >= l.limit {
		l.dropOldest()
	}
	l.at[k] = hintTimes{last: now, before: t.last}
}

// dropOldest drops the hintDropShare-th of the limit with the oldest hints, at least one. A batch,
// so that a map that stays full is sorted once per batch of new keys, not for each.
func (l *lastHints[K]) dropOldest() {
	type entry struct {
		key  K
		last time.Time
	}
	entries := make([]entry, 0, len(l.at))
	for k, t := range l.at {
		entries = append(entries, entry{k, t.last})
	}
	slices.SortFunc(entries, func(a, b entry) int { return a.last.Compare(b.last) })
	for _, e := range entries[:max(1, l.limit/hintDropShare)] {
		delete(l.at, e.key)
	}
}

// undo takes back the hint given for k at at: the last, or the one before it.
func (l *lastHints[K]) undo(k K, at time.Time) {
	t, ok := l.at[k]
	switch {
	case !ok:
	case t.last.Equal(at) && t.before.IsZero():
		delete(l.at, k)
	case t.last.Equal(at):
		l.at[k] = hintTimes{last: t.before}
	case t.before.Equal(at):
		l.at[k] = hintTimes{last: t.last}
	}
}
