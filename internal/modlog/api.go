package modlog

import (
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
)

// The Messages section's API (ADR 0013 §6): paths and wire types. tygo turns this file into
// web/src/api/gen/modlog.ts (tygo.yaml); it holds only types and constants that go on the wire.

// The section's routes are under /api/m/modlog.

// PathMessages is GET: the deleted and edited messages (Messages).
const PathMessages = "/messages"

// PathChannels is GET: the logged channels, for the channel filter (Channels).
const PathChannels = "/channels"

// CodeRangeTooLong refuses a date range longer than message_log_ttl, or than MaxTextRangeDays
// with a text search.
const CodeRangeTooLong = "range_too_long"

// MaxTextRangeDays is the longest date range a text search (q) may cover, in days: the scan
// reads every row of the range (ADR 0013 §6, D4).
const MaxTextRangeDays = 31

// DefaultRangeDays is the date range of a list without from, in days before to (or now): the
// last week, or the retention if shorter.
const DefaultRangeDays = 7

// Message entry kinds.
const (
	KindDeleted = "deleted"
	KindEdited  = "edited"
)

// Messages is GET /api/m/modlog/messages: a page of recorded deletes and edits, newest first,
// and the people its authors are. Filters: author and channel (IDs, repeatable, at most
// MaxFilterIDs each; a channel or forum includes its threads and posts), kind, from (inclusive)
// and to (exclusive) as RFC 3339 times on when the row was recorded (default the last
// DefaultRangeDays), q (text in the old or new text, 1 to 100 characters), message (one message's
// rows, any date), before (the cursor) and limit.
type Messages struct {
	Items  []MessageEntry                 `json:"items"`
	Next   string                         `json:"next"` // the cursor of the following page; "" on the last
	People map[snowflake.ID]people.Person `json:"people"`
	// From is where the list's range starts: from as given, else the default before to (or now),
	// never before the retention.
	From time.Time `json:"from"`
	// Threads names the threads and forum posts on the page that the bot's cache holds.
	Threads map[snowflake.ID]string `json:"threads"`
}

// MaxFilterIDs is how many authors, and how many channels, one list may filter by.
const MaxFilterIDs = 25

// MessageEntry is one recorded delete or edit.
type MessageEntry struct {
	ID        int64        `json:"id"`
	Kind      string       `json:"kind"` // KindDeleted or KindEdited
	MessageID snowflake.ID `json:"messageId"`
	ChannelID snowflake.ID `json:"channelId"` // the thread or forum post for a message in one
	// ParentID is the thread's or forum post's channel; null for a message outside a thread.
	ParentID *snowflake.ID `json:"parentId" tstype:"string | null,required"`
	// AuthorID names the author in People; null for a delete of a message that wasn't cached.
	AuthorID *snowflake.ID `json:"authorId" tstype:"string | null,required"`
	Cached   bool          `json:"cached"` // false: the old text and files are unknown
	Bulk     bool          `json:"bulk"`   // deleted in a bulk delete
	// Content is the deleted message's last text, or the edited message's text before.
	Content string `json:"content"`
	// After is the edited message's text after; null for a delete.
	After       *string       `json:"after" tstype:"string | null,required"`
	Attachments []MessageFile `json:"attachments"` // as Content
	// AfterAttachments are the edited message's files after; null for a delete.
	AfterAttachments *[]MessageFile `json:"afterAttachments" tstype:"MessageFile[] | null,required"`
	SentAt           time.Time      `json:"sentAt"`
	At               time.Time      `json:"at"` // when the delete or edit was recorded
	// Jump links the message for an edit, its channel for a delete.
	Jump string `json:"jump"`
}

// MessageFile is a file on a recorded message, as the message cache kept it.
type MessageFile struct {
	ID          snowflake.ID `json:"id"`
	Filename    string       `json:"filename"`
	URL         string       `json:"url"` // on cdn.discordapp.com, signed to expire
	Size        int          `json:"size"`
	ContentType string       `json:"contentType"` // "" when Discord sent none
	// ExpiresAt is when the URL's signature runs out (its ex parameter), a hint; null without one.
	ExpiresAt *time.Time `json:"expiresAt" tstype:"string | null,required"`
	// Copy is the bot's own copy of the file; null when it has none and never tried.
	Copy *FileCopy `json:"copy" tstype:"FileCopy | null,required"`
}

// FileCopy is what became of the copy of a file.
type FileCopy struct {
	// State is stored, too_large, skipped (over the author's quota), failed, gone (Discord had
	// dropped it already) or removed (Remove file).
	State string   `json:"state"`
	URL   string   `json:"url"`  // the copy, on this origin; "" unless stored
	Size  int64    `json:"size"` // in bytes; -1 for not known
	Kind  FileKind `json:"kind"`
}

// FileKind is what a page may do with a copy, by the type its bytes show, never by its name.
type FileKind string

// The kinds of copies: only images and videos open in the page, anything else is a download.
const (
	FileImage FileKind = "image"
	FileVideo FileKind = "video"
	FileOther FileKind = "other"
)

// PathFile is GET: the bytes of a copy, with ranges ({attachment}: the file's ID). 404 not_found
// unless a list would show an entry with the file now.
const PathFile = "/files/{attachment}"

// PathRemoveFile is POST: the file is deleted wherever it was posted, and never copied again; for
// holders of modlog.files.remove. 404 as PathFile. The answer is FileRemoved.
const PathRemoveFile = "/files/{attachment}/remove"

// FileRemoved is the answer to PathRemoveFile.
type FileRemoved struct {
	Copies int64 `json:"copies"` // how many posted files shared it
}

// Channels is GET /api/m/modlog/channels: the server's text, announcement and forum channels
// from the bot's cache whose messages are logged (log channels and ignored channels left out),
// by position. Every staff member sees every logged channel (ADR 0013 §4).
type Channels struct {
	Channels []Channel `json:"channels"`
}

// Channel is one logged channel.
type Channel struct {
	ID       snowflake.ID `json:"id"`
	Name     string       `json:"name"`
	Type     int          `json:"type"` // Discord's channel type number
	Position int          `json:"position"`
	// ParentID is the channel's category; null for none.
	ParentID *snowflake.ID `json:"parentId" tstype:"string | null,required"`
}

// PathPerson is GET: one person's profile and member history ({id}: their user ID), Profile; 404
// not_found for an {id} that isn't a user ID. Anyone may be asked for, in the server or not.
const PathPerson = "/people/{id}"

// Member event kinds: a person's joins, leaves, kicks, bans, unbans and name changes.
const (
	EventJoined   = "joined"
	EventLeft     = "left"
	EventKicked   = "kicked"
	EventBanned   = "banned"
	EventUnbanned = "unbanned"
	EventRenamed  = "renamed"
)

// Profile is GET /api/m/modlog/people/{id}: who the person is now, and a page of their member
// history. Filters: before (the events' cursor) and limit.
type Profile struct {
	// Person names them: the member cache, else their newest recorded names, else Discord.
	Person   people.Person `json:"person"`
	InServer bool          `json:"inServer"`
	// Left is set when they aren't in the server but member_events records them in it once (a
	// join, leave, kick or name change); false for someone never seen in it (no rows, or only
	// bans and unbans). A member the cache hasn't loaded yet, while it fills after a start, reads
	// as not in the server.
	Left bool `json:"left"`
	// JoinedAt is when they joined the server, from the member cache; null when not in it.
	JoinedAt  *time.Time `json:"joinedAt" tstype:"string | null,required"`
	CreatedAt time.Time  `json:"createdAt"` // the account's creation, from the ID
	Events    EventPage  `json:"events"`
	// People names the moderators on the page.
	People map[snowflake.ID]people.Person `json:"people"`
}

// EventPage is a page of a person's member events, newest first.
type EventPage struct {
	Items []MemberEvent `json:"items"`
	Next  string        `json:"next"` // the cursor of the following page; "" on the last
}

// MemberEvent is one event of a person's member history. A leave and the kick or ban that caused
// it (within 60 s of each other) are one event: the EventKicked or EventBanned, at the audit
// entry's time, with its moderator and reason; each kick or ban stands for at most one leave, the
// nearest.
type MemberEvent struct {
	ID   int64     `json:"id"`
	Kind string    `json:"kind"` // one of the Event kinds
	At   time.Time `json:"at"`
	// Names are the person's names at the time: after the change for EventRenamed; an empty
	// username when not known (a kick, ban or unban of someone the bot never saw).
	Names MemberNames `json:"names"`
	// Before are the names before an EventRenamed; null for every other kind.
	Before *MemberNames `json:"before" tstype:"MemberNames | null,required"`
	// ModeratorID and Reason are a kick's, ban's or unban's, from Discord's audit log; null when
	// none.
	ModeratorID *snowflake.ID `json:"moderatorId" tstype:"string | null,required"`
	Reason      *string       `json:"reason" tstype:"string | null,required"`
	// Case is the number of the bot's case for a kick, ban or unban (opened within 60 s of it);
	// null when none.
	Case *int `json:"case" tstype:"number | null,required"`
	// Rejoin, Bypass and Pending are an EventJoined's: they had been a member before, they
	// skipped verification, membership screening was pending.
	Rejoin  bool `json:"rejoin"`
	Bypass  bool `json:"bypass"`
	Pending bool `json:"pending"`
}

// MemberNames are a person's names at one time.
type MemberNames struct {
	Username   string  `json:"username"`
	GlobalName *string `json:"globalName" tstype:"string | null,required"`
	Nick       *string `json:"nick" tstype:"string | null,required"`
}
