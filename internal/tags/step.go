package tags

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/shadowlog"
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
	// maxChannels bounds the cooldowns held at once (reply.NewCooldowns).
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
// channel; in the channel's cooldown or pause, or with nothing to send, it claims and sends nothing. A tag the author may
// not use (its allowed roles) is passed like an unknown name: no claim, no cooldown, no log line
// at Info. It reads the settings, the index, the cooldowns and the gateway caches only: no
// database, no Discord (ADR 0014 §1). In Shadow, and with tags.shadow on, it logs what it would
// post (throttled: shadowHit), by the same cooldown, and passes without claiming, so a later step
// (references) may answer the message.
func (m *Module) OnMessage(ctx context.Context, msg *core.Message) (core.Verdict, error) {
	if msg.Claimed != "" {
		return core.Pass, nil
	}
	e := msg.Event
	dm := &e.Message
	if !reply.MemberText(dm) {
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
	silent := m.silentPrefix(&s)
	verdict := core.Claim
	if silent {
		verdict = core.Pass
	}
	who := m.callerOf(e.ChannelID, dm, c.args)
	r, now := m.renderer.call(t, who), m.now()
	if r.empty() {
		m.log.DebugContext(ctx, "tag call empty", slog.String("tag", t.name), slog.Uint64("channel", uint64(e.ChannelID)))
		return verdict, nil
	}
	if !m.mayAnswer(e.ChannelID, now, s.Cooldown, silent) {
		m.log.DebugContext(ctx, "tag call in cooldown", slog.String("tag", t.name),
			slog.Uint64("channel", uint64(e.ChannelID)))
		return verdict, nil
	}
	if silent {
		m.shadowHit(ctx, t, dm, who, r)
		return verdict, nil
	}
	j := &replyJob{
		channel: e.ChannelID, tagID: t.id, name: t.name, msg: r, caller: who, at: now,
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

// callerOf is dm's author in ch, calling a tag with args.
func (m *Module) callerOf(ch snowflake.ID, dm *discord.Message, args string) caller {
	return caller{
		userID: dm.Author.ID, name: reply.ShownName(dm.Author, dm.Member), channelID: ch, args: args,
		avatar: reply.AvatarURL(dm.Author, dm.Member, m.guild),
	}
}

// mayAnswer reports whether ch may get an answer at now, and if so starts its cooldown. A silent one
// starts one of its own: the shared one would keep a real /tag from answering in public.
func (m *Module) mayAnswer(ch snowflake.ID, now time.Time, cooldown time.Duration, silent bool) bool {
	if silent {
		return !m.cool.Active(ch, ch, now) && m.quiet.Allow(ch, ch, now, cooldown)
	}
	return m.cool.Allow(ch, ch, now, cooldown)
}

// shadowHit logs who's call dm of t, which shadow mode doesn't answer with r, throttled at Info, and records it
// in the shadow log.
func (m *Module) shadowHit(ctx context.Context, t *entry, dm *discord.Message, who caller, r rendered) {
	level, attrs := m.shadow.Next(m.now(), slog.LevelInfo, []slog.Attr{
		slog.String("tag", t.name), slog.Uint64("channel", uint64(who.channelID)), slog.Uint64("user", uint64(who.userID)),
	})
	m.log.LogAttrs(ctx, level, "would answer tag", attrs...)
	m.would.Record(ctx, shadowlog.Entry{
		Kind: shadowlog.KindTag, Channel: who.channelID, Message: dm.ID, Content: dm.Content, Users: []snowflake.ID{who.userID},
		Detail: shadowlog.Detail{Name: t.name, Text: r.shown(), Deletes: t.deleteCall},
	})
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
			m.cool.Release(j.channel, j.at, j.cooldown)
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
		Content: j.msg.text, Embeds: j.msg.embeds(), AllowedMentions: allowedMentions(j.msg, j.caller),
		Flags: j.msg.flags(0),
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
		m.cool.Pause(j.channel, m.now())
		m.log.WarnContext(ctx, "tag replies paused: missing permissions", slog.Uint64("channel", uint64(j.channel)),
			slog.Int("code", int(discorderr.Classify(err).Code)))
		return nil
	default:
		m.cool.Release(j.channel, j.at, j.cooldown)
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
// (Calls not deleted) and logged, the warnings throttled (reply.LogEvery); the reply stays.
func (m *Module) deleteCall(ctx context.Context, j *replyJob) {
	attrs := []slog.Attr{slog.String("tag", j.name), slog.Uint64("channel", uint64(j.channel)), slog.Uint64("message", uint64(j.call))}
	if !actionq.Attempt(ctx, routeDelete) {
		m.deleteFails.Add(1)
		level, all := m.deletes.Next(m.now(), slog.LevelWarn, attrs)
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
		level, all := m.deletes.Next(m.now(), slog.LevelWarn, append(attrs, slog.Int("code", int(discorderr.Classify(err).Code))))
		m.log.LogAttrs(ctx, level, "tag call not deleted: missing permissions", all...)
	default:
		m.deleteFails.Add(1)
		level, all := m.deletes.Next(m.now(), slog.LevelWarn, append(attrs, slog.Any("err", err)))
		m.log.LogAttrs(ctx, level, "tag call not deleted", all...)
	}
}

// countUse counts one use of tag id from an interaction, on ctx.
func (m *Module) countUse(ctx context.Context, id int64) error {
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	return addUse(ctx, m.pool, m.guild, id)
}
