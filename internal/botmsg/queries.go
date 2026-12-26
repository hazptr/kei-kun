package botmsg

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/hazptr/kei-kun/internal/botmsg/internal/queries"
	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/reply"
)

// message is one sent message as stored.
type message struct {
	id      uuid.UUID
	channel snowflake.ID
	posted  snowflake.ID // its ID in Discord; 0: not confirmed
	body    reply.Body
	ping    snowflake.ID // the role it pings when it is sent; 0: none
	// sentBy sent it at sentAt; editedBy edited it last, 0 for nobody.
	sentBy, editedBy snowflake.ID
	sentAt           time.Time
	// updatedAt is when it was last edited, or tried to be sent: the editor's version.
	updatedAt time.Time
}

// withPing is a message's text as posted: under the mention of the role it pings, on a line of its own, so a
// heading or a list in it stays one.
func withPing(role snowflake.ID, content string) string {
	switch {
	case role == 0:
		return content
	case content == "":
		return discord.RoleMention(role)
	}
	return discord.RoleMention(role) + "\n" + content
}

// posts is what m posts: its body, with the mention of the role it pings.
func (m *message) posts() reply.Body {
	return reply.Body{Content: withPing(m.ping, m.body.Content), Embed: m.body.Embed}
}

func dbID(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }

func fromRow(r *queries.MessageRow) message {
	return message{
		id: r.ID.Bytes, channel: db.FromDB(r.ChannelID), posted: db.FromDB(db.OrZero(r.MessageID)),
		body: reply.Body{Content: r.Content, Embed: reply.DecodeEmbed(r.Embed)}, ping: db.FromDB(db.OrZero(r.PingRoleID)), sentBy: db.FromDB(r.CreatedBy),
		editedBy: db.FromDB(db.OrZero(r.UpdatedBy)), sentAt: r.CreatedAt, updatedAt: r.UpdatedAt,
	}
}

// encoded is b's embed as stored; nil for none.
func encoded(b reply.Body) ([]byte, error) {
	if b.Embed == nil {
		return nil, nil
	}
	raw, err := reply.EncodeEmbed(b.Embed)
	if err != nil {
		return nil, fmt.Errorf("botmsg: %w", err)
	}
	return raw, nil
}

// insert stores m, not confirmed.
func insert(ctx context.Context, q db.DBTX, guild snowflake.ID, m *message) error {
	embed, err := encoded(m.body)
	if err != nil {
		return err
	}
	var ping *int64
	if m.ping != 0 {
		ping = new(db.ID64(m.ping))
	}
	if err := queries.New().Insert(ctx, q, queries.InsertParams{
		ID: dbID(m.id), GuildID: db.ID64(guild), ChannelID: db.ID64(m.channel), Content: m.body.Content, Embed: embed, PingRoleID: ping,
		CreatedBy: db.ID64(m.sentBy), At: m.sentAt,
	}); err != nil {
		return fmt.Errorf("store a bot message: %w", err)
	}
	return nil
}

// load reads the message id; ok is false without one.
func load(ctx context.Context, q db.DBTX, guild snowflake.ID, id uuid.UUID) (m message, ok bool, err error) {
	r, err := queries.New().Message(ctx, q, queries.MessageParams{ID: dbID(id), GuildID: db.ID64(guild)})
	if errors.Is(err, pgx.ErrNoRows) {
		return message{}, false, nil
	}
	if err != nil {
		return message{}, false, fmt.Errorf("read a bot message: %w", err)
	}
	return fromRow(&r), true, nil
}

// attempt records that the message id is sent again at at.
func attempt(ctx context.Context, q db.DBTX, id uuid.UUID, at time.Time) error {
	if err := queries.New().Attempt(ctx, q, queries.AttemptParams{ID: dbID(id), At: at}); err != nil {
		return fmt.Errorf("record an attempt at a bot message: %w", err)
	}
	return nil
}

// confirm records the message Discord made of id.
func confirm(ctx context.Context, q db.DBTX, id uuid.UUID, posted snowflake.ID, at time.Time) error {
	if err := queries.New().Confirm(ctx, q, queries.ConfirmParams{ID: dbID(id), MessageID: db.ID64(posted), At: at}); err != nil {
		return fmt.Errorf("confirm a bot message: %w", err)
	}
	return nil
}

// edit replaces what the message id says; false when it is gone.
func edit(ctx context.Context, q db.DBTX, id uuid.UUID, b reply.Body, by snowflake.ID, at time.Time) (bool, error) {
	embed, err := encoded(b)
	if err != nil {
		return false, err
	}
	n, err := queries.New().Edit(ctx, q, queries.EditParams{ID: dbID(id), Content: b.Content, Embed: embed, By: db.ID64(by), At: at})
	if err != nil {
		return false, fmt.Errorf("edit a bot message: %w", err)
	}
	return n > 0, nil
}

// remove drops the message id.
func remove(ctx context.Context, q db.DBTX, id uuid.UUID) error {
	if err := queries.New().Remove(ctx, q, dbID(id)); err != nil {
		return fmt.Errorf("drop a bot message: %w", err)
	}
	return nil
}

func ids64(ids []snowflake.ID) []int64 {
	out := make([]int64, len(ids)) // never nil: a NULL array matches nothing
	for i, id := range ids {
		out[i] = db.ID64(id)
	}
	return out
}

// messagesDeleted drops the messages whose IDs in Discord are among ids.
func messagesDeleted(ctx context.Context, q db.DBTX, ids []snowflake.ID) (int64, error) {
	n, err := queries.New().MessagesDeleted(ctx, q, ids64(ids))
	if err != nil {
		return 0, fmt.Errorf("drop deleted bot messages: %w", err)
	}
	return n, nil
}

// known are those of the Discord messages ids that a row has.
func known(ctx context.Context, q db.DBTX, ids []snowflake.ID) (map[snowflake.ID]bool, error) {
	rows, err := queries.New().Known(ctx, q, ids64(ids))
	if err != nil {
		return nil, fmt.Errorf("look up bot messages: %w", err)
	}
	out := make(map[snowflake.ID]bool, len(rows))
	for _, id := range rows {
		out[db.FromDB(id)] = true
	}
	return out, nil
}

// position is a row's place in the list, its cursor.
type position struct {
	At time.Time `json:"at"`
	ID uuid.UUID `json:"id"`
}

// scope is which messages a viewer has: those of the channels open, none of hidden's. Any other channel is
// deleted: of its messages those deleted sent, everyone's for 0.
type scope struct {
	open, hidden []snowflake.ID
	deleted      snowflake.ID
}

// page reads at most n messages of s, newest first, after before (nil: from the newest).
func page(ctx context.Context, q db.DBTX, guild snowflake.ID, s scope, before *position, n int) ([]message, error) {
	p := queries.PageParams{GuildID: db.ID64(guild), Open: ids64(s.open), Hidden: ids64(s.hidden), Most: int32(n)} //nolint:gosec // at most webapi.MaxLimit+1
	if s.deleted != 0 {
		p.DeletedOf = new(db.ID64(s.deleted))
	}
	if before != nil {
		p.BeforeAt, p.BeforeID = &before.At, dbID(before.ID)
	}
	rows, err := queries.New().Page(ctx, q, p)
	if err != nil {
		return nil, fmt.Errorf("list bot messages: %w", err)
	}
	out := make([]message, len(rows))
	for i := range rows {
		r := queries.MessageRow(rows[i])
		out[i] = fromRow(&r)
	}
	return out, nil
}
