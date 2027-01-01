package filing

import (
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/people"
	"github.com/hazptr/kei-kun/internal/secrets"
)

// The GitHub section's API for filing issues (ADR 0026): paths and wire types. tygo turns this
// file into web/src/api/gen/filing.ts (tygo.yaml); it holds only types and constants that go on the
// wire. No answer holds any part of the token.

// The section's routes, under /api/m/github.
const (
	// PathAccount is GET: the connected account and its targets (Account). POST (Connect) connects
	// one, answered with the Account; 422 validation names what GitHub refused, 409
	// account_changed another account than the one confirmed.
	PathAccount = "/account"
	// PathCheck is POST (Check): what GitHub says of a token and targets (Checked); stores nothing.
	PathCheck = "/account/check"
	// PathTargets is POST (SetTargets): other targets for the stored token, answered with the
	// Account; 422 and 409 as PathAccount's POST.
	PathTargets = "/account/targets"
	// PathTest is POST: the check on the stored token and targets, and the forms read again
	// (Checked). Creates nothing on GitHub.
	PathTest = "/account/test"
	// PathDisconnect is POST (Disconnect), answered with the Account.
	PathDisconnect = "/account/disconnect"
	// PathDismiss is POST: the outcome of the last token's revocation, read and forgotten; answered
	// with the Account, 409 revoking while it still runs.
	PathDismiss = "/account/revocation/dismiss"
	// PathForms is GET: the targets' issue forms (Forms).
	PathForms = "/forms"
	// PathRefresh is POST: the forms read from GitHub now (Forms).
	PathRefresh = "/forms/refresh"
	// PathButton is POST (NewButton): the message whose button opens filing, posted in a channel
	// (Button). 422 at channel: the bot can't post there.
	PathButton = "/button"
	// PathFilings is GET: what was filed, the newest first (Filings). Query: state (a Stage),
	// member (an ID), form (its name), before, limit.
	PathFilings = "/filings"
	// PathFiling is GET: one of them (Filing). Its actions are POST and answered with it; 409 refused says
	// why one can't be done.
	PathFiling = "/filings/{number}"
	// PathRetry files a failed one again.
	PathRetry = PathFiling + "/retry"
	// PathClose (CloseFiling) closes its issue as not planned, with a comment.
	PathClose = PathFiling + "/close"
	// PathRemove replaces its issue's title and text and closes it.
	PathRemove = PathFiling + "/remove"
	// PathBlocks is GET: who may not file, the latest blocked first (Blocks). Query: user (an ID), before,
	// limit. POST (NewBlock) blocks one, or changes their block, and drops what they have waiting; answered
	// with the Block.
	PathBlocks = "/blocks"
	// PathBlock is DELETE: the block of one; 404 not_found without.
	PathBlock = "/blocks/{user}"
)

// The codes of this section's refusals.
const (
	// CodeAccountChanged is a token of another account than the one confirmed.
	CodeAccountChanged = "account_changed"
	// CodeNotConnected is a request that needs a connected account.
	CodeNotConnected = "not_connected"
	// CodeRevoking is a change that has to wait for the last token's revocation.
	CodeRevoking = "revoking"
	// CodeGitHubUnavailable is GitHub not answering, or asking to wait.
	CodeGitHubUnavailable = "github_unavailable"
)

// MaxTargets is how many repositories issues can be filed to.
const MaxTargets = 10

// State is the connection's state.
type State string

// The states.
const (
	StateNone State = "none"
	StateOK   State = "ok"
	// StateRejected is a token GitHub refuses: revoked or expired.
	StateRejected State = "rejected"
	// StateUnreadable is a stored token that no longer opens: the bot's Discord token changed.
	StateUnreadable State = "unreadable"
)

// Role is the account's role in a repository.
type Role string

// The roles.
const (
	RoleAdmin    Role = "admin"
	RoleMaintain Role = "maintain"
	RoleWrite    Role = "write"
	RoleTriage   Role = "triage"
	RoleRead     Role = "read"
	RoleNone     Role = "none"
)

// Opens is whether the token can open issues in a repository.
type Opens string

// Whether the token can open issues.
const (
	OpensYes     Opens = "yes"
	OpensNo      Opens = "no"
	OpensUnknown Opens = "unknown" // GitHub's answer tells nothing, or it wasn't asked
)

// Identity is a GitHub account.
type Identity struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	// Avatar is the picture as a data: URL; "" none.
	Avatar string `json:"avatar"`
}

// Account is GET /account: the connection.
type Account struct {
	State State `json:"state"`
	// Identity is the connected account; null while State is none.
	Identity *Identity `json:"identity" tstype:"Identity | null,required"`
	// ExpiresAt is the token's end; null when GitHub reports none.
	ExpiresAt   *time.Time    `json:"expiresAt" tstype:"string | null,required"`
	ConnectedAt *time.Time    `json:"connectedAt" tstype:"string | null,required"`
	ConnectedBy *snowflake.ID `json:"connectedBy" tstype:"string | null,required"`
	// CheckedAt is when GitHub was last asked about the account.
	CheckedAt *time.Time `json:"checkedAt" tstype:"string | null,required"`
	Targets   []Target   `json:"targets"`
	// Revocation is what became of the last replaced or disconnected token; null for none.
	Revocation *Revocation `json:"revocation" tstype:"Revocation | null,required"`
	// People names ConnectedBy.
	People map[snowflake.ID]people.Person `json:"people"`
}

// Target is a repository issues can be filed to.
type Target struct {
	ID   int64  `json:"id"` // GitHub's repository ID
	Name string `json:"name"`
	Role Role   `json:"role"`
	// Problem is why it is unavailable and what to change, rendered; "" while it is available.
	Problem string `json:"problem"`
	// Writes: the account can push there.
	Writes bool `json:"writes"`
	// Labels: GitHub keeps the labels, assignees and type of an issue the account opens.
	Labels bool `json:"labels"`
	// Unsearched is why likely duplicates aren't looked for there, rendered; "" when they are, and in
	// a check's answer.
	Unsearched string `json:"unsearched"`
}

// RevocationState is how a token's revocation stands.
type RevocationState string

// The revocation's states.
const (
	RevocationStateRunning RevocationState = "running"
	// RevocationStateLate is one still running that GitHub hasn't answered in time: deleting the
	// token on GitHub ends it too.
	RevocationStateLate RevocationState = "late"
	RevocationStateDone RevocationState = "revoked"
	// RevocationStateFailed is a token that still works: delete it on GitHub.
	RevocationStateFailed RevocationState = "not_revoked"
	// RevocationStateUnreadable is a token that could no longer be read, so nothing was revoked; it
	// may be the one connected now.
	RevocationStateUnreadable RevocationState = "unreadable"
)

// Revocation is the last replaced or disconnected token's.
type Revocation struct {
	Login string          `json:"login"`
	State RevocationState `json:"state"`
}

// Check is POST /account/check.
type Check struct {
	// Token is the pasted token; absent, the stored one.
	Token *secrets.Value `json:"token,omitzero" tstype:"string,optional"`
	// Targets are owner/name.
	Targets []string `json:"targets"`
}

// Checked is what GitHub says of a token and targets.
type Checked struct {
	Identity  Identity   `json:"identity"`
	ExpiresAt *time.Time `json:"expiresAt" tstype:"string | null,required"`
	// Previous is the account connected now, when it is another one; null otherwise.
	Previous *Identity       `json:"previous" tstype:"Identity | null,required"`
	Targets  []CheckedTarget `json:"targets"`
	// OK: every target passed, so it can be connected.
	OK bool `json:"ok"`
}

// CheckedTarget is one target's result.
type CheckedTarget struct {
	Target `tstype:",extends"`

	Opens Opens `json:"opens"`
}

// Connect is POST /account.
type Connect struct {
	Token   secrets.Value `json:"token" tstype:"string"`
	Targets []string      `json:"targets"`
	// AccountID is the account confirmed (Checked.Identity).
	AccountID int64 `json:"accountId"`
}

// SetTargets is POST /account/targets.
type SetTargets struct {
	Targets   []string `json:"targets"`
	AccountID int64    `json:"accountId"`
}

// Disconnect is POST /account/disconnect.
type Disconnect struct {
	// Revoke also revokes the token on GitHub.
	Revoke bool `json:"revoke" default:"true"`
}

// Forms is GET /forms: every form of the targets, by target and file.
type Forms struct {
	Items []Form `json:"items"`
	// ReadAt is when the target read longest ago was; null while one never was.
	ReadAt *time.Time `json:"readAt" tstype:"string | null,required"`
	// Failed are the targets whose last read failed; their forms are the last copy.
	Failed []FormsFailure `json:"failed"`
}

// FormsFailure is a target whose forms couldn't be read.
type FormsFailure struct {
	Target  string `json:"target"`
	Problem string `json:"problem"` // why, rendered
}

// Form is an issue form of a target.
type Form struct {
	// Form is owner/name/file.yml, the filing group's value for it.
	Form   string `json:"form"`
	Target string `json:"target"`
	File   string `json:"file"`
	Name   string `json:"name"` // "" when it can't be read
	URL    string `json:"url"`  // on GitHub
	// Extension: it is switched on, and its first page asks for the extension in a field the search can fill in.
	Extension bool `json:"extension"`
	// Problem is why it can't be offered, rendered; "" for none.
	Problem string `json:"problem"`
}

// CodeRefused is an action that can't be done on this filing now; the message says why.
const CodeRefused = "refused"

// The most characters of a comment and of a block's reason.
const (
	MaxComment     = 2000
	MaxBlockReason = 500
)

// Stage is where a filing is, as the page's filter knows it.
type Stage string

// The states.
const (
	StageWaiting Stage = "waiting"
	StageFiled   Stage = "filed"
	// StageFailed is one without an issue: it failed, waited too long, or its member may no longer
	// file.
	StageFailed Stage = "failed"
)

// The actions a filing offers.
const (
	ActionRetry  = "retry"
	ActionClose  = "close"
	ActionRemove = "remove"
)

// CommentState is how far the comment of Close got.
type CommentState string

// The comment's states.
const (
	CommentStateNone CommentState = ""
	CommentStateSent CommentState = "sent"
	// CommentStateUnclear is one GitHub gave no clear answer to; it isn't sent again.
	CommentStateUnclear CommentState = "unclear"
	CommentStateFailed  CommentState = "failed"
)

// Entry is a filing in the list.
type Entry struct {
	Number int64        `json:"number"` // F-<number>
	UserID snowflake.ID `json:"userId"`
	Repo   string       `json:"repo"`
	Form   string       `json:"form"`
	Title  string       `json:"title"`
	State  Stage        `json:"state"`
	// Problem is why it waits or wasn't filed, rendered; "" for one that is filed.
	Problem string `json:"problem"`
	// Issue is its issue's number, URL its page; null and "" without one.
	Issue       *int      `json:"issue" tstype:"number | null,required"`
	URL         string    `json:"url"`
	SubmittedAt time.Time `json:"submittedAt"`
	// Closed and Removed: staff closed the issue from here, removed its text.
	Closed  bool `json:"closed"`
	Removed bool `json:"removed"`
}

// Filings is GET /filings: a webapi.Page of Entry and the people it names.
type Filings struct {
	Items []Entry `json:"items"`
	Next  string  `json:"next"` // the cursor of the following page (?before=); "" on the last
	// Forms are the forms filings were made with, for the filter.
	Forms []string `json:"forms"`
	// People names each member, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// Filing is GET /filings/{number}.
type Filing struct {
	Entry `tstype:",extends"`

	// Text is the issue's text as sent; "" once it isn't kept.
	Text   string   `json:"text"`
	Labels []string `json:"labels"`
	// Unlabelled are the labels GitHub left out.
	Unlabelled []string      `json:"unlabelled"`
	FinishedAt *time.Time    `json:"finishedAt" tstype:"string | null,required"`
	RetriedAt  *time.Time    `json:"retriedAt" tstype:"string | null,required"`
	RetriedBy  *snowflake.ID `json:"retriedBy" tstype:"string | null,required"`
	ClosedAt   *time.Time    `json:"closedAt" tstype:"string | null,required"`
	ClosedBy   *snowflake.ID `json:"closedBy" tstype:"string | null,required"`
	Comment    CommentState  `json:"comment"`
	RemovedAt  *time.Time    `json:"removedAt" tstype:"string | null,required"`
	RemovedBy  *snowflake.ID `json:"removedBy" tstype:"string | null,required"`
	// Actions are what can be done with it now.
	Actions []string `json:"actions"`
	// People names the member and who acted, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// CloseFiling is POST /filings/{number}/close.
type CloseFiling struct {
	Comment string `json:"comment" cli:"not sent=failed,unclear"` // public on GitHub; "" none
}

// Block is a member who may not file.
type Block struct {
	UserID snowflake.ID `json:"userId"`
	Until  *time.Time   `json:"until" tstype:"string | null,required"` // null: for good
	Reason string       `json:"reason"`
	By     snowflake.ID `json:"by"`
	At     time.Time    `json:"at"`
}

// Blocks is GET /blocks: a webapi.Page of Block and the people it names.
type Blocks struct {
	Items []Block `json:"items"`
	Next  string  `json:"next"` // the cursor of the following page (?before=); "" on the last
	// People names each member and who blocked them, keyed by ID.
	People map[snowflake.ID]people.Person `json:"people"`
}

// NewBlock is POST /blocks.
type NewBlock struct {
	UserID snowflake.ID `json:"userId"`
	Days   int          `json:"days"` // 7 or 30; 0 for good
	Reason string       `json:"reason"`
}

// NewButton is POST /button.
type NewButton struct {
	Channel snowflake.ID `json:"channel"`
	// Once names this press: Discord takes the message once for each, for some minutes.
	Once string `json:"once" default:"random"`
}

// Button is the message posted.
type Button struct {
	URL string `json:"url"`
}
