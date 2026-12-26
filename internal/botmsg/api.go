package botmsg

import (
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/pickers"
	"github.com/hazptr/kei-kun/internal/reply"
)

// The Bot messages section's API (ADR 0041): paths and wire types. tygo turns this file into
// web/src/api/gen/botmsg.ts (tygo.yaml); it holds only types and constants that go on the wire.

// The section's routes, under /api/m/botmsg. A message is named by the UUID its form made. One in a
// channel the viewer can't write in is 404.
const (
	// PathMessages lists the messages of the channels the viewer may write in, and those of deleted
	// channels they sent (the owner and Administrators: all), newest first (GET: Messages, ?before= and ?limit=), and sends one (POST: SendMessage,
	// answered with the Message). The same request again answers what became of the first; one with its ID
	// and another text or channel is 409 already_sent (AlreadySent).
	PathMessages = "/messages"
	// PathMessage is one message ({id}): GET answers Message; PATCH (EditMessage) edits it in Discord
	// and answers Message, 409 conflict when it changed since baseUpdatedAt or isn't confirmed; DELETE
	// deletes it in Discord too and answers Deleted.
	PathMessage = "/messages/{id}"
	// PathSend is POST (SendIfMissing): a message that isn't confirmed is looked for, and sent when it isn't
	// there; answered with the Message. 409 conflict when it pings another role than the request says.
	PathSend = "/messages/{id}/send"
	// PathChannels is GET: Channels.
	PathChannels = "/channels"
)

// MaxContent is a message's text in UTF-16 code units, Discord's limit.
const MaxContent = 2000

// CodeNoAnswer is the code of a 502: whether Discord edited or deleted the message isn't known.
const CodeNoAnswer = "discord_no_answer"

// CodeAlreadySent is the code of a 409: the ID was sent before, with another text or to another channel.
const CodeAlreadySent = "already_sent"

// AlreadySent is what CodeAlreadySent carries: the message sent before.
type AlreadySent struct {
	ID string `json:"id"`
}

// Channels is GET /channels.
type Channels struct {
	// Channels are the channels the viewer sees, threads aside, by position: what a text may mention.
	Channels []pickers.Channel `json:"channels"`
	// Targets are those of them the viewer may send a message to.
	Targets []Target `json:"targets"`
	// Roles are the server's but @everyone, highest first.
	Roles []Role `json:"roles"`
}

// Target is a channel a message may be sent to.
type Target struct {
	ChannelID snowflake.ID `json:"channelId"`
	// Missing are the permissions the bot lacks there for a text, by their Discord names; MissingEmbed
	// those for an embed.
	Missing      []string `json:"missing"`
	MissingEmbed []string `json:"missingEmbed"`
	// Pings says the viewer may ping every role there, not only the mentionable ones; MissingPing are the
	// permissions the bot lacks there for one that isn't mentionable.
	Pings       bool     `json:"pings"`
	MissingPing []string `json:"missingPing"`
}

// Role is a role a message may ping.
type Role struct {
	ID    snowflake.ID `json:"id"`
	Name  string       `json:"name"`
	Color int          `json:"color"` // RGB; 0 is none
	// Mentionable says everyone may ping it.
	Mentionable bool `json:"mentionable"`
}

// Messages is GET /messages.
type Messages struct {
	Items []Row  `json:"items"`
	Next  string `json:"next"` // the cursor of the following page (?before=); "" on the last
	// People names who sent them, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// Row is one message of the list.
type Row struct {
	ID string `json:"id"`
	// ChannelID is its channel, Channel that one's name; "" for one deleted in Discord.
	ChannelID snowflake.ID `json:"channelId"`
	Channel   string       `json:"channel"`
	// Title is the embed's title; "" for none.
	Title string `json:"title"`
	// Preview is the first 200 characters of the text, else of the embed, on one line, the title aside,
	// ending in "…" when cut.
	Preview string `json:"preview"`
	Color   int    `json:"color"` // the embed's; 0: none
	// Confirmed says Discord has it. Without, it may or may not be there.
	Confirmed bool         `json:"confirmed"`
	SentAt    time.Time    `json:"sentAt"`
	SentBy    snowflake.ID `json:"sentBy"`
}

// Input is what a message says: a text, an embed, or both.
type Input struct {
	Content string       `json:"content"`
	Embed   *reply.Embed `json:"embed,omitempty"`
}

// SendMessage is POST /messages.
type SendMessage struct {
	// ID is a UUID the form makes once, 32 hexadecimal digits: the same ID never sends twice.
	ID        string       `json:"id" default:"random"`
	ChannelID snowflake.ID `json:"channelId"`
	Message   Input        `json:"message"`
	// PingRoleID is the role it pings; null for none.
	PingRoleID *snowflake.ID `json:"pingRoleId" tstype:"string | null,required"`
}

// SendIfMissing is POST /messages/{id}/send.
type SendIfMissing struct {
	// PingRoleID is the role the page said it pings; null for none.
	PingRoleID *snowflake.ID `json:"pingRoleId" tstype:"string | null,required"`
}

// EditMessage is PATCH /messages/{id}: what it says from now on, and the UpdatedAt the editor started
// from.
type EditMessage struct {
	Message       Input     `json:"message"`
	BaseUpdatedAt time.Time `json:"baseUpdatedAt"`
}

// Message is GET /messages/{id}, and the answer to every change but a delete.
type Message struct {
	ID        string       `json:"id"`
	ChannelID snowflake.ID `json:"channelId"`
	Channel   string       `json:"channel"` // as Row's
	Input     Input        `json:"input"`
	// Ping is the role it pinged when it was sent; null for none.
	Ping      *Ping `json:"ping" tstype:"Ping | null,required"`
	Confirmed bool  `json:"confirmed" cli:"it may not be there=false"` // as Row's
	// URL is the message's link; "" while it isn't confirmed or when its channel is deleted.
	URL    string       `json:"url"`
	SentAt time.Time    `json:"sentAt"`
	SentBy snowflake.ID `json:"sentBy"`
	// EditedAt and EditedBy are the last edit's; null for none.
	EditedAt *time.Time    `json:"editedAt" tstype:"string | null,required"`
	EditedBy *snowflake.ID `json:"editedBy" tstype:"string | null,required"`
	// UpdatedAt is the message's version: an edit sends it back as baseUpdatedAt, as it came.
	UpdatedAt time.Time `json:"updatedAt"`
	// People names who sent and who edited it, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// Ping is the role a message pings: its name "" for one deleted since.
type Ping struct {
	RoleID snowflake.ID `json:"roleId"`
	Name   string       `json:"name"`
}

// Deleted is DELETE /messages/{id}.
type Deleted struct {
	ID string `json:"id"`
}
