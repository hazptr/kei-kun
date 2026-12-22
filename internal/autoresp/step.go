package autoresp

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
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/reply"
)

// The response queue's sizes and budgets, the tag replies' (docs/autoresp.md).
const (
	queueWorkers = 2
	// queueSize and queueBytes bound the waiting responses; past either one is dropped. An item
	// holds a rendered message of at most 2000 UTF-16 units: ≤ ~7 KiB.
	queueSize  = 100
	queueBytes = 1 << 20
	// sendTimeout bounds one response: the send, its one retry without the reference, the delete.
	sendTimeout = 15 * time.Second
	// useTimeout bounds the use counted after a send.
	useTimeout = 5 * time.Second
	// backlogDepth and backlogAge make health Degraded.
	backlogDepth = 50
	backlogAge   = 30 * time.Second
	// maxAge expires a response queued this long: the conversation has moved on.
	maxAge = time.Minute
	// routeSend is the responses' route: CreateMessage, the retry included.
	routeSend actionq.Route = "send"
	// routeDelete is the deletion of a matched message after its response. No item lists it: a
	// paused delete route skips the deletions (actionq.Attempt) and holds no response.
	routeDelete actionq.Route = "delete"
)

// sendRoutes is every response's Item.Routes.
var sendRoutes = []actionq.Route{routeSend} //nolint:gochecknoglobals // shared by every item, never written

// queueConfig is the response queue's configuration: paused by global and on transient send
// failures, items expiring at maxAge.
func queueConfig(global actionq.GlobalLimit) actionq.Config {
	return actionq.Config{
		Workers: queueWorkers, MaxItems: queueSize, MaxBytes: queueBytes, Timeout: sendTimeout, Bookkeeping: useTimeout,
		BacklogDepth: backlogDepth, BacklogAge: backlogAge, Global: global, MaxAge: maxAge,
		Pause: actionq.PauseConfig{After: 5, Window: time.Minute, First: 5 * time.Second, Max: time.Minute},
	}
}

// coolKey is what a cooldown is held for: a rule in a channel.
type coolKey struct {
	rule    int64
	channel snowflake.ID
}

// response is one to send: rule's rendered message answering the member's message, which it then
// deletes if the rule says so, admitted at at.
type response struct {
	key      coolKey
	name     string // the rule's
	message  snowflake.ID
	author   snowflake.ID
	out      rendered
	reply    bool
	remove   bool // delete the message once the response was sent
	at       time.Time
	cooldown time.Duration
}

// OnMessage implements core.Trigger (ADR 0023): the first rule in match order that is allowed in
// the channel, isn't kept from the member's roles and matches their message claims it and queues its response; in the rule's
// cooldown, in a paused channel, or with nothing to send it claims and sends nothing. A member in
// autoresp.exempt is passed. It reads the rules, the cooldowns and the gateway caches only: no
// database, no Discord (ADR 0014 §1). In Shadow it logs what it would answer and passes.
func (m *Module) OnMessage(ctx context.Context, msg *core.Message) (core.Verdict, error) {
	dm := &msg.Event.Message
	if msg.Claimed != "" || !reply.MemberText(dm) || dm.Content == "" {
		return core.Pass, nil
	}
	set := m.rules.Load()
	if set == nil || len(set.rules) == 0 {
		return core.Pass, nil
	}
	ch, author := msg.Event.ChannelID, dm.Author.ID
	text := newSubject(dm.Content)
	at := m.placeOf(ch)
	if dm.Member != nil {
		at.roles = dm.Member.RoleIDs
	}
	r := set.find(&text, at)
	if r == nil || m.exempt(author, dm.Member) {
		return core.Pass, nil
	}
	attrs := []slog.Attr{slog.String("rule", r.name), slog.Uint64("channel", uint64(ch)), slog.Uint64("user", uint64(author))}
	if m.inShadow {
		level, all := m.shadow.Next(m.now(), slog.LevelInfo, attrs)
		m.log.LogAttrs(ctx, level, "would answer", all...)
		return core.Pass, nil
	}
	out := render(r.response, filled{
		user:    escapedName(reply.ShownName(dm.Author, dm.Member)),
		mention: discord.UserMention(author), channel: discord.ChannelMention(ch),
	}, r.captures(&text))
	if out.text == "" {
		m.log.LogAttrs(ctx, slog.LevelDebug, "auto response empty", attrs...)
		return core.Claim, nil
	}
	key, now := coolKey{rule: r.id, channel: ch}, m.now()
	if !m.cool.Allow(key, ch, now, r.cooldown) {
		m.log.LogAttrs(ctx, slog.LevelDebug, "auto response in cooldown", attrs...)
		return core.Claim, nil
	}
	m.enqueue(ctx, &response{
		key: key, name: r.name, message: dm.ID, author: author, out: out, reply: r.reply, remove: r.deleteMatch,
		at: now, cooldown: r.cooldown,
	})
	return core.Claim, nil
}

// placeOf is ch as the rules' channel lists see it: a thread counts as its parent.
func (m *Module) placeOf(ch snowflake.ID) place {
	p := place{channel: ch}
	c, ok := m.caches.Channel(ch)
	if !ok {
		return p
	}
	th, ok := c.(discord.GuildThread)
	if !ok {
		p.known = true
		return p
	}
	if parent := th.ParentID(); parent != nil {
		p.parent, p.known = *parent, true
	}
	return p
}

// exempt reports whether the author is in autoresp.exempt, from the caches (the event's member
// roles, the cached guild's owner and roles' permissions). A guild or role the cache lacks reads
// as not exempt (ADR 0018 §9); the miss is counted.
func (m *Module) exempt(user snowflake.ID, member *discord.Member) bool {
	mem, err := core.MemberFromCache(m.caches, m.guild, user, member)
	if err != nil {
		m.accessMisses.Add(1)
		return false
	}
	return m.access.In(mem, ScopeExempt)
}

// enqueue queues r, keyed by its channel. Dropped or expired, it gives the cooldown back and
// leaves the matched message.
func (m *Module) enqueue(ctx context.Context, r *response) {
	m.queue.Enqueue(ctx, actionq.Item{
		Key:    r.key.channel,
		Name:   "auto response",
		Routes: sendRoutes,
		Run:    func(ctx context.Context) error { return m.respond(ctx, r) },
		Drop: func() int {
			m.cool.Release(r.key, r.at, r.cooldown)
			return 1
		},
		Size: m.size(r),
	})
}

// respond sends r, deletes the matched message when the rule says so (only once the response went
// out), then counts the use on the queue's bookkeeping context. A refusal for permissions pauses
// the channel; another failure gives the cooldown back; neither deletes the message.
func (m *Module) respond(ctx context.Context, r *response) error {
	ch := r.key.channel
	err := m.send(ctx, ch, r)
	switch {
	case err == nil:
	case discorderr.MissingPermissions(err):
		m.cool.Pause(ch, m.now())
		m.log.WarnContext(ctx, "auto responses paused: missing permissions", slog.Uint64("channel", uint64(ch)),
			slog.Int("code", int(discorderr.Classify(err).Code)))
		return nil
	default:
		m.cool.Release(r.key, r.at, r.cooldown)
		return fmt.Errorf("send auto response %q in %d: %w", r.name, ch, err)
	}
	if r.remove {
		m.deleteMessage(ctx, r)
	}
	bk, cancel := m.queue.Bookkeeping(ctx)
	defer cancel()
	if err := addUse(bk, m.pool, m.guild, r.key.rule); err != nil {
		m.log.ErrorContext(bk, "count auto response use", slog.String("rule", r.name), slog.Any("err", err))
	}
	return nil
}

// send posts r in ch, once more without the reference when Discord says the message it replies
// to is unknown. Each call is observed under the send route.
func (m *Module) send(ctx context.Context, ch snowflake.ID, r *response) error {
	var to snowflake.ID
	if r.reply {
		to = r.message
	}
	mc := r.out.message(r.author, to)
	_, err := m.rest.CreateMessage(ch, mc, rest.WithCtx(ctx))
	actionq.Observe(ctx, routeSend, err)
	if err != nil && mc.MessageReference != nil && discorderr.UnknownReference(err) {
		mc.MessageReference = nil
		_, err = m.rest.CreateMessage(ch, mc, rest.WithCtx(ctx))
		actionq.Observe(ctx, routeSend, err)
	}
	return err //nolint:wrapcheck // the caller names the send
}

// deleteMessage deletes the message r answered, observed under the delete route; while that
// route is paused it isn't tried (actionq.Attempt). The message already gone is no failure; any
// other failure, and a deletion not tried, is counted for health (Messages not deleted) and
// logged, the warnings throttled (reply.LogEvery); the response stays.
func (m *Module) deleteMessage(ctx context.Context, r *response) {
	ch := r.key.channel
	attrs := []slog.Attr{slog.String("rule", r.name), slog.Uint64("channel", uint64(ch)), slog.Uint64("message", uint64(r.message))}
	warn := func(why string, extra ...slog.Attr) {
		m.deleteFails.Add(1)
		level, all := m.deletes.Next(m.now(), slog.LevelWarn, append(append(attrs, slog.String("reason", why)), extra...))
		m.log.LogAttrs(ctx, level, "matched message not deleted", all...)
	}
	if !actionq.Attempt(ctx, routeDelete) {
		warn("deletes paused")
		return
	}
	err := m.rest.DeleteMessage(ch, r.message, rest.WithCtx(ctx))
	actionq.Observe(ctx, routeDelete, err)
	switch {
	case err == nil:
	case discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownMessage:
		m.log.LogAttrs(ctx, slog.LevelDebug, "matched message gone before its delete", attrs...)
	case discorderr.MissingPermissions(err):
		warn("missing permissions", slog.Int("code", int(discorderr.Classify(err).Code)))
	default:
		warn("failed", slog.Any("err", err))
	}
}
