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
// may see (dashboard.use), read from memory, loaded by the first request if the job hasn't; their
// changes under sticky.manage. A sticky of a hidden channel is 404; while the server isn't cached whole, one whose channel is missing is 503,
// as it may be hidden. A refused sticky is 422 validation naming its fields; one changed since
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
	errNoActor = errors.New("no viewer")
)

// supported reports whether a sticky can be in a channel of type t: text and announcement
// channels. A thread archives, and a forum or voice channel has no list of messages to end.
func supported(t discord.ChannelType) bool {
	return t == discord.ChannelTypeGuildText || t == discord.ChannelTypeGuildNews
}

// place is a sticky's channel for one request: ch is nil when the channel is deleted.
type place struct {
	id snowflake.ID
	ch discord.GuildChannel
}

// placeOf looks channel up in the caches. One missing there is deleted only when the server is
// cached whole; before READY, in an outage and while a new session's server is on its way it fails
// with 503 discord_unavailable. The second look is for a server that came between the first and
// the question.
func (m *Module) placeOf(channel snowflake.ID) (place, error) {
	ch, ok := m.caches.Channel(channel)
	if ok {
		return place{id: channel, ch: ch}, nil
	}
	_, cached := m.caches.Guild(m.guild)
	if !cached || m.caches.IsGuildUnready(m.guild) || m.caches.IsGuildUnavailable(m.guild) {
		return place{}, &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable}
	}
	if ch, ok = m.caches.Channel(channel); ok {
		return place{id: channel, ch: ch}, nil
	}
	return place{id: channel}, nil
}

// sees reports for a channel's sticky whether the viewer may see it: those of the channels they
// see, and those of deleted channels for who can delete them.
func (m *Module) sees(r *http.Request) func(p place) bool {
	v := webapi.ViewerOf(r)
	see := pickers.Sees(m.caches, m.guild, v)
	return func(p place) bool {
		if p.ch != nil {
			return see(p.ch)
		}
		return v.Can(CapManage)
	}
}

// listStickies answers GET /stickies: the visible ones by channel position, deleted channels last;
// 503 when it can't tell for one.
func (m *Module) listStickies(r *http.Request) (Stickies, error) {
	if err := m.ready(r.Context()); err != nil {
		return Stickies{}, err
	}
	sees := m.sees(r)
	type placed struct {
		row Row
		pos int
	}
	var rows []placed
	m.mu.Lock()
	entries := make([]entry, 0, len(m.stickies))
	for _, e := range m.stickies {
		if !e.deleted {
			entries = append(entries, *e)
		}
	}
	m.mu.Unlock()
	for i := range entries {
		e := &entries[i]
		at, err := m.placeOf(e.channel)
		if err != nil {
			return Stickies{}, err
		}
		if !sees(at) {
			continue
		}
		p := placed{row: Row{
			Post: m.post(r, e, at), Kind: e.body.kind(), Preview: e.body.preview(), Enabled: e.enabled, UpdatedAt: e.updatedAt,
		}, pos: 1 << 30}
		if emb := e.body.Embed; emb != nil {
			p.row.Title, p.row.Color = emb.Title, emb.Color
		}
		if at.ch != nil {
			p.pos = at.ch.Position()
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

// post is what became of e in its channel, at.
func (m *Module) post(r *http.Request, e *entry, at place) Post {
	p := Post{ChannelID: e.channel, State: e.state(at.ch != nil, m.inShadow, m.off)}
	if at.ch != nil {
		p.Channel = at.ch.Name()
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
	at, err := m.pathChannel(r)
	if err != nil {
		return Sticky{}, err
	}
	if err := m.ready(r.Context()); err != nil {
		return Sticky{}, err
	}
	return m.view(r, at)
}

// view is the sticky at at for an answer; 404 without one.
func (m *Module) view(r *http.Request, at place) (Sticky, error) {
	var e entry
	if !m.with(at.id, func(cur *entry) { e = *cur }) || e.deleted {
		return Sticky{}, notFound()
	}
	var ids []snowflake.ID
	for _, by := range []*snowflake.ID{e.createdBy, e.updatedBy} {
		if by != nil && !slices.Contains(ids, *by) {
			ids = append(ids, *by)
		}
	}
	return Sticky{
		Post: m.post(r, &e, at),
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
	at, err := m.placeOf(req.ChannelID)
	if err != nil {
		return Sticky{}, err
	}
	var bad refusals
	if at.ch == nil || !supported(at.ch.Type()) || !m.sees(r)(at) {
		bad.add(fieldChannel, msgChannelInvalid())
	}
	if err := m.create(r.Context(), by, req.ChannelID, &req.Sticky, bad); err != nil {
		return Sticky{}, m.answer(r, err)
	}
	return m.changed(r, at, msgAuditCreated)
}

// editSticky answers PATCH /stickies/{channel}: the sticky with its new fields.
func (m *Module) editSticky(r *http.Request, req EditSticky) (Sticky, error) {
	at, by, err := m.target(r)
	if err != nil {
		return Sticky{}, err
	}
	f, bad := clean(&req.Sticky)
	if len(bad) > 0 {
		return Sticky{}, m.answer(r, bad)
	}
	if err := m.update(r.Context(), by, at.id, req.BaseUpdatedAt, func(*fields) fields { return f }); err != nil {
		return Sticky{}, m.answer(r, err)
	}
	return m.changed(r, at, msgAuditEdited)
}

// switchSticky answers PATCH /stickies/{channel}/enabled: the sticky switched on or off.
func (m *Module) switchSticky(r *http.Request, req SetEnabled) (Sticky, error) {
	at, by, err := m.target(r)
	if err != nil {
		return Sticky{}, err
	}
	if err := m.update(r.Context(), by, at.id, req.BaseUpdatedAt, func(old *fields) fields {
		f := *old
		f.enabled = req.Enabled
		return f
	}); err != nil {
		return Sticky{}, m.answer(r, err)
	}
	if req.Enabled {
		return m.changed(r, at, msgAuditEnabled)
	}
	return m.changed(r, at, msgAuditDisabled)
}

// deleteSticky answers DELETE /stickies/{channel}.
func (m *Module) deleteSticky(r *http.Request) (Deleted, error) {
	at, _, err := m.target(r)
	if err != nil {
		return Deleted{}, err
	}
	if err := m.remove(r.Context(), at.id); err != nil {
		return Deleted{}, m.answer(r, err)
	}
	m.audit(r, at, msgAuditDeleted)
	return Deleted{ChannelID: at.id}, nil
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

// changed is the sticky at at after a change, with the change's audit summary.
func (m *Module) changed(r *http.Request, at place, summary func(channel string) core.Msg) (Sticky, error) {
	m.audit(r, at, summary)
	return m.view(r, at)
}

// audit sets the audit summary of a change to the sticky at at.
func (m *Module) audit(r *http.Request, at place, summary func(channel string) core.Msg) {
	name := at.id.String()
	if at.ch != nil {
		name = "#" + at.ch.Name()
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
func (m *Module) target(r *http.Request) (at place, by snowflake.ID, err error) {
	if at, err = m.pathChannel(r); err != nil {
		return place{}, 0, err
	}
	if by, err = viewer(r); err != nil {
		return place{}, 0, err
	}
	return at, by, nil
}

// pathChannel reads {channel}: a channel whose sticky the viewer may see; anything else is 404, or
// 503 while the caches can't tell.
func (m *Module) pathChannel(r *http.Request) (place, error) {
	raw := r.PathValue("channel")
	id, err := strconv.ParseUint(raw, 10, 63)
	if err != nil || id == 0 || strings.HasPrefix(raw, "+") {
		return place{}, notFound()
	}
	at, err := m.placeOf(snowflake.ID(id))
	if err != nil {
		return place{}, err
	}
	if !m.sees(r)(at) {
		return place{}, notFound()
	}
	return at, nil
}
