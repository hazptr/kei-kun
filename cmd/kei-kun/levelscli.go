package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/levels"
)

// levelsUsage is `kei-kun levels`' usage line.
const levelsUsage = "usage: kei-kun levels resync [--member USER_ID]"

// levelsCommand runs `kei-kun levels resync`: it queues a full role sync (docs/levels.md#resync)
// for every member of the server bound in the database get's environment names whose XP reaches
// the lowest reward, or for the one member --member names, and prints the count to out. The
// running bot makes the changes. It never migrates.
func levelsCommand(ctx context.Context, args []string, get func(string) string, out, errOut io.Writer) int {
	member, err := parseResyncArgs(args)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "kei-kun levels: %v\n%s\n", err, levelsUsage) // the exit status is the result
		return exitUsage
	}
	n, err := resync(ctx, get, member)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "kei-kun levels: %v\n", err) // the exit status is the result
		return exitFailed
	}
	_, _ = fmt.Fprintf(out, "levels resync: %d members queued\n", n) // the exit status is the result
	return exitOK
}

// parseResyncArgs parses the arguments after "levels": the member, 0 for all. Any error is a
// usage error.
func parseResyncArgs(args []string) (snowflake.ID, error) {
	if len(args) == 0 {
		return 0, errors.New("want the subcommand resync")
	}
	if args[0] != "resync" {
		return 0, fmt.Errorf("unknown subcommand %q", args[0])
	}
	fs := flag.NewFlagSet("kei-kun levels resync", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	member := fs.String("member", "", "")
	if err := fs.Parse(args[1:]); err != nil {
		return 0, err //nolint:wrapcheck // flag's message is the usage error
	}
	if fs.NArg() != 0 {
		return 0, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if *member == "" {
		return 0, nil
	}
	id, err := snowflake.Parse(*member)
	if err != nil || id == 0 {
		return 0, fmt.Errorf("--member %q is not a user ID", *member)
	}
	return id, nil
}

// resync connects (one attempt), reads the bound server and queues the syncs there.
func resync(ctx context.Context, get func(string) string, member snowflake.ID) (int64, error) {
	cfg, err := LoadCLIConfig(get)
	if err != nil {
		return 0, fmt.Errorf("config: %w", err)
	}
	pool, err := db.Connect(ctx, cfg.DatabaseURL, cliConnectTimeout)
	if err != nil {
		return 0, err
	}
	defer pool.Close()
	guild, err := cliBoundServer(ctx, pool)
	if err != nil {
		return 0, err
	}
	return levels.Resync(ctx, pool, guild, member) //nolint:wrapcheck // Resync names the step
}
