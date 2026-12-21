package emoji

import (
	"github.com/disgoorg/snowflake/v2"
)

// The Emoji section's API (ADR 0022 §7): paths and wire types. tygo turns this file into
// web/src/api/gen/emoji.ts (tygo.yaml); it holds only types and constants that go on the wire.

// The section's routes, under /api/m/emoji.
const (
	// PathEmoji is the server's emoji (GET: List) and an add of a resolved candidate (POST,
	// JSON AddEmoji, answered 201 with Added).
	PathEmoji = "/emoji"
	// PathResolve is POST ResolveText: the candidates /emoji add would see (Resolved); nothing is
	// downloaded.
	PathResolve = "/emoji/resolve"
	// PathUpload is POST, multipart: an image file ("file") under a name ("name"), answered 201
	// with Added.
	PathUpload = "/emoji/upload"
)

// The error codes the section adds to webapi's.
const (
	// CodeRefused is an add the rules refuse (a name in use, no free slot, an image Discord
	// refused, the adds rate-limited: RefusedData), 409, its message the refusal.
	CodeRefused = "refused"
	// CodeBusy is every add slot in use, 503: try again in a moment.
	CodeBusy = "busy"
	// CodePaused is GET /emoji with no list read yet while Discord's rate limit on the server's
	// emoji pauses the module, 503, its data RefusedData; apart from the viewer's own
	// rate_limited.
	CodePaused = "paused"
)

// SourceDiscord is AddEmoji's source for a custom emoji (a ResolvedEmoji's Ref).
const SourceDiscord = "discord"

// Limits shared with the app's forms.
const (
	// MinName and MaxName bound an emoji name, of letters, digits and _.
	MinName = 2
	MaxName = 32
	// MaxImage is the largest image Discord takes for an emoji, in bytes.
	MaxImage = 256 << 10
	// MaxUploadBody is the upload route's body limit, in bytes: the image and the form around it.
	MaxUploadBody = 300 << 10
	// MaxText is the longest text /emoji add and ResolveText take, in characters: ten emoji
	// tags of a 32-character name and a 20-digit ID with spaces, with room to spare.
	MaxText = 1000
)

// Emoji is one of the server's emoji.
type Emoji struct {
	ID       snowflake.ID `json:"id"`
	Name     string       `json:"name"`
	Animated bool         `json:"animated"`
	// Available is false for an emoji the server lost with its boosts.
	Available bool `json:"available"`
	// Managed is an integration's emoji (a Twitch subscriber emoji): it takes no slot.
	Managed bool `json:"managed"`
	// CreatorID and CreatorName are who added it, when Discord says.
	CreatorID   snowflake.ID `json:"creatorId,omitzero" tstype:",optional"`
	CreatorName string       `json:"creatorName,omitzero" tstype:",optional"`
}

// SlotCount is one kind's emoji slots: used and the maximum.
type SlotCount struct {
	Used int `json:"used"`
	Max  int `json:"max"`
}

// List is GET /emoji.
type List struct {
	// Emoji are the server's, by name.
	Emoji    []Emoji   `json:"emoji"`
	Static   SlotCount `json:"static"`
	Animated SlotCount `json:"animated"`
	// PausedUntil is the end of the adds' rate-limit backoff, RFC 3339; absent when none runs.
	PausedUntil string `json:"pausedUntil,omitzero" tstype:",optional"`
	// CanAdd is whether the viewer holds emoji.add.
	CanAdd bool `json:"canAdd"`
}

// ResolveText is POST /emoji/resolve's body: emoji or emoji links, as /emoji add takes them.
type ResolveText struct {
	Text string `json:"text"`
}

// ResolvedEmoji is one emoji the text names.
type ResolvedEmoji struct {
	// Ref is what AddEmoji sends back for it.
	Ref      string       `json:"ref"`
	ID       snowflake.ID `json:"id"`
	Animated bool         `json:"animated"`
	// Name is the default name; "" for a link, which needs one.
	Name string `json:"name"`
	// Preview is the emoji's image on Discord's CDN.
	Preview string `json:"preview"`
}

// Resolved is POST /emoji/resolve's answer.
type Resolved struct {
	Candidates []ResolvedEmoji `json:"candidates"`
}

// AddEmoji is POST /emoji's body: a candidate's source and ref, and the name ("" for its
// default).
type AddEmoji struct {
	Source string `json:"source"`
	Ref    string `json:"ref"`
	Name   string `json:"name"`
}

// Added is an add's answer: the new emoji.
type Added struct {
	Emoji Emoji `json:"emoji"`
}

// RefusedData is a refused add's data: the end of the rate-limit backoff, RFC 3339, when that
// is the refusal.
type RefusedData struct {
	PausedUntil string `json:"pausedUntil,omitzero" tstype:",optional"`
}
