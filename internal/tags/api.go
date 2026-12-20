package tags

import (
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
)

// The Tags section's API (ADR 0016): paths and wire types. tygo turns this file into
// web/src/api/gen/tags.ts (tygo.yaml); it holds only types and constants that go on the wire.

// The section's routes, under /api/m/tags.
const (
	// PathTags lists the tags (GET: Tags, by primary name; filters q, matching a name or alias
	// part, or the body; before, the cursor; limit) and creates one (POST: CreateTag, answered
	// with the new Tag).
	PathTags = "/tags"
	// PathTag is one tag ({id}): GET answers Tag, PATCH (EditTag) changes its body and options
	// and answers Tag, DELETE removes it with its aliases and answers Deleted; 404 not_found
	// without one.
	PathTag = "/tags/{id}"
	// PathAliases adds an alias to the tag (POST: AddAlias), answered with the Tag.
	PathAliases = "/tags/{id}/aliases"
	// PathAlias removes the alias {name} from the tag (DELETE), answered with the Tag.
	PathAlias = "/tags/{id}/aliases/{name}"
	// PathRoles is GET: the roles a tag's allowed roles may name (Roles).
	PathRoles = "/roles"
)

// CodeRefused is the error code the section adds to webapi's: a change the rules refuse (a name
// taken or invalid, a cap reached, the tag gone), 409, its message the refusal.
const CodeRefused = "refused"

// Limits of a tag, shared with the app's forms.
const (
	// MaxName is a name's length in characters (a primary name or an alias).
	MaxName = 32
	// MaxContent is a body's length in UTF-16 code units, Discord's message limit.
	MaxContent = 2000
	// MaxAliases is how many aliases one tag may have.
	MaxAliases = 10
	// MaxTags is how many tags a server may have.
	MaxTags = 1000
	// MaxAllowedRoles is how many allowed roles one tag may have.
	MaxAllowedRoles = 25
)

// Tags is GET /tags: a webapi.Page of TagRow (Items, Next) and the people its rows name.
type Tags struct {
	Items []TagRow `json:"items"`
	Next  string   `json:"next"` // the cursor of the following page (?before=); "" on the last
	// People names each row's owner, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// TagRow is one tag of the list.
type TagRow struct {
	ID      int64    `json:"id"`
	Name    string   `json:"name"`    // the primary name
	Aliases []string `json:"aliases"` // by name
	// Preview is the body's first 200 characters on one line, ending in "…" when cut.
	Preview   string       `json:"preview"`
	OwnerID   snowflake.ID `json:"ownerId"`
	Uses      int64        `json:"uses"`
	UpdatedAt time.Time    `json:"updatedAt"`
	// Review is set on an imported tag whose body uses template syntax the bot doesn't run; it
	// clears when the body is edited.
	Review bool `json:"review"`
	// AllowedRoles are the roles whose members may use the tag, ascending; empty: everyone.
	// Holders of tags.manage may use every tag.
	AllowedRoles []snowflake.ID `json:"allowedRoles"`
	// DeleteCall deletes a prefix call once the tag's reply went out.
	DeleteCall bool `json:"deleteCall"`
}

// Tag is GET /tags/{id}, and the answer to every change but a delete: the tag in full.
type Tag struct {
	ID        int64        `json:"id"`
	Name      string       `json:"name"`
	Aliases   []string     `json:"aliases"`
	Content   string       `json:"content"`
	OwnerID   snowflake.ID `json:"ownerId"`
	Uses      int64        `json:"uses"`
	CreatedAt time.Time    `json:"createdAt"`
	UpdatedAt time.Time    `json:"updatedAt"`
	// UpdatedBy is who last changed the body; null if no one has since it was created.
	UpdatedBy    *snowflake.ID  `json:"updatedBy" tstype:"string | null,required"`
	Review       bool           `json:"review"`
	AllowedRoles []snowflake.ID `json:"allowedRoles"` // as TagRow's
	DeleteCall   bool           `json:"deleteCall"`
	// People names the owner and the last editor, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// CreateTag is POST /tags. AllowedRoles and DeleteCall may be left out: everyone, calls kept.
type CreateTag struct {
	Name         string         `json:"name"`
	Content      string         `json:"content"`
	AllowedRoles []snowflake.ID `json:"allowedRoles,omitempty"`
	DeleteCall   bool           `json:"deleteCall,omitempty"`
}

// EditTag is PATCH /tags/{id}: the body and the options, all three replaced (a field left out
// is empty: no roles, calls kept).
type EditTag struct {
	Content      string         `json:"content"`
	AllowedRoles []snowflake.ID `json:"allowedRoles"`
	DeleteCall   bool           `json:"deleteCall"`
}

// AddAlias is POST /tags/{id}/aliases.
type AddAlias struct {
	Alias string `json:"alias"`
}

// Roles is GET /roles: the server's roles but @everyone, highest first.
type Roles struct {
	Roles []Role `json:"roles"`
}

// Role is one role of Roles.
type Role struct {
	ID       snowflake.ID `json:"id"`
	Name     string       `json:"name"`
	Color    int          `json:"color"`
	Position int          `json:"position"`
}

// Deleted is DELETE /tags/{id}: the tag removed.
type Deleted struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}
