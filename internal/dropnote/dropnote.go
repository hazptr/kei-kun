// Package dropnote collects drops of protected work into periods, so that a module can tell
// staff once per period whom and what it dropped (ADR 0014, the G5 and G17 amendment). A period
// opens at the first drop and closes a minute after the last, or 10 minutes after it opened,
// never sooner than 10 minutes after the previous report nor before an optional hold; Close
// ends it at once, for shutdown. Subjects are deduplicated and bounded, counts are kept per
// kind. A leaf: the standard library and snowflake only.
package dropnote

import (
	"cmp"
	"log/slog"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

const (
	// Quiet is how long after its last drop a period closes (the minute health stays Degraded
	// after a drop).
	Quiet = time.Minute
	// MaxSpan is how long after it opened a period closes, however close its drops are.
	MaxSpan = 10 * time.Minute
	// Spacing is the least time between two reports of one Period.
	Spacing = 10 * time.Minute
	// MaxSubjects is how many distinct subjects a period holds; past it Report.Capped is set.
	MaxSubjects = 10_000
	// Listed is how many subjects a report lists.
	Listed = 100
)

// Options configures a Period.
type Options struct {
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// OnClose gets each period the timer closes, on the timer's goroutine without the Period's
	// lock. It must not block: it may only hand work off, and Close waits for a call in
	// progress. It must not call Close on its own Period, which would wait for it forever. nil:
	// no timer, only Close ends a period.
	OnClose func(Report)
	// Hold, if set, is a time before which the timer doesn't close a period (actionq: the
	// pending global reset); a zero or past time holds nothing. It is called under the Period's
	// lock and must not call back into it.
	Hold func() time.Time
	// Log gets a panic in OnClose; nil discards it.
	Log *slog.Logger
}

// Report is what one period held when it closed.
type Report struct {
	Since, Last time.Time        // the period's first and last drop
	Subjects    []snowflake.ID   // the first Listed subjects still held, in the order first dropped
	Distinct    int              // subjects still held, at most MaxSubjects
	Capped      bool             // a subject went unstored at the cap: Distinct is a lower bound
	Units       map[string]int64 // units dropped per kind, subjects or not, forgotten ones included
}

// Period collects drops into periods, one open at a time. It is safe for concurrent use.
type Period struct {
	now     func() time.Time
	onClose func(Report)
	hold    func() time.Time
	log     *slog.Logger
	// beforeReport, if set, runs between a timer taking its report and OnClose (tests).
	beforeReport func()

	// firing is held by a timer from taking its report to OnClose returning, and by Close
	// before mu, so a Close that finds no period open knows the timer's report was delivered.
	// Note never takes it.
	firing   sync.Mutex
	mu       sync.Mutex
	open     bool
	seq      uint64 // the open (or last) period's number; a timer is armed for one
	since    time.Time
	last     time.Time
	reported time.Time // the previous report's close time, zero before the first
	subjects map[snowflake.ID]uint32
	order    uint32 // the next subject's order
	capped   bool
	units    map[string]int64
	timer    *time.Timer // the open period's, stopped when it closes
	timers   int         // timers armed and not yet fired or stopped, for tests
}

// NewPeriod returns a Period with none open.
func NewPeriod(o Options) *Period {
	p := &Period{now: o.Now, onClose: o.OnClose, hold: o.Hold, log: o.Log}
	if p.now == nil {
		p.now = time.Now
	}
	if p.log == nil {
		p.log = slog.New(slog.DiscardHandler)
	}
	return p
}

// Note records units dropped of kind (an event name, a drop reason), for subject (0: none).
// Kinds must come from a fixed set: each is a key of Report.Units, which nothing else bounds.
// It takes the period's own lock and never blocks; the first Note of a period arms its timer.
func (p *Period) Note(kind string, units int64, subject snowflake.ID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	if !p.open {
		p.open = true
		p.seq++
		p.since, p.last = now, now
		p.subjects = make(map[snowflake.ID]uint32)
		p.units = make(map[string]int64)
		p.order, p.capped = 0, false
		if p.onClose != nil {
			p.armLocked(now)
		}
	}
	p.last = now
	p.units[kind] += units
	if subject == 0 {
		return
	}
	if _, ok := p.subjects[subject]; ok {
		return
	}
	if len(p.subjects) >= MaxSubjects {
		p.capped = true
		return
	}
	p.subjects[subject] = p.order
	p.order++
}

// Recheck re-arms the open period's timer for its close time as now known, for a Hold that
// moved earlier (actionq: a paused route that stopped holding): the timer was set for the later
// one. A timer that has already fired is left to do it: due reads the hold again and re-arms.
// It takes the period's own lock and never blocks; a no-op with no period open or no OnClose.
func (p *Period) Recheck() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.open || p.onClose == nil || p.timer == nil || !p.timer.Stop() {
		return
	}
	p.timers--
	p.armLocked(p.now())
}

// Forget takes subject off the open period: a later item for it was admitted.
func (p *Period) Forget(subject snowflake.ID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.open {
		delete(p.subjects, subject)
	}
}

// Close ends an open period now, whatever the spacing or Hold, and returns its report, false
// if none was open. A timer armed for it then reports nothing. A timer that has already taken
// its period's report is waited for until its OnClose returns, so once Close returns every
// drop noted before it is in its report or in one OnClose got. For shutdown.
func (p *Period) Close() (Report, bool) {
	p.firing.Lock()
	defer p.firing.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.open {
		return Report{}, false
	}
	return p.takeLocked(p.now()), true
}

// closeAtLocked is when the open period may close: the earlier of Quiet after its last drop and
// MaxSpan after it opened, but no sooner than Spacing after the previous report nor before Hold.
func (p *Period) closeAtLocked() time.Time {
	at := p.last.Add(Quiet)
	if capAt := p.since.Add(MaxSpan); capAt.Before(at) {
		at = capAt
	}
	if !p.reported.IsZero() {
		at = later(at, p.reported.Add(Spacing))
	}
	if p.hold != nil {
		at = later(at, p.hold())
	}
	return at
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// armLocked starts a timer for the open period's close time as now known.
func (p *Period) armLocked(now time.Time) {
	seq := p.seq
	p.startLocked(p.closeAtLocked().Sub(now), seq)
}

func (p *Period) startLocked(d time.Duration, seq uint64) {
	p.timers++
	p.timer = time.AfterFunc(d, func() { p.fire(seq) })
}

// fire is the timer of period seq: it closes the period if its close time has passed, else
// re-arms for it. A timer for a period already closed (one that fired as Close stopped it)
// does nothing. It holds firing from taking the report until OnClose returns, for Close.
func (p *Period) fire(seq uint64) {
	p.firing.Lock()
	defer p.firing.Unlock()
	r, ok := p.due(seq)
	if !ok {
		return
	}
	if p.beforeReport != nil {
		p.beforeReport()
	}
	p.report(r)
}

// due takes period seq's report if its close time has passed, else re-arms its timer. A panic
// in Now or Hold is logged and the timer re-armed for Quiet later, so the period still closes
// once they recover (or at Close).
func (p *Period) due(seq uint64) (r Report, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.timers--
	if !p.open || p.seq != seq {
		return Report{}, false
	}
	defer func() {
		if v := recover(); v != nil {
			p.log.Error("drop period timer panicked", slog.Any("panic", v), slog.String("stack", string(debug.Stack())))
			p.startLocked(Quiet, seq)
			r, ok = Report{}, false
		}
	}()
	now := p.now()
	if now.Before(p.closeAtLocked()) {
		p.armLocked(now)
		return Report{}, false
	}
	return p.takeLocked(now), true
}

// report runs OnClose, recovering and logging a panic.
func (p *Period) report(r Report) {
	defer func() {
		if v := recover(); v != nil {
			p.log.Error("drop report panicked", slog.Any("panic", v), slog.String("stack", string(debug.Stack())))
		}
	}()
	p.onClose(r)
}

// takeLocked closes the open period at now and returns its report. Its maps go with the report
// or are dropped; the next period starts new ones.
func (p *Period) takeLocked(now time.Time) Report {
	type held struct {
		id    snowflake.ID
		order uint32
	}
	all := make([]held, 0, len(p.subjects))
	for id, o := range p.subjects {
		all = append(all, held{id, o})
	}
	slices.SortFunc(all, func(a, b held) int { return cmp.Compare(a.order, b.order) })
	listed := make([]snowflake.ID, 0, min(len(all), Listed))
	for _, h := range all[:min(len(all), Listed)] {
		listed = append(listed, h.id)
	}
	r := Report{
		Since: p.since, Last: p.last,
		Subjects: listed, Distinct: len(p.subjects), Capped: p.capped,
		Units: p.units,
	}
	if p.timer != nil && p.timer.Stop() {
		p.timers--
	}
	p.timer = nil
	p.open = false
	p.reported = now
	p.subjects, p.units = nil, nil
	return r
}
