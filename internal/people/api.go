package people

import "github.com/disgoorg/snowflake/v2"

// The people package's wire type. tygo turns this file into web/src/api/gen/people.ts
// (tygo.yaml); it holds only types and constants that go on the wire.

// Person is how the dashboard names a user (ADR 0013 §3).
type Person struct {
	ID snowflake.ID `json:"id"`
	// Name is the nickname, else the global name, else the username; "" if unknown, and the app
	// shows the ID.
	Name string `json:"name"`
	// Avatar is the path on Discord's CDN without the extension ("avatars/<user>/<hash>", or
	// "guilds/<guild>/users/<user>/avatars/<hash>" for a server avatar); "" for the default.
	Avatar string `json:"avatar"`
	Left   bool   `json:"left"` // not in the member cache
}
