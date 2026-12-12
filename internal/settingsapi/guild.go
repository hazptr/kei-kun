package settingsapi

import (
	"cmp"
	"net/http"
	"slices"

	"github.com/disgoorg/disgo/discord"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// channels answers GET /guild/channels: the server's channels from the cache that the viewer
// may see (channelView), threads aside, by position (ties by ID). For display only: a saved ID
// is checked like any value.
func (a *API) channels(r *http.Request) (Channels, error) {
	sees := a.channelView(webapi.ViewerOf(r))
	out := Channels{Channels: []Channel{}}
	for c := range a.cache.ChannelsForGuild(a.guildID) {
		if isThread(c.Type()) || !sees(c) {
			continue
		}
		ch := Channel{ID: c.ID(), Name: c.Name(), Type: int(c.Type()), Position: c.Position()}
		if p := c.ParentID(); p != nil && *p != 0 {
			parent := *p
			ch.ParentID = &parent
		}
		out.Channels = append(out.Channels, ch)
	}
	slices.SortFunc(out.Channels, func(x, y Channel) int {
		return cmp.Or(cmp.Compare(x.Position, y.Position), cmp.Compare(x.ID, y.ID))
	})
	return out, nil
}

// isThread reports whether t is a thread's type.
func isThread(t discord.ChannelType) bool {
	switch t {
	case discord.ChannelTypeGuildNewsThread, discord.ChannelTypeGuildPublicThread,
		discord.ChannelTypeGuildPrivateThread:
		return true
	default:
		return false
	}
}

// roles answers GET /guild/roles: the server's roles from the cache, highest first (ties by
// ID), @everyone included (its ID is the server's).
func (a *API) roles(*http.Request) (Roles, error) {
	out := Roles{Roles: []Role{}}
	for r := range a.cache.Roles(a.guildID) {
		out.Roles = append(out.Roles, Role{
			ID: r.ID, Name: r.Name, Color: r.Color, Position: r.Position, Managed: r.Managed,
		})
	}
	slices.SortFunc(out.Roles, func(x, y Role) int {
		return cmp.Or(cmp.Compare(y.Position, x.Position), cmp.Compare(x.ID, y.ID))
	})
	return out, nil
}
