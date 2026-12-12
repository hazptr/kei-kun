package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/antispam"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/mod"
	"github.com/hazptr/kei-kun/internal/modlog"
	"github.com/hazptr/kei-kun/internal/permissions"
)

// requiredPermissions is the bot's required set without building the modules: the union of
// what each module buildHost may register declares (core.Permissioned). TestBuildHost checks
// it against the host's.
func requiredPermissions() discord.Permissions {
	return logpost.Permissions | modlog.Permissions | antispam.Permissions | mod.Permissions
}

// inviteCommand runs `kei-kun invite`: it prints the link that adds the bot to GUILD_ID with
// the required permissions (granted on the first invite). It reads
// DISCORD_TOKEN (the application ID is its first segment) and GUILD_ID only: no database, no
// Discord call.
func inviteCommand(args []string, get func(string) string, out, errOut io.Writer) int {
	if len(args) > 0 {
		_, _ = fmt.Fprintf(errOut, "kei-kun invite: unexpected argument %q\nusage: kei-kun invite\n", args[0]) // the exit status is the result
		return exitUsage
	}
	r := &envReader{get: get}
	token := r.required("DISCORD_TOKEN")
	guildID := r.guildID()
	if err := errors.Join(r.errs...); err != nil {
		_, _ = fmt.Fprintf(errOut, "kei-kun invite: config: %v\n", err) // the exit status is the result
		return exitFailed
	}
	app, err := permissions.AppIDFromToken(token)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "kei-kun invite: config: DISCORD_TOKEN: %v\n", err) // the exit status is the result
		return exitFailed
	}
	_, _ = fmt.Fprintln(out, permissions.InviteURL(app, guildID, requiredPermissions())) // the exit status is the result
	return exitOK
}
