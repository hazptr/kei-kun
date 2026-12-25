// Package welcome is the welcome module (ADR 0037): it posts one of the server's tags in a channel for
// each new member, and pings them where the tag does. The tag's text is the tags module's, read through
// tagtext. Handlers read the event, the caches and memory; a queue does the posting.
package welcome

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/shadowlog"
	"github.com/hazptr/kei-kun/internal/tagtext"
)

// Name is the module's name and settings group.
const Name = "welcome"

// Permissions is what the module's own calls need.
const Permissions = discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionEmbedLinks

const (
	// itemBytes is an item: a user ID and its closures.
	itemBytes = 512
	// routePost is the route of the one call.
	routePost actionq.Route = "post"
)

var routes = []actionq.Route{routePost} //nolint:gochecknoglobals // shared by every item, never written

// queueConfig is the queue's configuration: room for as many welcomes as recent lets through, paused by
// global and on transient failures. One later than a minute is stale.
func queueConfig(global actionq.GlobalLimit) actionq.Config {
	return actionq.Config{
		Workers: 1, MaxItems: maxRecent, MaxBytes: maxRecent * itemBytes, Timeout: 10 * time.Second, Bookkeeping: 5 * time.Second,
		BacklogDepth: maxRecent, BacklogAge: 30 * time.Second, Global: global, MaxAge: time.Minute,
		Pause: actionq.PauseConfig{After: 5, Window: time.Minute, First: 5 * time.Second, Max: time.Minute},
	}
}

// discordREST is what the module does on Discord (the client's REST API).
type discordREST interface {
	CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error)
}

// guildCache is what the module reads from the gateway caches (the client's Caches).
type guildCache interface {
	core.RoleCache
	Channel(channelID snowflake.ID) (discord.GuildChannel, bool)
	MemberPermissionsInChannel(channel discord.GuildChannel, member discord.Member) discord.Permissions
}

// identity is the bot's own user ID (the client).
type identity interface {
	ID() snowflake.ID
}

// shadowLog keeps what the module would have done (shadowlog.Recorder). Record never waits.
type shadowLog interface {
	Record(ctx context.Context, e shadowlog.Entry)
}

// Deps are the module's dependencies.
type Deps struct {
	Settings core.Source[Settings]
	GuildID  snowflake.ID // the bound server
	REST     discordREST
	Caches   guildCache
	Self     identity
	Tags     tagtext.Source // the tag that is the message
	// Global pauses the queue while a global rate-limit reset is pending; nil never pauses.
	Global actionq.GlobalLimit
	Would  shadowLog // keeps what Shadow would have done
	Now    func() time.Time
	Log    *slog.Logger
}

// Module is the welcome module.
type Module struct {
	settings core.Source[Settings]
	guild    snowflake.ID
	rest     discordREST
	caches   guildCache
	self     identity
	tags     tagtext.Source
	would    shadowLog
	now      func() time.Time
	log      *slog.Logger
	queue    *actionq.Queue
	recent   recent
	// inShadow: the module runs in Shadow (ADR 0020 §1), set by EnterShadow before it is registered.
	inShadow bool

	posted, skipped atomic.Int64  // since the start; skipped: past the limit
	refusedIn       atomic.Uint64 // the channel Discord refused a post in, none posted since; 0: none
}

var (
	_ core.Shadowable   = (*Module)(nil)
	_ core.Listener     = (*Module)(nil)
	_ core.Worker       = (*Module)(nil)
	_ core.Drainer      = (*Module)(nil)
	_ core.Reporter     = (*Module)(nil)
	_ core.Permissioned = (*Module)(nil)
)

// New returns the module.
func New(d Deps) *Module {
	log := d.Log.With(slog.String("module", Name))
	return &Module{
		settings: d.Settings, guild: d.GuildID, rest: d.REST, caches: d.Caches, self: d.Self, tags: d.Tags, would: d.Would,
		now: d.Now, log: log, queue: actionq.New(queueConfig(d.Global), d.Now, log),
	}
}

// Name implements core.Module.
func (*Module) Name() string { return Name }

// EnterShadow implements core.Shadowable: from here the module records what it would post. Called
// once, before the host starts the module.
func (m *Module) EnterShadow() { m.inShadow = true }

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// Jobs implements core.Worker: the queue's worker, which outlives it until Drain.
func (m *Module) Jobs() []core.Job { return []core.Job{m.queue.Job()} }

// Drain implements core.Drainer: it does the queued work within ctx and stops the queue's worker.
func (m *Module) Drain(ctx context.Context) error {
	return m.queue.Drain(ctx) //nolint:wrapcheck // the host names the module
}

// Listen implements core.Listener: joins and member updates, a member's in order.
func (m *Module) Listen(subs *core.Subscriptions) {
	core.On(subs, func(e *events.GuildMemberJoin) snowflake.ID { return e.Member.User.ID }, m.onJoin)
	core.On(subs, func(e *events.GuildMemberUpdate) snowflake.ID { return e.Member.User.ID }, m.onUpdate)
}

func (m *Module) onJoin(ctx context.Context, e *events.GuildMemberJoin) error {
	if joined(&e.Member) {
		m.welcome(ctx, e.Member.User.ID)
	}
	return nil
}

func (m *Module) onUpdate(ctx context.Context, e *events.GuildMemberUpdate) error {
	if accepted(&e.OldMember, &e.Member) {
		m.welcome(ctx, e.Member.User.ID)
	}
	return nil
}

// welcome queues user's welcome, unless nothing can be posted now, they were just welcomed, or too
// many were.
func (m *Module) welcome(ctx context.Context, user snowflake.ID) {
	s := m.settings.Current()
	if _, ok := m.ready(&s); !ok {
		return
	}
	switch m.recent.take(user, m.now()) {
	case verdictAgain:
		return
	case verdictFull:
		m.skipped.Add(1)
		return
	case verdictPost:
	}
	m.queue.Enqueue(ctx, actionq.Item{
		Key: user, Name: Name, Routes: routes, Size: itemBytes,
		Run: func(ctx context.Context) error { return m.post(ctx, user) },
		Drop: func() int {
			m.recent.giveBack(user)
			return 1
		},
	})
}

// post posts user's welcome as the settings, the tag and the member are now, or in Shadow records it.
// Nothing when something keeps it from being posted meanwhile, or the member is gone.
func (m *Module) post(ctx context.Context, user snowflake.ID) error {
	s := m.settings.Current()
	tag, ok := m.ready(&s)
	member, here := m.caches.Member(m.guild, user)
	if !ok || !here || !joined(&member) { // gone, or back and yet to accept the rules
		m.recent.giveBack(user)
		return nil
	}
	if m.inShadow {
		m.log.InfoContext(ctx, "would welcome", slog.Uint64("channel", uint64(s.Channel)))
		m.would.Record(ctx, shadowlog.Entry{
			Kind: shadowlog.KindWelcome, Channel: s.Channel, Users: []snowflake.ID{user}, Detail: shadowlog.Detail{Name: tag.Name},
		})
		return nil
	}
	a, ok := m.tags.Answer(tag.ID, tagtext.Caller{
		Name:    discordfmt.Defuse(reply.ShownName(member.User, &member)),
		Mention: discord.UserMention(user),
		Channel: discord.ChannelMention(s.Channel),
		Avatar:  reply.AvatarURL(member.User, &member, m.guild),
	})
	if !ok || blank(&a) { // changed since ready
		m.recent.giveBack(user)
		return nil
	}
	_, err := m.rest.CreateMessage(s.Channel, message(&a, user), rest.WithCtx(ctx))
	actionq.Observe(ctx, routePost, err)
	if err != nil {
		if discorderr.Classify(err).Kind == discorderr.Refused {
			m.refusedIn.Store(uint64(s.Channel))
		}
		return fmt.Errorf("post welcome in %d: %w", s.Channel, err)
	}
	m.refusedIn.Store(0)
	m.posted.Add(1)
	return nil
}

// message is a as user's welcome. It pings them if a's text mentions them through {mention}, and
// nobody else, whatever is in it.
func message(a *tagtext.Answer, user snowflake.ID) discord.MessageCreate {
	mc := discord.MessageCreate{Content: a.Content, AllowedMentions: &discord.AllowedMentions{}}
	if a.Embed != nil {
		mc.Embeds = []discord.Embed{*a.Embed}
	}
	if a.Mentions {
		mc.AllowedMentions.Users = []snowflake.ID{user}
	}
	return mc
}

// ready is the tag to post; false while anything keeps it from being posted, or the tags aren't loaded
// yet.
func (m *Module) ready(s *Settings) (tagtext.Tag, bool) {
	tag, ok := m.tags.Named(s.Tag)
	return tag, ok && m.tagProblem(s) == nil && m.placeProblem(s, tag) == nil
}

// sample is what tag shows a member with every placeholder filled.
func (m *Module) sample(tag tagtext.Tag) (tagtext.Answer, bool) {
	return m.tags.Answer(tag.ID, tagtext.Caller{
		Name: "a", Mention: "a", Channel: "a", Avatar: "https://cdn.discordapp.com/embed/avatars/0.png",
	})
}

// blank reports whether a has nothing to send: a tag of {args} alone.
func blank(a *tagtext.Answer) bool { return a.Embed == nil && strings.TrimSpace(a.Content) == "" }

// placeProblem is what keeps tag from being posted in the channel; nil when nothing does, as far as
// the caches know. The zero tag asks for no more than a text does.
func (m *Module) placeProblem(s *Settings, tag tagtext.Tag) *core.Problem {
	fix := core.FixSetting(Name, keyChannel)
	if s.Channel == 0 {
		return &core.Problem{State: core.StateDegraded, Text: msgHealthNoChannel(), Fix: fix}
	}
	if _, ok := m.caches.Guild(m.guild); !ok { // before READY, or in an outage
		return nil
	}
	ch, ok := m.caches.Channel(s.Channel)
	if !ok {
		return &core.Problem{State: core.StateDegraded, Text: msgHealthChannelDeleted(), Fix: fix}
	}
	need := Permissions
	if a, ok := m.sample(tag); !ok || a.Embed == nil {
		need = need.Remove(discord.PermissionEmbedLinks)
	}
	if missing := m.missing(ch, need); len(missing) > 0 {
		return &core.Problem{
			State: core.StateDegraded, Subject: core.ChannelID(s.Channel), Text: core.MsgMissingPermission(strings.Join(missing, ", ")),
		}
	}
	return nil
}

// missing names the permissions of need the bot lacks in ch; none when the caches can't tell.
func (m *Module) missing(ch discord.GuildChannel, need discord.Permissions) []string {
	me, err := core.CachedMember(m.caches, m.guild, m.self.ID())
	if err != nil {
		return nil
	}
	return core.PermissionNames(need.Remove(m.caches.MemberPermissionsInChannel(ch, me)))
}

// tagProblem is why there is no message; nil when there is one, or the tags aren't loaded yet, which is
// their module's to report.
func (m *Module) tagProblem(s *Settings) *core.Problem {
	fix := core.FixSetting(Name, keyTag)
	tag, ok := m.tags.Named(s.Tag)
	switch state := m.tags.State(); {
	case s.Tag == "":
		return &core.Problem{State: core.StateDegraded, Text: msgHealthNoTag(), Fix: fix}
	case state == tagtext.StateOff:
		return &core.Problem{State: core.StateDegraded, Text: msgHealthTagsOff()}
	case state == tagtext.StateReady && !ok:
		return &core.Problem{State: core.StateDegraded, Text: msgHealthTagUnknown(s.Tag), Fix: fix}
	}
	if a, ok := m.sample(tag); ok && blank(&a) {
		return &core.Problem{State: core.StateDegraded, Text: msgHealthTagEmpty(tag.Name), Fix: fix}
	}
	return nil
}

// Health implements core.Reporter: how many welcomes were posted and skipped, what keeps them from
// being posted, and the queue.
func (m *Module) Health(ctx context.Context) core.Health {
	var h core.Health
	s := m.settings.Current()
	tag, _ := m.tags.Named(s.Tag)
	place := m.placeProblem(&s, tag)
	for _, p := range []*core.Problem{place, m.tagProblem(&s)} {
		if p != nil {
			h.Add(*p)
		}
	}
	if place == nil && m.refusedIn.Load() == uint64(s.Channel) {
		h.Add(core.Problem{State: core.StateDegraded, Subject: core.ChannelID(s.Channel), Text: msgHealthRefused()})
	}
	h.Headline(msgHealthPosted(), core.Count(m.posted.Load()))
	if n := m.skipped.Load(); n > 0 {
		h.Headline(msgHealthSkipped(), core.Count(n))
	}
	m.queue.Report(ctx, &h, msgHealthQueue())
	return h
}
