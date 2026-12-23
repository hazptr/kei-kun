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
	Revoke bool `json:"revoke"`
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
	// Problem is why it can't be offered, rendered; "" for none.
	Problem string `json:"problem"`
}
