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
// posts it, or brings its post's count up to date. A post is recorded before it is sent, so that one whose
// answer was lost is found instead of sent again.

const (
	// minMembership is how long a member must have been here for their star to count.
	minMembership = 24 * time.Hour
	// pageSize is how many of those who reacted one request answers, maxPages how many are asked for of
	// one kind of reaction: past them the others don't count.
	pageSize = 100
	maxPages = 20
	// scan is how many of the starboard's last messages are searched for a post that may have landed.
	scan = 100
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

// after is how a look ends that failed with err: what may pass is tried again, a refusal isn't.
func after(what string, err error) (outcome, error) {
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
	case r.off || m.inShadow: // Shadow leaves the posts of an earlier run as they are
		return outcome{}, nil
	case r.post != 0:
		return m.recount(ctx, l, &r)
	}
	found, err := m.find(ctx, l, &r)
	if err != nil {
		return outcome{failed: true, keep: true}, err
	}
	if !found { // the same nonce: Discord may still have the post, and answers with it then
		return m.consider(ctx, l, r.nonce)
	}
	return m.recount(ctx, l, &r)
}

// find looks for the post of a message whose post may have been sent: found, it is recorded; else it never
// landed, and the row goes. Only Discord says that the starboard is deleted: one that isn't cached may be
// there.
func (m *Module) find(ctx context.Context, l look, r *row) (bool, error) {
	if ch, ok := m.caches.Channel(r.starboard); ok {
		if missing := m.missing(ch, discord.PermissionViewChannel|readHistory); len(missing) > 0 {
			return false, fmt.Errorf("look for a post in %d: missing %v", r.starboard, missing)
		}
	}
	msgs, err := call(ctx, func(opt rest.RequestOpt) ([]discord.Message, error) {
		return m.rest.GetMessages(r.starboard, 0, 0, 0, scan, opt)
	})
	if hasCode(err, rest.JSONErrorCodeUnknownChannel) { // and its posts with it
		return false, m.drop(ctx, l.message, r.at)
	}
	if err != nil {
		return false, fmt.Errorf("look for a post in %d: %w", r.starboard, err)
	}
	link := discord.MessageURL(m.guild, l.channel, l.message)
	i := slices.IndexFunc(msgs, func(msg discord.Message) bool { return postOf(&msg, m.self.ID(), link) })
	if i < 0 {
		return false, m.drop(ctx, l.message, r.at)
	}
	m.log.InfoContext(ctx, "starboard post found", slog.Uint64("message", uint64(l.message)), slog.Uint64("post", uint64(msgs[i].ID)))
	r.post = msgs[i].ID
	return true, m.recordPost(ctx, l.message, r.post)
}

// drop forgets the post of message begun at at, which never landed, and gives its place in the hour back.
func (m *Module) drop(ctx context.Context, message snowflake.ID, at time.Time) error {
	bk, cancel := m.queue.Bookkeeping(ctx)
	defer cancel()
	if err := m.db.drop(bk, message); err != nil {
		return err
	}
	m.hourly.giveBack(at)
	return nil
}

func (m *Module) recordPost(ctx context.Context, message, post snowflake.ID) error {
	bk, cancel := m.queue.Bookkeeping(ctx)
	defer cancel()
	return m.db.posted(bk, message, post)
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
	stars, err := m.count(ctx, msg)
	if err != nil {
		return after("count stars", err)
	}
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
		nonce: p.nonce,
	})
	if err != nil || !started {
		m.hourly.giveBack(at)
		return outcome{failed: err != nil}, err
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
	if err := m.recordPost(ctx, p.message, msg.ID); err != nil {
		return outcome{failed: true, keep: true}, err
	}
	return outcome{}, nil
}

// recount brings the count of l's post up to date. A message that couldn't be posted now keeps its post as
// it is.
func (m *Module) recount(ctx context.Context, l look, r *row) (outcome, error) {
	o, err := m.refresh(ctx, l, r)
	if m.now().Sub(r.at) >= oldPost {
		o.rest = restLong
	}
	return o, err
}

func (m *Module) refresh(ctx context.Context, l look, r *row) (outcome, error) {
	board, ok := m.caches.Channel(r.starboard)
	ch, here := m.caches.Channel(l.channel)
	if !ok || !here || refused(m.caches, board, ch) != "" {
		return outcome{}, nil
	}
	of, _ := place(m.caches, ch)
	msg, c, err := m.read(ctx, l)
	if err != nil {
		return after("read a message", err)
	}
	if msg == nil {
		return outcome{}, nil
	}
	stars, err := m.count(ctx, msg)
	if err != nil {
		return after("count stars", err)
	}
	if stars == r.stars {
		return outcome{}, nil
	}
	p := m.postFor(l, msg, c, stars, of.Flags().Has(discord.ChannelFlagSpoiler))
	_, err = call(ctx, func(opt rest.RequestOpt) (*discord.Message, error) {
		return m.rest.UpdateMessage(r.starboard, r.post, p.update(m.locales.ForServer()), opt)
	})
	bk, cancel := m.queue.Bookkeeping(ctx)
	defer cancel()
	switch {
	case err == nil:
		err = m.db.setStars(bk, l.message, stars)
		return outcome{failed: err != nil}, err
	case hasCode(err, rest.JSONErrorCodeUnknownMessage): // staff deleted it
		err = m.db.block(bk, l.message, r.post)
		return outcome{failed: err != nil}, err
	case hasCode(err, rest.JSONErrorCodeMaximumEditsToMessagesOlderThan1HourReached):
		return outcome{rest: restLong, failed: true}, nil
	}
	return after("edit a starboard post", err)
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

// count is how many stars of msg count: one a member, whichever kind they gave, none by its author, a bot,
// who left or who joined within minMembership. Past maxShown it is one more. It fails with errNotCached
// when who left can't be told.
func (m *Module) count(ctx context.Context, msg *discord.Message) (int, error) {
	given := map[snowflake.ID]bool{}
	n := starsOn(msg).CountDetails
	if n.Normal > 0 {
		if err := m.givers(ctx, msg, discord.MessageReactionTypeNormal, given); err != nil {
			return 0, err
		}
	}
	if n.Burst > 0 && len(given) <= maxShown {
		if err := m.givers(ctx, msg, discord.MessageReactionTypeBurst, given); err != nil {
			return 0, err
		}
	}
	if !m.ready() { // lost while the stars were read
		return 0, errNotCached
	}
	return min(len(given), maxShown+1), nil
}

// givers adds to given those whose star of the kind typ on msg counts, until there are more than maxShown.
func (m *Module) givers(ctx context.Context, msg *discord.Message, typ discord.MessageReactionType, given map[snowflake.ID]bool) error {
	var last snowflake.ID
	for range maxPages {
		users, err := call(ctx, func(opt rest.RequestOpt) ([]discord.User, error) {
			from := int(last) //nolint:gosec // a snowflake fits a signed 64-bit integer
			return m.rest.GetReactions(msg.ChannelID, msg.ID, url.PathEscape(star), typ, from, pageSize, opt)
		})
		if err != nil {
			return err
		}
		for i := range users {
			last = max(last, users[i].ID)
			if m.counts(&users[i], msg.Author.ID) {
				given[users[i].ID] = true
			}
		}
		if len(users) < pageSize || len(given) > maxShown {
			return nil
		}
	}
	return nil
}

// counts reports whether a star of u on a message of author counts.
func (m *Module) counts(u *discord.User, author snowflake.ID) bool {
	if u.Bot || u.System || u.ID == author {
		return false
	}
	mem, ok := m.caches.Member(m.guild, u.ID)
	return ok && mem.JoinedAt != nil && m.now().Sub(*mem.JoinedAt) >= minMembership
}
