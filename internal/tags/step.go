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
	// routeSend is the replies' one route: CreateMessage, the retry included.
	routeSend actionq.Route = "send"
	// pauseFor is how long a channel gets no prefix replies after Discord refused one there for
	// missing access or permissions.
	pauseFor = 10 * time.Minute
	// maxChannels bounds the cooldown map; past it, ended entries are dropped first, and a
	// channel that still finds it full gets no reply.
	maxChannels = 1000
)

// sendRoutes is every reply's Item.Routes.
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
// (0: none) and pinging its author replied (0: none), admitted at at.
type replyJob struct {
	channel   snowflake.ID
	reference snowflake.ID
	replied   snowflake.ID
	tagID     int64
	name      string
	msg       rendered
	caller    caller
	at        time.Time
	cooldown  time.Duration
}

// OnMessage implements core.Trigger: the prefix step (ADR 0016). A member's message starting
// with the prefix and a tag's name claims the message and queues the tag's reply, keyed by
// channel; in the channel's cooldown or pause it claims and sends nothing. It reads the
// settings, the index and the cooldowns only: no database, no Discord (ADR 0014 §1). In Shadow,
// and with tags.shadow on, it logs what it would post (throttled: shadowHit) and passes without
// claiming, so a later step (references) may answer the message.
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

// shadowEvery is how often shadow mode logs a call at Info; the calls between are counted
// into the next line's "unlogged" and logged at Debug.
const shadowEvery = time.Minute

// shadowLog throttles shadow mode's Info lines. Safe for concurrent use.
type shadowLog struct {
	mu       sync.Mutex
	last     time.Time // the last Info line; zero before the first
	unlogged int       // calls since then not logged at Info
}

// shadowHit logs a call shadow mode doesn't answer: at Info at most once per shadowEvery, with
// how many calls since the previous Info line went unlogged; at Debug otherwise.
func (m *Module) shadowHit(ctx context.Context, tag string, ch, user snowflake.ID) {
	now := m.now()
	sl := &m.shadow
	sl.mu.Lock()
	info := sl.last.IsZero() || now.Sub(sl.last) >= shadowEvery
	unlogged := sl.unlogged
	if info {
		sl.last, sl.unlogged = now, 0
	} else {
		sl.unlogged++
	}
	sl.mu.Unlock()
	attrs := make([]slog.Attr, 0, 4)
	attrs = append(attrs, slog.String("tag", tag), slog.Uint64("channel", uint64(ch)), slog.Uint64("user", uint64(user)))
	if !info {
		m.log.LogAttrs(ctx, slog.LevelDebug, "would answer tag", attrs...)
		return
	}
	m.log.LogAttrs(ctx, slog.LevelInfo, "would answer tag", append(attrs, slog.Int("unlogged", unlogged))...)
}

// memberText reports whether msg is a member's own text: a default message or a reply, not
// from a bot, a webhook or the system.
func memberText(msg *discord.Message) bool {
	return (msg.Type == discord.MessageTypeDefault || msg.Type == discord.MessageTypeReply) &&
		!msg.Author.Bot && !msg.Author.System && msg.WebhookID == nil
}

// queueReply queues j's reply, keyed by its channel. Dropped or expired, it gives the channel's
// cooldown back.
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
// mention leading the text instead), then counts the use on the queue's bookkeeping context. A
// refusal for permissions pauses the channel; another failure gives the cooldown back.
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
