package settingsapi

import (
	"cmp"
	"net/http"
	"slices"

	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// channels answers GET /guild/channels: the server's channels from the cache that the viewer
// may see (pickers.Sees), threads aside, by position. For display only: a saved ID is checked
// like any value.
func (a *API) channels(r *http.Request) (pickers.Channels, error) {
	return pickers.ChannelsFor(a.cache, a.guildID, webapi.ViewerOf(r)), nil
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
