package tags

import (
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/reply"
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
	// PathRoles is GET: the roles a tag's allowed roles may name (pickers.Roles).
	PathRoles = "/roles"
	// PathImport imports a tags file (POST, multipart: ImportFile, ImportFormat, ImportDryRun and
	// ImportReplace parts), answered with ImportReport; under tags.import.
	PathImport = "/tags/import"
	// PathExport is GET: every tag as the import shape's JSON file (tags.json); under tags.manage.
	PathExport = "/tags/export"
)

// The import form's parts (PathImport).
const (
	ImportFile    = "file"    // the file, at most MaxImportFile bytes
	ImportFormat  = "format"  // FormatCarl or FormatKei
	ImportDryRun  = "dryRun"  // "true": write nothing, answer what would happen
	ImportReplace = "replace" // "true": a stored tag whose body, embed or options differ gets the file's
)

// ImportForm is the import's form besides the file.
type ImportForm struct {
	Format  string `json:"format" default:"auto"` // carl, kei, or auto to tell them apart
	DryRun  bool   `json:"dryRun"`                // write nothing, answer what would happen
	Replace bool   `json:"replace"`               // a stored tag whose body, embed or options differ gets the file's
}

// Formats a file to import may have.
const (
	FormatKei  = "kei"  // the import shape (docs/tags.md#import), what an export writes
	FormatCarl = "carl" // Carl-bot's dashboard tags: a full snapshot or its tags endpoint's body
	// FormatAuto, the default, detects the format: a Carl snapshot (endpoints) or tags body
	// (guild_roles) is carl, anything else kei.
	FormatAuto = "auto"
)

// MaxImportFile is the largest file an import reads: 1,000 tags with their embeds are well under
// it.
const MaxImportFile = 32 << 20

// CodeRefused is the error code the import adds to webapi's: a file that can't be imported, 409, its
// message the reason.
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
	// Embed is set when the tag has an embed.
	Embed bool `json:"embed"`
	// AllowedRoles are the roles whose members may use the tag, ascending; empty: everyone.
	// Holders of tags.manage may use every tag.
	AllowedRoles []snowflake.ID `json:"allowedRoles"`
	// DeleteCall deletes a prefix call once the tag's reply went out.
	DeleteCall bool `json:"deleteCall"`
}

// Tag is GET /tags/{id}, and the answer to every change but a delete: the tag in full.
type Tag struct {
	ID      int64    `json:"id"`
	Name    string   `json:"name"`
	Aliases []string `json:"aliases"`
	Content string   `json:"content"`
	// Embed is the tag's embed; null without one.
	Embed     *reply.Embed `json:"embed" tstype:"reply.Embed | null,required"`
	OwnerID   snowflake.ID `json:"ownerId"`
	Uses      int64        `json:"uses"`
	CreatedAt time.Time    `json:"createdAt"`
	UpdatedAt time.Time    `json:"updatedAt"`
	// UpdatedBy is who last changed the body; null if no one has since it was created.
	UpdatedBy *snowflake.ID `json:"updatedBy" tstype:"string | null,required"`
	Review    bool          `json:"review"`
	// ReviewNotes say why the body needs review (an import's reasons); empty without review.
	ReviewNotes  []string       `json:"reviewNotes"`
	AllowedRoles []snowflake.ID `json:"allowedRoles"` // as TagRow's
	DeleteCall   bool           `json:"deleteCall"`
	// People names the owner and the last editor, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// CreateTag is POST /tags. Content may be empty with an Embed; Embed, AllowedRoles and
// DeleteCall may be left out: no embed, everyone, calls kept.
type CreateTag struct {
	Name         string         `json:"name"`
	Content      string         `json:"content"`
	Embed        *reply.Embed   `json:"embed,omitempty"`
	AllowedRoles []snowflake.ID `json:"allowedRoles,omitempty"`
	DeleteCall   bool           `json:"deleteCall,omitempty"`
}

// EditTag is PATCH /tags/{id}: the body, the embed and the options, all replaced (a field left
// out is empty: no embed, no roles, calls kept).
type EditTag struct {
	// BaseUpdatedAt is the UpdatedAt of the Tag the edit started from; a tag changed since is 409
	// conflict.
	BaseUpdatedAt time.Time      `json:"baseUpdatedAt"`
	Content       string         `json:"content"`
	Embed         *reply.Embed   `json:"embed"`
	AllowedRoles  []snowflake.ID `json:"allowedRoles"`
	DeleteCall    bool           `json:"deleteCall"`
}

// AddAlias is POST /tags/{id}/aliases.
type AddAlias struct {
	Alias string `json:"alias"`
}

// Deleted is DELETE /tags/{id}: the tag removed.
type Deleted struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// ImportReport is POST /tags/import: what the import did, or would do (DryRun), tag by tag.
type ImportReport struct {
	DryRun bool         `json:"dryRun"`
	Lines  []ImportLine `json:"lines"`
	// Warnings are the file's entries and settings the import couldn't carry (an entry without a
	// name, a Carl restriction kei-kun has no equivalent for, an owner ID that lost precision).
	Warnings []string `json:"warnings" cli:"left out"`
	// The counts of Lines by action.
	Created   int `json:"created"`
	Replaced  int `json:"replaced"`
	Unchanged int `json:"unchanged"`
	Conflicts int `json:"conflicts" cli:"left out"`
	Skipped   int `json:"skipped" cli:"left out"`
	Aliases   int `json:"aliases"`
	NoAliases int `json:"noAliases" cli:"left out"` // aliases skipped
}

// ImportLine is one tag or alias of an ImportReport.
type ImportLine struct {
	// Action is created, replaced, unchanged, conflict, skipped, alias or "alias skipped".
	Action string `json:"action"`
	Name   string `json:"name"`
	Detail string `json:"detail"` // why, for a conflict or a skip; the tag, for an alias
	// Translated names the Carl idioms turned into kei-kun's own features.
	Translated []string `json:"translated"`
	// Review says why the body needs review; empty when it doesn't.
	Review []string `json:"review"`
}
