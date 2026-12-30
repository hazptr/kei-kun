package updates

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"time"
	"uuid"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's Status updates section (ADR 0044 §3), all of it under updates.manage. A refused change is 422
// validation, naming the fields it is about; one of an update that changed since it was read is 409 conflict.

var _ webapi.Provider = (*Module)(nil)

// Title implements webapi.Provider.
func (*Module) Title() core.Msg { return msgSectionTitle() }

// Cap implements webapi.Provider.
func (*Module) Cap() core.CapID { return CapManage }

// API implements webapi.Provider.
func (m *Module) API(r *webapi.Router) {
	all := r.Need(CapManage)
	w := all.Within(changeTimeout)
	r.Home(PathUpdates)
	webapi.Get(all, PathUpdates, m.listUpdates)
	webapi.Post(w, PathUpdates, m.createUpdate)
	webapi.GetPlain(all, PathUpdate, m.getUpdate)
	webapi.Patch(w, PathUpdate, m.editUpdate)
	webapi.Delete(w, PathUpdate, m.discardUpdate)
	webapi.Post(w, PathPost, m.postUpdate)
	webapi.Post(w, PathSend, m.sendUpdate)
	webapi.Post(w.Confirm(), PathEnd, m.endUpdate) // its links are dead then
	webapi.Get(all, PathExtensions, m.findExtensions)
	webapi.GetPlain(all, PathChannels, m.channels)
}

// listUpdates answers GET /updates.
func (m *Module) listUpdates(r *http.Request) (Updates, error) {
	if err := webapi.Params(r, "state", "before", "limit"); err != nil {
		return Updates{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	limit, err := webapi.Limit(r)
	if err != nil {
		return Updates{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	state, given, err := webapi.Text(r, "state")
	if err != nil {
		return Updates{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	if !given {
		state = string(StateUp)
	}
	if !slices.Contains([]State{StateDraft, StateUp, StateEnded}, State(state)) {
		return Updates{}, webapi.BadParam("state")
	}
	var before *position
	if c := r.URL.Query().Get("before"); c != "" {
		before = &position{}
		if err := webapi.DecodeCursor(c, before); err != nil {
			return Updates{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
		}
	}
	var rows []update
	ctx := r.Context()
	if err := db.Read(ctx, m.pool, func(q db.DBTX) (err error) {
		rows, err = page(ctx, q, m.guild, State(state), before, limit+1)
		return err
	}); err != nil {
		return Updates{}, err
	}
	out := Updates{Items: []Row{}}
	if len(rows) > limit {
		rows = rows[:limit]
		out.Next = webapi.Cursor(position{At: rows[limit-1].updatedAt, ID: rows[limit-1].id})
	}
	word := m.updated()
	for i := range rows {
		u := &rows[i]
		row := Row{
			ID: u.id.String(), Title: u.title, Names: []string{}, Status: u.status(), Unpublished: u.unpublished(), Outdated: u.outdated(word),
			UpdatedAt: u.updatedAt,
		}
		for _, a := range u.names {
			row.Names = append(row.Names, a.name)
		}
		out.Items = append(out.Items, row)
	}
	return out, nil
}

// getUpdate answers GET /updates/{id}.
func (m *Module) getUpdate(r *http.Request) (Update, error) {
	id, err := target(r)
	if err != nil {
		return Update{}, err
	}
	u, err := load(r.Context(), m.pool, m.guild, id)
	return m.answer(r, &u, nil, err)
}

// createUpdate answers POST /updates.
func (m *Module) createUpdate(r *http.Request, req CreateUpdate) (Update, error) {
	id, ok := parseID(req.ID)
	if !ok {
		return Update{}, webapi.BadRequest()
	}
	return m.changed(r, msgAuditCreated, func(ctx context.Context, by snowflake.ID) (update, bool, error) {
		return m.write(ctx, id, by, &req.Update)
	})
}

// editUpdate answers PATCH /updates/{id}.
func (m *Module) editUpdate(r *http.Request, req EditUpdate) (Update, error) {
	id, err := target(r)
	if err != nil {
		return Update{}, err
	}
	return m.changed(r, msgAuditEdited, func(ctx context.Context, by snowflake.ID) (update, bool, error) {
		return m.rewrite(ctx, id, by, req.BaseUpdatedAt, &req.Update)
	})
}

// postUpdate answers POST /updates/{id}/post.
func (m *Module) postUpdate(r *http.Request, req PostUpdate) (Update, error) {
	id, err := target(r)
	if err != nil {
		return Update{}, err
	}
	return m.changed(r, msgAuditPosted, func(ctx context.Context, _ snowflake.ID) (update, bool, error) {
		return m.put(ctx, id, req.BaseUpdatedAt)
	})
}

// sendUpdate answers POST /updates/{id}/send.
func (m *Module) sendUpdate(r *http.Request, _ struct{}) (Update, error) {
	id, err := target(r)
	if err != nil {
		return Update{}, err
	}
	return m.changed(r, msgAuditPosted, func(ctx context.Context, _ snowflake.ID) (update, bool, error) { return m.again(ctx, id) })
}

// endUpdate answers POST /updates/{id}/end.
func (m *Module) endUpdate(r *http.Request, _ struct{}) (Update, error) {
	id, err := target(r)
	if err != nil {
		return Update{}, err
	}
	return m.changed(r, msgAuditEnded, func(ctx context.Context, by snowflake.ID) (update, bool, error) {
		return m.finish(ctx, id, by, time.Time{})
	})
}

// discardUpdate answers DELETE /updates/{id}.
func (m *Module) discardUpdate(r *http.Request) (Discarded, error) {
	id, err := target(r)
	if err != nil {
		return Discarded{}, err
	}
	title, err := m.drop(r.Context(), id, time.Time{})
	if err != nil {
		return Discarded{}, m.refuse(r, err)
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(msgAuditDiscarded(title)))
	return Discarded{ID: id.String()}, nil
}

// changed answers a change made by do, which the audit trail has as summary when it did something.
func (m *Module) changed(r *http.Request, summary func(title string) core.Msg,
	do func(ctx context.Context, by snowflake.ID) (u update, did bool, err error),
) (Update, error) {
	v, err := webapi.Changer(r)
	if err != nil {
		return Update{}, err //nolint:wrapcheck // the gate lets no request through without one
	}
	u, did, err := do(r.Context(), v.UserID)
	if !did {
		summary = nil
	}
	return m.answer(r, &u, summary, err)
}

// findExtensions answers GET /extensions.
func (m *Module) findExtensions(r *http.Request) (Extensions, error) {
	if err := webapi.Params(r, "q"); err != nil {
		return Extensions{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	text, _, err := webapi.Text(r, "q")
	if err != nil {
		return Extensions{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	var out Extensions
	ctx := r.Context()
	if err := db.Read(ctx, m.pool, func(q db.DBTX) (err error) {
		out.Items, err = m.search(ctx, q, text)
		return err
	}); err != nil {
		return Extensions{}, err
	}
	return out, nil
}

// channels answers GET /channels. For display only: Post checks the channel again.
func (m *Module) channels(r *http.Request) (Channels, error) {
	out := Channels{
		Channels: pickers.ChannelsFor(m.caches, m.guild, webapi.ViewerOf(r)).Channels, Room: frameRoom(), Updated: shownWord(m.updated()),
	}
	if ch, ok := m.caches.Channel(m.settings.Current().Channel); ok {
		out.Target = &Target{Name: ch.Name(), News: ch.Type() == discord.ChannelTypeGuildNews, Missing: m.missing(ch, Permissions)}
	}
	return out, nil
}

// parseID reads an update's ID: any text of a UUID but the zero one. Answers write it with dashes.
func parseID(s string) (uuid.UUID, bool) {
	id, err := uuid.Parse(s)
	return id, err == nil && id != uuid.Nil()
}

// target is the update {id} names; 404 for what isn't an ID.
func target(r *http.Request) (uuid.UUID, error) {
	id, ok := parseID(r.PathValue("id"))
	if !ok {
		return uuid.Nil(), webapi.NotFound()
	}
	return id, nil
}

// answer is u for the viewer, with the audit summary of what was done to it (nil: nothing), or err.
func (m *Module) answer(r *http.Request, u *update, summary func(title string) core.Msg, err error) (Update, error) {
	if err != nil {
		return Update{}, m.refuse(r, err)
	}
	if summary != nil {
		webapi.SetAuditSummary(r, m.locales.ForServer().Text(summary(u.title)))
	}
	return m.view(r, u)
}

// view is u for an answer.
func (m *Module) view(r *http.Request, u *update) (Update, error) {
	ctx := r.Context()
	out := Update{
		ID: u.id.String(), Status: u.status(), Unpublished: u.unpublished(), Outdated: u.outdated(m.updated()),
		News: u.post.published != nil || m.isNews(u.post.channel), Published: u.published(),
		Input:     Input{Title: u.title, Text: u.text, Short: u.short, Publish: u.publish, Extensions: []string{}, Names: []string{}},
		CreatedAt: u.createdAt, CreatedBy: u.createdBy, EditedAt: when(u.editedAt), PostedAt: when(u.postedAt), EndedAt: when(u.endedAt),
		UpdatedAt: u.updatedAt,
	}
	by := []snowflake.ID{u.createdBy}
	if u.editedBy != 0 {
		out.EditedBy = &u.editedBy
		by = append(by, u.editedBy)
	}
	if u.endedBy != 0 {
		out.EndedBy = &u.endedBy
		by = append(by, u.endedBy)
	}
	for _, a := range u.names {
		if a.pkg == "" {
			out.Input.Names = append(out.Input.Names, a.name)
		} else {
			out.Input.Extensions = append(out.Input.Extensions, a.pkg)
		}
	}
	if u.post.message != 0 {
		out.URL = discord.MessageURL(m.guild, u.post.channel, u.post.message)
	}
	if why := m.problem(u).why; why.ID != "" {
		out.Problem = m.locales.ForRequest(r).Text(why)
	}
	var err error
	if out.ListedNames, err = m.listedNames(ctx, out.Input.Names); err != nil {
		return Update{}, err
	}
	if out.Linked, err = links(ctx, m.pool, m.guild, u); err != nil {
		return Update{}, err
	}
	if out.Extensions, err = m.shownExtensions(ctx, u); err != nil {
		return Update{}, err
	}
	slices.Sort(by)
	out.People = m.people.Resolve(ctx, slices.Compact(by), nil)
	return out, nil
}

// shownExtensions are the extensions u is about, with what is listed of them now.
func (m *Module) shownExtensions(ctx context.Context, u *update) ([]Extension, error) {
	picked := u.extensions(MaxExtensions)
	pkgs := make([]string, len(picked))
	for i, a := range picked {
		pkgs[i] = a.pkg
	}
	listed, err := m.extensions(ctx, pkgs)
	if err != nil {
		return nil, err
	}
	f := fields{title: u.title, text: u.text, names: slices.Clone(picked)}
	for i := range f.names {
		f.names[i].name = cmp.Or(listed[f.names[i].pkg].Name, f.names[i].name)
	}
	f.keepNames(picked)
	out := make([]Extension, len(picked))
	for i, a := range f.names {
		now := listed[a.pkg]
		name, version := a.name, cmp.Or(now.Version, a.version)
		out[i] = Extension{
			Pkg: a.pkg, Name: name, Lang: now.Lang, Version: version, Listed: now.Listed, Shown: shown(name, version), Room: roomOf(name),
		}
	}
	return out, nil
}

// when is t for the wire; nil for never.
func when(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// refuse is err as the viewer gets it.
func (m *Module) refuse(r *http.Request, err error) error {
	if bad, ok := errors.AsType[webapi.Refusals](err); ok {
		return bad.Answer(m.locales.ForRequest(r))
	}
	if had, ok := errors.AsType[*writtenError](err); ok {
		return &webapi.Error{Status: http.StatusConflict, Code: CodeAlreadyWritten, Msg: msgAlreadyWritten(), Data: AlreadyWritten{ID: had.id.String()}}
	}
	switch {
	case errors.Is(err, errGone):
		return webapi.NotFound()
	case errors.Is(err, errStale):
		return &webapi.Error{Status: http.StatusConflict, Code: webapi.CodeConflict, Msg: msgEditStale()}
	case errors.Is(err, errRemoving):
		return &webapi.Error{Status: http.StatusConflict, Code: CodeRemoving, Msg: msgRemoving()}
	case errors.Is(err, errOff):
		return &webapi.Error{Status: http.StatusConflict, Code: CodeOff, Msg: msgOff()}
	case errors.Is(err, errNotCached):
		return &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable}
	}
	return err
}
