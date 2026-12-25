package emoji

import (
	"cmp"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/webapi"
)

// The Emoji section's management routes (ADR 0022 §12, managing the server's emoji), under
// emoji.manage: PATCH /emoji/{id} (a rename or a roles change), POST /emoji/delete (up to 25,
// one after another) and GET /emoji/roles, each change through the manage core with the viewer
// as the actor (Via dashboard).

// viewerActor is the request's viewer as an actor through the dashboard.
func viewerActor(r *http.Request) Actor {
	v := webapi.ViewerOf(r)
	return Actor{ID: v.UserID, Name: v.Name, Via: ViaDashboard}
}

// change is the edit as a change of emoji id; false unless it has exactly a name or roles, with its
// base.
func (e EditEmoji) change(id snowflake.ID) (Change, bool) {
	rename := e.Name != nil && e.BaseName != nil
	roles := e.Roles != nil && e.BaseRoles != nil
	switch {
	case rename && e.Roles == nil && e.BaseRoles == nil:
		return Change{ID: id, Kind: ChangeRename, Name: *e.Name, Base: &Base{Name: *e.BaseName}}, true
	case roles && e.Name == nil && e.BaseName == nil:
		return Change{ID: id, Kind: ChangeRoles, Roles: *e.Roles, Base: &Base{Roles: *e.BaseRoles}}, true
	}
	return Change{}, false
}

// patchEmoji answers PATCH /emoji/{id}: exactly one of a name or the roles, with its base; 200 with
// the emoji as it is now, also when nothing changed; 404 not_found, 409 refused, or conflict when
// the base is stale, 503 paused, busy or discord_unavailable.
func (m *Module) patchEmoji(r *http.Request, req EditEmoji) (Edited, error) {
	id, err := snowflake.Parse(r.PathValue("id"))
	if err != nil || id > math.MaxInt64 {
		return Edited{}, webapi.BadRequest()
	}
	c, ok := req.change(id)
	if !ok {
		return Edited{}, webapi.BadRequest()
	}
	out, ref := m.changeOne(r.Context(), viewerActor(r), c)
	if ref.Kind != 0 {
		return Edited{}, manageError(ref)
	}
	if !out.Unchanged {
		summary := "emoji " + out.Emoji.Name + ": roles"
		if c.Kind == ChangeRename {
			summary = "emoji " + out.Emoji.Name + ": rename (" + out.Before.Name + ")"
		}
		webapi.SetAuditSummary(r, summary)
	}
	return Edited{Emoji: wireEmoji(out.Emoji)}, nil
}

// postDelete answers POST /emoji/delete: 1 to MaxDelete distinct IDs (else 400) deleted one
// after another under one management operation, 200 with a result per ID; 503 busy while
// another runs. The audit summary names the emoji deleted, none when nothing was.
func (m *Module) postDelete(r *http.Request, req DeleteEmoji) (DeleteResults, error) {
	if len(req.IDs) == 0 || len(req.IDs) > MaxDelete || hasRepeat(req.IDs) {
		return DeleteResults{}, webapi.BadRequest()
	}
	s, ref := m.BeginManage()
	if ref.Kind != 0 {
		return DeleteResults{}, manageError(ref)
	}
	outs := s.deleteAll(r.Context(), viewerActor(r), req.IDs)
	s.End()
	p := m.locales.ForRequest(r)
	res := DeleteResults{Results: make([]DeleteResult, len(outs))}
	var names []string
	for i, o := range outs {
		res.Results[i] = DeleteResult{ID: o.id, Done: o.done, Msg: p.Text(o.msg)}
		if o.done {
			names = append(names, o.name)
		}
	}
	if len(names) > 0 {
		sp := m.locales.ForServer()
		webapi.SetAuditSummary(r, sp.Text(msgAuditDelete(strings.Join(names, sp.Text(msgListSep())), len(names), len(outs))))
	}
	return res, nil
}

// hasRepeat reports whether ids holds an ID twice.
func hasRepeat(ids []snowflake.ID) bool {
	seen := make(map[snowflake.ID]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			return true
		}
		seen[id] = true
	}
	return false
}

// getRoles answers GET /emoji/roles: the cached roles an emoji's roles may add, and the others
// but @everyone (an emoji may hold them; they keep but can't be added), each highest first.
func (m *Module) getRoles(*http.Request) (Roles, error) {
	out := Roles{Roles: []Role{}, Fixed: []Role{}}
	for r := range m.caches.Roles(m.guild) {
		if r.ID == m.guild {
			continue
		}
		role := Role{ID: r.ID, Name: r.Name, Color: r.Color, Position: r.Position}
		if addableRole(m.guild, r) {
			out.Roles = append(out.Roles, role)
		} else {
			out.Fixed = append(out.Fixed, role)
		}
	}
	byRank := func(x, y Role) int { return cmp.Or(cmp.Compare(y.Position, x.Position), cmp.Compare(x.ID, y.ID)) }
	slices.SortFunc(out.Roles, byRank)
	slices.SortFunc(out.Fixed, byRank)
	return out, nil
}

// manageError is a change's refusal as the management routes answer it: 404 not_found, 409
// conflict, 503 paused (with the pause's end), busy or discord_unavailable, else 409 refused.
func manageError(r Refusal) error {
	switch r.Kind {
	case NotFound:
		return &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound, Msg: r.Msg}
	case Stale:
		return &webapi.Error{Status: http.StatusConflict, Code: webapi.CodeConflict}
	case Paused:
		return pausedError(r.Until)
	default:
		return refusalError(r)
	}
}
