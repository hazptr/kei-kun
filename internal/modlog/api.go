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
