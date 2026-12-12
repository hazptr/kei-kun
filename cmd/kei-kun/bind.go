package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/binding"
)

// The bot serves the server stored in the binding (ADR 0012).
var (
	// errNotBound ends an unbound start: until setup mode, GUILD_ID is the only way to bind.
	errNotBound = errors.New("not bound: set GUILD_ID")
	// errCLINotBound is the CLI's: the bot has bound no server yet.
	errCLINotBound = errors.New("not bound (bot not added yet)")
	// errNoBindingTable is the CLI's: the bot hasn't run its migrations.
	errNoBindingTable = errors.New("no binding table (bot not started yet)")
)

// bindingStore is the part of binding.Store adopt uses.
type bindingStore interface {
	Load(ctx context.Context) (binding.Binding, bool, error)
	Adopt(ctx context.Context, guild snowflake.ID) (binding.Binding, bool, error)
}

// boundServer is the server this start serves: the binding, adopting GUILD_ID if none is
// stored; errNotBound without either.
func boundServer(ctx context.Context, pool *pgxpool.Pool, get func(string) string, log *slog.Logger,
) (binding.Binding, error) {
	b, bound, err := adopt(ctx, binding.NewStore(pool), get, log)
	if err != nil {
		return binding.Binding{}, err
	}
	if !bound {
		return binding.Binding{}, errNotBound
	}
	log.InfoContext(ctx, "binding: server", slog.Uint64("guild_id", uint64(b.Guild)))
	return b, nil
}

// adopt is the only reader of GUILD_ID (ADR 0012 §5). With nothing stored it adopts a set
// GUILD_ID; with a binding, a set GUILD_ID must name the bound server (warned as ignored)
// and any other is an error: the environment and the database disagree. It returns the
// binding, false when there is none.
func adopt(ctx context.Context, store bindingStore, get func(string) string, log *slog.Logger,
) (binding.Binding, bool, error) {
	r := &envReader{get: get}
	env := r.id("GUILD_ID")
	if err := errors.Join(r.errs...); err != nil {
		return binding.Binding{}, false, err
	}
	b, bound, err := store.Load(ctx)
	if err != nil {
		return binding.Binding{}, false, fmt.Errorf("load binding: %w", err)
	}
	if !bound {
		if env == 0 {
			return binding.Binding{}, false, nil
		}
		var inserted bool
		if b, inserted, err = store.Adopt(ctx, env); err != nil {
			return binding.Binding{}, false, fmt.Errorf("adopt GUILD_ID: %w", err)
		}
		if inserted {
			log.InfoContext(ctx, "binding: adopted GUILD_ID", slog.Uint64("guild_id", uint64(env)))
			return b, true, nil
		}
		// Another writer bound first: checked as a stored binding.
	}
	switch env {
	case 0:
	case b.Guild:
		log.WarnContext(ctx, "GUILD_ID: ignored, remove it", slog.Uint64("guild_id", uint64(env)))
	default:
		return binding.Binding{}, false, fmt.Errorf("GUILD_ID %d is not the bound server %d: remove GUILD_ID", env, b.Guild)
	}
	return b, true, nil
}

// cliBoundServer is the bound server for the CLI, read within cliConnectTimeout;
// errCLINotBound when there is none, errNoBindingTable before the migrations.
func cliBoundServer(ctx context.Context, pool *pgxpool.Pool) (snowflake.ID, error) {
	ctx, cancel := context.WithTimeout(ctx, cliConnectTimeout)
	defer cancel()
	b, bound, err := binding.NewStore(pool).Load(ctx)
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &pg) && pg.Code == "42P01": // undefined_table
		return 0, errNoBindingTable
	case err != nil:
		return 0, fmt.Errorf("load binding: %w", err)
	case !bound:
		return 0, errCLINotBound
	}
	return b.Guild, nil
}
