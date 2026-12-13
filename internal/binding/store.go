// Package binding holds the one server the bot serves (ADR 0012).
package binding

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/db"
)

// Via is how a binding was made.
type Via string

// How a binding was made.
const (
	ViaJoin  Via = "join"  // the first eligible join
	ViaAdopt Via = "adopt" // GUILD_ID of an existing deployment
)

// Binding is the bound server.
type Binding struct {
	Guild snowflake.ID
	Via   Via
}

// storeAttempts bounds Bind and Adopt when a conflicting binding is gone before it can be read
// (an unbind in between).
const storeAttempts = 3

var (
	errNoGuild   = errors.New("guild 0 is not a server")
	errUnsettled = errors.New("binding removed during every attempt")
)

// Store reads and writes the binding and its log (tables binding, binding_log).
type Store struct {
	pool *pgxpool.Pool
	// reread reads the binding an insert conflicted with: readBinding, or a test's.
	reread func(ctx context.Context, q db.DBTX) (Binding, bool, error)
}

// NewStore returns a store on pool.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool, reread: readBinding}
}

// Load returns the stored binding; false when the bot is not bound.
func (s *Store) Load(ctx context.Context) (Binding, bool, error) {
	return readBinding(ctx, s.pool)
}

// Bind binds guild after a join, logging it as bound, unless a binding exists. It returns the
// stored binding (guild's, or one stored before) and whether this call stored it.
func (s *Store) Bind(ctx context.Context, guild snowflake.ID) (Binding, bool, error) {
	return s.store(ctx, guild, ViaJoin, actionBound)
}

// Adopt binds guild from GUILD_ID, logging it as adopted, unless a binding exists. It returns
// what Bind does.
func (s *Store) Adopt(ctx context.Context, guild snowflake.ID) (Binding, bool, error) {
	return s.store(ctx, guild, ViaAdopt, actionAdopted)
}

// inTx runs fn in a read committed transaction: each statement sees the rows committed before
// it began, so a read after a conflicting insert sees the writer that won.
func (s *Store) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, fn) //nolint:wrapcheck // callers wrap
}

// store inserts the binding and its log row in one transaction, or reads the binding that
// conflicted.
func (s *Store) store(ctx context.Context, guild snowflake.ID, via Via, action string) (Binding, bool, error) {
	if guild == 0 {
		return Binding{}, false, errNoGuild
	}
	var b Binding
	var inserted bool
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		for range storeAttempts {
			var ok bool
			var err error
			if b, inserted, ok, err = s.attempt(ctx, tx, guild, via, action); err != nil || ok {
				return err
			}
		}
		return errUnsettled
	})
	if err != nil {
		return Binding{}, false, fmt.Errorf("bind %d: %w", guild, err)
	}
	return b, inserted, nil
}

// attempt inserts the binding and its log row, or reads the binding that conflicted. It
// returns the binding, whether it inserted it, and false when the conflicting binding is gone
// before the read.
func (s *Store) attempt(ctx context.Context, tx pgx.Tx, guild snowflake.ID, via Via, action string,
) (Binding, bool, bool, error) {
	b, inserted, err := insertBinding(ctx, tx, guild, via)
	switch {
	case err != nil:
		return Binding{}, false, false, err
	case inserted:
		if logErr := insertLog(ctx, tx, action, guild); logErr != nil {
			return Binding{}, false, false, logErr
		}
		return b, true, true, nil
	}
	b, ok, err := s.reread(ctx, tx)
	if err != nil {
		return Binding{}, false, false, err
	}
	return b, false, ok, nil
}

// Unbind removes the binding if it names guild, logging it as unbound. It returns the binding
// it found: guild's, now removed, or another server's, kept; false when there was none.
func (s *Store) Unbind(ctx context.Context, guild snowflake.ID) (Binding, bool, error) {
	if guild == 0 {
		return Binding{}, false, errNoGuild
	}
	var b Binding
	var found bool
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		if b, found, err = deleteBinding(ctx, tx, guild); err != nil {
			return err
		}
		if found {
			return insertLog(ctx, tx, actionUnbound, guild)
		}
		b, found, err = readBinding(ctx, tx)
		return err
	})
	if err != nil {
		return Binding{}, false, fmt.Errorf("unbind %d: %w", guild, err)
	}
	return b, found, nil
}

// LogEntry is one binding_log row.
type LogEntry struct {
	ID     int64
	At     time.Time
	Action string // "bound", "adopted" or "unbound"
	Guild  snowflake.ID
}

// Log reads a page of guild's log, newest first: up to limit rows with an id below before (0 for
// the newest), inside db.Read. A statement past db.ReadTimeout is db.ErrReadTimeout.
func (s *Store) Log(ctx context.Context, guild snowflake.ID, before int64, limit int) ([]LogEntry, error) {
	if before == 0 {
		before = math.MaxInt64
	}
	var out []LogEntry
	err := db.Read(ctx, s.pool, func(q db.DBTX) error {
		var err error
		out, err = listLog(ctx, q, guild, before, limit)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("binding log: %w", err)
	}
	return out, nil
}
