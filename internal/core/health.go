package core

import (
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// State is a module's overall health.
type State int

const (
	// StateOK is working normally.
	StateOK State = iota
	// StateDegraded is working with losses: events dropped, a dependency slow.
	StateDegraded
	// StateDown is not working.
	StateDown
)

// String names the state for /status and logs.
func (s State) String() string {
	switch s {
	case StateOK:
		return "ok"
	case StateDegraded:
		return "degraded"
	case StateDown:
		return "down"
	default:
		return "unknown"
	}
}

// Health is what a Reporter says about itself (ADR 0003 §1). It has no state of its own:
// the host takes the worst of Problems. Text is raw: the readers escape it.
type Health struct {
	// Problems are what is wrong; nil when OK. Add and AddAll append.
	Problems []Problem
	// Silent lists the setting keys ("github.hints") of the module's inner
	// switches that keep a feature silent while the module is On: it records or logs what it
	// would do and sends nothing (ADR 0020 §1). nil when none.
	Silent []string
	// Groups are the module's figures. Headline and Figure append to the untitled one.
	Groups []Group
	// Queues are the module's queues of side effects (actionq.Queue.Report).
	Queues []QueueHealth
}

// Problem is one thing wrong with a module: what is wrong, in a few words, for a person who runs
// a Discord server, and where to fix it.
type Problem struct {
	State   State     // StateDegraded or StateDown
	Subject Value     // what it is about: a setting, repository, channel, role; nil: the module
	Text    Msg       // "HTTP 404", "Missing permissions"
	Retry   time.Time // the next try or the end of a pause; zero: none
	Fix     *Fix      // where to fix it; nil: nowhere
	// Part is the setting ("github.hints") that turns on the part of the module it is about, so
	// that part's settings show it; "": Fix's setting, or the module as a whole.
	Part string
}

// Fix is where a problem is fixed: the invite link, or a settings group.
type Fix struct {
	Invite string // the invite link, or:
	Join   bool   // with Invite: the link adds the bot to the server; false: it is in, without its commands' scope
	Group  string // a settings group
	Key    string // the group's key; "": the group
}

// FixSetting is the fix in the settings group, at key ("": the group).
func FixSetting(group, key string) *Fix { return &Fix{Group: group, Key: key} }

// Group is a block of figures.
type Group struct {
	Title   Value // nil: the module's own figures, no heading
	State   State // a badge when not OK; no problem by itself
	Figures []Figure
}

// Figure is one labelled value.
type Figure struct {
	Label Msg
	Value Value
	// Headline puts it on the module's row too, at most three a module.
	Headline bool
	// Technical is a figure nobody can act on from the dashboard: it is folded away there.
	Technical bool
}

// QueueHealth is a queue of a module's side effects.
type QueueHealth struct {
	Label    Msg // "Role changes"
	Waiting  int
	Max      int // the bound on Waiting; 0: no single one
	Bytes    Size
	OldestAt time.Time // when the oldest waiting item was queued; zero: none waits
	// Dropped, DroppedProtected (those of Dropped the queue holds a reserve for), Failed and
	// Expired count items since start.
	Dropped, DroppedProtected, Failed, Expired int64
}

// Value is what a figure shows or a problem is about: one of the types below, each rendered by
// /status and the dashboard. Sealed: a new type comes with its rendering on both.
type Value interface{ healthValue() }

// The values, besides Msg (a word or a name; Literal for text from outside).
type (
	// Count is a number.
	Count int64
	// Ratio is N of Of.
	Ratio struct{ N, Of int64 }
	// At is a time, shown relative to the reader's now; the zero time is never.
	At time.Time
	// Link is Text leading to URL.
	Link struct {
		Text Msg
		URL  string
	}
	// ChannelID is a channel, shown by name.
	ChannelID snowflake.ID
	// RoleID is a role, shown by name.
	RoleID snowflake.ID
	// UserID is a member, shown by name.
	UserID snowflake.ID
	// List is several values, none of them a List. NewList bounds one.
	List []Value
)

func (Msg) healthValue()       {}
func (Count) healthValue()     {}
func (Ratio) healthValue()     {}
func (At) healthValue()        {}
func (Link) healthValue()      {}
func (ChannelID) healthValue() {}
func (RoleID) healthValue()    {}
func (UserID) healthValue()    {}
func (List) healthValue()      {}

// Msg is the count as text.
func (c Count) Msg() Msg { return MsgHealthCount(int(c)) }

// Msg is the ratio as text.
func (r Ratio) Msg() Msg { return MsgHealthRatio(int(r.N), int(r.Of)) }

// MaxListed is how many problems, groups or values of one kind a report lists before "and N more".
const MaxListed = 10

// NewList is values as a List: MaxListed, then how many more there are.
func NewList(values []Value) List {
	if len(values) <= MaxListed {
		return values
	}
	return append(List(values[:MaxListed:MaxListed]), MsgHealthMore(len(values)-MaxListed))
}

// Worst is the worst state of h's problems, OK with none.
func (h *Health) Worst() State { return worstOf(h.Problems) }

func worstOf(problems []Problem) State {
	s := StateOK
	for i := range problems {
		s = max(s, problems[i].State)
	}
	return s
}

// Add appends a problem.
func (h *Health) Add(p Problem) { h.Problems = append(h.Problems, p) }

// AddAll appends problems of one kind: MaxListed, then one saying how many more there are, as bad
// as the worst of them and fixed where the first of them is.
func (h *Health) AddAll(problems []Problem) {
	if len(problems) <= MaxListed {
		h.Problems = append(h.Problems, problems...)
		return
	}
	rest := problems[MaxListed:]
	h.Problems = append(h.Problems, problems[:MaxListed]...)
	h.Add(Problem{State: worstOf(rest), Text: MsgHealthMore(len(rest)), Fix: rest[0].Fix})
}

// AddGroups appends groups of one kind: MaxListed, then one titled with how many more there are,
// in the worst of their states.
func (h *Health) AddGroups(groups []Group) {
	if len(groups) <= MaxListed {
		h.Groups = append(h.Groups, groups...)
		return
	}
	rest := groups[MaxListed:]
	worst := StateOK
	for i := range rest {
		worst = max(worst, rest[i].State)
	}
	h.Groups = append(h.Groups, groups[:MaxListed]...)
	h.Groups = append(h.Groups, Group{Title: MsgHealthMore(len(rest)), State: worst})
}

// Headline appends a figure of the module's own that is on its row too. A counter of losses is
// one the module leaves out at zero.
func (h *Health) Headline(label Msg, v Value) { h.own(Figure{Label: label, Value: v, Headline: true}) }

// Figure appends a figure of the module's own to the details.
func (h *Health) Figure(label Msg, v Value) { h.own(Figure{Label: label, Value: v}) }

// Technical appends a count of the module's own that nobody can act on, folded away in the
// details; none at zero (ADR 0032 §4).
func (h *Health) Technical(label Msg, n int64) {
	if n > 0 {
		h.own(Figure{Label: label, Value: Count(n), Technical: true})
	}
}

// own appends f to the untitled group, which comes first.
func (h *Health) own(f Figure) {
	if len(h.Groups) == 0 || h.Groups[0].Title != nil {
		h.Groups = append([]Group{{}}, h.Groups...)
	}
	h.Groups[0].Figures = append(h.Groups[0].Figures, f)
}

// NoStatus is the problem of a report that can't be read. The caller logs why: a database's error
// can name its host, user and database.
func NoStatus() Problem { return Problem{State: StateDegraded, Text: MsgHealthNoStatus()} }

// HostStats is what the host measured for a module since start.
type HostStats struct {
	// Handled counts finished handler, chain step and interaction calls, failed ones too.
	Handled int64
	// Errors counts calls that returned an error.
	Errors int64
	// Panics counts calls that panicked.
	Panics int64
	// Queued is the number of events waiting in the module's shards now.
	Queued int64
	// QueuedBytes is the estimated size of the events the module's shards hold now, the
	// running ones included.
	QueuedBytes int64
	// Dropped counts events dropped because a shard's queue was full.
	Dropped int64
	// DroppedProtected counts the dropped events that weren't message creates, edits or reactions:
	// deletes, member events, audit entries and guild events.
	DroppedProtected int64
	// Discarded counts events still queued when shutdown ran out of time.
	Discarded int64
	// JobRestarts counts job restarts after an error or panic.
	JobRestarts int64
}

// ModuleInfo is what the host's configuration says of a module (host.Config.Modules).
type ModuleInfo struct {
	Label Msg    // its name for people: "Anti-spam"
	Group string // its settings group; "": none
	// Mode is a feature module's mode; "" for a core service, which no mode controls.
	Mode Mode
}

// ModuleHealth is a module's report plus what the host knows and measured.
type ModuleHealth struct {
	Module string
	Label  Msg
	Group  string // its settings group; "": none
	// Mode is a feature module's mode; "" for a core service, which no mode controls.
	Mode Mode
	// State is the worst of Health.Problems.
	State  State
	Health Health
	Host   HostStats
}
