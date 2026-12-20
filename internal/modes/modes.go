// Package modes is what the bot needs to run feature modules by mode (ADR 0020): each module's
// last run (module_runs), and the writes a Shadow module may make, as a REST client that refuses
// every request but GET and HEAD and a log poster that passes only posts to the mod log. Only
// cmd/kei-kun builds modules by mode; the host applies the rest (host.Config.Modes).
package modes

import (
	"context"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/modes/internal/queries"
)

// Run is a feature module's last run: the mode it was built in, whether it was built (false:
// a stand-in, Off or Down) and since when it has run so.
type Run struct {
	Module    string
	Mode      core.Mode
	Built     bool
	StartedAt time.Time
}

// Runs reads every feature module's last run in guild, by module name; a module that never ran
// has none.
func Runs(ctx context.Context, q db.DBTX, guild snowflake.ID) (map[string]Run, error) {
	rows, err := queries.New().Runs(ctx, q, db.ID64(guild))
	if err != nil {
		return nil, fmt.Errorf("read module runs: %w", err)
	}
	out := make(map[string]Run, len(rows))
	for _, r := range rows {
		out[r.Module] = Run{Module: r.Module, Mode: core.Mode(r.Mode), Built: r.Built, StartedAt: r.StartedAt}
	}
	return out, nil
}

// SaveRuns records runs as guild's last ones, in one transaction: a module's StartedAt is kept
// when it ran in the same mode, built the same, last time.
func SaveRuns(ctx context.Context, pool *pgxpool.Pool, guild snowflake.ID, runs []Run) error {
	err := db.InTx(ctx, pool, func(tx pgx.Tx) error {
		for _, r := range runs {
			if err := queries.New().UpsertRun(ctx, tx, queries.UpsertRunParams{
				GuildID: db.ID64(guild), Module: r.Module, Mode: string(r.Mode), Built: r.Built, StartedAt: r.StartedAt,
			}); err != nil {
				return fmt.Errorf("module %s: %w", r.Module, err)
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("save module runs: %w", err)
	}
	return nil
}

// NeedsResume reports whether a module that runs now (Shadow or On) skipped time since last ran
// as one: its last run was Off or Down (not built), or it has none (ADR 0020 §4).
func NeedsResume(last Run, ok bool) bool {
	return !ok || !last.Built
}
