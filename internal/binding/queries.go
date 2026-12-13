package binding

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/binding/internal/queries"
	"github.com/hazptr/kei-kun/internal/db"
)

// Log actions (binding_log.action).
const (
	actionBound   = "bound"
	actionAdopted = "adopted"
	actionUnbound = "unbound"
)

// readBinding reads the stored binding; false when there is none.
func readBinding(ctx context.Context, q db.DBTX) (Binding, bool, error) {
	r, err := queries.New().GetBinding(ctx, q)
	if errors.Is(err, pgx.ErrNoRows) {
		return Binding{}, false, nil
	}
	if err != nil {
		return Binding{}, false, fmt.Errorf("read binding: %w", err)
	}
	return Binding{Guild: db.FromDB(r.GuildID), Via: Via(r.Via)}, true, nil
}

// insertBinding stores guild; false when a binding exists already.
func insertBinding(ctx context.Context, q db.DBTX, guild snowflake.ID, via Via) (Binding, bool, error) {
	r, err := queries.New().InsertBinding(ctx, q, queries.InsertBindingParams{GuildID: db.ID64(guild), Via: string(via)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Binding{}, false, nil
	}
	if err != nil {
		return Binding{}, false, fmt.Errorf("insert binding: %w", err)
	}
	return Binding{Guild: db.FromDB(r.GuildID), Via: Via(r.Via)}, true, nil
}

// deleteBinding removes the binding if it names guild and returns it; false when it doesn't or
// there is none.
func deleteBinding(ctx context.Context, q db.DBTX, guild snowflake.ID) (Binding, bool, error) {
	r, err := queries.New().DeleteBinding(ctx, q, db.ID64(guild))
	if errors.Is(err, pgx.ErrNoRows) {
		return Binding{}, false, nil
	}
	if err != nil {
		return Binding{}, false, fmt.Errorf("delete binding: %w", err)
	}
	return Binding{Guild: db.FromDB(r.GuildID), Via: Via(r.Via)}, true, nil
}

// insertLog writes a binding_log row.
func insertLog(ctx context.Context, q db.DBTX, action string, guild snowflake.ID) error {
	if err := queries.New().InsertLog(ctx, q, queries.InsertLogParams{Action: action, GuildID: db.ID64(guild)}); err != nil {
		return fmt.Errorf("log %s: %w", action, err)
	}
	return nil
}

// listLog reads up to limit of guild's log rows with an id below before, newest first.
func listLog(ctx context.Context, q db.DBTX, guild snowflake.ID, before int64, limit int) ([]LogEntry, error) {
	rows, err := queries.New().ListLog(ctx, q, queries.ListLogParams{
		GuildID: db.ID64(guild), Before: before, MaxRows: int32(min(limit, math.MaxInt32)), //nolint:gosec // bounded by min
	})
	if err != nil {
		return nil, fmt.Errorf("list log: %w", err)
	}
	out := make([]LogEntry, 0, len(rows))
	for _, r := range rows {
		out = append(out, LogEntry{ID: r.ID, At: r.At, Action: r.Action, Guild: db.FromDB(r.GuildID)})
	}
	return out, nil
}
