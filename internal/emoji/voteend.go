package emoji

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"

	"github.com/hazptr/kei-kun/internal/core"
)

// What a vote does once it is over (ADR 0022 §14), by a job: its final count is read, its winners are added and
// its poll is deleted, in that order, each stored before the next begins, so that a restart goes on where the
// last run ended.

const (
	// addWithin is how long after its end a vote adds emoji by itself; past it that is for staff.
	addWithin = 24 * time.Hour
	// The waits between two tries grow with the time since the vote's end, within these.
	minPace, maxPace = countEvery, time.Hour
	// addAgain is the least wait after an add without a clear answer or refused for the moment.
	addAgain = time.Minute
	// stuckAfter is how long after a vote's end what still fails is a problem for health.
	stuckAfter = 10 * time.Minute
)

// pace is the wait before the next try, since after the vote's end.
func pace(since time.Duration) time.Duration { return min(max(since/4, minPace), maxPace) }

// ending is what holds up the end of the votes, for health.
type ending struct {
	mu   sync.Mutex
	list []core.Problem
}

func (e *ending) set(list []core.Problem) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.list = list
}

func (e *ending) problems() []core.Problem {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.list)
}

// held is what a vote waits for: the zero value for nothing.
type held struct {
	wait    time.Duration
	problem core.Msg // zero while its poll runs
}

// endStep is one round of the job that ends the votes.
func (m *Module) endStep(ctx context.Context) (time.Duration, error) {
	if m.self.ID() == 0 {
		return identityWait, nil
	}
	ids, err := m.suggestions.open(ctx)
	if err != nil {
		return 0, err
	}
	wait := tidyEvery
	var problems []core.Problem
	for _, id := range ids {
		v, ok, err := m.suggestions.vote(ctx, id)
		if err != nil {
			return 0, err
		}
		if !ok {
			continue
		}
		h, err := m.endVote(ctx, &v)
		if err != nil {
			if ctx.Err() != nil {
				return 0, fmt.Errorf("end emoji vote %d: %w", id, err)
			}
			m.log.ErrorContext(ctx, "end emoji vote", slog.Int64("vote", id), slog.Any("err", err))
		}
		if h.wait > 0 {
			wait = min(wait, h.wait)
		}
		if now := m.now(); h.problem.ID != "" && now.Sub(v.ends) >= stuckAfter {
			problems = append(problems, core.Problem{State: core.StateDegraded, Text: h.problem, Retry: now.Add(h.wait)})
		}
	}
	m.ending.set(problems)
	return wait, nil
}

// endVote does what is left to do with v, and reports what it waits for. An error comes with what it held up.
func (m *Module) endVote(ctx context.Context, v *vote) (held, error) {
	now := m.now()
	if !v.final && now.Before(v.ends) {
		return held{wait: v.ends.Sub(now)}, nil
	}
	again := pace(now.Sub(v.ends))
	if !v.final {
		there, err := m.count(ctx, v)
		if err != nil || there && !v.final {
			return held{again, msgHealthVoteNotCounted()}, err
		}
		if !there {
			return held{}, nil
		}
	}
	if v.adding {
		wait, err := m.addWinners(ctx, v)
		if err != nil || wait > 0 {
			return held{max(wait, again), msgHealthVoteNotAdded()}, err
		}
	}
	if v.deletePoll && !v.pollDeleted {
		if gone, err := m.deletePoll(ctx, v); err != nil || !gone {
			return held{again, msgHealthPollNotDeleted()}, err
		}
	}
	return held{}, nil
}

// count reads v's poll and v again, final once Discord's count is; false when the poll was deleted, and v with it.
func (m *Module) count(ctx context.Context, v *vote) (bool, error) {
	if _, err := m.look(ctx, v); err != nil { // why it can't be read it logs
		return false, err
	}
	next, ok, err := m.suggestions.vote(ctx, v.id)
	if err != nil || !ok {
		return false, err
	}
	*v = next
	return true, nil
}

// deletePoll deletes the poll of v, which is over; false when that has to be tried again.
func (m *Module) deletePoll(ctx context.Context, v *vote) (bool, error) {
	cctx, cancel := context.WithTimeout(ctx, createTimeout)
	defer cancel()
	if err := m.rest.DeleteMessage(v.channel, v.message, rest.WithCtx(cctx)); err != nil && !pollGone(err) {
		m.log.WarnContext(ctx, "delete the poll of an emoji vote", slog.Int64("vote", v.id), slog.Any("err", err))
		return false, nil
	}
	m.log.InfoContext(ctx, "poll of an emoji vote deleted", slog.Int64("vote", v.id))
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleBudget)
	defer cancel()
	return true, m.suggestions.setPollDeleted(sctx, v.id)
}

// byVotes sorts candidates, most votes first.
func byVotes(a, b candidate) int { return cmp.Compare(b.votes, a.votes) }

// ranked are the first n of list by votes, most first, without those that have none; and those left out as they
// are tied over the last places.
func ranked(list []candidate, n int) (winners, tied []candidate) {
	list = slices.DeleteFunc(slices.Clone(list), func(c candidate) bool { return c.votes == 0 })
	slices.SortStableFunc(list, byVotes)
	if n <= 0 || len(list) <= n {
		return list[:min(max(n, 0), len(list))], nil
	}
	if list[n-1].votes != list[n].votes {
		return list[:n], nil
	}
	at := func(c candidate) bool { return c.votes == list[n].votes }
	from := slices.IndexFunc(list, at)
	to := from + 1
	for to < len(list) && at(list[to]) {
		to++
	}
	return list[:from], list[from:to]
}

// addWinners adds the winners of v that are neither added nor refused, and returns the wait before what is left
// is tried again; none once the vote adds no more.
func (m *Module) addWinners(ctx context.Context, v *vote) (time.Duration, error) {
	winners := slices.DeleteFunc(slices.Clone(v.candidates), func(c candidate) bool { return !c.wins })
	if m.now().Sub(v.ends) >= addWithin {
		if err := m.suggestions.setRefusal(ctx, refusalLate, idsOf(winners)...); err != nil {
			return 0, err
		}
		winners = nil
	}
	slices.SortStableFunc(winners, byVotes)
	for i := range winners {
		if wait, err := m.addWinnerOf(ctx, v, winners[i].id); err != nil || wait > 0 {
			return wait, err
		}
	}
	return 0, m.suggestions.endAdding(ctx, v.id)
}

// addWinnerOf adds the winner id of v, one at a time with what staff do, and returns the wait before it is tried
// again, the others with it.
func (m *Module) addWinnerOf(ctx context.Context, v *vote, id int64) (time.Duration, error) {
	if err := m.voting.Acquire(ctx, 1); err != nil {
		return 0, fmt.Errorf("wait for the votes: %w", err)
	}
	defer m.voting.Release(1)
	now, _, err := m.suggestions.vote(ctx, v.id)
	if err != nil {
		return 0, err
	}
	i := slices.IndexFunc(now.candidates, func(c candidate) bool { return c.id == id })
	if i < 0 || now.candidates[i].added || now.candidates[i].refusal != "" { // i < 0: its member's data was deleted
		return 0, nil
	}
	made, ref := m.madeSince(ctx, now.candidates[i].name, v.ends)
	if made != nil {
		err = m.suggestions.setAdded(ctx, id)
		if err != nil {
			return 0, err
		}
		m.added(ctx, Actor{ID: m.self.ID(), Via: ViaVote}, KindVote, *made) // the mod log may lack it; twice is better than never
		return 0, nil
	}
	if ref.Kind == 0 {
		_, ref, err = m.addStored(ctx, Actor{ID: m.self.ID(), Via: ViaVote}, id, "")
	}
	switch {
	case err != nil, ref.Kind == 0, ref.Kind == NotFound:
		return 0, err
	case ref.again():
		m.log.WarnContext(ctx, "emoji of a vote not added yet", slog.Int64("vote", v.id), slog.Int64("suggestion", id), slog.String("why", ref.Msg.English()))
		return max(addAgain, ref.Until.Sub(m.now())), nil
	}
	m.log.InfoContext(ctx, "emoji of a vote refused", slog.Int64("vote", v.id), slog.Int64("suggestion", id), slog.String("why", ref.Msg.English()))
	return 0, m.suggestions.setRefusal(ctx, refusalCode(ref.Msg), id)
}

// madeSince is the server's emoji of that name which the bot made since a vote's end: an add whose answer or
// record was lost. Nil without one.
func (m *Module) madeSince(ctx context.Context, name string, end time.Time) (*discord.Emoji, Refusal) {
	if until := m.pausedUntil(); !until.IsZero() {
		return nil, Refusal{Kind: Paused, Msg: msgPaused(discordTime(until)), Until: until}
	}
	list, ref := m.list(ctx)
	for i := range list {
		if e := &list[i]; e.Name == name && e.Creator != nil && e.Creator.ID == m.self.ID() && !e.ID.Time().Before(end.Add(-clockSlack)) {
			return e, Refusal{}
		}
	}
	return nil, ref
}

// again reports whether an add refused with r may do on another try: Discord or the bot was busy or away, or the
// answer unclear. Any other refusal is about the emoji or the server.
func (r *Refusal) again() bool {
	switch r.Kind {
	case Busy, Unavailable, Paused:
		return true
	default:
		return r.Msg.ID == msgNotAdded().ID || r.Msg.ID == msgOutOfTime().ID
	}
}

// Why a vote didn't add an emoji by itself, as stored.
const (
	refusalName       = "name"
	refusalStatic     = "static"
	refusalAnimated   = "animated"
	refusalSize       = "size"
	refusalPermission = "permission"
	refusalImage      = "image"
	refusalTied       = "tied"
	refusalLate       = "late"
)

// refusalCode is an add's refusal as stored.
func refusalCode(msg core.Msg) string {
	switch msg.ID {
	case msgNameInUse("").ID:
		return refusalName
	case msgNoStaticSlots().ID:
		return refusalStatic
	case msgNoAnimatedSlots().ID:
		return refusalAnimated
	case msgTooLarge().ID:
		return refusalSize
	case msgMissingPermission().ID:
		return refusalPermission
	}
	return refusalImage
}

// refusalText is a stored refusal's text.
func refusalText(code string) core.Msg {
	switch code {
	case refusalName:
		return msgVoteNameTaken()
	case refusalStatic:
		return msgNoStaticSlots()
	case refusalAnimated:
		return msgNoAnimatedSlots()
	case refusalSize:
		return msgTooLarge()
	case refusalPermission:
		return msgMissingPermission()
	case refusalTied:
		return msgVoteTied()
	case refusalLate:
		return msgVoteLate()
	}
	return msgImageRefused()
}
