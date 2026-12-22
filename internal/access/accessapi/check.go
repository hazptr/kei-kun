package accessapi

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/access"
	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/i18n"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/settings"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// check answers GET /api/access/check/{user}: the member as Discord has them now (one REST
// read, as the dashboard's access check), every capability and scope in the document in force,
// and why. 404 for an ID that isn't one or a user who isn't a member; 503 while Discord can't
// be asked.
func (a *API) check(w http.ResponseWriter, r *http.Request) error {
	if err := webapi.Params(r); err != nil {
		return err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	id, ok := parseID(r.PathValue("user"))
	if !ok {
		return &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	}
	m, err := a.members.Member(r.Context(), id)
	switch {
	case errors.Is(err, ErrNotMember):
		return &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound, Msg: msgNotMember()}
	case err != nil:
		a.log.WarnContext(r.Context(), "access check: member read failed", slog.Uint64("user", uint64(id)), slog.Any("err", err))
		return &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable}
	}
	e := a.svc.Explain(m)
	person, ok := a.people.Resolve(r.Context(), []snowflake.ID{id}, nil)[id]
	if !ok {
		person = people.Person{ID: id}
	}
	out := Check{
		Person: person, Owner: m.GuildOwnerID == m.UserID, Admin: m.Permissions.Has(discord.PermissionAdministrator),
		Roles: orEmpty(slices.Clone(m.RoleIDs)), Groups: groupStrings(e.Groups), Fallback: e.Invalid,
		Caps: make([]CapCheck, 0, len(e.Caps)), Scopes: make([]ScopeCheck, 0, len(e.Scopes)),
	}
	for _, c := range e.Caps {
		cc := CapCheck{
			ID: string(c.ID), OK: c.OK, Owner: c.Why.Owner, Admin: c.Why.Admin, Groups: groupStrings(c.Why.Groups),
			Roles: orEmpty(c.Why.Roles), Everyone: c.Why.Everyone, Hand: c.Why.Hand,
		}
		if c.Missing != 0 {
			cc.Missing = core.PermissionName(c.Missing)
		}
		out.Caps = append(out.Caps, cc)
	}
	for _, s := range e.Scopes {
		out.Scopes = append(out.Scopes, ScopeCheck{ID: string(s.ID), In: s.In})
	}
	return answer(w, out)
}

// parseID reads a user ID as a path names it: 1 to 20 digits, no leading zero, above 0 and
// within a snowflake.
func parseID(s string) (snowflake.ID, bool) {
	if s == "" || len(s) > 20 || s[0] == '0' {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil || n == 0 {
		return 0, false
	}
	return snowflake.ID(n), true
}

// historyCursor is a history page's position: the last revision shown.
type historyCursor struct {
	Revision int64 `json:"r"`
}

// history answers GET /api/access/history: the access group's revisions, newest first, each
// with what it changed (its change lines, in the viewer's language), and the people who made
// them.
func (a *API) history(w http.ResponseWriter, r *http.Request) error {
	if err := webapi.Params(r, "before", "limit"); err != nil {
		return err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	limit, err := webapi.Limit(r)
	if err != nil {
		return err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	var before historyCursor
	if c := r.URL.Query().Get("before"); c != "" {
		if derr := webapi.DecodeCursor(c, &before); derr != nil {
			return derr //nolint:wrapcheck // a *webapi.Error for the viewer
		}
	}
	changes, err := a.group.History(r.Context(), before.Revision, limit+1)
	if err != nil {
		return fmt.Errorf("access history: %w", err)
	}
	out := History{Items: make([]Revision, 0, min(len(changes), limit))}
	if len(changes) > limit {
		changes = changes[:limit]
		out.Next = webapi.Cursor(historyCursor{Revision: changes[limit-1].Version})
	}
	p := a.locales.ForRequest(r)
	role := a.roleText(false)
	var ids []snowflake.ID
	for _, c := range changes {
		rev := Revision{Revision: c.Version, At: c.At, Via: c.Via, Changes: a.revisionLines(p, role, c)}
		if c.ActorID != 0 {
			rev.By = c.ActorID.String()
			if !slices.Contains(ids, c.ActorID) {
				ids = append(ids, c.ActorID)
			}
		}
		out.Items = append(out.Items, rev)
	}
	out.People = a.people.Resolve(r.Context(), ids, nil)
	return answer(w, out)
}

// revisionLines words what one revision changed: none for the seed; by record when both sides
// read, else one line per key that differs.
func (a *API) revisionLines(p *i18n.Printer, role roleText, c settings.Change) []string {
	out := []string{}
	if c.Before == nil {
		return out
	}
	base, bp := settings.Decode(a.spec, c.Before)
	next, np := settings.Decode(a.spec, c.After)
	if len(bp)+len(np) > 0 {
		for _, k := range []string{keyStaff, keyModerators, keyGroups, keyGrants, keyScopes} {
			if string(c.Before[k]) != string(c.After[k]) {
				out = append(out, p.Text(msgChange(k, p.Text(msgPartChanged()))))
			}
		}
		return out
	}
	return append(out, a.describe(p, role, access.Diff(base, next), nil, base, next)...)
}
