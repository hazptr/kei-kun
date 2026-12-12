package main

import (
	"strings"
	"testing"
	"time"
)

// TestInviteCommand runs `kei-kun invite` through command, as main does: environment in, the
// link or a lowercase error out, with no database or Discord.
func TestInviteCommand(t *testing.T) {
	t.Parallel()
	// A fake token: "123456789012345678" in base64, then made-up segments.
	const token = "MTIzNDU2Nzg5MDEyMzQ1Njc4.GfAkEx.fake-token-for-tests"
	tests := []struct {
		name     string
		args     []string
		env      map[string]string
		code     int
		out, err string
	}{
		{
			"link",
			[]string{"invite"},
			map[string]string{"DISCORD_TOKEN": token, "GUILD_ID": "349436576037732353"},
			0,
			"https://discord.com/oauth2/authorize?client_id=123456789012345678&scope=bot+applications.commands" +
				"&permissions=1099511753862&guild_id=349436576037732353&disable_guild_select=true\n",
			"",
		},
		{
			"no config",
			[]string{"invite"},
			nil, 1, "",
			"kei-kun invite: config: DISCORD_TOKEN is required\nGUILD_ID is required\n",
		},
		{
			"bad guild",
			[]string{"invite"},
			map[string]string{"DISCORD_TOKEN": token, "GUILD_ID": "x"},
			1, "",
			"kei-kun invite: config: GUILD_ID: not an ID: strconv.ParseUint: parsing \"x\": invalid syntax\n",
		},
		{
			"bad token",
			[]string{"invite"},
			map[string]string{"DISCORD_TOKEN": "t", "GUILD_ID": "1"},
			1, "",
			"kei-kun invite: config: DISCORD_TOKEN: not a bot token\n",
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
			if code != tt.code || out.String() != tt.out || errOut.String() != tt.err {
				t.Errorf("command = %d, %q, %q; want %d, %q, %q", code, out.String(), errOut.String(), tt.code, tt.out, tt.err)
			}
		})
	}
}
