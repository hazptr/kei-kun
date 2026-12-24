package levels

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// lookupTimeout bounds reading a change's target from Discord.
const lookupTimeout = 5 * time.Second

// pathUser is the request's {user}; 404 for what isn't an ID.
func pathUser(r *http.Request) (snowflake.ID, error) {
	v := r.PathValue("user")
	id, err := snowflake.Parse(v)
	if err != nil || id == 0 || id >= 1<<63 || strings.HasPrefix(v, "+") {
		return 0, &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	}
	return id, nil
}

// getMember answers GET /members/{user}: their levels, and for a viewer with levels.xp the changes
// made to them.
func (m *Module) getMember(r *http.Request) (MemberLevels, error) {
	if err := webapi.Params(r); err != nil {
		return MemberLevels{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	user, err := pathUser(r)
	if err != nil {
		return MemberLevels{}, err
	}
	ctx := r.Context()
	v, err := m.readRank(ctx, &rankMember{person: people.Person{ID: user}})
	if err != nil {
		return MemberLevels{}, fmt.Errorf("member levels: %w", err)
	}
	out := MemberLevels{
		XP: v.XP, Level: v.Level, Into: v.Into, Need: v.Need, Rank: int64(v.Rank), People: map[snowflake.ID]people.Person{},
	}
	if !v.Imported {
		out.Messages = &v.Messages
	}
	if !webapi.ViewerOf(r).Can(CapXP) {
		return out, nil
	}
	if out.Changes, err = m.changes.memberChanges(ctx, user, MemberChanges); err != nil {
		return MemberLevels{}, fmt.Errorf("member levels: %w", err)
	}
	var actors []snowflake.ID
	for _, c := range out.Changes {
		if c.Actor != nil {
			actors = append(actors, *c.Actor)
		}
	}
	if len(actors) > 0 {
		out.People = m.people.Resolve(ctx, actors, nil)
	}
	return out, nil
}

// xpTarget reads the member whose XP is changed from Discord: whether they are in the server.
func (m *Module) xpTarget(r *http.Request) (id snowflake.ID, inServer bool, err error) {
	if id, err = pathUser(r); err != nil {
		return 0, false, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), lookupTimeout)
	defer cancel()
	u, mem, err := people.Find(ctx, m.rest, m.guild, id)
	switch {
	case errors.Is(err, people.ErrNoUser):
		return 0, false, &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	case err != nil && r.Context().Err() != nil:
		return 0, false, fmt.Errorf("xp target: %w", err)
	case err != nil:
		m.log.WarnContext(ctx, "read xp target", slog.Any("err", err))
		return 0, false, &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable}
	case u.Bot || u.System:
		return 0, false, m.refuseXP(r, "", msgBot())
	}
	return id, mem != nil, nil
}

// refuseXP is 422 validation for field, msg saying why.
func (m *Module) refuseXP(r *http.Request, field string, msg core.Msg) error {
	return &webapi.Error{
		Status: http.StatusUnprocessableEntity, Code: webapi.CodeValidation, Msg: msg,
		Fields: []webapi.FieldError{{Field: field, Code: string(msg.ID), Message: m.locales.ForRequest(r).Text(msg)}},
	}
}

// adjustXP answers POST /members/{user}/xp: the change /xp makes, by the viewer. Refused while levels
// is Off: a change is posted to the mod log.
func (m *Module) adjustXP(r *http.Request, req XPChange) (XPChanged, error) {
	if m.off {
		return XPChanged{}, m.refuseXP(r, "", msgFeatureOff())
	}
	switch req.Op {
	case XPSet, XPAdd, XPRemove:
	default:
		return XPChanged{}, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest}
	}
	if req.Once == "" || len(req.Once) > MaxXPOnce || strings.ContainsRune(req.Once, 0) {
		return XPChanged{}, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadRequest}
	}
	reason := strings.TrimSpace(req.Reason)
	if field, msg := xpRefusal(req.Op, req.Amount, reason); msg.ID != "" {
		return XPChanged{}, m.refuseXP(r, field, msg)
	}
	looked := m.mono()
	user, in, err := m.xpTarget(r)
	if err != nil {
		return XPChanged{}, err
	}
	e := &xpEdit{
		user: user, actor: webapi.ViewerOf(r).UserID, inServer: in, looked: looked, op: req.Op, amount: req.Amount, reason: reason,
		via: XPViaDashboard, request: req.Once,
	}
	if req.Op == XPSet {
		e.base = &req.Base
	}
	got, err := m.changeXP(r.Context(), e)
	switch {
	case errors.Is(err, errXPSame):
		return XPChanged{}, m.refuseXP(r, "amount", msgXpSame())
	case errors.Is(err, errXPStale):
		return XPChanged{}, &webapi.Error{Status: http.StatusConflict, Code: webapi.CodeConflict, Msg: msgXpStale()}
	case errors.Is(err, errXPReused):
		return XPChanged{}, m.refuseXP(r, "", msgXpReused())
	case errors.Is(err, errXPUnsaved):
		m.log.WarnContext(r.Context(), "xp not changed", slog.Any("err", err))
		return XPChanged{}, &webapi.Error{Status: http.StatusServiceUnavailable, Code: CodeXPUnsaved, Msg: msgXpUnsaved()}
	case err != nil: // it may have been made: the dialog sends it again under the same Once
		return XPChanged{}, fmt.Errorf("adjust xp: %w", err)
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(msgAuditXp(user.String(), int(got.old), int(got.new))))
	return XPChanged{OldXP: got.old, NewXP: got.new, OldLevel: Level(got.old), NewLevel: Level(got.new)}, nil
}
