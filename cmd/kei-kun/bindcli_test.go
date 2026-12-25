package main

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// TestBindCommand: over an empty database `kei-kun bind` migrates and binds; the same server again changes
// nothing, another one is refused and leaves the binding.
func TestBindCommand(t *testing.T) {
	t.Parallel()
	pool, get := bindDB(t)
	for _, tt := range []struct {
		name, id, out, errOut string
		code                  int
	}{
		{"empty database", "5", "bound server 5\n", "", exitOK},
		{"same server", "5", "server 5 is bound already\n", "", exitOK},
		{"another server", "6", "", "kei-kun bind: refused: server 5 is bound already\n", exitFailed},
	} {
		wantCommand(t, get, []string{"bind", tt.id}, tt.code, tt.out, tt.errOut)
		b, bound, err := binding.NewStore(pool).Load(t.Context())
		if err != nil || !bound || b.Guild != 5 {
			t.Errorf("%s: stored %+v, %v, %v; want server 5", tt.name, b, bound, err)
		}
		if n := countOf(t, pool, `SELECT count(*) FROM binding_log`); n != 1 {
			t.Errorf("%s: %d log rows, want 1", tt.name, n)
		}
	}
}

// TestBindOtherSettings: with no binding, bind refuses a server the stored settings aren't of and names theirs.
func TestBindOtherSettings(t *testing.T) {
	t.Parallel()
	pool, get := bindDB(t)
	if err := db.Migrate(t.Context(), pool, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO guild_settings (guild_id, grp, value, version) VALUES (5, 'a', '{}', 1), (5, 'b', '{}', 1)`); err != nil {
		t.Fatal(err)
	}
	wantCommand(t, get, []string{"bind", "6"}, exitFailed, "", "kei-kun bind: refused: the stored settings are of server 5; "+
		"to serve another one, start the bot and use the setup link\n")
	if n := countOf(t, pool, `SELECT count(*) FROM binding`); n != 0 {
		t.Errorf("%d bindings after a refusal, want 0", n)
	}
	wantCommand(t, get, []string{"bind", "5"}, exitOK, "bound server 5\n", "")
}

// TestBindRefusedKeepsSchema: a refusal leaves the schema alone, since an older bot may be running on it.
func TestBindRefusedKeepsSchema(t *testing.T) {
	t.Parallel()
	pool, get := bindDB(t)
	if _, err := pool.Exec(t.Context(), `CREATE TABLE binding (one BOOLEAN PRIMARY KEY DEFAULT true, guild_id BIGINT NOT NULL, via TEXT NOT NULL);
		INSERT INTO binding (guild_id, via) VALUES (5, 'join')`); err != nil {
		t.Fatal(err)
	}
	wantCommand(t, get, []string{"bind", "6"}, exitFailed, "", "kei-kun bind: refused: server 5 is bound already\n")
	if n := countOf(t, pool, `SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema()`); n != 1 {
		t.Errorf("%d tables after a refusal, want the one there was", n)
	}
}

// TestUnbindCommand: unbind removes the binding of the server it names only, and another can be bound then.
func TestUnbindCommand(t *testing.T) {
	t.Parallel()
	_, get := bindDB(t)
	wantCommand(t, get, []string{"unbind", "5"}, exitFailed, "", "kei-kun unbind: no binding table (bot not started yet)\n")
	wantCommand(t, get, []string{"bind", "5"}, exitOK, "bound server 5\n", "")
	wantCommand(t, get, []string{"unbind", "6"}, exitFailed, "", "kei-kun unbind: refused: server 5 is bound\n")
	wantCommand(t, get, []string{"unbind", "5"}, exitOK, "unbound server 5 (applies on restart)\n", "")
	wantCommand(t, get, []string{"unbind", "5"}, exitFailed, "", "kei-kun unbind: refused: no server is bound\n")
	wantCommand(t, get, []string{"bind", "6"}, exitOK, "bound server 6\n", "")
}

func TestBindUsage(t *testing.T) {
	t.Parallel()
	for _, cmd := range []string{"bind", "unbind"} {
		for _, args := range [][]string{{}, {"5", "6"}, {"0"}, {"-5"}, {"x"}, {"9223372036854775808"}} {
			var out, errOut strings.Builder
			if code := command(t.Context(), append([]string{cmd}, args...), env(nil), &out, &errOut, time.Now()); code != exitUsage ||
				out.Len() > 0 || !strings.HasSuffix(errOut.String(), "\nusage: kei-kun "+cmd+" <server ID>\n") {
				t.Errorf("%s %q: %d, %q, %q", cmd, args, code, out.String(), errOut.String())
			}
		}
	}
}

// TestStartBinding: with no server bound a set GUILD_ID refuses the start and names the command; with one bound
// it is a warning, whatever it names.
func TestStartBinding(t *testing.T) {
	t.Parallel()
	pool := testdb.Pool(t)
	store := binding.NewStore(pool)
	start := func(id string) (binding.Binding, bool, string, error) {
		var log strings.Builder
		b, bound, err := startBinding(t.Context(), store, env(map[string]string{"GUILD_ID": id}), slog.New(slog.NewTextHandler(&log, nil)))
		return b, bound, log.String(), err
	}
	for _, id := range []string{"", " "} {
		if _, bound, log, err := start(id); bound || log != "" || err != nil {
			t.Errorf("unbound, GUILD_ID %q: %v, %q, %v; want setup mode", id, bound, log, err)
		}
	}
	for _, id := range []string{"5", "not an ID"} {
		if _, bound, _, err := start(id); bound || !errors.Is(err, errGuildIDUnbound) || !strings.Contains(err.Error(), "kei-kun bind <server ID>") {
			t.Errorf("unbound, GUILD_ID %q: %v, %v; want a refusal", id, bound, err)
		}
	}
	if _, _, err := store.Bind(t.Context(), 5); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "5", "6", "not an ID"} {
		b, bound, log, err := start(id)
		if err != nil || !bound || b.Guild != 5 || strings.Contains(log, "GUILD_ID is ignored") != (id != "") {
			t.Errorf("bound, GUILD_ID %q: %+v, %v, %q, %v", id, b, bound, log, err)
		}
	}
}

// bindDB is an empty database and the environment naming it.
func bindDB(t *testing.T) (*pgxpool.Pool, func(string) string) {
	t.Helper()
	dsn := testdb.URL(t)
	pool, err := db.Open(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, env(map[string]string{"DATABASE_URL": dsn})
}

// wantCommand runs a subcommand and compares its exit status and output.
func wantCommand(t *testing.T, get func(string) string, args []string, code int, out, errOut string) {
	t.Helper()
	var gotOut, gotErr strings.Builder
	if got := command(t.Context(), args, get, &gotOut, &gotErr, time.Now()); got != code || gotOut.String() != out || gotErr.String() != errOut {
		t.Errorf("%q: %d, %q, %q; want %d, %q, %q", args, got, gotOut.String(), gotErr.String(), code, out, errOut)
	}
}
