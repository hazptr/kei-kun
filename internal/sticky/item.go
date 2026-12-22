package sticky

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
)

// The Discord work of one channel (ADR 0024 §2): an item brings the channel to its sticky as it is
// when the item runs. It is the only writer of the channel's copy and of what the row says of it.

const (
	queueWorkers = 2
	// queueSize holds an item for every sticky, and for as many deleted ones still to remove.
	queueSize  = 2 * MaxStickies
	queueBytes = 1 << 20
	itemBytes  = 512 // an item is a channel ID and its closures
	// itemTimeout bounds one item; callTimeout each of its at most five calls.
	itemTimeout = time.Minute
	callTimeout = 10 * time.Second
	saveTimeout = 5 * time.Second
	// backlogAge makes health Degraded.
	backlogAge = time.Minute
	// scan is how many messages one read of a channel takes: Discord's most.
	scan = 100
	// scanSlack is how far behind the clock the search for an open post starts at most.
	scanSlack = time.Minute

	// After a failure that may pass the next try waits retryFirst, doubled each time up to
	// retryMax; after a refusal retryMax. Missing permissions are looked for in the caches, which
	// costs no call, every retryMissing.
	retryFirst   = 10 * time.Second
	retryMax     = 10 * time.Minute
	retryMissing = time.Minute

	// routeMessages is the route of every call.
	routeMessages actionq.Route = "messages"
)

var routes = []actionq.Route{routeMessages} //nolint:gochecknoglobals // shared by every item, never written

// queueConfig is the queue's configuration: paused by global and on transient failures. Items don't
// expire: each reads what to do when it runs.
func queueConfig(global actionq.GlobalLimit) actionq.Config {
	return actionq.Config{
		Workers: queueWorkers, MaxItems: queueSize, MaxBytes: queueBytes, Timeout: itemTimeout, Bookkeeping: saveTimeout,
		BacklogDepth: queueSize / 2, BacklogAge: backlogAge, Global: global,
		Pause: actionq.PauseConfig{After: 5, Window: time.Minute, First: 5 * time.Second, Max: time.Minute},
	}
}

// enqueue queues channel's item. Dropped, the next tick queues it again.
func (m *Module) enqueue(ctx context.Context, channel snowflake.ID) {
	idle := func() { m.with(channel, func(e *entry) { e.queued, e.gone = false, nil }) }
	m.queue.Enqueue(ctx, actionq.Item{
		Key: channel, Name: "sticky", Routes: routes, Size: itemBytes,
		Run: func(ctx context.Context) error {
			defer idle() // also on a panic
			it := &item{m: m, channel: channel}
			e, _ := it.entry() // without one run does nothing
			m.finish(ctx, channel, e.updatedAt, it.run(ctx))
			return nil // the failure is the sticky's to show and to retry
		},
		Drop: func() int {
			idle()
			return 0
		},
	})
}

// finish records how channel's item ended and when a failed one is tried again. An item that
// started on another version of the sticky says nothing of this one, which is tried at once.
func (m *Module) finish(ctx context.Context, channel snowflake.ID, version time.Time, err error) {
	if discorderr.Classify(err).Kind == discorderr.Cancelled {
		return // shutdown: the row says what the next start picks up
	}
	var wait time.Duration
	m.with(channel, func(e *entry) {
		if !e.updatedAt.Equal(version) {
			return
		}
		if err == nil {
			e.fails, e.problem, e.retryAt = 0, nil, time.Time{}
			return
		}
		p, ok := errors.AsType[*problem](err)
		if !ok { // the database
			p = &problem{err: err, msg: msgProblemDatabase()}
		}
		switch {
		case errors.Is(err, errMissing):
			wait = retryMissing
		case p.definite:
			wait = retryMax
		default:
			wait = min(retryFirst<<min(e.fails, 10), retryMax)
		}
		e.fails++
		e.problem, e.retryAt = p, m.now().Add(wait)
	})
	if err != nil {
		m.log.WarnContext(ctx, "sticky failed", slog.Uint64("channel", uint64(channel)), slog.Duration("retry_in", wait),
			slog.Any("err", err))
	}
}

// item is one channel's work.
type item struct {
	m       *Module
	channel snowflake.ID
}

// errDone ends an item whose sticky is gone from the database.
var errDone = errors.New("sticky gone")

// run brings the channel to its sticky. The order keeps a crash or a failed call from leaving two
// copies or none: a post is recorded as open before it is sent, so one that landed unrecorded is
// found (find); the old copy is deleted only once the new one is up, and nothing is posted while an
// old one is left.
func (it *item) run(ctx context.Context) error {
	for _, step := range []func(context.Context, *entry) error{
		it.save, it.permitted, it.find, it.deleteOld, it.takeDown, it.look, it.edit, it.post, it.deleteOld,
	} {
		e, ok := it.entry()
		if !ok {
			return nil
		}
		if err := step(ctx, &e); errors.Is(err, errDone) {
			return nil
		} else if err != nil {
			return err
		}
	}
	return nil
}

// entry is a copy of the channel's entry now.
func (it *item) entry() (entry, bool) {
	var out entry
	ok := it.m.with(it.channel, func(e *entry) { out = *e })
	return out, ok
}

// set changes what is posted, in memory and then in the row.
func (it *item) set(ctx context.Context, fn func(e *entry)) error {
	it.m.with(it.channel, func(e *entry) {
		fn(e)
		e.unsynced = true
	})
	return it.save(ctx, nil)
}

// save writes what is posted to the row when they differ, on the bookkeeping context, so a post
// cut by the item's end is still recorded; errDone when the row is gone, and the entry with it.
func (it *item) save(ctx context.Context, _ *entry) error {
	e, ok := it.entry()
	if !ok {
		return errDone
	}
	if !e.unsynced {
		return nil
	}
	bk, cancel := it.m.queue.Bookkeeping(ctx)
	defer cancel()
	found, err := savePosted(bk, it.m.pool, it.m.guild, it.channel, &e.posted)
	if err != nil {
		return err
	}
	if !found {
		return it.forget(bk)
	}
	it.m.with(it.channel, func(cur *entry) {
		if cur.posted == e.posted { // else a delete came meanwhile: the next save writes it
			cur.unsynced = false
		}
	})
	return nil
}

// forget ends the item of a sticky whose row is gone, with errDone, and drops its entry. Under the
// writing token, so that a sticky made meanwhile in the channel, which has a row again, stays.
func (it *item) forget(ctx context.Context) error {
	release, err := it.m.hold(ctx)
	if err != nil {
		return err
	}
	defer release()
	exists, err := stickyExists(ctx, it.m.pool, it.m.guild, it.channel)
	if err != nil {
		return err
	}
	if !exists {
		it.m.mu.Lock()
		delete(it.m.stickies, it.channel)
		it.m.mu.Unlock()
	}
	return errDone
}

// permitted fails when the caches say the bot lacks a permission the sticky needs, before any call.
func (it *item) permitted(_ context.Context, e *entry) error {
	if !e.wanted() {
		return nil
	}
	if missing := it.m.missing(it.channel, e.body.Embed != nil); len(missing) > 0 {
		return &problem{err: errMissing, definite: true, msg: missingMsg(missing)}
	}
	return nil
}

// missing names the permissions the bot lacks in channel to keep a sticky; none when the caches
// can't tell.
func (m *Module) missing(channel snowflake.ID, embed bool) []string {
	ch, ok := m.caches.Channel(channel)
	if !ok {
		return nil
	}
	me, err := core.CachedMember(m.caches, m.guild, m.self.ID())
	if err != nil {
		return nil
	}
	want := Permissions
	if !embed {
		want = want.Remove(discord.PermissionEmbedLinks)
	}
	return core.PermissionNames(want.Remove(m.caches.MemberPermissionsInChannel(ch, me)))
}

func missingMsg(names []string) core.Msg { return msgProblemMissing(strings.Join(names, ", ")) }

// call runs one Discord call under its own timeout, observed for the queue's route.
func call(ctx context.Context, fn func(opt rest.RequestOpt) error) error {
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	err := fn(rest.WithCtx(cctx))
	actionq.Observe(cctx, routeMessages, err)
	return err
}

// failed is a failed call as the sticky's problem: what names the call.
func (it *item) failed(what string, e *entry, err error) error {
	f := discorderr.Classify(err)
	if f.Kind == discorderr.Cancelled {
		return fmt.Errorf("%s: %w", what, err)
	}
	p := &problem{err: fmt.Errorf("%s: %w", what, err), definite: f.Kind == discorderr.Refused, msg: msgProblemUnreachable()}
	if re, ok := errors.AsType[*rest.Error](err); ok && re != nil && re.Message != "" {
		p.msg = msgProblemRefused(re.Message)
	}
	if discorderr.MissingPermissions(err) {
		if missing := it.m.missing(it.channel, e.body.Embed != nil); len(missing) > 0 {
			p.msg = missingMsg(missing)
		}
	}
	return p
}

// find looks for an open post that landed: the bot's first message with its text after where it
// started. Found, it is the copy, whose body is unsure, so it is brought up to date like one
// that shows another; not found, it never landed.
func (it *item) find(ctx context.Context, e *entry) error {
	if e.posted.after == 0 {
		return nil
	}
	msgs, err := it.after(ctx, e.posted.after)
	if gone(err) {
		msgs, err = nil, nil
	}
	if err != nil {
		return it.failed("look for a sticky's post", e, err)
	}
	var id snowflake.ID
	for i := range msgs {
		msg := &msgs[i]
		if msg.ID != e.posted.message && msg.ID != e.posted.old && isCopy(msg, it.m.self.ID(), e.posted.match) {
			if id == 0 || msg.ID < id {
				id = msg.ID
			}
		}
	}
	now := it.m.now()
	return it.set(ctx, func(cur *entry) {
		if id == 0 {
			cur.posted.after, cur.posted.match = 0, ""
			return
		}
		it.m.log.InfoContext(ctx, "sticky: open post found", slog.Uint64("channel", uint64(it.channel)), slog.Uint64("message", uint64(id)))
		cur.place(id, "", id.Time(), now)
		cur.check = true // what followed it wasn't counted
	})
}

// after reads the messages that followed the message id.
func (it *item) after(ctx context.Context, id snowflake.ID) (msgs []discord.Message, err error) {
	err = call(ctx, func(opt rest.RequestOpt) error {
		msgs, err = it.m.rest.GetMessages(it.channel, 0, 0, id, scan, opt)
		return err //nolint:wrapcheck // the caller names the call
	})
	return msgs, err //nolint:wrapcheck // the caller names the call
}

// gone reports whether Discord says the message, or its channel, doesn't exist.
func gone(err error) bool {
	code := discorderr.Classify(err).Code
	return code == rest.JSONErrorCodeUnknownMessage || code == rest.JSONErrorCodeUnknownChannel
}

// remove deletes the message id; one already gone is no failure.
func (it *item) remove(ctx context.Context, e *entry, id snowflake.ID) error {
	err := call(ctx, func(opt rest.RequestOpt) error { return it.m.rest.DeleteMessage(it.channel, id, opt) })
	if err != nil && !gone(err) {
		return it.failed("delete a sticky's copy", e, err)
	}
	return nil
}

// deleteOld deletes the copy the current one replaced.
func (it *item) deleteOld(ctx context.Context, e *entry) error {
	if e.posted.old == 0 {
		return nil
	}
	if err := it.remove(ctx, e, e.posted.old); err != nil {
		return err
	}
	return it.set(ctx, func(cur *entry) { cur.posted.old = 0 })
}

// takeDown removes the copy of a sticky switched off or deleted, and then a deleted one's row.
func (it *item) takeDown(ctx context.Context, e *entry) error {
	if e.wanted() {
		return nil
	}
	if e.posted.message != 0 {
		if err := it.remove(ctx, e, e.posted.message); err != nil {
			return err
		}
		if err := it.set(ctx, func(cur *entry) { cur.posted.message, cur.posted.shown = 0, "" }); err != nil {
			return err
		}
	}
	if !e.deleted {
		return errDone
	}
	bk, cancel := it.m.queue.Bookkeeping(ctx)
	defer cancel()
	if err := dropDeleted(bk, it.m.pool, it.m.guild, it.channel); err != nil {
		return err
	}
	return it.forget(bk) // also when an earlier try dropped the row and its answer was lost
}

// look reads what followed the copy, when messages or deletes may have been missed: whether it is
// still there, and the members' messages after it.
func (it *item) look(ctx context.Context, e *entry) error {
	if !e.check {
		return nil
	}
	copied := e.posted.message
	it.m.with(it.channel, func(cur *entry) { cur.check = false }) // a new session meanwhile sets it again
	if copied == 0 {
		return nil
	}
	msgs, err := it.after(ctx, copied-1)
	if err != nil {
		it.m.with(it.channel, func(cur *entry) { cur.check = true })
		return it.failed("read what followed a sticky", e, err)
	}
	now := it.m.now()
	it.m.with(it.channel, func(cur *entry) {
		if cur.posted.message != copied {
			return // deleted meanwhile
		}
		found, members := false, 0
		var newestMember, newest snowflake.ID
		for i := range msgs {
			msg := &msgs[i]
			found = found || msg.ID == copied
			newest = max(newest, msg.ID)
			if msg.ID > copied && isMember(msg) {
				members++
				newestMember = max(newestMember, msg.ID)
			}
		}
		cur.newest = max(cur.newest, newest)
		if members > cur.members {
			cur.members = members
		}
		if newestMember > cur.newestMember {
			cur.newestMember, cur.lastMember = newestMember, newestMember.Time()
		}
		if !found {
			cur.lost(now)
		}
	})
	return it.save(ctx, nil)
}

// edit brings the copy up to date in place while nothing has followed it.
func (it *item) edit(ctx context.Context, e *entry) error {
	if e.posted.message == 0 || e.posted.shown == e.sum || e.buried() {
		return nil
	}
	err := call(ctx, func(opt rest.RequestOpt) error {
		_, err := it.m.rest.UpdateMessage(it.channel, e.posted.message, e.body.update(), opt)
		return err //nolint:wrapcheck // named below
	})
	if err != nil && !gone(err) {
		return it.failed("edit a sticky", e, err)
	}
	now := it.m.now()
	return it.set(ctx, func(cur *entry) {
		switch {
		case cur.posted.message != e.posted.message: // deleted meanwhile
		case err != nil:
			cur.lost(now)
		default:
			cur.posted.shown = e.sum
		}
	})
}

// post posts the sticky if it is due. The open post is written first. A refusal closes it; a
// failure that may have landed leaves it open for find.
func (it *item) post(ctx context.Context, e *entry) error {
	now := it.m.now()
	if at, ok := e.postAt(); !ok || now.Before(at) {
		return nil
	}
	nonce := e.nonce
	if nonce == "" || e.nonceSum != e.sum {
		// At most 25 characters, Discord's limit: a 13 character ID and a 9 character time.
		nonce = "s" + strconv.FormatUint(uint64(it.channel), 36) + "-" + strconv.FormatInt(now.UnixMilli(), 36)
	}
	if err := it.set(ctx, func(cur *entry) {
		cur.posted.after = max(cur.newest, cur.posted.message, snowflake.New(now.Add(-scanSlack)))
		cur.posted.match, cur.nonce, cur.nonceSum = e.body.match(), nonce, e.sum
	}); err != nil {
		return err
	}
	var msg *discord.Message
	err := call(ctx, func(opt rest.RequestOpt) (err error) {
		msg, err = it.m.rest.CreateMessage(it.channel, e.body.create(nonce), opt)
		return err //nolint:wrapcheck // named below
	})
	if err != nil {
		failure := it.failed("post a sticky", e, err)
		if discorderr.Classify(err).Definite() {
			return errors.Join(failure, it.set(ctx, func(cur *entry) {
				cur.posted.after, cur.posted.match, cur.nonce, cur.nonceSum = 0, "", "", ""
			}))
		}
		return failure
	}
	it.m.mu.Lock()
	it.m.posts++
	it.m.mu.Unlock()
	it.m.log.DebugContext(ctx, "sticky posted", slog.Uint64("channel", uint64(it.channel)), slog.Uint64("message", uint64(msg.ID)))
	now = it.m.now()
	return it.set(ctx, func(cur *entry) { cur.place(msg.ID, e.sum, now, now) })
}
