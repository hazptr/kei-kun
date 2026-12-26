package starboard

import (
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
	starboard                        snowflake.ID
	stars, needed                    int
	at                               time.Time
	nonce                            string
}

// row is what the table says of a message.
type row struct {
	starboard snowflake.ID // the channel of its post
	post      snowflake.ID // 0: being sent, or taken off
	stars     int          // as shown
	at        time.Time    // when it was posted
	nonce     string       // what the posting was sent with
	// off: its post is taken off or about to be, and it is never posted again.
	off bool
}

// get is message's row; false when it has none.
func (s *store) get(ctx context.Context, message snowflake.ID) (row, bool, error) {
	r, err := queries.New().Get(ctx, s.pool, db.ID64(message))
	if errors.Is(err, pgx.ErrNoRows) {
		return row{}, false, nil
	}
	if err != nil {
		return row{}, false, fmt.Errorf("read a starboard post: %w", err)
	}
	out := row{starboard: db.FromDB(r.PostChannelID), stars: int(r.Stars), at: r.PostedAt, nonce: r.Nonce, off: r.Blocked || r.Removing}
	if r.PostID != nil {
		out.post = db.FromDB(*r.PostID)
	}
	return out, true, nil
}

// start records that p is about to be sent; false when its message has a row.
func (s *store) start(ctx context.Context, p *posting) (bool, error) {
	author := db.ID64(p.author)
	arg := queries.StartParams{
		GuildID: db.ID64(s.guild), MessageID: db.ID64(p.message), ChannelID: db.ID64(p.channel), AuthorID: &author,
		PostChannelID: db.ID64(p.starboard), PostedAt: p.at, Nonce: p.nonce,
		Stars: int32(p.stars), Needed: int16(p.needed), //nolint:gosec // at most maxShown+1 and maxNeeded
	}
	if p.parent != 0 {
		parent := db.ID64(p.parent)
		arg.ParentID = &parent
	}
	n, err := queries.New().Start(ctx, s.pool, arg)
	if err != nil {
		return false, fmt.Errorf("record a starboard post: %w", err)
	}
	return n > 0, nil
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

// setStars records the stars message's post shows.
func (s *store) setStars(ctx context.Context, message snowflake.ID, stars int) error {
	if err := queries.New().SetStars(ctx, s.pool, queries.SetStarsParams{
		MessageID: db.ID64(message), Stars: int32(stars), //nolint:gosec // at most maxShown+1
	}); err != nil {
		return fmt.Errorf("record a starboard post's stars: %w", err)
	}
	return nil
}

// block keeps message off the starboard for good: staff deleted its post.
func (s *store) block(ctx context.Context, message, post snowflake.ID) error {
	if err := queries.New().Block(ctx, s.pool, queries.BlockParams{MessageID: db.ID64(message), PostID: db.ID64(post)}); err != nil {
		return fmt.Errorf("take a message off the starboard: %w", err)
	}
	return nil
}

// open are the messages whose post may have been sent or not, with their channels.
func (s *store) open(ctx context.Context) (map[snowflake.ID]snowflake.ID, error) {
	rows, err := queries.New().Open(ctx, s.pool, db.ID64(s.guild))
	if err != nil {
		return nil, fmt.Errorf("read open starboard posts: %w", err)
	}
	out := make(map[snowflake.ID]snowflake.ID, len(rows))
	for _, r := range rows {
		out[db.FromDB(r.MessageID)] = db.FromDB(r.ChannelID)
	}
	return out, nil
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
