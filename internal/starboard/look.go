package starboard

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/actionq"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/discorderr"
	"github.com/hazptr/kei-kun/internal/restlimit"
	"github.com/hazptr/kei-kun/internal/shadowlog"
)

// One look at a message (ADR 0042 §1), on the queue: it reads the message and its stars from Discord, then
// posts it, or brings its post up to date, or finds that the post is to come off. A post is recorded before it is sent, so that one whose
// answer was lost is found instead of sent again.

const (
	// scan is how many of the starboard's messages are searched for a post that may have landed, those from
	// scanBefore its row on: Discord's clock and the bot's may differ.
	scan       = 100
	scanBefore = 5 * time.Minute
)

// call runs one Discord call under its own timeout, observed for the queue's route.
func call[T any](ctx context.Context, fn func(opt rest.RequestOpt) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	out, err := fn(rest.WithCtx(ctx))
	if !errors.Is(err, restlimit.ErrNotSent) { // the limit of one channel's edits, say: no word on the rest
		actionq.Observe(ctx, routeMessages, err)
	}
	return out, err
}

// errNotCached is a count made while the members weren't all cached: those missing count as gone.
var errNotCached = errors.New("members not cached")

// errBlank is a message Discord answers with nothing in it. No member can send one, nor edit one to that: it is
// what the bot gets without the Message Content intent, and no word on the message.
var errBlank = errors.New("message without content")

// after is how a look ends that failed with err: what may pass is tried again, a refusal isn't.
func after(what string, err error) (outcome, error) {
	if errors.Is(err, errBlank) {
		return outcome{}, nil
	}
	if errors.Is(err, errNotCached) {
		return outcome{again: true}, nil
	}
	return outcome{failed: !refusedBy(err), keep: errors.Is(err, restlimit.ErrNotSent)}, fmt.Errorf("%s: %w", what, err)
}

// ready reports whether the server and its members are cached. In an outage they aren't: everyone would
// count as gone, and every channel as deleted.
func (m *Module) ready() bool {
	return core.MembersCached(m.caches, m.members.MembersListed(), m.guild)
}

func refusedBy(err error) bool { return discorderr.Classify(err).Kind == discorderr.Refused }

// isGone reports whether Discord says that a message, or its channel, isn't there.
func isGone(err error) bool {
	return hasCode(err, rest.JSONErrorCodeUnknownMessage) || hasCode(err, rest.JSONErrorCodeUnknownChannel)
}

func hasCode(err error, code rest.JSONErrorCode) bool { return discorderr.Classify(err).Code == code }

// look looks at l's message.
func (m *Module) look(ctx context.Context, l look) (outcome, error) {
	if !m.ready() { // it was when the look was queued
		return outcome{again: true}, nil
	}
	r, ok, err := m.db.get(ctx, l.message)
	switch {
	case err != nil:
		return outcome{failed: true}, err
	case !ok:
		return m.consider(ctx, l, "")
	case m.inShadow: // it leaves the posts of an earlier run as they are
		return outcome{}, nil
	case r.removing || r.blocked || m.posts.going(l.message):
		// With a new star it is considered once the post is gone, unless that is for good.
		return outcome{again: l.added && !r.blocked}, nil
	case r.post != 0:
		return m.recount(ctx, l, &r)
	}
	post, there, err := m.search(ctx, l.message, &r)
	switch {
	case err != nil:
		return outcome{failed: true, keep: true}, err
	case post == 0:
		if err := m.drop(ctx, l.message, r.at); err != nil {
			return outcome{failed: true, keep: true}, err
		}
		if !there { // the nonce belongs to a post in the deleted starboard
			r.nonce = ""
		}
		return m.consider(ctx, l, r.nonce) // the same nonce: Discord may still have the post, and answers with it then
	}
	r.post = post
	m.log.InfoContext(ctx, "starboard post found", slog.Uint64("message", uint64(l.message)), slog.Uint64("post", uint64(post)))
	if err := m.recordPost(ctx, l.message, &discord.Message{ID: post}); err != nil {
		return outcome{failed: true, keep: true}, err
	}
	return m.recount(ctx, l, &r)
}

// search looks for the post of message, which may have been sent; 0: it never landed. there is false when its
// starboard is deleted, and its posts with it. Only Discord says so: one that isn't cached may be there.
func (m *Module) search(ctx context.Context, message snowflake.ID, r *row) (post snowflake.ID, there bool, err error) {
	if err = m.canSee(r.starboard, discord.PermissionViewChannel|readHistory); err != nil {
		return 0, false, fmt.Errorf("look for a post: %w", err)
	}
	msgs, err := call(ctx, func(opt rest.RequestOpt) ([]discord.Message, error) {
		return m.rest.GetMessages(r.starboard, 0, 0, snowflake.New(r.at.Add(-scanBefore)), scan, opt)
	})
	if hasCode(err, rest.JSONErrorCodeUnknownChannel) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("look for a post in %d: %w", r.starboard, err)
	}
	link := discord.MessageURL(m.guild, r.channel, message)
	i := slices.IndexFunc(msgs, func(msg discord.Message) bool { return postOf(&msg, m.self.ID(), link) })
	if i < 0 {
		return 0, true, nil
	}
	return msgs[i].ID, true, nil
}

// drop forgets the post of message begun at at, which never landed, and gives its place in the hour back.
func (m *Module) drop(ctx context.Context, message snowflake.ID, at time.Time) error {
	bk, cancel := m.queue.Bookkeeping(ctx)
	defer cancel()
	if err := m.db.drop(bk, message); err != nil {
		return err
	}
	m.posts.forget(message)
	m.hourly.giveBack(at)
	return nil
}

// recordPost records post, that of message, and has it taken off if Discord flagged a picture in it. Staff may
// have deleted it already.
func (m *Module) recordPost(ctx context.Context, message snowflake.ID, post *discord.Message) error {
	if m.posts.posted(message, post.ID) {
		m.decide(ctx, message, deletedStaff, "post deleted")
	}
	m.checkScan(ctx, message, post)
	bk, cancel := m.queue.Bookkeeping(ctx)
	defer cancel()
	return m.db.posted(bk, message, post.ID)
}

// checkScan has post, that of message, taken off for good if Discord flagged a picture in it.
func (m *Module) checkScan(ctx context.Context, message snowflake.ID, post *discord.Message) {
	if post != nil && flagged(post.Components) {
		m.decide(ctx, message, comesOffGood, "picture flagged in the post")
	}
}

// source is where a message to post is from.
type source struct {
	starboard discord.GuildChannel
	parent    snowflake.ID // a thread's channel, else 0
	covered   bool         // members opt in to see it
	needed    int
	anyEmoji  bool // any emoji counts
}

// allowed is whether l's message may be posted as far as the settings and the caches say; no request.
func (m *Module) allowed(l look) (source, bool) {
	s := m.settings.Current()
	board, problem := m.board(&s)
	if board == nil || problem != nil || tooOld(l.message, m.now()) || l.channel == board.ID() {
		return source{}, false
	}
	ch, ok := m.caches.Channel(l.channel)
	if !ok || refused(m.caches, board, ch) != "" {
		return source{}, false
	}
	of, _ := place(m.caches, ch) // refused says it is there
	if of.ID() == board.ID() || slices.Contains(s.Ignored, ch.ID()) || slices.Contains(s.Ignored, of.ID()) || !m.readable(of) {
		return source{}, false
	}
	out := source{starboard: board, needed: s.Needed, anyEmoji: s.Reactions == ReactionsAny, covered: of.Flags().Has(discord.ChannelFlagSpoiler)}
	if of.ID() != ch.ID() {
		out.parent = of.ID()
	}
	return out, true
}

// consider posts l's message if it has enough stars and can be shown. One that only lost stars isn't asked
// for. nonce is that of an attempt that failed, "" for none.
func (m *Module) consider(ctx context.Context, l look, nonce string) (outcome, error) {
	src, ok := m.allowed(l)
	if !ok || !l.added || m.inShadow && m.recorded.has(l.message) {
		return outcome{}, nil
	}
	if !m.inShadow { // from before the read: a deletion after it is known
		m.posts.watch(l.message, standing{channel: l.channel, parent: src.parent, starboard: src.starboard.ID(), anyEmoji: src.anyEmoji})
		defer m.posts.unwatch(l.message)
	}
	msg, c, why, err := m.read(ctx, l, 0)
	switch {
	case err != nil:
		return after("read a message", err)
	case why == unshownKind: // for good
		return outcome{rest: restLong}, nil
	case msg == nil:
		return outcome{}, nil
	}
	return m.count(ctx, l, msg, c, &src, nonce)
}

// count posts msg, that of l and from src, if it has enough stars and isn't up already as its quote or original.
func (m *Module) count(ctx context.Context, l look, msg *discord.Message, c content, src *source, nonce string) (outcome, error) {
	on := reactionsOn(msg, src.anyEmoji)
	if on.total < src.needed {
		return outcome{}, nil
	}
	if known, err := m.known(ctx, c.first(l.message)); err != nil || known {
		return outcome{failed: err != nil}, err
	}
	if there, err := m.credit(ctx, msg, &c); err != nil {
		return after("read a quote's original", err)
	} else if !there {
		return outcome{}, nil
	}
	full := !m.hourly.room(m.now()) // then only whether there are enough is asked
	n, err := m.givers(ctx, msg, &on, func(n *givers) bool {
		if n.stars() < src.needed {
			return n.stars()+n.unread >= src.needed
		}
		return !full && n.numberOpen(src.anyEmoji)
	})
	if err != nil {
		return after("count stars", err)
	}
	k := &counted{content: c, head: on.head(&c, src.covered, 0), stars: n.stars(), sum: m.sum(l, &on, n.stars()), full: full}
	if k.stars >= src.needed && !full && !m.inShadow { // before the row: nothing is to come between that and the post
		k.dress = m.dressFor(ctx, k.head, c.text)
	}
	o, err := m.postCounted(ctx, l, msg, src, k, nonce)
	o.rest = max(o.rest, n.pause(src.anyEmoji))
	return o, err
}

// counted is a message to post, with its stars.
type counted struct {
	content content
	head    emoji
	dress   dress
	stars   int
	sum     int64 // reactions.sum of those counted
	full    bool  // the hour had no room when they were
}

// postCounted posts msg, that of l, if n is enough and nothing it was considered for changed since.
func (m *Module) postCounted(ctx context.Context, l look, msg *discord.Message, was *source, n *counted, nonce string) (outcome, error) {
	src, ok := m.allowed(l)
	switch {
	case ok && src.anyEmoji != was.anyEmoji:
		return outcome{again: true}, nil
	case !ok || n.stars < src.needed:
		return outcome{}, nil
	}
	now := m.now().Truncate(time.Microsecond) // as the row has it
	if n.full {
		m.hourly.hold(now)
	}
	if n.full || !m.hourly.take(now) {
		m.log.InfoContext(ctx, "starboard: hourly limit reached", slog.Uint64("message", uint64(l.message)))
		return outcome{}, nil
	}
	if m.inShadow {
		m.record(ctx, l, msg, &n.content, n.stars, now)
		return outcome{}, nil
	}
	p := m.postFor(l, msg, n.content, n.stars, src.covered)
	p.wear(&n.dress)
	p.nonce = cmp.Or(nonce, newNonce(l.message, now))
	return m.send(ctx, p, &posting{
		message: l.message, original: n.content.original, channel: l.channel, parent: src.parent, author: msg.Author.ID, starboard: src.starboard.ID(),
		stars: n.stars, needed: src.needed, anyEmoji: src.anyEmoji, counted: n.sum, at: now, nonce: p.nonce, shown: n.dress.stored(n.content.sum(src.covered, n.head)),
	})
}

// read is l's message and what of it can be shown; nil when it is gone, or nothing can and why. original is what its
// row says it is a quote of, 0 for none.
func (m *Module) read(ctx context.Context, l look, original snowflake.ID) (*discord.Message, content, unshown, error) {
	msg, err := call(ctx, func(opt rest.RequestOpt) (*discord.Message, error) {
		return m.rest.GetMessage(l.channel, l.message, opt)
	})
	if isGone(err) {
		return nil, content{}, "", nil
	}
	if err != nil {
		return nil, content{}, "", err
	}
	c, why := contentOf(msg)
	if why == unshownKind && msg.Author.ID == m.self.ID() {
		if c, why, err = m.quoteShown(ctx, msg, original); err != nil {
			return nil, content{}, "", err
		}
	}
	if why == unshownBlank {
		m.log.DebugContext(ctx, "message without content", slog.Uint64("message", uint64(l.message)))
		return nil, content{}, why, errBlank
	}
	if why != "" {
		m.log.DebugContext(ctx, "message not for the starboard", slog.Uint64("message", uint64(l.message)), slog.String("reason", string(why)))
		return nil, content{}, why, nil
	}
	return msg, c, "", nil
}

func (m *Module) postFor(l look, msg *discord.Message, c content, stars int, covered bool) *post {
	var member *discord.Member
	if mem, ok := m.caches.Member(m.guild, msg.Author.ID); ok {
		member = &mem
	}
	return &post{
		guild: m.guild, channel: l.channel, message: l.message, at: l.message.Time(), stars: stars, head: star,
		name: authorName(msg.Author, member), content: c, covered: covered,
	}
}

// record keeps what would have been posted, once for a message and its quote.
func (m *Module) record(ctx context.Context, l look, msg *discord.Message, c *content, stars int, now time.Time) {
	if !m.recorded.add(c.first(l.message), now) { // the other one was, since it was asked
		m.hourly.giveBack(now)
		return
	}
	m.recorded.add(l.message, now)
	m.log.InfoContext(ctx, "would post on the starboard", slog.Uint64("message", uint64(l.message)), slog.Int("stars", stars))
	m.would.Record(ctx, shadowlog.Entry{
		Kind: shadowlog.KindStarboard, Channel: l.channel, Message: l.message, Content: msg.Content,
		Users: []snowflake.ID{msg.Author.ID}, Detail: shadowlog.Detail{Stars: stars},
	})
}

// send posts p, which is recorded as rec. The row comes first: a refusal takes it back, a failure that may
// have landed leaves it for search.
func (m *Module) send(ctx context.Context, p *post, rec *posting) (outcome, error) {
	board, at := rec.starboard, rec.at
	started, err := m.db.start(ctx, rec)
	if err != nil || !started {
		m.hourly.giveBack(at)
		return outcome{failed: err != nil}, err
	}
	if !m.posts.store(p.message) { // deleted since it was read
		err = m.drop(ctx, p.message, at)
		return outcome{failed: err != nil, keep: true}, err
	}
	msg, err := call(ctx, func(opt rest.RequestOpt) (*discord.Message, error) {
		return m.rest.CreateMessage(board, p.create(m.locales.ForServer()), opt)
	})
	switch {
	case err == nil:
	case discorderr.Classify(err).Definite(), errors.Is(err, restlimit.ErrNotSent):
		if refusedBy(err) {
			m.refused.Store(uint64(board))
		}
		if dropErr := m.drop(ctx, p.message, at); dropErr != nil {
			return outcome{failed: true, keep: true}, dropErr
		}
		return after("post on the starboard", err)
	default:
		return outcome{failed: true, keep: true}, fmt.Errorf("post on the starboard: %w", err)
	}
	m.refused.Store(0)
	m.log.DebugContext(ctx, "posted on the starboard", slog.Uint64("message", uint64(p.message)), slog.Uint64("post", uint64(msg.ID)))
	if err := m.recordPost(ctx, p.message, msg); err != nil {
		return outcome{failed: true, keep: true}, err
	}
	return outcome{}, nil
}

// recount brings l's post up to date, or has it taken off. One that failed is tried until it works: the
// original may be gone.
func (m *Module) recount(ctx context.Context, l look, r *row) (outcome, error) {
	o, err := m.refresh(ctx, l, r)
	if m.now().Sub(r.at) >= oldPost && !o.again && !o.failed {
		o.rest = restLong
	}
	o.keep = true
	return o, err
}

func (m *Module) refresh(ctx context.Context, l look, r *row) (outcome, error) {
	if _, ok := m.caches.Channel(r.starboard); !ok {
		return m.askStarboard(ctx, l, r)
	}
	if m.access(between{r.starboard, r.place()}).shut() { // checkChannels takes it off, unless it opens again
		return outcome{}, nil
	}
	msg, c, _, err := m.read(ctx, l, r.original)
	if err != nil {
		return after("read a message", err)
	}
	if msg == nil {
		m.decide(ctx, l.message, comesOff, "original deleted or nothing to show")
		return outcome{}, nil
	}
	on := reactionsOn(msg, r.anyEmoji)
	if few(on.total, r.needed) { // Discord's number: a star stays when its giver leaves
		m.decide(ctx, l.message, comesOff, "stars taken back")
		return outcome{}, nil
	}
	return m.follow(ctx, l, r, msg, c, &on)
}

// follow brings the post of l's message, whose reactions are on, up to date. A quote's goes when its original is gone.
func (m *Module) follow(ctx context.Context, l look, r *row, msg *discord.Message, c content, on *reactions) (outcome, error) {
	if there, err := m.credit(ctx, msg, &c); err != nil {
		return after("read a quote's original", err)
	} else if !there {
		m.decide(ctx, l.message, comesOff, "original of the quote deleted")
		return outcome{}, nil
	}
	n, err := m.recounted(ctx, l, r, msg, on)
	if err != nil {
		return after("count stars", err)
	}
	if n.gone {
		if !m.looks.stirred(l.message) { // else the lists may be of different moments: the next look tells
			m.decide(ctx, l.message, comesOff, "reactions taken back")
		}
		return outcome{rest: n.pause}, nil
	}
	o, err := m.edit(ctx, l, r, msg, c, on, &n)
	o.rest = max(o.rest, n.pause)
	return o, err
}

// recount is what a post is to show.
type recount struct {
	stars int
	sum   int64         // reactions.sum of those counted
	pause time.Duration // see givers.pause
	gone  bool          // fewer than half of the people it needed reacted
}

// recounted counts the stars of msg, whose post is r, as far as they may be others than it shows. With any emoji the
// reactions are more than the people: where they could be too few to stay up, who gave them is read until that is
// sure (ADR 0042 §5).
func (m *Module) recounted(ctx context.Context, l look, r *row, msg *discord.Message, on *reactions) (recount, error) {
	out := recount{stars: r.stars, sum: r.counted}
	doubt := r.anyEmoji && few(on.most(), r.needed)
	number := !r.anyEmoji || on.sum(r.stars) != r.counted
	if !number && !doubt {
		return out, nil
	}
	n, err := m.givers(ctx, msg, on, func(n *givers) bool {
		return number && n.numberOpen(r.anyEmoji) || doubt && n.doubtful(r.needed)
	})
	if err != nil {
		return recount{}, err
	}
	out.pause = n.pause(r.anyEmoji)
	out.gone = doubt && few(n.atMost(), r.needed)
	if number {
		out.stars = n.keeping(r.stars)
		out.sum = m.sum(l, on, out.stars)
	}
	return out, nil
}

// sum is what is recorded of on, from which stars were counted at the look l: 0 when the message got or lost a
// reaction meanwhile. The lists may be of different moments then, and the numbers the same as before.
func (m *Module) sum(l look, on *reactions, stars int) int64 {
	if m.looks.stirred(l.message) {
		return 0
	}
	return on.sum(stars)
}

// edit makes l's post show c and n under the emoji given most of on, if it doesn't, and records them.
func (m *Module) edit(ctx context.Context, l look, r *row, msg *discord.Message, c content, on *reactions, n *recount) (outcome, error) {
	of, ok := m.caches.Channel(r.place())
	if !ok || m.access(between{r.starboard, r.place()}).shut() { // it may have changed since
		return outcome{}, nil
	}
	covered := of.Flags().Has(discord.ChannelFlagSpoiler)
	head := on.head(&c, covered, r.shown)
	shown := c.sum(covered, head)
	if !r.anyEmoji {
		n.sum = 0 // counted at every look
	}
	if n.stars == r.stars && shown == r.shown {
		return m.unchanged(ctx, l, r, shown, n.sum)
	}
	if now := m.now(); now.Sub(r.at) >= oldPost && now.Sub(l.edited) < restLong {
		return outcome{again: true, rest: l.edited.Add(restLong).Sub(now)}, nil
	}
	d := m.dressFor(ctx, head, c.text)
	if m.access(between{r.starboard, r.place()}).shut() { // while its emoji were copied
		return outcome{}, nil
	}
	stored := d.stored(shown)
	if n.stars == r.stars && showsSum(r.shown, shown) && !d.mends(r.shown) {
		if d.late {
			stored = r.shown // what the post lacks, which may be less than is missing now
		}
		return m.unchanged(ctx, l, r, stored, n.sum)
	}
	p := m.postFor(l, msg, c, n.stars, covered)
	p.wear(&d)
	return m.update(ctx, l, r, p, stored, n.sum)
}

// unchanged records the checksums shown and counted of l's post r, which shows what it should, if they are others.
func (m *Module) unchanged(ctx context.Context, l look, r *row, shown, counted int64) (outcome, error) {
	if shown == r.shown && counted == r.counted {
		return outcome{}, nil
	}
	err := m.recordShown(ctx, l.message, r.stars, shown, counted)
	return outcome{failed: err != nil}, err
}

// update makes l's post show p, and records that, with the checksums shown and counted.
func (m *Module) update(ctx context.Context, l look, r *row, p *post, shown, counted int64) (outcome, error) {
	post, err := call(ctx, func(opt rest.RequestOpt) (*discord.Message, error) {
		return m.rest.UpdateMessage(r.starboard, r.post, p.update(m.locales.ForServer()), opt)
	})
	switch {
	case err == nil:
	case hasCode(err, rest.JSONErrorCodeUnknownMessage):
		m.decide(ctx, l.message, deletedStaff, "post deleted")
		return outcome{}, nil
	case hasCode(err, rest.JSONErrorCodeUnknownChannel):
		return m.starboardGone(l, r), nil
	case hasCode(err, rest.JSONErrorCodeMaximumEditsToMessagesOlderThan1HourReached):
		return outcome{failed: true}, nil // a 429 of a few seconds: the retry waits longer
	default:
		return after("edit a starboard post", err)
	}
	m.checkScan(ctx, l.message, post)
	err = m.recordShown(ctx, l.message, p.stars, shown, counted)
	return outcome{failed: err != nil, edited: true}, err
}

func (m *Module) recordShown(ctx context.Context, message snowflake.ID, stars int, shown, sum int64) error {
	bk, cancel := m.queue.Bookkeeping(ctx)
	defer cancel()
	return m.db.setShown(bk, message, stars, shown, sum)
}

// askStarboard asks Discord whether r's starboard, which isn't cached, is deleted.
func (m *Module) askStarboard(ctx context.Context, l look, r *row) (outcome, error) {
	_, err := call(ctx, func(opt rest.RequestOpt) ([]discord.Message, error) {
		return m.rest.GetMessages(r.starboard, 0, 0, 0, 1, opt)
	})
	if hasCode(err, rest.JSONErrorCodeUnknownChannel) {
		return m.starboardGone(l, r), nil
	}
	if err != nil {
		return after("read a starboard", err)
	}
	return outcome{}, nil
}

// starboardGone notes that r's starboard is deleted. A message with a new star is looked at again, for the new
// one.
func (m *Module) starboardGone(l look, r *row) outcome {
	if m.posts.channelDeleted(r.starboard) > 0 {
		m.woken.Signal()
	}
	return outcome{again: l.added}
}
