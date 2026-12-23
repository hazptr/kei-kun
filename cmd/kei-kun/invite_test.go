package main

import (
	"strings"
	"testing"
	"time"

	"github.com/hazptr/kei-kun/internal/binding"
	"github.com/hazptr/kei-kun/internal/testdb"
)

// A fake token: "123456789012345678" in base64, then made-up segments.
const inviteToken = "MTIzNDU2Nzg5MDEyMzQ1Njc4.GfAkEx.fake-token-for-tests"

// TestInviteCommandOffline runs the `kei-kun invite` command lines that fail before the database.
func TestInviteCommandOffline(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		args     []string
		env      map[string]string
		code     int
		out, err string // err: a prefix
	}{
		{
			"no config",
			[]string{"invite"},
			map[string]string{"GUILD_ID": "1"},
			1, "",
			"kei-kun invite: config: DISCORD_TOKEN is required\nDATABASE_URL is required\n",
		},
		{
			"bad token",
			[]string{"invite"},
			map[string]string{"DISCORD_TOKEN": "t", "DATABASE_URL": "postgres://x"},
			1, "",
			"kei-kun invite: config: DISCORD_TOKEN: not a bot token\n",
		},
		{
			"database down",
			[]string{"invite"},
			map[string]string{"DISCORD_TOKEN": inviteToken, "DATABASE_URL": "postgres://x@127.0.0.1:1/x?sslmode=disable"},
			1, "",
			"kei-kun invite: connect to the database: ",
		},
		{
			"argument",
			[]string{"invite", "extra"},
			nil, 2, "",
			"kei-kun invite: unexpected argument \"extra\"\nusage: kei-kun invite\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var out, errOut strings.Builder
			code := command(t.Context(), tt.args, env(tt.env), &out, &errOut, time.Now())
			if code != tt.code || out.String() != tt.out || !strings.HasPrefix(errOut.String(), tt.err) {
				t.Errorf("command = %d, %q, %q; want %d, %q, %q…", code, out.String(), errOut.String(), tt.code, tt.out, tt.err)
			}
		})
	}
}

// TestInviteCommand: the link names the bound server, whatever GUILD_ID says; unbound, the setup
// link and `not bound`; before the migrations, an error.
func TestInviteCommand(t *testing.T) {
	t.Parallel()
	pool, bound := migratedDB(t)
	if _, _, err := binding.NewStore(pool).Adopt(t.Context(), testGuild); err != nil {
		t.Fatal(err)
	}
	_, unbound := migratedDB(t)
	tests := []struct {
		name     string
		url      string
		code     int
		out, err string
	}{
		{
			"bound", bound, 0,
			"https://discord.com/oauth2/authorize?client_id=123456789012345678&scope=bot+applications.commands" +
				"&permissions=10292083944598&guild_id=349436576037732353&disable_guild_select=true\n",
			"",
		},
		{
			"unbound", unbound, 0,
			"https://discord.com/oauth2/authorize?client_id=123456789012345678&scope=bot+applications.commands" +
				"&permissions=10292083944598\n",
			"not bound\n",
		},
		{"no tables", testdb.URL(t), 1, "", "kei-kun invite: no binding table (bot not started yet)\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var out, errOut strings.Builder
			get := env(map[string]string{"DISCORD_TOKEN": inviteToken, "DATABASE_URL": tt.url, "GUILD_ID": "1"})
			code := command(t.Context(), []string{"invite"}, get, &out, &errOut, time.Now())
			if code != tt.code || out.String() != tt.out || errOut.String() != tt.err {
				t.Errorf("command = %d, %q, %q; want %d, %q, %q", code, out.String(), errOut.String(), tt.code, tt.out, tt.err)
			}
		})
	}
}
