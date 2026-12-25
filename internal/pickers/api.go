package pickers

import "github.com/disgoorg/snowflake/v2"

// The channel and role pickers' answers, shared by the sections whose forms name channels or roles. tygo turns this
// file into web/src/api/gen/pickers.ts (tygo.yaml); it holds only types that go on the wire.

// Channels are the channels a viewer may pick, by position.
type Channels struct {
	Channels []Channel `json:"channels"`
}

// Channel is one channel; categories are listed for the picker's headings.
type Channel struct {
	ID       snowflake.ID `json:"id"`
	Name     string       `json:"name"`
	Type     int          `json:"type"` // Discord's channel type number
	Position int          `json:"position"`
	// ParentID is the channel's category; null for none.
	ParentID *snowflake.ID `json:"parentId" tstype:"string | null,required"`
}

// Roles are the server's roles but @everyone, highest first.
type Roles struct {
	Roles []Role `json:"roles"`
}

// Role is one role.
type Role struct {
	ID       snowflake.ID `json:"id"`
	Name     string       `json:"name"`
	Color    int          `json:"color"` // RGB; 0 is none
	Position int          `json:"position"`
}
