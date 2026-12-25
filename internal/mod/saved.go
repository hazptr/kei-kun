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
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/reply"
)

// Saved commands (ADR 0034, ADR 0035): "!name @member" in a message warns the member, times them out
// or kicks them, with the saved reason; "!name" as a reply too, but for a kick. The chain step
// (OnMessage) reads memory only and queues the call; the queue's item does what the command's slash
// form does and answers in the channel.

// The queue's sizes and budgets.
const (
	savedWorkers = 2
	savedItems   = 100
	savedBytes   = 1 << 20
	// savedTimeout bounds one call: the reads and the action. What follows has the bookkeeping's time.
	savedTimeout = 15 * time.Second
	// savedMaxAge expires a call queued this long, and refuses a message this old (Discord sends the
	// ones missed after a lost connection): the conversation has moved on.
	savedMaxAge = time.Minute
	// savedSlack is how much earlier than a new timeout's end a running one may end and still count as
	// the same: a call repeated, or two staff at once.
	savedSlack = time.Minute
	// savedAgain is how long after a member's case of a warning or kick a call does nothing: the same.
	savedAgain = time.Minute

	// The routes of the actions' Discord calls, and of the answer. No item lists the answer's: a
	// channel the bot can't write in never holds an action. A warning has none.
	routeTimeout     actionq.Route = "timeout"
	routeKick        actionq.Route = "kick"
	routeSavedAnswer actionq.Route = "answer"
)

// savedRoutes is Item.Routes of a call of command: a pause of one action never holds another.
func savedRoutes(command string) []actionq.Route {
	switch command {
	case ActionTimeout:
		return []actionq.Route{routeTimeout}
	case ActionKick:
		return []actionq.Route{routeKick}
	default:
		return nil
	}
}

// savedConfig is the queue's configuration: paused by global and on transient failures.
func savedConfig(global actionq.GlobalLimit) actionq.Config {
	return actionq.Config{
		Workers: savedWorkers, MaxItems: savedItems, MaxBytes: savedBytes, Timeout: savedTimeout,
		Bookkeeping: bookkeepingTimeout, BacklogDepth: savedItems / 2, BacklogAge: savedMaxAge / 2,
		Global: global, MaxAge: savedMaxAge,
		Pause: actionq.PauseConfig{After: 5, Window: time.Minute, First: 5 * time.Second, Max: time.Minute},
	}
}

// savedCall is a call of a saved command to carry out.
type savedCall struct {
	saved   SavedCommand
	actor   Actor
	channel snowflake.ID
	message snowflake.ID // the call, which the answer replies to
	target  snowflake.ID // 0 with refusal
	// notUser: the target is the author of a message a bot, a webhook or the system wrote.
	notUser bool
	refusal core.Msg // why the message names no member to act on; zero for none
}

// OnMessage implements core.Trigger: a member's message starting with a prefix and the name of a
// saved command they may use claims the message and queues the action, keyed by the member it is
// for. A call by anyone else passes like an unknown name, without an answer. It reads the settings
// and the gateway caches only (ADR 0014 §1).
func (m *Module) OnMessage(ctx context.Context, msg *core.Message) (core.Verdict, error) {
	dm := &msg.Event.Message
	saved := m.settings.Current().SavedCommands
	if msg.Claimed != "" || len(saved) == 0 || !reply.MemberText(dm) {
		return core.Pass, nil
	}
	t, args, actor, ok := m.savedFor(ctx, dm, saved)
	if !ok {
		return core.Pass, nil
	}
	c := &savedCall{saved: *t, actor: actor, channel: msg.Event.ChannelID, message: dm.ID}
	c.target, c.notUser, c.refusal = savedTarget(dm, args, t.Command != ActionKick)
	if m.now().Sub(dm.ID.Time()) >= savedMaxAge {
		c.refusal = msgSavedTooOld()
	}
	item := actionq.Item{
		Key: c.target, Name: "saved command", Routes: savedRoutes(t.Command), Size: m.savedSize(c),
		Run:  func(ctx context.Context) error { return m.runSaved(ctx, c) },
		Drop: func() int { m.savedNotDone(ctx, c); return 1 },
	}
	if refused(c.refusal) { // only an answer
		item.Key, item.Routes = dm.Author.ID, nil
	}
	m.savedQueue.Enqueue(ctx, item)
	return core.Claim, nil
}

// savedFor is the saved command dm calls and its author may use, the text after its name, and the
// author. A name they may not use counts as unknown, so a shorter prefix may still find one.
func (m *Module) savedFor(ctx context.Context, dm *discord.Message, saved []SavedCommand) (*SavedCommand, string, Actor, bool) {
	setting, _ := m.prefix()
	for _, p := range m.prefixes.Of(setting) {
		c, ok := reply.ParseCall(dm.Content, p)
		if !ok {
			continue
		}
		name := reply.FoldName(c.Name)
		i := slices.IndexFunc(saved, func(c SavedCommand) bool { return reply.FoldName(c.Name) == name })
		if i < 0 {
			continue
		}
		mem, err := core.MemberFromCache(m.caches, m.guild, dm.Author.ID, dm.Member)
		if err != nil || !m.mayUse(mem, &saved[i]) {
			m.log.DebugContext(ctx, "saved command not allowed", slog.String("name", saved[i].Name),
				slog.Uint64("user", uint64(dm.Author.ID)), slog.Any("err", err))
			continue
		}
		return &saved[i], c.Args, Actor{Username: dm.Author.Username, Member: mem, Via: cases.SourceBot}, true
	}
	return nil, "", Actor{}, false
}

// mayUse is whether mem may use c: they hold one of its roles, or its command's capability, with
// which they could do the same with the slash command.
func (m *Module) mayUse(mem core.Member, c *SavedCommand) bool {
	return slices.ContainsFunc(mem.RoleIDs, func(r snowflake.ID) bool { return slices.Contains(c.Roles, r) }) ||
		m.access.Can(mem, memberCap(c.Command))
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
// names, or without any text and with replies the author of the message it replies to. notUser is an author who
// is none (a bot, a webhook, the system), refusal why there is no one member. Mentions further on in
// the text are only text.
func savedTarget(dm *discord.Message, args string, replies bool) (id snowflake.ID, notUser bool, refusal core.Msg) {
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
	case !replies || args != "" || dm.Type != discord.MessageTypeReply || dm.ReferencedMessage == nil:
		return 0, false, msgSavedNoMember()
	}
	a := dm.ReferencedMessage.Author
	return a.ID, a.Bot || a.System || dm.ReferencedMessage.WebhookID != nil, core.Msg{}
}

// savedResult is what the answer to a call says.
type savedResult struct {
	msg    core.Msg
	done   bool         // carried out: the saved reason follows
	member snowflake.ID // whom it pings: the member warned or timed out; 0 for nobody
	noCase bool         // the action's case couldn't be recorded
}

// runSaved carries c out and answers it, on the queue's bookkeeping time: the action may have
// spent the item's.
func (m *Module) runSaved(ctx context.Context, c *savedCall) error {
	res, err := m.takeSaved(ctx, c)
	answering, cancel := m.savedQueue.Bookkeeping(ctx)
	defer cancel()
	m.answerSaved(answering, c, res)
	return err
}

// takeSaved reads c's member from Discord, checks the action as its slash command does (but for
// prepareSaved's rules) and carries it out, unless it was just done. It is tried once: one without
// a clear answer may have happened.
func (m *Module) takeSaved(ctx context.Context, c *savedCall) (savedResult, error) {
	if refused(c.refusal) {
		return savedResult{msg: c.refusal}, nil
	}
	t, name, refusal, err := m.savedMember(ctx, c)
	if err != nil || refused(refusal) {
		return savedResult{msg: refusal}, err
	}
	p, until, refusal, err := m.prepareSaved(c, t)
	switch {
	case err != nil:
		return savedResult{msg: msgUnavailable()}, fmt.Errorf("saved %s of %d: %w", c.saved.Command, c.target, err)
	case refused(refusal):
		return savedResult{msg: refusal}, nil
	}
	if refusal, err = m.savedAlready(ctx, c, t, until); err != nil || refused(refusal) {
		return savedResult{msg: refusal}, err
	}
	out, refusal, err := p.Run(ctx)
	switch {
	case err != nil: // a warning's case, without which there is none
		return savedResult{msg: msgSavedNoCase()}, fmt.Errorf("saved %s of %d: %w", c.saved.Command, c.target, err)
	case refused(refusal):
		return savedResult{msg: refusal}, nil
	case !out.Done:
		return savedResult{msg: out.Answer()}, fmt.Errorf("saved %s: %w", c.saved.Command, out.Err)
	}
	res := savedResult{done: true, member: c.target, noCase: out.Case == 0}
	switch c.saved.Command {
	case ActionWarn:
		res.msg = msgSavedWarned(discord.UserMention(c.target))
	case ActionTimeout:
		res.msg = msgSavedDone(discord.UserMention(c.target), discordfmt.Full(until))
	default: // a kick: they are gone, so nobody to ping
		res.msg, res.member = msgSavedKicked(discordfmt.Inline(name)), 0
	}
	return res, nil
}

// savedMember reads c's member from Discord, with the name they show. With an error the refusal is
// what the answer says.
func (m *Module) savedMember(ctx context.Context, c *savedCall) (t Target, name string, refusal core.Msg, err error) {
	t = Target{ID: c.target, Bot: c.notUser}
	if c.notUser {
		return t, "", core.Msg{}, nil
	}
	u, mem, err := people.Find(ctx, m.rest, m.guild, c.target)
	switch {
	case errors.Is(err, people.ErrNoUser):
		return Target{}, "", msgNotMember(), nil
	case err != nil:
		return Target{}, "", msgUnavailable(), fmt.Errorf("saved %s: %w", c.saved.Command, err)
	}
	t.Bot, t.Member = u.Bot || u.System, mem
	return t, reply.ShownName(u, mem), core.Msg{}, nil
}

// prepareSaved checks c's action on t as its slash command does, with two differences: who may use
// the saved command is no target, and the caller's own rank counts for a kick alone, which doesn't
// end by itself (ADR 0035 §2, §3). until is the end a timeout will set.
func (m *Module) prepareSaved(c *savedCall, t Target) (p Prepared, until time.Time, refusal core.Msg, err error) {
	o := Options{Reason: c.saved.Reason}
	rules := targetRules{member: true, exempt: func(mem core.Member) bool { return m.mayUse(mem, &c.saved) }}
	switch c.saved.Command {
	case ActionWarn:
		p, refusal, err = m.prepareWarn(c.actor, t, o, rules)
	case ActionTimeout:
		o.Duration, rules.botRank = duration.Format(c.saved.Duration), true
		return m.prepareTimeout(c.actor, t, o, rules)
	case ActionKick:
		rules.botRank, rules.actorRank = true, true
		p, refusal, err = m.prepareKick(c.actor, t, o, rules)
	default: // never: the setting takes no other
		err = fmt.Errorf("unknown command %q", c.saved.Command)
	}
	return p, time.Time{}, refusal, err
}

// savedAlready is why c does nothing on t since it was just done (ADR 0034 §4, ADR 0035 §4): a timeout
// that runs as long as one until until, or a case of the same warning or kick within savedAgain. Calls
// about one member run one after the other, so the next call sees what this one does. With an error
// the refusal is what the answer says.
func (m *Module) savedAlready(ctx context.Context, c *savedCall, t Target, until time.Time) (core.Msg, error) {
	if c.saved.Command == ActionTimeout {
		if now := t.Member.CommunicationDisabledUntil; now != nil && now.After(until.Add(-savedSlack)) {
			return msgSavedAlready(discordfmt.Full(*now)), nil
		}
		return core.Msg{}, nil
	}
	at, found, err := m.cases.LastWithin(ctx, m.db, m.guild, t.ID, c.saved.Command, savedAgain)
	switch {
	case err != nil:
		return msgSavedNoDatabase(), fmt.Errorf("saved %s: %w", c.saved.Command, err)
	case !found:
		return core.Msg{}, nil
	case c.saved.Command == ActionWarn:
		return msgSavedAlreadyWarned(discordfmt.Relative(at)), nil
	default:
		return msgSavedAlreadyKicked(discordfmt.Relative(at)), nil
	}
}

// answerSaved answers c in its channel, as a reply to the call, or without the reference when the
// call is gone. It pings nobody but the member warned or timed out. A failure is logged: what was done stands
// in the mod log.
func (m *Module) answerSaved(ctx context.Context, c *savedCall, res savedResult) {
	attrs := []slog.Attr{slog.Uint64("channel", uint64(c.channel)), slog.Uint64("message", uint64(c.message))}
	if !actionq.Attempt(ctx, routeSavedAnswer) {
		m.log.LogAttrs(ctx, slog.LevelWarn, "saved command not answered: answers paused", attrs...)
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
		m.log.LogAttrs(ctx, slog.LevelWarn, "saved command not answered", append(attrs, slog.Any("err", err))...)
	}
}

// savedNotDone says in c's channel that c, dropped from the queue, was not done. It waits in the log
// posts' queue, since a drop makes no Discord call.
func (m *Module) savedNotDone(ctx context.Context, c *savedCall) {
	if refused(c.refusal) { // it was only an answer
		return
	}
	name, target := discordfmt.Inline(c.saved.Name), discord.UserMention(c.target)
	text := m.locales.ForServer().Text(msgSavedNotDone(name, target))
	m.posts.Enqueue(context.WithoutCancel(ctx), c.channel, logpost.Post{Content: text})
}

// savedText is the answer's text, in the server's language: res, and once the action is carried out
// the saved reason as it was written.
func (m *Module) savedText(c *savedCall, res savedResult) string {
	p := m.locales.ForServer()
	text := p.Text(res.msg)
	if res.noCase {
		text += " " + p.Text(msgSavedNoCase())
	}
	if res.done && c.saved.Reason != "" {
		text += "\n" + c.saved.Reason
	}
	return text
}

// savedHealth adds to h what keeps every message from calling a saved command, when there are any.
func (m *Module) savedHealth(h *core.Health) {
	if len(m.settings.Current().SavedCommands) == 0 {
		return
	}
	setting, ok := m.prefix()
	switch {
	case !ok:
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthPrefixUnread(), Fix: m.prefixFix, Part: m.Name() + "." + KeySavedCommands})
	case len(m.prefixes.Of(setting)) == 0:
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthPrefixUnset(), Fix: m.prefixFix, Part: m.Name() + "." + KeySavedCommands})
	}
}
