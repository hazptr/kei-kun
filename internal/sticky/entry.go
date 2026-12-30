package sticky

import (
	"slices"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// A sticky in memory and the decision when it needs work (ADR 0024 §1), without Discord, the
// database or a clock: time is a parameter.

const (
	// minInterval is the least time between two posts in one channel, whatever the sticky's
	// fields: at most six posts and deletes a minute, a tenth of what Discord allows a channel.
	minInterval = 10 * time.Second
	// shortLived is a copy deleted within this long of its post: the wait before the next one
	// doubles each time, up to maxHold.
	shortLived = 10 * time.Minute
	maxHold    = time.Hour
	// maxGone bounds the deletes remembered while an item runs.
	maxGone = 200
)

// posted is what is in the channel, as the row has it. IDs of 0 are none.
type posted struct {
	message snowflake.ID // the copy
	shown   string       // the sum of the body it shows
	at      time.Time    // when the bot last posted; zero for never
	old     snowflake.ID // the copy it replaced, not deleted yet
	// after and match are an open post: one that may have reached Discord, to be looked for among
	// the messages after after by its match.
	after snowflake.ID
	match string
}

// none reports whether nothing is posted, nor may be.
func (p *posted) none() bool { return p.message == 0 && p.old == 0 && p.after == 0 }

// definition is a sticky as staff made it.
type definition struct {
	fields
	channel              snowflake.ID
	sum                  string // of the body
	deleted              bool   // removed on the dashboard, its copies not yet
	createdBy, updatedBy *snowflake.ID
	createdAt, updatedAt time.Time
}

// entry is one sticky with its channel's state. Module.mu guards it.
type entry struct {
	definition
	posted   posted
	unsynced bool // the row has another posted: a write failed

	// The channel below the copy: the messages that count (Module.counts) since it, when the last
	// came, its ID, and the newest message of anyone.
	counted       int
	lastCounted   time.Time
	newestCounted snowflake.ID
	newest        snowflake.ID
	// check: messages or deletes may have been missed; read the channel before deciding.
	check bool

	queued bool           // an item is queued or running
	gone   []snowflake.ID // messages deleted while one was
	// nonce is the last post's that wasn't confirmed, and nonceSum its body: posted again soon, the
	// same body under the same nonce is one message.
	nonce, nonceSum string
	// short counts copies deleted soon after their post, in a row: one that stood until the next
	// replaced it ends the row. No post before hold.
	short int
	hold  time.Time

	fails   int // failed items in a row
	retryAt time.Time
	problem *problem
}

// wanted reports whether the sticky should be in its channel.
func (e *entry) wanted() bool { return e.enabled && !e.deleted }

// buried reports whether any message came after the copy.
func (e *entry) buried() bool { return e.newest > e.posted.message }

// onMessage notes a message in the channel; counts is whether it moves the sticky (Module.counts).
func (e *entry) onMessage(id snowflake.ID, counts bool, now time.Time) {
	e.newest = max(e.newest, id)
	if !counts || id <= e.posted.message {
		return
	}
	e.counted++
	e.lastCounted = now
	e.newestCounted = max(e.newestCounted, id)
}

// isMember reports whether m is a member's message: by no bot, webhook or Discord's own
// account. Discord's notices of what a member did (a join, a boost, a pin) are that member's and
// count: they bury the sticky as well.
func isMember(m *discord.Message) bool {
	return !m.Author.Bot && !m.Author.System && m.WebhookID == nil
}

// isOwn reports whether m is the bot's (self) and no sticky: stickies are the only silent messages
// it posts, so a copy is told before its ID is known.
func isOwn(m *discord.Message, self snowflake.ID) bool {
	return m.Author.ID == self && !m.Flags.Has(discord.MessageFlagSuppressNotifications)
}

// onDelete notes deleted messages: the copy among them is gone.
func (e *entry) onDelete(ids []snowflake.ID, now time.Time) {
	if e.queued { // the item may be posting: its message's ID isn't known yet
		e.gone = append(e.gone, ids...)
		if n := len(e.gone) - maxGone; n > 0 {
			e.gone = slices.Delete(e.gone, 0, n)
		}
	}
	if e.posted.message != 0 && slices.Contains(ids, e.posted.message) {
		e.lost(now)
	}
}

// lost forgets the copy, which someone deleted: the next one waits for the quiet time, and for
// twice as long each time copies in a row are deleted soon after their post (a bot or a member
// clearing the channel).
func (e *entry) lost(now time.Time) {
	if now.Sub(e.posted.at) < shortLived {
		e.short++
	} else {
		e.short = 1
	}
	e.hold = now.Add(min(e.quiet<<min(e.short-1, 10), maxHold))
	e.posted.message, e.posted.shown, e.unsynced = 0, "", true
}

// place records the copy id showing sum, posted at at in place of the one before, which becomes
// the old one.
func (e *entry) place(id snowflake.ID, sum string, at, now time.Time) {
	if e.posted.message != id {
		if e.posted.message != 0 { // it stood until now
			e.short = 0
		}
		e.posted.old = e.posted.message
	}
	e.posted.message, e.posted.shown, e.posted.at = id, sum, at
	e.posted.after, e.posted.match, e.nonce, e.nonceSum = 0, "", "", ""
	e.counted, e.hold = 0, time.Time{}
	if e.newestCounted > id { // written while the bot posted
		e.counted = 1
	}
	if slices.Contains(e.gone, id) {
		e.lost(now)
	}
}

// postAt is when the sticky is due to be posted (again): ok is false when it needn't be.
// Without a copy at once, or after hold; with an outdated one that messages buried at once; after
// every messages; or once the channel has been quiet for quiet since the last one. Never within
// minInterval of the last post. A channel that never goes quiet has a message at least each
// quiet, so every bounds the wait at quiet times every.
func (e *entry) postAt() (at time.Time, ok bool) {
	switch {
	case e.posted.message == 0:
		at = e.hold
	case e.posted.shown != e.sum && e.buried(), e.counted >= e.every:
	case e.counted > 0:
		at = e.lastCounted.Add(e.quiet)
	default:
		return time.Time{}, false
	}
	if floor := e.posted.at.Add(minInterval); !e.posted.at.IsZero() && at.Before(floor) {
		at = floor
	}
	return at, true
}

// due reports whether the sticky needs an item at now; cached is whether its channel exists.
func (e *entry) due(now time.Time, cached bool) bool {
	switch {
	case e.queued || now.Before(e.retryAt):
		return false
	case !e.wanted():
		return e.deleted || !e.posted.none() || e.unsynced
	case !cached:
		return false
	case e.unsynced, e.posted.old != 0, e.posted.after != 0, e.check && e.posted.message != 0:
		return true
	case e.posted.message != 0 && e.posted.shown != e.sum && !e.buried():
		return true
	}
	at, ok := e.postAt()
	return ok && !now.Before(at)
}

// stateOff is state while the feature is Off: one switched off, no copy of it left, is done.
func (e *entry) stateOff() State {
	if !e.enabled && e.posted.none() {
		return StateOff
	}
	return StateFeatureOff
}

// state is what the dashboard shows of the sticky: cached is whether its channel exists, shadow and off
// whether the feature is in Shadow or Off.
func (e *entry) state(cached, shadow, off bool) State {
	switch {
	case off:
		return e.stateOff()
	case shadow && e.enabled:
		return StateShadow
	case !e.enabled && (shadow || e.posted.none()):
		return StateOff
	case !e.enabled:
		return StateRemoving
	case !cached:
		return StateNoChannel
	case e.problem != nil && e.problem.definite:
		return StateFailed
	case e.problem != nil:
		return StateRetrying
	case e.posted.message == 0 || e.posted.shown != e.sum:
		return StatePending
	}
	return StatePosted
}
