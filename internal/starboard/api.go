package starboard

// The Starboard section's API (ADR 0042): paths and wire types. tygo turns this file into
// web/src/api/gen/starboard.ts (tygo.yaml); it holds only types and constants that go on the wire.

// The section's routes, under /api/m/starboard.
const (
	// PathLeftOut is GET with ?channel=, a channel that is or may become the starboard: the channels
	// (pickers.Channels) whose messages aren't shown on it, because somebody who sees it can't read them,
	// because they are age-restricted and it isn't, or because the bot can't read them. Only those the
	// viewer may see; none for a starboard they can't see.
	PathLeftOut = "/left-out"
)
