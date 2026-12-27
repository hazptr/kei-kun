// Package antispam runs the honeypot channel and the duplicate detector, as the
// first step of the message chain.
package antispam

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/omit"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/cases"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/discordfmt"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/memsize"
	"github.com/hazptr/kei-kun/internal/readback"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// discordREST is what anti-spam does on Discord (the client's REST API).
type discordREST interface {
	AddBan(guildID, userID snowflake.ID, deleteSpan time.Duration, opts ...rest.RequestOpt) error
	DeleteBan(guildID, userID snowflake.ID, opts ...rest.RequestOpt) error
	GetBan(guildID, userID snowflake.ID, opts ...rest.RequestOpt) (*discord.Ban, error)
	UpdateMember(guildID, userID snowflake.ID, mu discord.MemberUpdate, opts ...rest.RequestOpt) (*discord.Member, error)
	DeleteMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) error
	BulkDeleteMessages(channelID snowflake.ID, messageIDs []snowflake.ID, opts ...rest.RequestOpt) error
	GetMember(guildID, userID snowflake.ID, opts ...rest.RequestOpt) (*discord.Member, error)
	// The honeypot notice's (ADR 0021).
	CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error)
	UpdateMessage(channelID, messageID snowflake.ID, mu discord.MessageUpdate, opts ...rest.RequestOpt) (*discord.Message, error)
	GetMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) (*discord.Message, error)
	GetMessages(channelID, around, before, after snowflake.ID, limit int, opts ...rest.RequestOpt) ([]discord.Message, error)
}

// guildCache answers the staff check (core.MemberFromCache) and the honeypot's threads (the
// client's caches). Guild owner, role permissions and a thread's parent aren't changed by the
// events anti-spam handles, so reading them later is safe. Member gives a member's roles as they
// are now: for a user-installed app's message, which carries no member, and again when an action
// runs (an uncached app owner is fetched by the action, never by the chain step). Channel and
// MemberPermissionsInChannel give the honeypot notice its channel and name the permissions the
// bot lacks there.
type guildCache interface {
	core.MemberCache
	Member(guildID, userID snowflake.ID) (discord.Member, bool)
	GuildThread(channelID snowflake.ID) (discord.GuildThread, bool)
	Channel(channelID snowflake.ID) (discord.GuildChannel, bool)
	MemberPermissionsInChannel(channel discord.GuildChannel, member discord.Member) discord.Permissions
}

// identity is the bot's own user ID (the client); it is 0 until READY, so read it per use.
type identity interface {
	ID() snowflake.ID
}

// banLocker keeps the bot's other bans and unbans of a user out until unlock (banlock.Locks).
type banLocker interface {
	Lock(ctx context.Context, user snowflake.ID) (unlock func(), err error)
}

// caseService opens moderation cases, posts them, with their alert, to the mod log, and DMs the
// member (cases.Service).
type caseService interface {
	Create(ctx context.Context, q db.DBTX, c cases.New) (cases.Case, error)
	Post(ctx context.Context, caseID int64, with logpost.Post)
	SendDM(ctx context.Context, userID snowflake.ID, class cases.DMClass, embed discord.Embed) cases.DM
}

// poster posts alerts (logpost.Poster).
type poster interface {
	Enqueue(ctx context.Context, channelID snowflake.ID, p logpost.Post)
}

// shadowLog keeps what the module would have done (shadowlog.Recorder). Record never waits.
type shadowLog interface {
	Record(ctx context.Context, e shadowlog.Entry)
}

// Module is anti-spam: the first step of the message chain.
type Module struct {
	guildID  snowflake.ID
	settings core.Source[Settings]
	shared   core.Source[core.Shared]
	logs     func() []snowflake.ID // the channels the bot logs to, as set now
	locales  serverLocale
	access   scopeChecker
	db       db.DBTX
	notices  noticeStore
	cases    caseService
	rest     discordREST
	caches   guildCache
	self     identity
	bans     banLocker
	posts    poster
	would    shadowLog
	now      func() time.Time
	log      *slog.Logger

	recent *recent
	queue  *actionq.Queue    // runs the actions off the chain
	size   func(v any) int64 // estimates what an action holds (a memsize.Sizer); tests stub it

	delMu   sync.Mutex
	deletes map[snowflake.ID]*deleteBatch // per member, the batch of deletes still queued

	mu     sync.Mutex
	dup    *Detector // rebuilt when the duplicate settings change
	dupCfg DupConfig

	evictions overflow // the detector's posts forgotten inside the window
	forgotten overflow // recent's settled claims forgotten before recentFor

	notice *noticeState // the honeypot notice (ADR 0021)

	readWait time.Duration // readback.Wait, but for tests
	leftTick time.Duration // leftoverTick, but for tests

	// shadow: the module runs in Shadow (ADR 0020 §1), set by EnterShadow before it is
	// registered and fixed for the run: it detects and records, alerts the mod log "skipped
	// (Shadow)", and deletes, times out and bans nobody.
	shadow bool
}

var (
	_ core.Shadowable   = (*Module)(nil)
	_ core.Trigger      = (*Module)(nil)
	_ core.Listener     = (*Module)(nil)
	_ core.Worker       = (*Module)(nil)
	_ core.Drainer      = (*Module)(nil)
	_ core.Reporter     = (*Module)(nil)
	_ core.Permissioned = (*Module)(nil)
	_ core.Capable      = (*Module)(nil)
	_ core.Scoped       = (*Module)(nil)
)

// Permissions is what anti-spam's actions need: deleting messages, banning and softbanning,
// timing out; and the honeypot notice: posting it with its picture, and reading the channel's
// history to find it (ADR 0021 §6). Fixed whatever the settings and the mode: switching to Shadow or an action needs
// no new invite.
const Permissions = discord.PermissionViewChannel | discord.PermissionManageMessages |
	discord.PermissionBanMembers | discord.PermissionModerateMembers |
	discord.PermissionSendMessages | discord.PermissionReadMessageHistory | discord.PermissionAttachFiles

// Deps are what the module works with.
type Deps struct {
	GuildID  snowflake.ID
	Settings core.Source[Settings]
	Shared   core.Source[core.Shared]
	// LogChannels are the channels the bot logs to as set now, which get no honeypot notice.
	LogChannels func() []snowflake.ID
	// Locales render the honeypot notice's default text and the member's DM in the server locale.
	Locales  serverLocale
	Access   scopeChecker // answers antispam.exempt
	DB       db.DBTX
	Cases    caseService
	REST     discordREST
	Caches   guildCache
	Self     identity
	BanLocks banLocker
	Posts    poster
	Would    shadowLog // keeps what Shadow skips
	// Global pauses the actions while a global rate-limit reset is pending (main's
	// restlimit.Limiter); nil never pauses.
	Global actionq.GlobalLimit
	Now    func() time.Time
	Log    *slog.Logger
}

// New returns the module.
func New(d Deps) *Module {
	log := d.Log.With(slog.String("module", "antispam"))
	dupCfg := d.Settings.Current().Dup
	s := &Module{
		guildID: d.GuildID, settings: d.Settings, shared: d.Shared, logs: d.LogChannels, locales: d.Locales, access: d.Access,
		db: d.DB, notices: dbNotices{q: d.DB}, cases: d.Cases, rest: d.REST, caches: d.Caches, self: d.Self, bans: d.BanLocks,
		posts: d.Posts, would: d.Would, now: d.Now, log: log, recent: newRecent(), size: memsize.New().Of,
		deletes: map[snowflake.ID]*deleteBatch{}, dup: NewDetector(dupCfg), dupCfg: dupCfg, notice: newNoticeState(), readWait: readback.Wait, leftTick: leftoverTick,
	}
	s.queue = newActionQueue(d.Now, actionQueueBytes, d.Global, s.reportDropped, log)
	return s
}

// Name implements core.Module.
func (s *Module) Name() string { return "antispam" }

// EnterShadow implements core.Shadowable: from here the module acts on nothing (ADR 0020 §1).
// Called once, before the host starts it.
func (s *Module) EnterShadow() { s.shadow = true }

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// Jobs implements core.Worker: the first job starts the action queue's workers, which outlive it
// until Drain; the second keeps the honeypot notice (ADR 0021), the third deletes what the honeypot's
// bans left up.
func (s *Module) Jobs() []core.Job {
	return []core.Job{s.queue.Job(), s.noticeJob(), s.leftoverJob()}
}

// Drain implements core.Drainer: it runs the queued actions within ctx and stops the workers.
// If ctx ends first it cancels the running actions, drops what is still queued (counted and
// logged) and returns an error.
func (s *Module) Drain(ctx context.Context) error {
	return s.queue.Drain(ctx) //nolint:wrapcheck // the host names the module
}

// Health implements core.Reporter: the honeypot notice, the detector's posts and the action queue,
// with a problem for a minute after a post was evicted inside the window or a settled claim was
// forgotten early, and while the notice failed or can't be posted.
func (s *Module) Health(ctx context.Context) core.Health {
	var h core.Health
	s.noticeHealth(&h)
	s.boundsHealth(ctx, &h)
	s.queue.Report(ctx, &h, msgHealthActions())
	return h
}

// boundsHealth adds the detector's and recent's part to h: the posts tracked, what the bounds
// forgot, and a problem for a minute after they did.
func (s *Module) boundsHealth(ctx context.Context, h *core.Health) {
	s.mu.Lock()
	d := s.dup
	s.mu.Unlock()
	h.Technical(msgHealthTracked(), int64(d.tracked()))
	now := s.now()
	s.warnEvictions(ctx, s.evictions.takeWarn(now))
	s.warnForgotten(ctx, s.forgotten.takeWarn(now))
	evicted, evicting, kept := s.evictions.state(now)
	forgotten, forgetting, _ := s.forgotten.state(now)
	h.Technical(msgHealthEvicted(), evicted)
	h.Technical(msgHealthForgotten(), forgotten)
	if evicting {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthDetectorFull(kept.Truncate(time.Second))})
	}
	if forgetting {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthClaimsFull()})
	}
}

// noteEvictions counts the posts d forgot inside the window, warning at most once a minute.
func (s *Module) noteEvictions(ctx context.Context, d *Detector) {
	if n, kept := d.takeEvicted(); n > 0 {
		s.warnEvictions(ctx, s.evictions.add(n, kept, s.now()))
	}
}

func (s *Module) warnEvictions(ctx context.Context, n int64) {
	if n == 0 {
		return
	}
	_, _, kept := s.evictions.state(s.now())
	s.log.WarnContext(ctx, "duplicate detector full, oldest posts forgotten", slog.Int64("evicted", n),
		slog.String("window", duration.Format(kept.Truncate(time.Second))))
}

// noteForgotten counts n settled claims recent forgot early, warning at most once a minute.
func (s *Module) noteForgotten(ctx context.Context, n int) {
	if n > 0 {
		s.warnForgotten(ctx, s.forgotten.add(n, 0, s.now()))
	}
}

func (s *Module) warnForgotten(ctx context.Context, n int64) {
	if n > 0 {
		s.log.WarnContext(ctx, "burst claims forgotten early", slog.Int64("forgotten", n))
	}
}

// detector returns the duplicate detector for cfg, starting a new one when cfg changed.
func (s *Module) detector(cfg DupConfig) *Detector {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dup == nil || s.dupCfg != cfg {
		s.dup, s.dupCfg = NewDetector(cfg), cfg
	}
	return s.dup
}

// OnMessage implements core.Trigger: both checks on a new message. It only decides: what a
// check does on Discord and in the database is queued for the action workers, so a slow ban
// holds up no later message. A message acted on (queued, whatever the action's outcome) is
// dropped from the chain; in shadow mode nothing is.
func (s *Module) OnMessage(ctx context.Context, msg *core.Message) (core.Verdict, error) {
	cfg := s.settings.Current()
	if s.check(ctx, cfg, msg.Event) && !s.shadow {
		return core.Drop, nil
	}
	return core.Pass, nil
}

// check runs the honeypot and the duplicate detector, queues what either does, and reports
// whether either fired.
func (s *Module) check(ctx context.Context, cfg Settings, e *events.GuildMessageCreate) bool {
	who := s.sender(e.GuildID, e.Message)
	author, err := s.author(e.GuildID, e.Message, who)
	if err != nil {
		// Without the guild's owner or the member's roles, staff can't be told apart either.
		s.log.WarnContext(ctx, "sender's roles not cached, not checked", slog.Uint64("message", uint64(e.MessageID)),
			slog.Uint64("user", uint64(who.User.ID)), slog.Any("err", err))
		return false
	}
	if author.Skipped() {
		return false
	}
	user, guildID, m := who.User.ID, e.GuildID, e.Message
	if act := HoneypotDecision(cfg.HoneypotChannel, s.honeypotScope(e.ChannelID), author, cfg.HoneypotAction); act != ActionNone {
		token, ok := s.recent.claimHoneypot(user, s.now())
		if !ok {
			s.honeypotRepeat(ctx, guildID, who, m)
			return true
		}
		if !s.shadow {
			s.recent.watch(s.detector(cfg.Dup), user, token, MessageRef{ChannelID: e.ChannelID, MessageID: e.MessageID})
		}
		s.queueHoneypot(ctx, guildID, who, m, token)
		return true
	}

	if im := m.InteractionMetadata; who.App != 0 && im.User.ID != user {
		return false // an app's answer to someone else's click: not what who repeats
	}
	atts := attachmentsOf(e.Message)
	infos := make([]AttachmentInfo, len(atts))
	for i := range atts {
		infos[i] = attachmentInfo(&atts[i])
	}
	post := Post{
		UserID:    who.User.ID,
		ChannelID: e.ChannelID,
		MessageID: e.MessageID,
		Keys: append(MessageKeys(contentOf(e.Message), infos, cfg.DupMinTextLen),
			cardKeys(&e.Message, e.GuildID, who.App != 0, cfg.DupMinTextLen)...),
		At:     e.MessageID.Time(),
		Joined: who.joined(),
	}
	d := s.detector(cfg.Dup)
	v, run, late := s.recent.observe(d, post, s.now(), func(v Verdict) string {
		return dupReason(v, cfg.Dup)
	})
	s.noteEvictions(ctx, d)
	if v.Ban != nil {
		s.afterBan(ctx, who, v.Ban, MessageRef{ChannelID: e.ChannelID, MessageID: e.MessageID})
		return true
	}
	if late {
		s.lateCopy(ctx, e.GuildID, who, e.Message, run)
		return true
	}
	if !v.Triggered {
		return false
	}
	s.queueDuplicates(ctx, guildID, who, m, v, run, false)
	return true
}

// actionOverhead is what an action holds beyond what its closure captures: the closure, the
// action and its share of the member's queue entry (ADR 0014 G9c).
const actionOverhead = 512

// deleteRefsCharge is a delete's share of its batch's refs array, whose capacity append keeps
// at most twice its length: two pendingDelete structs (1584 B on 64-bit).
const deleteRefsCharge = 2 * int64(unsafe.Sizeof(pendingDelete{}))

// sizeOf is the estimated bytes an action closing over parts holds.
func (s *Module) sizeOf(parts ...any) int64 {
	n := int64(actionOverhead)
	for _, p := range parts {
		n += s.size(p)
	}
	return n
}

// queueHoneypot queues the action on a honeypot hit whose claim is token.
func (s *Module) queueHoneypot(ctx context.Context, guildID snowflake.ID, who sender, m discord.Message, token uint64) {
	user := who.User.ID
	s.queue.Enqueue(ctx, actionq.Item{
		Key: user, Subject: user, Name: "honeypot", Class: classBan, // also in shadow mode: the action fetches an uncached owner to decide its alert
		Routes: routesFor(&who, honeypotRoutes, honeypotFetchRoutes),
		Size:   s.sizeOf(m, who),
		Drop: func() int {
			s.recent.releaseHoneypot(user, token)
			return 1
		},
		Run: func(ctx context.Context) (err error) {
			release := true // a panic gives the claim back too
			defer func() {
				if release {
					s.recent.releaseHoneypot(user, token)
				} else {
					s.noteForgotten(ctx, s.recent.settleHoneypot(user, token, s.now()))
				}
			}()
			release, err = s.honeypot(ctx, guildID, who, m, token)
			return err
		},
	})
}

// queueDuplicates queues the action on a duplicate run. One that starts while the member's honeypot
// action waits is queued again behind it, once (waited): bans that keep failing would hold it back for good.
func (s *Module) queueDuplicates(ctx context.Context, guildID snowflake.ID, who sender, m discord.Message, v Verdict,
	run dupRun, waited bool,
) {
	user := who.User.ID
	s.queue.Enqueue(ctx, actionq.Item{
		Key: user, Subject: user, Name: "duplicates", Size: s.sizeOf(m, who, v, run),
		Routes: routesFor(&who, dupRoutes, dupFetchRoutes),
		Drop: func() int {
			s.recent.releaseRun(user, run.token)
			return 1
		},
		Run: func(ctx context.Context) (err error) {
			if !waited && s.recent.honeypotWaits(user) {
				s.queueDuplicates(ctx, guildID, who, m, v, run, true)
				return nil
			}
			release := true // a panic gives the claim back too
			defer func() {
				if release {
					s.recent.releaseRun(user, run.token)
				} else {
					s.noteForgotten(ctx, s.recent.settleRun(user, run.token, s.now()))
				}
			}()
			release, err = s.duplicates(ctx, guildID, who, m, v, run)
			return err
		},
	})
}

// sender is who a message counts as from.
type sender struct {
	User   discord.User
	Member *discord.Member // nil if unknown
	App    snowflake.ID    // the user-installed app that posted it for User; 0 if none
	// Unresolved marks an app's owner the member cache lacked when the message arrived: the
	// action fetches them (memberNow). Until then the checks treat them as a member without roles.
	Unresolved bool
	// Gone marks an app's owner Discord says isn't in the server (memberNow, a 10007).
	Gone bool
}

// joined is when who joined the server; nil if unknown.
func (who *sender) joined() *time.Time {
	if who.Member == nil {
		return nil
	}
	return who.Member.JoinedAt
}

// sender returns who m counts as from: for a message a user-installed app posted, the user
// who installed it (the authorising owner, not whoever clicked a button on it), with their
// member from the cache, or marked Unresolved when the cache lacks them; otherwise its author.
// A guild-installed app's messages stay its own, exempt like any bot's. It makes no Discord call.
func (s *Module) sender(guildID snowflake.ID, m discord.Message) sender {
	im := m.InteractionMetadata
	if im == nil || !m.Author.Bot {
		return sender{User: m.Author, Member: m.Member}
	}
	owner, byUser := im.AuthorizingIntegrationOwners[discord.ApplicationIntegrationTypeUserInstall]
	_, byGuild := im.AuthorizingIntegrationOwners[discord.ApplicationIntegrationTypeGuildInstall]
	if !byUser || byGuild || owner == 0 {
		return sender{User: m.Author, Member: m.Member}
	}
	who := sender{User: discord.User{ID: owner}, App: m.Author.ID}
	if im.User.ID == owner {
		who.User = im.User
	}
	if mem, ok := s.caches.Member(guildID, owner); ok {
		who.resolve(&mem)
	} else {
		who.Unresolved = true
	}
	return who
}

// resolve gives who the member mem: their roles, and their user when who has no username yet
// (an app's owner who didn't click themselves).
func (who *sender) resolve(mem *discord.Member) {
	who.Member, who.Unresolved = mem, false
	if who.User.Username == "" {
		id := who.User.ID
		who.User = mem.User
		who.User.ID = id
	}
}

// honeypotScope is the channel a message in channelID counts as posted in for the honeypot: a
// thread's parent, so threads and forum posts under the honeypot are in it; else the channel.
// A thread the cache doesn't know counts as itself.
func (s *Module) honeypotScope(channelID snowflake.ID) snowflake.ID {
	if th, ok := s.caches.GuildThread(channelID); ok && th.ParentID() != nil {
		return *th.ParentID()
	}
	return channelID
}

// contentOf is the text m carries: its own, then that of the message it forwards.
func contentOf(m discord.Message) string {
	parts := make([]string, 0, 1+len(m.MessageSnapshots))
	if m.Content != "" {
		parts = append(parts, m.Content)
	}
	for i := range m.MessageSnapshots {
		if c := m.MessageSnapshots[i].Message.Content; c != "" {
			parts = append(parts, c)
		}
	}
	return strings.Join(parts, "\n")
}

// attachmentsOf is the files m carries: its own, then those of the message it forwards.
func attachmentsOf(m discord.Message) []discord.Attachment {
	out := slices.Clone(m.Attachments)
	for i := range m.MessageSnapshots {
		out = append(out, m.MessageSnapshots[i].Message.Attachments...)
	}
	return out
}

func attachmentInfo(a *discord.Attachment) AttachmentInfo {
	info := AttachmentInfo{Size: a.Size, Filename: a.Filename, Placeholder: a.Placeholder}
	if a.ContentType != nil {
		info.ContentType = *a.ContentType
	}
	if a.Width != nil {
		info.Width = *a.Width
	}
	if a.Height != nil {
		info.Height = *a.Height
	}
	return info
}

// author describes who for the checks: exempt when the owner, an Administrator or in
// antispam.exempt. The owner and Administrators are exempt whatever the scope's groups: anti-spam
// can't act on them, and an alert about them is noise (ADR 0018 §5). An error means the cache
// can't resolve a member who isn't skipped anyway (bots, system messages): anti-spam never acts
// on an author it can't resolve (ADR 0018 §9). An app's owner without a member (Unresolved, or
// Gone) is provisional: exempt only if they own the server (the one test needing no member).
func (s *Module) author(guildID snowflake.ID, m discord.Message, who sender) (Author, error) {
	a := Author{
		Bot:    who.User.Bot || who.User.System || (who.App == 0 && m.WebhookID != nil),
		System: m.Type.System(),
	}
	if a.Skipped() {
		return a, nil
	}
	if who.Member == nil && (who.Unresolved || who.Gone) {
		g, ok := s.caches.Guild(guildID)
		if !ok {
			return Author{}, fmt.Errorf("staff check of %d: guild %d not cached", who.User.ID, guildID)
		}
		a.Exempt = g.OwnerID != 0 && g.OwnerID == who.User.ID
		return a, nil
	}
	mem, err := core.MemberFromCache(s.caches, guildID, who.User.ID, who.Member)
	if err != nil {
		return Author{}, fmt.Errorf("staff check of %d: %w", who.User.ID, err)
	}
	a.Exempt = mem.OwnerOrAdmin() || s.access.In(mem, ScopeExempt)
	return a, nil
}

// recordSkipped keeps in the shadow log what Shadow didn't do about who's message m.
func (s *Module) recordSkipped(ctx context.Context, kind shadowlog.Kind, who sender, m *discord.Message, d shadowlog.Detail) {
	s.would.Record(ctx, shadowlog.Entry{
		Kind: kind, Channel: m.ChannelID, Message: m.ID, Content: shownText(m, who.App != 0), Users: []snowflake.ID{who.User.ID}, Detail: d,
	})
}

func hitAttachments(atts []discord.Attachment) []hitAttachment {
	out := make([]hitAttachment, len(atts))
	for i := range atts {
		a := &atts[i]
		out[i] = hitAttachment{ID: a.ID, Filename: a.Filename, URL: a.URL, Size: a.Size}
		if a.ContentType != nil {
			out[i].ContentType = *a.ContentType
		}
	}
	return out
}

// honeypotOutcome is what a live honeypot action did.
type honeypotOutcome struct {
	caseID int64 // 0 if no case was opened
	noCase bool  // the ban went through, but its case couldn't be stored
	banErr error // the ban failed: nothing was done
	// already: softban: the user was banned before, so nothing was done to the ban.
	already   bool
	unbanErr  error // softban: the member was banned, but the ban couldn't be lifted
	deleteErr error // the message left over (deleteLeftover) couldn't be deleted
}

// maxErrorText is how much of a hit's failure the alert and the dashboard show: an embed field's limit.
const maxErrorText = 1024

// liftFailed starts the error of a hit whose ban went through and couldn't be lifted.
const liftFailed = "lift ban: "

// alreadyBanned is the error of a softban's hit whose user was banned already.
const alreadyBanned = "already banned"

// caseNotStored is an alert's line for an action whose case couldn't be stored.
const caseNotStored = "case not stored"

// errText is the failure as the hit and the alert show it; "" on success.
func (o honeypotOutcome) errText() string {
	switch {
	case o.already:
		return alreadyBanned
	case o.banErr != nil:
		return o.banErr.Error()
	case o.unbanErr != nil:
		return liftFailed + o.unbanErr.Error()
	}
	return ""
}

// honeypot acts on a honeypot hit, records it and alerts; on the action queue, with the
// settings as they are now: a member exempt since, a changed action or channel, shadow mode
// switched on while the action waited all apply. release reports that the burst claim is to be
// given back: nothing was done, or the ban failed short of a definite refusal.
func (s *Module) honeypot(ctx context.Context, guildID snowflake.ID, who sender, m discord.Message, token uint64,
) (release bool, err error) {
	cfg, shared := s.settings.Current(), s.shared.Current()
	who, err = s.memberNow(ctx, guildID, who)
	if err != nil {
		return true, s.unknownSender(ctx, "honeypot", m.ID, who.User.ID, err)
	}
	author, err := s.author(guildID, m, who)
	if err != nil {
		s.log.WarnContext(ctx, "sender's roles not cached, not checked", slog.Uint64("message", uint64(m.ID)),
			slog.Uint64("user", uint64(who.User.ID)), slog.Any("err", err))
		return true, nil
	}
	act := HoneypotDecision(cfg.HoneypotChannel, s.honeypotScope(m.ChannelID), author, cfg.HoneypotAction)
	if act == ActionNone {
		s.log.InfoContext(ctx, "honeypot hit no longer acted on", slog.Uint64("user", uint64(who.User.ID)),
			slog.Uint64("message", uint64(m.ID)))
		return true, nil
	}
	reason := honeypotReason
	text, atts := shownText(&m, who.App != 0), attachmentsOf(m)
	hit := honeypotHit{
		GuildID: guildID, UserID: who.User.ID, UserTag: who.User.Username, Content: text, Attachments: hitAttachments(atts), Action: string(act), Shadow: s.shadow,
		App: who.App,
	}
	log := s.log.With(slog.Uint64("user", uint64(who.User.ID)), slog.String("action", string(act)), slog.Bool("shadow", s.shadow))

	var (
		errs []error
		out  honeypotOutcome
	)
	if !s.shadow {
		var actErr error
		out, actErr = s.honeypotAct(ctx, cfg, guildID, who, m.ID, act, reason)
		release = out.banErr != nil && !refused(out.banErr)
		hit.CaseID, hit.Error = out.caseID, out.errText()
		hit.Action = string(out.done(act))
		errs = append(errs, actErr, s.deleteLeftover(ctx, who, m, act, reason, &out))
		hit.DeleteError = out.deleteErrText(m.ID)
	} else {
		s.recordSkipped(ctx, shadowlog.Kind(act), who, &m, shadowlog.Detail{Deletes: cfg.HoneypotDeleteSpan > 0 || who.App != 0})
	}
	s.noteOutcome(who, token, out, cfg.HoneypotDeleteSpan)
	log.InfoContext(ctx, "honeypot hit", slog.Uint64("message", uint64(m.ID)))
	bctx, cancel := s.queue.Bookkeeping(ctx)
	defer cancel()
	if hitErr := recordHoneypotHit(bctx, s.db, hit); hitErr != nil {
		errs = append(errs, hitErr)
	} else if !s.shadow && out.newBan() {
		s.noticeBanned()
	}

	e := discord.NewEmbed().
		WithTitle(honeypotTitle(act, s.shadow, out)).
		WithColor(discordfmt.ColorRed).
		WithDescription(fmt.Sprintf("%s in <#%d>\n%s", discordfmt.UserLine(who.User.ID, who.User.Username), m.ChannelID,
			discordfmt.Quote(text, quoteLimit(hit.CaseID, 3500)))).
		WithTimestamp(s.now())
	if s.shadow {
		e = e.WithColor(discordfmt.ColorGrey)
	}
	e = withApp(e, who)
	if len(atts) > 0 {
		var b strings.Builder
		for i := range atts {
			fmt.Fprintf(&b, "%s %s\n", atts[i].Filename, atts[i].URL)
		}
		e = e.AddField("Attachments", discordfmt.Truncate(b.String(), 1024), false)
	}
	if errText := out.alertErrText(m.ID); errText != "" {
		e = e.AddField("Error", discordfmt.Truncate(errText, maxErrorText), false)
	}
	s.alert(bctx, shared.Logs.Mod, e, 0, hit.CaseID)
	return release, errors.Join(errs...)
}

// noteOutcome marks who's claim token with what its action did, in shadow mode too, where it notes no
// messages for a ban.
func (s *Module) noteOutcome(who sender, token uint64, out honeypotOutcome, span time.Duration) {
	if out.banErr == nil {
		s.recent.honeypotActed(who.User.ID, token)
	}
	if out.newBan() {
		s.recent.banned(who, token, s.now(), span)
	}
}

// done is what act, a ban or softban, came to, as the case says: a ban when a softban's couldn't be lifted.
func (o honeypotOutcome) done(act Action) Action {
	if o.unbanErr != nil {
		return ActionBan
	}
	return act
}

// newBan reports whether the member is banned now and wasn't before.
func (o honeypotOutcome) newBan() bool { return o.banErr == nil && !o.already }

// alertErrText is the alert's Error field: errText, then a case that couldn't be stored and a failed
// delete of the message.
func (o honeypotOutcome) alertErrText(messageID snowflake.ID) string {
	caseText := ""
	if o.noCase {
		caseText = caseNotStored
	}
	return joinErrors(o.errText(), caseText, o.deleteErrText(messageID))
}

// deleteErrText is a failed delete of the app's message, messageID; "" for none.
func (o honeypotOutcome) deleteErrText(messageID snowflake.ID) string {
	if o.deleteErr == nil {
		return ""
	}
	return fmt.Sprintf("delete %d: %v", messageID, o.deleteErr)
}

// joinErrors puts the texts that aren't "" on a line each.
func joinErrors(texts ...string) string {
	return strings.Join(slices.DeleteFunc(texts, func(t string) bool { return t == "" }), "\n")
}

func honeypotTitle(act Action, shadow bool, out honeypotOutcome) string {
	switch {
	case shadow:
		return "Honeypot: " + string(act) + " skipped (Shadow)"
	case out.already:
		return "Honeypot: " + string(act) + " skipped"
	case out.banErr != nil:
		return "Honeypot: " + string(act) + " failed"
	case out.unbanErr != nil:
		return "Honeypot: banned, unban failed"
	case act == ActionSoftban:
		return "Honeypot: softbanned"
	}
	return "Honeypot: banned"
}

// withApp names the user-installed app a message came through.
func withApp(e discord.Embed, who sender) discord.Embed {
	if who.App == 0 {
		return e
	}
	return e.AddField("Via app", fmt.Sprintf("<@%d>", who.App), false)
}

// honeypotAct bans (or softbans) the user and opens a case once the ban is in place, under the user's ban
// lock. A softban leaves a user banned already alone: its unban would lift a ban that isn't its own. If a
// softban's unban fails, the member stays banned, so the case records a ban. It returns what
// happened and the errors met. The member is DMed just before the ban (honeypotDM).
func (s *Module) honeypotAct(ctx context.Context, cfg Settings, guildID snowflake.ID, who sender, messageID snowflake.ID, act Action,
	reason string,
) (honeypotOutcome, error) {
	var out honeypotOutcome
	userID := who.User.ID
	unlock, err := s.bans.Lock(ctx, userID)
	if err != nil {
		out.banErr = err
		return out, fmt.Errorf("honeypot %s: %w", act, err)
	}
	defer unlock()
	if act == ActionSoftban {
		_, err = s.readBan(ctx, guildID, userID)
		if out.already, err = readback.Banned(err); err != nil {
			out.banErr = err
			return out, fmt.Errorf("honeypot softban of %d: %w", userID, err)
		}
		if out.already {
			return out, nil
		}
	}
	dm := s.honeypotDM(ctx, cfg, guildID, who, act)
	err = s.rest.AddBan(guildID, userID, cfg.HoneypotDeleteSpan, rest.WithReason(reason), rest.WithCtx(ctx))
	actionq.Observe(ctx, routeBan, err)
	err = s.confirm(ctx, string(act), userID, err, func(ctx context.Context) (bool, error) {
		b, readErr := s.readBan(ctx, guildID, userID)
		return readback.Ban(b, readErr, reason)
	})
	if err != nil {
		out.banErr = err
		return out, fmt.Errorf("honeypot %s of %d: ban: %w", act, userID, err)
	}
	var errs []error
	caseAction := act
	if act == ActionSoftban {
		if unbanErr := s.liftSoftban(ctx, guildID, userID); unbanErr != nil {
			out.unbanErr, caseAction = unbanErr, ActionBan
			errs = append(errs, fmt.Errorf("honeypot softban of %d: lift ban: %w", userID, unbanErr))
		}
	}
	c, err := s.createCase(ctx, cases.New{
		GuildID: guildID, Action: string(caseAction), TargetID: userID, ModeratorID: s.self.ID(),
		Reason: reason, Source: cases.SourceAntispam, DM: dm, Extra: map[string]any{"honeypot_message_id": messageID.String()},
	})
	if err != nil {
		out.noCase = true
		errs = append(errs, fmt.Errorf("honeypot %s of %d: %w", act, userID, err))
	} else {
		out.caseID = c.ID
	}
	return out, errors.Join(errs...)
}

// botCanBan reports whether Discord lets the bot ban who, as far as the cache tells; false with an error if
// it can't.
func (s *Module) botCanBan(guildID snowflake.ID, who sender) (bool, error) {
	target := core.ActTarget{ID: who.User.ID}
	if who.Member != nil {
		target.Member, target.Roles = true, who.Member.RoleIDs
	}
	refusal, err := core.BotCanAct(s.caches, guildID, s.self.ID(), discord.PermissionBanMembers, target)
	if err != nil {
		return false, fmt.Errorf("may the bot ban %d: %w", who.User.ID, err)
	}
	return refusal == core.ActAllowed, nil
}

// honeypotDMTimeout is the most the DM holds up a ban.
const honeypotDMTimeout = 2 * time.Second

// honeypotDM tells who that act follows and why, and returns what became of the DM; none for someone not
// in the server, or with the setting off, and skipped for a member the bot can't ban, or can't tell. It goes before the ban: afterwards they share no server with the bot.
func (s *Module) honeypotDM(ctx context.Context, cfg Settings, guildID snowflake.ID, who sender, act Action) cases.DM {
	if !cfg.HoneypotDM || who.Gone {
		return cases.DMNone
	}
	can, err := s.botCanBan(guildID, who)
	g, ok := s.caches.Guild(guildID)
	if !can || !ok {
		s.log.InfoContext(ctx, "DM skipped, the bot can't ban the member", slog.Uint64("user", uint64(who.User.ID)), slog.Any("err", err))
		return cases.DMSkipped
	}
	ctx, cancel := context.WithTimeout(ctx, honeypotDMTimeout)
	defer cancel()
	return s.cases.SendDM(ctx, who.User.ID, cases.DMAutomatic, cases.DMEmbed(cases.DMContent{
		Action: string(act), Server: g.Name, Body: s.locales.ForServer().Text(msgHoneypotDm(string(act))),
	}))
}

// liftSoftban lifts the ban of a softban, with time of its own: the ban stands, and may have spent ctx.
func (s *Module) liftSoftban(ctx context.Context, guildID, userID snowflake.ID) error {
	ctx, cancel := s.queue.Bookkeeping(ctx)
	defer cancel()
	err := s.rest.DeleteBan(guildID, userID, rest.WithReason("Honeypot: softban, ban lifted"), rest.WithCtx(ctx))
	actionq.Observe(ctx, routeBan, err)
	return s.confirm(ctx, "unban", userID, err, func(ctx context.Context) (bool, error) {
		_, readErr := s.readBan(ctx, guildID, userID)
		return readback.Unbanned(readErr)
	})
}

// readBan reads the user's ban. Only a failed read is observed: an answer says nothing about whether bans go
// through, so it doesn't end a row of failed ones.
func (s *Module) readBan(ctx context.Context, guildID, userID snowflake.ID) (*discord.Ban, error) {
	b, err := s.rest.GetBan(guildID, userID, rest.WithCtx(ctx))
	if err != nil && discorderr.Classify(err).Code != rest.JSONErrorCodeUnknownBan {
		actionq.Observe(ctx, routeBan, err)
	}
	return b, err //nolint:wrapcheck // readback wraps it
}

// confirm is err, Discord's answer to action on the user, or nil when that wasn't clear and landed, which reads
// back what action changes, finds it done: it then gets its case like any other. It is read once, on a
// deadline of its own, as action may have spent ctx.
func (s *Module) confirm(ctx context.Context, action string, userID snowflake.ID, err error,
	landed func(ctx context.Context) (bool, error),
) error {
	ctx, cancel := s.queue.Bookkeeping(ctx)
	defer cancel()
	done, readErr := readback.Landed(ctx, s.readWait, err, landed)
	if readErr != nil { // the caller logs err
		s.log.WarnContext(ctx, "action not confirmed", slog.String("action", action), slog.Uint64("user", uint64(userID)),
			slog.Any("read_err", readErr))
	}
	if !done {
		return err
	}
	s.log.WarnContext(ctx, "action done, its answer lost", slog.String("action", action), slog.Uint64("user", uint64(userID)),
		slog.Any("err", err))
	return nil
}

// honeypotReason is the audit-log and case reason of a honeypot action.
const honeypotReason = "Honeypot: message in honeypot channel"

// dupReason is a run's audit-log and case reason: the limit of cfg it reached.
func dupReason(v Verdict, cfg DupConfig) string {
	if len(v.Channels) >= cfg.Channels {
		return fmt.Sprintf("Duplicate spam: same message in %d channels within %s", len(v.Channels), duration.Format(cfg.Window))
	}
	return fmt.Sprintf("Duplicate spam: same message %d times within %s", len(v.Messages), duration.Format(cfg.Window))
}

// duplicates times the user out, deletes the copies and alerts; on the action queue, with the
// settings as they are now (exemptions, shadow mode, the timeout, the ping, the log channel).
// For a member acted on already (recent.startRun) it only deletes the copies.
// Every failure is returned; the alert lists the ones Discord gave. release reports that the
// run's claim is to be given back: nothing was done, or the timeout failed short of a definite
// refusal.
func (s *Module) duplicates(ctx context.Context, guildID snowflake.ID, who sender, m discord.Message, v Verdict,
	run dupRun,
) (release bool, err error) {
	cfg, shared := s.settings.Current(), s.shared.Current()
	who, err = s.memberNow(ctx, guildID, who)
	if err != nil {
		return true, s.unknownSender(ctx, "duplicates", m.ID, who.User.ID, err)
	}
	author, err := s.author(guildID, m, who)
	if err != nil || author.Skipped() {
		s.log.InfoContext(ctx, "duplicate spam no longer acted on", slog.Uint64("user", uint64(who.User.ID)),
			slog.Any("err", err))
		return true, nil
	}
	if !s.recent.startRun(who.User.ID, run.token, s.now()) {
		return false, s.deleteRun(ctx, who, m, v, run.reason)
	}
	log := s.log.With(slog.Uint64("user", uint64(who.User.ID)), slog.Int("channels", len(v.Channels)),
		slog.Int("messages", len(v.Messages)), slog.Bool("shadow", s.shadow), slog.Bool("gone", who.Gone))
	var out dupOutcome
	if !s.shadow {
		out = s.dupAct(ctx, cfg, guildID, who, v, run.reason)
		release = out.timeoutErr != nil && !refused(out.timeoutErr)
	} else {
		kind, skipped := shadowlog.KindTimeout, shadowlog.Detail{Duration: duration.Format(cfg.DupTimeout), Messages: len(v.Messages)}
		if who.Gone {
			kind, skipped.Duration = shadowlog.KindDelete, ""
		}
		s.recordSkipped(ctx, kind, who, &m, skipped)
	}
	log.InfoContext(ctx, "duplicate spam", slog.Uint64("message", uint64(m.ID)), slog.Any("errors", out.errTexts))

	title, color, length := dupShown(cfg, who, s.shadow, out)
	var chans strings.Builder
	for _, ch := range v.Channels {
		fmt.Fprintf(&chans, "<#%d> ", ch)
	}
	e := discord.NewEmbed().
		WithTitle(title).
		WithColor(color).
		WithDescription(discordfmt.UserLine(who.User.ID, who.User.Username) + "\n" + discordfmt.Quote(shownText(&m, who.App != 0), quoteLimit(out.caseID, 3000)))
	e = withApp(e, who).
		AddField("Channels", discordfmt.Truncate(chans.String(), 1024), false).
		AddField("Copies", strconv.Itoa(len(v.Messages)), true).
		WithTimestamp(s.now())
	if length != "" {
		e = e.AddField("Timeout", length, true)
	}
	if len(out.errTexts) > 0 {
		e = e.AddField("Errors", discordfmt.Truncate(strings.Join(out.errTexts, "\n"), 1024), false)
	}
	var ping snowflake.ID
	if !s.shadow {
		ping = cfg.AlertRoleID
	}
	bctx, cancel := s.queue.Bookkeeping(ctx)
	defer cancel()
	s.alert(bctx, shared.Logs.Mod, e, ping, out.caseID)
	return release, errors.Join(out.errs...)
}

// deleteRun deletes the copies of a run whose member the honeypot or another run acted on already: no timeout, case or alert.
func (s *Module) deleteRun(ctx context.Context, who sender, m discord.Message, v Verdict, reason string) error {
	s.log.InfoContext(ctx, "duplicate spam, member already acted on", slog.Uint64("user", uint64(who.User.ID)),
		slog.Uint64("message", uint64(m.ID)), slog.Int("messages", len(v.Messages)), slog.Bool("shadow", s.shadow))
	if s.shadow {
		s.recordSkipped(ctx, shadowlog.KindDelete, who, &m, shadowlog.Detail{Messages: len(v.Messages)})
		return nil
	}
	var errs []error
	for _, ref := range v.Messages {
		if err := s.deleteCopy(ctx, ref, reason); err != nil {
			errs = append(errs, fmt.Errorf("duplicate spam of %d: delete %d: %w", who.User.ID, ref.MessageID, err))
		}
	}
	return errors.Join(errs...)
}

// deleteCopy deletes one copy of a run. One that is gone already, removed by the ban or by staff, counts as deleted.
func (s *Module) deleteCopy(ctx context.Context, ref MessageRef, reason string) error {
	err := s.rest.DeleteMessage(ref.ChannelID, ref.MessageID, rest.WithReason(reason), rest.WithCtx(ctx))
	actionq.Observe(ctx, routeMessages, err)
	if unknownMessage(err) {
		return nil
	}
	return err //nolint:wrapcheck // the callers wrap it with the member and message
}

// dupShown is a duplicate alert's title and colour, and its Timeout field, "" for none: a user not in the
// server gets no timeout.
func dupShown(cfg Settings, who sender, shadow bool, out dupOutcome) (title string, color int, length string) {
	color, length = discordfmt.ColorOrange, duration.Format(cfg.DupTimeout)
	if who.Gone {
		length = ""
	}
	switch {
	case shadow:
		return "Duplicate spam: timeout and deletes skipped (Shadow)", discordfmt.ColorGrey, length
	case who.Gone:
		return "Duplicate spam: copies deleted (not in the server)", color, length
	case !out.longer.IsZero():
		return "Duplicate spam: copies deleted (already timed out)", color, "until " + discordfmt.Full(out.longer)
	case out.timeoutErr != nil:
		return "Duplicate spam: timeout failed", color, length
	}
	return "Duplicate spam: timed out", color, length
}

// dupOutcome is what a live duplicate action did.
type dupOutcome struct {
	caseID     int64     // 0 if no case was opened
	longer     time.Time // when the user's timeout ends, if later than ours would: it was left alone
	timeoutErr error     // the timeout failed
	errTexts   []string  // what went wrong, as the alert lists it
	errs       []error
}

// dupAct times the user out, opens a case if that worked, and deletes every copy either way,
// all with the run's reason (the one its late copies are deleted with). A user not in the server
// (who.Gone) can't be timed out: only the copies are deleted, and no case is opened.
func (s *Module) dupAct(ctx context.Context, cfg Settings, guildID snowflake.ID, who sender, v Verdict, reason string,
) dupOutcome {
	var out dupOutcome
	userID := who.User.ID
	if !who.Gone { // nothing to time out; the run's claim is kept, as after a refused timeout
		out = s.dupTimeout(ctx, cfg, guildID, who, reason)
	}
	for _, ref := range v.Messages {
		if err := s.deleteCopy(ctx, ref, reason); err != nil {
			out.errTexts = append(out.errTexts, fmt.Sprintf("delete %d: %v", ref.MessageID, err))
			out.errs = append(out.errs, fmt.Errorf("duplicate spam of %d: delete %d: %w", userID, ref.MessageID, err))
		}
	}
	return out
}

// dupTimeout times the user out and opens a case if that worked. A timeout that ends later than ours
// would stays as it is, without a case.
func (s *Module) dupTimeout(ctx context.Context, cfg Settings, guildID snowflake.ID, who sender, reason string) dupOutcome {
	var out dupOutcome
	userID, until := who.User.ID, s.now().Add(cfg.DupTimeout)
	if who.Member != nil {
		if now := who.Member.CommunicationDisabledUntil; now != nil && now.After(until) {
			out.longer = *now
			return out
		}
	}
	_, err := s.rest.UpdateMember(guildID, userID, discord.MemberUpdate{
		CommunicationDisabledUntil: omit.New(&until),
	}, rest.WithReason(reason), rest.WithCtx(ctx))
	actionq.Observe(ctx, routeTimeout, err)
	err = s.confirm(ctx, string(ActionTimeout), userID, err, func(ctx context.Context) (bool, error) {
		mem, readErr := s.rest.GetMember(guildID, userID, rest.WithCtx(ctx))
		actionq.Observe(ctx, routeMember, readErr)
		if readErr != nil {
			return false, fmt.Errorf("member %d: %w", userID, readErr)
		}
		return readback.Timeout(mem, until), nil
	})
	if err != nil {
		out.timeoutErr = err
		out.errTexts = append(out.errTexts, "timeout: "+err.Error())
		out.errs = append(out.errs, fmt.Errorf("duplicate spam of %d: timeout: %w", userID, err))
	} else if c, err := s.createCase(ctx, cases.New{
		GuildID: guildID, Action: string(ActionTimeout), TargetID: userID, ModeratorID: s.self.ID(),
		Reason: reason, Source: cases.SourceAntispam, ExpiresAt: &until,
	}); err != nil {
		out.errTexts = append(out.errTexts, caseNotStored)
		out.errs = append(out.errs, fmt.Errorf("duplicate spam of %d: %w", userID, err))
	} else {
		out.caseID = c.ID
	}
	return out
}

// deleteLeftover deletes a honeypot message the ban didn't: one an app posted for who, as the ban's deleted
// history covers only the user's own messages, or one of a user banned already (gone already is as
// good). A failure is kept in out for the alert and returned.
func (s *Module) deleteLeftover(ctx context.Context, who sender, m discord.Message, act Action, reason string,
	out *honeypotOutcome,
) error {
	if who.App == 0 && !out.already {
		return nil
	}
	err := s.rest.DeleteMessage(m.ChannelID, m.ID, rest.WithReason(reason), rest.WithCtx(ctx))
	actionq.Observe(ctx, routeMessages, err)
	if err != nil && !unknownMessage(err) {
		out.deleteErr = err
		return fmt.Errorf("honeypot %s of %d: delete message %d: %w", act, who.User.ID, m.ID, err)
	}
	return nil
}

// honeypotRepeat handles a honeypot message from a user acted on less than recentFor ago (or
// whose action is still queued): no new ban, case, hit or alert. In live mode the message is
// deleted, behind the member's action, since a softban, a failed ban or an app's message leaves
// it up; one the ban already removed counts as deleted.
func (s *Module) honeypotRepeat(ctx context.Context, guildID snowflake.ID, who sender, m discord.Message) {
	s.log.InfoContext(ctx, "honeypot hit, already acted on", slog.Uint64("user", uint64(who.User.ID)),
		slog.Uint64("message", uint64(m.ID)), slog.Bool("shadow", s.shadow))
	if s.shadow {
		s.recordSkipped(ctx, shadowlog.KindDelete, who, &m, shadowlog.Detail{Messages: 1})
		return
	}
	s.queueDelete(ctx, who.User.ID, pendingDelete{
		guildID: guildID, who: who, msg: m, reason: honeypotReason, honeypot: true,
		what: fmt.Sprintf("honeypot repeat of %d", who.User.ID),
	})
}

// lateCopy deletes a copy of a run already acted on (or queued), which was on its way when the
// run triggered: no new timeout, case or alert. The delete runs behind the member's action.
func (s *Module) lateCopy(ctx context.Context, guildID snowflake.ID, who sender, m discord.Message,
	run dupRun,
) {
	s.log.InfoContext(ctx, "duplicate spam, late copy", slog.Uint64("user", uint64(who.User.ID)),
		slog.Uint64("message", uint64(m.ID)), slog.Bool("shadow", s.shadow))
	if s.shadow {
		s.recordSkipped(ctx, shadowlog.KindDelete, who, &m, shadowlog.Detail{Messages: 1})
		return
	}
	s.queueDelete(ctx, who.User.ID, pendingDelete{
		guildID: guildID, who: who, msg: m, reason: run.reason,
		what: fmt.Sprintf("duplicate spam of %d, late copy", who.User.ID),
	})
}

// maxDeleteBatch is the most deletes one queued action carries. A flood from one member while
// their ban waits on the rate limit then takes one queue slot per batch, not one per message,
// so it can't crowd out other members' actions.
const maxDeleteBatch = 100

// bulkDeleteMaxAge guards the bulk path: Discord refuses to bulk-delete messages older than 14
// days. A repeat or late copy is minutes old when its batch runs, so it only matters after a
// long wait; the margin covers clock skew.
const bulkDeleteMaxAge = 14*24*time.Hour - time.Hour

// pendingDelete is a repeat, late copy or leftover of a ban waiting to be deleted.
type pendingDelete struct {
	guildID  snowflake.ID
	who      sender
	msg      discord.Message
	reason   string
	honeypot bool         // a honeypot repeat
	ban      *honeypotBan // a leftover of this ban
	what     string       // the error's context: whose repeat, late copy or leftover
}

// deleteBatch is one member's deletes in one queued action, filled while it waits.
type deleteBatch struct {
	refs    []pendingDelete
	charged int64 // bytes charged to the queue for the deletes after the first
}

// queueDelete queues ds, one to maxDeleteBatch, for the member: into the member's batch while that is still
// queued and has room for them, else as a new batch behind the member's earlier actions. Batches are low-priority
// actions; a delete joining one is charged to the queue first, and dropped if that is refused.
func (s *Module) queueDelete(ctx context.Context, member snowflake.ID, ds ...pendingDelete) {
	size := int64(actionOverhead)
	s.delMu.Lock()
	b := s.deletes[member]
	joins := b != nil && len(b.refs)+len(ds) <= maxDeleteBatch
	for i := range ds {
		charge := s.size(ds[i]) + deleteRefsCharge
		size += charge
		if joins && s.queue.Charge(ctx, charge, true) { // delMu before the queue's lock, never the reverse
			b.refs = append(b.refs, ds[i])
			b.charged += charge
		}
	}
	if joins {
		s.delMu.Unlock()
		return
	}
	b = &deleteBatch{refs: ds}
	s.deletes[member] = b
	s.delMu.Unlock()
	// take closes the batch to further deletes and returns them and their charges, which the
	// caller releases; a second take returns no charges.
	take := func() ([]pendingDelete, int64) {
		s.delMu.Lock()
		defer s.delMu.Unlock()
		if s.deletes[member] == b {
			delete(s.deletes, member)
		}
		charged := b.charged
		b.charged = 0
		return b.refs, charged
	}
	s.queue.Enqueue(ctx, actionq.Item{
		Key: member, Name: "deletes", Low: true, Size: size,
		Routes: routesFor(&ds[0].who, deleteRoutes, deleteFetchRoutes), // a later delete's fetch is observed, not listed
		Drop: func() int {
			refs, charged := take()
			s.queue.Release(charged)
			return len(refs)
		},
		Run: func(ctx context.Context) error {
			refs, charged := take()
			defer s.queue.Release(charged) // also when deleteAll panics
			return s.deleteAll(ctx, refs)
		},
	})
}

// stillDeleted reports whether d is still to be deleted with the settings as they are now and
// who, d's sender as resolved now: not in shadow mode, the member not exempt or staff since,
// a honeypot repeat still in the honeypot with an action, and a leftover still covered by its ban.
func (s *Module) stillDeleted(cfg Settings, d *pendingDelete, who sender) bool {
	if s.shadow {
		return false
	}
	author, err := s.author(d.guildID, d.msg, who)
	if err != nil || author.Skipped() {
		return false
	}
	if d.ban != nil {
		return stillLeft(cfg, d, who)
	}
	return !d.honeypot ||
		HoneypotDecision(cfg.HoneypotChannel, s.honeypotScope(d.msg.ChannelID), author, cfg.HoneypotAction) != ActionNone
}

// deleteAll deletes what of refs is still to be deleted: per channel and reason, each message
// once, up to 100 at a time in one bulk delete; singly when one is left, a message is too old
// for a bulk delete, or Discord refuses the bulk delete with a 4xx (one bad message refuses the
// whole call). A bulk delete cut short otherwise (429, 5xx, out of time) is an error and not
// retried: deletes hold no claim. All of refs are one member's, so an app owner the chain step
// couldn't resolve is resolved once for the batch; if that fails, their deletes are skipped
// (one warning) and the others still run.
func (s *Module) deleteAll(ctx context.Context, refs []pendingDelete) error {
	cfg := s.settings.Current()
	if s.shadow {
		return nil
	}
	senders, ok, err := s.batchSenders(ctx, refs)
	type group struct {
		channelID snowflake.ID
		reason    string
	}
	var (
		order  []group
		groups = map[group][]pendingDelete{}
		seen   = map[snowflake.ID]bool{}
		errs   = []error{err}
	)
	cutoff := s.now().Add(-bulkDeleteMaxAge)
	for i := range refs {
		d := refs[i]
		if seen[d.msg.ID] || !ok[i] || !s.stillDeleted(cfg, &d, senders[i]) {
			continue
		}
		seen[d.msg.ID] = true
		if d.msg.ID.Time().Before(cutoff) {
			errs = append(errs, s.deleteOne(ctx, &d))
			continue
		}
		g := group{d.msg.ChannelID, d.reason}
		if _, ok := groups[g]; !ok {
			order = append(order, g)
		}
		groups[g] = append(groups[g], d)
	}
	for _, g := range order {
		for chunk := range slices.Chunk(groups[g], 100) {
			errs = append(errs, s.deleteChunk(ctx, g.channelID, g.reason, chunk))
		}
	}
	return errors.Join(errs...)
}

// deleteChunk deletes chunk, all in channelID with reason: in one bulk delete, singly for one
// message or after a refused bulk delete.
func (s *Module) deleteChunk(ctx context.Context, channelID snowflake.ID, reason string, chunk []pendingDelete) error {
	if len(chunk) > 1 {
		ids := make([]snowflake.ID, len(chunk))
		for i := range chunk {
			ids[i] = chunk[i].msg.ID
		}
		err := s.rest.BulkDeleteMessages(channelID, ids, rest.WithReason(reason), rest.WithCtx(ctx))
		actionq.Observe(ctx, routeMessages, err)
		if err == nil {
			return nil
		}
		if !refused(err) {
			return fmt.Errorf("%s: bulk delete of %d messages in %d: %w", chunk[0].what, len(ids), channelID, err)
		}
	}
	errs := make([]error, 0, len(chunk))
	for i := range chunk {
		errs = append(errs, s.deleteOne(ctx, &chunk[i]))
	}
	return errors.Join(errs...)
}

// deleteOne deletes d's message. One that is gone already, removed by the ban or by staff, counts as deleted.
func (s *Module) deleteOne(ctx context.Context, d *pendingDelete) error {
	err := s.rest.DeleteMessage(d.msg.ChannelID, d.msg.ID, rest.WithReason(d.reason), rest.WithCtx(ctx))
	actionq.Observe(ctx, routeMessages, err)
	if err == nil || unknownMessage(err) {
		return nil
	}
	return fmt.Errorf("%s: delete %d: %w", d.what, d.msg.ID, err)
}

// memberNow is who with the member as it is now, for the checks an action repeats when it
// runs: the cache's; else the member the message carried; else, for an app's owner the chain
// step couldn't resolve, fetched from Discord within memberFetchTimeout. A 404 with code 10007
// (Unknown Member) is no error: who comes back marked Gone, not in the server. Any other
// failure is returned, with who naming the user: the caller does nothing (fail closed).
func (s *Module) memberNow(ctx context.Context, guildID snowflake.ID, who sender) (sender, error) {
	if mem, ok := s.caches.Member(guildID, who.User.ID); ok {
		who.resolve(&mem)
		return who, nil
	}
	if !who.Unresolved {
		return who, nil
	}
	ctx, cancel := context.WithTimeout(ctx, memberFetchTimeout)
	defer cancel()
	mem, err := s.rest.GetMember(guildID, who.User.ID, rest.WithCtx(ctx))
	actionq.Observe(ctx, routeMember, err) // ctx's 5 s ending counts: it is the route's give-up
	switch {
	case discorderr.UnknownMember(err):
		who.Unresolved, who.Gone = false, true
		return who, nil
	case err != nil:
		return who, fmt.Errorf("fetch member %d: %w", who.User.ID, err)
	}
	who.resolve(mem)
	return who, nil
}

// batchSenders resolves each of refs' senders now (memberNow), fetching an unresolved app owner
// at most once: refs are one member's. ok[i] is false for a delete whose sender couldn't be
// resolved; those are counted in one warning naming the first, or, when the action's context
// ended (shutdown), returned as its error.
func (s *Module) batchSenders(ctx context.Context, refs []pendingDelete) (senders []sender, ok []bool, err error) {
	senders, ok = make([]sender, len(refs)), make([]bool, len(refs))
	var (
		fetched  bool
		resolved sender
		fetchErr error
		skipped  int
		first    int
	)
	for i := range refs {
		who := refs[i].who
		if !who.Unresolved {
			senders[i], _ = s.memberNow(ctx, refs[i].guildID, who) // no fetch: never fails
			ok[i] = true
			continue
		}
		if !fetched {
			resolved, fetchErr = s.memberNow(ctx, refs[i].guildID, who)
			fetched = true
		}
		if fetchErr != nil {
			if skipped == 0 {
				first = i
			}
			skipped++
			continue
		}
		who.User, who.Member, who.Unresolved, who.Gone = resolved.User, resolved.Member, resolved.Unresolved, resolved.Gone
		senders[i], ok[i] = who, true
	}
	if skipped > 0 {
		err = s.unknownSender(ctx, "deletes", refs[first].msg.ID, refs[first].who.User.ID, fetchErr, slog.Int("skipped", skipped))
	}
	return senders, ok, err
}

// unknownSender handles an action that does nothing for message because its app owner's member
// couldn't be fetched: without their roles anti-spam can't tell staff apart. A fetch cut because
// the action's context ended (shutdown, or the action's minute) is the action's failure,
// returned to be counted like any cancelled action; any other failure is a warning and no error.
func (s *Module) unknownSender(ctx context.Context, action string, message, user snowflake.ID, err error,
	attrs ...slog.Attr,
) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%s of %d: %w", action, user, err)
	}
	s.warnUnknown(ctx, action, message, user, err, attrs...)
	return nil
}

// warnUnknown logs that an action did nothing for message because its app owner's member is
// unknown.
func (s *Module) warnUnknown(ctx context.Context, action string, message, user snowflake.ID, err error, attrs ...slog.Attr) {
	args := make([]any, 0, 4+len(attrs))
	args = append(args,
		slog.String("action", action), slog.Uint64("message", uint64(message)), slog.Uint64("user", uint64(user)),
		slog.Any("err", err))
	for _, a := range attrs {
		args = append(args, a)
	}
	s.log.WarnContext(ctx, "app message sender unknown, not checked", args...)
}

func unknownMessage(err error) bool {
	var re *rest.Error
	return errors.As(err, &re) && re.Code == rest.JSONErrorCodeUnknownMessage
}

// createCase opens c on a bookkeeping context.
func (s *Module) createCase(ctx context.Context, c cases.New) (cases.Case, error) {
	ctx, cancel := s.queue.Bookkeeping(ctx)
	defer cancel()
	return s.cases.Create(ctx, s.db, c) //nolint:wrapcheck // the callers wrap it with the action and member
}

// withCaseQuote is the most message text an alert quotes when it goes out with its case's
// embed: the two share Discord's 6000 characters per message, and the case's reason may later
// be edited up to 1024 (TestAlertWithCaseFits).
const withCaseQuote = 2400

// quoteLimit is how much message text an alert quotes: limit alone, less with a case.
func quoteLimit(caseID int64, limit int) int {
	if caseID != 0 {
		return min(limit, withCaseQuote)
	}
	return limit
}

// alert posts e to the mod log, pinging role unless it is zero. With a case (caseID not 0) the
// alert goes out as the case's post (cases.Service.Post): one message with the case's embed
// first; otherwise (shadow mode, a failed action) on its own.
func (s *Module) alert(ctx context.Context, channelID snowflake.ID, e discord.Embed, role snowflake.ID, caseID int64) {
	p := logpost.Post{Embeds: []discord.Embed{e}}
	if role != 0 {
		p.Content = fmt.Sprintf("<@&%d>", role)
		p.AllowedMentions = &discord.AllowedMentions{Roles: []snowflake.ID{role}}
	}
	if caseID != 0 {
		s.cases.Post(ctx, caseID, p)
		return
	}
	s.posts.Enqueue(ctx, channelID, p)
}
