// Package reports lets members report a message (the Report to staff message command) or a member
// (/report) to staff (ADR 0038): one post a message in the reports channel, with a copy of it, who
// reported it and a Done button. Nothing is stored: the post is the record, found again by its
// Message button and what it shows.
package reports

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/sync/semaphore"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// Name is the module's name and settings group.
const Name = "reports"

// Permissions is what the module needs in the reports channel.
const Permissions = discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionEmbedLinks |
	discord.PermissionReadMessageHistory

// pingPermission is what pinging a role takes that not everyone may ping.
const pingPermission = discord.PermissionMentionEveryone

// Command and option names, and the modal's input: also the interaction paths and data keys.
const (
	// CmdReport is the message command's English name, its path ("/Report to staff") and gate key.
	CmdReport = "Report to staff"

	cmdReport   = "report"
	optMember   = "member"
	optReason   = "reason"
	inputReason = "reason"

	sendPattern = "/send/{token}"
)

// forgetEvery is how often what is kept in memory about members is looked through for what is over.
const forgetEvery = time.Minute

// discordREST is what the module calls on Discord.
type discordREST interface {
	GetMember(guildID, userID snowflake.ID, opts ...rest.RequestOpt) (*discord.Member, error)
	GetMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) (*discord.Message, error)
	GetMessages(channelID, around, before, after snowflake.ID, limit int, opts ...rest.RequestOpt) ([]discord.Message, error)
	CreateMessage(channelID snowflake.ID, messageCreate discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error)
	UpdateMessage(channelID, messageID snowflake.ID, messageUpdate discord.MessageUpdate, opts ...rest.RequestOpt) (*discord.Message, error)
}

// guildCache is what the module reads from the gateway caches: the channel, and who can see it.
type guildCache interface {
	core.RoleCache
	Channel(channelID snowflake.ID) (discord.GuildChannel, bool)
	MemberPermissionsInChannel(channel discord.GuildChannel, member discord.Member) discord.Permissions
}

// identity is the bot's own user ID; 0 until READY, so read it per use.
type identity interface {
	ID() snowflake.ID
}

// locales picks each output's printer (i18n.Locales).
type locales interface {
	ForInteraction(i discord.Interaction) *i18n.Printer
	ForServer() *i18n.Printer
	Descriptions(m core.Msg) map[discord.Locale]string
}

// Deps are the module's dependencies.
type Deps struct {
	GuildID  snowflake.ID // the bound server
	Settings core.Source[Settings]
	REST     discordREST
	Caches   guildCache
	Self     identity
	Locales  locales
	// Dashboard is the dashboard's origin, for the Member button; "" without one.
	Dashboard string
	Now       func() time.Time
	Log       *slog.Logger
}

// Module is the reports module.
type Module struct {
	guild     snowflake.ID
	settings  core.Source[Settings]
	rest      discordREST
	caches    guildCache
	self      identity
	locales   locales
	dashboard string
	now       func() time.Time
	log       *slog.Logger

	copies copies
	limits limits
	// lock runs one change of the reports' posts at a time: a report reads the channel and posts or
	// edits, Done reads the post and edits it.
	lock *semaphore.Weighted
	// failed is that Discord didn't take the last report, until one gets through.
	failed atomic.Bool
}

var (
	_ core.Commander        = (*Module)(nil)
	_ core.MessageCommander = (*Module)(nil)
	_ core.Interactive      = (*Module)(nil)
	_ core.Worker           = (*Module)(nil)
	_ core.Capable          = (*Module)(nil)
	_ core.Permissioned     = (*Module)(nil)
	_ core.Reporter         = (*Module)(nil)
)

// New returns the module.
func New(d Deps) *Module {
	return &Module{
		guild: d.GuildID, settings: d.Settings, rest: d.REST, caches: d.Caches, self: d.Self, locales: d.Locales,
		dashboard: linkable(d.Dashboard), now: d.Now, log: d.Log.With(slog.String("module", Name)), lock: semaphore.NewWeighted(1),
	}
}

// Name implements core.Module.
func (*Module) Name() string { return Name }

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// Commands implements core.Commander: /report, open to everyone.
func (m *Module) Commands() []core.Command {
	maxLen := maxReason
	return []core.Command{{
		Create: discord.SlashCommandCreate{
			Name: cmdReport, Description: msgCmdReport().English(), DescriptionLocalizations: m.locales.Descriptions(msgCmdReport()),
			Contexts: []discord.InteractionContextType{discord.InteractionContextTypeGuild},
			Options: []discord.ApplicationCommandOption{
				discord.ApplicationCommandOptionUser{
					Name: optMember, Description: msgOptMember().English(), Required: true,
					DescriptionLocalizations: m.locales.Descriptions(msgOptMember()),
				},
				discord.ApplicationCommandOptionString{
					Name: optReason, Description: msgOptReason().English(), Required: true, MaxLength: &maxLen,
					DescriptionLocalizations: m.locales.Descriptions(msgOptReason()),
				},
			},
		},
		Caps:    map[string]core.CapID{"/" + cmdReport: core.Public},
		Offered: map[string]func() bool{"/" + cmdReport: m.taken},
		Mount:   func(r handler.Router) { r.SlashCommand("/"+cmdReport, m.slashReport) },
	}}
}

// taken reports whether reports have somewhere to go: a channel is set.
func (m *Module) taken() bool { return m.settings.Current().Channel != 0 }

// MessageCommands implements core.MessageCommander: Report to staff, open to everyone.
func (m *Module) MessageCommands() []core.MessageCommand {
	return []core.MessageCommand{{
		Create: discord.MessageCommandCreate{
			Name: CmdReport, NameLocalizations: m.locales.Descriptions(msgCmdReportMessage()),
			Contexts: []discord.InteractionContextType{discord.InteractionContextTypeGuild},
		},
		Handle:  m.reportMessage,
		Cap:     core.Public,
		Offered: m.taken,
	}}
}

// Components implements core.Interactive: the modal of Report to staff, its copy's token in the
// custom ID, and a post's Done button.
func (m *Module) Components(r handler.Router) {
	r.Modal(sendPattern, m.modalSend)
	r.ButtonComponent(donePattern, m.buttonDone)
}

// ComponentCaps implements core.Interactive.
func (*Module) ComponentCaps() map[string]core.CapID {
	return map[string]core.CapID{sendPattern: core.Public, donePattern: CapHandle}
}

// Jobs implements core.Worker: the job that forgets the copies and the members' reports whose time is
// over.
func (m *Module) Jobs() []core.Job {
	return []core.Job{core.Every("forget", func() time.Duration { return forgetEvery }, func(context.Context) error {
		now := m.now()
		m.copies.forget(now)
		m.limits.forget(now)
		return nil
	})}
}

// Health implements core.Reporter: Degraded while no report can be sent, the role can't be pinged, or
// Discord didn't take the last report.
func (m *Module) Health(context.Context) core.Health {
	var h core.Health
	set := m.settings.Current()
	ch, problem := m.channel(set)
	switch {
	case problem != nil:
		h.Add(*problem)
		return h
	case m.failed.Load():
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthFailed()})
	}
	if ch != nil && set.Role != 0 {
		if p := m.pingProblem(set.Role, ch); p != nil {
			h.Add(*p)
		}
	}
	return h
}
