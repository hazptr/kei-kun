package antispam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/antispam/internal/queries"
	"github.com/hazptr/kei-kun/internal/db"
)

// hitAttachment is the part of an attachment kept with a honeypot hit.
type hitAttachment struct {
	ID       snowflake.ID `json:"id"`
	Filename string       `json:"filename"`
	URL      string       `json:"url"`
	Size     int          `json:"size"`
	// ContentType is Discord's; "" when it sent none, and in hits of before it was kept.
	ContentType string `json:"content_type"`
}

// honeypotHit is one message in the honeypot channel.
type honeypotHit struct {
	GuildID     snowflake.ID
	UserID      snowflake.ID
	UserTag     string
	ChannelID   snowflake.ID
	MessageID   snowflake.ID
	Content     string
	Attachments []hitAttachment
	Action      string
	Shadow      bool
	Error       string
	CaseID      int64
	App         snowflake.ID // the user-installed app that posted it for the member; 0 for none
	DeleteError string       // why App's message couldn't be deleted
}

// orNull is v for a nullable column: nil for its zero value.
func orNull[T comparable](v T) *T {
	var zero T
	if v == zero {
		return nil
	}
	return &v
}

// recordHoneypotHit stores a honeypot hit.
func recordHoneypotHit(ctx context.Context, q db.DBTX, h honeypotHit) error {
	if h.Attachments == nil {
		h.Attachments = []hitAttachment{}
	}
	att, err := json.Marshal(h.Attachments)
	if err != nil {
		return fmt.Errorf("encode attachments: %w", err)
	}
	err = queries.New().RecordHoneypotHit(ctx, q, queries.RecordHoneypotHitParams{
		GuildID: db.ID64(h.GuildID), UserID: db.ID64(h.UserID), UserTag: h.UserTag, ChannelID: db.ID64(h.ChannelID),
		MessageID: db.ID64(h.MessageID), Content: h.Content, Attachments: att,
		Action: h.Action, Shadow: h.Shadow, Error: orNull(h.Error), CaseID: orNull(h.CaseID),
		AppID: orNull(db.ID64(h.App)), DeleteError: orNull(h.DeleteError),
	})
	if err != nil {
		return fmt.Errorf("record honeypot hit: %w", err)
	}
	return nil
}

// noticeRow is the honeypot notice the bot posted or adopted: its channel and message (0: none is up
// now, but one was), and the card the message shows (card.sum); "" when that isn't known.
type noticeRow struct {
	ChannelID snowflake.ID
	MessageID snowflake.ID
	Card      string
}

// dbNotices keeps the honeypot notice's row in the honeypot_notice table.
type dbNotices struct{ q db.DBTX }

// notice returns guildID's row; ok is false when there is none.
func (d dbNotices) notice(ctx context.Context, guildID snowflake.ID) (noticeRow, bool, error) {
	r, err := queries.New().HoneypotNotice(ctx, d.q, db.ID64(guildID))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return noticeRow{}, false, nil
	case err != nil:
		return noticeRow{}, false, fmt.Errorf("read honeypot notice: %w", err)
	}
	return noticeRow{ChannelID: db.FromDB(r.ChannelID), MessageID: db.FromDB(r.MessageID), Card: r.Card}, true, nil
}

// saveNotice stores guildID's row, replacing the one there was.
func (d dbNotices) saveNotice(ctx context.Context, guildID snowflake.ID, r noticeRow) error {
	err := queries.New().SaveHoneypotNotice(ctx, d.q, queries.SaveHoneypotNoticeParams{
		GuildID: db.ID64(guildID), ChannelID: db.ID64(r.ChannelID), MessageID: db.ID64(r.MessageID), Card: r.Card,
	})
	if err != nil {
		return fmt.Errorf("save honeypot notice: %w", err)
	}
	return nil
}

// bans is how many honeypot hits of guildID were banned (or softbanned); Shadow's hits and failed
// bans don't count.
func (d dbNotices) bans(ctx context.Context, guildID snowflake.ID) (int64, error) {
	n, err := queries.New().HoneypotBans(ctx, d.q, db.ID64(guildID))
	if err != nil {
		return 0, fmt.Errorf("count honeypot bans: %w", err)
	}
	return n, nil
}

// DeleteMember deletes member's honeypot hits.
func DeleteMember(ctx context.Context, q db.DBTX, member snowflake.ID) error {
	qs, id := queries.New(), db.ID64(member)
	if err := qs.DeleteMember(ctx, q, id); err != nil {
		return fmt.Errorf("delete a member's honeypot hits: %w", err)
	}
	return nil
}
