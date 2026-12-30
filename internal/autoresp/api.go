package autoresp

import (
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
)

// The Auto responses section's API (ADR 0023): paths and wire types. tygo turns this file into
// web/src/api/gen/autoresp.ts (tygo.yaml); it holds only types and constants that go on the wire.

// The section's routes, under /api/m/autoresp.
const (
	// PathRules lists the rules (GET: Rules, in match order; filters q, matching a part of the
	// name, the pattern or the response; before, the cursor; limit) and creates one (POST:
	// RuleInput, answered with the new Rule).
	PathRules = "/rules"
	// PathRule is one rule ({id}): GET answers Rule, PATCH (EditRule) replaces its fields and
	// answers Rule, DELETE removes it and answers Deleted; 404 not_found without one. A PATCH is
	// 409 conflict when the rule changed since baseUpdatedAt.
	PathRule = "/rules/{id}"
	// PathEnabled switches the rule on or off (PATCH: SetEnabled), answered with the Rule; 404 and
	// 409 as PathRule's PATCH.
	PathEnabled = "/rules/{id}/enabled"
	// PathTest checks a sample message against an unsaved rule (POST: Test, answered with Tested);
	// it changes nothing.
	PathTest = "/test"
	// PathTestImage checks an image or a log against an unsaved rule (POST, multipart: ImageTestRule and
	// ImageTestFile parts), answered with Tested; it keeps nothing. 409 refused for a file that can't be
	// read, and for an image while the reader is busy or not running.
	PathTestImage = "/test-image"
	// PathImageReader is GET: whether images are read (ImageReader).
	PathImageReader = "/image-reader"
	// PathChannels is GET: the channels a rule may name that the viewer may see (pickers.Channels).
	PathChannels = "/channels"
	// PathRoles is GET: the roles a rule may be kept from (pickers.Roles).
	PathRoles = "/roles"
	// PathTags is GET: the tags the viewer may have a rule answer with (Tags).
	PathTags = "/tags"
	// PathImport imports Carl-bot's triggers (POST, multipart: ImportFile, ImportDryRun and
	// ImportReplace parts), answered with ImportReport; under autoresp.import.
	PathImport = "/import"
)

// The import form's parts (PathImport).
const (
	ImportFile    = "file"    // the file, at most MaxImportFile bytes
	ImportDryRun  = "dryRun"  // "true": write nothing, answer what would happen
	ImportReplace = "replace" // "true": a stored rule that differs gets the file's fields
)

// ImportForm is the import's form besides the file.
type ImportForm struct {
	DryRun  bool `json:"dryRun"`  // write nothing, answer what would happen
	Replace bool `json:"replace"` // a stored rule that differs gets the file's fields
}

// The file test's parts (PathTestImage).
const (
	ImageTestRule = "rule" // a Test as JSON, its message not read
	ImageTestFile = "file" // at most 8 MiB: a PNG, JPEG or WebP, or a text file, of which the start is read
)

// MaxImportFile is the largest file an import reads: a dashboard snapshot of a large server is well
// under it.
const MaxImportFile = 32 << 20

// CodeRefused is the error code the import and the file test add to webapi's: a file that can't be
// read, 409, its message the reason.
const CodeRefused = "refused"

// Limits of a rule, shared with the app's forms.
const (
	// MaxRules is how many rules a server may have.
	MaxRules = 200
	// MaxName is a name's length in characters.
	MaxName = 64
	// MaxPattern is a pattern's length in characters.
	MaxPattern = 500
	// MaxResponse is a response's length in UTF-16 code units, Discord's message limit.
	MaxResponse = 2000
	// MaxChannels is how many channels each of a rule's lists may have.
	MaxChannels = 25
	// MaxRoles is how many roles a rule may be kept from.
	MaxRoles = 25
	// MaxSample is a test message's length in characters, Discord's longest message.
	MaxSample = 4000
)

// Match is how a rule's pattern is compared with a message.
type Match string

// The match types, in the order rules are tried.
const (
	// MatchExact is the whole message, surrounding white space aside.
	MatchExact Match = "exact"
	// MatchStartsWith is the message's start.
	MatchStartsWith Match = "starts_with"
	// MatchWord is anywhere, with no letter, digit or _ next to it.
	MatchWord Match = "word"
	// MatchContains is anywhere.
	MatchContains Match = "contains"
	// MatchRegex is an RE2 pattern, matched anywhere.
	MatchRegex Match = "regex"
)

// Rules is GET /rules: a webapi.Page of RuleRow.
type Rules struct {
	Items []RuleRow `json:"items"`
	Next  string    `json:"next"` // the cursor of the following page (?before=); "" on the last
}

// RuleRow is one rule of the list.
type RuleRow struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	MatchType Match  `json:"matchType"`
	Pattern   string `json:"pattern"`
	// Preview is the response's first 200 characters on one line, ending in "…" when cut.
	Preview string `json:"preview"`
	// Tag is the tag it answers with in place of a response; null without one.
	Tag         *TagRef        `json:"tag" tstype:"TagRef | null,required"`
	NotForRoles []snowflake.ID `json:"notForRoles"` // as Rule's
	ReadImages  bool           `json:"readImages"`
	ReadLogs    bool           `json:"readLogs"`
	Uses        int64          `json:"uses"`
	Enabled     bool           `json:"enabled"`
	UpdatedAt   time.Time      `json:"updatedAt"` // as Rule's
}

// RuleInput is a rule's fields as the form sends them: POST /rules.
type RuleInput struct {
	Name       string `json:"name"`
	MatchType  Match  `json:"matchType" default:"contains"`
	Pattern    string `json:"pattern"`
	IgnoreCase bool   `json:"ignoreCase" default:"true"`
	Response   string `json:"response"` // "" with TagID
	// TagID is the tag it answers with in place of Response; null for none. Exactly one is set.
	TagID  *int64         `json:"tagId" tstype:"number | null,required"`
	OnlyIn []snowflake.ID `json:"onlyIn"` // empty: every channel
	NotIn  []snowflake.ID `json:"notIn"`  // wins over OnlyIn
	// NotForRoles are the roles whose holders the rule passes over; a later one may answer them.
	NotForRoles []snowflake.ID `json:"notForRoles"`
	// Reply answers as a reply to the message.
	Reply bool `json:"reply" default:"true"`
	// DeleteMessage deletes the matched message once the response was sent.
	DeleteMessage bool `json:"deleteMessage"`
	// Cooldown is the rule's quiet time per channel, "0s" to "1d", as the settings write durations.
	Cooldown string `json:"cooldown" default:"10s"`
	Enabled  bool   `json:"enabled" default:"true"`
	// ReadImages has the rule look for its pattern in the text of images too, ReadLogs in the start of log
	// files, both where it answers. Not for exact and starts_with.
	ReadImages bool `json:"readImages"`
	ReadLogs   bool `json:"readLogs"`
	// ShowExtension ends the answer with a line about the one extension the message names.
	ShowExtension bool `json:"showExtension"`
}

// Rule is GET /rules/{id}, and the answer to every change but a delete: the rule in full.
type Rule struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	MatchType  Match  `json:"matchType"`
	Pattern    string `json:"pattern"`
	IgnoreCase bool   `json:"ignoreCase"`
	Response   string `json:"response"`
	TagID      *int64 `json:"tagId" tstype:"number | null,required"` // as RuleInput's
	// Tag shows the tag TagID names; null without one.
	Tag    *TagRef        `json:"tag" tstype:"TagRef | null,required"`
	OnlyIn []snowflake.ID `json:"onlyIn"`
	NotIn  []snowflake.ID `json:"notIn"`
	// NotForRoles is ascending; a role deleted in Discord stays in it.
	NotForRoles   []snowflake.ID `json:"notForRoles"`
	Reply         bool           `json:"reply"`
	DeleteMessage bool           `json:"deleteMessage"`
	Cooldown      string         `json:"cooldown"`
	Enabled       bool           `json:"enabled"`
	ReadImages    bool           `json:"readImages"`
	ReadLogs      bool           `json:"readLogs"`
	ShowExtension bool           `json:"showExtension"`
	Uses          int64          `json:"uses"`
	CreatedAt     time.Time      `json:"createdAt"`
	// UpdatedAt is the rule's version: a change sends it back as baseUpdatedAt, as it came.
	UpdatedAt time.Time `json:"updatedAt"`
	// CreatedBy and UpdatedBy are who made the rule and who last changed it; null for no one.
	CreatedBy *snowflake.ID `json:"createdBy" tstype:"string | null,required"`
	UpdatedBy *snowflake.ID `json:"updatedBy" tstype:"string | null,required"`
	// People names them, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// EditRule is PATCH /rules/{id}: every field, replaced, and the UpdatedAt the editor started from.
type EditRule struct {
	Rule          RuleInput `json:"rule"`
	BaseUpdatedAt time.Time `json:"baseUpdatedAt"`
}

// SetEnabled is PATCH /rules/{id}/enabled.
type SetEnabled struct {
	Enabled       bool      `json:"enabled"`
	BaseUpdatedAt time.Time `json:"baseUpdatedAt"`
}

// Deleted is DELETE /rules/{id}: the rule removed.
type Deleted struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Test is POST /test: the parts of an unsaved rule that decide a match and its response, and the
// sample message.
type Test struct {
	MatchType     Match  `json:"matchType" default:"contains"`
	Pattern       string `json:"pattern"`
	IgnoreCase    bool   `json:"ignoreCase" default:"true"`
	Response      string `json:"response"`
	TagID         *int64 `json:"tagId" tstype:"number | null,required"` // as RuleInput's
	ShowExtension bool   `json:"showExtension"`
	Message       string `json:"message"`
}

// Tested is a test's result.
type Tested struct {
	Matches bool `json:"matches"`
	// Captures are what the regex captured that a response can use, {0} first; empty for the other
	// types and without a match.
	Captures []Capture `json:"captures"`
	// Response is the response filled in, the viewer as the member and "#channel" as the channel;
	// "" without a match, or when it would send nothing.
	Response string `json:"response"`
	// Embed is the tag's embed, filled in the same way; null without one.
	Embed *discord.Embed `json:"embed" tstype:"reply.Embed | null,required"`
	// Extension is the line about the extension under it, as markdown; "" for none.
	Extension string `json:"extension"`
	// Update is the status update about the extension below that, as markdown; "" for none.
	Update string `json:"update"`
	// Lines are what was read in the file, matched or not; empty for a message.
	Lines []ReadLine `json:"lines"`
}

// ReadLine is a line of text read in a file.
type ReadLine struct {
	Text string `json:"text"`
	// Confidence is how sure the image reader is of it, 0 to 1; null in a log.
	Confidence *float64 `json:"confidence" tstype:"number | null,required"`
}

// ReaderState is whether images are read.
type ReaderState string

// The image reader's states.
const (
	ReaderStateRunning    ReaderState = "running"
	ReaderStateNotRunning ReaderState = "not_running" // its container is off or doesn't answer
	ReaderStateNoAVX2     ReaderState = "no_avx2"     // it can't run on the host's CPU
)

// ImageReader is GET /image-reader.
type ImageReader struct {
	State ReaderState `json:"state"`
}

// Capture is one group of a match.
type Capture struct {
	// Keys are the placeholders it fills, without braces: its number, its name.
	Keys  []string `json:"keys"`
	Value string   `json:"value"`
	// Took is false for a group that took no part in the match: its placeholder is empty.
	Took bool `json:"took"`
}

// TagState is whether a tag can answer.
type TagState string

// The tag states.
const (
	TagStateReady   TagState = "ready"
	TagStateLoading TagState = "loading" // the tags aren't read yet
	TagStateOff     TagState = "off"     // no tags module runs
	TagStateMissing TagState = "missing" // deleted
)

// TagRef is the tag a rule answers with.
type TagRef struct {
	ID    int64    `json:"id"`
	Name  string   `json:"name"` // "" unless ready
	State TagState `json:"state"`
}

// Tags is GET /tags: the tags the viewer may use, by name.
type Tags struct {
	State TagState `json:"state"` // never missing
	Tags  []Tag    `json:"tags"`
}

// Tag is one tag of Tags.
type Tag struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Action is what an import did with a trigger.
type Action string

// The import's actions.
const (
	ActionCreated   Action = "created"
	ActionReplaced  Action = "replaced"
	ActionUnchanged Action = "unchanged"
	ActionConflict  Action = "conflict" // the rule of that name differs, and Replace is off
	ActionSkipped   Action = "skipped"  // it can't work as a rule, or a limit is reached
)

// ImportReport is POST /import: what the import did, or would do (DryRun), a line per trigger.
type ImportReport struct {
	DryRun bool         `json:"dryRun"`
	Lines  []ImportLine `json:"lines"`
	// Warnings are the file's entries without a trigger text, left out.
	Warnings []string `json:"warnings" cli:"left out"`
	// The counts of Lines by action.
	Created   int `json:"created"`
	Replaced  int `json:"replaced"`
	Unchanged int `json:"unchanged"`
	Conflicts int `json:"conflicts" cli:"left out"`
	Skipped   int `json:"skipped" cli:"left out"`
	// Off is how many of the created and replaced rules came switched off.
	Off int `json:"off" cli:"left out"`
}

// ImportLine is one trigger of an ImportReport.
type ImportLine struct {
	Action Action `json:"action"`
	Name   string `json:"name"`   // the rule's
	Detail string `json:"detail"` // why, for a conflict or a skip
	// Translated names what became a rule's option, or was dropped without widening the rule.
	Translated []string `json:"translated"`
	// Off are the reasons the file's rule is switched off: it would answer more members or
	// channels than the trigger did. Empty for one that is on.
	Off []string `json:"off"`
}
