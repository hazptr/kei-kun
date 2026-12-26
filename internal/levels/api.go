package levels

import (
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
)

// The Levels section's API (ADR 0015 §11): paths and wire types. tygo turns this file into
// web/src/api/gen/levels.ts (tygo.yaml); it holds only types and constants that go on the wire.

// The section's routes, under /api/m/levels.
const (
	// PathRewards lists the role rewards (GET: Rewards) and adds one (POST: AddReward, answered
	// with Rewards); a refused reward is 422 validation with a field problem (level, role, or ""
	// for the cap).
	PathRewards = "/rewards"
	// PathReward removes the reward of role {role} (DELETE), answered with Rewards; 404 not_found
	// when the role has none. Members keep the role.
	PathReward = "/rewards/{role}"
	// PathResync queues a full role sync for every member in the server whose XP reaches the
	// lowest reward (POST: ResyncRequest, answered with
	// Resynced); with a member, that member alone whatever their XP.
	// GET counts them through the same code (ResyncPreview), for the confirmation; ?member=<id>
	// counts the one member.
	PathResync = "/resync"
	// PathLeaderboard is the members in the server with XP, most first (GET: Leaderboard); ?q= those
	// whose name contains it or whose ID it is, each still at their place among all.
	PathLeaderboard = "/leaderboard"
	// PathMember is a member's XP, level and rank for the member page, and the last changes staff or an
	// import made (GET: MemberLevels); 404 not_found for what isn't an ID.
	PathMember = "/members/{user}"
	// PathMemberXP changes the XP of member {user} as /xp does (POST: XPChange, answered with
	// XPChanged): 404 not_found for an ID no account has, 409 conflict when someone changed it since
	// XPChange.Base, 422 validation naming amount, reason or neither ("": a bot), 503
	// discord_unavailable while Discord doesn't say who it is, and 503 xp_unsaved, nothing changed.
	PathMemberXP = "/members/{user}/xp"
)

// CodeXPUnsaved is 503 of PathMemberXP: the XP earned lately couldn't be saved first, so nothing
// changed.
const CodeXPUnsaved = "xp_unsaved"

// Limits of an XP change, shared with the dialog.
const (
	// MaxXPAmount is the most XP a change takes, the most a member may have (MaxXP, a test pins them
	// equal). The least is 0 to set, 1 to add or remove.
	MaxXPAmount = 1_000_000_000
	// MaxXPReason is the most characters of a change's reason.
	MaxXPReason = 512
	// MaxXPOnce is the longest XPChange.Once.
	MaxXPOnce = 64
)

// Leaderboard is GET /leaderboard: a webapi.Page of BoardRow (Items, Next) and the people in it.
type Leaderboard struct {
	Items []BoardRow `json:"items"`
	Next  string     `json:"next"` // the cursor of the following page (?before=); "" on the last
	// People names each row's member, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// BoardRow is a member's place, by saved XP.
type BoardRow struct {
	Rank  int64        `json:"rank"` // equal XP, equal rank (1, 2, 2, 4)
	User  snowflake.ID `json:"user"`
	Level int          `json:"level"`
	XP    int64        `json:"xp"`
	// Messages is as in MemberLevels, saved ones only.
	Messages *int64 `json:"messages" tstype:"number | null,required"`
}

// MemberLevels is GET /members/{user}: zeros for someone without XP.
type MemberLevels struct {
	// XP is all the member earned, the last seconds' included; Level what it reaches, Into the XP past
	// that level and Need what the next one takes.
	XP    int64 `json:"xp"`
	Week  int64 `json:"week"` // earned this week, as XP
	Level int   `json:"level"`
	Into  int64 `json:"into"`
	Need  int64 `json:"need"`
	// Rank is the place among the members in the server, by saved XP; 0 for none.
	Rank int64 `json:"rank"`
	// Messages counted; null when an import set the XP, as the count began only then.
	Messages *int64 `json:"messages" tstype:"number | null,required"`
	// Changes are the newest changes of their XP, newest first; absent without levels.xp.
	Changes []XPChangeRow `json:"changes,omitzero" tstype:",optional"`
	// People names who made them.
	People map[snowflake.ID]people.Person `json:"people"`
}

// MemberChanges is how many changes MemberLevels lists.
const MemberChanges = 10

// XPVia is how a change was made.
type XPVia string

// How a change is made.
const (
	XPViaCommand   XPVia = "command"
	XPViaCLI       XPVia = "cli"
	XPViaDashboard XPVia = "dashboard"
	XPViaImport    XPVia = "import"
)

// XPChangeRow is one change of a member's XP by staff or an import.
type XPChangeRow struct {
	ID int64 `json:"id"`
	// Actor is who made it; null for an import run without a name.
	Actor  *snowflake.ID `json:"actor" tstype:"string | null,required"`
	Via    XPVia         `json:"via"`
	OldXP  int64         `json:"oldXp"`
	NewXP  int64         `json:"newXp"`
	Reason string        `json:"reason"` // "" for none
	At     time.Time     `json:"at"`
}

// XPOp is what a change does with its amount.
type XPOp string

// The XP changes.
const (
	XPSet    XPOp = "set"
	XPAdd    XPOp = "add"
	XPRemove XPOp = "remove"
)

// XPChange is POST /members/{user}/xp.
type XPChange struct {
	Op     XPOp   `json:"op"`
	Amount int64  `json:"amount"`
	Reason string `json:"reason"`
	// Once is a random ID of the dialog's, the same at each press: a change sent again after its
	// answer was lost is answered as it was made, and made once.
	Once string `json:"once" default:"random"`
	// Base is the ID of the member's newest change on the page (MemberLevels.Changes), 0 for none: 409 conflict when there is
	// a newer one. Of a set alone; adding and removing go by whatever XP there is.
	Base int64 `json:"base,omitempty"`
}

// XPChanged is what a change did.
type XPChanged struct {
	OldXP    int64 `json:"oldXp"`
	NewXP    int64 `json:"newXp"`
	OldLevel int   `json:"oldLevel"`
	NewLevel int   `json:"newLevel"`
}

// Limits of the rewards, shared with the app's form.
const (
	// MaxRewards is how many rewards a server may have.
	MaxRewards = 100
	// MaxRewardLevel is the highest level a reward may have: the curve's last (MaxLevel, a test
	// pins them equal).
	MaxRewardLevel = 838
)

// RewardState is whether the bot can give a reward's role, from the bot's caches.
type RewardState string

// The reward states.
const (
	// StateOK: the bot can give and take the role.
	StateOK RewardState = "ok"
	// StateAboveBot: the role is at or above the bot's highest role (or is @everyone); skipped
	// at sync.
	StateAboveBot RewardState = "above_bot"
	// StateManaged: an integration's role, which no one can give; skipped at sync.
	StateManaged RewardState = "managed"
	// StateDeleted: the role is gone from the server; skipped at sync until the reward is removed.
	StateDeleted RewardState = "deleted"
)

// Refusal is why the viewer can't add a role as a reward; RefusalNone when they can.
type Refusal string

// The refusals, each matching a field problem of POST /rewards.
const (
	RefusalNone Refusal = ""
	// RefusalManaged: an integration's role.
	RefusalManaged Refusal = "managed"
	// RefusalAboveBot: at or above the bot's highest role.
	RefusalAboveBot Refusal = "above_bot"
	// RefusalAboveYou: at or above the viewer's highest role (the server's owner has none).
	RefusalAboveYou Refusal = "above_you"
	// RefusalRewarded: already a reward, at RewardRole.Level.
	RefusalRewarded Refusal = "rewarded"
)

// Rewards is GET /rewards and the answer to every change: the rewards, the roles a reward may
// name, and the reward mode in force.
type Rewards struct {
	// Rewards are by level, then role ID.
	Rewards []Reward `json:"rewards"`
	// Roles are the server's roles from the bot's cache, highest first, @everyone left out,
	// each with whether the viewer may add it.
	Roles []RewardRole `json:"roles"`
	// Mode is the setting reward_mode: "stack" (every reward reached) or "replace" (the
	// highest reached only).
	Mode string `json:"mode"`
	// Syncs is whether role syncs make their changes: SyncsOn, SyncsOff (dropped: the setting
	// reward_roles is off), SyncsShadow (computed and logged: the module in Shadow) or
	// SyncsFeatureOff (none made: the module Off).
	Syncs SyncsState `json:"syncs"`
	// Outbox is the role syncs waiting.
	Outbox Outbox `json:"outbox"`
}

// SyncsState is whether role syncs make their changes, from the module's mode and the setting
// reward_roles.
type SyncsState string

// The sync states.
const (
	SyncsOn     SyncsState = "on"
	SyncsOff    SyncsState = "off"
	SyncsShadow SyncsState = "shadow"
	// SyncsFeatureOff: the module is Off. Syncs wait, and none can be asked for.
	SyncsFeatureOff SyncsState = "feature_off"
)

// Outbox is the role syncs waiting in level_role_syncs, one per member at most.
type Outbox struct {
	// Due are waiting for their turn (rolesync hands 100 at a time to the role queue).
	Due int64 `json:"due"`
	// Retrying failed for a transient reason and wait for their back-off.
	Retrying int64 `json:"retrying"`
}

// ResyncRequest is POST /resync's body: empty for the whole server, or the member page's member.
type ResyncRequest struct {
	Member snowflake.ID `json:"member,omitempty"`
}

// ResyncPreview is GET /resync: how many members a resync would queue now, and what becomes of
// their syncs.
type ResyncPreview struct {
	Members int64      `json:"members"`
	Syncs   SyncsState `json:"syncs"`
}

// Resynced is POST /resync's answer: the members queued and the outbox after.
type Resynced struct {
	Queued int64  `json:"queued"`
	Outbox Outbox `json:"outbox"`
}

// Reward is one role reward.
type Reward struct {
	Role  snowflake.ID `json:"role"`
	Level int          `json:"level"`
	// Name and Color are the role's from the cache; "" and 0 when it is deleted.
	Name  string      `json:"name"`
	Color int         `json:"color"` // RGB; 0 is none
	State RewardState `json:"state"`
}

// RewardRole is one role of the server, as the form offers it.
type RewardRole struct {
	ID    snowflake.ID `json:"id"`
	Name  string       `json:"name"`
	Color int          `json:"color"` // RGB; 0 is none
	// Refusal is why the viewer can't add it; "" when they can.
	Refusal Refusal `json:"refusal"`
	// Level is the level it is the reward of; 0 when it is none's.
	Level int `json:"level"`
}

// AddReward is POST /rewards: role is given at level (1 to MaxRewardLevel).
type AddReward struct {
	Level int          `json:"level"`
	Role  snowflake.ID `json:"role"`
}

// The level cards' routes (ADR 0015 §17), under levels.cards.
const (
	// PathCards is how the cards look (GET: Cards; POST: SaveCards, answered with Cards); a refused
	// field (accent, background) is 422 validation, a look saved by someone else since BaseVersion
	// 409 conflict with Cards as they are now as its data.
	PathCards = "/cards"
	// PathCardImage uploads the custom background (POST, multipart/form-data with one "file": a
	// PNG or JPEG of at most MaxCardImage bytes), in place of an earlier one, and removes it
	// (DELETE; 404 not_found without one), cards using it going to the default background. Both are
	// answered with Cards. A refused image is 422 validation for file; one uploaded while another
	// is read 409 upload_running.
	PathCardImage = "/cards/image"
	// PathCardPreview is a card drawn as the bot would (GET: image/png), with ?card= CardRank or
	// CardBoard, ?accent= and ?background= as in SaveCards. ?rev= is not read: it tells the
	// browser a new image from an old one.
	PathCardPreview = "/cards/preview"
)

// MaxCardImage is the largest background uploaded, in bytes.
const MaxCardImage = 4 << 20

// CodeUploadRunning is another background being uploaded: 409.
const CodeUploadRunning = "upload_running"

// The cards previewed.
const (
	CardRank  = "rank"
	CardBoard = "leaderboard"
)

// CardBackground names a background of the cards.
type CardBackground string

// The backgrounds: the built-in ones, in shades of the accent, and the uploaded image.
const (
	CardPlain  CardBackground = "plain"
	CardGlow   CardBackground = "glow"
	CardAurora CardBackground = "aurora"
	CardWaves  CardBackground = "waves"
	CardRings  CardBackground = "rings"
	CardCustom CardBackground = "custom"
)

// Cards is how the rank and leaderboard cards look.
type Cards struct {
	Accent     string         `json:"accent"` // #rrggbb
	Background CardBackground `json:"background"`
	// Version counts the saves of Accent and Background, 0 for the defaults.
	Version int64 `json:"version"`
	// HasImage is whether a background was uploaded; ImageRev changes with it.
	HasImage bool  `json:"hasImage"`
	ImageRev int64 `json:"imageRev"`
}

// SaveCards is POST /cards. Background custom needs an uploaded image.
type SaveCards struct {
	// BaseVersion is the Cards.Version the look was edited on.
	BaseVersion int64          `json:"baseVersion"`
	Accent      string         `json:"accent"` // #rrggbb
	Background  CardBackground `json:"background"`
}

// The Amari import's routes (ADR 0015 §12), under levels.import.
// Both take a multipart/form-data body: "file", Amari's leaderboard export (at most
// MaxImportFile bytes), and optionally "map" (MapLevels, the default, or MapRaw), "replace" and
// "allowIncomplete" ("true" or absent). Both answer an ImportReport; a run another import holds
// the lock against is 409 import_running, a file that isn't an export 400 bad_request.
const (
	// PathImportDryRun reports what an import would do and writes nothing (POST; a query, not
	// audited).
	PathImportDryRun = "/import/dry-run"
	// PathImport imports the file (POST; audited), unless the report has refusals, in which case
	// it writes nothing and answers the report with Written false.
	// GET (not audited) answers an ImportState.
	PathImport = "/import"
)

// ImportForm is the import's form, and its dry run's, besides the file.
type ImportForm struct {
	Map             string `json:"map" default:"levels"` // levels keeps each member's Amari level, raw their XP
	Replace         bool   `json:"replace"`              // import although an earlier import wrote XP
	AllowIncomplete bool   `json:"allowIncomplete"`      // import an export that missed pages
}

// ImportState is GET /import: the import that runs and the last one that wrote.
type ImportState struct {
	// Running is the dashboard's import being written now; null: none.
	Running *ImportRun `json:"running" tstype:"ImportRun | null,required"`
	// Last is the last written import; null: none yet.
	Last *LastImport `json:"last" tstype:"LastImport | null,required"`
	// Syncs is what a role sync would do now.
	Syncs SyncsState `json:"syncs"`
}

// ImportRun is an import being written.
type ImportRun struct {
	Members int `json:"members"` // the file's
}

// LastImport is a written import and what followed it.
type LastImport struct {
	At     time.Time `json:"at"`
	Insert int       `json:"insert"`
	Change int       `json:"change"`
	Marked bool      `json:"marked"` // the members who left are marked: a role sync leaves them out
	Synced bool      `json:"synced"` // a role sync of every member was queued since
}

// The ways an import maps Amari's XP onto ours (ADR 0015, option E).
const (
	// MapLevels keeps each member's Amari level and their progress through it (E2, the default).
	MapLevels = "levels"
	// MapRaw takes Amari's XP as it is, levels recomputed on our curve (E1).
	MapRaw = "raw"
)

// MaxImportFile is the largest export the import reads, in bytes: 20 MiB, about 100,000 members.
const MaxImportFile = 20 << 20

// CodeImportRunning is another import holding the lock: 409.
const CodeImportRunning = "import_running"

// ImportProblem is a reason an import isn't written.
type ImportProblem string

// The import's problems.
const (
	// ProblemGuild: the file is another server's.
	ProblemGuild ImportProblem = "guild"
	// ProblemIncomplete: the export says it missed pages or read rows out of order. A warning
	// with allowIncomplete.
	ProblemIncomplete ImportProblem = "incomplete"
	// ProblemCurve: a row's level isn't Amari's curve's at its XP (Mismatches).
	ProblemCurve ImportProblem = "curve"
	// ProblemImported: an earlier import wrote rows (Imported), and replace wasn't given.
	ProblemImported ImportProblem = "imported"
)

// ImportReport is what an import did, or a dry run would do.
type ImportReport struct {
	DryRun bool `json:"dryRun"`
	// Written is whether the rows were written: never for a dry run or a refused run.
	Written bool `json:"written"`
	// Map is MapLevels or MapRaw.
	Map  string     `json:"map"`
	File ImportFile `json:"file"`
	// Refusals keep the file from being written; Warnings are refusals allowIncomplete
	// overrode.
	Refusals []ImportProblem `json:"refusals" cli:"nothing done"`
	Warnings []ImportProblem `json:"warnings"`
	// Rows are the file's members: Insert get a row, Change have theirs changed, Unchanged hold
	// the XP the mapping gives already (or none, at 0 XP).
	Rows      int `json:"rows"`
	Insert    int `json:"insert"`
	Change    int `json:"change"`
	Unchanged int `json:"unchanged"`
	// Imported is how many XP changes earlier imports wrote.
	Imported int64 `json:"imported"`
	// Mismatches are the first rows whose level isn't Amari's curve's at their XP; MismatchCount
	// counts them all.
	Mismatches    []Mismatch `json:"mismatches"`
	MismatchCount int        `json:"mismatchCount"`
	// Levels count the file's members per level: Amari's, ours after the mapping, and ours now.
	Levels []LevelCount `json:"levels"`
	// Top are the members with the most Amari XP, most first.
	Top []TopRow `json:"top"`
	// Rewards are Amari's rewards beside the configured ones (RewardMatch).
	Rewards []RewardMatch `json:"rewards"`
}

// ImportFile is what the file says about itself, and the bound server it is checked against.
type ImportFile struct {
	Guild   snowflake.ID `json:"guild"`
	Name    string       `json:"name"`
	TakenAt string       `json:"takenAt"`
	Bound   snowflake.ID `json:"bound"`
	Pages   ImportPages  `json:"pages"`
}

// ImportPages is the export's record of reading Amari's leaderboard: the members Amari counted,
// the pages read of those available, the pages that failed and the rows out of order; Members
// the rows the file holds, Recorded whether it has the record (a file without counts as
// incomplete).
type ImportPages struct {
	Recorded        bool `json:"recorded"`
	Members         int  `json:"members"`
	Total           int  `json:"total"`
	Read            int  `json:"read"`
	Available       int  `json:"available"`
	Failed          int  `json:"failed"`
	OrderViolations int  `json:"orderViolations"`
}

// Mismatch is a row whose level isn't Amari's curve's (Curve) at its XP.
type Mismatch struct {
	User  snowflake.ID `json:"user"`
	Name  string       `json:"name"`
	Exp   int64        `json:"exp"`
	Level int          `json:"level"`
	Curve int          `json:"curve"`
}

// LevelCount is how many of the file's members are at Level: by Amari, by us after the mapping,
// and by us now.
type LevelCount struct {
	Level   int `json:"level"`
	Amari   int `json:"amari"`
	Mapped  int `json:"mapped"`
	Current int `json:"current"`
}

// TopRow is one member of the top: Amari's XP and level, our XP before and after, and our level
// after.
type TopRow struct {
	User       snowflake.ID `json:"user"`
	Name       string       `json:"name"`
	Exp        int64        `json:"exp"`
	AmariLevel int          `json:"amariLevel"`
	OldXP      int64        `json:"oldXp"`
	NewXP      int64        `json:"newXp"`
	Level      int          `json:"level"`
}

// RewardMatch is a reward role: its level at Amari and here (0: none). Name and Color are the
// live role's, else the file's ("" and 0 when neither knows it).
type RewardMatch struct {
	Role  snowflake.ID `json:"role"`
	Name  string       `json:"name"`
	Color int          `json:"color"`
	Amari int          `json:"amari"`
	Ours  int          `json:"ours"`
}
