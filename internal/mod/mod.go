// Package mod holds the moderation commands: /case shows one case, /history a member's cases a
// page at a time, /reason edits a case's reason, /note and /warn open a case about a member (a
// warning DMs them), and /timeout, /untimeout, /kick, /ban, /tempban, /softban and /unban act on
// a member through Discord and open the action's case; a loop ends the temporary bans (expiry.go).
// What is done to members outside the bot opens cases too, from the audit log (native.go).
// Each is gated on a capability (ADR 0018: the host's gate checks it before the handler runs) and
// answers ephemerally. /purge and the message command Purge to here delete a channel's messages
// (purge.go), /slowmode sets its delay (slowmode.go), /lock and /unlock take writing from all but
// staff and give it back (locks.go, lockplan.go, lockwork.go), /lockdown does for every open channel at
// once (lockdown.go); each but the last needs its Discord permission in that
// channel (place.go) and leaves a row and a mod-log post (channelactions.go). A message gives a saved
// warning, timeout or kick by its name (saved.go), also for members of the roles it lists. The dashboard's
// Moderation section (section.go) shows the cases and takes the same actions through the same
// cores (cores.go, acts.go).
package mod

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"math"
	"strconv"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/banlock"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/memsize"
	"github.com/hazptr/kei-kun/internal/readback"
	"github.com/hazptr/kei-kun/internal/reply"
)

// pageSize is how many cases a /history page lists.
const pageSize = 10

// caseStore opens, reads and edits cases and keeps their mod-log posts (cases.Service).
type caseStore interface {
	Get(ctx context.Context, q db.DBTX, guildID snowflake.ID, number int) (cases.Case, bool, error)
	Search(ctx context.Context, q db.DBTX, guildID snowflake.ID, f cases.Filter) ([]cases.Case, error)
	History(ctx context.Context, q db.DBTX, guildID, targetID snowflake.ID, page, size int) (cases.Page, error)
	ByIDs(ctx context.Context, q db.DBTX, ids []int64) (map[int64]cases.Case, error)
	TimeoutsEnding(ctx context.Context, q db.DBTX, guildID snowflake.ID, ends map[snowflake.ID]time.Time) (map[snowflake.ID]cases.Case, error)
	Create(ctx context.Context, q db.DBTX, c cases.New) (cases.Case, error)
	CreateAudit(ctx context.Context, q db.DBTX, a cases.AuditAction) (cases.Case, bool, error)
	UpdateReason(ctx context.Context, q db.DBTX, guildID snowflake.ID, number int, e cases.ReasonEdit) (cases.Case, bool, error)
	SetDM(ctx context.Context, q db.DBTX, caseID int64, dm cases.DM) error
	Post(ctx context.Context, caseID int64, with logpost.Post)
	RefreshPost(ctx context.Context, c cases.Case)
	ByID(ctx context.Context, q db.DBTX, id int64) (cases.Case, bool, error)
	Close(ctx context.Context, q db.DBTX, caseID int64, end cases.End) (cases.Case, bool, error)
	BanSince(ctx context.Context, q db.DBTX, guildID, targetID snowflake.ID, since time.Time) (cases.Case, bool, error)
	LastWithin(ctx context.Context, q db.DBTX, guildID, targetID snowflake.ID, action string, window time.Duration) (time.Time, bool, error)
	SendDM(ctx context.Context, userID snowflake.ID, class cases.DMClass, embed discord.Embed) cases.DM
}

// discordREST is what the actions call on Discord, and the read of who takes a dashboard action and
// of its target (the client's Rest).
type discordREST interface {
	UpdateMember(guildID, userID snowflake.ID, mu discord.MemberUpdate, opts ...rest.RequestOpt) (*discord.Member, error)
	RemoveMember(guildID, userID snowflake.ID, opts ...rest.RequestOpt) error
	AddBan(guildID, userID snowflake.ID, deleteSpan time.Duration, opts ...rest.RequestOpt) error
	DeleteBan(guildID, userID snowflake.ID, opts ...rest.RequestOpt) error
	GetBan(guildID, userID snowflake.ID, opts ...rest.RequestOpt) (*discord.Ban, error)
	GetMember(guildID, userID snowflake.ID, opts ...rest.RequestOpt) (*discord.Member, error)
	GetUser(userID snowflake.ID, opts ...rest.RequestOpt) (*discord.User, error)
	GetMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) (*discord.Message, error)
	GetMessages(channelID, around, before, after snowflake.ID, limit int, opts ...rest.RequestOpt) ([]discord.Message, error)
	GetChannelPins(channelID snowflake.ID, before time.Time, limit int, opts ...rest.RequestOpt) (*discord.ChannelPins, error)
	DeleteMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) error
	BulkDeleteMessages(channelID snowflake.ID, messageIDs []snowflake.ID, opts ...rest.RequestOpt) error
	GetAuditLog(guildID, userID snowflake.ID, actionType discord.AuditLogEvent, before, after snowflake.ID, limit int,
		opts ...rest.RequestOpt) (*discord.AuditLog, error)
	UpdateChannel(channelID snowflake.ID, update discord.ChannelUpdate, opts ...rest.RequestOpt) (discord.Channel, error)
	GetChannel(channelID snowflake.ID, opts ...rest.RequestOpt) (discord.Channel, error)
	UpdatePermissionOverwrite(channelID, overwriteID snowflake.ID, update discord.PermissionOverwriteUpdate, opts ...rest.RequestOpt) error
	DeletePermissionOverwrite(channelID, overwriteID snowflake.ID, opts ...rest.RequestOpt) error
	CreateMessage(channelID snowflake.ID, message discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error)
}

// locales picks each output's printer (i18n.Locales).
type locales interface {
	ForInteraction(i discord.Interaction) *i18n.Printer
	ForServer() *i18n.Printer
	Descriptions(m core.Msg) map[discord.Locale]string
}

// memberCache resolves a target for mod.protected (core.MemberFromCache) and answers the role
// hierarchy, which needs the bot's own member, the channels' permissions, the roles a lock is for and
// who is timed out (the client's Caches).
type memberCache interface {
	core.RoleCache
	channelCache
	Roles(guildID snowflake.ID) iter.Seq[discord.Role]
	Members(guildID snowflake.ID) iter.Seq[discord.Member]
}

// identity is the bot's own user ID (the client); it is 0 until READY, so read it per use.
type identity interface {
	ID() snowflake.ID
}

// poster posts to the mod log (logpost.Poster); a call queues and never waits for Discord.
type poster interface {
	Enqueue(ctx context.Context, channelID snowflake.ID, p logpost.Post)
}

// Module is the moderation commands, the dashboard's Moderation section, the end of temporary bans,
// the cases for what is done outside the bot, the purges and the channels' locks.
type Module struct {
	settings core.Source[Settings]

	guild   snowflake.ID
	db      *pgxpool.Pool
	cases   caseStore
	rest    discordREST
	access  scopeChecker
	caches  memberCache
	self    identity
	locales locales
	posts   poster
	shared  core.Source[core.Shared]
	logs    func() []snowflake.ID // Deps.LogChannels
	global  actionq.GlobalLimit   // nil: never waits for it
	locks   *banlock.Locks
	woken   chan struct{} // holds one token: the unban loop should look again
	section Section
	once    *onceStore // the dashboard's actions about a person, by their dialog's ID
	now     func() time.Time
	log     *slog.Logger

	native nativeReader // the job's, for the audit log
	groups postGroups   // the posts of native cases

	queue *actionq.Queue // the purges and the locks' work, keyed by channel
	// The saved commands (saved.go): their queue, keyed by member, and the prefixes that call one.
	savedQueue *actionq.Queue
	savedSize  func(any) int64
	prefix     func() (setting string, ok bool) // Deps.Prefix
	prefixFix  *core.Fix
	prefixes   reply.Prefixes
	locking    *lockDesk
	previews   previewStore[purgePlan]
	lockdowns  previewStore[lockdownAsk]
	started    time.Time     // rows begun before it are an earlier run's
	purgeWait  time.Duration // how long a purge's or lock's answer waits for its result when set, by tests
	readWait   time.Duration // readback.Wait, but for tests
}

// How long a purge's answer waits for its result: the dashboard's requests end after 15 s, a command's
// after purgeCommandTimeout, and 500 messages take about 15 s.
const (
	dashboardWait = 10 * time.Second
	commandWait   = 40 * time.Second
)

// answerWait is how long the answer to a waits.
func (m *Module) answerWait(a Actor) time.Duration {
	switch {
	case m.purgeWait != 0:
		return m.purgeWait
	case a.Via == cases.SourceDashboard:
		return dashboardWait
	}
	return commandWait
}

// Deps are the module's dependencies.
type Deps struct {
	Settings core.Source[Settings]

	GuildID snowflake.ID // the bound server
	DB      *pgxpool.Pool
	Cases   caseStore    // keeps the cases, their posts and the members' DMs
	REST    discordREST  // the client's Rest
	Access  scopeChecker // answers mod.protected for a target Caches resolve
	Caches  memberCache  // the client's Caches; answers the role hierarchy too
	Self    identity     // the bot (the client)
	Locales locales
	Posts   poster                   // the mod log's lines about temporary bans and channel actions
	Shared  core.Source[core.Shared] // its channel
	// LogChannels are the channels the bot logs to as set now, which are never purged.
	LogChannels func() []snowflake.ID
	// Prefix is the prefixes that call a saved command as set now, separated by spaces, "" for none; false
	// while the setting can't be read. PrefixFix is where it is set.
	Prefix    func() (setting string, ok bool)
	PrefixFix *core.Fix
	// Global has the end of temporary bans, the purges, the locks and the saved commands wait while a global rate-limit reset is
	// pending (main's restlimit.Limiter); nil never waits.
	Global actionq.GlobalLimit
	// BanLocks is the ban lock, one for the bot: anti-spam takes it too.
	BanLocks *banlock.Locks
	Section  Section // the zero Section while the module isn't listed as a dashboard section
	// Now dates reason edits, timeouts, channel actions and every time of a temporary ban; a case's
	// opening time is the database's clock (cases.Service.Create).
	Now func() time.Time
	Log *slog.Logger
}

var (
	_ core.Commander    = (*Module)(nil)
	_ core.Interactive  = (*Module)(nil)
	_ core.Permissioned = (*Module)(nil)
	_ core.Capable      = (*Module)(nil)
	_ core.Scoped       = (*Module)(nil)
	_ core.Worker       = (*Module)(nil)
	_ core.Listener     = (*Module)(nil)
	_ core.Drainer      = (*Module)(nil)
	_ core.Reporter     = (*Module)(nil)
	_ core.Trigger      = (*Module)(nil)

	_ core.MessageCommander = (*Module)(nil)
)

// Permissions is what the actions need: /timeout and /untimeout, /kick, and /ban, /tempban,
// /softban and /unban (botPermission); View Audit Log, for what is done outside the bot (native.go);
// and purges, and slowmode in channels and in threads. Connect, which a purge or slowmode
// in a voice or stage channel needs too, is checked there (place.needs). Sending Messages and Read
// Message History are for the answers to saved commands too. A lock takes Manage Roles and
// the four permissions it changes, since Discord lets a bot set only those it has.
const Permissions = discord.PermissionModerateMembers | discord.PermissionKickMembers | discord.PermissionBanMembers |
	discord.PermissionViewAuditLog | discord.PermissionViewChannel | discord.PermissionReadMessageHistory |
	discord.PermissionManageMessages | discord.PermissionManageChannels | discord.PermissionManageThreads |
	discord.PermissionManageRoles | lockPermissions

// New returns the module.
func New(d Deps) *Module {
	log := d.Log.With(slog.String("module", "mod"))
	return &Module{
		settings: d.Settings, guild: d.GuildID, db: d.DB, cases: d.Cases, rest: d.REST, access: d.Access, caches: d.Caches, self: d.Self,
		locales: d.Locales, posts: d.Posts, shared: d.Shared, logs: d.LogChannels, global: d.Global, locks: d.BanLocks, woken: make(chan struct{}, 1),
		section: d.Section, once: newOnceStore(), now: d.Now, log: log,
		queue: actionq.New(queueConfig(d.Global), d.Now, log), started: d.Now(),
		savedQueue: actionq.New(savedConfig(d.Global), d.Now, log), savedSize: memsize.New().Of, prefix: d.Prefix, prefixFix: d.PrefixFix,
		locking: newLockDesk(), readWait: readback.Wait,
	}
}

// Name implements core.Module.
func (m *Module) Name() string { return "mod" }

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// Jobs implements core.Worker: the loop that ends temporary bans, the queue's workers (actions,
// which outlive it until Drain) and the saved commands', at start the end of what an earlier run left running, the feeder of
// the locks' work, the reading of the audit log and the posts of its groups.
func (m *Module) Jobs() []core.Job {
	tick := func() time.Duration { return nativeTick }
	return []core.Job{
		{Name: "unban", Run: m.unbanLoop},
		m.queue.Job(),
		{Name: "saved-commands", Run: m.savedQueue.Job().Run},
		{Name: "interrupted", Run: m.interrupt},
		{Name: "locks", Run: m.lockLoop},
		core.Every("native", tick, func(ctx context.Context) error { m.nativeStep(ctx); return nil }),
		core.Every("native-posts", tick, func(ctx context.Context) error { m.postGroupLines(ctx, false); return nil }),
	}
}

// Health implements core.Reporter: the temporary bans, the locks, what keeps native cases from being
// opened, the queue of purges and the locks' work, that of the saved commands, and what keeps messages
// from calling one.
func (m *Module) Health(ctx context.Context) core.Health {
	h := m.unbanHealth(ctx)
	m.lockHealth(ctx, &h) // before nativeHealth: it takes a problem in h as the temporary bans'
	m.nativeHealth(&h)
	m.queue.Report(ctx, &h, msgHealthActions())
	m.savedHealth(&h)
	m.savedQueue.Report(ctx, &h, msgHealthSaved())
	return h
}

// Commands implements core.Commander: /case, /history, /reason, /note, /warn, /timeout,
// /untimeout, /kick, /ban, /tempban, /softban, /unban, /purge, /slowmode, /lock, /unlock and /lockdown, each under
// its capability.
func (m *Module) Commands() []core.Command {
	minNumber := 1
	return append([]core.Command{
		m.command(cmdCase, msgCmdCase(), CapCasesView, m.slashCase, discord.ApplicationCommandOptionInt{
			Name: optNumber, Description: msgOptNumber().English(), DescriptionLocalizations: m.describe(msgOptNumber()),
			Required: true, MinValue: &minNumber,
		}),
		m.command(cmdHistory, msgCmdHistory(), CapCasesView, m.slashHistory, m.userOption(optMember, msgOptMember())),
	}, append(m.actionCommands(), m.channelCommands()...)...)
}

// Components implements core.Interactive: the /history page buttons, custom ID
// "/mod/history/<user>/<page>", a purge preview's Delete, "/mod/purge/<token>", and a lockdown
// preview's Lock, "/mod/lockdown/<token>".
func (m *Module) Components(r handler.Router) {
	r.ButtonComponent("/history/{user}/{page}", m.historyPage)
	r.ButtonComponent("/purge/{token}", m.purgeButton)
	r.ButtonComponent("/lockdown/{token}", m.lockdownButton)
}

// ComponentCaps implements core.Interactive: a page button is mod.cases.view, Delete mod.purge and
// Lock mod.lockdown, checked on each press (the ephemeral message outlives the role that opened it).
func (*Module) ComponentCaps() map[string]core.CapID {
	return map[string]core.CapID{"/history/{user}/{page}": CapCasesView, "/purge/{token}": CapPurge, "/lockdown/{token}": CapLockdown}
}

// slashCase answers /case <number>: the case's embed, or that there is no such case. One bounded
// database read comes before the answer, so it doesn't defer.
func (m *Module) slashCase(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	number := data.Int(optNumber)
	ctx, cancel := db.Bound(e.Ctx)
	defer cancel()
	c, found, err := m.cases.Get(ctx, m.db, m.guild, number)
	if err != nil {
		return fmt.Errorf("/case %d: %w", number, err)
	}
	if !found {
		return answer(e.CreateMessage, ephemeral(m.locales.ForInteraction(e.ApplicationCommandInteraction).Text(caseNotFound(number))), "answer /case")
	}
	return answer(e.CreateMessage, discord.NewMessageCreate().WithEmbeds(cases.PostEmbeds(c)...).WithEphemeral(true),
		"answer /case")
}

// slashHistory answers /history <member> with the first page of the member's cases.
func (m *Module) slashHistory(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	target := data.Snowflake(optMember)
	view, err := m.history(e.Ctx, m.locales.ForInteraction(e.ApplicationCommandInteraction), target, 1)
	if err != nil {
		return err
	}
	mc := discord.NewMessageCreate().WithEmbeds(view.Embeds...).WithComponents(view.Components...).WithEphemeral(true)
	return answer(e.CreateMessage, mc, "answer /history")
}

// historyPage turns the /history message to another page.
func (m *Module) historyPage(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	target, err := snowflake.Parse(e.Vars["user"])
	if err != nil {
		return fmt.Errorf("/history page: user %q: %w", e.Vars["user"], err)
	}
	page, err := parsePage(e.Vars["page"])
	if err != nil {
		return fmt.Errorf("/history page: %w", err)
	}
	view, err := m.history(e.Ctx, m.locales.ForInteraction(e.ComponentInteraction), target, page)
	if err != nil {
		return err
	}
	mu := discord.NewMessageUpdate().WithEmbeds(view.Embeds...).WithComponents(view.Components...)
	if err := e.UpdateMessage(mu); err != nil {
		return fmt.Errorf("answer /history page: %w", err)
	}
	return nil
}

// history reads page (from 1) of the member's cases, in a bounded read, since neither caller defers,
// and builds its message; a page past the last shows the last.
func (m *Module) history(ctx context.Context, p *i18n.Printer, target snowflake.ID, page int) (HistoryView, error) {
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	found, err := m.cases.History(ctx, m.db, m.guild, target, page, pageSize)
	if err != nil {
		return HistoryView{}, fmt.Errorf("/history of %d: %w", target, err)
	}
	return History(p, target, found), nil
}

// parsePage reads a page number from a custom ID: a positive decimal, any size (one too large
// for an int is a page past the last).
func parsePage(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if errors.Is(err, strconv.ErrRange) && s != "" && s[0] != '-' {
		return math.MaxInt, nil
	}
	if err != nil || n < 1 {
		return 0, fmt.Errorf("page %q is not a page number", s)
	}
	return n, nil
}

func ephemeral(content string) discord.MessageCreate {
	return discord.NewMessageCreate().WithContent(content).WithEphemeral(true).
		WithAllowedMentions(&discord.AllowedMentions{})
}

// answer sends mc with send (the event's CreateMessage), wrapping a failure with what.
func answer(send func(discord.MessageCreate, ...rest.RequestOpt) error, mc discord.MessageCreate, what string) error {
	if err := send(mc); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}
