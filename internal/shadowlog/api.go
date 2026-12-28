package shadowlog

import (
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
)

// The Shadow log section's API (ADR 0031): paths and wire types. tygo turns this file into
// web/src/api/gen/shadowlog.ts (tygo.yaml); it holds only types and constants that go on the wire.

// PathEntries (under /api/m/shadowlog) is GET: what features would have done (Entries), newest first.
// Filters: module (a feature's name), member (a user ID), from (inclusive) and to (exclusive) as RFC
// 3339 times; before (the cursor) and limit.
const PathEntries = "/entries"

// Entries is GET /entries: a webapi.Page of Row and what it names.
type Entries struct {
	Items []Row  `json:"items"`
	Next  string `json:"next"` // the cursor of the following page (?before=); "" on the last
	// People names each member, Channels and Roles those the gateway cache holds, keyed by ID.
	People   map[snowflake.ID]people.Person `json:"people"`
	Channels map[snowflake.ID]string        `json:"channels"`
	Roles    map[snowflake.ID]string        `json:"roles"`
	// Features are the features that have a Shadow mode, whatever mode they are in.
	Features []Feature `json:"features"`
}

// Feature is a feature that writes entries.
type Feature struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	// Group is its settings group; "" for none.
	Group string `json:"group"`
}

// Row is one thing a feature would have done.
type Row struct {
	ID     int64     `json:"id"`
	At     time.Time `json:"at"`
	Module string    `json:"module"`
	// Kind is the stable code of what it is, Label its name.
	Kind  string `json:"kind"`
	Label string `json:"label"`
	// ChannelID is where it would have happened; null for an entry about no channel.
	ChannelID *snowflake.ID `json:"channelId" tstype:"string | null,required"`
	// URL leads to the message that led to it, else (none, or deleted) to the channel; "" without either.
	URL string `json:"url"`
	// Users are the message's author, or whom the action is about.
	Users []snowflake.ID `json:"users"`
	// Content is the start of the message, as written.
	Content string `json:"content"`
	Detail  Detail `json:"detail"`
}

// Detail is what would have been sent or done; the parts that don't apply are left out.
type Detail struct {
	// Name is the tag's, the rule's or the repository's.
	Name string `json:"name,omitzero" tstype:",optional"`
	// Text is the start of what would have been sent.
	Text  string `json:"text,omitzero" tstype:",optional"`
	Links []Link `json:"links,omitempty" tstype:",optional"`
	// Add and Remove are the roles given and taken.
	Add    []snowflake.ID `json:"add,omitempty" tstype:",optional"`
	Remove []snowflake.ID `json:"remove,omitempty" tstype:",optional"`
	// Levels are the levels the users reached, in the same order.
	Levels []int `json:"levels,omitempty" tstype:",optional"`
	// Deletes: the message would have been deleted as well.
	Deletes bool `json:"deletes,omitzero" tstype:",optional"`
	// Messages is how many messages would have been deleted.
	Messages int `json:"messages,omitzero" tstype:",optional"`
	// Stars is how many stars the message had.
	Stars int `json:"stars,omitzero" tstype:",optional"`
	// Duration is a timeout's length, as text.
	Duration string `json:"duration,omitzero" tstype:",optional"`
	// Image: the message's image led to it, not its text.
	Image bool `json:"image,omitzero" tstype:",optional"`
	// Log: the message's log file led to it, not its text.
	Log bool `json:"log,omitzero" tstype:",optional"`
	// Deleted: the message was deleted in Discord, so neither it nor the answer is kept any longer.
	Deleted bool `json:"deleted,omitzero" tstype:",optional"`
	// Private: @everyone can't read the channel, so neither the message nor the answer was kept.
	Private bool `json:"private,omitzero" tstype:",optional"`
}

// Link is an issue.
type Link struct {
	Text string `json:"text"`
	URL  string `json:"url"`
}
