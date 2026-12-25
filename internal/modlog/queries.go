package modlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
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
	// Forwarded is a file of the message this one forwards: it isn't copied.
	Forwarded bool `json:"forwarded,omitempty"`
	// Animated is an image that moves, by Discord's flag.
	Animated bool `json:"animated,omitempty"`
	// Spoiler is a file blurred until clicked, by Discord's flag; its name needn't say so.
	Spoiler bool `json:"spoiler,omitempty"`
	// Uploaded is a file whose copy the log post itself carries.
	Uploaded bool `json:"-"`
	// Width and Height are an image's or a video's; 0 when Discord sent none.
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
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
	Copied       bool // a file of it has a stored copy; read by editMessage and deleteMessage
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
		AuthorID: db.FromDB(r.AuthorID), AuthorTag: r.AuthorTag, AuthorName: r.AuthorName, AuthorBot: r.AuthorBot, Copied: r.Copied,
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
// cached text differs from cur's, when a file was taken off (takenOff) or, uncached, when fresh. One statement: the cache and the record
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

// takenOff are the files of old that cur no longer has, by ID. A forwarded message's aren't its own.
func takenOff(old, cur *CachedMessage) []Attachment {
	var out []Attachment
	for _, a := range old.Attachments {
		if !a.Forwarded && !slices.ContainsFunc(cur.Attachments, func(b Attachment) bool { return b.ID == a.ID }) {
			out = append(out, a)
		}
	}
	return out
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
		Reason: e.Reason, Before: before, EventAt: e.EventAt, NamesFolded: new(e.Names.folded()),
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

// lockFiles takes the files' lock until q's transaction ends.
func lockFiles(ctx context.Context, q db.DBTX) error {
	if err := queries.New().LockFiles(ctx, q); err != nil {
		return fmt.Errorf("lock attachment files: %w", err)
	}
	return nil
}

// storeFile writes the row of m's attachment and body under its hash, or only a removed row for a
// file someone removed; nothing for an attachment that has a row. Under lockFiles.
func storeFile(ctx context.Context, q db.DBTX, m CopyMeta, sum fileHash, contentType string, body []byte) error {
	size := int64(len(body))
	states, err := queries.New().StoreCopy(ctx, q, queries.StoreCopyParams{
		AttachmentID: db.ID64(m.AttachmentID), GuildID: db.ID64(m.GuildID), MessageID: db.ID64(m.MessageID), AuthorID: db.ID64(m.AuthorID),
		Filename: m.cleanFilename(), Sha256: sum[:], Size: &size, ContentType: &contentType,
	})
	if err != nil {
		return fmt.Errorf("store attachment %d: %w", m.AttachmentID, err)
	}
	if len(states) == 0 || CopyState(states[0]) != CopyStored {
		return nil
	}
	if body == nil {
		body = []byte{} // an empty file, not NULL
	}
	if err := queries.New().StoreFile(ctx, q, queries.StoreFileParams{Content: body, Sha256: sum[:]}); err != nil {
		return fmt.Errorf("store the file of attachment %d: %w", m.AttachmentID, err)
	}
	return nil
}

// insertCopy writes the row of an attachment that wasn't stored: too_large, skipped, failed or gone,
// with the size when known (-1 otherwise). An attachment that has a row keeps it.
func insertCopy(ctx context.Context, q db.DBTX, m CopyMeta, state CopyState, size int64) error {
	p := queries.InsertAttachmentCopyParams{
		AttachmentID: db.ID64(m.AttachmentID), GuildID: db.ID64(m.GuildID), MessageID: db.ID64(m.MessageID), AuthorID: db.ID64(m.AuthorID),
		Filename: m.cleanFilename(), State: string(state),
	}
	if size >= 0 {
		p.Size = &size
	}
	if err := queries.New().InsertAttachmentCopy(ctx, q, p); err != nil {
		return fmt.Errorf("insert attachment copy %d: %w", m.AttachmentID, err)
	}
	return nil
}

// deleteStoredCopies deletes every stored row of these files.
func deleteStoredCopies(ctx context.Context, q db.DBTX, sums [][]byte) error {
	if err := queries.New().DeleteStoredAttachments(ctx, q, sums); err != nil {
		return fmt.Errorf("delete stored attachment copies: %w", err)
	}
	return nil
}

// deleteCopies deletes the rows of these attachments, whatever their state.
func deleteCopies(ctx context.Context, q db.DBTX, ids []int64) error {
	if err := queries.New().DeleteAttachmentCopies(ctx, q, ids); err != nil {
		return fmt.Errorf("delete attachment copies: %w", err)
	}
	return nil
}

// deleteUnnamedFiles deletes up to lim files no stored row names, all of them for 0, and returns how
// many went. Under lockFiles.
func deleteUnnamedFiles(ctx context.Context, q db.DBTX, lim int64) (int64, error) {
	var most *int64
	if lim > 0 {
		most = &lim
	}
	n, err := queries.New().DeleteUnnamedFiles(ctx, q, most)
	if err != nil {
		return 0, fmt.Errorf("delete attachment files: %w", err)
	}
	return n, nil
}

// failMissing marks the stored rows without a file failed and returns how many.
func failMissing(ctx context.Context, q db.DBTX) (int64, error) {
	n, err := queries.New().FailMissingFiles(ctx, q)
	if err != nil {
		return 0, fmt.Errorf("mark missing attachment files: %w", err)
	}
	return n, nil
}

// filesSize is how many files are stored and their bytes.
func filesSize(ctx context.Context, q db.DBTX) (files, bytes int64, err error) {
	r, err := queries.New().FilesSize(ctx, q)
	if err != nil {
		return 0, 0, fmt.Errorf("measure attachment files: %w", err)
	}
	return r.Files, r.Bytes, nil
}

// readPart reads up to n bytes of the file sum from first on; none when the file is gone.
func readPart(ctx context.Context, q db.DBTX, sum fileHash, first, n int) ([]byte, error) {
	parts, err := queries.New().FilePart(ctx, q, queries.FilePartParams{
		Start: int32(first) + 1, N: int32(n), Sha256: sum[:], //nolint:gosec // a file is maxAttachMaxSize at most
	})
	if err != nil {
		return nil, fmt.Errorf("read attachment file: %w", err)
	}
	if len(parts) == 0 {
		return nil, nil
	}
	return parts[0], nil
}

// freeDisk is how many bytes are free where the database keeps its tables or its write-ahead log,
// whichever has less. Postgres has no function for it, so it runs stat, which its superuser and members
// of pg_execute_server_program may. By hand: sqlc knows neither COPY nor a table made on the way.
func freeDisk(ctx context.Context, d filesDB) (int64, error) {
	var free int64
	err := pgx.BeginFunc(ctx, d, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE attachment_disk (blocks bigint, size bigint) ON COMMIT DROP`); err != nil {
			return fmt.Errorf("temporary table: %w", err)
		}
		if _, err := tx.Exec(ctx, `COPY attachment_disk FROM PROGRAM 'stat -f -c "%a %S" . pg_wal/' (DELIMITER ' ')`); err != nil {
			return fmt.Errorf("run stat: %w", err)
		}
		return tx.QueryRow(ctx, `SELECT min(blocks * size) FROM attachment_disk`).Scan(&free)
	})
	if err != nil {
		return 0, fmt.Errorf("read the database's free disk space: %w", err)
	}
	return free, nil
}

// unkeptCopies reads up to lim copies with an ID above after, by ID: how many there are, the last
// one's ID, and those neither the cache nor the log lists.
func unkeptCopies(ctx context.Context, q db.DBTX, after int64, lim int32) (n int, last int64, unkept []int64, err error) {
	rows, err := queries.New().CopiesPage(ctx, q, queries.CopiesPageParams{After: after, Lim: lim})
	if err != nil {
		return 0, 0, nil, fmt.Errorf("list attachment copies: %w", err)
	}
	for _, r := range rows {
		last = r.AttachmentID
		if !r.Kept {
			unkept = append(unkept, r.AttachmentID)
		}
	}
	return len(rows), last, unkept, nil
}

// evictable are the next files the budget drops, at most lim and no more than need bytes ask for: those
// of no logged message first, then the one whose newest attachment is oldest.
func evictable(ctx context.Context, q db.DBTX, need int64, lim int32) ([][]byte, error) {
	rows, err := queries.New().EvictionOrder(ctx, q, lim)
	if err != nil {
		return nil, fmt.Errorf("list attachment copies to evict: %w", err)
	}
	var out [][]byte
	for _, r := range rows {
		if need <= 0 {
			break
		}
		out = append(out, r.Sum)
		need -= r.Size
	}
	return out, nil
}

// uncopiedFiles are the files without a row of cached messages by people sent from from up to
// before, of at most lim messages, the newest first.
func uncopiedFiles(ctx context.Context, q db.DBTX, from, before time.Time, selfID snowflake.ID, lim int32) ([]copyJob, error) {
	rows, err := queries.New().UncopiedMessages(ctx, q, queries.UncopiedMessagesParams{
		FromID: db.ID64(snowflake.New(from)), Before: db.ID64(snowflake.New(before)), SelfID: db.ID64(selfID), Lim: lim,
	})
	if err != nil {
		return nil, fmt.Errorf("list cached messages with files: %w", err)
	}
	var jobs []copyJob
	var ids []snowflake.ID
	for i := range rows {
		r := &rows[i]
		m := CachedMessage{
			MessageID: db.FromDB(r.MessageID), GuildID: db.FromDB(r.GuildID), ChannelID: db.FromDB(r.ChannelID),
			AuthorID: db.FromDB(r.AuthorID),
		}
		if jerr := json.Unmarshal(r.Attachments, &m.Attachments); jerr != nil {
			return nil, fmt.Errorf("decode attachments: %w", jerr)
		}
		for _, j := range copyJobs(&m) {
			jobs, ids = append(jobs, j), append(ids, j.meta.AttachmentID)
		}
	}
	have, err := copiesOf(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(jobs, func(j copyJob) bool { _, ok := have[j.meta.AttachmentID]; return ok }), nil
}

// copyInfo is what the message lists and the log posts show of a copy.
type copyInfo struct {
	messageID   snowflake.ID
	state       CopyState
	size        int64 // -1 for not known
	contentType string
	filename    string
	sum         fileHash // zero without a file
}

// copiesOf reads the rows of these attachments, by attachment.
func copiesOf(ctx context.Context, q db.DBTX, ids []snowflake.ID) (map[snowflake.ID]copyInfo, error) {
	if len(ids) == 0 {
		return map[snowflake.ID]copyInfo{}, nil
	}
	rows, err := queries.New().CopiesOf(ctx, q, ids64(ids))
	if err != nil {
		return nil, fmt.Errorf("read attachment copies: %w", err)
	}
	out := make(map[snowflake.ID]copyInfo, len(rows))
	for _, r := range rows {
		c := copyInfo{messageID: db.FromDB(r.MessageID), state: CopyState(r.State), size: -1, filename: r.Filename}
		copy(c.sum[:], r.Sha256)
		if r.Size != nil {
			c.size = *r.Size
		}
		if r.ContentType != nil {
			c.contentType = *r.ContentType
		}
		out[db.FromDB(r.AttachmentID)] = c
	}
	return out, nil
}

// shownCopy is a copy the message list shows now.
type shownCopy struct {
	sum         fileHash
	state       CopyState
	filename    string
	contentType string // sniffed from the bytes
	size        int64
}

// readShownCopy reads the copy of attachment id if an entry recorded since then, in none of hidden,
// lists the file; ok is false otherwise, and for an attachment without a file.
func readShownCopy(ctx context.Context, q db.DBTX, id, guildID snowflake.ID, since time.Time, hidden []snowflake.ID) (c shownCopy, ok bool, err error) {
	rows, err := queries.New().ShownCopy(ctx, q, queries.ShownCopyParams{
		AttachmentID: db.ID64(id), GuildID: db.ID64(guildID), Since: since, Hidden: ids64(hidden),
	})
	if err != nil {
		return shownCopy{}, false, fmt.Errorf("read attachment copy: %w", err)
	}
	if len(rows) == 0 || len(rows[0].Sha256) != len(c.sum) {
		return shownCopy{}, false, nil
	}
	r := rows[0]
	c = shownCopy{sum: fileHash(r.Sha256), state: CopyState(r.State), filename: r.Filename, size: r.Size}
	if r.ContentType != nil {
		c.contentType = *r.ContentType
	}
	return c, true, nil
}

// removeAttachment refuses sum from now on and marks its stored rows removed, in one statement.
func removeAttachment(ctx context.Context, q db.DBTX, sum fileHash, guildID, by snowflake.ID) (int64, error) {
	n, err := queries.New().RemoveAttachment(ctx, q, queries.RemoveAttachmentParams{
		Sha256: sum[:], GuildID: db.ID64(guildID), RemovedBy: db.ID64(by),
	})
	if err != nil {
		return 0, fmt.Errorf("remove attachment copies: %w", err)
	}
	return n, nil
}

// logFilter is a list of message_log rows (ADR 0013 §6): every set field narrows it.
type logFilter struct {
	guildID  snowflake.ID
	message  snowflake.ID   // one message's rows; 0 any
	authors  []snowflake.ID // any of them; nil any
	channels []snowflake.ID // any of them, threads by their parent; nil any, empty none
	hidden   []snowflake.ID // channels whose rows, their threads' included, are left out
	kind     string         // KindDeleted or KindEdited; "" both
	text     string         // in content or after, as typed; "" any
	from     *time.Time     // recorded at or after; nil no lower bound
	to       *time.Time     // recorded before; nil no upper bound
	before   int64          // the cursor: ids below it; 0 from the newest
	limit    int32          // rows at most
}

// logEntry is one row of message_log, as the list reads it.
type logEntry struct {
	id               int64
	kind             string
	messageID        snowflake.ID
	channelID        snowflake.ID
	parentID         snowflake.ID // 0 none
	authorID         snowflake.ID // 0 an uncached delete
	authorName       string
	authorAvatar     string // "" the default
	cached, bulk     bool
	content          string
	after            *string // nil for a delete
	attachments      []Attachment
	afterAttachments []Attachment // nil for a delete
	sentAt, at       time.Time
}

// listMessageLog reads a page of message_log, newest first by id. A date range becomes id bounds
// first, through the at index (messageLogCutoff of each end), so every scan runs on the id order
// and stops at the range's start, whatever the filters match: a text search reads at most the
// range's rows. Ids follow insertion and at the clock just before it, so a row whose at
// disagrees with its id order can fall on the wrong side of a bound. One message's rows are read
// on the message index, some authors' on theirs (channels then checked on each row), some
// channels' on theirs, the rest on the id order. Run it inside db.Read.
func listMessageLog(ctx context.Context, q db.DBTX, f logFilter) ([]logEntry, error) {
	before, from := f.before, int64(0)
	if before == 0 {
		before = math.MaxInt64
	}
	if f.from != nil {
		id, err := messageLogCutoff(ctx, q, *f.from)
		if err != nil {
			return nil, fmt.Errorf("message log range start: %w", err)
		}
		from = id
	}
	if f.to != nil {
		id, err := messageLogCutoff(ctx, q, *f.to)
		if err != nil {
			return nil, fmt.Errorf("message log range end: %w", err)
		}
		before = min(before, id)
	}
	if from >= before || (f.channels != nil && len(f.channels) == 0) {
		return []logEntry{}, nil // an empty range, or only hidden channels asked for
	}
	p := queries.ListMessageLogParams{
		GuildID: db.ID64(f.guildID), Before: before, FromID: from, Hidden: hiddenIDs(f.hidden),
		Kind: optionalText(f.kind), Pattern: likePattern(f.text), MaxRows: f.limit,
	}
	rows, err := listRows(ctx, q, f, p)
	if err != nil {
		return nil, fmt.Errorf("list message log: %w", err)
	}
	out := make([]logEntry, 0, len(rows))
	for i := range rows {
		row, err := fromLogEntry(&rows[i])
		if err != nil {
			return nil, fmt.Errorf("message log row %d: %w", rows[i].ID, err)
		}
		out = append(out, row)
	}
	return out, nil
}

// listRows runs the list query f's filters pick, with p's bounds and row filters.
func listRows(ctx context.Context, q db.DBTX, f logFilter, p queries.ListMessageLogParams) ([]queries.ListMessageLogRow, error) {
	qs := queries.New()
	switch {
	case f.message != 0:
		rows, err := qs.ListMessageLogByMessage(ctx, q, queries.ListMessageLogByMessageParams{
			MessageID: db.ID64(f.message), GuildID: p.GuildID, Before: p.Before, FromID: p.FromID, Hidden: p.Hidden, Kind: p.Kind,
			Pattern: p.Pattern, Authors: ids64(f.authors), Channels: ids64(f.channels), MaxRows: p.MaxRows,
		})
		return convertRows(rows, func(r queries.ListMessageLogByMessageRow) queries.ListMessageLogRow {
			return queries.ListMessageLogRow(r)
		}), err
	case len(f.authors) > 0:
		rows, err := qs.ListMessageLogByAuthor(ctx, q, queries.ListMessageLogByAuthorParams{
			Authors: ids64(f.authors), GuildID: p.GuildID, Before: p.Before, FromID: p.FromID, Hidden: p.Hidden, Kind: p.Kind,
			Pattern: p.Pattern, Channels: ids64(f.channels), MaxRows: p.MaxRows,
		})
		return convertRows(rows, func(r queries.ListMessageLogByAuthorRow) queries.ListMessageLogRow {
			return queries.ListMessageLogRow(r)
		}), err
	case len(f.channels) > 0:
		rows, err := qs.ListMessageLogByChannel(ctx, q, queries.ListMessageLogByChannelParams{
			Channels: ids64(f.channels), GuildID: p.GuildID, Before: p.Before, FromID: p.FromID, Hidden: p.Hidden, Kind: p.Kind,
			Pattern: p.Pattern, MaxRows: p.MaxRows,
		})
		return convertRows(rows, func(r queries.ListMessageLogByChannelRow) queries.ListMessageLogRow {
			return queries.ListMessageLogRow(r)
		}), err
	default:
		return qs.ListMessageLog(ctx, q, p) //nolint:wrapcheck // wrapped by listMessageLog
	}
}

// convertRows converts each row with conv.
func convertRows[T any](rows []T, conv func(T) queries.ListMessageLogRow) []queries.ListMessageLogRow {
	out := make([]queries.ListMessageLogRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, conv(r))
	}
	return out
}

// ids64 converts ids for the database; nil stays nil (NULL: no filter).
func ids64(ids []snowflake.ID) []int64 {
	if ids == nil {
		return nil
	}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		out = append(out, db.ID64(id))
	}
	return out
}

// hiddenIDs converts the hidden channels for the database: never nil, since <> ALL(NULL) would
// hide every row.
func hiddenIDs(ids []snowflake.ID) []int64 {
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		out = append(out, db.ID64(id))
	}
	return out
}

// likePattern is ILIKE's pattern for text anywhere in a value, with ILIKE's own characters (%,
// _ and the escape \) escaped; nil for no text.
func likePattern(text string) *string {
	if text == "" {
		return nil
	}
	p := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text) + "%"
	return &p
}

// fromLogEntry converts a message_log row.
func fromLogEntry(r *queries.ListMessageLogRow) (logEntry, error) {
	row := logEntry{
		id: r.ID, kind: r.Kind, messageID: db.FromDB(r.MessageID), channelID: db.FromDB(r.ChannelID),
		authorName: r.AuthorName, cached: r.Cached, bulk: r.Bulk, content: r.Content, after: r.After,
		sentAt: r.SentAt, at: r.At,
	}
	if r.ParentID != nil {
		row.parentID = db.FromDB(*r.ParentID)
	}
	if r.AuthorID != nil {
		row.authorID = db.FromDB(*r.AuthorID)
	}
	if r.AuthorAvatar != nil {
		row.authorAvatar = *r.AuthorAvatar
	}
	if err := json.Unmarshal(r.Attachments, &row.attachments); err != nil {
		return logEntry{}, fmt.Errorf("decode attachments: %w", err)
	}
	if r.AfterAttachments != nil {
		row.afterAttachments = []Attachment{}
		if err := json.Unmarshal(r.AfterAttachments, &row.afterAttachments); err != nil {
			return logEntry{}, fmt.Errorf("decode attachments after: %w", err)
		}
	}
	return row, nil
}

// departedRow is a person found by a recorded name, with their newest names.
type departedRow struct {
	userID snowflake.ID
	names  memberNames
	avatar *string
}

// searchDeparted finds up to lim people whose recorded names (names_folded) contain folded, an
// extmatch.Normalize result, those matched most recently first, each with their newest names.
// Rows without a username are skipped. Run it inside db.Read.
func searchDeparted(ctx context.Context, q db.DBTX, guildID snowflake.ID, folded string, lim int32) ([]departedRow, error) {
	rows, err := queries.New().SearchDeparted(ctx, q, queries.SearchDepartedParams{
		GuildID: db.ID64(guildID), Pattern: likePattern(folded), Lim: lim,
	})
	if err != nil {
		return nil, fmt.Errorf("search recorded names: %w", err)
	}
	out := make([]departedRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, departedRow{
			userID: db.FromDB(r.UserID),
			names:  memberNames{Username: r.Username, GlobalName: r.GlobalName, Nick: r.Nick}, avatar: r.Avatar,
		})
	}
	return out, nil
}

// lastNames is a person's newest recorded names and avatar hash; false when no row names them.
func lastNames(ctx context.Context, q db.DBTX, guildID, userID snowflake.ID) (person, bool, error) {
	rows, err := queries.New().LastNames(ctx, q, queries.LastNamesParams{GuildID: db.ID64(guildID), UserID: db.ID64(userID)})
	if err != nil {
		return person{}, false, fmt.Errorf("last names of %d: %w", userID, err)
	}
	if len(rows) == 0 {
		return person{}, false, nil
	}
	r := rows[0]
	return person{Names: memberNames{Username: r.Username, GlobalName: r.GlobalName, Nick: r.Nick}, Avatar: r.Avatar}, true, nil
}

// timelineRow is one row of a person's member history as MemberTimeline reads it.
type timelineRow struct {
	id          int64
	kind        string
	names       memberNames
	flags       discord.MemberFlags
	pending     bool
	moderatorID snowflake.ID
	reason      *string
	before      *memberNames
	eventAt     time.Time
}

// timelineCursor is a position in a person's member history: the last row's (event_at, id).
type timelineCursor struct {
	At time.Time `json:"at"`
	ID int64     `json:"id"`
}

// memberTimeline reads up to lim rows of a person's member history, newest first, below after
// (nil: from the newest), without the leaves a kick or ban caused. Run it inside db.Read.
func memberTimeline(ctx context.Context, q db.DBTX, guildID, userID snowflake.ID, after *timelineCursor, lim int32,
) ([]timelineRow, error) {
	p := queries.MemberTimelineParams{GuildID: db.ID64(guildID), UserID: db.ID64(userID), MaxRows: lim}
	if after != nil {
		p.AfterAt, p.AfterID = &after.At, after.ID
	}
	rows, err := queries.New().MemberTimeline(ctx, q, p)
	if err != nil {
		return nil, fmt.Errorf("member history of %d: %w", userID, err)
	}
	out := make([]timelineRow, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		row := timelineRow{
			id: r.ID, kind: r.Kind, names: memberNames{Username: r.Username, GlobalName: r.GlobalName, Nick: r.Nick},
			pending: r.Pending != nil && *r.Pending, moderatorID: optionalFromDB(r.ModeratorID), reason: r.Reason, eventAt: r.EventAt,
		}
		if r.Flags != nil {
			row.flags = discord.MemberFlags(*r.Flags)
		}
		if r.Before != nil {
			var b memberNames
			if err := json.Unmarshal(r.Before, &b); err != nil {
				return nil, fmt.Errorf("member event %d: names before: %w", r.ID, err)
			}
			row.before = &b
		}
		out = append(out, row)
	}
	return out, nil
}

// wasMember reports whether member_events records the person in the server once (WasMember).
func wasMember(ctx context.Context, q db.DBTX, guildID, userID snowflake.ID) (bool, error) {
	ok, err := queries.New().WasMember(ctx, q, queries.WasMemberParams{GuildID: db.ID64(guildID), UserID: db.ID64(userID)})
	if err != nil {
		return false, fmt.Errorf("membership of %d: %w", userID, err)
	}
	return ok, nil
}

// foldNamesBatch writes names_folded (memberNames.folded) of up to lim rows recorded before
// migration 00023, oldest first, and returns how many it read: fewer than lim once none are left.
func foldNamesBatch(ctx context.Context, q db.DBTX, lim int32) (int64, error) {
	rows, err := queries.New().UnfoldedMemberEvents(ctx, q, lim)
	if err != nil {
		return 0, fmt.Errorf("list member events without folded names: %w", err)
	}
	if len(rows) == 0 {
		return 0, nil
	}
	type set struct {
		ID     int64  `json:"id"`
		Folded string `json:"folded"`
	}
	sets := make([]set, len(rows))
	for i := range rows {
		r := &rows[i]
		sets[i] = set{ID: r.ID, Folded: memberNames{Username: r.Username, GlobalName: r.GlobalName, Nick: r.Nick}.folded()}
	}
	raw, err := json.Marshal(sets)
	if err != nil {
		return 0, fmt.Errorf("encode folded names: %w", err)
	}
	if err := queries.New().SetNamesFolded(ctx, q, raw); err != nil {
		return 0, fmt.Errorf("write folded names: %w", err)
	}
	return int64(len(rows)), nil
}

// optionalFromDB is a nullable ID column's value; 0 for NULL.
func optionalFromDB(v *int64) snowflake.ID {
	if v == nil {
		return 0
	}
	return db.FromDB(*v)
}
