package antispam

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/gwext"
	"github.com/hazptr/kei-kun/internal/i18n"
)

// The honeypot notice (ADR 0021): a message the bot keeps in the honeypot channel saying what the
// channel is. A job compares the wanted state with the one the last notice item settled on and
// queues an item on the action queue when they differ; the item, one at a time, is the only
// writer of the message and its row.

const (
	// noticeMaxLen bounds honeypot_notice_text: Discord's message content limit.
	noticeMaxLen = 2000
	// noticeTick is how often the job compares the wanted state with the settled one.
	noticeTick = 5 * time.Second
	// noticeRetryTransient and noticeRetryFailed are the notice's own backoff: after a
	// transient failure, then after a definite one (a 4xx), the next item waits at least this
	// long unless the wanted state changes or the message is unverified.
	noticeRetryTransient = time.Minute
	noticeRetryFailed    = 10 * time.Minute
	// noticeScan is how many of the channel's newest messages adoption reads: one page.
	noticeScan = 100
)

// noticeStore keeps the notice's row (dbNotices).
type noticeStore interface {
	notice(ctx context.Context, guildID snowflake.ID) (noticeRow, bool, error)
	saveNotice(ctx context.Context, guildID snowflake.ID, r noticeRow) error
	deleteNotice(ctx context.Context, guildID, messageID snowflake.ID) error
}

// serverLocale renders text everyone reads (i18n.Locales).
type serverLocale interface {
	ForServer() *i18n.Printer
}

// noticeWant is the wanted state: what the notice's message follows. Two equal values need
// the same item, so the job compares them and queues one only when it changed.
type noticeWant struct {
	enabled bool         // honeypot_notice on and a honeypot channel set
	channel snowflake.ID // the honeypot channel
	found   bool         // the channel is in the cache
	forum   bool         // the channel is a forum: unsupported
	log     bool         // the channel is one of shared's log channels
	// The text's inputs: honeypot_notice_text, the action and the server locale.
	override string
	action   Action
	locale   string
}

// noticeStatus is what the last notice item settled on, or why none has.
type noticeStatus string

const (
	noticeOff             noticeStatus = "off"
	noticePending         noticeStatus = "pending"
	noticePosted          noticeStatus = "posted"
	noticeRetrying        noticeStatus = "retrying"
	noticeFailed          noticeStatus = "failed"
	noticeChannelNotFound noticeStatus = "channel_not_found"
	noticeLogChannel      noticeStatus = "log_channel"
	noticeUnsupported     noticeStatus = "unsupported"
	noticeWould           noticeStatus = "would" // Shadow: would, or nothing when up to date
)

// The would-dos of a Shadow item.
const (
	wouldPost   = "post"
	wouldEdit   = "edit"
	wouldDelete = "delete"
)

// noticeOutcome is the notice's status as health shows it.
type noticeOutcome struct {
	status  noticeStatus
	would   string       // noticeWould: wouldPost, wouldEdit, wouldDelete or "" (up to date)
	link    string       // noticePosted: the message's link
	reason  string       // noticeFailed and noticeRetrying: Discord's message, or the missing permissions
	retryAt time.Time    // noticeRetrying: the next try
	channel snowflake.ID // the channel the would-do is about
}

// noticeState is the notice's applied state and the job's bookkeeping. mu guards it; it is
// never held across I/O.
type noticeState struct {
	wake chan struct{} // 1-buffered: unverify wakes the job

	mu  sync.Mutex
	row noticeRow // the row in memory, once loaded
	has bool      // a row exists
	// loaded: row and has were read from the store (or set since); unsynced: the store differs
	// from them (a failed write), stale the message ID of a row deleted in memory only.
	loaded, unsynced bool
	stale            snowflake.ID
	// verified: the row's message was read or written since the last unverify, and its text is
	// text.
	verified bool
	text     string
	// settled: the last item finished on settledWant; gen counts unverifies, so an item that
	// ran across one settles nothing.
	settled     bool
	settledWant noticeWant
	gen         uint64
	tried       noticeWant // the wanted state the last item ran for
	retryAt     time.Time  // with settled false: no item before then unless the wanted state changes
	queued      bool       // an item is queued or running
	out         noticeOutcome
	old         string // the link of an old notice that couldn't be deleted; until a restart
}

func newNoticeState() *noticeState {
	return &noticeState{wake: make(chan struct{}, 1), out: noticeOutcome{status: noticePending}}
}

// noticeRoutes is the notice item's Item.Routes (ADR 0021 §3): its own route, so its failures
// and successes never move the deletes' messages route.
//
//nolint:gochecknoglobals // shared by every item, never written
var noticeRoutes = []actionq.Route{routeNotice}

// noticeJob is the job comparing the wanted state every noticeTick and on a wake.
func (s *Module) noticeJob() core.Job {
	return core.Job{Name: "notice", Run: func(ctx context.Context) error {
		t := time.NewTicker(noticeTick)
		defer t.Stop()
		for {
			s.noticeCheck(ctx)
			select {
			case <-ctx.Done():
				return nil
			case <-s.notice.wake:
			case <-t.C:
			}
		}
	}}
}

// noticeWanted is the wanted state from the settings now; ok is false while the guild isn't
// in the cache, when no channel can be judged.
func (s *Module) noticeWanted() (noticeWant, bool) {
	cfg, shared := s.settings.Current(), s.shared.Current()
	if !cfg.HoneypotNotice || cfg.HoneypotChannel == 0 {
		return noticeWant{}, true
	}
	if _, ok := s.caches.Guild(s.guildID); !ok {
		return noticeWant{}, false
	}
	w := noticeWant{
		enabled: true, channel: cfg.HoneypotChannel,
		override: cfg.HoneypotNoticeText, action: cfg.HoneypotAction, locale: shared.Locale,
	}
	if ch, ok := s.caches.Channel(cfg.HoneypotChannel); ok {
		w.found, w.forum = true, ch.Type() == discord.ChannelTypeGuildForum
	}
	logs := shared.Logs
	for _, id := range []snowflake.ID{logs.Messages, logs.Members, logs.MemberUpdates, logs.Mod} {
		if id == w.channel {
			w.log = true
		}
	}
	return w, true
}

// noticeText is the text in use for w: the override as written, else the catalog's for the
// action in the server locale.
func (s *Module) noticeText(w noticeWant) string {
	if w.override != "" {
		return w.override
	}
	return s.locales.ForServer().Text(msgHoneypotNotice(string(w.action)))
}

// noticeCheck queues a notice item when one is due: the wanted state differs from the one
// settled, or nothing is settled, no item is queued, and the retry time has come (a change of
// the wanted state goes at once). It waits while the bot's ID or the guild is unknown.
func (s *Module) noticeCheck(ctx context.Context) {
	if s.self.ID() == 0 {
		return
	}
	want, ok := s.noticeWanted()
	if !ok {
		return
	}
	n := s.notice
	n.mu.Lock()
	due := !n.queued && (!n.settled || n.settledWant != want) &&
		(want != n.tried || n.retryAt.IsZero() || !s.now().Before(n.retryAt))
	if due {
		n.queued, n.tried = true, want
	}
	n.mu.Unlock()
	if !due {
		return
	}
	s.queue.Enqueue(ctx, actionq.Item{
		Key: s.guildID, Name: "notice", Low: true, Routes: noticeRoutes, Size: actionOverhead,
		Drop: func() int {
			s.noticeIdle()
			return 0 // no member's action: not counted; the job queues it again
		},
		Run: func(ctx context.Context) error {
			defer s.noticeIdle() // also on a panic
			return s.reconcileNotice(ctx)
		},
	})
}

// noticeIdle marks no notice item queued.
func (s *Module) noticeIdle() {
	s.notice.mu.Lock()
	s.notice.queued = false
	s.notice.mu.Unlock()
}

// unverifyNotice clears the settled marker and the message's verification, so the next item
// reads the message again, and wakes the job. It makes no call.
func (s *Module) unverifyNotice() {
	n := s.notice
	n.mu.Lock()
	n.settled, n.verified, n.retryAt = false, false, time.Time{}
	n.gen++
	n.mu.Unlock()
	select {
	case n.wake <- struct{}{}:
	default:
	}
}

// noticeMessage is the applied message's ID; 0 for none.
func (s *Module) noticeMessage() snowflake.ID {
	s.notice.mu.Lock()
	defer s.notice.mu.Unlock()
	if !s.notice.has {
		return 0
	}
	return s.notice.row.MessageID
}

// Listen implements core.Listener: deletes naming the notice, and a new session, unverify it.
func (s *Module) Listen(subs *core.Subscriptions) {
	core.On(subs, func(e *events.GuildMessageDelete) snowflake.ID { return e.ChannelID }, s.onNoticeDelete)
	core.On(subs, func(e *gwext.GuildMessageDeleteBulk) snowflake.ID { return e.ChannelID }, s.onNoticeBulkDelete)
	core.On(subs, func(e *events.GuildReady) snowflake.ID { return e.GuildID }, s.onNoticeReady)
}

// onNoticeDelete unverifies the notice when its message was deleted: one ID compare. While an
// item is queued or running, any delete in the honeypot channel unverifies it too: the message
// it just posted or found may not be recorded yet.
func (s *Module) onNoticeDelete(_ context.Context, e *events.GuildMessageDelete) error {
	if id := s.noticeMessage(); id != 0 && e.MessageID == id || s.noticeBusyIn(e.ChannelID) {
		s.unverifyNotice()
	}
	return nil
}

// noticeBusyIn reports whether a notice item is queued or running and channelID is the honeypot
// channel.
func (s *Module) noticeBusyIn(channelID snowflake.ID) bool {
	s.notice.mu.Lock()
	queued := s.notice.queued
	s.notice.mu.Unlock()
	return queued && channelID == s.settings.Current().HoneypotChannel
}

// onNoticeBulkDelete unverifies the notice when a bulk delete names its message.
func (s *Module) onNoticeBulkDelete(_ context.Context, e *gwext.GuildMessageDeleteBulk) error {
	if s.noticeBusyIn(e.ChannelID) {
		s.unverifyNotice()
		return nil
	}
	id := s.noticeMessage()
	if id == 0 {
		return nil
	}
	for _, m := range e.MessageIDs {
		if m == id {
			s.unverifyNotice()
			return nil
		}
	}
	return nil
}

// onNoticeReady unverifies the notice: a new session may have missed its delete.
func (s *Module) onNoticeReady(context.Context, *events.GuildReady) error {
	s.unverifyNotice()
	return nil
}

var _ core.DropObserver = (*Module)(nil)

// EventsDropped implements core.DropObserver: a dropped delete or ready may have meant the
// notice, so it is unverified. No call.
func (s *Module) EventsDropped(_ context.Context, d core.EventDrops) {
	for _, name := range []string{"GuildMessageDelete", "GuildMessageDeleteBulk", "GuildReady"} {
		if d.Events[name] > 0 {
			s.unverifyNotice()
			return
		}
	}
}

// noticeErr is a failed notice item: a definite refusal or not, as the retry needs it.
type noticeErr struct {
	err      error
	definite bool
	reason   string
}

func (e *noticeErr) Error() string { return e.err.Error() }
func (e *noticeErr) Unwrap() error { return e.err }

// reconcileNotice is the notice item: it reads the settings now and brings the message and its
// row to them (ADR 0021 §3), then records what it settled on, or the failure and when to retry.
// A failure is the notice's to show (health, a warning, its own retry), not the queue's: the item
// returns nil, so "Failed actions" stays about members' actions.
func (s *Module) reconcileNotice(ctx context.Context) error {
	want, ok := s.noticeWanted()
	if !ok {
		return nil // the guild left the cache meanwhile: the job waits for it
	}
	s.notice.mu.Lock()
	gen := s.notice.gen
	s.notice.mu.Unlock()
	r := &noticeRun{s: s, want: want, text: s.noticeText(want), gen: gen}
	out, err := r.run(ctx)
	s.settleNotice(ctx, want, gen, out, err)
	if err != nil {
		s.log.WarnContext(ctx, "honeypot notice failed", slog.Uint64("channel", uint64(want.channel)), slog.Any("err", err))
	}
	return nil
}

// settleNotice records an item's end: on success the wanted state it settled on (unless an
// unverify came meanwhile), on failure the status and the next try.
func (s *Module) settleNotice(ctx context.Context, want noticeWant, gen uint64, out noticeOutcome, err error) {
	n := s.notice
	n.mu.Lock()
	defer n.mu.Unlock()
	now := s.now()
	var ne *noticeErr
	if errors.As(err, &ne) {
		n.settled = false
		if ne.definite {
			n.retryAt = now.Add(noticeRetryFailed)
			n.out = noticeOutcome{status: noticeFailed, reason: ne.reason}
		} else {
			n.retryAt = now.Add(noticeRetryTransient)
			n.out = noticeOutcome{status: noticeRetrying, reason: ne.reason, retryAt: n.retryAt}
		}
		return
	}
	if err != nil { // the store: transient
		n.settled, n.retryAt = false, now.Add(noticeRetryTransient)
		n.out = noticeOutcome{status: noticeRetrying, retryAt: n.retryAt}
		return
	}
	if s.shadow && out.status == noticeWould && out != n.out {
		attrs := []slog.Attr{slog.Uint64("channel", uint64(out.channel))}
		switch out.would {
		case wouldPost:
			s.log.LogAttrs(ctx, slog.LevelInfo, "honeypot notice: would post", attrs...)
		case wouldEdit:
			s.log.LogAttrs(ctx, slog.LevelInfo, "honeypot notice: would edit", attrs...)
		case wouldDelete:
			s.log.LogAttrs(ctx, slog.LevelInfo, "honeypot notice: would delete", attrs...)
		}
	}
	n.out, n.retryAt = out, time.Time{}
	if n.gen == gen {
		n.settled, n.settledWant = true, want
	}
}

// noticeRun is one notice item's work.
type noticeRun struct {
	s    *Module
	want noticeWant
	text string
	gen  uint64 // the unverify count when the item started
}

// run does the item's steps and returns what it settled on.
func (r *noticeRun) run(ctx context.Context) (noticeOutcome, error) {
	row, has, err := r.s.loadNotice(ctx)
	if err != nil {
		return noticeOutcome{}, err
	}
	has, keptOther, err := r.oldRow(ctx, row, has)
	if err != nil {
		return noticeOutcome{}, err
	}
	if out, done, err := r.unposted(ctx, row, has, keptOther); done || err != nil {
		return out, err
	}
	if has {
		out, found, err := r.current(ctx, row)
		if err != nil || found {
			return out, err
		}
		if r.s.shadow {
			return r.would(wouldPost, r.want.channel), nil // the row stays: Shadow writes one only by adopting
		}
	}
	return r.adoptOrPost(ctx)
}

// oldRow deals with a row of another channel, or one no longer wanted: outside Shadow its
// message is deleted (deleteOld) and the row goes; Shadow keeps it (kept) for going On.
func (r *noticeRun) oldRow(ctx context.Context, row noticeRow, has bool) (stillHas, kept bool, err error) {
	if !has || r.want.enabled && row.ChannelID == r.want.channel {
		return has, false, nil
	}
	if r.s.shadow {
		return true, true, nil
	}
	if err := r.deleteOld(ctx, row); err != nil {
		return true, false, err
	}
	return false, false, nil
}

// unposted is the outcome when no notice is kept in the wanted channel: the notice off, the
// channel missing, a log channel or a forum, or in Shadow a row kept for another channel. done
// is false when the item goes on to the message.
func (r *noticeRun) unposted(ctx context.Context, row noticeRow, has, keptOther bool) (out noticeOutcome, done bool, err error) {
	switch {
	case !r.want.enabled && keptOther:
		return r.would(wouldDelete, row.ChannelID), true, nil
	case !r.want.enabled:
		return noticeOutcome{status: noticeOff}, true, nil
	case !r.want.found:
		out, err = r.notFound(ctx, row, has && !keptOther)
		return out, true, err
	case r.want.log:
		return noticeOutcome{status: noticeLogChannel}, true, nil
	case r.want.forum:
		return noticeOutcome{status: noticeUnsupported}, true, nil
	case keptOther:
		// The table holds one row per server: Shadow keeps the other channel's for going On
		// and so can't adopt; the scan is skipped.
		return r.would(wouldPost, r.want.channel), true, nil
	}
	return noticeOutcome{}, false, nil
}

// would is a Shadow outcome: what the item would do in channel.
func (r *noticeRun) would(what string, channel snowflake.ID) noticeOutcome {
	return noticeOutcome{status: noticeWould, would: what, channel: channel}
}

// posted is the outcome for the message m in the wanted channel: posted, or in Shadow up to
// date.
func (r *noticeRun) posted(m snowflake.ID) noticeOutcome {
	if r.s.shadow {
		return r.would("", r.want.channel)
	}
	return noticeOutcome{status: noticePosted, link: messageLink(r.s.guildID, r.want.channel, m)}
}

// call is ctx bounded for one of the item's calls (noticeCallTimeout).
func call(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, noticeCallTimeout)
}

// failure classifies a failed call: a definite refusal (a 4xx but 429), its reason the missing
// permissions named from the caches for a 50001 or 50013 when they can be, else Discord's
// message; otherwise transient.
func (r *noticeRun) failure(what string, err error) error {
	f := discorderr.Classify(err)
	reason := err.Error()
	var re *rest.Error
	if errors.As(err, &re) && re != nil && re.Message != "" {
		reason = re.Message
	}
	if f.Kind != discorderr.Refused {
		return &noticeErr{err: fmt.Errorf("%s: %w", what, err), reason: reason}
	}
	if discorderr.MissingPermissions(err) {
		if missing := r.s.missingIn(r.want.channel); missing != "" {
			reason = "missing " + missing
		}
	}
	return &noticeErr{err: fmt.Errorf("%s: %w", what, err), definite: true, reason: reason}
}

// deleteOld deletes the row's message, the notice of another channel or one no longer wanted:
// Unknown Message or Unknown Channel counts as deleted; another refusal is warned about, shown
// as the old notice until a restart and given up; a transient failure fails the item. The row
// goes in every case but the last.
func (r *noticeRun) deleteOld(ctx context.Context, row noticeRow) error {
	s := r.s
	cctx, cancel := call(ctx)
	err := s.rest.DeleteMessage(row.ChannelID, row.MessageID, rest.WithCtx(cctx))
	cancel()
	actionq.Observe(cctx, routeNotice, err)
	code := discorderr.Classify(err).Code
	switch {
	case err == nil:
		s.log.InfoContext(ctx, "honeypot notice: old message deleted", slog.Uint64("channel", uint64(row.ChannelID)),
			slog.Uint64("message", uint64(row.MessageID)))
	case code == rest.JSONErrorCodeUnknownMessage || code == rest.JSONErrorCodeUnknownChannel:
	case discorderr.Classify(err).Kind == discorderr.Refused:
		s.log.WarnContext(ctx, "honeypot notice: old message not deleted", slog.Uint64("channel", uint64(row.ChannelID)),
			slog.Uint64("message", uint64(row.MessageID)), slog.Any("err", err))
		s.notice.mu.Lock()
		s.notice.old = messageLink(s.guildID, row.ChannelID, row.MessageID)
		s.notice.mu.Unlock()
	default:
		return r.failure("delete old notice", err)
	}
	return s.clearNoticeRow(ctx)
}

// notFound is the wanted channel missing from the cache while the guild is in it: the row's
// message is read (Unknown Channel or Unknown Message deletes the row, outside Shadow) and the
// notice settles channel_not_found.
func (r *noticeRun) notFound(ctx context.Context, row noticeRow, has bool) (noticeOutcome, error) {
	s := r.s
	if has {
		cctx, cancel := call(ctx)
		_, err := s.rest.GetMessage(row.ChannelID, row.MessageID, rest.WithCtx(cctx))
		cancel()
		actionq.Observe(cctx, routeNotice, err)
		f := discorderr.Classify(err)
		switch {
		case f.Code == rest.JSONErrorCodeUnknownChannel || f.Code == rest.JSONErrorCodeUnknownMessage:
			if !s.shadow {
				if cerr := s.clearNoticeRow(ctx); cerr != nil {
					return noticeOutcome{}, cerr
				}
			}
		case err != nil && f.Kind != discorderr.Refused:
			return noticeOutcome{}, r.failure("read notice", err)
		}
	}
	return noticeOutcome{status: noticeChannelNotFound}, nil
}

// current brings the row's message in the wanted channel up to date: read unless verified
// since the last unverify, edited when it differs. found is false when it is gone (Unknown
// Message on the read or the edit): outside Shadow its row is deleted.
func (r *noticeRun) current(ctx context.Context, row noticeRow) (out noticeOutcome, found bool, err error) {
	s := r.s
	s.notice.mu.Lock()
	verified, text := s.notice.verified, s.notice.text
	s.notice.mu.Unlock()
	if verified {
		if text == r.text {
			return r.posted(row.MessageID), true, nil
		}
		return r.edit(ctx, row)
	}
	cctx, cancel := call(ctx)
	m, err := s.rest.GetMessage(row.ChannelID, row.MessageID, rest.WithCtx(cctx))
	cancel()
	actionq.Observe(cctx, routeNotice, err)
	switch {
	case discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownMessage:
		return r.gone(ctx)
	case err != nil:
		return noticeOutcome{}, false, r.failure("read notice", err)
	}
	return r.compare(ctx, row, m)
}

// gone is the row's message found deleted: outside Shadow its row is deleted.
func (r *noticeRun) gone(ctx context.Context) (noticeOutcome, bool, error) {
	if r.s.shadow {
		return noticeOutcome{}, false, nil
	}
	return noticeOutcome{}, false, r.s.clearNoticeRow(ctx)
}

// compare edits m, the row's message as read, when its content (trimmed) isn't the text, it
// has embeds or it lacks SUPPRESS_EMBEDS; otherwise it is verified as it is.
func (r *noticeRun) compare(ctx context.Context, row noticeRow, m *discord.Message) (noticeOutcome, bool, error) {
	if strings.TrimSpace(m.Content) != r.text || len(m.Embeds) > 0 || !m.Flags.Has(discord.MessageFlagSuppressEmbeds) {
		return r.edit(ctx, row)
	}
	r.verify()
	return r.posted(row.MessageID), true, nil
}

// edit sets the row's message to the text (in Shadow: would edit). Unknown Message is the
// message gone.
func (r *noticeRun) edit(ctx context.Context, row noticeRow) (noticeOutcome, bool, error) {
	s := r.s
	if s.shadow {
		return r.would(wouldEdit, row.ChannelID), true, nil
	}
	cctx, cancel := call(ctx)
	_, err := s.rest.UpdateMessage(row.ChannelID, row.MessageID, noticeUpdate(r.text), rest.WithCtx(cctx))
	cancel()
	actionq.Observe(cctx, routeNotice, err)
	switch {
	case discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownMessage:
		return r.gone(ctx)
	case err != nil:
		return noticeOutcome{}, false, r.failure("edit notice", err)
	}
	r.verify()
	s.log.InfoContext(ctx, "honeypot notice: edited", slog.Uint64("channel", uint64(row.ChannelID)),
		slog.Uint64("message", uint64(row.MessageID)))
	return r.posted(row.MessageID), true, nil
}

// adoptOrPost finds the notice among the channel's newest messages, the newest plain bot
// message, and adopts it (its row saved, then brought up to date); with none it posts one (in
// Shadow: would post).
func (r *noticeRun) adoptOrPost(ctx context.Context) (noticeOutcome, error) {
	s := r.s
	cctx, cancel := call(ctx)
	msgs, err := s.rest.GetMessages(r.want.channel, 0, 0, 0, noticeScan, rest.WithCtx(cctx))
	cancel()
	actionq.Observe(cctx, routeNotice, err)
	if err != nil {
		return noticeOutcome{}, r.failure("scan for notice", err)
	}
	self := s.self.ID()
	var adopt *discord.Message
	others := 0
	for i := range msgs { // newest first
		if !plainBotMessage(&msgs[i], self) {
			continue
		}
		if adopt == nil {
			adopt = &msgs[i]
		} else {
			others++
		}
	}
	if others > 0 {
		s.log.InfoContext(ctx, "honeypot notice: other bot messages left", slog.Uint64("channel", uint64(r.want.channel)),
			slog.Int("count", others))
	}
	if adopt != nil {
		row := noticeRow{ChannelID: r.want.channel, MessageID: adopt.ID}
		if err := s.setNoticeRow(ctx, row); err != nil {
			return noticeOutcome{}, err
		}
		s.log.InfoContext(ctx, "honeypot notice: adopted", slog.Uint64("channel", uint64(row.ChannelID)),
			slog.Uint64("message", uint64(row.MessageID)))
		out, found, err := r.compare(ctx, row, adopt)
		if err != nil || found {
			return out, err
		}
		s.log.InfoContext(ctx, "honeypot notice: adopted message gone", slog.Uint64("channel", uint64(row.ChannelID)),
			slog.Uint64("message", uint64(row.MessageID)))
	} else {
		s.log.InfoContext(ctx, "honeypot notice: scan found no notice", slog.Uint64("channel", uint64(r.want.channel)))
	}
	if s.shadow {
		return r.would(wouldPost, r.want.channel), nil
	}
	return r.post(ctx)
}

// post posts the notice and saves its row on the bookkeeping context, so a post cut by the
// item's end is still recorded.
func (r *noticeRun) post(ctx context.Context) (noticeOutcome, error) {
	s := r.s
	cctx, cancel := call(ctx)
	m, err := s.rest.CreateMessage(r.want.channel, noticeCreate(r.text), rest.WithCtx(cctx))
	cancel()
	actionq.Observe(cctx, routeNotice, err)
	if err != nil {
		return noticeOutcome{}, r.failure("post notice", err)
	}
	row := noticeRow{ChannelID: r.want.channel, MessageID: m.ID}
	err = s.setNoticeRow(ctx, row)
	r.verify()
	s.log.InfoContext(ctx, "honeypot notice: posted", slog.Uint64("channel", uint64(row.ChannelID)),
		slog.Uint64("message", uint64(row.MessageID)))
	if err != nil {
		return noticeOutcome{}, err
	}
	return r.posted(m.ID), nil
}

// plainBotMessage reports whether m could be the notice: the bot's, of the default type,
// without a rich embed (a link preview is fine), components, attachments, stickers or a
// message reference, and not sent through a webhook or for an interaction (a tag's reply without
// its reference, an interaction's follow-up). A github reference reply resent without its
// reference has a rich embed.
func plainBotMessage(m *discord.Message, self snowflake.ID) bool {
	if m.Author.ID != self || m.Type != discord.MessageTypeDefault || len(m.Components) > 0 ||
		len(m.Attachments) > 0 || len(m.StickerItems) > 0 || m.MessageReference != nil ||
		m.WebhookID != nil || m.InteractionMetadata != nil || m.Interaction != nil { //nolint:staticcheck // Interaction: older messages carry only it
		return false
	}
	for i := range m.Embeds {
		if t := m.Embeds[i].Type; t == discord.EmbedTypeRich || t == "" {
			return false
		}
	}
	return true
}

// noticeCreate is the notice's post: plain content, pinging nobody, no link previews.
func noticeCreate(text string) discord.MessageCreate {
	return discord.MessageCreate{
		Content: text, Flags: discord.MessageFlagSuppressEmbeds, AllowedMentions: &discord.AllowedMentions{},
	}
}

// noticeUpdate is the notice's edit: the content, no embeds, pinging nobody, no link previews.
func noticeUpdate(text string) discord.MessageUpdate {
	flags := discord.MessageFlagSuppressEmbeds
	return discord.MessageUpdate{
		Content: &text, Embeds: &[]discord.Embed{}, Flags: &flags, AllowedMentions: &discord.AllowedMentions{},
	}
}

// messageLink is a message's link.
func messageLink(guildID, channelID, messageID snowflake.ID) string {
	return fmt.Sprintf("https://discord.com/channels/%d/%d/%d", guildID, channelID, messageID)
}

// noticePermissions are what the bot needs in the honeypot channel for the notice, in the order
// health names them.
func noticePermissions() []struct {
	p    discord.Permissions
	name string
} {
	return []struct {
		p    discord.Permissions
		name string
	}{
		{discord.PermissionViewChannel, "View Channel"},
		{discord.PermissionSendMessages, "Send Messages"},
		{discord.PermissionReadMessageHistory, "Read Message History"},
	}
}

// missingIn names the notice's permissions the bot lacks in channelID, from the caches; "" when
// none is missing or the caches can't tell.
func (s *Module) missingIn(channelID snowflake.ID) string {
	ch, ok := s.caches.Channel(channelID)
	if !ok {
		return ""
	}
	me, ok := s.caches.Member(s.guildID, s.self.ID())
	if !ok {
		return ""
	}
	have := s.caches.MemberPermissionsInChannel(ch, me)
	var missing []string
	for _, p := range noticePermissions() {
		if !have.Has(p.p) {
			missing = append(missing, p.name)
		}
	}
	return strings.Join(missing, ", ")
}

// loadNotice is the row: from memory, else the store; a row whose write failed is written
// first.
func (s *Module) loadNotice(ctx context.Context) (noticeRow, bool, error) {
	n := s.notice
	n.mu.Lock()
	loaded, row, has := n.loaded, n.row, n.has
	n.mu.Unlock()
	if loaded {
		return row, has, s.syncNotice(ctx)
	}
	bctx, cancel := s.queue.Bookkeeping(ctx)
	defer cancel()
	row, has, err := s.notices.notice(bctx, s.guildID)
	if err != nil {
		return noticeRow{}, false, err
	}
	n.mu.Lock()
	n.row, n.has, n.loaded = row, has, true
	n.mu.Unlock()
	return row, has, nil
}

// setNoticeRow makes row the notice's, in memory and in the store.
func (s *Module) setNoticeRow(ctx context.Context, row noticeRow) error {
	n := s.notice
	n.mu.Lock()
	n.row, n.has, n.loaded, n.unsynced, n.verified = row, true, true, true, false
	n.mu.Unlock()
	return s.syncNotice(ctx)
}

// clearNoticeRow deletes the notice's row, in memory and in the store.
func (s *Module) clearNoticeRow(ctx context.Context) error {
	n := s.notice
	n.mu.Lock()
	if n.has {
		n.stale = n.row.MessageID
	}
	n.row, n.has, n.loaded, n.unsynced, n.verified = noticeRow{}, false, true, true, false
	n.mu.Unlock()
	return s.syncNotice(ctx)
}

// syncNotice writes the row in memory to the store when they differ, on the bookkeeping
// context. A failure leaves the memory as it is for the next item.
func (s *Module) syncNotice(ctx context.Context) error {
	n := s.notice
	n.mu.Lock()
	unsynced, row, has, stale := n.unsynced, n.row, n.has, n.stale
	n.mu.Unlock()
	if !unsynced {
		return nil
	}
	bctx, cancel := s.queue.Bookkeeping(ctx)
	defer cancel()
	var err error
	switch {
	case has:
		err = s.notices.saveNotice(bctx, s.guildID, row)
	case stale != 0:
		err = s.notices.deleteNotice(bctx, s.guildID, stale)
	}
	if err != nil {
		return err
	}
	n.mu.Lock()
	if n.row == row && n.has == has {
		n.unsynced, n.stale = false, 0
	}
	n.mu.Unlock()
	return nil
}

// verify records that the row's message has the text, as read or written, unless an unverify
// came since the item started: then the next item reads it again.
func (r *noticeRun) verify() {
	n := r.s.notice
	n.mu.Lock()
	if n.gen == r.gen {
		n.verified, n.text = true, r.text
	}
	n.mu.Unlock()
}

// noticeHealth adds the notice's field (and an old notice's) to the health so far, Degraded for
// failed, channel_not_found and log_channel unless already Degraded.
func (s *Module) noticeHealth(state core.State, detail string, fields []core.Field) (core.State, string, []core.Field) {
	n := s.notice
	n.mu.Lock()
	out, old := n.out, n.old
	n.mu.Unlock()
	fields = append(fields, core.Field{Name: "Honeypot notice", Value: noticeValue(out)})
	if old != "" {
		fields = append(fields, core.Field{Name: "Old notice", Value: old})
	}
	if state != core.StateOK {
		return state, detail, fields
	}
	switch out.status {
	case noticeFailed:
		return core.StateDegraded, "honeypot notice: " + out.reason, fields
	case noticeChannelNotFound:
		return core.StateDegraded, "honeypot notice: channel not found", fields
	case noticeLogChannel:
		return core.StateDegraded, "honeypot notice: channel is a log channel", fields
	case noticeOff, noticePending, noticePosted, noticeRetrying, noticeUnsupported, noticeWould:
	}
	return state, detail, fields
}

// noticeValue is the notice's health field.
func noticeValue(out noticeOutcome) string {
	switch out.status {
	case noticeOff:
		return "Off"
	case noticePosted:
		return "Posted: " + out.link
	case noticeRetrying:
		v := "Retrying at " + out.retryAt.UTC().Format(time.RFC3339)
		if out.reason != "" {
			v += ": " + out.reason
		}
		return v
	case noticeFailed:
		return "Failed: " + out.reason
	case noticeChannelNotFound:
		return "Not posted: channel not found"
	case noticeLogChannel:
		return "Not posted: log channel"
	case noticeUnsupported:
		return "Not posted: forum channel"
	case noticeWould:
		switch out.would {
		case wouldPost:
			return "Would post"
		case wouldEdit:
			return "Would edit"
		case wouldDelete:
			return "Would delete"
		}
		return "Up to date"
	case noticePending:
	}
	return "Pending"
}
