package tags

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discorderr"
)

// The reply queue's sizes and budgets (docs/tags.md). A channel gets at most one prefix reply
// per cooldown, so the queue holds about one item per busy channel.
const (
	replyWorkers = 2
	// replyQueueSize and replyQueueBytes bound the waiting replies; past either a reply is
	// dropped. An item holds a rendered message of at most 2000 UTF-16 units: ≤ ~7 KiB.
	replyQueueSize  = 100
	replyQueueBytes = 1 << 20
	// replyTimeout bounds one reply: the send, its one retry without the reference, the use.
	replyTimeout = 15 * time.Second
	// replyBookkeeping bounds the use counted after a send.
	replyBookkeeping = 5 * time.Second
	// replyBacklogDepth and replyBacklogAge make health Degraded.
	replyBacklogDepth = 50
	replyBacklogAge   = 30 * time.Second
	// replyMaxAge expires a reply queued this long: the conversation has moved on.
	replyMaxAge = time.Minute
	// routeSend is the replies' route: CreateMessage, the retry included.
	routeSend actionq.Route = "send"
	// routeDelete is the deletion of a call after its reply (Options.DeleteCall). No item lists
	// it: a paused delete route skips the deletions (actionq.Attempt) and holds no reply.
	routeDelete actionq.Route = "delete"
	// pauseFor is how long a channel gets no prefix replies after Discord refused one there for
	// missing access or permissions.
	pauseFor = 10 * time.Minute
	// maxChannels bounds the cooldown map; past it, ended entries are dropped first, and a
	// channel that still finds it full gets no reply.
	maxChannels = 1000
)

// sendRoutes is a reply's Item.Routes, also one that deletes its call after (routeDelete).
var sendRoutes = []actionq.Route{routeSend} //nolint:gochecknoglobals // shared by every item, never written

// replyConfig is the reply queue's configuration: paused by global and on transient send
// failures, items expiring at replyMaxAge.
func replyConfig(global actionq.GlobalLimit) actionq.Config {
	return actionq.Config{
		Workers: replyWorkers, MaxItems: replyQueueSize, MaxBytes: replyQueueBytes, Timeout: replyTimeout,
		Bookkeeping: replyBookkeeping, BacklogDepth: replyBacklogDepth, BacklogAge: replyBacklogAge,
		Global: global, MaxAge: replyMaxAge,
		Pause: actionq.PauseConfig{After: 5, Window: time.Minute, First: 5 * time.Second, Max: time.Minute},
	}
}

// replyJob is a prefix reply to send: tag's rendered message in channel, replying to reference
// (0: none) and pinging its author replied (0: none), then deleting the call (0: keep it),
// admitted at at.
type replyJob struct {
	channel   snowflake.ID
	reference snowflake.ID
	replied   snowflake.ID
	call      snowflake.ID
	tagID     int64
	name      string
	msg       rendered
	caller    caller
	at        time.Time
	cooldown  time.Duration
}

// OnMessage implements core.Trigger: the prefix step (ADR 0016). A member's message starting
// with the prefix and a tag's name claims the message and queues the tag's reply, keyed by
// channel; in the channel's cooldown or pause it claims and sends nothing. A tag the author may
// not use (its allowed roles) is passed like an unknown name: no claim, no cooldown, no log line
// at Info. It reads the settings, the index, the cooldowns and the gateway caches only: no
// database, no Discord (ADR 0014 §1). In Shadow, and with tags.shadow on, it logs what it would
// post (throttled: shadowHit) and passes without claiming, so a later step (references) may
// answer the message.
func (m *Module) OnMessage(ctx context.Context, msg *core.Message) (core.Verdict, error) {
	if msg.Claimed != "" {
		return core.Pass, nil
	}
	e := msg.Event
	dm := &e.Message
	if !memberText(dm) {
		return core.Pass, nil
	}
	s := m.settings.Current()
	c, ok := parseCall(dm.Content, s.Prefix)
	if !ok {
		return core.Pass, nil
	}
	t, ok := m.index.get().lookup(c.name)
	if !ok {
		return core.Pass, nil
	}
	if !m.userOf(dm.Author.ID, dm.Member).may(t) {
		m.log.DebugContext(ctx, "tag call not allowed", slog.String("tag", t.name),
			slog.Uint64("channel", uint64(e.ChannelID)), slog.Uint64("user", uint64(dm.Author.ID)))
		return core.Pass, nil
	}
	if m.silentPrefix(&s) {
		m.shadowHit(ctx, t.name, e.ChannelID, dm.Author.ID)
		return core.Pass, nil
	}
	now := m.now()
	if !m.cool.allow(e.ChannelID, now, s.Cooldown) {
		m.log.DebugContext(ctx, "tag call in cooldown", slog.String("tag", t.name),
			slog.Uint64("channel", uint64(e.ChannelID)))
		return core.Claim, nil
	}
	who := caller{userID: dm.Author.ID, name: shownName(dm.Author, dm.Member), channelID: e.ChannelID, args: c.args}
	j := &replyJob{
		channel: e.ChannelID, tagID: t.id, name: t.name, msg: render(t.content, who), caller: who, at: now,
		cooldown: s.Cooldown,
	}
	if t.deleteCall {
		j.call = dm.ID
	}
	if dm.Type == discord.MessageTypeReply && dm.MessageReference != nil && dm.MessageReference.MessageID != nil {
		j.reference = *dm.MessageReference.MessageID
		if s.ReplyPing {
			j.replied = pingable(dm.ReferencedMessage, dm.Author.ID)
		}
	}
	m.queueReply(ctx, j)
	return core.Claim, nil
}

// pingable is the author of ref, the message a call by caller replied to, when the tag's reply
// may ping them: a member other than the caller. 0 for a bot, a webhook, the system, the caller,
// or a message the event didn't carry.
func pingable(ref *discord.Message, caller snowflake.ID) snowflake.ID {
	if ref == nil || ref.Author.Bot || ref.Author.System || ref.WebhookID != nil || ref.Author.ID == caller {
		return 0
	}
	return ref.Author.ID
}

// logEvery is how often a throttled line (shadow mode's calls, the calls not deleted) is logged
// at its level; the ones between are counted into the next line's "unlogged" and logged at
// Debug.
const logEvery = time.Minute

// throttle limits one kind of line to one at its level per logEvery. Safe for concurrent use.
type throttle struct {
	mu       sync.Mutex
	last     time.Time // the last line at its level; zero before the first
	unlogged int       // lines since then logged at Debug only
}

// next is how to log the next line, at now, with attrs: at level at most once per logEvery, with
// how many lines since the previous one went unlogged added; at Debug, attrs as given, otherwise.
func (t *throttle) next(now time.Time, level slog.Level, attrs []slog.Attr) (slog.Level, []slog.Attr) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.last.IsZero() && now.Sub(t.last) < logEvery {
		t.unlogged++
		return slog.LevelDebug, attrs
	}
	unlogged := t.unlogged
	t.last, t.unlogged = now, 0
	return level, append(attrs, slog.Int("unlogged", unlogged))
}

// shadowHit logs a call shadow mode doesn't answer, throttled at Info.
func (m *Module) shadowHit(ctx context.Context, tag string, ch, user snowflake.ID) {
	level, attrs := m.shadow.next(m.now(), slog.LevelInfo,
		[]slog.Attr{slog.String("tag", tag), slog.Uint64("channel", uint64(ch)), slog.Uint64("user", uint64(user))})
	m.log.LogAttrs(ctx, level, "would answer tag", attrs...)
}

// memberText reports whether msg is a member's own text: a default message or a reply, not
// from a bot, a webhook or the system.
func memberText(msg *discord.Message) bool {
	return (msg.Type == discord.MessageTypeDefault || msg.Type == discord.MessageTypeReply) &&
		!msg.Author.Bot && !msg.Author.System && msg.WebhookID == nil
}

// queueReply queues j's reply, keyed by its channel. Dropped or expired, it gives the channel's
// cooldown back (and leaves the call).
func (m *Module) queueReply(ctx context.Context, j *replyJob) {
	m.queue.Enqueue(ctx, actionq.Item{
		Key:    j.channel,
		Name:   "tag",
		Routes: sendRoutes,
		Run:    func(ctx context.Context) error { return m.reply(ctx, j) },
		Drop: func() int {
			m.cool.release(j.channel, j.at, j.cooldown)
			return 1
		},
		Size: m.size(j),
	})
}

// reply sends j's message, as a reply to the message the call replied to when there is one,
// pinging its author when j says so (without the reference if that message is gone, their
// mention leading the text instead), deletes the call when j says so (only once the reply went
// out: the reply never references the call, so it stands without it), then counts the use on
// the queue's bookkeeping context. A refusal for permissions pauses the channel; another failure
// gives the cooldown back; neither deletes the call.
func (m *Module) reply(ctx context.Context, j *replyJob) error {
	mc := discord.MessageCreate{
		Content: j.msg.text, AllowedMentions: allowedMentions(j.msg, j.caller), Flags: j.msg.flags(0),
	}
	if j.reference != 0 {
		ref := j.reference
		mc.MessageReference = &discord.MessageReference{MessageID: &ref}
		mc.AllowedMentions.RepliedUser = j.replied != 0
	}
	err := m.send(ctx, j.channel, mc, j.replied)
	switch {
	case err == nil:
	case discorderr.MissingPermissions(err):
		m.cool.pause(j.channel, m.now())
		m.log.WarnContext(ctx, "tag replies paused: missing permissions", slog.Uint64("channel", uint64(j.channel)),
			slog.Int("code", int(discorderr.Classify(err).Code)))
		return nil
	default:
		m.cool.release(j.channel, j.at, j.cooldown)
		return fmt.Errorf("send tag %s in %d: %w", j.name, j.channel, err)
	}
	if j.call != 0 {
		m.deleteCall(ctx, j)
	}
	bk, cancel := m.queue.Bookkeeping(ctx)
	defer cancel()
	if err := addUse(bk, m.pool, m.guild, j.tagID); err != nil {
		m.log.ErrorContext(bk, "count tag use", slog.String("tag", j.name), slog.Any("err", err))
	}
	return nil
}

// send posts mc in ch, once more without the reference when Discord says the message it
// replies to is unknown: then replied (0: none), whom the reply pinged, is mentioned at the
// start instead. Each call is observed under the send route.
func (m *Module) send(ctx context.Context, ch snowflake.ID, mc discord.MessageCreate, replied snowflake.ID) error {
	_, err := m.rest.CreateMessage(ch, mc, rest.WithCtx(ctx))
	actionq.Observe(ctx, routeSend, err)
	if err != nil && mc.MessageReference != nil && discorderr.UnknownReference(err) {
		mc.MessageReference = nil
		if replied != 0 {
			mc.Content, mc.AllowedMentions = mentionFirst(mc.Content, *mc.AllowedMentions, replied)
		}
		_, err = m.rest.CreateMessage(ch, mc, rest.WithCtx(ctx))
		actionq.Observe(ctx, routeSend, err)
	}
	return err //nolint:wrapcheck // the callers name the send
}

// deleteCall deletes j's call after its reply went out, observed under the delete route; while
// that route is paused it isn't tried (actionq.Attempt). The call already gone (its author
// deleted it) is no failure; any other failure, and a deletion not tried, is counted for health
// (Calls not deleted) and logged, the warnings throttled (logEvery); the reply stays.
func (m *Module) deleteCall(ctx context.Context, j *replyJob) {
	attrs := []slog.Attr{slog.String("tag", j.name), slog.Uint64("channel", uint64(j.channel)), slog.Uint64("message", uint64(j.call))}
	if !actionq.Attempt(ctx, routeDelete) {
		m.deleteFails.Add(1)
		level, all := m.deletes.next(m.now(), slog.LevelWarn, attrs)
		m.log.LogAttrs(ctx, level, "tag call not deleted: deletes paused", all...)
		return
	}
	err := m.rest.DeleteMessage(j.channel, j.call, rest.WithCtx(ctx))
	actionq.Observe(ctx, routeDelete, err)
	switch {
	case err == nil:
	case discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownMessage:
		m.log.LogAttrs(ctx, slog.LevelDebug, "tag call gone before its delete", attrs...)
	case discorderr.MissingPermissions(err):
		m.deleteFails.Add(1)
		level, all := m.deletes.next(m.now(), slog.LevelWarn, append(attrs, slog.Int("code", int(discorderr.Classify(err).Code))))
		m.log.LogAttrs(ctx, level, "tag call not deleted: missing permissions", all...)
	default:
		m.deleteFails.Add(1)
		level, all := m.deletes.next(m.now(), slog.LevelWarn, append(attrs, slog.Any("err", err)))
		m.log.LogAttrs(ctx, level, "tag call not deleted", all...)
	}
}

// countUse counts one use of tag id from an interaction, on ctx.
func (m *Module) countUse(ctx context.Context, id int64) error {
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	return addUse(ctx, m.pool, m.guild, id)
}

// cooldowns are the channels' quiet times after a tag was posted, and channels paused for
// missing permissions. In memory, bounded by maxChannels; a restart forgets them.
type cooldowns struct {
	mu    sync.Mutex
	until map[snowflake.ID]time.Time
	held  map[snowflake.ID]time.Time // paused channels, until when
}

// allow reports whether ch may get a tag at now, and if so starts its cooldown d. A paused
// channel never may.
func (c *cooldowns) allow(ch snowflake.ID, now time.Time, d time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t, ok := c.held[ch]; ok && now.Before(t) {
		return false
	}
	if t, ok := c.until[ch]; ok && now.Before(t) {
		return false
	}
	if d <= 0 {
		return true
	}
	if c.until == nil {
		c.until = map[snowflake.ID]time.Time{}
	}
	if len(c.until) >= maxChannels {
		prune(c.until, now)
	}
	if len(c.until) >= maxChannels {
		return false
	}
	c.until[ch] = now.Add(d)
	return true
}

// release gives back the cooldown started for ch at at, unless a later one took its place: the
// tag it allowed went out to no one.
func (c *cooldowns) release(ch snowflake.ID, at time.Time, d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t, ok := c.until[ch]; ok && t.Equal(at.Add(d)) {
		delete(c.until, ch)
	}
}

// pause holds ch's replies for pauseFor from now.
func (c *cooldowns) pause(ch snowflake.ID, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.held == nil {
		c.held = map[snowflake.ID]time.Time{}
	}
	if len(c.held) >= maxChannels {
		prune(c.held, now)
	}
	if len(c.held) < maxChannels {
		c.held[ch] = now.Add(pauseFor)
	}
}

// paused is how many channels are paused at now.
func (c *cooldowns) paused(now time.Time) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.held {
		if now.Before(t) {
			n++
		}
	}
	return n
}

// prune drops the entries of m that ended by now.
func prune(m map[snowflake.ID]time.Time, now time.Time) {
	for id, t := range m {
		if !now.Before(t) {
			delete(m, id)
		}
	}
}
