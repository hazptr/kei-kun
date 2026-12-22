package sticky

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/sticky/internal/queries"
)

// The module's statements on stickies, each on the db.DBTX it is given.

// stored is a row as read.
type stored struct {
	definition
	posted posted
}

func fromRow(r *queries.AllStickiesRow) stored {
	s := stored{
		definition: definition{
			fields: fields{
				body:  body{Embed: reply.DecodeEmbed(r.Embed)},
				quiet: time.Duration(r.QuietSeconds) * time.Second, every: int(r.EveryMessages), enabled: r.Enabled,
			},
			channel: db.FromDB(r.ChannelID), deleted: r.Deleted,
			createdBy: fromID(r.CreatedBy), updatedBy: fromID(r.UpdatedBy), createdAt: r.CreatedAt, updatedAt: r.UpdatedAt,
		},
		posted: posted{shown: r.Shown, match: r.PostingMatch},
	}
	if r.Content != nil {
		s.body.Content = *r.Content
	}
	s.sum = s.body.sum()
	for _, c := range []struct {
		to   *snowflake.ID
		from *int64
	}{{&s.posted.message, r.LastMessageID}, {&s.posted.old, r.OldMessageID}, {&s.posted.after, r.PostingAfter}} {
		if c.from != nil {
			*c.to = db.FromDB(*c.from)
		}
	}
	if r.PostedAt != nil {
		s.posted.at = *r.PostedAt
	}
	return s
}

// allStickies reads every sticky of the server, by channel.
func allStickies(ctx context.Context, q db.DBTX, guild snowflake.ID) ([]stored, error) {
	rows, err := queries.New().AllStickies(ctx, q, db.ID64(guild))
	if err != nil {
		return nil, fmt.Errorf("read stickies: %w", err)
	}
	out := make([]stored, len(rows))
	for i := range rows {
		out[i] = fromRow(&rows[i])
	}
	return out, nil
}

// columns are a body as stored: one of the two is NULL.
func (b body) columns() (content *string, embed []byte, err error) {
	if b.Embed == nil {
		return &b.Content, nil, nil
	}
	embed, err = reply.EncodeEmbed(b.Embed)
	if err != nil {
		return nil, nil, fmt.Errorf("sticky: %w", err)
	}
	return nil, embed, nil
}

// createSticky inserts f for channel, made by by; ok is false when the channel has a sticky.
func createSticky(ctx context.Context, q db.DBTX, guild, channel, by snowflake.ID, f *fields) (stored, bool, error) {
	content, embed, err := f.body.columns()
	if err != nil {
		return stored{}, false, err
	}
	r, err := queries.New().CreateSticky(ctx, q, queries.CreateStickyParams{
		GuildID: db.ID64(guild), ChannelID: db.ID64(channel), Content: content, Embed: embed, QuietSeconds: seconds(f.quiet),
		EveryMessages: int32(f.every), //nolint:gosec // checked: at most MaxEvery
		Enabled:       f.enabled, CreatedBy: db.ID64(by),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return stored{}, false, nil
	}
	if err != nil {
		return stored{}, false, fmt.Errorf("create sticky in %d: %w", channel, err)
	}
	row := queries.AllStickiesRow(r)
	return fromRow(&row), true, nil
}

// updateSticky replaces the fields of channel's sticky with f, changed by by; ok is false without
// one.
func updateSticky(ctx context.Context, q db.DBTX, guild, channel, by snowflake.ID, f *fields) (stored, bool, error) {
	content, embed, err := f.body.columns()
	if err != nil {
		return stored{}, false, err
	}
	r, err := queries.New().UpdateSticky(ctx, q, queries.UpdateStickyParams{
		GuildID: db.ID64(guild), ChannelID: db.ID64(channel), Content: content, Embed: embed, QuietSeconds: seconds(f.quiet),
		EveryMessages: int32(f.every), //nolint:gosec // checked: at most MaxEvery
		Enabled:       f.enabled, UpdatedBy: db.ID64(by),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return stored{}, false, nil
	}
	if err != nil {
		return stored{}, false, fmt.Errorf("update sticky in %d: %w", channel, err)
	}
	row := queries.AllStickiesRow(r)
	return fromRow(&row), true, nil
}

// lockSticky reads channel's sticky, its row locked for an edit; ok is false without one.
func lockSticky(ctx context.Context, q db.DBTX, guild, channel snowflake.ID) (stored, bool, error) {
	r, err := queries.New().LockSticky(ctx, q, queries.LockStickyParams{GuildID: db.ID64(guild), ChannelID: db.ID64(channel)})
	if errors.Is(err, pgx.ErrNoRows) {
		return stored{}, false, nil
	}
	if err != nil {
		return stored{}, false, fmt.Errorf("read sticky in %d: %w", channel, err)
	}
	row := queries.AllStickiesRow(r)
	return fromRow(&row), true, nil
}

// countStickies is how many stickies the server has, deleted ones aside.
func countStickies(ctx context.Context, q db.DBTX, guild snowflake.ID) (int64, error) {
	n, err := queries.New().CountStickies(ctx, q, db.ID64(guild))
	if err != nil {
		return 0, fmt.Errorf("count stickies: %w", err)
	}
	return n, nil
}

// markDeleted marks channel's sticky deleted; ok is false without one.
func markDeleted(ctx context.Context, q db.DBTX, guild, channel snowflake.ID) (bool, error) {
	n, err := queries.New().MarkDeleted(ctx, q, queries.MarkDeletedParams{GuildID: db.ID64(guild), ChannelID: db.ID64(channel)})
	if err != nil {
		return false, fmt.Errorf("delete sticky in %d: %w", channel, err)
	}
	return n == 1, nil
}

// dropDeleted removes the row of a sticky marked deleted, unless something of it is posted.
func dropDeleted(ctx context.Context, q db.DBTX, guild, channel snowflake.ID) error {
	if err := queries.New().DropDeleted(ctx, q, queries.DropDeletedParams{GuildID: db.ID64(guild), ChannelID: db.ID64(channel)}); err != nil {
		return fmt.Errorf("remove sticky in %d: %w", channel, err)
	}
	return nil
}

// stickyExists reports whether channel has a row, also one marked deleted.
func stickyExists(ctx context.Context, q db.DBTX, guild, channel snowflake.ID) (bool, error) {
	ok, err := queries.New().StickyExists(ctx, q, queries.StickyExistsParams{GuildID: db.ID64(guild), ChannelID: db.ID64(channel)})
	if err != nil {
		return false, fmt.Errorf("look for sticky in %d: %w", channel, err)
	}
	return ok, nil
}

// savePosted writes what is posted in channel; ok is false when the row is gone.
func savePosted(ctx context.Context, q db.DBTX, guild, channel snowflake.ID, p *posted) (bool, error) {
	var at *time.Time
	if !p.at.IsZero() {
		at = &p.at
	}
	n, err := queries.New().SaveCopy(ctx, q, queries.SaveCopyParams{
		GuildID: db.ID64(guild), ChannelID: db.ID64(channel), LastMessageID: toID(p.message), Shown: p.shown,
		PostedAt: at, OldMessageID: toID(p.old), PostingAfter: toID(p.after), PostingMatch: p.match,
	})
	if err != nil {
		return false, fmt.Errorf("save sticky's message in %d: %w", channel, err)
	}
	return n == 1, nil
}

// seconds is a checked quiet time (at most maxQuiet) as stored.
func seconds(d time.Duration) int32 {
	return int32(min(d, maxQuiet) / time.Second) //nolint:gosec // at most 600
}

func fromID(v *int64) *snowflake.ID {
	if v == nil {
		return nil
	}
	id := db.FromDB(*v)
	return &id
}

// toID is id as stored: NULL for 0.
func toID(id snowflake.ID) *int64 {
	if id == 0 {
		return nil
	}
	v := db.ID64(id)
	return &v
}
