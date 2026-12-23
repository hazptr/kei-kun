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
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
)

// Purges (ADR 0025 §5), which nothing can undo. Collecting fixes the messages' IDs, which the
// preview counts; deleting only ever gets those IDs, so a message that comes later is never touched.

const (
	// maxScan is how many messages one purge reads.
	maxScan = 1000
	// readPage is Discord's largest page of messages.
	readPage = 100
	// bulkLimit is the most messages of one bulk delete.
	bulkLimit = 100
	// bulkAge is how old a message Discord deletes in bulk may be; ageMargin is taken off it for the
	// time from collecting to the last chunk (previewAge, maxQueued, purgeTimeout). The search itself
	// may take a minute of it more: at worst Discord refuses a chunk, and the purge ends partial.
	bulkAge   = 14 * 24 * time.Hour
	ageMargin = 15 * time.Minute
	// pinPage is Discord's largest page of pins.
	pinPage = 50
	// askAbove is how many messages a command deletes without its preview.
	askAbove = 50
)

// What ended a search before its count or its After: keys of the catalog's kept selects.
const (
	keptAge  = "age"
	keptScan = "scan"
)

// purgeOptions are what a moderator gives a purge.
type purgeOptions struct {
	Count    *int         // how many matching messages, newest first; nil: all, which needs After
	Member   snowflake.ID // only theirs; 0: everyone's
	Only     string       // an Only constant; "": every kind
	Contains string       // only with this text, ignoring case; "": any
	// Before and After are a message's link or ID in the channel, itself kept: only older, only
	// newer ones. "": none.
	Before, After string
	// Until is the interaction, whose ID bounds the search: nothing sent after the command is
	// picked. 0: nothing sent after the search begins is.
	Until snowflake.ID
}

// purgeQuery is which messages a purge takes; a row's details keep it.
type purgeQuery struct {
	Count    int          `json:"count,omitempty"` // 0: all of them
	Member   snowflake.ID `json:"member,omitempty"`
	Only     string       `json:"only,omitempty"`
	Contains string       `json:"contains,omitempty"`
	Before   snowflake.ID `json:"before,omitempty"`
	After    snowflake.ID `json:"after,omitempty"`
	ToHere   snowflake.ID `json:"toHere,omitempty"` // Purge to here's message, the oldest one taken
	until    snowflake.ID
}

// purgePlan is a purge's picked messages: what its preview shows and all its Run deletes.
type purgePlan struct {
	channel snowflake.ID
	query   purgeQuery
	ids     []snowflake.ID // newest first, never empty
	scanned int
	kept    string
}

// oldest and newest are the times of the outermost messages.
func (p purgePlan) oldest() time.Time { return p.ids[len(p.ids)-1].Time() }
func (p purgePlan) newest() time.Time { return p.ids[0].Time() }

// preparePurge checks a purge in p and picks its messages, reading Discord: at most maxScan, newest
// first, to o.Count or o.After. It never picks a pinned message, a forum post's opening message, a
// system message Discord keeps, or one too old to delete in bulk. prepareDelete makes the plan an
// action.
func (m *Module) preparePurge(ctx context.Context, a Actor, p place, o purgeOptions) (purgePlan, core.Msg, error) {
	if r, err := m.purgeRefusal(a, p); err != nil || refused(r) {
		return purgePlan{}, r, err
	}
	q, r, err := m.purgeQueryOf(ctx, p, o)
	if err != nil || refused(r) {
		return purgePlan{}, r, err
	}
	return m.pick(ctx, p, q)
}

// preparePurgeToHere is preparePurge for message and every one after it.
func (m *Module) preparePurgeToHere(ctx context.Context, a Actor, p place, message, until snowflake.ID) (purgePlan, core.Msg, error) {
	if r, err := m.purgeRefusal(a, p); err != nil || refused(r) {
		return purgePlan{}, r, err
	}
	return m.pick(ctx, p, purgeQuery{ToHere: message, After: message - 1, until: until})
}

// prepareDelete checks once more that a may purge in p and makes plan an action. Its Run records it,
// deletes in the module's queue and answers with the result, or after a while that it is queued.
func (m *Module) prepareDelete(a Actor, p place, plan purgePlan) (Prepared, core.Msg, error) {
	if plan.channel != p.ch.ID() {
		return Prepared{}, core.Msg{}, fmt.Errorf("purge of %d used in %d", plan.channel, p.ch.ID())
	}
	if r, err := m.purgeRefusal(a, p); err != nil || refused(r) {
		return Prepared{}, r, err
	}
	return Prepared{run: func(ctx context.Context) (Outcome, core.Msg, error) { return m.runPurge(ctx, a, p, plan) }}, core.Msg{}, nil
}

// purgeRefusal is why a can't purge p: it holds no messages, is a log channel, or a or the bot lacks
// a permission there. By the cache alone.
func (m *Module) purgeRefusal(a Actor, p place) (core.Msg, error) {
	if r := m.purgeKindRefusal(p); refused(r) {
		return r, nil
	}
	return m.placeRefusal(a, p, purgePermission, botPurgePermission)
}

const (
	// purgePermission is what a purge takes in its channel.
	purgePermission = discord.PermissionManageMessages
	// botPurgePermission is what the bot needs there: without Read Message History, Discord answers
	// that there are no messages, and no pins.
	botPurgePermission = purgePermission | discord.PermissionReadMessageHistory
)

// purgeKindRefusal is why nobody can purge p: it holds no messages, or is a log channel or a thread
// of one.
func (m *Module) purgeKindRefusal(p place) core.Msg {
	switch p.ch.Type() {
	case discord.ChannelTypeGuildText, discord.ChannelTypeGuildNews, discord.ChannelTypeGuildVoice, discord.ChannelTypeGuildStageVoice,
		discord.ChannelTypeGuildNewsThread, discord.ChannelTypeGuildPublicThread, discord.ChannelTypeGuildPrivateThread:
	default:
		return msgNoMessagesHere()
	}
	if m.inLogs(p) {
		return msgNotLogChannel()
	}
	return core.Msg{}
}

// inLogs reports whether p is a log channel, or a thread of one.
func (m *Module) inLogs(p place) bool {
	logs := m.shared.Current().Logs
	return slices.ContainsFunc([]snowflake.ID{logs.Messages, logs.Members, logs.MemberUpdates, logs.Mod}, func(id snowflake.ID) bool {
		return id != 0 && (id == p.ch.ID() || id == p.perms.ID())
	})
}

// purgeQueryOf reads o. Its Before and After must be messages of p: a wrong ID would move the bound
// without the moderator seeing it.
func (m *Module) purgeQueryOf(ctx context.Context, p place, o purgeOptions) (purgeQuery, core.Msg, error) {
	q := purgeQuery{Member: o.Member, Only: o.Only, Contains: o.Contains, until: o.Until}
	switch {
	case o.Count == nil && o.After == "":
		return purgeQuery{}, msgPurgeCountNeeded(), nil
	case o.Count != nil && (*o.Count < 1 || *o.Count > MaxPurge):
		return purgeQuery{}, msgPurgeCount(MaxPurge), nil
	case !slices.Contains([]string{"", OnlyBots, OnlyLinks, OnlyAttachments}, o.Only):
		return purgeQuery{}, msgPurgeOnlyInvalid(), nil
	case o.Contains != "" && !validContains(o.Contains):
		return purgeQuery{}, msgPurgeContains(MaxContains), nil
	}
	if o.Count != nil {
		q.Count = *o.Count
	}
	for _, e := range []struct {
		name, text string
		to         *snowflake.ID
	}{{optBefore, o.Before, &q.Before}, {optAfter, o.After, &q.After}} {
		if e.text == "" {
			continue
		}
		id, r, err := m.edgeMessage(ctx, p, e.name, e.text)
		if err != nil || refused(r) {
			return purgeQuery{}, r, err
		}
		*e.to = id
	}
	return q, core.Msg{}, nil
}

// validContains reports whether a purge can look for s: text it shows and the database stores, of at
// most MaxContains characters.
func validContains(s string) bool {
	return strings.TrimSpace(s) != "" && utf8.ValidString(s) && !strings.ContainsRune(s, 0) && utf8.RuneCountInString(s) <= MaxContains
}

// messageLink is a message's link: server, channel, message.
var messageLink = regexp.MustCompile(`^https://(?:(?:canary|ptb)\.)?discord(?:app)?\.com/channels/([0-9]{1,20})/([0-9]{1,20})/([0-9]{1,20})/?$`)

// edgeMessage is the message text names, a link or an ID, which must be in p; name is its option.
func (m *Module) edgeMessage(ctx context.Context, p place, name, text string) (snowflake.ID, core.Msg, error) {
	text = strings.TrimSpace(text)
	if link := messageLink.FindStringSubmatch(text); link != nil {
		if link[1] != m.guild.String() || link[2] != p.ch.ID().String() {
			return 0, msgPurgeEdgeChannel(name), nil
		}
		text = link[3]
	}
	id, ok := messageID(text)
	if !ok {
		return 0, msgPurgeEdgeInvalid(name), nil
	}
	_, err := m.rest.GetMessage(p.ch.ID(), id, rest.WithCtx(ctx))
	if err == nil {
		return id, core.Msg{}, nil
	}
	if discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownMessage {
		return 0, msgPurgeEdgeMissing(name), nil
	}
	refusal, err := readRefusal(ctx, err)
	return 0, refusal, err
}

// messageID is text as a message's ID, one a query can hold.
func messageID(text string) (snowflake.ID, bool) {
	id, err := snowflake.Parse(text)
	return id, err == nil && id != 0 && id < 1<<63
}

// readRefusal is a failed read of a channel's messages: refused when Discord doesn't let the bot,
// else errDiscordUnavailable, or the caller's ctx having ended.
func readRefusal(ctx context.Context, err error) (core.Msg, error) {
	switch {
	case discorderr.MissingPermissions(err):
		return msgBotNoAccess(), nil
	case ctx.Err() != nil:
		return core.Msg{}, fmt.Errorf("read messages: %w", err)
	default:
		return core.Msg{}, fmt.Errorf("read messages: %w: %w", errDiscordUnavailable, err)
	}
}

// pick reads p's messages, newest first, and takes those q does.
func (m *Module) pick(ctx context.Context, p place, q purgeQuery) (purgePlan, core.Msg, error) {
	s := search{
		q: q, cutoff: m.now().Add(ageMargin - bulkAge), contains: strings.ToLower(q.Contains),
		plan: purgePlan{channel: p.ch.ID(), query: q},
	}
	from := q.until
	if q.Before != 0 && (from == 0 || q.Before < from) {
		from = q.Before
	}
	for s.plan.scanned < maxScan {
		page, err := m.rest.GetMessages(p.ch.ID(), 0, from, 0, readPage, rest.WithCtx(ctx))
		if err != nil {
			refusal, readErr := readRefusal(ctx, err)
			return purgePlan{}, refusal, readErr
		}
		for i := range page {
			if s.take(&page[i]) {
				return s.result()
			}
		}
		if len(page) < readPage {
			return s.result()
		}
		from = page[len(page)-1].ID
	}
	s.plan.kept = keptScan
	return s.result()
}

// search is pick's state.
type search struct {
	q        purgeQuery
	cutoff   time.Time
	contains string // q's, in lower case
	plan     purgePlan
}

// take looks at the next older message, and reports whether the search ends with it.
func (s *search) take(msg *discord.Message) (done bool) {
	switch {
	case msg.ID <= s.q.After:
		return true
	case msg.ID.Time().Before(s.cutoff):
		s.plan.kept = keptAge
		return true
	}
	s.plan.scanned++
	if !s.matches(msg) {
		return false
	}
	s.plan.ids = append(s.plan.ids, msg.ID)
	return len(s.plan.ids) == s.q.Count || len(s.plan.ids) > MaxPurge
}

// result is the finished search's plan, or why there is none.
func (s *search) result() (purgePlan, core.Msg, error) {
	switch n := len(s.plan.ids); {
	case n == 0:
		return purgePlan{}, msgPurgeNone(s.plan.kept, s.plan.scanned), nil
	case n > MaxPurge:
		return purgePlan{}, msgPurgeOver(MaxPurge), nil
	default:
		return s.plan, core.Msg{}, nil
	}
}

// matches reports whether the purge takes msg.
func (s *search) matches(msg *discord.Message) bool {
	// A forum post's opening message has the post's ID.
	if msg.Pinned || msg.ID == s.plan.channel || !msg.Type.Deleteable() {
		return false
	}
	if s.q.Member != 0 && msg.Author.ID != s.q.Member {
		return false
	}
	return s.ofKind(msg) && (s.contains == "" || anyText(msg, func(text string) bool {
		return strings.Contains(strings.ToLower(text), s.contains)
	}))
}

// ofKind reports whether msg is of the query's kind.
func (s *search) ofKind(msg *discord.Message) bool {
	switch s.q.Only {
	case "":
		return true
	case OnlyBots:
		return msg.Author.Bot || msg.WebhookID != nil
	case OnlyLinks:
		return anyText(msg, hasLink)
	case OnlyAttachments:
		return len(msg.Attachments) > 0 || slices.ContainsFunc(msg.MessageSnapshots, func(f discord.MessageSnapshot) bool {
			return len(f.Message.Attachments) > 0
		})
	default: // refused before the search
		return false
	}
}

// anyText reports whether msg's text, or that of a message it forwards, passes.
func anyText(msg *discord.Message, pass func(string) bool) bool {
	return pass(msg.Content) || slices.ContainsFunc(msg.MessageSnapshots, func(f discord.MessageSnapshot) bool {
		return pass(f.Message.Content)
	})
}

// hasLink reports whether text has a link.
func hasLink(text string) bool {
	text = strings.ToLower(text)
	for _, start := range []string{"http://", "https://", "discord.gg/"} {
		if strings.Contains(text, start) {
			return true
		}
	}
	return false
}

// runPurge records plan's purge and hands it to the queue, then waits answerWait for its result: with
// none by then it goes on, and the answer is that it is queued.
func (m *Module) runPurge(ctx context.Context, a Actor, p place, plan purgePlan) (Outcome, core.Msg, error) {
	row, err := m.begin(ctx, a, p, ActionPurge, actionDetails{Purge: &purgeRecord{
		Asked: len(plan.ids), Scanned: plan.scanned, Kept: plan.kept, Filters: plan.query,
		Oldest: plan.ids[len(plan.ids)-1], Newest: plan.ids[0],
	}})
	if err != nil {
		return Outcome{}, core.Msg{}, err
	}
	result, dropped := make(chan channelAction, 1), make(chan struct{})
	queued := m.now()
	m.queue.Enqueue(ctx, actionq.Item{
		Key: row.channel, Name: ActionPurge, Size: int64(len(plan.ids))*8 + 1<<10,
		Run: func(ctx context.Context) error {
			result <- m.purge(ctx, a, p, row, plan.ids, m.now().Sub(queued))
			return nil // recorded and logged with its row
		},
		Drop: func() int { close(dropped); return 1 },
	})
	select {
	case <-dropped: // refused by a full queue, or one shut down; dropped later, its row stays running
		row.state, row.details.Cause = StateFailed, string(causeBusy)
		bctx, cancel := bookkeeping(ctx)
		defer cancel()
		_ = m.finish(bctx, row, a.Username)
		return Outcome{}, msgBusy(), nil
	default:
	}
	wait := time.NewTimer(m.answerWait(a))
	defer wait.Stop()
	select {
	case row = <-result:
	case <-wait.C:
	case <-ctx.Done():
	}
	return purgeOutcome(row), core.Msg{}, nil
}

// purge deletes ids, newest first, but those pinned by now, records what came of it and returns row
// as it is then. One that waited longer than maxQueued, that a or the bot may no longer do, or whose
// pins can't be read does nothing.
func (m *Module) purge(ctx context.Context, a Actor, p place, row channelAction, ids []snowflake.ID, waited time.Duration) channelAction {
	record := *row.details.Purge
	row.details.Purge, row.state = &record, StateDone
	ids, err := m.recheck(ctx, a, p, ids, waited)
	if err == nil {
		err = m.deleteChunks(ctx, a, row.channel, ids, &record.Deleted)
	}
	if err != nil {
		m.log.WarnContext(ctx, "purge stopped", slog.Int64("id", row.id), slog.Any("err", err))
		row.state, row.details.Cause, row.details.Unclear = purgeEnd(err, record.Deleted)
	}
	bctx, cancel := m.queue.Bookkeeping(ctx)
	defer cancel()
	return m.finish(bctx, row, a.Username)
}

// notStartedError is why a queued purge deleted nothing when its turn came.
type notStartedError struct {
	cause failCause
	err   error // nil when cause says it all
}

func (e *notStartedError) Error() string {
	if e.err == nil {
		return string(e.cause)
	}
	return string(e.cause) + ": " + e.err.Error()
}

func (e *notStartedError) Unwrap() error { return e.err }

// recheck is what a queued purge of ids still deletes when its turn comes: the preview and the queue
// may have taken minutes, so the wait, the permissions and the pins are looked at again. Its error is
// a *notStartedError: nothing may be deleted.
func (m *Module) recheck(ctx context.Context, a Actor, p place, ids []snowflake.ID, waited time.Duration) ([]snowflake.ID, error) {
	if waited > maxQueued {
		return nil, &notStartedError{cause: causeBusy}
	}
	if err := m.stillAllowed(a.Member.UserID, p); err != nil {
		return nil, err
	}
	pins, err := m.pins(ctx, p.ch.ID())
	switch {
	case err == nil:
		return slices.DeleteFunc(slices.Clone(ids), func(id snowflake.ID) bool { return pins[id] }), nil
	case ctx.Err() != nil:
		return nil, &notStartedError{cause: causeStopped, err: err}
	}
	cause := channelCause(err)
	if cause == causeOther {
		cause = causePins
	}
	return nil, &notStartedError{cause: cause, err: err}
}

// stillAllowed is purgeRefusal for user and the bot as the cache has them now, p's channel and its
// overwrites too; its error is a *notStartedError. An archived thread, which the cache doesn't hold,
// stays as p has it.
func (m *Module) stillAllowed(user snowflake.ID, p place) error {
	ch, ok := p.ch, true
	if !core.IsThread(ch.Type()) {
		ch, ok = m.channel(ch.ID())
	}
	if !ok {
		return &notStartedError{cause: causeUnknownChannel}
	}
	p, err := m.placeOf(ch, p.inside)
	if err != nil {
		return &notStartedError{cause: causeUnknownChannel, err: err}
	}
	if m.inLogs(p) {
		return &notStartedError{cause: causeLogChannel}
	}
	mem, ok := m.caches.Member(m.guild, user)
	if !ok {
		return &notStartedError{cause: causePermissions, err: fmt.Errorf("moderator %d not cached", user)}
	}
	who, err := core.MemberFromCache(m.caches, m.guild, user, &mem)
	if err != nil {
		return &notStartedError{cause: causeOther, err: err}
	}
	if missing := m.actorLacks(who, p, purgePermission); missing != 0 {
		return &notStartedError{cause: causePermissions, err: fmt.Errorf("moderator lacks %s", permissionList(missing))}
	}
	missing, err := m.botLacks(p, botPurgePermission)
	if err != nil {
		return &notStartedError{cause: causeOther, err: err}
	}
	if missing != 0 {
		return &notStartedError{cause: causePermissions, err: fmt.Errorf("bot lacks %s", permissionList(missing))}
	}
	return nil
}

// pins are the IDs of channel's pinned messages, all of them or an error.
func (m *Module) pins(ctx context.Context, channel snowflake.ID) (map[snowflake.ID]bool, error) {
	out := map[snowflake.ID]bool{}
	var before time.Time
	for {
		page, err := m.rest.GetChannelPins(channel, before, pinPage, rest.WithCtx(ctx))
		if err != nil {
			return nil, fmt.Errorf("read pins: %w", err)
		}
		for i := range page.Items {
			out[page.Items[i].Message.ID] = true
		}
		if !page.HasMore {
			return out, nil
		}
		if len(page.Items) == 0 {
			return nil, errors.New("read pins: an empty page with more to come")
		}
		// disgo sends whole seconds: rounded up, so that the other pins of the last one's second come
		// again rather than never.
		next := page.Items[len(page.Items)-1].PinnedAt.Truncate(time.Second).Add(time.Second)
		if !before.IsZero() && !next.Before(before) {
			return nil, errors.New("read pins: the pages don't go on")
		}
		before = next
	}
}

// stoppedError is a purge out of time, or shut down, between two chunks: nothing is in doubt.
type stoppedError struct{ cause error }

func (e *stoppedError) Error() string { return "stopped between chunks: " + e.cause.Error() }
func (e *stoppedError) Unwrap() error { return e.cause }

// purgeEnd is how err ended a purge that had deleted that many.
func purgeEnd(err error, deleted int) (state, cause string, unclear bool) {
	state = StatePartial
	if deleted == 0 {
		state = StateFailed
	}
	if notStarted := (*notStartedError)(nil); errors.As(err, &notStarted) {
		return StateFailed, string(notStarted.cause), false
	}
	if stopped := (*stoppedError)(nil); errors.As(err, &stopped) {
		return state, string(causeStopped), false
	}
	if !discorderr.Classify(err).Definite() {
		return StatePartial, "", true // the chunk may have gone too
	}
	return state, string(channelCause(err)), false
}

// deleteChunks deletes ids a chunk at a time, adding each to deleted once Discord confirmed it, and
// stops at the first failure.
func (m *Module) deleteChunks(ctx context.Context, a Actor, channel snowflake.ID, ids []snowflake.ID, deleted *int) error {
	reason := m.auditReason(a)
	for _, chunk := range chunks(ids) {
		if ctx.Err() != nil {
			return &stoppedError{cause: context.Cause(ctx)}
		}
		var err error
		if len(chunk) == 1 {
			err = m.rest.DeleteMessage(channel, chunk[0], rest.WithCtx(ctx), reason)
			if discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownMessage {
				err = nil // gone already, as a bulk delete takes it
			}
		} else {
			err = m.rest.BulkDeleteMessages(channel, chunk, rest.WithCtx(ctx), reason)
		}
		if err != nil {
			return err //nolint:wrapcheck // one call's error, for purgeEnd to classify
		}
		*deleted += len(chunk)
	}
	return nil
}

// chunks cuts ids into bulk deletes, none of one message unless it is the only one: the last two are
// evened out.
func chunks(ids []snowflake.ID) [][]snowflake.ID {
	var out [][]snowflake.ID
	for len(ids) > 0 {
		n := min(len(ids), bulkLimit)
		if left := len(ids) - bulkLimit; left > 0 && left < bulkLimit {
			n = (len(ids) + 1) / 2
		}
		out = append(out, ids[:n])
		ids = ids[n:]
	}
	return out
}

// purgeOutcome is row as an Outcome: the action was taken on, and its row says how it went.
func purgeOutcome(row channelAction) Outcome {
	d := row.details.Purge
	out := Outcome{Asked: ActionPurge, Action: ActionPurge, Done: true, Row: row}
	out.Audit = msgAuditPurge(channelText(row.channel), d.Deleted, d.Asked)
	switch {
	case row.state == StateRunning:
		out.Msg, out.Audit = msgQueued(), msgAuditPurgeRunning(channelText(row.channel), d.Asked)
	case row.details.Unclear:
		out.Msg = msgPurgeUnconfirmed(d.Deleted, d.Asked)
	case row.details.Cause == string(causeBusy):
		out.Msg = msgBusy()
	case row.state == StateFailed:
		out.Msg = msgChannelFailed(ActionPurge, row.details.Cause)
	case row.state == StatePartial || d.Deleted < d.Asked: // done, but for messages pinned since
		out.Msg = msgPurgePartial(d.Deleted, d.Asked, row.details.Cause)
	default:
		out.Msg = msgPurgeDone(d.Deleted, d.Kept, d.Scanned)
	}
	return out
}
