// Package modlog keeps the message cache and posts event logs to the configured log channels: a
// listener for message, member and audit events, with the cache purge as its job.
package modlog

import (
	"context"
	"fmt"
	"iter"
	"log/slog"
	"slices"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/auditlog"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/gwext"
	"github.com/hazptr/kei-kun/internal/logpost"
)

// purgeEvery is how often cached messages past the TTL are deleted.
const purgeEvery = time.Hour

// purgePause is the wait between two purge batches, so a backlog's deletes leave the database
// room for the gateway's writes.
const purgePause = 100 * time.Millisecond

// freshEdit is how close to the event an uncached message's edit time must be for the update
// to count as an edit: Discord resends the old edit time with pins and link unfurls.
const freshEdit = time.Minute

// poster posts to log channels (logpost.Poster).
type poster interface {
	Enqueue(ctx context.Context, channelID snowflake.ID, p logpost.Post)
	EditNow(ctx context.Context, channelID, messageID snowflake.ID, mu discord.MessageUpdate) error
}

// caches reads the client's caches: members for names, channels for a thread's parent and the
// Messages section's channel filter, emoji for the posts.
type caches interface {
	Member(guildID, userID snowflake.ID) (discord.Member, bool)
	Channel(channelID snowflake.ID) (discord.GuildChannel, bool)
	ChannelsForGuild(guildID snowflake.ID) iter.Seq[discord.GuildChannel]
	Emoji(guildID, emojiID snowflake.ID) (discord.Emoji, bool)
}

// identity is the bot's own user ID (the client); it is 0 until READY, so read it per use.
type identity interface {
	ID() snowflake.ID
}

// Module is modlog: the message cache, the event logs and the purge job.
type Module struct {
	settings core.Source[Settings]
	shared   core.Source[core.Shared]
	db       db.DBTX
	posts    poster
	caches   caches
	left     *leftUsers
	pending  *pendingActions
	parkWait time.Duration
	self     identity
	native   core.NativeCases
	now      func() time.Time
	// pause waits between purge batches and batch is their size; tests replace both so they
	// neither wait nor seed thousands of rows.
	pause func(ctx context.Context) error
	batch int32
	pages Pages
	// copies keeps the files of logged messages (ADR 0013 §16).
	copies *copier
	log    *slog.Logger
}

var (
	_ core.Listener     = (*Module)(nil)
	_ core.Worker       = (*Module)(nil)
	_ core.Reporter     = (*Module)(nil)
	_ core.Permissioned = (*Module)(nil)
	_ core.Capable      = (*Module)(nil)
)

// Permissions is what logging needs: the messages of the channels it caches and the audit log
// for who acted and why. Its posts and transcripts need logpost's.
const Permissions = discord.PermissionViewChannel | discord.PermissionViewAuditLog

// New returns the module. native says who posts what is done outside the bot; now is the clock; pages is what the dashboard section reads through;
// copies is what the attachment copies run on.
func New(settings core.Source[Settings], shared core.Source[core.Shared], q db.DBTX, posts poster,
	c caches, self identity, native core.NativeCases, now func() time.Time, pages Pages, copies CopyConfig, log *slog.Logger,
) *Module {
	s := &Module{
		settings: settings, shared: shared, db: q, posts: posts, caches: c,
		left: newLeftUsers(leftMax, leftTTL), pending: newPendingActions(leftMax), parkWait: parkWait,
		self: self, native: native, now: now, pause: pauseBetweenBatches, batch: purgeBatch, pages: pages,
		log: log.With(slog.String("module", Name)),
	}
	s.copies = newCopier(s, copies)
	return s
}

// Name implements core.Module.
func (s *Module) Name() string { return Name }

// Permissions implements core.Permissioned.
func (*Module) Permissions() discord.Permissions { return Permissions }

// Listen implements core.Listener. Message events are keyed by channel, so a message's create,
// edit and delete reach the cache in gateway order; member events and audit entries by user (the
// entry's target), so a ban or kick entry and its target's leave are handled in gateway order,
// whichever Discord sends first. Each handler call's statements run on one db.Bound context.
func (s *Module) Listen(subs *core.Subscriptions) {
	core.On(subs, func(e *events.GuildMessageCreate) snowflake.ID { return e.ChannelID }, s.onCreate)
	core.On(subs, func(e *events.GuildMessageUpdate) snowflake.ID { return e.ChannelID }, s.onEdit)
	core.On(subs, func(e *events.GuildMessageDelete) snowflake.ID { return e.ChannelID }, s.onDelete)
	core.On(subs, func(e *gwext.GuildMessageDeleteBulk) snowflake.ID { return e.ChannelID }, s.onBulkDelete)
	core.On(subs, func(e *events.GuildMemberJoin) snowflake.ID { return e.Member.User.ID }, s.onJoin)
	core.On(subs, func(e *events.GuildMemberLeave) snowflake.ID { return e.User.ID }, s.onLeave)
	core.On(subs, func(e *events.GuildMemberUpdate) snowflake.ID { return e.Member.User.ID }, s.onMemberUpdate)
	core.On(subs, auditlog.Key, s.onAudit)
}

// Jobs implements core.Worker: the hourly purge of cached messages, recorded edits and deletes and
// member history past their TTLs (with the folding of names recorded before migration 00023) and of
// the attachment copies none of them lists, the settling of parked mod actions, and the attachment
// copies' own jobs.
func (s *Module) Jobs() []core.Job {
	return append([]core.Job{
		core.Every("purge", func() time.Duration { return purgeEvery }, s.purge),
		{Name: "settle", Run: s.settleLoop},
	}, s.copies.coreJobs()...)
}

// Health implements core.Reporter: the estimated number of cached messages, and the attachment
// copies. A failed read is Down: without the cache, delete and edit logs have no content. Without a
// log channel, the mod log among them, nothing is posted: a problem.
func (s *Module) Health(ctx context.Context) core.Health {
	var h core.Health
	n, ok, err := estimateMessages(ctx, s.db)
	switch {
	case err != nil:
		s.log.WarnContext(ctx, "estimate cached messages for health", slog.Any("err", err))
		h.Add(core.Problem{State: core.StateDown, Text: msgHealthUnreadable()})
	case ok:
		h.Headline(msgHealthCached(), msgHealthEstimate(int(n)))
	default:
		h.Headline(msgHealthCached(), msgHealthNotCounted())
	}
	set := s.settings.Current()
	if !slices.ContainsFunc(s.logChannels(&set), func(ch snowflake.ID) bool { return ch != 0 }) {
		h.Add(core.Problem{State: core.StateDegraded, Text: msgHealthNoChannel(), Fix: core.FixSetting(Name, KeyLogMessages)})
	}
	s.copies.health(ctx, &h)
	return h
}

func (s *Module) post(ctx context.Context, channelID snowflake.ID, embeds ...discord.Embed) {
	s.posts.Enqueue(ctx, channelID, logpost.Post{Embeds: embeds})
}

// messageLogged is the channel rule: message events in channelID are logged unless it, or parent
// (the thread's parent channel; 0 for none or not known), is a log channel or ignored. So a thread
// or forum post is judged by its channel.
func messageLogged(logs, ignored []snowflake.ID, channelID, parent snowflake.ID) bool {
	for _, id := range []snowflake.ID{channelID, parent} {
		if id != 0 && (slices.Contains(logs, id) || slices.Contains(ignored, id)) {
			return false
		}
	}
	return true
}

// logChannels are the channels the logs post to under set, the mod log's included; 0 for one unset.
func (s *Module) logChannels(set *Settings) []snowflake.ID {
	return []snowflake.ID{set.LogMessages, set.LogMembers, set.LogMemberUpdates, s.shared.Current().Logs.Mod}
}

// scope is what the rules decide for message events in one channel.
type scope struct {
	logged bool         // cached and posted: the channel rule
	record bool         // written to message_log: logged, and the channel is in the cache
	parent snowflake.ID // the thread's parent channel; 0 for none or not known
	logCh  snowflake.ID // the messages log channel; 0 unset
}

// scope applies the channel rule to channelID. A thread is judged by its parent from the channel
// cache. A channel missing from the cache could be a thread of an ignored channel, so it is not
// recorded (failing closed), and is posted as before threads were judged by their parent: by its
// own ID.
func (s *Module) scope(channelID snowflake.ID) scope {
	var parent snowflake.ID
	ch, known := s.caches.Channel(channelID)
	if th, ok := ch.(discord.GuildThread); known && ok && th.ParentID() != nil {
		parent = *th.ParentID()
	}
	set := s.settings.Current()
	logged := messageLogged(s.logChannels(&set), set.IgnoredChannels, channelID, parent)
	return scope{logged: logged, record: logged && known, parent: parent, logCh: set.LogMessages}
}

// record is how events under sc are recorded in message_log.
func (s *Module) record(sc scope) record {
	return record{on: sc.record, selfID: s.self.ID()}
}

// deref is *n, 0 for nil.
func deref(n *int) int {
	if n == nil {
		return 0
	}
	return *n
}

func toAttachments(out []Attachment, atts []discord.Attachment) []Attachment {
	for i := range atts {
		a := &atts[i]
		ct := ""
		if a.ContentType != nil {
			ct = *a.ContentType
		}
		out = append(out, Attachment{
			ID: a.ID, Filename: a.Filename, URL: a.URL, ProxyURL: a.ProxyURL, Size: a.Size, ContentType: ct,
			Animated: a.Flags.Has(discord.AttachmentFlagIsAnimated), Spoiler: a.Flags.Has(discord.AttachmentFlagIsSpoiler),
			Width: deref(a.Width), Height: deref(a.Height),
		})
	}
	return out
}

// displayName is the name the server showed for m's author: the nickname, else the global name,
// else the username.
func displayName(m *discord.Message) string {
	if m.Member != nil && m.Member.Nick != nil && *m.Member.Nick != "" {
		return *m.Member.Nick
	}
	if m.Author.GlobalName != nil && *m.Author.GlobalName != "" {
		return *m.Author.GlobalName
	}
	return m.Author.Username
}

// authorAvatar is the CDN path (no host or extension) of the avatar the server showed for m's
// author: the server avatar, else the user's (a webhook's own for a webhook); "" for the default.
// A path rather than a hash, since the two kinds live at different paths.
func authorAvatar(m *discord.Message, guildID snowflake.ID) string {
	if m.Member != nil && m.Member.Avatar != nil && *m.Member.Avatar != "" {
		return fmt.Sprintf("guilds/%d/users/%d/avatars/%s", guildID, m.Author.ID, *m.Member.Avatar)
	}
	if m.Author.Avatar != nil && *m.Author.Avatar != "" {
		return fmt.Sprintf("avatars/%d/%s", m.Author.ID, *m.Author.Avatar)
	}
	return ""
}

// toCached is the cache row for m, parent being its thread's parent channel (0 for none). A
// forwarded message has no text or files of its own; it carries the forwarded message's, which
// are what the channel showed, so they are cached.
func toCached(m *discord.Message, guildID, parent snowflake.ID) CachedMessage {
	content := m.Content
	atts := toAttachments(make([]Attachment, 0, len(m.Attachments)), m.Attachments)
	for i := range m.MessageSnapshots {
		snap := &m.MessageSnapshots[i].Message
		if content == "" {
			content = snap.Content
		}
		own := len(atts)
		atts = toAttachments(atts, snap.Attachments)
		for i := own; i < len(atts); i++ {
			atts[i].Forwarded = true
		}
	}
	created := m.CreatedAt
	if created.IsZero() {
		created = m.ID.Time()
	}
	return CachedMessage{
		MessageID:    m.ID,
		GuildID:      guildID,
		ChannelID:    m.ChannelID,
		ParentID:     parent,
		AuthorID:     m.Author.ID,
		AuthorTag:    m.Author.Username,
		AuthorName:   displayName(m),
		AuthorAvatar: authorAvatar(m, guildID),
		AuthorBot:    m.Author.Bot || m.WebhookID != nil,
		Content:      content,
		Attachments:  atts,
		CreatedAt:    created,
		EditedAt:     m.EditedTimestamp,
	}
}

// onCreate caches the message, unless its channel's messages are never logged, and queues its files
// for copying when its delete would be recorded.
func (s *Module) onCreate(ctx context.Context, e *events.GuildMessageCreate) error {
	sc := s.scope(e.ChannelID)
	if !sc.logged {
		return nil
	}
	qctx, cancel := db.Bound(ctx)
	defer cancel()
	m := toCached(&e.Message, e.GuildID, sc.parent)
	if err := upsertMessage(qctx, s.db, m); err != nil {
		return fmt.Errorf("cache message: %w", err)
	}
	if sc.record && !s.unlogged(m.AuthorID, m.AuthorBot) {
		s.copies.enqueue(ctx, &m)
	}
	return nil
}

// unlogged reports whether edits and deletes by this author aren't logged: the bot's own
// messages, other bots' and webhooks'.
func (s *Module) unlogged(authorID snowflake.ID, bot bool) bool {
	return bot || authorID == s.self.ID()
}

// onEdit refreshes the cache, records a change of the text or a file taken off and posts it, in that
// order: the statement that refreshes the cache writes the record (ADR 0013 §6). If it fails, the edit
// is posted as an uncached one; the cache and the record change together or not at all, but after a timeout either
// may have happened (pgx returns at the deadline; Postgres may still finish the statement).
func (s *Module) onEdit(ctx context.Context, e *events.GuildMessageUpdate) error {
	sc := s.scope(e.ChannelID)
	if !sc.logged {
		return nil
	}
	cur := toCached(&e.Message, e.GuildID, sc.parent)
	authorLogged := !s.unlogged(cur.AuthorID, cur.AuthorBot)
	fresh := s.freshEdit(e.Message.EditedTimestamp)
	rec := s.record(sc)
	rec.on = rec.on && authorLogged
	qctx, cancel := db.Bound(ctx)
	defer cancel()
	old, ok, err := editMessage(qctx, s.db, cur, rec, fresh)
	if !authorLogged {
		return err
	}
	var oldPtr *CachedMessage
	var off []Attachment
	copies := ""
	if ok {
		off = takenOff(&old, &cur)
		if old.Content == cur.Content && len(off) == 0 {
			return err // embed unfurl, pin, ...: nobody changed the message
		}
		oldPtr = &old
		if len(off) > 0 && old.Copied && sc.record { // else no entry shows them
			copies = s.copies.page(e.MessageID)
		}
	} else if !fresh {
		return err
	}
	now, own := s.now(), s.ownEmoji(e.GuildID)
	s.postFiles(ctx, sc, e.MessageID, off, copies, func(files []Attachment, copies string) discord.Embed {
		if oldPtr == nil {
			return EditEmbed(nil, cur, e.Message.JumpURL(), copies, own, now)
		}
		o := *oldPtr
		o.Attachments = files
		return EditEmbed(&o, cur, e.Message.JumpURL(), copies, own, now)
	})
	return err
}

// ownEmoji reports which emoji are the server's.
func (s *Module) ownEmoji(guildID snowflake.ID) func(snowflake.ID) bool {
	return func(id snowflake.ID) bool {
		_, ok := s.caches.Emoji(guildID, id)
		return ok
	}
}

// freshEdit reports whether an uncached message's update is an edit made just now. Pins and
// link unfurls resend the message with its last edit time, which can be long past.
func (s *Module) freshEdit(edited *time.Time) bool {
	if edited == nil {
		return false
	}
	d := s.now().Sub(*edited)
	return d <= freshEdit && d >= -freshEdit
}

// onDelete removes the message from the cache, recording the delete in the same statement, and
// posts it with what the cache held.
func (s *Module) onDelete(ctx context.Context, e *events.GuildMessageDelete) error {
	sc := s.scope(e.ChannelID)
	at := deleted{guildID: e.GuildID, channelID: e.ChannelID, parentID: sc.parent}
	qctx, cancel := db.Bound(ctx)
	defer cancel()
	m, ok, err := deleteMessage(qctx, s.db, e.MessageID, at, s.record(sc))
	if !sc.logged || (ok && s.unlogged(m.AuthorID, m.AuthorBot)) {
		return err
	}
	copies := ""
	if m.Copied && sc.record { // else no entry shows them
		copies = s.copies.page(e.MessageID)
	}
	image := ""
	if s.uploads() {
		image = linkedImage(m.Content)
	}
	now, own := s.now(), s.ownEmoji(e.GuildID)
	s.postFiles(ctx, sc, e.MessageID, m.Attachments, copies, func(files []Attachment, copies string) discord.Embed {
		if !ok {
			return DeleteEmbed(nil, e.ChannelID, e.MessageID, copies, own, now)
		}
		d := m
		d.Attachments = files
		post := DeleteEmbed(&d, e.ChannelID, e.MessageID, copies, own, now)
		if image != "" {
			post = post.WithImage(image)
		}
		return post
	})
	return err
}

// onBulkDelete removes the messages from the cache, recording each in the same statement, and
// posts one log for all of them. The rows follow the author rule; the post lists every author.
func (s *Module) onBulkDelete(ctx context.Context, e *gwext.GuildMessageDeleteBulk) error {
	sc := s.scope(e.ChannelID)
	at := deleted{guildID: e.GuildID, channelID: e.ChannelID, parentID: sc.parent}
	qctx, cancel := db.Bound(ctx)
	defer cancel()
	cached, err := deleteMessages(qctx, s.db, e.MessageIDs, at, s.record(sc))
	if !sc.logged || sc.logCh == 0 {
		return err
	}
	mc := BulkDeleteMessage(e.ChannelID, e.MessageIDs, cached, s.now())
	s.posts.Enqueue(ctx, sc.logCh, logpost.Post{Embeds: mc.Embeds, Files: mc.Files})
	return err
}

// The member handlers record each join, leave and name change in member_events whether or not
// a log channel is set, and post it when one is.

func (s *Module) onJoin(ctx context.Context, e *events.GuildMemberJoin) error {
	s.post(ctx, s.settings.Current().LogMembers, JoinEmbed(e.Member.User, s.now()))
	qctx, cancel := db.Bound(ctx)
	defer cancel()
	return insertMemberEvent(qctx, s.db, joinedEvent(e.GuildID, e.Member, s.now()))
}

func (s *Module) onLeave(ctx context.Context, e *events.GuildMemberLeave) error {
	ev := leftEvent(e.GuildID, e.User, e.Member, s.now())
	s.left.put(e.User.ID, person{Names: ev.Names, Avatar: ev.Avatar}, s.now())
	if p, ok := s.pending.take(e.User.ID); ok {
		s.postAction(ctx, p, e.User.Username)
	}
	s.post(ctx, s.settings.Current().LogMembers, LeaveEmbed(e.User, e.Member, s.now()))
	qctx, cancel := db.Bound(ctx)
	defer cancel()
	return insertMemberEvent(qctx, s.db, ev)
}

func (s *Module) onMemberUpdate(ctx context.Context, e *events.GuildMemberUpdate) error {
	s.post(ctx, s.settings.Current().LogMemberUpdates, MemberUpdateEmbeds(e.OldMember, e.Member, s.now())...)
	if ev, ok := renamedEvent(e.GuildID, e.OldMember, e.Member, s.now()); ok {
		qctx, cancel := db.Bound(ctx)
		defer cancel()
		return insertMemberEvent(qctx, s.db, ev)
	}
	return nil
}

// onAudit records kicks, bans and unbans in member_events, the bot's own included and whether or
// not the mod log is set, then logs a moderation action from the audit log. The bot's own actions
// aren't logged: the module that took one posts its own alert or case. Nor is any while its case
// is what the mod log gets (core.NativeCases). The target's name comes from the
// member cache, or from the users who recently left when a ban or kick has already removed
// them from it. A ban or kick whose target is in neither is parked until the target's leave,
// which Discord may send after the entry, or for parkWait; then it names only the ID. It makes
// no REST call.
func (s *Module) onAudit(ctx context.Context, e *events.GuildAuditLogEntryCreate) error {
	a, ok := auditlog.Parse(e.AuditLogEntry)
	if !ok {
		return nil
	}
	var err error
	if ev, ok := auditEvent(e.GuildID, e.AuditLogEntry.ID, a, s.auditTarget(e.GuildID, a.TargetID)); ok {
		qctx, cancel := db.Bound(ctx)
		defer cancel()
		err = insertMemberEvent(qctx, s.db, ev)
	}
	logCh := s.shared.Current().Logs.Mod
	if logCh == 0 {
		return err
	}
	if self := s.self.ID(); s.native.Active() || (self != 0 && a.ModeratorID == self) {
		return err
	}
	p := parked{action: a, channel: logCh, at: s.now()}
	name := s.userName(e.GuildID, a.TargetID)
	if name == "" && (a.Kind == auditlog.KindBan || a.Kind == auditlog.KindKick) {
		out, ok := s.pending.park(p)
		s.postActions(ctx, out)
		if ok {
			return err
		}
	}
	s.postAction(ctx, p, name)
	return err
}

// auditTarget is who an audit entry's member_events row names, the one place those names come
// from: the member cache, else the users who recently left (a kick or ban has usually removed
// the target from the cache by then); zero when neither has them, as when the entry comes before
// the leave of a member the cache didn't hold. Readers of a person's newest names skip rows with
// no username (ADR 0013 §7).
func (s *Module) auditTarget(guildID, userID snowflake.ID) person {
	if m, ok := s.caches.Member(guildID, userID); ok {
		return person{Names: namesOf(m.User, m.Nick), Avatar: m.User.Avatar}
	}
	who, _ := s.left.person(userID, s.now())
	return who
}

// userName is a user's name from the member cache or the recently left, "" if neither has it.
func (s *Module) userName(guildID, userID snowflake.ID) string {
	if m, ok := s.caches.Member(guildID, userID); ok {
		return m.User.Username
	}
	name, _ := s.left.name(userID, s.now())
	return name
}

func (s *Module) postAction(ctx context.Context, p parked, name string) {
	s.post(ctx, p.channel, ModActionEmbed(p.action, name, p.at))
}

// postActions posts parked actions without a name.
func (s *Module) postActions(ctx context.Context, ps []parked) {
	for _, p := range ps {
		s.postAction(ctx, p, "")
	}
}

// settleLoop posts the parked actions whose wait is over, checking every fifth of the wait. At
// shutdown it stops parking and posts what is parked, without the cancellation, so nothing is
// lost; entries still being handled post at once.
func (s *Module) settleLoop(ctx context.Context) error {
	t := time.NewTicker(max(s.parkWait/5, 10*time.Millisecond))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.postActions(context.WithoutCancel(ctx), s.pending.close())
			return nil
		case <-t.C:
			s.settle(ctx)
		}
	}
}

// settle posts the parked actions whose wait is over, oldest first.
func (s *Module) settle(ctx context.Context) {
	s.postActions(ctx, s.pending.expired(s.now().Add(-s.parkWait)))
}

// purge deletes cached messages and message_log rows older than their TTLs, the attachment copies
// neither lists any more, and member_events rows older than theirs, in that order, each table in
// batches (ADR 0013 §6, §7, §16), then writes names_folded of the
// member_events rows recorded before migration 00023, in batches, so the search over people who
// left finds them. A failure is logged and the next run tries again; at shutdown (ctx ended) it is
// expected and not logged; the rows deleted before it are.
func (s *Module) purge(ctx context.Context) error {
	set, now := s.settings.Current(), s.now()
	n, err := s.batches(ctx, func(ctx context.Context) (int64, error) {
		return purgeMessagesBatch(ctx, s.db, now.Add(-set.CacheTTL), s.batch)
	})
	if n > 0 {
		s.log.InfoContext(ctx, "purged message cache", slog.Int64("rows", n))
	}
	if err != nil && ctx.Err() == nil {
		s.log.ErrorContext(ctx, "purge message cache", slog.Any("err", err))
	}
	if ctx.Err() == nil {
		n, err = s.purgeLog(ctx, now.Add(-set.LogTTL))
		if n > 0 {
			s.log.InfoContext(ctx, "purged message log", slog.Int64("rows", n))
		}
		if err != nil && ctx.Err() == nil {
			s.log.ErrorContext(ctx, "purge message log", slog.Any("err", err))
		}
	}
	if ctx.Err() == nil {
		s.copies.expire(ctx) // after the cache and the log, whose rows keep them
	}
	if ctx.Err() == nil {
		n, err = s.purgeMemberEvents(ctx, now.Add(-set.MemberEventsTTL))
		if n > 0 {
			s.log.InfoContext(ctx, "purged member events", slog.Int64("rows", n))
		}
		if err != nil && ctx.Err() == nil {
			s.log.ErrorContext(ctx, "purge member events", slog.Any("err", err))
		}
	}
	if ctx.Err() == nil {
		s.foldNames(ctx)
	}
	return nil
}

// foldNames writes names_folded of the member_events rows recorded before migration 00023, in
// batches until none are left (none at all once it has run), logging what it wrote and a
// failure, as purge does.
func (s *Module) foldNames(ctx context.Context) {
	n, err := s.batches(ctx, func(ctx context.Context) (int64, error) { return foldNamesBatch(ctx, s.db, s.batch) })
	if n > 0 {
		s.log.InfoContext(ctx, "folded member event names", slog.Int64("rows", n))
	}
	if err != nil && ctx.Err() == nil {
		s.log.ErrorContext(ctx, "fold member event names", slog.Any("err", err))
	}
}

// purgeMemberEvents deletes member_events rows below the cutoff's bound (memberEventsCutoff) and
// returns how many went. The bound is found once, so rows recorded while it runs are never
// candidates.
func (s *Module) purgeMemberEvents(ctx context.Context, cutoff time.Time) (int64, error) {
	below, err := memberEventsCutoff(ctx, s.db, cutoff)
	if err != nil {
		return 0, err
	}
	return s.batches(ctx, func(ctx context.Context) (int64, error) {
		return purgeMemberEventsBatch(ctx, s.db, below, s.batch)
	})
}

// purgeLog deletes message_log rows recorded before cutoff and returns how many went: the cutoff
// turned into an id once, then batches below it by primary key.
func (s *Module) purgeLog(ctx context.Context, cutoff time.Time) (int64, error) {
	below, err := messageLogCutoff(ctx, s.db, cutoff)
	if err != nil {
		return 0, err
	}
	return s.batches(ctx, func(ctx context.Context) (int64, error) {
		return purgeMessageLogBatch(ctx, s.db, below, s.batch)
	})
}

// batches runs batch, each call its own short statement, until one deletes fewer than s.batch
// rows, pausing between them, and returns the rows deleted. It stops early on a failure or when ctx
// ends.
func (s *Module) batches(ctx context.Context, batch func(context.Context) (int64, error)) (int64, error) {
	var total int64
	for {
		n, err := batch(ctx)
		total += n
		if err != nil || n < int64(s.batch) {
			return total, err
		}
		if err := s.pause(ctx); err != nil {
			return total, err
		}
	}
}

// pauseBetweenBatches waits purgePause, or until ctx ends.
func pauseBetweenBatches(ctx context.Context) error {
	t := time.NewTimer(purgePause)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("pause between purge batches: %w", ctx.Err())
	case <-t.C:
		return nil
	}
}
