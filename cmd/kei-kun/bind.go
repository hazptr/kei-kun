package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/binding"
)

// The CLI's errors about the binding (ADR 0012).
var (
	// errCLINotBound is the CLI's: the bot has bound no server yet.
	errCLINotBound = errors.New("not bound (bot not added yet)")
	// errNoBindingTable is the CLI's: the bot hasn't run its migrations.
	errNoBindingTable = errors.New("no binding table (bot not started yet)")
)

// cliBoundServer is the bound server for the CLI, read within cliConnectTimeout;
// errCLINotBound when there is none, errNoBindingTable before the migrations.
func cliBoundServer(ctx context.Context, pool *pgxpool.Pool) (snowflake.ID, error) {
	ctx, cancel := context.WithTimeout(ctx, cliConnectTimeout)
	defer cancel()
	b, bound, err := binding.NewStore(pool).Load(ctx)
	switch {
	case undefinedTable(err):
		return 0, errNoBindingTable
	case err != nil:
		return 0, fmt.Errorf("load binding: %w", err)
	case !bound:
		return 0, errCLINotBound
	}
	return b.Guild, nil
}

// undefinedTable says whether err is a query's on a table the database doesn't have.
func undefinedTable(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "42P01"
}
