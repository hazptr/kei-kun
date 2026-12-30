package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/antispam"
	"github.com/hazptr/kei-kun/internal/autoresp"
	"github.com/hazptr/kei-kun/internal/botmsg"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/emoji"
	"github.com/hazptr/kei-kun/internal/extannounce"
	"github.com/hazptr/kei-kun/internal/extlookup"
	"github.com/hazptr/kei-kun/internal/github"
	"github.com/hazptr/kei-kun/internal/levels"
	"github.com/hazptr/kei-kun/internal/logpost"
	"github.com/hazptr/kei-kun/internal/mod"
	"github.com/hazptr/kei-kun/internal/modlog"
	"github.com/hazptr/kei-kun/internal/permissions"
	"github.com/hazptr/kei-kun/internal/quotes"
	"github.com/hazptr/kei-kun/internal/reports"
	"github.com/hazptr/kei-kun/internal/starboard"
	"github.com/hazptr/kei-kun/internal/sticky"
	"github.com/hazptr/kei-kun/internal/tags"
	"github.com/hazptr/kei-kun/internal/updates"
	"github.com/hazptr/kei-kun/internal/welcome"
)

// requiredPermissions is the bot's required set without building the modules: the union of
// what each module buildHost may register declares (core.Permissioned). TestBuildHost checks
// it against the host's.
func requiredPermissions() discord.Permissions {
	return logpost.Permissions | modlog.Permissions | antispam.Permissions | extannounce.Permissions | extlookup.Permissions |
		github.Permissions | mod.Permissions | tags.Permissions | autoresp.Permissions | sticky.Permissions | botmsg.Permissions | welcome.Permissions | levels.Permissions | emoji.Permissions |
		reports.Permissions | quotes.Permissions | starboard.Permissions | updates.Permissions
}

// inviteCommand runs `kei-kun invite`: it prints the link that adds the bot to the bound server
// with the required permissions (granted on the first invite); unbound, the setup link (any
// server) and `not bound` on errOut. It reads DISCORD_TOKEN (the application ID is its first
// segment) and the binding (DATABASE_URL, one attempt): no Discord call.
func inviteCommand(ctx context.Context, args []string, get func(string) string, out, errOut io.Writer) int {
	if len(args) > 0 {
		_, _ = fmt.Fprintf(errOut, "kei-kun invite: unexpected argument %q\nusage: kei-kun invite\n", args[0]) // the exit status is the result
		return exitUsage
	}
	r := &envReader{get: get}
	token := r.required("DISCORD_TOKEN")
	url := r.required("DATABASE_URL")
	if err := errors.Join(r.errs...); err != nil {
		_, _ = fmt.Fprintf(errOut, "kei-kun invite: config: %v\n", err) // the exit status is the result
		return exitFailed
	}
	app, err := permissions.AppIDFromToken(token)
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "kei-kun invite: config: DISCORD_TOKEN: %v\n", err) // the exit status is the result
		return exitFailed
	}
	guild, err := inviteGuild(ctx, url)
	if errors.Is(err, errCLINotBound) {
		_, _ = fmt.Fprintln(out, permissions.SetupInviteURL(app, requiredPermissions())) // the exit status is the result
		_, _ = fmt.Fprintln(errOut, "not bound")                                         // the exit status is the result
		return exitOK
	}
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "kei-kun invite: %v\n", err) // the exit status is the result
		return exitFailed
	}
	_, _ = fmt.Fprintln(out, permissions.InviteURL(app, guild, requiredPermissions())) // the exit status is the result
	return exitOK
}

// inviteGuild is the bound server in the database at url.
func inviteGuild(ctx context.Context, url string) (snowflake.ID, error) {
	pool, err := db.Connect(ctx, url, cliConnectTimeout)
	if err != nil {
		return 0, err
	}
	defer pool.Close()
	return cliBoundServer(ctx, pool)
}
