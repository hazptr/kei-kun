package antispam

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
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

// The honeypot notice (ADR 0021): a card (card.go) the bot keeps in the honeypot channel saying
// what the channel is and how many it banned. A job compares the wanted state with the one the
// last notice item settled on and queues an item on the action queue when they differ; the item,
// one at a time, is the only writer of the message and its row.

const (
	// noticeTick is how often the job compares the wanted state with the settled one.
	noticeTick = 5 * time.Second
	// noticeRetryTransient and noticeRetryFailed are the notice's own backoff: after a
	// transient failure, then after a definite one (a 4xx), the next item waits at least this
	// long unless the wanted state changes or the message is unverified.
	noticeRetryTransient = time.Minute
	noticeRetryFailed    = 10 * time.Minute
	// noticeCountEvery is how long the counter waits after a ban before the card is edited, so
	// a raid's bans are one edit after it, or one per interval while it lasts.
	noticeCountEvery = 5 * time.Minute
	// noticeScan is how many of the channel's newest messages adoption reads: one page.
	noticeScan = 100
)

// noticeStore keeps the notice's row (dbNotices).
type noticeStore interface {
	notice(ctx context.Context, guildID snowflake.ID) (noticeRow, bool, error)
	saveNotice(ctx context.Context, guildID snowflake.ID, r noticeRow) error
	deleteNotice(ctx context.Context, guildID, messageID snowflake.ID) error
	// bans is the counter's count: the server's honeypot hits that were banned.
	bans(ctx context.Context, guildID snowflake.ID) (int64, error)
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
	look    noticeLook   // the card's inputs
}

// noticeLook is what the settings say the card shows; its texts' defaults follow the action and
// the server locale.
type noticeLook struct {
	heading, text, image, color string // as set; "" the default
	counter                     bool
	start                       int // the counter's starting count; 0 while it is hidden
	action                      Action
	locale                      string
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
	// verified: the row's message was read or written since the last unverify, and shows the
	// row's card.
	verified bool
	// counted: bans is the count the card for countedFor was last given. The count is read
	// again for another look, or once countDue has come: noticeCountEvery after the first ban
	// not in it (zero: none).
	counted    bool
	countedFor noticeLook
	bans       int64
	countDue   time.Time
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
		look: noticeLook{
			heading: cfg.HoneypotNoticeHeading, text: cfg.HoneypotNoticeText, image: cfg.HoneypotNoticeImage,
			color: cfg.HoneypotNoticeColor, counter: cfg.HoneypotNoticeCounter,
			action: cfg.HoneypotAction, locale: shared.Locale,
		},
	}
	if w.look.counter {
		w.look.start = cfg.HoneypotNoticeStart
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

// noticeCard is the card for look with bans in its counter: each text as set, else the
// catalog's, for the action, in the server locale.
func (s *Module) noticeCard(look noticeLook, bans int64) card {
	p := s.locales.ForServer()
	c := card{Heading: look.heading, Text: look.text, Image: look.image, Alt: p.Text(msgHoneypotPicture())}
	if c.Heading == "" {
		c.Heading = p.Text(msgHoneypotHeading())
	}
	if c.Text == "" {
		c.Text = p.Text(msgHoneypotNotice(string(look.action)))
	}
	c.Color, _ = parseColor(look.color) // Validate refused any other
	if look.counter {
		c.Counter = p.Text(msgHoneypotCounter(strconv.FormatInt(int64(look.start)+bans, 10)))
	}
	return c
}

// noticeBans is the counter's count for look: the last one read while look is the same and no
// count is due, so an item that only checks the message edits nothing for a newer count; else the
// store's now.
func (s *Module) noticeBans(ctx context.Context, look noticeLook) (int64, error) {
	n := s.notice
	n.mu.Lock()
	bans, keep := n.bans, n.counted && n.countedFor == look && !n.countDueAt(s.now())
	if !keep {
		// Before the read: a ban recorded during it may be missed, so it makes a count due.
		n.counted, n.countDue = false, time.Time{}
	}
	n.mu.Unlock()
	if keep || !look.counter {
		return bans, nil
	}
	bctx, cancel := s.queue.Bookkeeping(ctx)
	defer cancel()
	bans, err := s.notices.bans(bctx, s.guildID)
	if err != nil {
		return 0, err
	}
	n.mu.Lock()
	n.counted, n.countedFor, n.bans = true, look, bans
	n.mu.Unlock()
	return bans, nil
}

// countDueAt reports whether a count is due at now; the caller holds mu.
func (n *noticeState) countDueAt(now time.Time) bool {
	return !n.countDue.IsZero() && !now.Before(n.countDue)
}

// noticeBanned makes a count due noticeCountEvery from now, unless one already is: a honeypot
// ban was recorded. It makes no call.
func (s *Module) noticeBanned() {
	n := s.notice
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.countDue.IsZero() {
		n.countDue = s.now().Add(noticeCountEvery)
	}
}

// noticeCheck queues a notice item when one is due: the wanted state differs from the one
// settled, or nothing is settled, no item is queued, and the retry time has come (a change of
// the wanted state goes at once); or the posted card's count is due. It waits while the bot's ID
// or the guild is unknown.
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
	now := s.now()
	due := !n.queued && (!n.settled || n.settledWant != want) &&
		(want != n.tried || n.retryAt.IsZero() || !now.Before(n.retryAt)) ||
		!n.queued && n.settled && want.look.counter && n.out.status == noticePosted && n.countDueAt(now)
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
	r := &noticeRun{s: s, want: want, gen: gen}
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
	gen  uint64 // the unverify count when the item started
	card card   // the card wanted, and its sum; set once the item gets to the message
	sum  string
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
	out, done, err := r.unposted(ctx, row, has, keptOther)
	if done || err != nil {
		return out, err
	}
	bans, err := r.s.noticeBans(ctx, r.want.look)
	if err != nil {
		return noticeOutcome{}, err
	}
	r.card = r.s.noticeCard(r.want.look, bans)
	if r.sum, err = r.card.sum(); err != nil {
		return noticeOutcome{}, err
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
		if missing := r.missing(); missing != "" {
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
	err := r.deleteMessage(ctx, row)
	switch {
	case err == nil:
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

// deleteMessage deletes the row's message; Unknown Message or Unknown Channel counts as deleted.
func (r *noticeRun) deleteMessage(ctx context.Context, row noticeRow) error {
	cctx, cancel := call(ctx)
	defer cancel()
	err := r.s.rest.DeleteMessage(row.ChannelID, row.MessageID, rest.WithCtx(cctx))
	actionq.Observe(cctx, routeNotice, err)
	code := discorderr.Classify(err).Code
	if code == rest.JSONErrorCodeUnknownMessage || code == rest.JSONErrorCodeUnknownChannel {
		return nil
	}
	if err == nil {
		r.s.log.InfoContext(ctx, "honeypot notice: old message deleted", slog.Uint64("channel", uint64(row.ChannelID)),
			slog.Uint64("message", uint64(row.MessageID)))
	}
	return err //nolint:wrapcheck // the callers classify it and say what failed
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
// since the last unverify, edited when it shows another card. found is false when it is gone
// (Unknown Message on the read or the edit): outside Shadow its row is deleted.
func (r *noticeRun) current(ctx context.Context, row noticeRow) (out noticeOutcome, found bool, err error) {
	s := r.s
	s.notice.mu.Lock()
	verified := s.notice.verified
	s.notice.mu.Unlock()
	if verified {
		if row.Card == r.sum {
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

// compare brings m, the row's message as read, to the card: edited when the row says it shows
// another one, replaced when it is a plain message.
func (r *noticeRun) compare(ctx context.Context, row noticeRow, m *discord.Message) (noticeOutcome, bool, error) {
	switch {
	case !m.Flags.Has(discord.MessageFlagIsComponentsV2):
		out, err := r.replace(ctx, row)
		return out, true, err
	case row.Card != r.sum:
		return r.edit(ctx, row)
	}
	r.verify()
	return r.posted(row.MessageID), true, nil
}

// replace deletes the row's message, a plain one (a notice of before the card, or one posted by
// hand), and posts the card (in Shadow: would edit): Discord wants a plain message's content sent
// as null to turn it into a card, which disgo's MessageUpdate can't. Deleted first, so a stop in
// between leaves no notice for the next start to post, never two; but not before the caches say
// the card can be posted, as far as they can tell. A delete that fails, refused or not, fails the
// item: the plain notice stays, alone.
func (r *noticeRun) replace(ctx context.Context, row noticeRow) (noticeOutcome, error) {
	if r.s.shadow {
		return r.would(wouldEdit, row.ChannelID), nil
	}
	if missing := r.missing(); missing != "" {
		reason := "missing " + missing
		return noticeOutcome{}, &noticeErr{err: errors.New("replace notice: " + reason), definite: true, reason: reason}
	}
	if err := r.deleteMessage(ctx, row); err != nil {
		return noticeOutcome{}, r.failure("replace notice", err)
	}
	if err := r.s.clearNoticeRow(ctx); err != nil {
		return noticeOutcome{}, err
	}
	return r.post(ctx)
}

// edit sets the row's message to the card (in Shadow: would edit). Unknown Message is the message
// gone. The row's card is cleared before the edit and set after it, so one that was cut, and may
// have gone through, leaves it unknown and the next item edits again.
func (r *noticeRun) edit(ctx context.Context, row noticeRow) (noticeOutcome, bool, error) {
	s := r.s
	if s.shadow {
		return r.would(wouldEdit, row.ChannelID), true, nil
	}
	if row.Card != "" {
		row.Card = ""
		if err := s.setNoticeRow(ctx, row); err != nil {
			return noticeOutcome{}, false, err
		}
	}
	cctx, cancel := call(ctx)
	_, err := s.rest.UpdateMessage(row.ChannelID, row.MessageID, r.card.update(), rest.WithCtx(cctx))
	cancel()
	actionq.Observe(cctx, routeNotice, err)
	switch {
	case discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownMessage:
		return r.gone(ctx)
	case err != nil:
		return noticeOutcome{}, false, r.failure("edit notice", err)
	}
	row.Card = r.sum
	err = s.setNoticeRow(ctx, row)
	r.verify()
	s.log.InfoContext(ctx, "honeypot notice: edited", slog.Uint64("channel", uint64(row.ChannelID)),
		slog.Uint64("message", uint64(row.MessageID)))
	if err != nil {
		return noticeOutcome{}, false, err
	}
	return r.posted(row.MessageID), true, nil
}

// adoptOrPost finds the notice among the channel's newest messages (adoptable) and adopts it: its
// row saved, then brought to the card; with none it posts one (in Shadow: would post).
func (r *noticeRun) adoptOrPost(ctx context.Context) (noticeOutcome, error) {
	s := r.s
	cctx, cancel := call(ctx)
	msgs, err := s.rest.GetMessages(r.want.channel, 0, 0, 0, noticeScan, rest.WithCtx(cctx))
	cancel()
	actionq.Observe(cctx, routeNotice, err)
	if err != nil {
		return noticeOutcome{}, r.failure("scan for notice", err)
	}
	adopt, others := adoptable(msgs, s.self.ID())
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

// adoptable is the message of msgs, newest first, to take as the notice: the newest card, else the
// newest plain message of the bot's (nil: none); others is how many more there are.
func adoptable(msgs []discord.Message, self snowflake.ID) (adopt *discord.Message, others int) {
	found := 0
	for i := range msgs {
		m := &msgs[i]
		if m.Author.ID != self || !isCard(m) && !plainBotMessage(m, self) {
			continue
		}
		found++
		if adopt == nil || isCard(m) && !isCard(adopt) {
			adopt = m
		}
	}
	return adopt, max(found-1, 0)
}

// post posts the notice and saves its row on the bookkeeping context, so a post cut by the
// item's end is still recorded.
func (r *noticeRun) post(ctx context.Context) (noticeOutcome, error) {
	s := r.s
	cctx, cancel := call(ctx)
	m, err := s.rest.CreateMessage(r.want.channel, r.card.create(), rest.WithCtx(cctx))
	cancel()
	actionq.Observe(cctx, routeNotice, err)
	if err != nil {
		return noticeOutcome{}, r.failure("post notice", err)
	}
	row := noticeRow{ChannelID: r.want.channel, MessageID: m.ID, Card: r.sum}
	err = s.setNoticeRow(ctx, row)
	r.verify()
	s.log.InfoContext(ctx, "honeypot notice: posted", slog.Uint64("channel", uint64(row.ChannelID)),
		slog.Uint64("message", uint64(row.MessageID)))
	if err != nil {
		return noticeOutcome{}, err
	}
	return r.posted(m.ID), nil
}

// plainBotMessage reports whether m could be a notice of before the card: the bot's, of the default
// type, without a rich embed (a link preview is fine), components, attachments, stickers or a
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

// messageLink is a message's link.
func messageLink(guildID, channelID, messageID snowflake.ID) string {
	return fmt.Sprintf("https://discord.com/channels/%d/%d/%d", guildID, channelID, messageID)
}

// noticePermission is a permission the notice needs, as health names it.
type noticePermission struct {
	p    discord.Permissions
	name string
}

// noticePermissions are what the bot needs in the honeypot channel for the notice, in the order
// health names them; Attach Files only for its own picture (upload).
func noticePermissions(upload bool) []noticePermission {
	out := []noticePermission{
		{discord.PermissionViewChannel, "View Channel"},
		{discord.PermissionSendMessages, "Send Messages"},
		{discord.PermissionReadMessageHistory, "Read Message History"},
	}
	if upload {
		out = append(out, noticePermission{discord.PermissionAttachFiles, "Attach Files"})
	}
	return out
}

// missing names the notice's permissions the bot lacks in the wanted channel, from the caches; ""
// when none is missing or the caches can't tell.
func (r *noticeRun) missing() string {
	s := r.s
	ch, ok := s.caches.Channel(r.want.channel)
	if !ok {
		return ""
	}
	me, ok := s.caches.Member(s.guildID, s.self.ID())
	if !ok {
		return ""
	}
	have := s.caches.MemberPermissionsInChannel(ch, me)
	var missing []string
	for _, p := range noticePermissions(r.want.look.image == "") {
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

// verify records that the row's message shows the row's card, as read or written, unless an
// unverify came since the item started: then the next item reads it again.
func (r *noticeRun) verify() {
	n := r.s.notice
	n.mu.Lock()
	if n.gen == r.gen {
		n.verified = true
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
