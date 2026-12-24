package settingsapi

import (
	"encoding/json/jsontext"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/webapi"
)

// The settings section's API: paths and wire types. tygo turns this file into
// web/src/api/gen/settingsapi.ts (tygo.yaml); it holds only types and constants that go on the
// wire.

// The section's routes are under /api/m/settings (ADR 0006 §8).

// PathGroups is GET: every group (Index).
const PathGroups = "/groups"

// PathGroup is PATCH: a change to one group (Patch).
const PathGroup = "/groups/{group}"

// PathChannels is GET: the channel picker (Channels).
const PathChannels = "/guild/channels"

// PathRoles is GET: the role picker (Roles).
const PathRoles = "/guild/roles"

// PathDescription is GET: the bot's description in Discord (Description).
const PathDescription = "/bot/description"

// PathHistory is GET: every group's revisions (History).
const PathHistory = "/history"

// PathRevision is GET: one group's document at a revision, for restoring it (Revision).
const PathRevision = "/groups/{group}/revisions/{revision}"

// Index is GET /api/m/settings/groups: every settings group, in registration order.
type Index struct {
	Groups []Group `json:"groups"`
}

// Group is one settings group as the viewer may edit it; also PATCH's answer, and a 409
// conflict's data (the group as it is now).
type Group struct {
	Name   string `json:"name"`   // the group's key ("antispam", "shared")
	Module string `json:"module"` // the owning module's name; "core" for shared
	Title  string `json:"title"`
	// Version is the stored document's version: a PATCH sends it back as baseVersion.
	Version int64 `json:"version"`
	// UpdatedAt is when the version was saved; null for a group never saved (version 0).
	UpdatedAt *time.Time `json:"updatedAt" tstype:"string | null,required"`
	// UpdatedBy is the member who saved the version; "" for the first start or a CLI write
	// that named nobody.
	UpdatedBy string `json:"updatedBy"`
	// Via is how the version was written: "seed" (the first start), "cli", "dashboard" or "upgrade"
	// (a migration); "" when the version has no history row (written before history was kept).
	Via string `json:"via"`
	// Restart: a saved change applies on the next restart: the module has been down since start
	// (the stored group was invalid), or the modules group stores another mode for the group's
	// module than it runs in (for the modules group: for any module; ADR 0020 §5).
	Restart bool `json:"restart"`
	// Problems are the stored document's problems, rendered for the viewer; field "" is about
	// the group as a whole, and a problem inside a records setting is "key.n.field" (n from 1).
	// A group with problems isn't in use.
	Problems []webapi.FieldError `json:"problems"`
	Sections []Section           `json:"sections"`
}

// Section is one heading of a group's form, its fields and scope lists in spec order.
type Section struct {
	Title  string  `json:"title"`
	Fields []Field `json:"fields"`
	// Scopes are the module's scopes edited under the heading (ADR 0032 §5). [] none.
	Scopes []ScopeList `json:"scopes"`
}

// ScopeList is one of the module's scopes on its settings page: who the feature applies to
// differently. Who that is, and whether the viewer may change it, is the Access page's API's
// (accessapi.Scope), which saves it too.
type ScopeList struct {
	Scope string `json:"scope"` // its ID ("antispam.exempt")
	Label string `json:"label"`
	// After is the key of the section's field the list follows; "" for the last one.
	After string `json:"after"`
	// When is the choice of a setting of the group the list counts with; null none.
	When *When `json:"when" tstype:"When | null,required"`
}

// Kind's doc sits inside the parentheses: tygo writes a lone type's doc even where it writes
// the type as the union of its constants below, which then carries the doc.

type (
	// Kind is a field's kind: the input the app shows.
	Kind string
)

// Kind is a field's kind: the input the app shows. Values in the document and in a PATCH are
// JSON, as each kind says.
const (
	// KindBool is a boolean.
	KindBool Kind = "bool"
	// KindInt is a number.
	KindInt Kind = "int"
	// KindDuration is a string in the CLI's syntax ("90s", "1h30m", "1w2d").
	KindDuration Kind = "duration"
	// KindString is a string.
	KindString Kind = "string"
	// KindEnum is one of the choices' values.
	KindEnum Kind = "enum"
	// KindChannel is a channel ID as a decimal string, or null (unset).
	KindChannel Kind = "channel"
	// KindChannels is an array of channel IDs ([] unset).
	KindChannels Kind = "channels"
	// KindRole is a role ID as a decimal string, or null (unset).
	KindRole Kind = "role"
	// KindRoles is an array of role IDs ([] unset).
	KindRoles Kind = "roles"
	// KindRecords is an array of objects, one member per item field ([] none; null is refused).
	KindRecords Kind = "records"
)

// Field is one setting.
type Field struct {
	Key   string `json:"key"`
	Kind  Kind   `json:"kind"`
	Label string `json:"label"`
	Help  string `json:"help"`
	// Value is the setting's value in use: the stored one, or the default when not stored.
	Value jsontext.Value `json:"value"`
	// Default is the default value.
	Default jsontext.Value `json:"default"`
	// Stored: the document holds the key. False means it follows its default, which a reset
	// brings back.
	Stored bool `json:"stored"`
	// IsDefault: the value in use equals the default, stored or not.
	IsDefault bool `json:"isDefault"`
	// Optional: a string may be "" (unset). IDs and lists are always optional.
	Optional bool `json:"optional"`
	// MaxLen bounds a string, in characters; 0 is no bound.
	MaxLen int `json:"maxLen"`
	// Multiline: a string that may run over several lines, edited in a text area and sent
	// trimmed.
	Multiline bool `json:"multiline"`
	// Placeholder is what the empty input shows (a string's: what an empty value stands for);
	// "" none.
	Placeholder string `json:"placeholder"`
	// Search holds other words people use for it, separated by commas, for the dashboard's search; "" none.
	Search  string   `json:"search"`
	Choices []Choice `json:"choices"` // an enum's values, in order
	// ChannelTypes filter a channel picker (Discord's channel type numbers); empty is any.
	ChannelTypes []int `json:"channelTypes"`
	// UnsetOff: unset turns the feature off (a log channel), so the form shows Off.
	UnsetOff bool `json:"unsetOff"`
	// Protected: changing it needs settings.protected besides the group's capability.
	Protected bool `json:"protected"`
	// ReadOnly: this viewer can't change it (no settings.<group>, Protected without
	// settings.protected, or without one of the setting's own capabilities).
	ReadOnly bool `json:"readOnly"`
	// Items are a records field's item fields, in order (an enum, a duration, a string or a
	// channel each); MaxItems the most items its value holds. Empty and 0 for other kinds.
	Items    []Item `json:"items"`
	MaxItems int    `json:"maxItems"`
	// When is the choice of another of the group's settings it counts with; null: it always does.
	When *When `json:"when" tstype:"When | null,required"`
}

// When is the choice a setting, or an item's field, counts with; the form hides it otherwise, unless
// it holds a change or a problem. One whose other setting doesn't count itself doesn't either.
type When struct {
	Key string `json:"key"` // the other setting's, listed before; of an item's field: the same item's
	// Values are the enum's choices; [] for another kind: any value (on, not empty).
	Values []string `json:"values"`
}

// Item is one field of a records field's items.
type Item struct {
	Key     string   `json:"key"`
	Kind    Kind     `json:"kind"` // KindEnum, KindDuration, KindString, KindChannel or KindRoles
	Label   string   `json:"label"`
	Help    string   `json:"help"`
	Choices []Choice `json:"choices"` // an enum's values, in order
	// Optional: a string may be "" (unset). A channel (null) and roles ([]) always are.
	Optional bool `json:"optional"`
	// MaxLen bounds a string, in characters; 0 is no bound.
	MaxLen int `json:"maxLen"`
	// ChannelTypes filter a channel picker (Discord's channel type numbers); empty is any.
	ChannelTypes []int `json:"channelTypes"`
	// NaturalKey: the field identifies its item, so no two items may hold the same value.
	NaturalKey bool `json:"naturalKey"`
	// When is the choice of another field of the same item it counts with; null: it always does.
	When *When `json:"when" tstype:"When | null,required"`
}

// Choice is one value of an enum and its label.
type Choice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Patch is PATCH /api/m/settings/groups/{group}'s body: a change made on the group as it was at
// BaseVersion. Values replace their keys (JSON as Field.Value describes; null clears an ID or a
// list of IDs and is refused for records and every other kind, never a reset); Reset removes
// keys from the document so they follow their defaults. A key may not be in both.
type Patch struct {
	BaseVersion int64                     `json:"baseVersion"`
	Values      map[string]jsontext.Value `json:"values"`
	Reset       []string                  `json:"reset"`
}

// Channels is GET /api/m/settings/guild/channels: the server's channels from the bot's cache
// that the viewer may see (an Admin every one, other staff those they have View Channel on),
// threads aside, for pickers.
type Channels struct {
	Channels []Channel `json:"channels"`
}

// Channel is one channel.
type Channel struct {
	ID       snowflake.ID `json:"id"`
	Name     string       `json:"name"`
	Type     int          `json:"type"` // Discord's channel type number
	Position int          `json:"position"`
	// ParentID is the channel's category; null for none.
	ParentID *snowflake.ID `json:"parentId" tstype:"string | null,required"`
}

// Roles is GET /api/m/settings/guild/roles: the server's roles from the bot's cache, for
// pickers.
type Roles struct {
	Roles []Role `json:"roles"`
}

// Role is one role.
type Role struct {
	ID       snowflake.ID `json:"id"`
	Name     string       `json:"name"`
	Color    int          `json:"color"` // RGB; 0 is none
	Position int          `json:"position"`
	// Managed: owned by an integration (a bot's own role, a booster role); no member can be
	// given it by hand.
	Managed bool `json:"managed"`
}

// Description is GET /api/m/settings/bot/description: the bot's description as Discord has it now,
// for a form where the setting is empty. 503 discord_unavailable when Discord can't be asked.
type Description struct {
	Description string `json:"description"`
}

// History is GET /api/m/settings/history: a page of the groups' revisions, newest first, the
// access group's left out (the Access page lists them). ?group=, ?user=, ?from= and ?to= filter,
// each given once; ?before= and ?limit= page.
type History struct {
	Items []HistoryEntry `json:"items"`
	Next  string         `json:"next"`
	// People name the members of the page's revisions, by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// HistoryEntry is one revision of a group.
type HistoryEntry struct {
	Group    string    `json:"group"` // the group's key, a group the bot no longer has included
	Title    string    `json:"title"` // its title; the key for a group the bot no longer has
	Revision int64     `json:"revision"`
	At       time.Time `json:"at"`
	// By is the member who saved it; "" for the first start or a CLI write that named nobody.
	By  string `json:"by"`
	Via string `json:"via"` // as Group.Via
	// Changes are the settings it changed: those the group has in form order, then the keys it no
	// longer has. [] for the first start and for a revision that changed no value.
	Changes []SettingChange `json:"changes"`
	// Unreadable: what is stored isn't a settings document, so Changes is [] and nothing is known of them.
	Unreadable bool `json:"unreadable"`
}

// SettingChange is one setting's old and new value, rendered for the viewer.
type SettingChange struct {
	Key   string `json:"key"`
	Label string `json:"label"` // the key for a setting the group no longer has
	// Entries: the value is a list, and Before and After hold only the entries that went and came.
	Entries bool         `json:"entries"`
	Before  SettingValue `json:"before"`
	After   SettingValue `json:"after"`
}

// SettingValue is a setting's value in a revision.
type SettingValue struct {
	// Text is the value as text: a list's entries, else one text; [] when it isn't set.
	Text []string `json:"text"`
	// Default: the revision didn't hold the setting, so it followed its default (Text is today's).
	Default bool `json:"default"`
}

// Revision is GET /api/m/settings/groups/{group}/revisions/{revision}: what the form fills in to
// restore the revision; a PATCH saves it like any change.
type Revision struct {
	Revision int64 `json:"revision"`
	// Values are the revision's values by key, as Field.Value describes, whether or not they are
	// still valid. A setting in neither Values nor Lost followed its default.
	Values map[string]jsontext.Value `json:"values"`
	// Lost are what it can't bring back, sorted: the keys of settings the group no longer has, of
	// those an upgrade brought in later and of values of another kind than the setting's now, and "key.part" for a part a list setting's
	// entries no longer have.
	Lost []string `json:"lost"`
}

// Error codes of this section, besides webapi's.
const (
	// CodeUnknownSetting: a patch names a key the group doesn't have (400).
	CodeUnknownSetting = "unknown_setting"
)
