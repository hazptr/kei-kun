package mod

import (
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
)

// The Moderation section's API (ADR 0013 §5): paths and wire types. tygo turns this file into
// web/src/api/gen/mod.ts (tygo.yaml); it holds only types and constants that go on the wire.

// The section's routes, under /api/m/mod.
const (
	// PathCases is the case list: Cases, newest first. Filters: member and moderator (user IDs, at
	// most MaxFilterIDs each), action and source (each repeated for a set), active (true: timeouts
	// still running), from (inclusive) and to (exclusive) as RFC 3339 times, q (the reason contains
	// it: 1 to 100 characters; without 3 letters or digits in a row only with a member or a from
	// and to at most 90 days apart); before (the cursor) and limit.
	PathCases = "/cases"
	// PathCase is one case ({n}: its number), Case; 404 not_found without one.
	PathCase = "/cases/{n}"
	// PathCaseReason edits a case's reason (PATCH EditReason, mod.cases.edit): the Case as it is
	// then; 404 not_found without one, 409
	// conflict when it changed since.
	PathCaseReason = "/cases/{n}/reason"
	// PathWarn warns a member (POST Warn, mod.warn): ActionResult. {user} is their ID, as in every
	// member action's path, /members/{user}/{action}; 404 not_found for one Discord doesn't know.
	PathWarn = "/members/{user}/warn"
	// PathNote adds a note about anyone, in the server or not (POST Note, mod.warn): ActionResult.
	PathNote = "/members/{user}/note"
	// PathTempban bans anyone, in the server or not, for a time (POST Tempban, mod.ban):
	// ActionResult.
	PathTempban = "/members/{user}/tempban"
)

// The actions about a person by the names their cases, their routes and Case.Actions use.
const (
	ActionWarn    = "warn"
	ActionNote    = "note"
	ActionTempban = "tempban"
)

// ActionReason is the case action editing its reason (Case.Actions).
const ActionReason = "reason"

// Error codes of the actions, beside webapi's.
const (
	// CodeRefused: the action's checks refuse it (409); the message is the refusal, as the command
	// gives it.
	CodeRefused = "refused"
	// CodeDiscordFailed: Discord refused the action (502), and nothing was done to the member; the
	// message says why.
	CodeDiscordFailed = "discord_failed"
	// CodeDiscordNoAnswer: Discord gave no clear answer (502), so the action may have happened.
	CodeDiscordNoAnswer = "discord_no_answer"
)

// MaxReason is the most characters of a reason or a note.
const MaxReason = 512

// EditReason is PATCH /cases/{n}/reason.
type EditReason struct {
	Reason string `json:"reason"`
	// BaseReason is the reason the edit started from (400 without it): 409 conflict when the case has
	// another now, unless it is Reason already.
	BaseReason *string `json:"baseReason" tstype:"string,required"`
}

// Warn is POST /members/{user}/warn.
type Warn struct {
	Reason string `json:"reason"`
	DM     *bool  `json:"dm,omitempty"` // DM the member; absent: yes
	Once   string `json:"once,omitempty"`
}

// Note is POST /members/{user}/note.
type Note struct {
	Text string `json:"text"`
	Once string `json:"once,omitempty"`
}

// Tempban is POST /members/{user}/tempban. The bot lifts the ban at its end; for someone it has
// banned for a time already, the request moves the end.
type Tempban struct {
	// Duration is how long, as /tempban takes it ("7d", "1d12h"): one minute to 365 days.
	Duration string `json:"duration"`
	Reason   string `json:"reason,omitempty"`
	// DeleteMessages is how far back to delete their messages, as /tempban takes it, up to 7 days;
	// absent: none.
	DeleteMessages string `json:"deleteMessages,omitempty"`
	DM             *bool  `json:"dm,omitempty"` // DM a member first; absent: yes
	Once           string `json:"once,omitempty"`
}

// MaxOnce is the longest Once of a Warn, a Note or a Tempban: a random ID its dialog gives every press, so that
// one sent again after its answer was lost gets the first one's result, and asking for
// anything else 409 refused. Absent, each request is an action of its own.
const MaxOnce = 64

// The problems of an action that was done.
const (
	// ProblemCaseNotRecorded: the action happened, but its case couldn't be opened.
	ProblemCaseNotRecorded = "case_not_recorded"
	// ProblemDMNotRecorded: the case says the DM is pending, since its fate couldn't be stored.
	ProblemDMNotRecorded = "dm_not_recorded"
)

// What an action did to a temporary ban that was there already.
const (
	// ChangeEnd: a tempban moved its end.
	ChangeEnd = "end_changed"
	// ChangePermanent: a ban made it permanent.
	ChangePermanent = "was_temporary"
)

// ActionResult is what an action about a person did.
type ActionResult struct {
	Case *int   `json:"case" tstype:"number | null,required"` // the case opened; null if it couldn't be
	DM   string `json:"dm"`                                   // sent, failed, off or skipped; "" for an action that sends none
	// Problem is one of the Problem constants; "" none.
	Problem string `json:"problem"`
	// Change is one of the Change constants; "" when the action did what it says.
	Change string `json:"change"`
}

// MaxFilterIDs is how many members, and how many moderators, one case list may filter by.
const MaxFilterIDs = 25

// CodeQueryShort is the error code of a q without 3 letters or digits in a row ("ab", "---", "a b")
// and without a member or a from and to at most 90 days apart (400).
const CodeQueryShort = "query_short"

// Cases is GET /cases: a webapi.Page of CaseRow (Items, Next) and the people its rows name.
type Cases struct {
	Items []CaseRow `json:"items"`
	Next  string    `json:"next"` // the cursor of the following page (?before=); "" on the last
	// People names each target and moderator of the page, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// CaseRow is one case of the list.
type CaseRow struct {
	Number      int          `json:"number"`
	Action      string       `json:"action"`
	TargetID    snowflake.ID `json:"targetId"`
	ModeratorID snowflake.ID `json:"moderatorId"`
	Source      string       `json:"source"` // bot, antispam, audit, dashboard or expiry
	CreatedAt   time.Time    `json:"createdAt"`
	ExpiresAt   *time.Time   `json:"expiresAt" tstype:"string | null,required"` // null when it doesn't expire
	Ended       *Ended       `json:"ended" tstype:"Ended | null,required"`      // how a temporary ban ended; null before, and for other actions
	// Reason is the reason's first 200 characters on one line, ending in "…" when cut; "" none.
	Reason string `json:"reason"`
	DM     string `json:"dm"` // pending, sent, failed, off or skipped; "" for an action that sends none
}

// Ended is how a temporary ban ended.
type Ended struct {
	// How is over (its time came), lifted (before that), changed (it got another end) or permanent
	// (another ban replaced it).
	How  string `json:"how"`
	Case *int   `json:"case" tstype:"number | null,required"` // the case that ended it; null for none
}

// Case is GET /cases/{n}: the case in full.
type Case struct {
	Number      int          `json:"number"`
	Action      string       `json:"action"`
	TargetID    snowflake.ID `json:"targetId"`
	ModeratorID snowflake.ID `json:"moderatorId"`
	Reason      string       `json:"reason"` // "" none
	Source      string       `json:"source"`
	CreatedAt   time.Time    `json:"createdAt"`
	ExpiresAt   *time.Time   `json:"expiresAt" tstype:"string | null,required"`
	Ended       *Ended       `json:"ended" tstype:"Ended | null,required"` // as in CaseRow
	DM          string       `json:"dm"`
	// JumpURL links the case's post in the mod log; "" without one.
	JumpURL string `json:"jumpUrl"`
	// ReasonEditedBy and ReasonEditedAt are the last reason edit; null if none.
	ReasonEditedBy *snowflake.ID `json:"reasonEditedBy" tstype:"string | null,required"`
	ReasonEditedAt *time.Time    `json:"reasonEditedAt" tstype:"string | null,required"`
	// AuditEntryID is the audit log entry an audit case was opened from; null for other sources.
	AuditEntryID *snowflake.ID `json:"auditEntryId" tstype:"string | null,required"`
	// Extra is what the acting feature recorded with the case (anti-spam: honeypot_message_id).
	Extra map[string]any `json:"extra" tstype:"{ [key: string]: unknown }"`
	// Actions are what the viewer may do from the case: ActionReason, and the actions about its
	// target (ActionWarn, ActionNote, ActionTempban).
	Actions []string `json:"actions"`
	// People names the target, the moderator and the last reason editor, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}
