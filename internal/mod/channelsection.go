package mod

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The Channels page (ADR 0025 §10): the channels, what staff did to them, and the same purges,
// slowmodes and locks the commands run; and the Active page's locked channels.

// listChannels answers GET /channels.
func (m *Module) listChannels(r *http.Request) (Channels, error) {
	v := webapi.ViewerOf(r)
	a := Actor{Member: v.Member}
	vis := m.visibilityOf(v.Member)
	locks, err := m.readLocks(r.Context())
	if err != nil {
		return Channels{}, err
	}
	locked := make(map[snowflake.ID]*ChannelLock, len(locks))
	held := map[snowflake.ID]bool{} // by a lockdown, which refuses /lock
	for i := range locks {
		w := locks[i].wire()
		locked[locks[i].channel] = &w
		held[locks[i].channel] = locks[i].lockdown != 0 && locks[i].state != lockLifting
	}
	out := Channels{Channels: []Channel{}}
	position := map[snowflake.ID]int{}
	for ch := range m.caches.ChannelsForGuild(m.guild) {
		p, err := m.placeOf(ch, false)
		if err != nil || !vis.showsPlace(p) { // a thread without its parent: nobody's to see
			continue
		}
		c := Channel{ID: ch.ID(), Name: ch.Name(), Type: int(ch.Type()), Delay: slowmodeOf(ch), Actions: []string{}, Lock: locked[ch.ID()]}
		if id := ch.ParentID(); id != nil && *id != 0 {
			parent := *id
			c.ParentID = &parent
		}
		for _, action := range channelActions(c.Lock != nil, held[c.ID]) {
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

// channelActions are what can be done to a channel as its lock is.
func channelActions(locked, held bool) []string {
	out := []string{ActionPurge, ActionSlowmode}
	if !held {
		out = append(out, ActionLock)
	}
	if locked {
		out = append(out, ActionUnlock)
	}
	return out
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
	switch action {
	case ActionPurge:
		return !refused(m.purgeKindRefusal(p)) && m.actorLacks(a.Member, p, purgePermission) == 0
	case ActionLock, ActionUnlock:
		return !refused(lockKindRefusal(p)) && (action == ActionUnlock || !archived(p.ch)) &&
			m.actorLacks(a.Member, p, lockPermission(p)) == 0
	default:
		return !refused(slowmodeKindRefusal(p)) && m.actorLacks(a.Member, p, slowmodePermission(p)) == 0
	}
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
		Token: m.previews.put(a.Member.UserID, p.ch.ID(), plan, m.now()), Count: len(plan.ids), From: plan.oldest(), To: plan.newest(),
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

// lockChannel answers POST /channels/{channel}/lock.
func (m *Module) lockChannel(r *http.Request, req Lock) (ChannelAction, error) {
	return m.actInChannel(r, func(a Actor, p place) (Prepared, core.Msg, error) { return m.prepareLock(a, p, req.For, req.Reason) })
}

// unlockChannel answers POST /channels/{channel}/unlock. A thread archived since it was locked is
// read from Discord, and one deleted since is unlocked by whoever sees its row: nothing on Discord
// changes. Of a deleted channel only the owner and Administrators do.
func (m *Module) unlockChannel(r *http.Request, _ Unlock) (ChannelAction, error) {
	id, err := snowflake.Parse(r.PathValue("channel"))
	if _, cached := m.channel(id); err != nil || cached {
		return m.actInChannel(r, m.prepareUnlock)
	}
	a, err := viewerActor(r)
	if err != nil {
		return ChannelAction{}, err
	}
	notFound := &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
	l, locked, err := m.readLock(r.Context(), id)
	if err != nil {
		return ChannelAction{}, err
	}
	vis := m.visibilityOf(a.Member)
	if !locked || !vis.showsLock(l) { // before Discord is asked about any ID
		return ChannelAction{}, notFound
	}
	p, gone, refusal, err := m.uncachedPlace(r.Context(), id)
	var prep Prepared
	switch {
	case gone:
		prep, refusal = m.unlockOf(a, id, actionDetails{}), core.Msg{}
	case err == nil && !refused(refusal):
		if !vis.showsPlace(p) {
			return ChannelAction{}, notFound
		}
		prep, refusal, err = m.prepareUnlock(a, p)
	}
	return m.actionOf(r, id, prep, refusal, err)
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
	return m.actionOf(r, p.ch.ID(), prep, refusal, err)
}

// actionOf runs a prepared action on channel and is its row on the wire.
func (m *Module) actionOf(r *http.Request, channel snowflake.ID, prep Prepared, refusal core.Msg, err error) (ChannelAction, error) {
	out, err := m.carryOut(r, channel.String(), prep, refusal, err)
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

// showsLock is shows for a lock. One of a lockdown, whose action is about no channel, is never a
// thread's.
func (v visibility) showsLock(l channelLock) bool {
	return v.shows(l.channel, l.action.details.Parent, l.action.details.Private)
}

// wireAction is row on the wire.
func (m *Module) wireAction(row channelAction) ChannelAction {
	d := row.details
	out := ChannelAction{
		ID: strconv.FormatInt(row.id, 10), ChannelID: optionalID(row.channel), ChannelName: d.Name, Action: row.action,
		ModeratorID: row.moderator, Source: row.source, State: row.state, Cause: d.Cause, Unclear: d.Unclear,
		CreatedAt: row.createdAt, FinishedAt: row.finishedAt, Delay: d.Delay, Reason: row.reason, EndsAt: row.endsAt,
		EndChanged: d.EndChanged, Kept: d.Kept,
	}
	if ch, ok := m.channel(row.channel); ok {
		out.ChannelName = ch.Name()
	}
	if l := d.Lockdown; l != nil {
		out.Lockdown = &LockdownResult{Channels: l.Channels, Failed: l.Failed}
		if l.Counted {
			out.Lockdown.Done = &l.Done
		}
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
	if f.channels, err = webapi.IDs(r, "channel", MaxFilterIDs); err != nil {
		return actionFilter{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	if f.moderators, err = webapi.IDs(r, "moderator", MaxFilterIDs); err != nil {
		return actionFilter{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	for _, v := range q["action"] {
		if !slices.Contains([]string{ActionPurge, ActionSlowmode, ActionLock, ActionUnlock, ActionLockdown, ActionLockdownEnd}, v) {
			return actionFilter{}, webapi.BadParam("action")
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
		return 0, webapi.BadParam("before")
	}
}

// readLocks are the locks that haven't ended, for a page.
func (m *Module) readLocks(ctx context.Context) (locks []channelLock, err error) {
	if err = m.section.Read(ctx, func(q db.DBTX) (err error) {
		locks, err = listLocks(ctx, q, m.guild, maxLocks)
		return err
	}); err != nil {
		return nil, fmt.Errorf("channel locks: %w", err)
	}
	return locks, nil
}

// readLock is channel's lock that hasn't ended; false without one.
func (m *Module) readLock(ctx context.Context, channel snowflake.ID) (l channelLock, ok bool, err error) {
	if err = m.section.Read(ctx, func(q db.DBTX) (err error) {
		l, ok, err = getLock(ctx, q, m.guild, channel)
		return err
	}); err != nil {
		return channelLock{}, false, fmt.Errorf("channel lock: %w", err)
	}
	return l, ok, nil
}

// wire is l on the wire.
func (l *channelLock) wire() ChannelLock {
	return ChannelLock{State: l.state, EndsAt: l.endsAt, Lockdown: l.byLockdown()}
}

// listActiveChannels answers GET /active/channels: the locks of the channels the viewer sees.
func (m *Module) listActiveChannels(r *http.Request) (ActiveChannels, error) {
	locks, err := m.readLocks(r.Context())
	if err != nil {
		return ActiveChannels{}, err
	}
	v := webapi.ViewerOf(r)
	vis := m.visibilityOf(v.Member)
	out := ActiveChannels{Items: []ActiveChannel{}}
	var ids []snowflake.ID
	for i := range locks {
		l := &locks[i]
		if !vis.showsLock(*l) {
			continue
		}
		item := ActiveChannel{
			ChannelID: l.channel, ChannelName: l.action.details.Name, Lock: l.wire(), ModeratorID: l.action.moderator,
			Reason: l.action.reason, LockedAt: l.createdAt, Cause: string(l.lastError), CanUnlock: v.Can(CapChannels),
		}
		if ch, ok := m.channel(l.channel); ok {
			item.ChannelName, item.Type = ch.Name(), int(ch.Type())
			p, err := m.placeOf(ch, false)
			item.CanUnlock = item.CanUnlock && err == nil && m.mayIn(Actor{Member: v.Member}, p, ActionUnlock)
		} else if l.action.details.Parent != 0 {
			item.Type = int(discord.ChannelTypeGuildPublicThread)
		}
		ids = append(ids, item.ModeratorID)
		out.Items = append(out.Items, item)
	}
	out.People = m.names(r.Context(), ids)
	return out, nil
}
