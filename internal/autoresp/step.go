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
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/extstatus"
	"github.com/hazptr/kei-kun/internal/imagetext"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// The response queue's sizes and budgets, the tag replies' (docs/autoresp.md).
const (
	queueWorkers = 2
	// queueSize and queueBytes bound the waiting responses; past either one is dropped. An item
	// holds a rendered message of at most 2000 UTF-16 units and a tag's embed of at most 6000 and
	// its links: ≤ ~50 KiB, a text's ≤ ~7 KiB.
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
		Pause: actionq.DefaultPause(),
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
	from     imagetext.Source // the message's file it answers; 0: its text
	of       about            // what to say under it
	remove   bool             // delete the message once the response was sent
	at       time.Time
	cooldown time.Duration
}

// asked is the member's message a rule answers.
type asked struct {
	id, channel, author snowflake.ID
	content             string
	fill                filled
}

func (m *Module) askedBy(ch snowflake.ID, dm *discord.Message) asked {
	name := reply.ShownName(dm.Author, dm.Member)
	return asked{id: dm.ID, channel: ch, author: dm.Author.ID, content: dm.Content, fill: filled{
		user: escapedName(name), name: name, avatar: reply.AvatarURL(dm.Author, dm.Member, m.guild),
		mention: discord.UserMention(dm.Author.ID), channel: discord.ChannelMention(ch),
	}}
}

// OnMessage implements core.Trigger (ADR 0023): the first rule in match order that is allowed in
// the channel, isn't kept from the member's roles and matches their message claims it and queues its response; in the rule's
// cooldown, in a paused channel, or with nothing to send it claims and sends nothing. It claims the text alone, so
// that a support hint may read the image, unless the rule deletes the message. A member in
// autoresp.exempt is passed, as is a message no rule's text matches: its image may be answered later
// (TakeText), or its log. A rule in its cooldown leaves a message about an extension with a status update to the
// support hint (ADR 0044 §4). It reads the rules, the cooldowns, the published snapshots and the gateway caches
// only: no database, no Discord (ADR 0014 §1). In Shadow it logs what it would answer and passes.
func (m *Module) OnMessage(ctx context.Context, msg *core.Message) (core.Verdict, error) {
	dm := &msg.Event.Message
	if msg.Claimed != "" || !reply.MemberText(dm) || dm.Content == "" {
		return core.Pass, nil
	}
	set := m.rules.Load()
	if set == nil || len(set.rules) == 0 {
		return core.Pass, nil
	}
	ch := msg.Event.ChannelID
	text := newSubject(dm.Content)
	r := set.find(&text, m.placeOf(ch, dm.Member))
	if r == nil || m.exempt(dm.Author.ID, dm.Member) {
		return core.Pass, nil
	}
	kept := m.respondTo(ctx, m.askedBy(ch, dm), r, r.captures(&text), 0, func() about { return m.typedAbout(dm.Content) })
	if !kept || m.inShadow {
		return core.Pass, nil
	}
	if r.deleteMatch {
		return core.Claim, nil
	}
	return core.ClaimText, nil
}

// TakeText implements imagetext.Taker: a member's log and image are wanted where a rule reads such files, in a
// paused channel too (a match there still keeps a hint away), unless a rule matches the message's text,
// which was answered then, or in Shadow logged. One rule answers a message: once one matched the log, none
// looks at the image, which in Shadow is still read for others.
func (m *Module) TakeText(msg *core.Message) imagetext.Take {
	dm := &msg.Event.Message
	set := m.rules.Load()
	if msg.Claimed != "" || set == nil || !reply.MemberText(dm) {
		return imagetext.Take{}
	}
	at := m.placeOf(msg.Event.ChannelID, dm.Member)
	log, image := set.reads(imagetext.FromLog, at), set.reads(imagetext.FromImage, at)
	if !log && !image {
		return imagetext.Take{}
	}
	if dm.Content != "" {
		if text := newSubject(dm.Content); set.find(&text, at) != nil {
			return imagetext.Take{}
		}
	}
	if m.exempt(dm.Author.ID, dm.Member) {
		return imagetext.Take{}
	}
	a := m.askedBy(at.channel, dm)
	matched := false // by one file after the other, on one goroutine
	return imagetext.Take{Log: log, Image: image, Read: func(ctx context.Context, from imagetext.Source, text imagetext.Text) bool {
		if matched {
			return false
		}
		matched = m.onFile(ctx, a, at, from, text.Lines)
		return matched && !m.inShadow
	}}
}

// onFile answers a's file, of which lines were read, by the first rule in use now that reads such files
// in at and matches them. It reports whether one matched: in its cooldown or with nothing to send too,
// as such a message with typed text is claimed, unless its rule leaves it to the hint. In Shadow nothing is
// answered.
func (m *Module) onFile(ctx context.Context, a asked, at place, from imagetext.Source, lines []imagetext.Line) (matched bool) {
	set := m.rules.Load()
	if len(lines) == 0 || !set.reads(from, at) {
		return false
	}
	s := newImageSubject(lines)
	r := set.findIn(from, &s, at)
	if r == nil {
		return false
	}
	return m.respondTo(ctx, a, r, r.image.captures(&s), from, func() about {
		if from == imagetext.FromLog { // the names in one have nothing to do with the error
			return about{}
		}
		return m.screenAbout(a.content, lines)
	})
}

func lineTexts(lines []imagetext.Line) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.Text
	}
	return out
}

// respondTo queues r's response to a, whose text or file from from it matched with c, unless it is in its
// cooldown, the channel is paused or there is nothing to send, its tag gone included. names gives what a is about, asked only where it matters. It
// reports whether r keeps the message: not one about an extension with an update while r is in its cooldown. In
// Shadow it logs the answer instead, which takes the cooldown as a sent one would.
func (m *Module) respondTo(ctx context.Context, a asked, r *rule, c captures, from imagetext.Source, names func() about) (kept bool) {
	attrs := []slog.Attr{slog.String("rule", r.name), slog.Uint64("channel", uint64(a.channel)), slog.Uint64("user", uint64(a.author))}
	if from != 0 {
		attrs = append(attrs, slog.String("source", from.String()))
	}
	if id := r.answer.tag; id != 0 {
		t, ok := m.tags.Tag(id)
		if !ok {
			m.log.LogAttrs(ctx, slog.LevelDebug, "auto response tag unavailable", append(attrs, slog.Int64("tag_id", id))...)
			return true
		}
		attrs = append(attrs, slog.String("tag", t.Name))
	}
	out := m.fill(r.answer, a.fill, c)
	if out.empty() {
		m.log.LogAttrs(ctx, slog.LevelDebug, "auto response empty", attrs...)
		return true
	}
	key, now := coolKey{rule: r.id, channel: a.channel}, m.now()
	if !m.cool.Allow(key, a.channel, now, r.cooldown) {
		m.log.LogAttrs(ctx, slog.LevelDebug, "auto response in cooldown", attrs...)
		return m.updates.Current().Len() == 0 || !m.cool.Cooling(key, now) || m.toTell(names(), a.author, now).update == ""
	}
	var of about
	if r.showExt || m.updates.Current().Len() > 0 {
		of = m.toTell(names(), a.author, now)
	}
	if !r.showExt {
		of.pkg = ""
	}
	if m.inShadow {
		m.wouldAnswer(ctx, a, r, out, from, of, attrs)
		return true
	}
	if of.update != "" {
		m.updates.Tell(a.author, of.update, now)
	}
	m.enqueue(ctx, &response{
		key: key, name: r.name, message: a.id, author: a.author, out: out, from: from, of: of,
		// A misread must not delete a message, and an answer to a file says which.
		reply: r.reply || from != 0, remove: r.deleteMatch && from == 0, at: now, cooldown: r.cooldown,
	})
	return true
}

// wouldAnswer logs out, the answer of r to a with attrs, in place of sending it. An update without room isn't in it.
func (m *Module) wouldAnswer(ctx context.Context, a asked, r *rule, out rendered, from imagetext.Source, of about, attrs []slog.Attr) {
	if of.pkg != "" {
		attrs = append(attrs, slog.String("extension", of.pkg))
	}
	var links []shadowlog.Link
	if u, ok := m.updates.Current().Get(of.update); ok && out.fits(m.updateText(of)) {
		attrs = append(attrs, slog.String("update", u.ID))
		links = []shadowlog.Link{{Text: extstatus.Title(discordfmt.Truncate(discordfmt.Plain(of.name), maxExtName)).English(), URL: u.URL}}
	}
	level, all := m.shadow.Next(m.now(), slog.LevelInfo, attrs)
	m.log.LogAttrs(ctx, level, "would answer", all...)
	if from != 0 { // text read in a file isn't stored: its placeholders stay as written
		out = m.fill(r.answer, a.fill, captures{})
	}
	m.would.Record(ctx, shadowlog.Entry{
		Kind: shadowlog.KindAutoResponse, Channel: a.channel, Message: a.id, Content: a.content, Users: []snowflake.ID{a.author},
		Detail: shadowlog.Detail{
			Name: r.name, Text: out.shown(), Links: links, Deletes: r.deleteMatch && from == 0,
			Image: from == imagetext.FromImage, Log: from == imagetext.FromLog,
		},
	})
}

// toTell is of without an update its author was told of lately.
func (m *Module) toTell(of about, author snowflake.ID, now time.Time) about {
	if m.updates.Told(author, of.update, tellAgain, now) {
		of.update = ""
	}
	return of
}

// placeOf is ch as the rules' channel lists see it, a thread counting as its parent, for member, nil
// for one the event doesn't carry.
func (m *Module) placeOf(ch snowflake.ID, member *discord.Member) place {
	p := place{channel: ch}
	if member != nil {
		p.roles = member.RoleIDs
	}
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
			m.updates.Untell(r.author, r.of.update, r.at)
			return 1
		},
		Size: m.size(r),
	})
}

// respond sends r with its lines (the extension's, the status update's, From the image or log), deletes the matched message when the rule says so (only once the response went
// out), then counts the use on the queue's bookkeeping context. A refusal for permissions pauses
// the channel; another failure gives the cooldown back; neither deletes the message.
func (m *Module) respond(ctx context.Context, r *response) error {
	ch := r.key.channel
	told, err := m.send(ctx, ch, r)
	if err != nil || !told {
		m.updates.Untell(r.author, r.of.update, r.at)
	}
	switch {
	case err == nil:
	case r.from != 0 && discorderr.UnknownReference(err): // the file is gone: nothing left to answer
		m.cool.Release(r.key, r.at, r.cooldown)
		m.log.DebugContext(ctx, "file gone before its auto response", slog.String("source", r.from.String()), slog.String("rule", r.name), slog.Uint64("channel", uint64(ch)))
		return nil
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
// to is unknown, unless it answers that message's file. Each call is observed under the send route. told
// reports whether it ends with a status update.
func (m *Module) send(ctx context.Context, ch snowflake.ID, r *response) (told bool, err error) {
	var to snowflake.ID
	if r.reply {
		to = r.message
	}
	source := ""
	switch r.from {
	case imagetext.FromImage:
		source = "-# " + m.locales.ForServer().Text(msgFromImage())
	case imagetext.FromLog:
		source = "-# " + m.locales.ForServer().Text(msgFromLog())
	}
	ext, update := m.extensionLine(ctx, r.of.pkg), m.updateText(r.of)
	if !r.out.fits(ext, update, source) {
		update = ""
	}
	out := r.out.under(ext, update, source)
	mc := out.message(r.author, to)
	_, err = m.rest.CreateMessage(ch, mc, rest.WithCtx(ctx))
	actionq.Observe(ctx, routeSend, err)
	if err != nil && r.from == 0 && mc.MessageReference != nil && discorderr.UnknownReference(err) {
		mc.MessageReference = nil
		_, err = m.rest.CreateMessage(ch, mc, rest.WithCtx(ctx))
		actionq.Observe(ctx, routeSend, err)
	}
	return update != "", err //nolint:wrapcheck // the caller names the send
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
