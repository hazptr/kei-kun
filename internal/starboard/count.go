package starboard

import (
	"cmp"
	"context"
	"fmt"
	"hash/fnv"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discorderr"
)

// How many members gave a message a star (ADR 0042 §1): one a member, whatever they reacted with and however often.
// Discord says how many reactions of each kind a message has, and lists who gave one kind, 100 a request.

const (
	// minMembership is how long a member must have been here for their star to count.
	minMembership = 24 * time.Hour
	// pageSize is how many of those who reacted one request answers, maxPages how many are asked for of
	// one kind of reaction: past them the others don't count.
	pageSize = 100
	maxPages = 20
	// maxReads is the most requests of one look for who reacted: a message has at most 20 emoji, normal and super.
	// With any emoji only maxNumberReads of them are for the number shown, the longest lists first.
	maxReads       = 2 * maxPages
	maxNumberReads = 20
	// readPause is how much longer a message rests for each of them, with any emoji.
	readPause = 10 * time.Second
)

// few reports whether n stars are too few for a post that needed needed to stay up: under half.
func few(n, needed int) bool { return n*2 < needed }

// kind is one kind of reaction to a message, and how many Discord says gave it.
type kind struct {
	emoji string // as Discord's API names it
	typ   discord.MessageReactionType
	n     int
}

// reactions are those to a message that count.
type reactions struct {
	kinds []kind  // the most given first
	total int     // of all: at least as many as the people who gave them
	first []emoji // the emoji given most, normal and super together; several of the same number in Discord's order
}

// reactionsOn are msg's: with any emoji, or the stars alone.
func reactionsOn(msg *discord.Message, anyEmoji bool) reactions {
	var out reactions
	most := 0
	for i := range msg.Reactions {
		r := &msg.Reactions[i]
		if !anyEmoji && (r.Emoji.ID != 0 || r.Emoji.Name != star) {
			continue
		}
		name := r.Emoji.Name // not disgo's Emoji.Reaction, which gives a Unicode emoji an ID
		if r.Emoji.ID != 0 { // Discord goes by the ID: one deleted from its server has no name
			name = cmp.Or(name, "_") + ":" + r.Emoji.ID.String()
		}
		super := r.CountDetails.Burst
		normal := max(r.CountDetails.Normal, r.Count-super)
		if n := normal + super; n > 0 && n >= most {
			if n > most {
				most, out.first = n, nil
			}
			out.first = append(out.first, emoji{id: r.Emoji.ID, name: cmp.Or(r.Emoji.Name, "emoji")})
		}
		for _, k := range []kind{{name, discord.MessageReactionTypeNormal, normal}, {name, discord.MessageReactionTypeBurst, super}} {
			if k.n > 0 {
				out.kinds = append(out.kinds, k)
				out.total += k.n
			}
		}
	}
	slices.SortFunc(out.kinds, func(a, b kind) int {
		return cmp.Or(cmp.Compare(b.n, a.n), cmp.Compare(a.emoji, b.emoji), cmp.Compare(a.typ, b.typ))
	})
	return out
}

// head is the emoji for a post that shows c, of which shown is stored: the one given most. Of several given as often it is
// the one the post has, so that a tie changes nothing, else ⭐, else the first.
func (r *reactions) head(c *content, covered bool, shown int64) emoji {
	for _, e := range r.first {
		if showsSum(shown, c.sum(covered, e)) {
			return e
		}
	}
	if only := (emoji{name: star}); len(r.first) == 0 || slices.ContainsFunc(r.first, only.is) {
		return only
	}
	return r.first[0]
}

// most is how many gave the kind given most: at most as many as the people who reacted.
func (r *reactions) most() int {
	if len(r.kinds) == 0 {
		return 0
	}
	return r.kinds[0].n
}

// sum is a checksum of Discord's numbers and the stars counted from them: with the same of both there is nothing to
// count anew. A version that counts ⭐ alone changes the stars. Never 0.
func (r *reactions) sum(stars int) int64 {
	h := fnv.New64a()
	_, _ = fmt.Fprintf(h, "%+v %d", r.kinds, stars) // a hash takes every write
	return int64(h.Sum64() | 1)                     //nolint:gosec // a pattern of bits
}

// givers are those read of who reacted to a message.
type givers struct {
	seen  map[snowflake.ID]struct{} // all of them, whoever they are
	count map[snowflake.ID]struct{} // whose star counts
	gone  map[snowflake.ID]struct{} // who isn't a member any more
	// unread is how many of Discord's numbers no list read accounts for: as many more people at most.
	unread int
	whole  bool // every list was read to its end
	reads  int
}

// stars is how many stars count; past maxShown one more.
func (n *givers) stars() int { return min(len(n.count), maxShown+1) }

// atMost is how many people reacted at most, members or not.
func (n *givers) atMost() int { return len(n.seen) + n.unread }

// doubtful reports whether those read don't say yet if fewer than half of needed reacted.
func (n *givers) doubtful(needed int) bool {
	return few(len(n.seen), needed) && !few(n.atMost(), needed)
}

// numberOpen reports whether reading on can still change the number shown, and may.
func (n *givers) numberOpen(anyEmoji bool) bool {
	return len(n.count) <= maxShown && (!anyEmoji || n.reads < maxNumberReads)
}

// keeping is the number for a post that shows shown: who left doesn't lower it, nor raise it.
func (n *givers) keeping(shown int) int {
	stars := n.stars()
	if !n.whole && stars <= maxShown { // there may be more
		return max(stars, shown)
	}
	return max(stars, min(shown, stars+len(n.gone)))
}

// pause is how long a message rests after these were read, so that one with many emoji doesn't cost as many
// requests every restFor; 0: as any other.
func (n *givers) pause(anyEmoji bool) time.Duration {
	if pause := time.Duration(n.reads) * readPause; anyEmoji && pause > restFor {
		return pause
	}
	return 0
}

// givers reads who gave on, the reactions to msg, for as long as more says. A star counts but for that of msg's
// author, a bot, who left or who joined within minMembership. It fails with errNotCached when who left can't be
// told.
func (m *Module) givers(ctx context.Context, msg *discord.Message, on *reactions, more func(*givers) bool) (*givers, error) {
	n := &givers{seen: map[snowflake.ID]struct{}{}, count: map[snowflake.ID]struct{}{}, gone: map[snowflake.ID]struct{}{}, unread: on.total, whole: true}
	for _, k := range on.kinds {
		if err := m.giversOf(ctx, msg, k, n, more); err != nil {
			return nil, err
		}
	}
	if !m.ready() { // lost while they were read
		return nil, errNotCached
	}
	return n, nil
}

// giversOf adds those who gave k to n.
func (m *Module) giversOf(ctx context.Context, msg *discord.Message, k kind, n *givers, more func(*givers) bool) error {
	var last snowflake.ID
	for page, left := 0, k.n; left > 0; page++ {
		if page == maxPages || n.reads == maxReads || !more(n) {
			n.whole = false
			return nil
		}
		n.reads++
		users, err := call(ctx, func(opt rest.RequestOpt) ([]discord.User, error) {
			from := int(last) //nolint:gosec // a snowflake fits a signed 64-bit integer
			return m.rest.GetReactions(msg.ChannelID, msg.ID, url.PathEscape(k.emoji), k.typ, from, pageSize, opt)
		})
		if discorderr.Classify(err).Status == http.StatusBadRequest { // the emoji is refused: no word on who gave it
			n.whole = false
			m.log.DebugContext(ctx, "reactions refused", slog.Uint64("message", uint64(msg.ID)), slog.String("emoji", k.emoji), slog.Any("err", err))
			return nil
		}
		if err != nil {
			return err
		}
		for i := range users {
			last = max(last, users[i].ID)
			m.addGiver(n, msg, &users[i])
		}
		got := min(len(users), left)
		left -= got
		n.unread -= got
		if len(users) < pageSize {
			return nil
		}
	}
	return nil
}

func (m *Module) addGiver(n *givers, msg *discord.Message, u *discord.User) {
	n.seen[u.ID] = struct{}{}
	if u.Bot || u.System || u.ID == msg.Author.ID {
		return
	}
	mem, ok := m.caches.Member(m.guild, u.ID)
	switch {
	case !ok:
		n.gone[u.ID] = struct{}{}
	case mem.JoinedAt != nil && m.now().Sub(*mem.JoinedAt) >= minMembership:
		n.count[u.ID] = struct{}{}
	}
}
