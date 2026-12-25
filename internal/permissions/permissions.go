// Package permissions is the bot's own server permissions against what its modules declare
// (core.Permissioned): the invite link that grants a set of them, the application ID in a bot
// token, and the permissions module Check. Names, effective permissions and the role hierarchy
// are core's.
package permissions

import (
	"encoding/base64"
	"errors"
	"strconv"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// InviteURL is the OAuth2 link that adds the application appID to guildID as a bot with its
// slash commands and the permissions p. Discord grants them when the bot joins; opened for a bot
// that is in the server, the link leaves its role as it is.
func InviteURL(appID, guildID snowflake.ID, p discord.Permissions) string {
	return SetupInviteURL(appID, p) + "&guild_id=" + guildID.String() + "&disable_guild_select=true"
}

// SetupInviteURL is InviteURL without a server: Discord's invite screen asks which one, for a
// bot not bound to a server yet.
func SetupInviteURL(appID snowflake.ID, p discord.Permissions) string {
	// Written out in the order setup.md documents; "+" is the space between the two scopes.
	return "https://discord.com/oauth2/authorize?client_id=" + appID.String() +
		"&scope=bot+applications.commands&permissions=" + strconv.FormatInt(int64(p), 10)
}

// ErrToken is returned for a token whose first segment isn't an application ID.
var ErrToken = errors.New("not a bot token")

// AppIDFromToken reads the application ID a bot token carries: its first segment is the bot
// user's ID in base64, which is the application's ID for every application created since 2016
// (disgo assumes the same). For an older application whose bot user has its own ID, the link
// names the wrong client.
func AppIDFromToken(token string) (snowflake.ID, error) {
	first, _, ok := strings.Cut(strings.TrimSpace(token), ".")
	if !ok {
		return 0, ErrToken
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(first, "="))
	if err != nil {
		return 0, ErrToken
	}
	id, err := snowflake.Parse(string(raw))
	if err != nil || id == 0 {
		return 0, ErrToken
	}
	return id, nil
}
