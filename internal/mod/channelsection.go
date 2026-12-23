package mod

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The Channels page (ADR 0025 §10): the channels, what staff did to them, and the same purges and
// slowmodes the commands run.

// listChannels answers GET /channels.
func (m *Module) listChannels(r *http.Request) (Channels, error) {
	v := webapi.ViewerOf(r)
	a := Actor{Member: v.Member}
	vis := m.visibilityOf(v.Member)
	out := Channels{Channels: []Channel{}}
	position := map[snowflake.ID]int{}
	for ch := range m.caches.ChannelsForGuild(m.guild) {
		p, err := m.placeOf(ch, false)
		if err != nil || !vis.showsPlace(p) { // a thread without its parent: nobody's to see
			continue
		}
		c := Channel{ID: ch.ID(), Name: ch.Name(), Type: int(ch.Type()), Delay: slowmodeOf(ch), Actions: []string{}}
		if id := ch.ParentID(); id != nil && *id != 0 {
			parent := *id
			c.ParentID = &parent
		}
		for _, action := range []string{ActionPurge, ActionSlowmode} {
			if v.Can(channelCap(action)) && m.mayIn(a, p, action) {
				c.Actions = append(c.Actions, action)
			}
		}
		position[c.ID] = ch.Position()
		out.Channels = append(out.Channels, c)
	}
	slices.SortFunc(out.Channels, func(x, y Channel) int {
		return cmp.Or(cmp.Compare(position[x.ID], position[y.ID]), cmp.Compare(x.ID, y.ID))
	})
	return out, nil
}

// channelCap is the capability action takes.
func channelCap(action string) core.CapID {
	if action == ActionPurge {
		return CapPurge
	}
	return CapChannels
}

// mayIn reports whether action is offered to a in p: the channel has it and a may take it there. What
// the bot lacks is the action's own refusal, which names it.
func (m *Module) mayIn(a Actor, p place, action string) bool {
	if action == ActionPurge {
		return !refused(m.purgeKindRefusal(p)) && m.actorLacks(a.Member, p, purgePermission) == 0
	}
	return !refused(slowmodeKindRefusal(p)) && m.actorLacks(a.Member, p, slowmodePermission(p)) == 0
}

// pathPlace is the channel {channel} of the request, one its viewer can see; else 404.
func (m *Module) pathPlace(r *http.Request) (place, error) {
	notFound := &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	id, err := snowflake.Parse(r.PathValue("channel"))
	if err != nil {
		return place{}, notFound
	}
	ch, ok := m.channel(id)
	if !ok {
		return place{}, notFound
	}
	p, err := m.placeOf(ch, false)
	if err != nil || !m.visibilityOf(webapi.ViewerOf(r).Member).showsPlace(p) {
		return place{}, notFound
	}
	return p, nil
}

// previewPurge answers POST /channels/{channel}/purge/preview.
func (m *Module) previewPurge(r *http.Request, req PurgeFilter) (PurgePreview, error) {
	a, err := viewerActor(r)
	if err != nil {
		return PurgePreview{}, err
	}
	p, err := m.pathPlace(r)
	if err != nil {
		return PurgePreview{}, err
	}
	plan, refusal, err := m.preparePurge(r.Context(), a, p, purgeOptions{
		Count: req.Count, Member: req.Member, Only: req.Only, Contains: req.Contains, Before: req.Before, After: req.After,
	})
	if failure := m.notTried(r, p.ch.ID().String(), refusal, err); failure != nil {
		return PurgePreview{}, failure
	}
	return PurgePreview{
		Token: m.previews.put(a.Member.UserID, plan, m.now()), Count: len(plan.ids), From: plan.oldest(), To: plan.newest(),
		Kept: plan.kept, Scanned: plan.scanned,
	}, nil
}

// purgeChannel answers POST /channels/{channel}/purge.
func (m *Module) purgeChannel(r *http.Request, req PurgeConfirm) (ChannelAction, error) {
	return m.actInChannel(r, func(a Actor, p place) (Prepared, core.Msg, error) {
		plan, ok := m.previews.take(req.Token, a.Member.UserID, p.ch.ID(), m.now())
		if !ok {
			return Prepared{}, msgExpired(), nil
		}
		return m.prepareDelete(a, p, plan)
	})
}

// setSlowmode answers POST /channels/{channel}/slowmode.
func (m *Module) setSlowmode(r *http.Request, req Slowmode) (ChannelAction, error) {
	return m.actInChannel(r, func(a Actor, p place) (Prepared, core.Msg, error) { return m.prepareSlowmode(a, p, req.Delay) })
}

// actInChannel runs the action prepare makes in {channel}, and answers with its row, as the action
// holds it: once Discord took it, no failed read may make it an error.
func (m *Module) actInChannel(r *http.Request, prepare func(a Actor, p place) (Prepared, core.Msg, error)) (ChannelAction, error) {
	a, err := viewerActor(r)
	if err != nil {
		return ChannelAction{}, err
	}
	p, err := m.pathPlace(r)
	if err != nil {
		return ChannelAction{}, err
	}
	prep, refusal, err := prepare(a, p)
	out, err := m.carryOut(r, p.ch.ID().String(), prep, refusal, err)
	if err != nil {
		return ChannelAction{}, err
	}
	return m.wireAction(out.Row), nil
}

// getChannelAction answers GET /channel-actions/{id}.
func (m *Module) getChannelAction(r *http.Request) (ChannelAction, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return ChannelAction{}, &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	}
	return m.actionView(r, id)
}

// actionView is the row id for the request's viewer; 404 for none, or one of a channel they can't
// see.
func (m *Module) actionView(r *http.Request, id int64) (ChannelAction, error) {
	var (
		row   channelAction
		found bool
	)
	ctx := r.Context()
	if err := m.section.Read(ctx, func(q db.DBTX) (err error) {
		row, found, err = getAction(ctx, q, m.guild, id)
		return err
	}); err != nil {
		return ChannelAction{}, fmt.Errorf("channel action: %w", err)
	}
	if !found || !m.visibilityOf(webapi.ViewerOf(r).Member).showsRow(row) {
		return ChannelAction{}, &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	}
	return m.wireAction(row), nil
}

// showsRow is shows for a row, which one without a channel always is.
func (v visibility) showsRow(row channelAction) bool {
	return row.channel == 0 || v.shows(row.channel, row.details.Parent, row.details.Private)
}

// wireAction is row on the wire.
func (m *Module) wireAction(row channelAction) ChannelAction {
	d := row.details
	out := ChannelAction{
		ID: strconv.FormatInt(row.id, 10), ChannelID: optionalID(row.channel), ChannelName: d.Name, Action: row.action,
		ModeratorID: row.moderator, Source: row.source, State: row.state, Cause: d.Cause, Unclear: d.Unclear,
		CreatedAt: row.createdAt, FinishedAt: row.finishedAt, Delay: d.Delay,
	}
	if ch, ok := m.channel(row.channel); ok {
		out.ChannelName = ch.Name()
	}
	if p := d.Purge; p != nil {
		out.Purge = &Purge{
			Asked: p.Asked, Deleted: p.Deleted, From: p.Oldest.Time(), To: p.Newest.Time(), Member: optionalID(p.Filters.Member),
			Only: p.Filters.Only, Contains: p.Filters.Contains,
		}
	}
	return out
}

// actionCursor is the history's position: the last row's ID.
type actionCursor struct {
	ID int64 `json:"id"`
}

// listChannelActions answers GET /channel-actions.
func (m *Module) listChannelActions(r *http.Request) (ChannelActions, error) {
	f, err := parseActionFilter(r)
	if err != nil {
		return ChannelActions{}, err
	}
	limit := f.limit
	f.limit++ // one more tells whether a next page exists
	vis := m.visibilityOf(webapi.ViewerOf(r).Member)
	var rows []channelAction
	ctx := r.Context()
	if err = m.section.Read(ctx, func(q db.DBTX) (err error) {
		rows, err = listActions(ctx, q, m.guild, f, vis)
		return err
	}); err != nil {
		return ChannelActions{}, fmt.Errorf("channel actions: %w", err)
	}
	page := ChannelActions{Items: make([]ChannelAction, 0, len(rows))}
	if len(rows) > limit {
		rows = rows[:limit]
		page.Next = webapi.Cursor(actionCursor{ID: rows[limit-1].id})
	}
	ids := make([]snowflake.ID, 0, 2*len(rows))
	for i := range rows {
		page.Items = append(page.Items, m.wireAction(rows[i]))
		ids = append(ids, rows[i].moderator)
		if p := rows[i].details.Purge; p != nil && p.Filters.Member != 0 {
			ids = append(ids, p.Filters.Member)
		}
	}
	page.People = m.names(ctx, ids)
	return page, nil
}

// parseActionFilter reads GET /channel-actions's parameters, as parseCaseFilter does the cases'.
func parseActionFilter(r *http.Request) (actionFilter, error) {
	if err := webapi.Params(r, "channel", "moderator", "action", "before", "limit"); err != nil {
		return actionFilter{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	var (
		q   = r.URL.Query()
		f   actionFilter
		err error
	)
	if f.channels, err = parseIDs(q, "channel"); err != nil {
		return actionFilter{}, err
	}
	if f.moderators, err = parseIDs(q, "moderator"); err != nil {
		return actionFilter{}, err
	}
	for _, v := range q["action"] {
		if v != ActionPurge && v != ActionSlowmode {
			return actionFilter{}, badParam("action")
		}
		f.actions = append(f.actions, v)
	}
	if f.before, err = parseBefore(q); err != nil {
		return actionFilter{}, err
	}
	if f.limit, err = webapi.Limit(r); err != nil {
		return actionFilter{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	return f, nil
}

// parseBefore is the ID the cursor before holds; 0 without one.
func parseBefore(q url.Values) (int64, error) {
	switch v := q["before"]; len(v) {
	case 0:
		return 0, nil
	case 1:
		var c actionCursor
		if err := webapi.DecodeCursor(v[0], &c); err != nil {
			return 0, err //nolint:wrapcheck // a *webapi.Error for the viewer
		}
		if c.ID < 1 {
			return 0, &webapi.Error{Status: http.StatusBadRequest, Code: webapi.CodeBadCursor}
		}
		return c.ID, nil
	default:
		return 0, badParam("before")
	}
}
