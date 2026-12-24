package mod

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/reply"
)

// Saved timeouts (ADR 0034): "!name @member" in a message, or "!name" as a reply, times the member
// out for the saved length and reason. The chain step (OnMessage) reads memory only and queues the
// call; the queue's item does what /timeout does and answers in the channel.

// The queue's sizes and budgets.
const (
	savedWorkers = 2
	savedItems   = 100
	savedBytes   = 1 << 20
	// savedTimeout bounds one call: the read of the member and the timeout. What follows has the
	// bookkeeping's time.
	savedTimeout = 15 * time.Second
	// savedMaxAge expires a call queued this long: the conversation has moved on.
	savedMaxAge = time.Minute
	// savedSlack is how much earlier than a new timeout's end a running one may end and still count as
	// the same: a call repeated, or two staff at once.
	savedSlack = time.Minute

	// routeTimeout is the timeout's route, routeSavedAnswer the answer's. No item lists the
	// answer's: a channel the bot can't write in never holds a timeout.
	routeTimeout     actionq.Route = "timeout"
	routeSavedAnswer actionq.Route = "answer"
)

// savedRoutes is Item.Routes of a call about a member.
var savedRoutes = []actionq.Route{routeTimeout} //nolint:gochecknoglobals // shared by every item, never written

// savedConfig is the queue's configuration: paused by global and on transient failures.
func savedConfig(global actionq.GlobalLimit) actionq.Config {
	return actionq.Config{
		Workers: savedWorkers, MaxItems: savedItems, MaxBytes: savedBytes, Timeout: savedTimeout,
		Bookkeeping: bookkeepingTimeout, BacklogDepth: savedItems / 2, BacklogAge: savedMaxAge / 2,
		Global: global, MaxAge: savedMaxAge,
		Pause: actionq.PauseConfig{After: 5, Window: time.Minute, First: 5 * time.Second, Max: time.Minute},
	}
}

// savedCall is a call of a saved timeout to carry out.
type savedCall struct {
	saved   SavedTimeout
	actor   Actor
	channel snowflake.ID
	message snowflake.ID // the call, which the answer replies to
	target  snowflake.ID // 0 with refusal
	// notUser: the target is the author of a message a bot, a webhook or the system wrote.
	notUser bool
	refusal core.Msg // why the message names no member to act on; zero for none
}

// OnMessage implements core.Trigger: a member's message starting with a prefix and the name of a
// saved timeout they may use claims the message and queues the timeout, keyed by the member it is
// for. A call by anyone else passes like an unknown name, without an answer. It reads the settings
// and the gateway caches only (ADR 0014 §1).
func (m *Module) OnMessage(ctx context.Context, msg *core.Message) (core.Verdict, error) {
	dm := &msg.Event.Message
	saved := m.settings.Current().SavedTimeouts
	if msg.Claimed != "" || len(saved) == 0 || !reply.MemberText(dm) {
		return core.Pass, nil
	}
	t, args, actor, ok := m.savedFor(ctx, dm, saved)
	if !ok {
		return core.Pass, nil
	}
	c := &savedCall{saved: *t, actor: actor, channel: msg.Event.ChannelID, message: dm.ID}
	c.target, c.notUser, c.refusal = savedTarget(dm, args)
	item := actionq.Item{
		Key: c.target, Name: "saved timeout", Routes: savedRoutes, Size: m.savedSize(c),
		Run: func(ctx context.Context) error { return m.runSaved(ctx, c) },
	}
	if refused(c.refusal) { // only an answer
		item.Key, item.Routes = dm.Author.ID, nil
	}
	m.savedQueue.Enqueue(ctx, item)
	return core.Claim, nil
}

// savedFor is the saved timeout dm calls and its author may use, the text after its name, and the
// author. A name they may not use counts as unknown, so a shorter prefix may still find one.
func (m *Module) savedFor(ctx context.Context, dm *discord.Message, saved []SavedTimeout) (*SavedTimeout, string, Actor, bool) {
	setting, _ := m.prefix()
	for _, p := range m.prefixes.Of(setting) {
		c, ok := reply.ParseCall(dm.Content, p)
		if !ok {
			continue
		}
		name := reply.FoldName(c.Name)
		i := slices.IndexFunc(saved, func(t SavedTimeout) bool { return reply.FoldName(t.Name) == name })
		if i < 0 {
			continue
		}
		mem, err := core.MemberFromCache(m.caches, m.guild, dm.Author.ID, dm.Member)
		if err != nil || !m.mayUse(mem, &saved[i]) {
			m.log.DebugContext(ctx, "saved timeout not allowed", slog.String("name", saved[i].Name),
				slog.Uint64("user", uint64(dm.Author.ID)), slog.Any("err", err))
			continue
		}
		return &saved[i], c.Args, Actor{Username: dm.Author.Username, Member: mem, Via: cases.SourceBot}, true
	}
	return nil, "", Actor{}, false
}

// mayUse is whether mem may use t: they hold one of its roles, or mod.timeout, with which they
// could do the same with /timeout.
func (m *Module) mayUse(mem core.Member, t *SavedTimeout) bool {
	return slices.ContainsFunc(mem.RoleIDs, func(r snowflake.ID) bool { return slices.Contains(t.Roles, r) }) ||
		m.access.Can(mem, CapTimeout)
}

// The words that name a member: an ID, or mentions, one or several without a space between.
var (
	idWord      = regexp.MustCompile(`^\d{15,20}$`)
	mentionWord = regexp.MustCompile(`^(?:<@!?\d{15,20}>)+$`)
)

// memberIn is the member word names, 0 for none, and whether it names several.
func memberIn(word string) (id snowflake.ID, several bool) {
	switch {
	case mentionWord.MatchString(word):
		if strings.Count(word, "<") > 1 {
			return 0, true
		}
		word = strings.Trim(word, "<@!>")
	case !idWord.MatchString(word):
		return 0, false
	}
	id, err := snowflake.Parse(word)
	if err != nil { // over 64 bits
		return 0, false
	}
	return id, false
}

// savedTarget is whom dm, a call with args after the name, is about: the member its first word
// names, or without any text the author of the message it replies to. notUser is an author who
// is none (a bot, a webhook, the system), refusal why there is no one member. Mentions further on in
// the text are only text.
func savedTarget(dm *discord.Message, args string) (id snowflake.ID, notUser bool, refusal core.Msg) {
	word, after := reply.CutWord(args)
	id, several := memberIn(word)
	if id != 0 {
		second, _ := reply.CutWord(after)
		next, more := memberIn(second)
		several = more || next != 0
	}
	switch {
	case several:
		return 0, false, msgSavedOneMember()
	case id != 0:
		return id, false, core.Msg{}
	case args != "" || dm.Type != discord.MessageTypeReply || dm.ReferencedMessage == nil:
		return 0, false, msgSavedNoMember()
	}
	a := dm.ReferencedMessage.Author
	return a.ID, a.Bot || a.System || dm.ReferencedMessage.WebhookID != nil, core.Msg{}
}

// savedResult is what the answer to a call says.
type savedResult struct {
	msg    core.Msg
	member snowflake.ID // whom it pings: the member timed out; 0 for nobody
	noCase bool         // the timeout's case couldn't be recorded
}

// runSaved carries c out and answers it, on the queue's bookkeeping time: the timeout may have
// spent the item's.
func (m *Module) runSaved(ctx context.Context, c *savedCall) error {
	res, err := m.timeOutSaved(ctx, c)
	answering, cancel := m.savedQueue.Bookkeeping(ctx)
	defer cancel()
	m.answerSaved(answering, c, res)
	return err
}

// timeOutSaved reads c's member from Discord, checks the timeout as /timeout does (but the
// caller's own rank, ADR 0034 §2) and carries it out, unless they are timed out as long already.
// The timeout is tried once: one without a clear answer may have happened.
func (m *Module) timeOutSaved(ctx context.Context, c *savedCall) (savedResult, error) {
	if refused(c.refusal) {
		return savedResult{msg: c.refusal}, nil
	}
	t := Target{ID: c.target, Bot: c.notUser}
	if !c.notUser {
		u, mem, err := people.Find(ctx, m.rest, m.guild, c.target)
		switch {
		case errors.Is(err, people.ErrNoUser):
			return savedResult{msg: msgNotMember()}, nil
		case err != nil:
			return savedResult{msg: msgUnavailable()}, fmt.Errorf("saved timeout: %w", err)
		}
		t.Bot, t.Member = u.Bot || u.System, mem
	}
	p, until, refusal, err := m.prepareTimeout(c.actor, t, Options{Reason: c.saved.Reason, Duration: duration.Format(c.saved.Duration)},
		targetRules{member: true, botRank: true, exempt: func(mem core.Member) bool { return m.mayUse(mem, &c.saved) }})
	switch {
	case err != nil:
		return savedResult{msg: msgUnavailable()}, fmt.Errorf("saved timeout of %d: %w", c.target, err)
	case refused(refusal):
		return savedResult{msg: refusal}, nil
	}
	if now := t.Member.CommunicationDisabledUntil; now != nil && now.After(until.Add(-savedSlack)) {
		return savedResult{msg: msgSavedAlready(discordfmt.Full(*now))}, nil
	}
	out, refusal, err := p.Run(ctx)
	switch {
	case err != nil:
		return savedResult{msg: msgUnavailable()}, fmt.Errorf("saved timeout of %d: %w", c.target, err)
	case refused(refusal):
		return savedResult{msg: refusal}, nil
	case !out.Done:
		return savedResult{msg: out.Answer()}, fmt.Errorf("saved timeout: %w", out.Err)
	}
	return savedResult{
		msg: msgSavedDone(discord.UserMention(c.target), discordfmt.Full(until)), member: c.target, noCase: out.Case == 0,
	}, nil
}

// answerSaved answers c in its channel, as a reply to the call, or without the reference when the
// call is gone. It pings nobody but the member timed out. A failure is logged: what was done stands
// in the mod log.
func (m *Module) answerSaved(ctx context.Context, c *savedCall, res savedResult) {
	attrs := []slog.Attr{slog.Uint64("channel", uint64(c.channel)), slog.Uint64("message", uint64(c.message))}
	if !actionq.Attempt(ctx, routeSavedAnswer) {
		m.log.LogAttrs(ctx, slog.LevelWarn, "saved timeout not answered: answers paused", attrs...)
		return
	}
	mc := discord.MessageCreate{
		Content: m.savedText(c, res), AllowedMentions: &discord.AllowedMentions{},
		MessageReference: &discord.MessageReference{MessageID: &c.message},
	}
	if res.member != 0 {
		mc.AllowedMentions.Users = []snowflake.ID{res.member}
	}
	_, err := m.rest.CreateMessage(c.channel, mc, rest.WithCtx(ctx))
	actionq.Observe(ctx, routeSavedAnswer, err)
	if err != nil && discorderr.UnknownReference(err) {
		mc.MessageReference = nil
		_, err = m.rest.CreateMessage(c.channel, mc, rest.WithCtx(ctx))
		actionq.Observe(ctx, routeSavedAnswer, err)
	}
	if err != nil {
		m.log.LogAttrs(ctx, slog.LevelWarn, "saved timeout not answered", append(attrs, slog.Any("err", err))...)
	}
}

// savedText is the answer's text, in the server's language: res, and once the member is timed out
// the saved reason as it was written.
func (m *Module) savedText(c *savedCall, res savedResult) string {
	p := m.locales.ForServer()
	text := p.Text(res.msg)
	if res.noCase {
		text += " " + p.Text(msgSavedNoCase())
	}
	if res.member != 0 && c.saved.Reason != "" {
		text += "\n" + c.saved.Reason
	}
	return text
}

// savedHealth adds to h what keeps every message from calling a saved timeout, when there are any.
func (m *Module) savedHealth(h *core.Health) {
	if len(m.settings.Current().SavedTimeouts) == 0 {
		return
	}
	setting, ok := m.prefix()
	switch {
	case !ok:
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthPrefixUnread(), Fix: m.prefixFix, Part: m.Name() + "." + KeySavedTimeouts})
	case len(m.prefixes.Of(setting)) == 0:
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthPrefixUnset(), Fix: m.prefixFix, Part: m.Name() + "." + KeySavedTimeouts})
	}
}
