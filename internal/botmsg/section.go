package botmsg

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"uuid"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/core"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/reply"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The dashboard's Bot messages section (ADR 0041), all of it under botmsg.send. A message in a channel
// the viewer can't write in is 404. While the server isn't cached whole, a channel that is missing may be
// such a one: 503. A refused message is 422 validation naming its fields; one changed since the editor
// opened it is 409 conflict.

var _ webapi.Provider = (*Module)(nil)

// Title implements webapi.Provider.
func (*Module) Title() core.Msg { return msgSectionTitle() }

// Cap implements webapi.Provider.
func (*Module) Cap() core.CapID { return CapSend }

// API implements webapi.Provider.
func (m *Module) API(r *webapi.Router) {
	all := r.Need(CapSend)
	w := all.Within(changeTimeout)
	r.Home(PathMessages)
	webapi.Get(all, PathMessages, m.listMessages)
	webapi.Post(w, PathMessages, m.sendMessage)
	webapi.GetPlain(all, PathMessage, m.getMessage)
	webapi.Patch(w, PathMessage, m.editMessage)
	webapi.Delete(w, PathMessage, m.deleteMessage)
	webapi.Post(w, PathSend, m.sendAgain)
	webapi.GetPlain(all, PathChannels, m.channels)
}

// sends reports for each channel whether the viewer may send messages there: the one place that decides
// it. Text and announcement channels, where they may write themselves.
func (m *Module) sends(r *http.Request) func(ch discord.GuildChannel) bool {
	writes := pickers.Writes(m.caches, m.guild, webapi.ViewerOf(r))
	return func(ch discord.GuildChannel) bool {
		return (ch.Type() == discord.ChannelTypeGuildText || ch.Type() == discord.ChannelTypeGuildNews) && writes(ch)
	}
}

// cached fails with 503 discord_unavailable while the server isn't cached whole (before READY, in an
// outage, while a new session's server is on its way): a channel the caches lack may exist then.
func (m *Module) cached() error {
	if _, ok := m.caches.Guild(m.guild); !ok || m.caches.IsGuildUnready(m.guild) || m.caches.IsGuildUnavailable(m.guild) {
		return &webapi.Error{Status: http.StatusServiceUnavailable, Code: webapi.CodeDiscordUnavailable}
	}
	return nil
}

// channelOf is the cached channel id, nil for a deleted one; it fails while the caches can't tell. The
// second look is for a server that came between the first and the question.
func (m *Module) channelOf(id snowflake.ID) (discord.GuildChannel, error) {
	if ch, ok := m.caches.Channel(id); ok {
		return ch, nil
	}
	if err := m.cached(); err != nil {
		return nil, err
	}
	if ch, ok := m.caches.Channel(id); ok {
		return ch, nil
	}
	return nil, nil //nolint:nilnil // a deleted channel, as documented
}

// ofDeleted is whose messages of deleted channels the viewer has: their own, as such a channel may have
// been private; the owner and Administrators saw them all, 0.
func ofDeleted(r *http.Request) snowflake.ID {
	v := webapi.ViewerOf(r)
	if v.Member.OwnerOrAdmin() {
		return 0
	}
	return v.UserID
}

// where is msg's channel, nil for a deleted one; 404 when the viewer can't have msg.
func (m *Module) where(r *http.Request, msg *message) (discord.GuildChannel, error) {
	ch, err := m.channelOf(msg.channel)
	if err != nil {
		return nil, err
	}
	if ch != nil && !m.sends(r)(ch) {
		return nil, webapi.NotFound()
	}
	if of := ofDeleted(r); ch == nil && of != 0 && of != msg.sentBy {
		return nil, webapi.NotFound()
	}
	return ch, nil
}

// listMessages answers GET /messages.
func (m *Module) listMessages(r *http.Request) (Messages, error) {
	if err := webapi.Params(r, "before", "limit"); err != nil {
		return Messages{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	limit, err := webapi.Limit(r)
	if err != nil {
		return Messages{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
	}
	var before *position
	if c := r.URL.Query().Get("before"); c != "" {
		before = &position{}
		if err := webapi.DecodeCursor(c, before); err != nil {
			return Messages{}, err //nolint:wrapcheck // a *webapi.Error for the viewer
		}
	}
	if err := m.cached(); err != nil {
		return Messages{}, err
	}
	sends := m.sends(r)
	var open, hidden []snowflake.ID
	names := map[snowflake.ID]string{}
	for ch := range m.caches.ChannelsForGuild(m.guild) {
		if sends(ch) {
			open = append(open, ch.ID())
			names[ch.ID()] = ch.Name()
		} else {
			hidden = append(hidden, ch.ID())
		}
	}
	var rows []message
	ctx := r.Context()
	if err := db.Read(ctx, m.pool, func(q db.DBTX) (err error) {
		rows, err = page(ctx, q, m.guild, scope{open: open, hidden: hidden, deleted: ofDeleted(r)}, before, limit+1)
		return err
	}); err != nil {
		return Messages{}, err
	}
	out := Messages{Items: []Row{}}
	if len(rows) > limit {
		rows = rows[:limit]
		last := &rows[limit-1]
		out.Next = webapi.Cursor(position{At: last.sentAt, ID: last.id})
	}
	by := make([]snowflake.ID, 0, len(rows))
	for i := range rows {
		msg := &rows[i]
		row := Row{
			ID: msg.id.String(), ChannelID: msg.channel, Channel: names[msg.channel], Preview: msg.body.Preview(),
			Confirmed: msg.posted != 0, SentAt: msg.sentAt, SentBy: msg.sentBy,
		}
		if e := msg.body.Embed; e != nil {
			row.Title, row.Color = e.Title, e.Color
		}
		out.Items = append(out.Items, row)
		if !slices.Contains(by, msg.sentBy) {
			by = append(by, msg.sentBy)
		}
	}
	out.People = m.people.Resolve(ctx, by, nil)
	return out, nil
}

// getMessage answers GET /messages/{id}.
func (m *Module) getMessage(r *http.Request) (Message, error) {
	msg, ch, err := m.target(r.Context(), r)
	if err != nil {
		return Message{}, m.answer(r, err)
	}
	return m.view(r, &msg, ch), nil
}

// sendMessage answers POST /messages: the new message, or the one the same request made before.
func (m *Module) sendMessage(r *http.Request, req SendMessage) (Message, error) {
	v, err := webapi.Changer(r)
	if err != nil {
		return Message{}, err //nolint:wrapcheck // the gate lets no request through without one
	}
	id, ok := parseID(req.ID)
	if !ok {
		return Message{}, webapi.BadRequest()
	}
	ping, ok := pingOf(req.PingRoleID)
	if !ok {
		return Message{}, webapi.BadRequest()
	}
	body, bad := clean(&req.Message, ping)
	ctx, end, err := m.begin(r)
	if err != nil {
		return Message{}, err
	}
	defer end()
	msg, ch, err := m.sent(ctx, r, id)
	switch {
	case err == nil && (msg.channel != req.ChannelID || msg.ping != ping || msg.body.Sum() != body.Sum()):
		return Message{}, already(&msg, ch)
	case errors.Is(err, errGone):
		msg, ch, err = m.sendNew(ctx, r, &message{id: id, channel: req.ChannelID, body: body, ping: ping, sentBy: v.UserID}, bad)
		if err == nil {
			m.auditSent(r, &msg, ch)
		}
	}
	if err != nil {
		return Message{}, m.answer(r, err)
	}
	return m.view(r, &msg, ch), nil
}

// pingOf is the role a request pings, 0 for none; false for a role 0.
func pingOf(role *snowflake.ID) (snowflake.ID, bool) {
	if role == nil {
		return 0, true
	}
	return *role, *role != 0
}

// already refuses a request with the ID of msg, in ch, that says something else or goes elsewhere: the
// form was changed after a lost answer. It isn't dropped without a word.
func already(msg *message, ch discord.GuildChannel) error {
	text := msgAlreadySent(channelName(msg, ch))
	if msg.posted == 0 {
		text = msgAlreadyTried(channelName(msg, ch))
	}
	return &webapi.Error{Status: http.StatusConflict, Code: CodeAlreadySent, Msg: text, Data: AlreadySent{ID: msg.id.String()}}
}

// sendNew sends msg, unless bad has refusals of its fields, or its channel has one.
func (m *Module) sendNew(ctx context.Context, r *http.Request, msg *message, bad webapi.Refusals) (message, discord.GuildChannel, error) {
	ch, err := m.channelOf(msg.channel)
	if err != nil {
		return message{}, nil, err
	}
	if ch == nil || !m.sends(r)(ch) {
		bad = slices.Insert(bad, 0, webapi.Refusal{Field: fieldChannel, Msg: msgChannelInvalid()})
	} else {
		if missing := m.missing(ch, toSend(msg.body)); len(missing) > 0 {
			bad = slices.Insert(bad, 0, webapi.Refusal{Field: fieldChannel, Msg: missingMsg(missing)})
		}
		no, refErr := m.pingRefusal(r, ch, msg.ping)
		if refErr != nil {
			return message{}, nil, refErr
		}
		bad.Add(fieldPing, no)
	}
	if refused := bad.Err(); refused != nil {
		return message{}, nil, refused
	}
	msg.sentAt = m.now()
	msg.updatedAt = msg.sentAt
	out, err := m.deliver(ctx, *msg)
	return out, ch, err
}

// pingRefusal is why the viewer can't have the bot ping role in ch, the zero message when they can: the role is
// there, and mentionable, or both they and the bot may ping every role there. @everyone's ID is the server's.
func (m *Module) pingRefusal(r *http.Request, ch discord.GuildChannel, role snowflake.ID) (core.Msg, error) {
	if role == 0 {
		return core.Msg{}, nil
	}
	known, ok := m.caches.Role(m.guild, role)
	if !ok {
		if err := m.cached(); err != nil {
			return core.Msg{}, err
		}
	}
	switch {
	case !ok || role == m.guild:
		return msgPingNotHere(), nil
	case known.Mentionable:
		return core.Msg{}, nil
	case !pickers.Pings(m.caches, m.guild, webapi.ViewerOf(r))(ch):
		return msgPingNotHere(), nil
	}
	if missing := m.missing(ch, pingPermission); len(missing) > 0 {
		return missingMsg(missing), nil
	}
	return core.Msg{}, nil
}

// sendAgain answers POST /messages/{id}/send; one confirmed meanwhile is answered as it is.
// It pings only the role the sender was shown.
func (m *Module) sendAgain(r *http.Request, req SendIfMissing) (Message, error) {
	ping, ok := pingOf(req.PingRoleID)
	if !ok {
		return Message{}, webapi.BadRequest()
	}
	ctx, end, err := m.begin(r)
	if err != nil {
		return Message{}, err
	}
	defer end()
	msg, ch, err := m.target(ctx, r)
	switch {
	case err != nil || msg.posted != 0:
	case msg.ping != ping:
		err = errStale
	default:
		if err = m.refuseAgain(r, ch, &msg); err == nil {
			msg, err = m.again(ctx, msg)
		}
		if err == nil {
			m.auditSent(r, &msg, ch)
		}
	}
	if err != nil {
		return Message{}, m.answer(r, err)
	}
	return m.view(r, &msg, ch), nil
}

// refuseAgain is why msg can't be sent again in ch by the viewer, who has it ping its role as if they had
// written it.
func (m *Module) refuseAgain(r *http.Request, ch discord.GuildChannel, msg *message) error {
	if err := m.refuse(ch, toSend(msg.body)); err != nil {
		return err
	}
	no, err := m.pingRefusal(r, ch, msg.ping)
	if err != nil {
		return err
	}
	var bad webapi.Refusals
	bad.Add(fieldPing, no)
	return bad.Err()
}

// editMessage answers PATCH /messages/{id}.
func (m *Module) editMessage(r *http.Request, req EditMessage) (Message, error) {
	v, err := webapi.Changer(r)
	if err != nil {
		return Message{}, err //nolint:wrapcheck // the gate lets no request through without one
	}
	ctx, end, err := m.begin(r)
	if err != nil {
		return Message{}, err
	}
	defer end()
	msg, ch, err := m.target(ctx, r)
	switch {
	case err != nil:
	case msg.posted == 0 || !msg.updatedAt.Equal(req.BaseUpdatedAt):
		err = errStale
	default:
		body, bad := clean(&req.Message, msg.ping)
		if err = bad.Err(); err != nil {
			break
		}
		if err = m.refuse(ch, toEdit(body)); err == nil {
			msg, err = m.change(ctx, msg, body, v.UserID)
		}
	}
	if err != nil {
		return Message{}, m.answer(r, err)
	}
	m.audit(r, &msg, ch, msgAuditEdited)
	return m.view(r, &msg, ch), nil
}

// refuse is why nothing can be done in ch with the permissions want: it is deleted, or the bot lacks some.
func (m *Module) refuse(ch discord.GuildChannel, want discord.Permissions) error {
	if ch == nil {
		return webapi.Refusals{{Field: fieldChannel, Msg: msgChannelInvalid()}}
	}
	if missing := m.missing(ch, want); len(missing) > 0 {
		return webapi.Refusals{{Field: fieldChannel, Msg: missingMsg(missing)}}
	}
	return nil
}

// deleteMessage answers DELETE /messages/{id}.
func (m *Module) deleteMessage(r *http.Request) (Deleted, error) {
	ctx, end, err := m.begin(r)
	if err != nil {
		return Deleted{}, err
	}
	defer end()
	msg, ch, err := m.target(ctx, r)
	if err == nil && msg.posted == 0 && ch != nil {
		err = m.refuse(ch, toFind())
	}
	if err == nil {
		err = m.drop(ctx, msg, ch != nil)
	}
	if err != nil {
		return Deleted{}, m.answer(r, err)
	}
	m.audit(r, &msg, ch, msgAuditDeleted)
	return Deleted{ID: msg.id.String()}, nil
}

// channels answers GET /channels. For display only: a message's channel is checked again.
func (m *Module) channels(r *http.Request) (Channels, error) {
	out := Channels{Channels: pickers.ChannelsFor(m.caches, m.guild, webapi.ViewerOf(r)).Channels, Targets: []Target{}, Roles: []Role{}}
	sends, pings := m.sends(r), pickers.Pings(m.caches, m.guild, webapi.ViewerOf(r))
	for i := range out.Channels {
		ch, ok := m.caches.Channel(out.Channels[i].ID)
		if !ok || !sends(ch) {
			continue
		}
		out.Targets = append(out.Targets, Target{
			ChannelID: ch.ID(), Missing: m.missing(ch, toSend(reply.Body{})), MissingEmbed: m.missing(ch, Permissions),
			Pings: pings(ch), MissingPing: m.missing(ch, pingPermission),
		})
	}
	for _, role := range pickers.RolesFor(m.caches, m.guild).Roles {
		if known, ok := m.caches.Role(m.guild, role.ID); ok {
			out.Roles = append(out.Roles, Role{ID: role.ID, Name: role.Name, Color: role.Color, Mentionable: known.Mentionable})
		}
	}
	return out, nil
}

// parseID reads a message's ID: any text of a UUID but the zero one. Answers write it with dashes.
func parseID(s string) (uuid.UUID, bool) {
	id, err := uuid.Parse(s)
	return id, err == nil && id != uuid.Nil()
}

// target is the message {id} names and its channel, nil for a deleted one.
func (m *Module) target(ctx context.Context, r *http.Request) (message, discord.GuildChannel, error) {
	id, ok := parseID(r.PathValue("id"))
	if !ok {
		return message{}, nil, errGone
	}
	return m.sent(ctx, r, id)
}

// sent is the message id and its channel: errGone without one, 404 for one the viewer can't have.
func (m *Module) sent(ctx context.Context, r *http.Request, id uuid.UUID) (message, discord.GuildChannel, error) {
	msg, ok, err := load(ctx, m.pool, m.guild, id)
	if err != nil {
		return message{}, nil, err
	}
	if !ok {
		return message{}, nil, errGone
	}
	ch, err := m.where(r, &msg)
	return msg, ch, err
}

// view is msg, in ch, for an answer.
func (m *Module) view(r *http.Request, msg *message, ch discord.GuildChannel) Message {
	out := Message{
		ID: msg.id.String(), ChannelID: msg.channel, Input: Input{Content: msg.body.Content, Embed: msg.body.Embed},
		Confirmed: msg.posted != 0, SentAt: msg.sentAt, SentBy: msg.sentBy, UpdatedAt: msg.updatedAt,
	}
	by := []snowflake.ID{msg.sentBy}
	if msg.editedBy != 0 {
		out.EditedAt, out.EditedBy = &msg.updatedAt, &msg.editedBy
		if msg.editedBy != msg.sentBy {
			by = append(by, msg.editedBy)
		}
	}
	if msg.ping != 0 {
		role, _ := m.caches.Role(m.guild, msg.ping)
		out.Ping = &Ping{RoleID: msg.ping, Name: role.Name}
	}
	if ch != nil {
		out.Channel = ch.Name()
		if msg.posted != 0 {
			out.URL = discord.MessageURL(m.guild, msg.channel, msg.posted)
		}
	}
	out.People = m.people.Resolve(r.Context(), by, nil)
	return out
}

// audit sets the audit summary of a change to msg, in ch.
func (m *Module) audit(r *http.Request, msg *message, ch discord.GuildChannel, summary func(channel string) core.Msg) {
	webapi.SetAuditSummary(r, m.locales.ForServer().Text(summary(channelName(msg, ch))))
}

// auditSent is audit for msg sent, which names the role it pings: by its ID when it was deleted meanwhile.
func (m *Module) auditSent(r *http.Request, msg *message, ch discord.GuildChannel) {
	if msg.ping == 0 {
		m.audit(r, msg, ch, msgAuditSent)
		return
	}
	name := msg.ping.String()
	if role, ok := m.caches.Role(m.guild, msg.ping); ok {
		name = role.Name
	}
	m.audit(r, msg, ch, func(channel string) core.Msg { return msgAuditSentPing(channel, name) })
}

// channelName is ch, msg's channel, as texts name it: a deleted one by its ID.
func channelName(msg *message, ch discord.GuildChannel) string {
	if ch == nil {
		return msg.channel.String()
	}
	return "#" + ch.Name()
}

// answer is err as the viewer gets it: refusals 422 validation with their fields, a stale edit 409
// conflict, a message gone 404, an unknown outcome 502, anything else as it is.
func (m *Module) answer(r *http.Request, err error) error {
	if bad, ok := errors.AsType[webapi.Refusals](err); ok {
		return bad.Answer(m.locales.ForRequest(r))
	}
	switch {
	case errors.Is(err, errGone):
		return webapi.NotFound()
	case errors.Is(err, errStale):
		return &webapi.Error{Status: http.StatusConflict, Code: webapi.CodeConflict, Msg: msgEditStale()}
	case errors.Is(err, errNoAnswer):
		return &webapi.Error{Status: http.StatusBadGateway, Code: CodeNoAnswer, Msg: msgNoAnswer()}
	}
	return err
}
