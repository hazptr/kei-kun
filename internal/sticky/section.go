package sticky

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/duration"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's Sticky messages section (ADR 0024): the stickies of the channels a staff member
// may see (dashboard.use), read from memory; their changes under sticky.manage. A sticky of a
// hidden channel is 404. A refused sticky is 422 validation naming its fields; one changed since
// the editor opened it is 409 conflict.

var _ webapi.Provider = (*Module)(nil)

// Title implements webapi.Provider.
func (*Module) Title() core.Msg { return msgSectionTitle() }

// Cap implements webapi.Provider: every staff member may view the section (dashboard.use).
func (*Module) Cap() core.CapID { return webapi.CapUse }

// API implements webapi.Provider: reading under dashboard.use, the changes under sticky.manage.
func (m *Module) API(r *webapi.Router) {
	all, w := r.Need(webapi.CapUse), r.Need(CapManage)
	webapi.Get(all, PathStickies, m.listStickies)
	webapi.Post(w, PathStickies, m.createSticky)
	webapi.Get(all, PathSticky, m.getSticky)
	webapi.Patch(w, PathSticky, m.editSticky)
	webapi.Delete(w, PathSticky, m.deleteSticky)
	webapi.Patch(w, PathEnabled, m.switchSticky)
	webapi.Get(all, PathChannels, m.channels)
}

// The refusals of a change that aren't a field's.
var (
	errGone    = errors.New("no such sticky")
	errStale   = errors.New("sticky changed since the editor loaded it")
	errNotYet  = errors.New("stickies not loaded")
	errNoActor = errors.New("no viewer")
)

// supported reports whether a sticky can be in a channel of type t: text and announcement
// channels. A thread archives, and a forum or voice channel has no list of messages to end.
func supported(t discord.ChannelType) bool {
	return t == discord.ChannelTypeGuildText || t == discord.ChannelTypeGuildNews
}

// sees reports for a channel's sticky whether the viewer may see it: those of the channels they
// see, and those of deleted channels for who can delete them.
func (m *Module) sees(r *http.Request) func(channel snowflake.ID) bool {
	v := webapi.ViewerOf(r)
	see := pickers.Sees(m.caches, m.guild, v)
	return func(channel snowflake.ID) bool {
		if ch, ok := m.caches.Channel(channel); ok {
			return see(ch)
		}
		return v.Can(CapManage)
	}
}

// listStickies answers GET /stickies: the visible ones by channel position, deleted channels last.
func (m *Module) listStickies(r *http.Request) (Stickies, error) {
	sees := m.sees(r)
	type placed struct {
		row Row
		pos int
	}
	var rows []placed
	m.mu.Lock()
	loaded := m.loaded
	entries := make([]entry, 0, len(m.stickies))
	for _, e := range m.stickies {
		if !e.deleted {
			entries = append(entries, *e)
		}
	}
	m.mu.Unlock()
	if !loaded {
		return Stickies{}, errNotYet
	}
	for i := range entries {
		e := &entries[i]
		if !sees(e.channel) {
			continue
		}
		p := placed{row: Row{
			Post: m.post(r, e), Kind: e.body.kind(), Preview: e.body.preview(), Enabled: e.enabled, UpdatedAt: e.updatedAt,
		}, pos: 1 << 30}
		if emb := e.body.Embed; emb != nil {
			p.row.Title, p.row.Color = emb.Title, emb.Color
		}
		if ch, ok := m.caches.Channel(e.channel); ok {
			p.pos = ch.Position()
		}
		rows = append(rows, p)
	}
	slices.SortFunc(rows, func(x, y placed) int {
		return cmp.Or(cmp.Compare(x.pos, y.pos), cmp.Compare(x.row.Post.ChannelID, y.row.Post.ChannelID))
	})
	out := Stickies{Items: make([]Row, len(rows))}
	for i := range rows {
		out.Items[i] = rows[i].row
	}
	return out, nil
}

// post is what became of e in its channel.
func (m *Module) post(r *http.Request, e *entry) Post {
	ch, cached := m.caches.Channel(e.channel)
	p := Post{ChannelID: e.channel, State: e.state(cached, m.inShadow)}
	if cached {
		p.Channel = ch.Name()
	}
	if e.problem != nil {
		p.Problem = m.locales.ForRequest(r).Text(e.problem.msg)
	}
	if m.inShadow { // its copies are virtual
		return p
	}
	if at := e.posted.at; !at.IsZero() {
		p.PostedAt = &at
	}
	if id := e.posted.message; id != 0 {
		p.URL = discord.MessageURL(m.guild, e.channel, id)
	}
	return p
}

// getSticky answers GET /stickies/{channel}.
func (m *Module) getSticky(r *http.Request) (Sticky, error) {
	channel, err := m.pathChannel(r)
	if err != nil {
		return Sticky{}, err
	}
	return m.view(r, channel)
}

// view is channel's sticky for an answer; 404 without one.
func (m *Module) view(r *http.Request, channel snowflake.ID) (Sticky, error) {
	var e entry
	if !m.with(channel, func(cur *entry) { e = *cur }) || e.deleted {
		return Sticky{}, notFound()
	}
	var ids []snowflake.ID
	for _, by := range []*snowflake.ID{e.createdBy, e.updatedBy} {
		if by != nil && !slices.Contains(ids, *by) {
			ids = append(ids, *by)
		}
	}
	return Sticky{
		Post: m.post(r, &e),
		Input: Input{
			Kind: e.body.kind(), Content: e.body.Content, Embed: e.body.Embed, Quiet: duration.Format(e.quiet), Every: e.every,
			Enabled: e.enabled,
		},
		CreatedAt: e.createdAt, UpdatedAt: e.updatedAt, CreatedBy: e.createdBy, UpdatedBy: e.updatedBy,
		People: m.people.Resolve(r.Context(), ids, nil),
	}, nil
}

// createSticky answers POST /stickies: the new sticky.
func (m *Module) createSticky(r *http.Request, req CreateSticky) (Sticky, error) {
	by, err := viewer(r)
	if err != nil {
		return Sticky{}, err
	}
	var bad refusals
	if ch, ok := m.caches.Channel(req.ChannelID); !ok || !supported(ch.Type()) || !m.sees(r)(req.ChannelID) {
		bad.add(fieldChannel, msgChannelInvalid())
	}
	if err := m.create(r.Context(), by, req.ChannelID, &req.Sticky, bad); err != nil {
		return Sticky{}, m.answer(r, err)
	}
	return m.changed(r, req.ChannelID, msgAuditCreated)
}

// editSticky answers PATCH /stickies/{channel}: the sticky with its new fields.
func (m *Module) editSticky(r *http.Request, req EditSticky) (Sticky, error) {
	channel, by, err := m.target(r)
	if err != nil {
		return Sticky{}, err
	}
	f, bad := clean(&req.Sticky)
	if len(bad) > 0 {
		return Sticky{}, m.answer(r, bad)
	}
	if err := m.update(r.Context(), by, channel, req.BaseUpdatedAt, func(*fields) fields { return f }); err != nil {
		return Sticky{}, m.answer(r, err)
	}
	return m.changed(r, channel, msgAuditEdited)
}

// switchSticky answers PATCH /stickies/{channel}/enabled: the sticky switched on or off.
func (m *Module) switchSticky(r *http.Request, req SetEnabled) (Sticky, error) {
	channel, by, err := m.target(r)
	if err != nil {
		return Sticky{}, err
	}
	if err := m.update(r.Context(), by, channel, req.BaseUpdatedAt, func(old *fields) fields {
		f := *old
		f.enabled = req.Enabled
		return f
	}); err != nil {
		return Sticky{}, m.answer(r, err)
	}
	if req.Enabled {
		return m.changed(r, channel, msgAuditEnabled)
	}
	return m.changed(r, channel, msgAuditDisabled)
}

// deleteSticky answers DELETE /stickies/{channel}.
func (m *Module) deleteSticky(r *http.Request) (Deleted, error) {
	channel, _, err := m.target(r)
	if err != nil {
		return Deleted{}, err
	}
	if err := m.remove(r.Context(), channel); err != nil {
		return Deleted{}, m.answer(r, err)
	}
	m.audit(r, channel, msgAuditDeleted)
	return Deleted{ChannelID: channel}, nil
}

// create saves a new sticky of channel; bad are the refusals found already.
func (m *Module) create(ctx context.Context, by, channel snowflake.ID, in *Input, bad refusals) error {
	f, more := clean(in)
	if bad = append(bad, more...); len(bad) > 0 {
		return bad
	}
	return m.write(ctx, func(q db.DBTX) (stored, error) {
		n, err := countStickies(ctx, q, m.guild)
		if err != nil {
			return stored{}, err
		}
		if n >= MaxStickies {
			return stored{}, refusals{{msg: msgStickiesFull(MaxStickies)}}
		}
		s, ok, err := createSticky(ctx, q, m.guild, channel, by, &f)
		if err == nil && !ok {
			err = refusals{{field: fieldChannel, msg: msgChannelTaken()}}
		}
		return s, err
	})
}

// update replaces the fields of channel's sticky by fn's if it is still the one of base.
func (m *Module) update(ctx context.Context, by, channel snowflake.ID, base time.Time, fn func(old *fields) fields) error {
	return m.write(ctx, func(q db.DBTX) (stored, error) {
		old, ok, err := lockSticky(ctx, q, m.guild, channel)
		switch {
		case err != nil:
			return stored{}, err
		case !ok:
			return stored{}, errGone
		case !old.updatedAt.Equal(base):
			return stored{}, errStale
		}
		f := fn(&old.fields)
		s, ok, err := updateSticky(ctx, q, m.guild, channel, by, &f)
		if err == nil && !ok {
			err = errGone
		}
		return s, err
	})
}

// remove marks channel's sticky deleted; its item deletes the copies and then the row.
func (m *Module) remove(ctx context.Context, channel snowflake.ID) error {
	return m.write(ctx, func(q db.DBTX) (stored, error) {
		ok, err := markDeleted(ctx, q, m.guild, channel)
		if err == nil && !ok {
			err = errGone
		}
		return stored{definition: definition{channel: channel, deleted: true}}, err
	})
}

// changed is channel's sticky after a change, with the change's audit summary.
func (m *Module) changed(r *http.Request, channel snowflake.ID, summary func(channel string) core.Msg) (Sticky, error) {
	m.audit(r, channel, summary)
	return m.view(r, channel)
}

// audit sets the audit summary of a change to channel's sticky.
func (m *Module) audit(r *http.Request, channel snowflake.ID, summary func(channel string) core.Msg) {
	name := channel.String()
	if ch, ok := m.caches.Channel(channel); ok {
		name = "#" + ch.Name()
	}
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(summary(name)))
}

// channels answers GET /channels: the cached channels the viewer may see, threads aside, by
// position. For display only: a saved channel is checked.
func (m *Module) channels(r *http.Request) (pickers.Channels, error) {
	return pickers.ChannelsFor(m.caches, m.guild, webapi.ViewerOf(r)), nil
}

// answer is err as the viewer gets it: refusals 422 validation with their fields, a stale edit 409
// conflict, a sticky gone 404, anything else as it is.
func (m *Module) answer(r *http.Request, err error) error {
	if bad, ok := errors.AsType[refusals](err); ok {
		p := m.locales.ForRequest(r)
		e := &webapi.Error{Status: http.StatusUnprocessableEntity, Code: webapi.CodeValidation, Msg: bad[0].msg}
		for _, b := range bad {
			e.Fields = append(e.Fields, webapi.FieldError{Field: b.field, Code: string(b.msg.ID), Message: p.Text(b.msg)})
		}
		return e
	}
	switch {
	case errors.Is(err, errGone):
		return notFound()
	case errors.Is(err, errStale):
		return &webapi.Error{Status: http.StatusConflict, Code: webapi.CodeConflict, Msg: msgEditStale()}
	}
	return err
}

func notFound() error {
	return &webapi.Error{Status: http.StatusNotFound, Code: webapi.CodeNotFound}
}

// viewer is the request's viewer, whose sticky.manage the route's Need checked; the dashboard's
// gate lets no request through without one.
func viewer(r *http.Request) (snowflake.ID, error) {
	id := webapi.ViewerOf(r).UserID
	if id == 0 {
		return 0, errNoActor
	}
	return id, nil
}

// target is the channel a change names and who makes it.
func (m *Module) target(r *http.Request) (channel, by snowflake.ID, err error) {
	if channel, err = m.pathChannel(r); err != nil {
		return 0, 0, err
	}
	if by, err = viewer(r); err != nil {
		return 0, 0, err
	}
	return channel, by, nil
}

// pathChannel reads {channel}: a channel whose sticky the viewer may see; anything else is 404.
func (m *Module) pathChannel(r *http.Request) (snowflake.ID, error) {
	raw := r.PathValue("channel")
	id, err := strconv.ParseUint(raw, 10, 63)
	if err != nil || id == 0 || strings.HasPrefix(raw, "+") || !m.sees(r)(snowflake.ID(id)) {
		return 0, notFound()
	}
	return snowflake.ID(id), nil
}
