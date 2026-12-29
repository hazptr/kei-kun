package quotes

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/quotes/internal/queries"
)

// state is a quote's, as the migration describes them.
type state string

const (
	stateMaking   state = "making"
	stateUp       state = "up"
	stateRemoving state = "removing"
	stateErasing  state = "erasing"
)

// original is a message to quote and who quotes it.
type original struct {
	message, channel, author, by snowflake.ID
}

// store is the module's tables, for guild. Times are the module's clock's.
type store struct {
	pool  *pgxpool.Pool
	guild snowflake.ID
	now   func() time.Time
}

// claim starts o's quote, which the job gives up at until: false when o has one, or its author refuses.
func (s *store) claim(ctx context.Context, o original, until time.Time) (int64, bool, error) {
	id, err := queries.New().Claim(ctx, s.pool, queries.ClaimParams{
		GuildID: db.ID64(s.guild), MessageID: db.ID64(o.message), ChannelID: db.ID64(o.channel), AuthorID: db.ID64(o.author),
		QuotedBy: db.ID64(o.by), Until: until, At: s.now(),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("claim a quote: %w", err)
	}
	return id, true, nil
}

// posted is the quote of message that is up, 0 for none.
func (s *store) posted(ctx context.Context, message snowflake.ID) (snowflake.ID, error) {
	id, err := queries.New().Posted(ctx, s.pool, db.ID64(message))
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("read a message's quote: %w", err)
	}
	return db.FromDB(id), nil
}

// originalOf is the message quote is of, 0 when it is no quote that is up.
func (s *store) originalOf(ctx context.Context, quote snowflake.ID) (snowflake.ID, error) {
	id := db.ID64(quote)
	original, err := queries.New().OriginalOf(ctx, s.pool, &id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("read a quote's original: %w", err)
	}
	return db.FromDB(original), nil
}

// attach records the answer the quote id goes in: false when it was called off meanwhile.
func (s *store) attach(ctx context.Context, id int64, quote snowflake.ID) (bool, error) {
	n, err := queries.New().Attach(ctx, s.pool, queries.AttachParams{ID: id, QuoteID: db.ID64(quote)})
	if err != nil {
		return false, fmt.Errorf("attach a quote: %w", err)
	}
	return n > 0, nil
}

// confirm records that the quote id is posted: false when it was called off meanwhile.
func (s *store) confirm(ctx context.Context, id int64) (bool, error) {
	n, err := queries.New().Confirm(ctx, s.pool, queries.ConfirmParams{ID: id, Since: s.now()})
	if err != nil {
		return false, fmt.Errorf("confirm a quote: %w", err)
	}
	return n > 0, nil
}

// giveUp has the job delete the quote id, in the answer quote (0: not known), so that its message can be
// quoted again.
func (s *store) giveUp(ctx context.Context, id int64, quote snowflake.ID) error {
	var answer *int64
	if quote != 0 {
		v := db.ID64(quote)
		answer = &v
	}
	if err := queries.New().GiveUp(ctx, s.pool, queries.GiveUpParams{ID: id, QuoteID: answer, At: s.now()}); err != nil {
		return fmt.Errorf("give up a quote: %w", err)
	}
	return nil
}

// remove has the job delete quote, of o.
func (s *store) remove(ctx context.Context, quote snowflake.ID, o original) error {
	if err := queries.New().Remove(ctx, s.pool, queries.RemoveParams{
		GuildID: db.ID64(s.guild), MessageID: db.ID64(o.message), ChannelID: db.ID64(o.channel), AuthorID: db.ID64(o.author),
		QuotedBy: db.ID64(o.by), QuoteID: db.ID64(quote), At: s.now(),
	}); err != nil {
		return fmt.Errorf("remove a quote: %w", err)
	}
	return nil
}

// deleted has the job delete the quotes of the deleted messages, and notes quotes among them as gone. It
// says whether any was either.
func (s *store) deleted(ctx context.Context, messages []snowflake.ID) (bool, error) {
	ids := make([]int64, len(messages))
	for i, id := range messages {
		ids[i] = db.ID64(id)
	}
	n, err := queries.New().MessagesDeleted(ctx, s.pool, queries.MessagesDeletedParams{Ids: ids, At: s.now()})
	if err != nil {
		return false, fmt.Errorf("quotes of deleted messages: %w", err)
	}
	return n > 0, nil
}

// newest are the originals of the newest n quotes, newest first.
func (s *store) newest(ctx context.Context, n int32) ([]original, error) {
	rows, err := queries.New().Newest(ctx, s.pool, queries.NewestParams{GuildID: db.ID64(s.guild), Limit: n})
	if err != nil {
		return nil, fmt.Errorf("read the newest quotes: %w", err)
	}
	out := make([]original, len(rows))
	for i, r := range rows {
		out[i] = original{channel: db.FromDB(r.ChannelID), message: db.FromDB(r.MessageID)}
	}
	return out, nil
}

// row is a quote to delete. quote is 0 when none was posted.
type row struct {
	id             int64
	state          state
	channel, quote snowflake.ID
	lookAt         time.Time
}

// nextLook is the row the job looks at next, false for none.
func (s *store) nextLook(ctx context.Context) (row, bool, error) {
	r, err := queries.New().NextLook(ctx, s.pool, db.ID64(s.guild))
	if errors.Is(err, pgx.ErrNoRows) {
		return row{}, false, nil
	}
	if err != nil {
		return row{}, false, fmt.Errorf("read the next quote to delete: %w", err)
	}
	return row{
		id: r.ID, state: state(r.State), channel: db.FromDB(r.ChannelID), quote: db.FromDB(db.OrZero(r.QuoteID)), lookAt: r.LookAt,
	}, true, nil
}

// off records that r's quote is off Discord.
func (s *store) off(ctx context.Context, r row) error {
	var err error
	if r.state == stateRemoving {
		err = queries.New().Removed(ctx, s.pool, queries.RemovedParams{ID: r.id, At: s.now()})
	} else {
		err = queries.New().Erased(ctx, s.pool, r.id)
	}
	if err != nil {
		return fmt.Errorf("record a deleted quote: %w", err)
	}
	return nil
}

// deleteAgain has the job try to delete r's quote again at at.
func (s *store) deleteAgain(ctx context.Context, r row, at time.Time) error {
	if err := queries.New().DeleteAgain(ctx, s.pool, queries.DeleteAgainParams{ID: r.id, At: at}); err != nil {
		return fmt.Errorf("put off deleting a quote: %w", err)
	}
	return nil
}

// waiting is how many quotes the job has to delete, and since when the oldest waits.
func (s *store) waiting(ctx context.Context) (int, time.Time, error) {
	r, err := queries.New().Waiting(ctx, s.pool, db.ID64(s.guild))
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("count quotes to delete: %w", err)
	}
	if r.Waiting == 0 {
		return 0, time.Time{}, nil
	}
	return int(r.Waiting), r.Oldest, nil
}

// expire deletes the rows of quotes made before before; the quotes stay up.
func (s *store) expire(ctx context.Context, before time.Time) error {
	if err := queries.New().Expire(ctx, s.pool, queries.ExpireParams{GuildID: db.ID64(s.guild), Before: before}); err != nil {
		return fmt.Errorf("delete old quotes: %w", err)
	}
	return nil
}

// refuses is whether member refuses others' quotes.
func (s *store) refuses(ctx context.Context, member snowflake.ID) (bool, error) {
	yes, err := queries.New().Refuses(ctx, s.pool, queries.RefusesParams{GuildID: db.ID64(s.guild), UserID: db.ID64(member)})
	if err != nil {
		return false, fmt.Errorf("read who refuses quotes: %w", err)
	}
	return yes, nil
}

// refuse keeps others from quoting member, and has the job delete what they quoted. The refusal is stored
// first: a claim that didn't see it is marked, or its confirm sees it.
func (s *store) refuse(ctx context.Context, member snowflake.ID) error {
	if err := queries.New().Refuse(ctx, s.pool, queries.RefuseParams{GuildID: db.ID64(s.guild), UserID: db.ID64(member)}); err != nil {
		return fmt.Errorf("refuse quotes: %w", err)
	}
	if err := queries.New().RemoveOthers(ctx, s.pool, queries.RemoveOthersParams{
		GuildID: db.ID64(s.guild), AuthorID: db.ID64(member), At: s.now(),
	}); err != nil {
		return fmt.Errorf("remove a member's quotes: %w", err)
	}
	return nil
}

// allow lets others quote member again.
func (s *store) allow(ctx context.Context, member snowflake.ID) error {
	if err := queries.New().Allow(ctx, s.pool, queries.AllowParams{GuildID: db.ID64(s.guild), UserID: db.ID64(member)}); err != nil {
		return fmt.Errorf("allow quotes: %w", err)
	}
	return nil
}

// DeleteMember has the quotes of member deleted from Discord, when the module next runs, and forgets now
// whose they were and what member quoted (ADR 0013 §18). That they refuse quotes stays: without it
// others could quote them again.
func DeleteMember(ctx context.Context, q db.DBTX, member snowflake.ID) error {
	qs, id := queries.New(), db.ID64(member)
	for _, del := range []func(context.Context, queries.DBTX, int64) error{qs.DeleteGoneOf, qs.EraseQuotesOf, qs.ForgetQuoter} {
		if err := del(ctx, q, id); err != nil {
			return fmt.Errorf("delete a member's quotes: %w", err)
		}
	}
	return nil
}
