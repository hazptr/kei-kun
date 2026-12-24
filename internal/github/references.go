package github

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/posthere"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// The reply queue's sizes and budgets (docs/github.md#references). A channel gets at most one
// reference reply per 10 s, so they take about one item per busy channel; hints, which have no such
// limit, are Low and take at most half the queue.
const (
	// replyWorkers is how many replies are worked on at once: each resolves up to 3 references
	// (a live lookup waits up to 5 s for GitHub) and sends one message.
	replyWorkers = 2
	// replyQueueSize and replyQueueBytes bound the waiting replies; past either a reply is
	// dropped. An item holds a channel, a message and up to 3 references: well under 1 KiB.
	replyQueueSize  = 100
	replyQueueBytes = 1 << 20
	// replyTimeout bounds one reply: 3 live lookups of 5 s at most, then the send and its one
	// retry without the reference.
	replyTimeout = 30 * time.Second
	// replyBookkeeping is the queue's Bookkeeping bound; replies have no bookkeeping of their
	// own, so it only sets how early Close cuts running replies.
	replyBookkeeping = 5 * time.Second
	// replyBacklogDepth and replyBacklogAge make health Degraded.
	replyBacklogDepth = 50
	replyBacklogAge   = time.Minute
	// replyMaxAge is the queue's MaxAge, how late a reply or hint may still go out: one queued
	// that long (behind a stalled queue, or held by a global rate limit) is expired, its limits
	// given back through its Drop, since the conversation has moved on.
	replyMaxAge = time.Minute
	// routeSend is the replies' and hints' one route: CreateMessage, the retry without the
	// reference included.
	routeSend actionq.Route = "send"
)

// sendRoutes is a reply's and a hint's Item.Routes, one slice for every item.
var sendRoutes = []actionq.Route{routeSend} //nolint:gochecknoglobals // shared by every item, never written

// replyPause pauses the send route after 5 transient failures in a row within a minute of each
// other, for 5 s, doubling after each failed probe up to a minute (ADR 0014 G3).
func replyPause() actionq.PauseConfig {
	return actionq.PauseConfig{After: 5, Window: time.Minute, First: 5 * time.Second, Max: time.Minute}
}

// replyConfig is the reply queue's configuration, paused by global and on transient send
// failures, its items expiring at replyMaxAge.
func replyConfig(global actionq.GlobalLimit) actionq.Config {
	return actionq.Config{
		Workers: replyWorkers, MaxItems: replyQueueSize, Timeout: replyTimeout, Bookkeeping: replyBookkeeping,
		BacklogDepth: replyBacklogDepth, BacklogAge: replyBacklogAge, MaxBytes: replyQueueBytes, Global: global,
		MaxAge: replyMaxAge, Pause: replyPause(),
	}
}

// discordREST is what the module does on Discord (the client's REST API).
type discordREST interface {
	CreateMessage(channelID snowflake.ID, mc discord.MessageCreate, opts ...rest.RequestOpt) (*discord.Message, error)
	DeleteMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) error
	GetChannel(channelID snowflake.ID, opts ...rest.RequestOpt) (discord.Channel, error)
	GetMessage(channelID, messageID snowflake.ID, opts ...rest.RequestOpt) (*discord.Message, error)
}

// guildCache answers the staff rule (core.MemberFromCache), who a member is, and what a channel is
// and a thread's parent (the client's caches).
type guildCache interface {
	core.MemberCache
	pickers.ChannelCache
	Member(guildID, userID snowflake.ID) (discord.Member, bool)
	MembersLen(guildID snowflake.ID) int
	GuildThread(channelID snowflake.ID) (discord.GuildThread, bool)
}

// Discord is what the module needs of Discord for its replies: the shared settings (the staff
// rule), the REST API, the gateway caches and the global rate limit, which pauses the replies
// while its reset is pending (the client's restlimit.Limiter; nil never pauses).
type Discord struct {
	Access accessChecker
	REST   discordREST
	Caches guildCache
	Global actionq.GlobalLimit
	// Self is the bot, whose permissions references in every channel check first.
	Self identity
	// PostHere puts /issue search's answers in the channel.
	PostHere *posthere.Service
}

// identity is the bot's own user ID.
type identity interface{ ID() snowflake.ID }

// refJob is a reply to queue: the references of message in channel, admitted at at.
type refJob struct {
	channel, message snowflake.ID
	refs             []refKey
	at               time.Time
}

// OnMessage implements core.Trigger: the references step (§6) and the support hints (§9), after
// every step that answers messages, and the issues to watch for fixed replies (ADR 0027 §2). It never
// waits on Discord or GitHub (ADR 0014 §1): it queues the issues the message names, skips
// a message an earlier step claimed, then gives the message to references and to hints, which
// read the settings, the caches and their in-memory state and queue their replies on the reply
// queue, keyed by channel. Their database reads share one db.Bound. It always passes: a
// reference or a hint annotates a message, it doesn't answer it. A message pointing at an issue
// gets no hint, so one with a reference gets the reference reply alone.
func (m *Module) OnMessage(ctx context.Context, msg *core.Message) (core.Verdict, error) {
	s := m.settings.Current()
	m.onMentions(ctx, &s, msg)
	if msg.Claimed != "" {
		return core.Pass, nil
	}
	ctx, cancel := db.Bound(ctx)
	defer cancel()
	err := errors.Join(m.onReferences(ctx, &s, msg), m.onHints(ctx, &s, msg))
	return core.Pass, err
}

// onReferences is the references' part of the chain step (§6): it finds the references of a
// member's message in a channel they are answered in (referenceChannel; with reference_scope all
// also one the bot may reply in), applies the limits and queues the reply; in Shadow it logs the would-be reply
// instead (its limits taken, as a sent reply's would be) and queues nothing. Its one database read, which
// repositories have rows in use, runs on ctx (bounded by OnMessage) and only for a message with
// a reference of a configured repository the in-memory limits would admit.
func (m *Module) onReferences(ctx context.Context, s *Settings, msg *core.Message) error {
	e := msg.Event
	author := e.Message.Author
	// Most messages have no "#": they end here, with nothing built for them.
	if !m.referencing(s) || !memberText(&e.Message) || !strings.Contains(e.Message.Content, "#") ||
		!m.referenceChannel(s, e.ChannelID) {
		return nil
	}
	confs := configured(s)
	refs := findRefs(e.Message.Content, newRefRepos(confs, nil))
	if len(refs) == 0 {
		return nil
	}
	now := m.now()
	staff := m.limitExempt(e.GuildID, author.ID, e.Message.Member)
	if !m.limits.mayAdmit(e.ChannelID, author.ID, refs, staff, now, &m.replies) {
		return nil
	}
	if s.ReferenceScope == ReferencesAll && !m.mayReply(e.ChannelID) {
		return nil
	}
	inUse, err := m.reposInUse(ctx)
	if err != nil {
		return err
	}
	refs = findRefs(e.Message.Content, newRefRepos(confs, func(repo string) bool { return inUse[repo] }))
	refs, ok := m.limits.admit(e.ChannelID, author.ID, refs, staff, now, &m.replies)
	if !ok {
		return nil
	}
	if m.inShadow {
		m.wouldReply.Add(1)
		m.log.InfoContext(ctx, "would reply", slog.Uint64("channel", uint64(e.ChannelID)),
			slog.Uint64("message", uint64(e.Message.ID)), slog.String("refs", refNames(refs)))
		m.would.Record(ctx, shadowlog.Entry{
			Kind: shadowlog.KindReference, Channel: e.ChannelID, Message: e.Message.ID, Content: e.Message.Content,
			Users: []snowflake.ID{author.ID}, Detail: shadowlog.Detail{Links: refLinks(refs)},
		})
		return nil
	}
	m.queueReply(ctx, &refJob{channel: e.ChannelID, message: e.Message.ID, refs: refs, at: now})
	return nil
}

// refLinks are refs for the shadow log.
func refLinks(refs []refKey) []shadowlog.Link {
	out := make([]shadowlog.Link, len(refs))
	for i, r := range refs {
		out[i] = issueLink(r.repo, r.number)
	}
	return out
}

func issueLink(repo string, number int) shadowlog.Link {
	return shadowlog.Link{Text: repo + "#" + strconv.Itoa(number), URL: itemURL(repo, number, false)}
}

// refNames are refs as the shadow log lists them: repo#number, space-separated.
func refNames(refs []refKey) string {
	parts := make([]string, len(refs))
	for i, r := range refs {
		parts[i] = r.repo + "#" + strconv.Itoa(r.number)
	}
	return strings.Join(parts, " ")
}

// memberText reports whether msg is a member's own text: a default message or a reply, not
// from a bot, a webhook or the system. Other types (a thread's creation notice carries its name
// as content) aren't read.
func memberText(msg *discord.Message) bool {
	return (msg.Type == discord.MessageTypeDefault || msg.Type == discord.MessageTypeReply) &&
		!msg.Author.Bot && !msg.Author.System && msg.WebhookID == nil
}

// referencing reports whether references run: on, with repositories and a token
// (without one every feature answers as if the index were empty, §3).
func (m *Module) referencing(s *Settings) bool {
	return s.References && len(s.Repositories) > 0 && m.token != ""
}

// referenceChannel reports whether references are answered in ch (referencesIn), a thread's
// parent from the channel cache: an uncached thread counts as an unlisted channel, with no
// REST call (§6).
func (m *Module) referenceChannel(s *Settings, ch snowflake.ID) bool {
	if s.referencesIn(ch, 0) {
		return true
	}
	if m.discord.Caches == nil {
		return false
	}
	th, ok := m.discord.Caches.GuildThread(ch)
	return ok && th.ParentID() != nil && s.referencesIn(ch, *th.ParentID())
}

// mayReply reports whether the bot may reply in ch by the cached permissions, a thread's being its
// parent's. With every channel in scope one it may only read is nothing to report, so it is passed
// over instead of paused after a refusal. True when the caches can't tell: Discord then decides.
func (m *Module) mayReply(ch snowflake.ID) bool {
	c := m.discord.Caches
	if c == nil {
		return true
	}
	at, ok := c.Channel(ch)
	if !ok {
		return true
	}
	need := Permissions.Remove(discord.PermissionSendMessagesInThreads)
	if th, isThread := at.(discord.GuildThread); isThread {
		need = Permissions.Remove(discord.PermissionSendMessages)
		if th.ThreadMetadata.Locked {
			need = need.Add(discord.PermissionManageThreads)
		}
		if th.ParentID() == nil {
			return true
		}
		if at, ok = c.Channel(*th.ParentID()); !ok {
			return true
		}
	}
	switch at.Type() {
	case discord.ChannelTypeGuildVoice, discord.ChannelTypeGuildStageVoice:
		need = need.Add(discord.PermissionConnect) // denying it denies the channel's chat too
	default:
	}
	me, err := core.CachedMember(c, m.guild, m.discord.Self.ID())
	if err != nil {
		return true
	}
	return c.MemberPermissionsInChannel(at, me).Has(need)
}

// limitExempt reports whether the author is in github.reference_limit_exempt, from the caches; a
// guild or role the cache lacks reads as in no scope, so the member limit applies.
func (m *Module) limitExempt(guild, user snowflake.ID, member *discord.Member) bool {
	return m.inScope(guild, user, member, ScopeReferenceLimitExempt)
}

// inScope reports whether the author is in scope, from the caches; a member the cache can't
// resolve is in none, counted in scopeMisses.
func (m *Module) inScope(guild, user snowflake.ID, member *discord.Member, scope core.ScopeID) bool {
	mem, err := core.MemberFromCache(m.discord.Caches, guild, user, member)
	if err != nil {
		m.scopeMisses.Add(1)
		return false
	}
	return m.discord.Access.In(mem, scope)
}

// reposInUse are the stored repositories whose rows are in use, read on ctx, which the chain
// step bounds with db.Bound. It is
// read per message rather than kept from the sync job: the step asks only once the in-memory
// limits would admit the message, so it costs one small statement per reply at most, and a state
// the sync job or a settings change just wrote is seen at once.
func (m *Module) reposInUse(ctx context.Context) (map[string]bool, error) {
	rows, err := listRepos(ctx, m.stepDB, m.guild)
	if err != nil {
		return nil, fmt.Errorf("references: %w", err)
	}
	out := make(map[string]bool, len(rows))
	for i := range rows {
		if rows[i].usesRows() {
			out[rows[i].Repo] = true
		}
	}
	return out, nil
}

// queueReply queues j's reply, keyed by its channel. Dropped (the queue full, or abandoned at
// shutdown) or expired (queued over replyMaxAge), it gives back what the limits counted.
func (m *Module) queueReply(ctx context.Context, j *refJob) {
	m.queue.Enqueue(ctx, actionq.Item{
		Key:    j.channel,
		Name:   "references",
		Routes: sendRoutes,
		Run:    func(ctx context.Context) error { return m.reply(ctx, j) },
		Drop: func() int {
			m.unsent(j)
			return 1
		},
		Size: m.size(j),
	})
}

// unsent gives back what the limits counted for j, whose reply went out to no one.
func (m *Module) unsent(j *refJob) { m.limits.unsent(j.channel, j.refs, j.at, &m.replies) }

// reply resolves j's references (the index, else the live lookup) and sends what resolved.
// Nothing resolved, references turned off meanwhile, the channel paused, or the send failing
// sends nothing and gives back what the limits counted. A database error on one reference leaves it out and is returned after the send.
func (m *Module) reply(ctx context.Context, j *refJob) error {
	s := m.settings.Current()
	now := m.now()
	if !m.referencing(&s) || m.limits.isPaused(j.channel, now) {
		m.unsent(j)
		return nil
	}
	refs := make([]Ref, 0, len(j.refs))
	var errs []error
	for _, k := range j.refs {
		ref, ok, err := m.resolve(ctx, k.repo, k.number)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("resolve %s#%d: %w", k.repo, k.number, err))
		case ok:
			refs = append(refs, ref)
		}
	}
	if len(refs) > 0 {
		if _, err := m.send(ctx, j.channel, ReferenceReply(j.message, refs, s.EmbedImage)); err != nil {
			if !errors.Is(err, errPaused) {
				errs = append(errs, err)
			}
			refs = nil
		}
	}
	if len(refs) == 0 {
		m.unsent(j)
	}
	return errors.Join(errs...)
}

// errPaused is send's answer when Discord refused for permissions: nothing went out, and the
// pause is logged already.
var errPaused = errors.New("replies paused")

// errGone is send's answer when the message to reply to is gone and mc must not go out without it.
var errGone = errors.New("message gone")

// send posts mc in ch and returns the message sent. A reply Discord refuses because the message it replies to is unknown
// (deleted meanwhile) is sent once more without the reference, unless it says FailIfNotExists: then
// nothing goes out and send returns errGone. No other failure is retried
// (§6). A refusal for missing access or permissions pauses replies in ch for pauseFor, with a
// warning and the health line, and returns errPaused; any other failure is returned. Each call
// is observed under the send route, which pauses the queue on transient failures.
func (m *Module) send(ctx context.Context, ch snowflake.ID, mc discord.MessageCreate) (*discord.Message, error) {
	sent, err := m.discord.REST.CreateMessage(ch, mc, rest.WithCtx(ctx))
	actionq.Observe(ctx, routeSend, err)
	if err != nil && mc.MessageReference != nil && discorderr.UnknownReference(err) {
		if mc.MessageReference.FailIfNotExists {
			return nil, errGone
		}
		mc.MessageReference = nil
		sent, err = m.discord.REST.CreateMessage(ch, mc, rest.WithCtx(ctx))
		actionq.Observe(ctx, routeSend, err)
	}
	switch {
	case err == nil:
		return sent, nil
	case discorderr.MissingPermissions(err):
		m.limits.pause(ch, m.now())
		m.log.WarnContext(ctx, "replies paused: missing permissions", slog.Uint64("channel", uint64(ch)),
			slog.Int("code", int(discorderr.Classify(err).Code)))
		return nil, errPaused
	}
	return nil, fmt.Errorf("send reply in %d: %w", ch, err)
}
