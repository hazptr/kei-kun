package sticky

import (
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/reply"
)

// The Sticky messages section's API (ADR 0024): paths and wire types. tygo turns this file into
// web/src/api/gen/sticky.ts (tygo.yaml); it holds only types and constants that go on the wire.

// The section's routes, under /api/m/sticky. A sticky is named by its channel.
const (
	// PathStickies lists the stickies of the channels the viewer may see (GET: Stickies) and
	// creates one (POST: CreateSticky, answered with the new Sticky).
	PathStickies = "/stickies"
	// PathSticky is one channel's sticky ({channel}): GET answers Sticky, PATCH (EditSticky)
	// replaces its fields and answers Sticky, DELETE removes it and answers Deleted; 404 not_found
	// without one or for a channel the viewer can't see. A PATCH is 409 conflict when the sticky
	// changed since baseUpdatedAt.
	PathSticky = "/stickies/{channel}"
	// PathEnabled switches the sticky on or off (PATCH: SetEnabled), answered with the Sticky; 404
	// and 409 as PathSticky's PATCH.
	PathEnabled = "/stickies/{channel}/enabled"
	// PathChannels is GET: the channels the viewer may see (pickers.Channels).
	PathChannels = "/channels"
)

// Limits of a sticky, shared with the app's forms.
const (
	// MaxStickies is how many stickies a server may have.
	MaxStickies = 50
	// MaxContent is a text sticky's length in UTF-16 code units, Discord's message limit.
	MaxContent = 2000
	// MinEvery and MaxEvery bound after how many messages a sticky is posted again.
	MinEvery = 1
	MaxEvery = 100
)

// Kind is what a sticky posts.
type Kind string

// The kinds.
const (
	KindEmbed Kind = "embed" // the default
	KindText  Kind = "text"
)

// State is what a sticky is doing.
type State string

// The states.
const (
	// StateOff is switched off, nothing posted.
	StateOff State = "off"
	// StateRemoving is switched off with its copy still posted.
	StateRemoving State = "removing"
	// StatePending is not posted yet, or changed and waiting for its next post.
	StatePending State = "pending"
	// StatePosted is posted as it is.
	StatePosted State = "posted"
	// StateRetrying is a call that failed and is tried again shortly.
	StateRetrying State = "retrying"
	// StateFailed is a call Discord refuses, or missing permissions; Problem says which.
	StateFailed State = "failed"
	// StateNoChannel is a channel deleted in Discord.
	StateNoChannel State = "no_channel"
	// StateShadow is the module in Shadow: nothing is posted.
	StateShadow State = "shadow"
	// StateFeatureOff is the module Off: nothing is posted, nor the copy of a sticky switched off
	// removed, until it runs.
	StateFeatureOff State = "feature_off"
)

// Stickies is GET /stickies: at most MaxStickies, by channel position.
type Stickies struct {
	Items []Row `json:"items"`
}

// Row is one sticky of the list.
type Row struct {
	Post Post `json:"post"`
	Kind Kind `json:"kind"`
	// Title is an embed's title; "" for a text.
	Title string `json:"title"`
	// Preview is the text's or the embed's first 200 characters on one line, the title aside,
	// ending in "…" when cut.
	Preview   string    `json:"preview"`
	Color     int       `json:"color"` // an embed's; 0: none
	Enabled   bool      `json:"enabled"`
	UpdatedAt time.Time `json:"updatedAt"` // as Sticky's
}

// Post is a sticky's channel and what became of it there.
type Post struct {
	ChannelID snowflake.ID `json:"channelId"`
	// Channel is the channel's name; "" for one deleted in Discord.
	Channel string `json:"channel"`
	State   State  `json:"state"`
	// Problem is why it is failed or retrying, in the viewer's language; "" for none.
	Problem string `json:"problem"`
	// PostedAt is when the bot last posted it; null before the first time.
	PostedAt *time.Time `json:"postedAt" tstype:"string | null,required"`
	// URL is the posted copy's link; "" without one.
	URL string `json:"url"`
}

// Input is a sticky's fields as the form sends them.
type Input struct {
	Kind Kind `json:"kind" default:"embed"`
	// Content is a text sticky's text; an embed sticky's is empty.
	Content string `json:"content"`
	// Embed is an embed sticky's embed; a text sticky has none.
	Embed *reply.Embed `json:"embed,omitempty"`
	// Quiet is how long the channel must be quiet before the sticky is posted again, "5s" to
	// "10m", as the settings write durations.
	Quiet string `json:"quiet" default:"30s"`
	// Every is after how many messages it is posted again without waiting for quiet.
	Every   int  `json:"every" default:"10"`
	Enabled bool `json:"enabled" default:"true"`
}

// CreateSticky is POST /stickies.
type CreateSticky struct {
	ChannelID snowflake.ID `json:"channelId"`
	Sticky    Input        `json:"sticky"`
}

// EditSticky is PATCH /stickies/{channel}: every field, replaced, and the UpdatedAt the editor
// started from.
type EditSticky struct {
	Sticky        Input     `json:"sticky"`
	BaseUpdatedAt time.Time `json:"baseUpdatedAt"`
}

// SetEnabled is PATCH /stickies/{channel}/enabled.
type SetEnabled struct {
	Enabled       bool      `json:"enabled"`
	BaseUpdatedAt time.Time `json:"baseUpdatedAt"`
}

// Sticky is GET /stickies/{channel}, and the answer to every change but a delete.
type Sticky struct {
	Post      Post      `json:"post"`
	Input     Input     `json:"input"`
	CreatedAt time.Time `json:"createdAt"`
	// UpdatedAt is the sticky's version: a change sends it back as baseUpdatedAt, as it came.
	UpdatedAt time.Time `json:"updatedAt"`
	// CreatedBy and UpdatedBy are who made the sticky and who last changed it; null for no one.
	CreatedBy *snowflake.ID `json:"createdBy" tstype:"string | null,required"`
	UpdatedBy *snowflake.ID `json:"updatedBy" tstype:"string | null,required"`
	// People names them, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// Deleted is DELETE /stickies/{channel}: the sticky removed; its copy is deleted next.
type Deleted struct {
	ChannelID snowflake.ID `json:"channelId"`
}
