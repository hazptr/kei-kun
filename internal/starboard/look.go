package starboard

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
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
	// minMembership is how long a member must have been here for their star to count.
	minMembership = 24 * time.Hour
	// pageSize is how many of those who reacted one request answers, maxPages how many are asked for of
	// one kind of reaction: past them the others don't count.
	pageSize = 100
	maxPages = 20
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
	out := source{starboard: board, needed: s.Needed, covered: of.Flags().Has(discord.ChannelFlagSpoiler)}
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
		m.posts.watch(l.message, l.channel, src.parent, src.starboard.ID())
		defer m.posts.unwatch(l.message)
	}
	msg, c, err := m.read(ctx, l)
	if msg == nil {
		if err != nil {
			return after("read a message", err)
		}
		return outcome{}, nil
	}
	if starsOn(msg).Count < src.needed {
		return outcome{}, nil
	}
	n, err := m.count(ctx, msg)
	if err != nil {
		return after("count stars", err)
	}
	stars := n.stars
	if src, ok = m.allowed(l); !ok || stars < src.needed { // it may have changed since
		return outcome{}, nil
	}
	now := m.now().Truncate(time.Microsecond) // as the row has it
	if !m.hourly.take(now) {
		m.log.InfoContext(ctx, "starboard: hourly limit reached", slog.Uint64("message", uint64(l.message)))
		return outcome{}, nil
	}
	if m.inShadow {
		m.record(ctx, l, msg, stars, now)
		return outcome{}, nil
	}
	p := m.postFor(l, msg, c, stars, src.covered)
	p.nonce = cmp.Or(nonce, newNonce(l.message, now))
	return m.send(ctx, &src, p, msg.Author.ID, now)
}

// read is l's message and what of it can be shown; nil when it is gone or nothing can.
func (m *Module) read(ctx context.Context, l look) (*discord.Message, content, error) {
	msg, err := call(ctx, func(opt rest.RequestOpt) (*discord.Message, error) {
		return m.rest.GetMessage(l.channel, l.message, opt)
	})
	if hasCode(err, rest.JSONErrorCodeUnknownMessage) || hasCode(err, rest.JSONErrorCodeUnknownChannel) {
		return nil, content{}, nil
	}
	if err != nil {
		return nil, content{}, err
	}
	c, why := contentOf(msg)
	if why == unshownBlank {
		m.log.DebugContext(ctx, "message without content", slog.Uint64("message", uint64(l.message)))
		return nil, content{}, errBlank
	}
	if why != "" {
		m.log.DebugContext(ctx, "message not for the starboard", slog.Uint64("message", uint64(l.message)), slog.String("reason", string(why)))
		return nil, content{}, nil
	}
	return msg, c, nil
}

func (m *Module) postFor(l look, msg *discord.Message, c content, stars int, covered bool) *post {
	var member *discord.Member
	if mem, ok := m.caches.Member(m.guild, msg.Author.ID); ok {
		member = &mem
	}
	return &post{
		guild: m.guild, channel: l.channel, message: l.message, at: l.message.Time(), stars: stars,
		name: authorName(msg.Author, member), content: c, covered: covered,
	}
}

// record keeps what would have been posted, once a message.
func (m *Module) record(ctx context.Context, l look, msg *discord.Message, stars int, now time.Time) {
	if !m.recorded.add(l.message, now) {
		return
	}
	m.log.InfoContext(ctx, "would post on the starboard", slog.Uint64("message", uint64(l.message)), slog.Int("stars", stars))
	m.would.Record(ctx, shadowlog.Entry{
		Kind: shadowlog.KindStarboard, Channel: l.channel, Message: l.message, Content: msg.Content,
		Users: []snowflake.ID{msg.Author.ID}, Detail: shadowlog.Detail{Stars: stars},
	})
}

// send posts p on src's starboard. The row comes first: a refusal takes it back, a failure that may have
// landed leaves it for find.
func (m *Module) send(ctx context.Context, src *source, p *post, author snowflake.ID, at time.Time) (outcome, error) {
	board := src.starboard.ID()
	started, err := m.db.start(ctx, &posting{
		message: p.message, channel: p.channel, parent: src.parent, author: author, starboard: board, stars: p.stars, needed: src.needed, at: at,
		nonce: p.nonce, shown: p.content.sum(p.covered),
	})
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
	msg, c, err := m.read(ctx, l)
	if err != nil {
		return after("read a message", err)
	}
	if msg == nil {
		m.decide(ctx, l.message, comesOff, "original deleted or nothing to show")
		return outcome{}, nil
	}
	if starsOn(msg).Count*2 < r.needed { // Discord's number: a star stays when its giver leaves
		m.decide(ctx, l.message, comesOff, "stars taken back")
		return outcome{}, nil
	}
	n, err := m.count(ctx, msg)
	if err != nil {
		return after("count stars", err)
	}
	return m.edit(ctx, l, r, msg, c, n.keeping(r.stars))
}

// edit makes l's post show c and stars, if it doesn't.
func (m *Module) edit(ctx context.Context, l look, r *row, msg *discord.Message, c content, stars int) (outcome, error) {
	of, ok := m.caches.Channel(r.place())
	if !ok || m.access(between{r.starboard, r.place()}).shut() { // it may have changed since
		return outcome{}, nil
	}
	p := m.postFor(l, msg, c, stars, of.Flags().Has(discord.ChannelFlagSpoiler))
	shown := c.sum(p.covered)
	if stars == r.stars && shown == r.shown {
		return outcome{}, nil
	}
	if now := m.now(); now.Sub(r.at) >= oldPost && now.Sub(l.edited) < restLong {
		return outcome{again: true, rest: l.edited.Add(restLong).Sub(now)}, nil
	}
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
	bk, cancel := m.queue.Bookkeeping(ctx)
	defer cancel()
	err = m.db.setShown(bk, l.message, stars, shown)
	return outcome{failed: err != nil, edited: true}, err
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

// starsOn is how many stars msg has, normal and super ones, whoever gave them.
func starsOn(msg *discord.Message) discord.MessageReaction {
	for i := range msg.Reactions {
		if r := &msg.Reactions[i]; r.Emoji.ID == 0 && r.Emoji.Name == star {
			return *r
		}
	}
	return discord.MessageReaction{}
}

// counted is how many stars a message has.
type counted struct {
	stars int  // that count; past maxShown one more
	left  int  // of who isn't a member any more
	all   bool // false: there may be more, past maxPages
}

// keeping is the number for a post that shows shown: who left doesn't lower it, nor raise it.
func (c counted) keeping(shown int) int {
	if !c.all {
		return max(c.stars, shown)
	}
	return max(c.stars, min(shown, c.stars+c.left))
}

// count counts the stars of msg: one a member, whichever kind they gave, none by its author, a bot, who left
// or who joined within minMembership. It fails with errNotCached when who left can't be told.
func (m *Module) count(ctx context.Context, msg *discord.Message) (counted, error) {
	given, gone := map[snowflake.ID]bool{}, map[snowflake.ID]bool{}
	of, all := starsOn(msg).CountDetails, true
	for _, kind := range []struct {
		typ discord.MessageReactionType
		n   int
	}{{discord.MessageReactionTypeNormal, of.Normal}, {discord.MessageReactionTypeBurst, of.Burst}} {
		if kind.n == 0 || len(given) > maxShown {
			continue
		}
		whole, err := m.givers(ctx, msg, kind.typ, given, gone)
		if err != nil {
			return counted{}, err
		}
		all = all && whole
	}
	if !m.ready() { // lost while the stars were read
		return counted{}, errNotCached
	}
	return counted{stars: min(len(given), maxShown+1), left: len(gone), all: all}, nil
}

// givers adds to given those whose star of the kind typ on msg counts, until there are more than maxShown, and
// to gone those who left. It reports whether it saw enough: all of them, or that many.
func (m *Module) givers(ctx context.Context, msg *discord.Message, typ discord.MessageReactionType, given, gone map[snowflake.ID]bool) (bool, error) {
	var last snowflake.ID
	for range maxPages {
		users, err := call(ctx, func(opt rest.RequestOpt) ([]discord.User, error) {
			from := int(last) //nolint:gosec // a snowflake fits a signed 64-bit integer
			return m.rest.GetReactions(msg.ChannelID, msg.ID, url.PathEscape(star), typ, from, pageSize, opt)
		})
		if err != nil {
			return false, err
		}
		for i := range users {
			last = max(last, users[i].ID)
			switch u := &users[i]; {
			case u.Bot || u.System || u.ID == msg.Author.ID:
			case !m.isMember(u.ID):
				gone[u.ID] = true
			case m.counts(u.ID):
				given[u.ID] = true
			}
		}
		if len(users) < pageSize || len(given) > maxShown {
			return true, nil
		}
	}
	return false, nil
}

func (m *Module) isMember(user snowflake.ID) bool {
	_, ok := m.caches.Member(m.guild, user)
	return ok
}

// counts reports whether a star of member counts: not in their first day.
func (m *Module) counts(member snowflake.ID) bool {
	mem, ok := m.caches.Member(m.guild, member)
	return ok && mem.JoinedAt != nil && m.now().Sub(*mem.JoinedAt) >= minMembership
}
