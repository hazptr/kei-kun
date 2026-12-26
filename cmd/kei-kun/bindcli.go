package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/redact"
	"github.com/hazptr/kei-kun/internal/settings"
)

// errGuildIDUnbound refuses the start of a bot that would leave the server it is meant to serve.
var errGuildIDUnbound = errors.New("GUILD_ID is set but no server is bound: restore the database, or run kei-kun bind <server ID> " +
	"(to choose a server with the setup link, remove GUILD_ID)")

// bindCommand runs `kei-kun bind <server ID>`: it migrates the database and stores its binding, so that a
// bot started on it serves that server instead of leaving it (ADR 0012). A server bound already stays: the
// same one is no error, another one is refused, and so is any while the stored settings are another
// server's. Refused, it changes nothing. It reads DATABASE_URL (one attempt): no Discord call.
func bindCommand(ctx context.Context, args []string, get func(string) string, out, errOut io.Writer) int {
	id, err := serverArg(args)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "kei-kun bind: %v\nusage: kei-kun bind <server ID>\n", err) // the exit status is the result
		return exitUsage
	}
	b, inserted, err := bindServer(ctx, id, get, errOut)
	switch {
	case err != nil:
		_, _ = fmt.Fprintf(errOut, "kei-kun bind: %v\n", err) // the exit status is the result
		return exitFailed
	case b.Guild != id:
		_, _ = fmt.Fprintf(errOut, "kei-kun bind: refused: server %d is bound already\n", b.Guild) // the exit status is the result
		return exitFailed
	case !inserted:
		_, _ = fmt.Fprintf(out, "server %d is bound already\n", id) // the exit status is the result
	default:
		_, _ = fmt.Fprintf(out, "bound server %d\n", id) // the exit status is the result
	}
	return exitOK
}

// unbindCommand runs `kei-kun unbind <server ID>`: it removes the binding if it names that server. Its data
// stays, and a running bot serves it until restarted. It reads DATABASE_URL (one attempt): no Discord call.
func unbindCommand(ctx context.Context, args []string, get func(string) string, out, errOut io.Writer) int {
	id, err := serverArg(args)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "kei-kun unbind: %v\nusage: kei-kun unbind <server ID>\n", err) // the exit status is the result
		return exitUsage
	}
	b, found, err := unbindServer(ctx, id, get)
	switch {
	case err != nil:
		_, _ = fmt.Fprintf(errOut, "kei-kun unbind: %v\n", err) // the exit status is the result
		return exitFailed
	case !found:
		_, _ = fmt.Fprintln(errOut, "kei-kun unbind: refused: no server is bound") // the exit status is the result
		return exitFailed
	case b.Guild != id:
		_, _ = fmt.Fprintf(errOut, "kei-kun unbind: refused: server %d is bound\n", b.Guild) // the exit status is the result
		return exitFailed
	}
	_, _ = fmt.Fprintf(out, "unbound server %d (applies on restart)\n", id) // the exit status is the result
	return exitOK
}

// serverArg is the one argument: a server's ID, which a BIGINT holds.
func serverArg(args []string) (snowflake.ID, error) {
	if len(args) != 1 {
		return 0, fmt.Errorf("want one server ID, got %d arguments", len(args))
	}
	id, err := strconv.ParseUint(args[0], 10, 63)
	if err != nil || id == 0 {
		return 0, fmt.Errorf("not a server ID: %q", args[0])
	}
	return snowflake.ID(id), nil
}

// bindServer binds id in the database get's environment names, migrating it first, unless a server is bound
// or the settings are another server's. It returns the stored binding and whether this call stored it.
func bindServer(ctx context.Context, id snowflake.ID, get func(string) string, errOut io.Writer) (binding.Binding, bool, error) {
	pool, cfg, err := openBinding(ctx, get)
	if err != nil {
		return binding.Binding{}, false, err
	}
	defer pool.Close()
	// Both reads come before the migrations: an older bot may be running on a bound database.
	store := binding.NewStore(pool)
	b, bound, err := store.Load(ctx)
	if err != nil && !undefinedTable(err) || bound {
		return b, false, err //nolint:wrapcheck // names what it read
	}
	guilds, err := settings.Guilds(ctx, pool)
	if err != nil && !undefinedTable(err) {
		return binding.Binding{}, false, err //nolint:wrapcheck // names what it read
	}
	if len(guilds) > 0 && !slices.Contains(guilds, id) {
		return binding.Binding{}, false, fmt.Errorf("refused: the stored settings are of server %s; "+
			"to serve another one, start the bot and use the setup link", joinIDs(guilds))
	}
	log := slog.New(redact.NewHandler(slog.NewTextHandler(errOut, &slog.HandlerOptions{Level: slog.LevelWarn}), cfg.Secrets...))
	if err := db.Migrate(ctx, pool, log); err != nil {
		return binding.Binding{}, false, err
	}
	return store.Bind(ctx, id) //nolint:wrapcheck // names the server
}

// unbindServer removes the binding of id. It returns the binding it found, false when there was none.
func unbindServer(ctx context.Context, id snowflake.ID, get func(string) string) (binding.Binding, bool, error) {
	pool, _, err := openBinding(ctx, get)
	if err != nil {
		return binding.Binding{}, false, err
	}
	defer pool.Close()
	b, found, err := binding.NewStore(pool).Unbind(ctx, id)
	if undefinedTable(err) {
		return binding.Binding{}, false, errNoBindingTable
	}
	return b, found, err //nolint:wrapcheck // names the server
}

// openBinding connects to the database get's environment names, in one attempt.
func openBinding(ctx context.Context, get func(string) string) (*pgxpool.Pool, CLIConfig, error) {
	cfg, err := LoadCLIConfig(get)
	if err != nil {
		return nil, cfg, fmt.Errorf("config: %w", err)
	}
	pool, err := db.Connect(ctx, cfg.DatabaseURL, cliConnectTimeout)
	return pool, cfg, err
}

// startBinding is the binding a start serves, false in setup mode. GUILD_ID in get's environment chooses no
// server, but it says there is one: with none bound the start is refused, before the bot leaves it.
func startBinding(ctx context.Context, store *binding.Store, get func(string) string, log *slog.Logger) (binding.Binding, bool, error) {
	b, bound, err := store.Load(ctx)
	switch {
	case err != nil:
		return binding.Binding{}, false, fmt.Errorf("load binding: %w", err)
	case strings.TrimSpace(get("GUILD_ID")) == "":
	case !bound:
		return binding.Binding{}, false, errGuildIDUnbound
	default:
		log.WarnContext(ctx, "GUILD_ID is ignored: the bound server is served", slog.Uint64("guild_id", uint64(b.Guild)))
	}
	return b, bound, nil
}

func joinIDs(ids []snowflake.ID) string {
	ss := make([]string, len(ids))
	for i, id := range ids {
		ss[i] = id.String()
	}
	return strings.Join(ss, ",")
}
