package modlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"

	"github.com/hazptr/kei-kun/internal/db"
	"github.com/hazptr/kei-kun/internal/modlog/internal/queries"
)

// purgeBatch is how many rows one purge statement deletes at most (ADR 0013 §6): short
// transactions however large the backlog.
const purgeBatch int32 = 5000

// Attachment is the part of a Discord attachment kept in the message cache.
type Attachment struct {
	ID          snowflake.ID `json:"id"`
	Filename    string       `json:"filename"`
	URL         string       `json:"url"`
	ProxyURL    string       `json:"proxy_url,omitempty"`
	Size        int          `json:"size"`
	ContentType string       `json:"content_type,omitempty"`
}

// CachedMessage is one row of message_cache.
type CachedMessage struct {
	MessageID    snowflake.ID
	GuildID      snowflake.ID
	ChannelID    snowflake.ID
	ParentID     snowflake.ID // the thread's parent channel; 0 for none or not known
	AuthorID     snowflake.ID
	AuthorTag    string // username
	AuthorName   string // the name the server showed: nickname, global name, username
	AuthorAvatar string // CDN path of the avatar shown (the server avatar, else the user's); "" the default
	AuthorBot    bool
	Content      string
	Attachments  []Attachment
	CreatedAt    time.Time
	EditedAt     *time.Time
}

// record is how an edit or delete is recorded in message_log: whether it is (the recording rule,
// decided in Go), and the bot's own ID for the author rule on rows read from the cache.
type record struct {
	on     bool
	selfID snowflake.ID
}

func encodeAttachments(atts []Attachment) ([]byte, error) {
	if atts == nil {
		atts = []Attachment{}
	}
	b, err := json.Marshal(atts)
	if err != nil {
		return nil, fmt.Errorf("encode attachments: %w", err)
	}
	return b, nil
}

func optionalID(id snowflake.ID) *int64 {
	if id == 0 {
		return nil
	}
	v := db.ID64(id)
	return &v
}

func optionalText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// upsertMessage stores or refreshes a message in the cache.
func upsertMessage(ctx context.Context, q db.DBTX, m CachedMessage) error {
	att, err := encodeAttachments(m.Attachments)
	if err != nil {
		return err
	}
	err = queries.New().UpsertMessage(ctx, q, queries.UpsertMessageParams{
		MessageID: db.ID64(m.MessageID), GuildID: db.ID64(m.GuildID), ChannelID: db.ID64(m.ChannelID),
		ParentID: optionalID(m.ParentID), AuthorID: db.ID64(m.AuthorID), AuthorTag: m.AuthorTag,
		AuthorName: m.AuthorName, AuthorAvatar: optionalText(m.AuthorAvatar), AuthorBot: m.AuthorBot,
		Content: m.Content, Attachments: att, CreatedAt: m.CreatedAt, EditedAt: m.EditedAt,
	})
	if err != nil {
		return fmt.Errorf("upsert message %d: %w", m.MessageID, err)
	}
	return nil
}

// fromRow converts a message_cache row; the other statements' rows convert to
// queries.DeleteMessageRow while they list the same columns.
func fromRow(r queries.DeleteMessageRow) (CachedMessage, error) {
	m := CachedMessage{
		MessageID: db.FromDB(r.MessageID), GuildID: db.FromDB(r.GuildID), ChannelID: db.FromDB(r.ChannelID),
		AuthorID: db.FromDB(r.AuthorID), AuthorTag: r.AuthorTag, AuthorName: r.AuthorName, AuthorBot: r.AuthorBot,
		Content: r.Content, CreatedAt: r.CreatedAt, EditedAt: r.EditedAt,
	}
	if r.ParentID != nil {
		m.ParentID = db.FromDB(*r.ParentID)
	}
	if r.AuthorAvatar != nil {
		m.AuthorAvatar = *r.AuthorAvatar
	}
	if err := json.Unmarshal(r.Attachments, &m.Attachments); err != nil {
		return CachedMessage{}, fmt.Errorf("decode attachments: %w", err)
	}
	return m, nil
}

// oneMessage converts the result of a single-row statement: ok is false for no row.
func oneMessage(r queries.DeleteMessageRow, err error) (CachedMessage, bool, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return CachedMessage{}, false, nil
	}
	if err != nil {
		return CachedMessage{}, false, err
	}
	m, err := fromRow(r)
	if err != nil {
		return CachedMessage{}, false, err
	}
	return m, true, nil
}

// editMessage refreshes the cache with cur and returns the row it replaced; ok is false when the
// message wasn't cached. With rec.on, the same statement records the edit in message_log when the
// cached text differs from cur's or, uncached, when fresh. One statement: the cache and the record
// change together or not at all (after a timeout, either may have happened).
func editMessage(ctx context.Context, q db.DBTX, cur CachedMessage, rec record, fresh bool) (CachedMessage, bool, error) {
	att, err := encodeAttachments(cur.Attachments)
	if err != nil {
		return CachedMessage{}, false, err
	}
	r, err := queries.New().EditMessage(ctx, q, queries.EditMessageParams{
		MessageID: db.ID64(cur.MessageID), GuildID: db.ID64(cur.GuildID), ChannelID: db.ID64(cur.ChannelID),
		ParentID: optionalID(cur.ParentID), AuthorID: db.ID64(cur.AuthorID), AuthorTag: cur.AuthorTag,
		AuthorName: cur.AuthorName, AuthorAvatar: optionalText(cur.AuthorAvatar), AuthorBot: cur.AuthorBot,
		Content: cur.Content, Attachments: att, CreatedAt: cur.CreatedAt, EditedAt: cur.EditedAt,
		Record: rec.on, Fresh: fresh,
	})
	m, ok, err := oneMessage(queries.DeleteMessageRow(r), err)
	if err != nil {
		return CachedMessage{}, false, fmt.Errorf("edit cached message %d: %w", cur.MessageID, err)
	}
	return m, ok, nil
}

// deleted names a deleted message from its event: what the row of an uncached one holds.
type deleted struct {
	guildID, channelID, parentID snowflake.ID
}

// deleteMessage removes a message from the cache and returns it; ok is false when it wasn't
// cached. With rec.on, the same statement records the delete in message_log, unless the cached
// author is a bot, a webhook or rec.selfID.
func deleteMessage(ctx context.Context, q db.DBTX, id snowflake.ID, at deleted, rec record) (CachedMessage, bool, error) {
	m, ok, err := oneMessage(queries.New().DeleteMessage(ctx, q, queries.DeleteMessageParams{
		MessageID: db.ID64(id), Record: rec.on, SelfID: db.ID64(rec.selfID), GuildID: db.ID64(at.guildID),
		ChannelID: db.ID64(at.channelID), ParentID: optionalID(at.parentID), SentAt: id.Time(),
	}))
	if err != nil {
		return CachedMessage{}, false, fmt.Errorf("delete cached message %d: %w", id, err)
	}
	return m, ok, nil
}

// deleteMessages removes the cached messages among ids and returns them, oldest first, recording
// each of ids as deleteMessage does, marked bulk. If decoding one fails, it returns the messages
// before it with the error (the rows are written); if the statement fails, none.
func deleteMessages(ctx context.Context, q db.DBTX, ids []snowflake.ID, at deleted, rec record) ([]CachedMessage, error) {
	raw := make([]int64, len(ids))
	sent := make([]time.Time, len(ids))
	for i, id := range ids {
		raw[i], sent[i] = db.ID64(id), id.Time()
	}
	rows, err := queries.New().DeleteMessages(ctx, q, queries.DeleteMessagesParams{
		Ids: raw, Record: rec.on, SelfID: db.ID64(rec.selfID), GuildID: db.ID64(at.guildID),
		ChannelID: db.ID64(at.channelID), ParentID: optionalID(at.parentID), Sent: sent,
	})
	if err != nil {
		return nil, fmt.Errorf("delete cached messages: %w", err)
	}
	var out []CachedMessage
	for i := range rows {
		m, err := fromRow(queries.DeleteMessageRow(rows[i]))
		if err != nil {
			return out, err
		}
		out = append(out, m)
	}
	return out, nil
}

// purgeMessagesBatch deletes up to lim cached messages sent before cutoff, oldest first, and
// returns how many went.
func purgeMessagesBatch(ctx context.Context, q db.DBTX, cutoff time.Time, lim int32) (int64, error) {
	n, err := queries.New().PurgeMessagesBatch(ctx, q, queries.PurgeMessagesBatchParams{
		Below: db.ID64(snowflake.New(cutoff)), Lim: lim,
	})
	if err != nil {
		return 0, fmt.Errorf("purge message cache: %w", err)
	}
	return n, nil
}

// messageLogCutoff returns the first message_log id recorded at or after cutoff: every row below it
// is older.
func messageLogCutoff(ctx context.Context, q db.DBTX, cutoff time.Time) (int64, error) {
	id, err := queries.New().MessageLogCutoff(ctx, q, cutoff)
	if err != nil {
		return 0, fmt.Errorf("find message log cutoff: %w", err)
	}
	return id, nil
}

// purgeMessageLogBatch deletes up to lim message_log rows with an id below below, oldest first,
// and returns how many went.
func purgeMessageLogBatch(ctx context.Context, q db.DBTX, below int64, lim int32) (int64, error) {
	n, err := queries.New().PurgeMessageLogBatch(ctx, q, queries.PurgeMessageLogBatchParams{Below: below, Lim: lim})
	if err != nil {
		return 0, fmt.Errorf("purge message log: %w", err)
	}
	return n, nil
}

// estimateMessages returns the planner's estimate of the cached messages, which Postgres keeps
// up to date with autovacuum; counting the rows would scan the table. It reports false until
// the table was first analysed.
func estimateMessages(ctx context.Context, q db.DBTX) (int64, bool, error) {
	n, err := queries.New().EstimateMessages(ctx, q)
	if err != nil {
		return 0, false, fmt.Errorf("estimate cached messages: %w", err)
	}
	if n < 0 {
		return 0, false, nil
	}
	return int64(n), true, nil
}

// insertMemberEvent writes one member_events row; a replayed audit entry writes nothing.
func insertMemberEvent(ctx context.Context, q db.DBTX, e memberEvent) error {
	var before []byte
	if e.Before != nil {
		b, err := json.Marshal(e.Before)
		if err != nil {
			return fmt.Errorf("encode names: %w", err)
		}
		before = b
	}
	var flags *int32
	if e.Flags != nil {
		f := int32(*e.Flags) //nolint:gosec // Discord's member flags fit in 32 bits
		flags = &f
	}
	err := queries.New().InsertMemberEvent(ctx, q, queries.InsertMemberEventParams{
		GuildID: db.ID64(e.GuildID), UserID: db.ID64(e.UserID), Kind: e.Kind,
		Username: e.Names.Username, GlobalName: e.Names.GlobalName, Nick: e.Names.Nick, Avatar: e.Avatar,
		Flags: flags, Pending: e.Pending, ModeratorID: optionalID(e.ModeratorID), AuditEntryID: optionalID(e.AuditEntryID),
		Reason: e.Reason, Before: before, EventAt: e.EventAt,
	})
	if err != nil {
		return fmt.Errorf("record %s of %d: %w", e.Kind, e.UserID, err)
	}
	return nil
}

// memberEventsCutoff is the purge's bound: the id of the earliest member_events row recorded at
// or after cutoff, past the newest row when none is that new. Ids and record times rise together
// but for rows inserted concurrently, milliseconds apart, so the rows below the bound are those
// recorded before cutoff, up to that jitter at the edge.
func memberEventsCutoff(ctx context.Context, q db.DBTX, cutoff time.Time) (int64, error) {
	id, err := queries.New().MemberEventsCutoff(ctx, q, cutoff)
	if err != nil {
		return 0, fmt.Errorf("find member events cutoff: %w", err)
	}
	return id, nil
}

// purgeMemberEventsBatch deletes up to lim member_events rows with an id below below, oldest
// first, and returns how many went.
func purgeMemberEventsBatch(ctx context.Context, q db.DBTX, below int64, lim int32) (int64, error) {
	n, err := queries.New().PurgeMemberEventsBatch(ctx, q, queries.PurgeMemberEventsBatchParams{Below: below, Lim: lim})
	if err != nil {
		return 0, fmt.Errorf("purge member events: %w", err)
	}
	return n, nil
}

// copyRow is one attachment_copies row as the store writes it.
type copyRow struct {
	meta        CopyMeta
	state       CopyState
	sha256      []byte // stored and removed only
	size        int64  // -1 for not known
	contentType string // "" for not sniffed
}

// insertCopy writes r; ok is false when the attachment already has a row (nothing written).
func insertCopy(ctx context.Context, q db.DBTX, r copyRow) (bool, error) {
	var size *int64
	if r.size >= 0 {
		size = &r.size
	}
	n, err := queries.New().InsertAttachmentCopy(ctx, q, queries.InsertAttachmentCopyParams{
		AttachmentID: db.ID64(r.meta.AttachmentID), GuildID: db.ID64(r.meta.GuildID),
		MessageID: db.ID64(r.meta.MessageID), AuthorID: db.ID64(r.meta.AuthorID),
		Filename: r.meta.cleanFilename(), State: string(r.state), Sha256: r.sha256, Size: size,
		ContentType: optionalText(r.contentType),
	})
	if err != nil {
		return false, fmt.Errorf("insert attachment copy %d: %w", r.meta.AttachmentID, err)
	}
	return n == 1, nil
}

// attachmentRemoved reports whether an Admin removed the file with hash sum.
func attachmentRemoved(ctx context.Context, q db.DBTX, sum fileHash) (bool, error) {
	ok, err := queries.New().AttachmentRemoved(ctx, q, sum[:])
	if err != nil {
		return false, fmt.Errorf("read attachment_removed: %w", err)
	}
	return ok, nil
}

// deleteStoredCopies deletes every stored row of the file with hash sum.
func deleteStoredCopies(ctx context.Context, q db.DBTX, sum fileHash) (int64, error) {
	n, err := queries.New().DeleteStoredAttachments(ctx, q, sum[:])
	if err != nil {
		return 0, fmt.Errorf("delete stored attachment copies: %w", err)
	}
	return n, nil
}
