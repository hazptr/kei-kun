package starboard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/gwext"
)

// Taking posts off (ADR 0042 §5). A post goes only on a sure answer: an event, or what Discord says of its
// original; never because something isn't cached or can't be read.

const (
	// sweepEvery is how often the table is asked for posts to delete, which Delete data marks there, and the
	// posts' channels are compared.
	sweepEvery = time.Minute
	// closedFor is how long a channel is closed and never found open before its posts go, so that staff can undo it:
	// health says what will happen. hiddenFor is that of one only the bot may not see.
	closedFor = 10 * time.Minute
	hiddenFor = 24 * time.Hour
	// closeEvery spaces out the posts of closed channels that are taken off.
	closeEvery = time.Second
	// maxChecked is how many originals are read again after a gap at once, one every checkEvery; then all others,
	// one every checkOthers: 7,000 posts in ten hours.
	maxChecked  = 500
	checkEvery  = time.Second
	checkOthers = 5 * time.Second
	// stuckAfter is how long a deletion may wait before health says so.
	stuckAfter = 15 * time.Minute
	// landWithin is how long after it was begun a post may still appear whose answer was lost.
	landWithin = time.Minute
)

// listenPosts subscribes to what happens to the originals, the posts and their channels.
func (m *Module) listenPosts(subs *core.Subscriptions) {
	core.On(subs, func(e *events.GuildMessageUpdate) snowflake.ID { return e.MessageID }, m.onEdit)
	core.On(subs, func(e *events.GuildMessageDelete) snowflake.ID { return e.MessageID }, m.onDelete)
	core.On(subs, func(e *gwext.GuildMessageDeleteBulk) snowflake.ID { return e.ChannelID }, m.onDeleteBulk)
	core.On(subs, func(e *events.ThreadDelete) snowflake.ID { return e.ThreadID }, m.onThreadDelete)
	core.On(subs, func(e *events.GuildChannelDelete) snowflake.ID { return e.ChannelID }, m.onChannelDelete)
	core.On(subs, func(e *events.GuildReady) snowflake.ID { return e.GuildID }, m.onReady)
	core.On(subs, func(e *events.GuildAvailable) snowflake.ID { return e.GuildID }, m.onAvailable)
}

// onEdit has an original on the starboard looked at, and takes a post off for good whose picture Discord
// flagged: its scan can end after the post was sent.
func (m *Module) onEdit(ctx context.Context, e *events.GuildMessageUpdate) error {
	if _, ok := m.posts.get(e.MessageID); ok {
		if !m.looks.changed(e.MessageID, e.ChannelID, m.now(), lookAfter) {
			m.missed.Store(true)
		}
		m.woken.Signal()
		return nil
	}
	if message, ok := m.posts.of(e.MessageID); ok && flagged(e.Message.Components) {
		m.decide(ctx, message, comesOffGood, "picture flagged in the post")
	}
	return nil
}

func (m *Module) onDelete(ctx context.Context, e *events.GuildMessageDelete) error {
	m.deleted(ctx, e.ChannelID, m.posts.messagesDeleted(e.ChannelID, []snowflake.ID{e.MessageID}))
	return nil
}

func (m *Module) onDeleteBulk(ctx context.Context, e *gwext.GuildMessageDeleteBulk) error {
	m.deleted(ctx, e.ChannelID, m.posts.messagesDeleted(e.ChannelID, e.MessageIDs))
	return nil
}

func (m *Module) onThreadDelete(ctx context.Context, e *events.ThreadDelete) error {
	m.deleted(ctx, e.ThreadID, m.posts.channelDeleted(e.ThreadID))
	return nil
}

func (m *Module) onChannelDelete(ctx context.Context, e *events.GuildChannelDelete) error {
	m.deleted(ctx, e.ChannelID, m.posts.channelDeleted(e.ChannelID))
	return nil
}

// deleted wakes the job when a deletion in channel, or of it, concerned n messages.
func (m *Module) deleted(ctx context.Context, channel snowflake.ID, n int) {
	if n == 0 {
		return
	}
	m.log.InfoContext(ctx, "starboard originals or posts deleted", slog.Uint64("channel", uint64(channel)), slog.Int("count", n))
	m.woken.Signal()
}

// onReady is a new session: what happened before it was missed.
func (m *Module) onReady(context.Context, *events.GuildReady) error {
	m.wasAway()
	return nil
}

// onAvailable is the end of an outage of the server, which missed as much.
func (m *Module) onAvailable(context.Context, *events.GuildAvailable) error {
	m.wasAway()
	return nil
}

func (m *Module) wasAway() {
	m.missed.Store(true)
	m.gap.Store(true)
	m.woken.Signal()
}

// EventsDropped implements core.DropObserver: a dropped deletion may have been an original's.
func (m *Module) EventsDropped(_ context.Context, d core.EventDrops) {
	if len(d.Events) > 0 {
		m.missed.Store(true)
		m.woken.Signal()
	}
}

// decide has the job do f with message's post, for why.
func (m *Module) decide(ctx context.Context, message snowflake.ID, f fate, why string) {
	if m.posts.decide(message, f) {
		m.log.InfoContext(ctx, "starboard post comes off", slog.Uint64("message", uint64(message)), slog.String("reason", why))
		m.woken.Signal()
	}
}

// storeFates stores what was decided of the posts. What isn't stored stays decided, for the next time.
func (m *Module) storeFates(ctx context.Context) error {
	for f, messages := range m.posts.unstored() {
		if err := m.storeFate(ctx, f, messages); err != nil {
			return err
		}
		m.posts.written(messages, f, m.now())
	}
	return nil
}

func (m *Module) storeFate(ctx context.Context, f fate, messages []snowflake.ID) error {
	ctx, cancel := context.WithTimeout(ctx, saveTimeout)
	defer cancel()
	switch f {
	case deletedStaff:
		return m.db.block(ctx, messages)
	case lostBoard:
		return m.db.settle(ctx, messages)
	case comesOff, comesOffGood, stays:
	}
	return m.db.mark(ctx, messages, f == comesOffGood)
}

// takeOffDue stores what was decided, then hands the posts to delete to the queue, and returns how long to
// wait for the next.
func (m *Module) takeOffDue(ctx context.Context) time.Duration {
	if err := m.storeFates(ctx); err != nil {
		m.warn(ctx, "starboard posts to delete not stored", err)
		return readyEvery
	}
	now := m.now()
	if now.Sub(m.job.swept) >= sweepEvery {
		list, err := m.db.removing(ctx)
		if err != nil {
			m.warn(ctx, "starboard posts to delete not read", err)
			return readyEvery
		}
		m.posts.marked(list, now)
		m.job.swept = now
	}
	if m.self.ID() == 0 { // a post without an ID is known by its author
		return readyEvery
	}
	due, wait := m.posts.remove(now)
	for _, message := range due {
		m.enqueueRemoval(ctx, message)
	}
	return min(wait, m.job.swept.Add(sweepEvery).Sub(now))
}

// enqueueRemoval queues the deletion of message's post. Dropped or failed, it is tried again later.
func (m *Module) enqueueRemoval(ctx context.Context, message snowflake.ID) {
	m.queue.Enqueue(ctx, actionq.Item{
		Key: message, Name: Name + " removal", Routes: routes, Size: itemBytes,
		Run: func(ctx context.Context) error {
			defer func() {
				m.posts.tried(message, m.now()) // nothing if it is gone
				m.woken.Signal()
			}()
			return m.takeOff(ctx, message)
		},
		Drop: func() int {
			m.posts.tried(message, m.now())
			return 1
		},
	})
}

// errMayLand is a post to delete that isn't there, and may yet be.
var errMayLand = errors.New("post not found yet")

// takeOff deletes message's post, as its row says, and records that. A post that is gone already is as good.
func (m *Module) takeOff(ctx context.Context, message snowflake.ID) error {
	r, ok, err := m.db.get(ctx, message)
	switch {
	case err != nil:
		return err
	case !ok, r.blocked && !r.removing:
		m.posts.forget(message)
		return nil
	case !r.removing:
		m.posts.spare(message)
		return nil
	}
	if r.post == 0 { // its answer was lost
		if r.post, _, err = m.search(ctx, message, &r); err != nil {
			return err
		}
		if r.post == 0 && m.now().Sub(r.at) < landWithin {
			return errMayLand
		}
	}
	settle := m.db.settle
	if r.post != 0 {
		there, err := m.deletePost(ctx, &r)
		if err != nil {
			return err
		}
		if !there && m.posts.untried(message) { // staff's delete, while the bot was away
			settle = m.db.block
		}
	}
	bk, cancel := m.queue.Bookkeeping(ctx)
	defer cancel()
	if err := settle(bk, []snowflake.ID{message}); err != nil {
		return err
	}
	m.posts.forget(message)
	m.log.InfoContext(ctx, "starboard post taken off", slog.Uint64("message", uint64(message)), slog.Uint64("post", uint64(r.post)))
	return nil
}

// deletePost deletes r's post. there is false when it was deleted already.
func (m *Module) deletePost(ctx context.Context, r *row) (there bool, err error) {
	if err = m.canSee(r.starboard, discord.PermissionViewChannel); err != nil {
		return false, fmt.Errorf("delete a starboard post: %w", err)
	}
	_, err = call(ctx, func(opt rest.RequestOpt) (struct{}, error) {
		return struct{}{}, m.rest.DeleteMessage(r.starboard, r.post, opt)
	})
	if hasCode(err, rest.JSONErrorCodeUnknownMessage) {
		return false, nil
	}
	if err != nil && !hasCode(err, rest.JSONErrorCodeUnknownChannel) { // else gone with its starboard
		return false, fmt.Errorf("delete a starboard post: %w", err)
	}
	return true, nil
}

// canSee is an error when the bot is known to lack need in starboard: the call would be refused.
func (m *Module) canSee(starboard snowflake.ID, need discord.Permissions) error {
	if ch, ok := m.caches.Channel(starboard); ok {
		if missing := m.missing(ch, need); len(missing) > 0 {
			return fmt.Errorf("channel %d: missing %v", starboard, missing)
		}
	}
	return nil
}

// access is accessOf b. A channel the bot can't see counts as hidden however it looks: what is cached of it may
// be out of date.
func (m *Module) access(b between) access {
	a := accessOf(m.caches, b.starboard, b.place)
	if a != accessClosed {
		return a
	}
	me, err := core.CachedMember(m.caches, m.guild, m.self.ID())
	src, ok := m.caches.Channel(b.place)
	if err != nil || !ok {
		return accessUnknown
	}
	if !m.caches.MemberPermissionsInChannel(src, me).Has(discord.PermissionViewChannel) {
		return accessHidden
	}
	return a
}

// shutting is a channel that is closed or hidden.
type shutting struct {
	since time.Time // when it was first found so, and never open since; the table has it too
	how   access    // accessClosed or accessHidden, as last seen
	seen  time.Time // since when every check says how; zero: none was sure since the last gap
}

// due is when its posts start to go: after the wait, and never before two checks closedFor apart, with nothing
// else between them, say the same. So a channel opened while the bot was away keeps its posts.
func (s shutting) due() time.Time {
	wait := closedFor
	if s.how == accessHidden {
		wait = hiddenFor
	}
	return later(s.since.Add(wait), s.seen.Add(closedFor))
}

// closings are the channels that wait to have their posts taken off. It is safe for concurrent use.
type closings struct {
	mu   sync.Mutex
	shut map[between]shutting
}

// load adds what an earlier run found.
func (c *closings) load(list []listing) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.shut = map[between]shutting{}
	for i := range list {
		l := &list[i]
		b := between{l.at.starboard, l.at.place()}
		if s, ok := c.shut[b]; !l.closed.IsZero() && (!ok || l.closed.Before(s.since)) {
			c.shut[b] = shutting{since: l.closed}
		}
	}
}

// compare notes what each channel with posts is now. changed are those to store: since when they are closed, zero
// for one that opened. One that can't be told waits on, and has to be seen closed anew.
func (c *closings) compare(now time.Time, is map[between]access) (changed map[between]time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	changed = map[between]time.Time{}
	for b := range c.shut {
		if a, ok := is[b]; !ok {
			delete(c.shut, b)
		} else if a == accessOpen {
			delete(c.shut, b)
			changed[b] = time.Time{}
		}
	}
	for b, a := range is {
		s, ok := c.shut[b]
		switch {
		case a.shut():
			if !ok {
				s.since, changed[b] = now, now
			}
			if s.how != a || s.seen.IsZero() {
				s.how, s.seen = a, now
			}
			c.shut[b] = s
		case ok:
			s.seen = time.Time{}
			c.shut[b] = s
		}
	}
	return changed
}

// over reports whether b, which is a now, has been that for long enough.
func (c *closings) over(b between, a access, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.shut[b]
	return ok && s.how == a && !s.seen.IsZero() && !now.Before(s.due())
}

// unsure has every channel seen closed anew before its posts go.
func (c *closings) unsure() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for b, s := range c.shut {
		s.seen = time.Time{}
		c.shut[b] = s
	}
}

func (c *closings) list() map[between]shutting {
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(c.shut)
}

// closing are the posts from closed channels that are to be taken off, the newest first.
type closing struct {
	due      []snowflake.ID
	compared time.Time    // when the channels last were
	last     snowflake.ID // the message whose post was last taken off
	lastAt   time.Time
	unsaved  map[between]time.Time // what closings.compare changed and the table doesn't have
}

// pauseClosed takes no post off until the channels are compared again and seen closed anew: what is cached of
// them had a gap, or may be out of date.
func (m *Module) pauseClosed() {
	m.closed.unsure()
	m.job.due, m.job.compared = nil, time.Time{}
}

// checkClosed is checkChannels while the gateway is connected.
func (m *Module) checkClosed(ctx context.Context) time.Duration {
	if m.gateway.Status() != gateway.StatusReady {
		m.pauseClosed()
		return readyEvery
	}
	return m.checkChannels(ctx)
}

// checkChannels compares the channels of the posts once a minute, and takes the posts from those that have been
// closed for long enough off, one a second, for as long as the channel is. It returns how long to wait.
func (m *Module) checkChannels(ctx context.Context) time.Duration {
	if m.gap.Swap(false) {
		m.pauseClosed()
	}
	c, now := &m.job.closing, m.now()
	if now.Sub(c.compared) >= sweepEvery {
		c.compared = now
		m.compareChannels(ctx, now)
	}
	every := closeEvery
	if m.posts.going(c.last) { // Discord fails: the channel may be open again before it doesn't
		every = sweepEvery
	}
	if wait := c.lastAt.Add(every).Sub(now); wait > 0 && len(c.due) > 0 {
		return min(wait, closeEvery)
	}
	for len(c.due) > 0 {
		message := c.due[0]
		c.due = c.due[1:]
		s, ok := m.posts.get(message)
		if !ok {
			continue
		}
		if b := (between{s.starboard, s.place()}); !m.closed.over(b, m.access(b), now) {
			continue
		}
		m.decide(ctx, message, comesOff, "channel closed")
		c.last, c.lastAt = message, now
		return closeEvery
	}
	return c.compared.Add(sweepEvery).Sub(now)
}

func (m *Module) compareChannels(ctx context.Context, now time.Time) {
	is := map[between]access{}
	for b := range m.posts.pairs() {
		is[b] = m.access(b)
	}
	for b, since := range m.closed.compare(now, is) {
		if m.job.unsaved == nil {
			m.job.unsaved = map[between]time.Time{}
		}
		m.job.unsaved[b] = since
		if since.IsZero() { // it opened: its posts weren't kept up to date, and deletions in it not heard of
			m.missed.Store(true)
		}
	}
	m.saveClosed(ctx)
	m.job.due = m.posts.newest(func(s *standing) bool {
		b := between{s.starboard, s.place()}
		return m.closed.over(b, is[b], now)
	})
}

// saveClosed stores since when channels are closed. What isn't stored is tried again at the next comparison.
func (m *Module) saveClosed(ctx context.Context) {
	for b, since := range m.job.unsaved {
		messages := m.posts.newest(func(s *standing) bool { return b == between{s.starboard, s.place()} })
		if err := m.storeClosed(ctx, messages, since); err != nil {
			m.warn(ctx, "closed channels not stored", err)
			return
		}
		delete(m.job.unsaved, b)
	}
}

func (m *Module) storeClosed(ctx context.Context, messages []snowflake.ID, since time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, saveTimeout)
	defer cancel()
	return m.db.setClosed(ctx, messages, since)
}

// closedHealth adds what closed channels do to the posts: how many go and when, so that staff can undo it.
func (m *Module) closedHealth(h *core.Health) {
	shut, now := m.closed.list(), m.now()
	if len(shut) == 0 {
		return
	}
	type sum struct {
		channels, posts int
		channel         snowflake.ID
		first           time.Time
	}
	var going int
	waits := map[access]sum{}
	for b, n := range m.posts.pairs() {
		s, ok := shut[b]
		switch {
		case !ok, s.seen.IsZero():
		case !now.Before(s.due()):
			going += n
		default:
			w := waits[s.how]
			if w.channels == 0 || s.due().Before(w.first) {
				w.first = s.due()
			}
			w.channels, w.posts, w.channel = w.channels+1, w.posts+n, b.place
			waits[s.how] = w
		}
	}
	if going > 0 {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthClosedGoing(going)})
	}
	for _, how := range []access{accessClosed, accessHidden} {
		w := waits[how]
		if w.channels == 0 {
			continue
		}
		in := (w.first.Sub(now) + time.Minute - 1).Truncate(time.Minute)
		p := core.Problem{State: core.StateDegraded, Text: msgHealthClosed(w.channels, w.posts, in)}
		if how == accessHidden {
			p.Text = msgHealthHidden(w.channels, w.posts, in)
		}
		if w.channels == 1 {
			p.Subject = core.ChannelID(w.channel)
		}
		h.Add(p)
	}
}

// originals are the messages to read again after a gap, the newest post's first.
type originals struct {
	newest    []snowflake.ID // one every checkEvery
	others    []snowflake.ID // then these, one every checkOthers
	checkedAt time.Time      // when the last was handed on
}

// plan sets what to read again of list, the newest post first. The others go on where they were at the last gap,
// or the oldest would never be read while gaps keep coming.
func (o *originals) plan(list []snowflake.ID, recent int) {
	n := min(recent, maxChecked)
	others := list[n:]
	at := make(map[snowflake.ID]int, len(others))
	for i, message := range others {
		at[message] = i
	}
	from := 0
	for _, message := range o.others {
		if i, ok := at[message]; ok {
			from = i
			break
		}
	}
	o.newest, o.others = list[:n], slices.Concat(others[from:], others[:from])
}

// checkOriginals has the originals of the posts looked at when edits and deletions may have been missed: the
// newest one a second, then slowly all others. It returns how long to wait.
func (m *Module) checkOriginals() time.Duration {
	o, now := &m.job.originals, m.now()
	if m.missed.Swap(false) {
		since, recent := now.Add(-maxAge), 0
		list := m.posts.newest(func(s *standing) bool {
			if s.post.Time().After(since) {
				recent++
			}
			return true
		})
		o.plan(list, recent)
	}
	from, every := &o.newest, checkEvery
	if len(o.newest) == 0 {
		from, every = &o.others, checkOthers
	}
	if wait := o.checkedAt.Add(every).Sub(now); wait > 0 && len(*from) > 0 {
		return wait
	}
	for len(*from) > 0 {
		message := (*from)[0]
		s, ok := m.posts.get(message)
		if ok && !m.looks.changed(message, s.channel, now, 0) { // no room: later
			return every
		}
		*from = (*from)[1:]
		if ok {
			o.checkedAt = now
			return every
		}
	}
	return time.Minute
}
