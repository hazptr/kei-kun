package people

import (
	"context"
	"errors"
	"fmt"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/discorderr"
)

// ErrNoUser is Find's answer for an ID no account has.
var ErrNoUser = errors.New("no such user")

// findREST is what Find reads (the client's Rest).
type findREST interface {
	userREST
	GetMember(guildID, userID snowflake.ID, opts ...rest.RequestOpt) (*discord.Member, error)
}

// Find reads id from Discord now, for an action that must know whether they are in the server guild
// and whether the account is a bot's: the user, and their member, nil for someone not in the server.
// ErrNoUser for an ID no account has; any other error means Discord didn't say.
func Find(ctx context.Context, from findREST, guild, id snowflake.ID) (discord.User, *discord.Member, error) {
	mem, err := from.GetMember(guild, id, rest.WithCtx(ctx))
	if err == nil {
		return mem.User, mem, nil
	}
	if discorderr.UnknownMember(err) {
		u, uerr := from.GetUser(id, rest.WithCtx(ctx))
		if uerr == nil {
			return *u, nil, nil
		}
		err = uerr
	}
	if discorderr.Classify(err).Code == rest.JSONErrorCodeUnknownUser {
		return discord.User{}, nil, ErrNoUser
	}
	return discord.User{}, nil, fmt.Errorf("find user %d: %w", id, err)
}
