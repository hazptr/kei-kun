package antispam

import (
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
)

// The Anti-spam section's API (ADR 0021, amended 2026-12-22; ADR 0013 §12): paths and wire types. tygo turns this
// file into web/src/api/gen/antispam.ts (tygo.yaml); it holds only types and constants that go on
// the wire.

// The section's routes, under /api/m/antispam.
const (
	// PathNotice is what the honeypot notice's preview needs besides the settings (GET: Notice).
	PathNotice = "/notice"
	// PathNoticePicture is the notice's own picture (GET: image/png).
	PathNoticePicture = "/notice/picture"
	// PathHits is GET, under antispam.hits: the messages posted in the honeypot (Hits), newest first.
	// Filters: member (a user ID), case (the number of the case a hit opened), from (inclusive) and to
	// (exclusive) as RFC 3339 times; before (the cursor) and limit.
	PathHits = "/hits"
)

// CountMark stands for the number in Notice.Counter.
const CountMark = "{n}"

// Notice is the honeypot notice's texts where the settings give none, in the server's language as
// the bot posts them, and the bans counted.
type Notice struct {
	Heading string `json:"heading"`
	// TextBan and TextSoftban are the default text for each honeypot action.
	TextBan     string `json:"textBan"`
	TextSoftban string `json:"textSoftban"`
	// Counter is the counter's label, CountMark in place of the number.
	Counter string `json:"counter"`
	// Alt is the picture's alternative text.
	Alt string `json:"alt"`
	// Bans is the honeypot's bans now, without the starting count.
	Bans int64 `json:"bans"`
}

// Hits is GET /hits: a webapi.Page of Hit and the people it names.
type Hits struct {
	Items []Hit  `json:"items"`
	Next  string `json:"next"` // the cursor of the following page (?before=); "" on the last
	// People names each member and app, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// Hit is a message posted in the honeypot and what the bot did about it. A burst of one member's is
// one hit, its first message.
type Hit struct {
	ID     int64        `json:"id"`
	UserID snowflake.ID `json:"userId"`
	At     time.Time    `json:"at"`
	// Content is the message's text as written, a forwarded message's included.
	Content string    `json:"content"`
	Files   []HitFile `json:"files"`
	// Action is ban or softban: what was done, or would have been.
	Action string `json:"action"`
	// Shadow: nothing was done, anti-spam ran in Shadow.
	Shadow bool `json:"shadow"`
	// Failed: the action failed, nothing was done. A softban whose ban stayed is a ban with an Error.
	Failed bool `json:"failed"`
	// Error is what went wrong, as the alert says it: the action, then a failed delete of an app's
	// message, a line each; "" for nothing.
	Error string `json:"error"`
	// AppID is the user-installed app that posted the message for the member; null for none, or when
	// the hit is from before it was kept.
	AppID *snowflake.ID `json:"appId" tstype:"string | null,required"`
	// Case is the number of the case it opened; null for none.
	Case *int `json:"case" tstype:"number | null,required"`
}

// HitFile is a file on a hit's message.
type HitFile struct {
	ID          snowflake.ID `json:"id"`
	Filename    string       `json:"filename"`
	URL         string       `json:"url"` // on cdn.discordapp.com, signed to expire
	Size        int          `json:"size"`
	ContentType string       `json:"contentType"` // "" when not known
	// ExpiresAt is when the URL's signature runs out, a hint; null without one.
	ExpiresAt *time.Time `json:"expiresAt" tstype:"string | null,required"`
}
