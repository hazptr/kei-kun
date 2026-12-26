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
	// PathTimeout times a member out (POST Timeout, mod.timeout), another end for one timed out
	// already: ActionResult.
	PathTimeout = "/members/{user}/timeout"
	// PathUntimeout ends a member's timeout (POST Lift, mod.timeout): ActionResult.
	PathUntimeout = "/members/{user}/untimeout"
	// PathKick kicks a member (POST Kick, mod.kick): ActionResult.
	PathKick = "/members/{user}/kick"
	// PathBan bans anyone, in the server or not (POST Ban, mod.ban), for good when they are banned
	// for a time: ActionResult.
	PathBan = "/members/{user}/ban"
	// PathSoftban bans a member and lifts the ban at once, which deletes their messages (POST Ban,
	// mod.ban): ActionResult.
	PathSoftban = "/members/{user}/softban"
	// PathUnban lifts anyone's ban (POST Lift, mod.ban): ActionResult.
	PathUnban = "/members/{user}/unban"
	// PathActiveTimeouts is who is timed out: ActiveTimeouts. member (a user ID) asks for one.
	PathActiveTimeouts = "/active/timeouts"
	// PathActiveBans is the temporary bans the bot will lift: ActiveBans, the first to end first.
	// member (a user ID) asks for one; before (the cursor) and limit.
	PathActiveBans = "/active/bans"
)

// The actions about a person by the names their cases, their routes and Case.Actions use.
const (
	ActionWarn    = "warn"
	ActionNote    = "note"
	ActionTempban = "tempban"

	ActionTimeout   = "timeout"
	ActionUntimeout = "untimeout"
	ActionKick      = "kick"
	ActionBan       = "ban"
	ActionSoftban   = "softban"
	ActionUnban     = "unban"
)

// PathReasons is the saved reasons the dialogs offer: SavedReasons, in the settings' order.
const PathReasons = "/reasons"

// SavedReasons is GET /reasons.
type SavedReasons struct {
	Items []SavedReason `json:"items"`
}

// SavedReason is a reason to pick by name (ADR 0035 §6), a setting and in SavedReasons.
type SavedReason struct {
	Name   string `json:"name"`   // unique by reply.FoldName; may hold spaces
	Reason string `json:"reason"` // one line
}

// ActionReason is the case action editing its reason (Case.Actions).
const ActionReason = "reason"

// The routes of the Channels page. A channel, and a row of one, the viewer can't see is left out, and
// 404 not_found by its ID.
const (
	// PathChannels is the server's channels and active threads: Channels.
	PathChannels = "/channels"
	// PathChannelActions is what staff did to channels: ChannelActions, newest first. Filters: channel
	// and moderator (IDs, at most MaxFilterIDs each) and action, each repeated for a set; before (the
	// cursor) and limit.
	PathChannelActions = "/channel-actions"
	// PathChannelAction is one of them ({id}), ChannelAction.
	PathChannelAction = "/channel-actions/{id}"
	// PathPurgePreview picks the messages a purge would delete (POST PurgeFilter, mod.purge):
	// PurgePreview. Nothing is deleted.
	PathPurgePreview = "/channels/{channel}/purge/preview"
	// PathPurge deletes the messages of a preview (POST PurgeConfirm, mod.purge), once, for its
	// viewer: the ChannelAction, StateRunning when it isn't over after some 10 seconds; 409 refused
	// when the preview expired.
	PathPurge = "/channels/{channel}/purge"
	// PathSlowmode sets a channel's slowmode (POST Slowmode, mod.channels): the ChannelAction.
	PathSlowmode = "/channels/{channel}/slowmode"
	// PathLock takes writing in a channel from all but staff (POST Lock, mod.channels): the
	// ChannelAction, StateRunning when it isn't over after some 10 seconds, or when it failed (Cause)
	// and is tried again. A channel locked already is closed again, with the new end.
	PathLock = "/channels/{channel}/lock"
	// PathUnlock puts a channel the bot locked back (POST Unlock, mod.channels): the ChannelAction, as
	// PathLock's; 409 refused when it has no lock, or is being unlocked already, which is tried again
	// at once. It takes archived threads and deleted channels too, those whose lock the viewer sees.
	PathUnlock = "/channels/{channel}/unlock"
	// PathActiveChannels is the channels' locks that haven't ended: ActiveChannels.
	PathActiveChannels = "/active/channels"
	// PathLockdown is the server's lockdown (GET): LockdownStatus. POST StartLockdown (mod.lockdown)
	// starts one: the ChannelAction, StateRunning for as long as it lasts; 409 conflict when it would lock
	// other channels than its preview said, 409 refused while there is one.
	PathLockdown = "/lockdown"
	// PathLockdownPreview is what a lockdown would lock (POST NoOptions, mod.lockdown): LockdownPreview; 409
	// refused while there is one, without staff roles, or when it is nothing.
	PathLockdownPreview = "/lockdown/preview"
	// PathLockdownEnd ends it (POST EndLockdown, mod.lockdown): the end's ChannelAction, StateRunning until every
	// channel is unlocked; 409 conflict while another runs. Without one, the channels still being unlocked
	// are tried again at once; 409 refused when there are none.
	PathLockdownEnd = "/lockdown/end"
)

// The channel actions, as Channel.Actions and ChannelAction.Action name them.
const (
	ActionPurge    = "purge"
	ActionSlowmode = "slowmode"
	ActionLock     = "lock"
	ActionUnlock   = "unlock"
	// ActionLockdown and ActionLockdownEnd are about the whole server: no channel's action.
	ActionLockdown    = "lockdown"
	ActionLockdownEnd = "lockdown_end"
)

// The states of a channel's lock.
const (
	LockApplying = "applying" // being made
	LockActive   = "active"
	LockLifting  = "lifting" // being taken back
)

// The states of a channel action.
const (
	StateRunning     = "running"
	StateDone        = "done"
	StatePartial     = "partial" // some of it done
	StateFailed      = "failed"  // nothing done
	StateInterrupted = "interrupted"
)

// What a purge takes only, beside its other filters: messages of bots and webhooks, with a link, or
// with a file.
const (
	OnlyBots        = "bots"
	OnlyLinks       = "links"
	OnlyAttachments = "attachments"
)

// MaxPurge is the most messages one purge deletes.
const MaxPurge = 500

// MaxContains is the most characters of the text a purge looks for.
const MaxContains = 100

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
	Once   string `json:"once,omitempty" default:"random"`
}

// Note is POST /members/{user}/note.
type Note struct {
	Text string `json:"text"`
	Once string `json:"once,omitempty" default:"random"`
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
	Once           string `json:"once,omitempty" default:"random"`
}

// Timeout is POST /members/{user}/timeout.
type Timeout struct {
	// Duration is how long, as /timeout takes it ("10m", "1d12h"): one second to 27d23h59m.
	Duration string `json:"duration"`
	Reason   string `json:"reason,omitempty"`
	DM       *bool  `json:"dm,omitempty"` // DM the member; absent: yes
	Once     string `json:"once,omitempty" default:"random"`
}

// Kick is POST /members/{user}/kick.
type Kick struct {
	Reason string `json:"reason,omitempty"`
	DM     *bool  `json:"dm,omitempty"` // DM the member first; absent: yes
	Once   string `json:"once,omitempty" default:"random"`
}

// Ban is POST /members/{user}/ban and /members/{user}/softban.
type Ban struct {
	Reason string `json:"reason,omitempty"`
	// DeleteMessages is how far back to delete their messages, as /ban and /softban take it, up to 7
	// days; absent: none for a ban, one day for a softban.
	DeleteMessages string `json:"deleteMessages,omitempty"`
	DM             *bool  `json:"dm,omitempty"` // DM a member first; absent: yes
	Once           string `json:"once,omitempty" default:"random"`
}

// Lift is POST /members/{user}/untimeout and /members/{user}/unban.
type Lift struct {
	Reason string `json:"reason,omitempty"`
	Once   string `json:"once,omitempty" default:"random"`
}

// MaxOnce is the longest Once of an action about a person: a random ID its dialog gives every press,
// so that one sent again after its answer was lost gets the first one's result, a missing answer from
// Discord (discord_no_answer) included, and one asking for anything else 409 refused. After
// discord_failed it may be sent again. Absent, each request is an action of its own.
const MaxOnce = 64

// The problems of an action that was done.
const (
	// ProblemCaseNotRecorded: the action happened, but its case couldn't be opened.
	ProblemCaseNotRecorded = "case_not_recorded"
	// ProblemDMNotRecorded: the case says the DM is pending, since its fate couldn't be stored.
	ProblemDMNotRecorded = "dm_not_recorded"
)

// What an action did beside, or instead of, what it says.
const (
	// ChangeEnd: a tempban moved its end.
	ChangeEnd = "end_changed"
	// ChangePermanent: a ban made it permanent.
	ChangePermanent = "was_temporary"
	// ChangeNotLifted: a softban's ban couldn't be lifted, so its case is a ban.
	ChangeNotLifted = "not_lifted"
	// ChangeLiftUnknown: Discord gave no clear answer to a softban's unban, so the ban, which is its
	// case, may stand.
	ChangeLiftUnknown = "lift_unknown"
)

// ActionResult is what an action about a person did.
type ActionResult struct {
	Case *int   `json:"case" tstype:"number | null,required"` // the case opened; null if it couldn't be
	DM   string `json:"dm"`                                   // sent, failed, off or skipped; "" for an action that sends none
	// Problem is one of the Problem constants; "" none.
	Problem string `json:"problem" cli:"done, but"`
	// Change is one of the Change constants; "" when the action did what it says.
	Change string `json:"change" cli:"done, but=not_lifted,lift_unknown"`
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
	Number   int          `json:"number"`
	Action   string       `json:"action"`
	TargetID snowflake.ID `json:"targetId"`
	// ModeratorID is null for an audit case whose entry names nobody.
	ModeratorID *snowflake.ID `json:"moderatorId" tstype:"string | null,required"`
	Source      string        `json:"source"` // bot, antispam, audit, dashboard or expiry
	// CreatedAt is when the action was taken: for an audit case its entry's time.
	CreatedAt time.Time  `json:"createdAt"`
	ExpiresAt *time.Time `json:"expiresAt" tstype:"string | null,required"` // null when it doesn't expire
	Ended     *Ended     `json:"ended" tstype:"Ended | null,required"`      // how a temporary ban ended; null before, and for other actions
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
	Number   int          `json:"number"`
	Action   string       `json:"action"`
	TargetID snowflake.ID `json:"targetId"`
	// ModeratorID is null for an audit case whose entry names nobody.
	ModeratorID *snowflake.ID `json:"moderatorId" tstype:"string | null,required"`
	Reason      string        `json:"reason"` // "" none
	Source      string        `json:"source"`
	// CreatedAt is when the action was taken: for an audit case its entry's time.
	CreatedAt time.Time  `json:"createdAt"`
	ExpiresAt *time.Time `json:"expiresAt" tstype:"string | null,required"`
	Ended     *Ended     `json:"ended" tstype:"Ended | null,required"` // as in CaseRow
	DM        string     `json:"dm"`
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
	// target (ActionWarn and the like).
	Actions []string `json:"actions"`
	// People names the target, the moderator and the last reason editor, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// Channels is GET /channels.
type Channels struct {
	Channels []Channel `json:"channels"` // by position
}

// Channel is a channel, category or active thread the viewer can see.
type Channel struct {
	ID       snowflake.ID  `json:"id"`
	Name     string        `json:"name"`
	Type     int           `json:"type"`                                      // Discord's channel type
	ParentID *snowflake.ID `json:"parentId" tstype:"string | null,required"`  // its category, a thread's channel; null for none
	Delay    int           `json:"delay"`                                     // the slowmode, in seconds; 0 none
	Actions  []string      `json:"actions"`                                   // the channel actions the viewer may take in it; ActionUnlock only with a Lock
	Lock     *ChannelLock  `json:"lock" tstype:"ChannelLock | null,required"` // null for none
}

// ChannelLock is a channel's lock that hasn't ended.
type ChannelLock struct {
	State  string     `json:"state"`                                  // a Lock constant
	EndsAt *time.Time `json:"endsAt" tstype:"string | null,required"` // null for none
	// Lockdown: a lockdown, or its end, does the lock's work.
	Lockdown bool `json:"lockdown"`
}

// ActiveChannels is GET /active/channels: at most 500, the newest first.
type ActiveChannels struct {
	Items []ActiveChannel `json:"items"`
	// People names each moderator, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// ActiveChannel is a locked channel, and who asked for the lock, or for the unlock under way.
type ActiveChannel struct {
	ChannelID   snowflake.ID `json:"channelId"`
	ChannelName string       `json:"channelName"` // its name now, or then for one gone or archived
	Type        int          `json:"type"`        // Discord's channel type
	Lock        ChannelLock  `json:"lock"`
	ModeratorID snowflake.ID `json:"moderatorId"`
	Reason      string       `json:"reason"` // "" none
	LockedAt    time.Time    `json:"lockedAt"`
	// Cause is why the last attempt to make the lock or take it back failed, as ChannelAction's, or
	// no_answer; "" none.
	Cause     string `json:"cause"`
	CanUnlock bool   `json:"canUnlock"`
}

// MaxTimeouts is how many timeouts one answer lists.
const MaxTimeouts = 200

// ActiveTimeouts is GET /active/timeouts: at most MaxTimeouts, the first to end first.
type ActiveTimeouts struct {
	Items []ActiveTimeout `json:"items"`
	Total int             `json:"total"` // how many there are
	// People names each member and moderator, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// ActiveTimeout is a member's timeout, by whomever. Case, ModeratorID and Reason are those of the case
// that gave it its end; without one, null, null and "".
type ActiveTimeout struct {
	UserID      snowflake.ID  `json:"userId"`
	EndsAt      time.Time     `json:"endsAt"`
	Case        *int          `json:"case" tstype:"number | null,required"`
	ModeratorID *snowflake.ID `json:"moderatorId" tstype:"string | null,required"`
	Reason      string        `json:"reason"`
	CanLift     bool          `json:"canLift"`
}

// ActiveBans is GET /active/bans: a webapi.Page of ActiveBan and the people its rows name.
type ActiveBans struct {
	Items []ActiveBan `json:"items"`
	Next  string      `json:"next"` // the cursor of the following page (?before=); "" on the last
	// People names each member and moderator, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// ActiveBan is a temporary ban the bot will lift.
type ActiveBan struct {
	UserID      snowflake.ID  `json:"userId"`
	EndsAt      time.Time     `json:"endsAt"`                               // past: being lifted
	Case        *int          `json:"case" tstype:"number | null,required"` // null until it is opened
	ModeratorID *snowflake.ID `json:"moderatorId" tstype:"string | null,required"`
	Reason      string        `json:"reason"` // "" none
	// Cause is why the last check of the ban, or the last try to lift it, failed: permissions,
	// rate_limited, no_answer or other; "" none.
	Cause    string `json:"cause"`
	CanUnban bool   `json:"canUnban"`
}

// ChannelActions is GET /channel-actions: a webapi.Page of ChannelAction and the people it names.
type ChannelActions struct {
	Items []ChannelAction `json:"items"`
	Next  string          `json:"next"` // the cursor of the following page (?before=); "" on the last
	// People names each moderator, and each member purged, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// ChannelAction is what a moderator did to a channel, and what came of it.
type ChannelAction struct {
	ID          string        `json:"id"`
	ChannelID   *snowflake.ID `json:"channelId" tstype:"string | null,required"` // null for the whole server
	ChannelName string        `json:"channelName"`                               // its name now, or then for one gone
	Action      string        `json:"action"`
	ModeratorID snowflake.ID  `json:"moderatorId"`
	Source      string        `json:"source"` // bot, dashboard, or expiry for a lock's end
	Reason      string        `json:"reason"` // a lock's; "" none
	State       string        `json:"state" cli:"not all done=partial,failed,interrupted"`
	// Cause is why it stopped or failed: permissions, rate_limited, unknown_channel, archived, stopped,
	// busy, log_channel, pins, already (nothing to lock), replaced (by a later lock or unlock) or other;
	// for a lock still running also no_answer; "" none.
	Cause string `json:"cause"`
	// Unclear: Discord gave no clear answer, so more may have happened than the row says.
	Unclear    bool       `json:"unclear" cli:"no clear answer=true"`
	CreatedAt  time.Time  `json:"createdAt"`
	FinishedAt *time.Time `json:"finishedAt" tstype:"string | null,required"` // null while running
	Delay      *int       `json:"delay" tstype:"number | null,required"`      // a slowmode's, in seconds; null for another action
	Purge      *Purge     `json:"purge" tstype:"Purge | null,required"`       // null for another action
	EndsAt     *time.Time `json:"endsAt" tstype:"string | null,required"`     // a lock's end; null for none
	EndChanged bool       `json:"endChanged"`                                 // a lock that only gave the one being made another end
	Kept       int        `json:"kept"`                                       // permissions a lock or unlock left as someone else changed them
	// Lockdown is a lockdown's or its end's; null for another action.
	Lockdown *LockdownResult `json:"lockdown" tstype:"LockdownResult | null,required"`
}

// LockdownResult is what a lockdown, or its end, does.
type LockdownResult struct {
	Channels int  `json:"channels"`                             // that it locks or unlocks
	Done     *int `json:"done" tstype:"number | null,required"` // the channels locked or unlocked; null until all were tried
	Failed   int  `json:"failed"`                               // those that couldn't be locked
}

// Purge is what a purge was asked, and what it did.
type Purge struct {
	Asked    int           `json:"asked"`                                  // the messages it picked
	Deleted  int           `json:"deleted"`                                // of them, those Discord confirmed as deleted
	From     time.Time     `json:"from"`                                   // the oldest message picked
	To       time.Time     `json:"to"`                                     // the newest
	Member   *snowflake.ID `json:"member" tstype:"string | null,required"` // only their messages; null everyone's
	Only     string        `json:"only"`                                   // an Only constant; "" none
	Contains string        `json:"contains"`                               // "" none
}

// PurgeFilter is POST /channels/{channel}/purge/preview: which messages to delete, newest first.
type PurgeFilter struct {
	Count    *int         `json:"count,omitempty"`    // 1 to MaxPurge matching ones; absent: all of them, which needs After
	Member   snowflake.ID `json:"member,omitempty"`   // only theirs
	Only     string       `json:"only,omitempty"`     // an Only constant
	Contains string       `json:"contains,omitempty"` // with this text, ignoring case: 1 to MaxContains characters
	Before   string       `json:"before,omitempty"`   // older than this message, a link or an ID
	After    string       `json:"after,omitempty"`    // newer than this message
}

// PurgePreview is what the purge would delete; Token does it, for ten minutes.
type PurgePreview struct {
	Token string    `json:"token"`
	Count int       `json:"count"`
	From  time.Time `json:"from"` // the oldest message
	To    time.Time `json:"to"`   // the newest
	// Kept is what ended the search before the count or After: age (older than 14 days, which can't be
	// deleted) or scan (Scanned messages searched); "" neither.
	Kept    string `json:"kept"`
	Scanned int    `json:"scanned"`
}

// PurgeConfirm is POST /channels/{channel}/purge: a PurgePreview's Token.
type PurgeConfirm struct {
	Token string `json:"token"`
}

// Slowmode is POST /channels/{channel}/slowmode.
type Slowmode struct {
	Delay string `json:"delay"` // "0" (off) to "6h", whole seconds
}

// Lock is POST /channels/{channel}/lock.
type Lock struct {
	For    string `json:"for,omitempty"` // how long, "1m" to "4w"; absent: until it is unlocked
	Reason string `json:"reason,omitempty"`
}

// Unlock is POST /channels/{channel}/unlock.
type Unlock struct{}

// NoOptions is the body of a request that takes none.
type NoOptions struct{}

// LockdownStatus is GET /lockdown.
type LockdownStatus struct {
	Lockdown *Lockdown `json:"lockdown" tstype:"Lockdown | null,required"` // null for none
	// Unlocking is how many channels the end of one is still unlocking.
	Unlocking int `json:"unlocking"`
	// People names the lockdown's moderator, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// Lockdown is the lockdown that lasts.
type Lockdown struct {
	ID          string       `json:"id"`
	ModeratorID snowflake.ID `json:"moderatorId"`
	Reason      string       `json:"reason"` // "" none
	StartedAt   time.Time    `json:"startedAt"`
	EndsAt      *time.Time   `json:"endsAt" tstype:"string | null,required"` // null: until it is ended
	Channels    int          `json:"channels"`                               // that it locks
	Locked      int          `json:"locked"`
	Locking     int          `json:"locking"` // still to be locked
	// Failed are the channels it couldn't lock, or left open, that aren't locked since, those the viewer sees; HiddenFailed is
	// how many more there are.
	Failed       []LockdownFailure `json:"failed"`
	HiddenFailed int               `json:"hiddenFailed"`
}

// LockdownFailure is a channel a lockdown couldn't lock, or left open.
type LockdownFailure struct {
	ChannelID   snowflake.ID `json:"channelId"`
	ChannelName string       `json:"channelName"`
	Type        int          `json:"type"`  // Discord's channel type
	Cause       string       `json:"cause"` // as ChannelAction's, or open: locked, but others than staff can still write in it
}

// LockdownPreview is what a lockdown would do now.
type LockdownPreview struct {
	Count   int `json:"count"`   // the channels it would lock
	Held    int `json:"held"`    // locked already: they stay as they are
	Lacking int `json:"lacking"` // open ones the bot has no permission to lock
	// Silenced: the viewer couldn't write in locked channels either.
	Silenced bool `json:"silenced"`
	// Version stands for the very channels: StartLockdown takes it back.
	Version string `json:"version"`
}

// StartLockdown is POST /lockdown.
type StartLockdown struct {
	For     string `json:"for,omitempty"` // how long, "1m" to "4w"; absent: until it is ended
	Reason  string `json:"reason,omitempty"`
	Version string `json:"version"` // the LockdownPreview's
}

// EndLockdown is POST /lockdown/end.
type EndLockdown struct {
	ID string `json:"id,omitempty"` // the Lockdown's; absent: only what an ended one is still unlocking
}
