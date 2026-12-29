package starboard

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/starboard/internal/queries"
)

// store is the module's table, for guild.
type store struct {
	pool  *pgxpool.Pool
	guild snowflake.ID
}

// posting is a message whose post is about to be sent.
type posting struct {
	message, channel, parent, author snowflake.ID // parent: a thread's channel, else 0
	original                         snowflake.ID // the message a quote is of, else 0
	starboard                        snowflake.ID
	stars, needed                    int
	anyEmoji                         bool  // any emoji counts
	counted                          int64 // reactions.sum
	shown                            int64
	at                               time.Time
	nonce                            string
}

// row is what the table says of a message.
type row struct {
	channel, parent snowflake.ID
	starboard       snowflake.ID // the channel of its post
	post            snowflake.ID // 0: being sent, or taken off
	stars           int          // as shown
	shown           int64        // dress.stored of what is shown; 0: not known
	needed          int          // when it was posted
	anyEmoji        bool         // any emoji counts, as when it was posted
	counted         int64        // reactions.sum of those last counted, with any; 0: not known
	at              time.Time    // when it was posted
	nonce           string       // what the posting was sent with
	removing        bool         // its post is to be deleted
	blocked         bool         // it is never posted again
	original        snowflake.ID // the message it is a quote of; 0: it is none
}

// place is the channel whose settings the original's go by.
func (r *row) place() snowflake.ID { return cmp.Or(r.parent, r.channel) }

// get is message's row; false when it has none.
func (s *store) get(ctx context.Context, message snowflake.ID) (row, bool, error) {
	r, err := queries.New().Get(ctx, s.pool, db.ID64(message))
	if errors.Is(err, pgx.ErrNoRows) {
		return row{}, false, nil
	}
	if err != nil {
		return row{}, false, fmt.Errorf("read a starboard post: %w", err)
	}
	out := row{
		channel: db.FromDB(r.ChannelID), parent: orNone(r.ParentID), starboard: db.FromDB(r.PostChannelID), post: orNone(r.PostID),
		stars: int(r.Stars), shown: r.Shown, needed: int(r.Needed), counted: r.Counted, at: r.PostedAt, nonce: r.Nonce, removing: r.Removing, blocked: r.Blocked,
		original: orNone(r.OriginalID),
	}
	if r.NeededAny != nil {
		out.needed, out.anyEmoji = int(*r.NeededAny), true
	}
	return out, true, nil
}

// orNone is the ID in id, 0 for none.
func orNone(id *int64) snowflake.ID {
	if id == nil {
		return 0
	}
	return db.FromDB(*id)
}

// start records that p is about to be sent; false when its message has a row, or its quote or original.
func (s *store) start(ctx context.Context, p *posting) (bool, error) {
	author := db.ID64(p.author)
	arg := queries.StartParams{
		GuildID: db.ID64(s.guild), MessageID: db.ID64(p.message), ChannelID: db.ID64(p.channel), AuthorID: &author,
		PostChannelID: db.ID64(p.starboard), PostedAt: p.at, Nonce: p.nonce, Shown: p.shown,
		Stars: int32(p.stars), Needed: int16(p.needed), //nolint:gosec // at most maxShown+1 and maxNeeded
	}
	if p.anyEmoji {
		needed := arg.Needed
		arg.Needed, arg.NeededAny, arg.Counted = 0, &needed, p.counted // see migration 93
	}
	if p.parent != 0 {
		parent := db.ID64(p.parent)
		arg.ParentID = &parent
	}
	if p.original != 0 {
		original := db.ID64(p.original)
		arg.OriginalID = &original
	}
	n, err := queries.New().Start(ctx, s.pool, arg)
	if err != nil {
		return false, fmt.Errorf("record a starboard post: %w", err)
	}
	return n > 0, nil
}

// taken reports whether message, or a quote of it, has a row.
func (s *store) taken(ctx context.Context, message snowflake.ID) (bool, error) {
	taken, err := queries.New().Taken(ctx, s.pool, db.ID64(message))
	if err != nil {
		return false, fmt.Errorf("look for a message or its quote on the starboard: %w", err)
	}
	return taken, nil
}

// posted records message's post.
func (s *store) posted(ctx context.Context, message, post snowflake.ID) error {
	if err := queries.New().Posted(ctx, s.pool, queries.PostedParams{MessageID: db.ID64(message), PostID: db.ID64(post)}); err != nil {
		return fmt.Errorf("record a starboard post's ID: %w", err)
	}
	return nil
}

// drop forgets that message's post was about to be sent: it never landed.
func (s *store) drop(ctx context.Context, message snowflake.ID) error {
	if err := queries.New().Drop(ctx, s.pool, db.ID64(message)); err != nil {
		return fmt.Errorf("drop a starboard post: %w", err)
	}
	return nil
}

// setShown records what message's post shows: its stars, counted from the reactions with the sum counted, and
// content.sum of the rest.
func (s *store) setShown(ctx context.Context, message snowflake.ID, stars int, shown, counted int64) error {
	if err := queries.New().SetShown(ctx, s.pool, queries.SetShownParams{
		MessageID: db.ID64(message), Stars: int32(stars), Shown: shown, Counted: counted, //nolint:gosec // at most maxShown+1
	}); err != nil {
		return fmt.Errorf("record what a starboard post shows: %w", err)
	}
	return nil
}

// listing is a message whose post is up, may be, or is to be deleted.
type listing struct {
	message  snowflake.ID
	at       standing
	removing bool
	closed   time.Time // since when its channel is; zero: it is open
}

func toListing(r queries.ListedRow) listing {
	l := listing{message: db.FromDB(r.MessageID), removing: r.Removing, at: standing{
		channel: db.FromDB(r.ChannelID), parent: orNone(r.ParentID), starboard: db.FromDB(r.PostChannelID), post: orNone(r.PostID), anyEmoji: r.NeededAny != nil, stored: true,
	}}
	if r.ClosedAt != nil {
		l.closed = *r.ClosedAt
	}
	return l
}

// listed are all of them.
func (s *store) listed(ctx context.Context) ([]listing, error) {
	rows, err := queries.New().Listed(ctx, s.pool, db.ID64(s.guild))
	if err != nil {
		return nil, fmt.Errorf("read the starboard's posts: %w", err)
	}
	out := make([]listing, len(rows))
	for i, r := range rows {
		out[i] = toListing(r)
	}
	return out, nil
}

// removing are those whose post is to be deleted.
func (s *store) removing(ctx context.Context) ([]listing, error) {
	rows, err := queries.New().Removing(ctx, s.pool, db.ID64(s.guild))
	if err != nil {
		return nil, fmt.Errorf("read the starboard posts to delete: %w", err)
	}
	out := make([]listing, len(rows))
	for i, r := range rows {
		out[i] = toListing(queries.ListedRow(r))
	}
	return out, nil
}

// setClosed records since when the channel of messages is closed; zero: it is open.
func (s *store) setClosed(ctx context.Context, messages []snowflake.ID, since time.Time) error {
	arg := queries.SetClosedParams{Messages: ids64(messages)}
	if !since.IsZero() {
		arg.At = &since
	}
	if err := queries.New().SetClosed(ctx, s.pool, arg); err != nil {
		return fmt.Errorf("record closed channels: %w", err)
	}
	return nil
}

// mark records that the posts of messages are to be deleted; forGood: and that they are never posted again.
func (s *store) mark(ctx context.Context, messages []snowflake.ID, forGood bool) error {
	if err := queries.New().Mark(ctx, s.pool, queries.MarkParams{Messages: ids64(messages), ForGood: forGood}); err != nil {
		return fmt.Errorf("mark starboard posts to delete: %w", err)
	}
	return nil
}

// block keeps messages off the starboard for good: staff deleted their posts.
func (s *store) block(ctx context.Context, messages []snowflake.ID) error {
	if err := queries.New().Block(ctx, s.pool, ids64(messages)); err != nil {
		return fmt.Errorf("keep messages off the starboard: %w", err)
	}
	return nil
}

// settle records that the posts of messages are gone. They can be posted again but for those marked for good.
func (s *store) settle(ctx context.Context, messages []snowflake.ID) error {
	ids := ids64(messages)
	if err := queries.New().SettleBlocked(ctx, s.pool, ids); err != nil {
		return fmt.Errorf("record deleted starboard posts: %w", err)
	}
	if err := queries.New().SettleRest(ctx, s.pool, ids); err != nil {
		return fmt.Errorf("forget deleted starboard posts: %w", err)
	}
	return nil
}

func ids64(ids []snowflake.ID) []int64 {
	out := make([]int64, len(ids))
	for i, id := range ids {
		out[i] = db.ID64(id)
	}
	return out
}

// postedSince is when each post after since was made, oldest first.
func (s *store) postedSince(ctx context.Context, since time.Time) ([]time.Time, error) {
	out, err := queries.New().PostedSince(ctx, s.pool, queries.PostedSinceParams{GuildID: db.ID64(s.guild), PostedAt: since})
	if err != nil {
		return nil, fmt.Errorf("read recent starboard posts: %w", err)
	}
	return out, nil
}

// up is how many posts are up.
func (s *store) up(ctx context.Context) (int64, error) {
	n, err := queries.New().Up(ctx, s.pool, db.ID64(s.guild))
	if err != nil {
		return 0, fmt.Errorf("count starboard posts: %w", err)
	}
	return n, nil
}

// expire deletes the rows of messages taken off that were sent before before.
func (s *store) expire(ctx context.Context, before time.Time) error {
	if err := queries.New().Expire(ctx, s.pool, queries.ExpireParams{GuildID: db.ID64(s.guild), Before: db.ID64(snowflake.New(before))}); err != nil {
		return fmt.Errorf("delete old starboard rows: %w", err)
	}
	return nil
}

// DeleteMember takes the messages of member off the starboard for good, and forgets now whose they were
// (ADR 0013 §18). The posts themselves go when the module deletes those marked.
func DeleteMember(ctx context.Context, q db.DBTX, member snowflake.ID) error {
	id := db.ID64(member)
	if err := queries.New().EraseAuthor(ctx, q, &id); err != nil {
		return fmt.Errorf("delete a member's starboard posts: %w", err)
	}
	return nil
}
