package webapi

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
)

// Viewer is the signed-in staff member a request is for.
type Viewer struct {
	UserID   snowflake.ID
	Name     string // as the server shows them: nickname, else global name, else user name
	Username string // the account's user name, for Discord's audit log
	// Admin: the guild owner or a member with Administrator. A display fact; no check reads it.
	Admin bool
	// Member is the session's member (roles, server-wide permissions, owner) as of its last
	// access check.
	Member core.Member
	// Caps are the capabilities the viewer holds at this request, sorted.
	Caps []core.CapID
}

// Can reports whether the viewer holds c, for a check that depends on data (what a case offers
// this viewer); a route's own gate is its Need.
func (v Viewer) Can(c core.CapID) bool {
	_, ok := slices.BinarySearch(v.Caps, c)
	return ok
}

type viewerKey struct{}

// errNoViewer is a change without a viewer, which the dashboard's gate never lets through.
var errNoViewer = errors.New("no viewer")

// Changer is the request's viewer for a change, which is never made without one.
func Changer(r *http.Request) (Viewer, error) {
	v := ViewerOf(r)
	if v.UserID == 0 {
		return Viewer{}, errNoViewer
	}
	return v, nil
}

// ViewerOf returns the request's viewer; the zero Viewer outside the dashboard's access gate,
// which no API route is.
func ViewerOf(r *http.Request) Viewer {
	v, _ := r.Context().Value(viewerKey{}).(Viewer) // absent: the zero Viewer
	return v
}

// WithViewer returns ctx carrying v: the dashboard sets it once access is granted, and tests
// call handlers with it.
func WithViewer(ctx context.Context, v Viewer) context.Context {
	return context.WithValue(ctx, viewerKey{}, v)
}
