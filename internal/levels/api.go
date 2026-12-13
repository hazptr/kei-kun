package levels

import (
	"github.com/disgoorg/snowflake/v2"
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
	// lowest reward, as `kei-kun levels resync` does (POST: ResyncRequest, answered with
	// Resynced); with a member, that member alone whatever their XP, as `levels resync --member`.
	// GET counts them through the same code (ResyncPreview), for the confirmation; ?member=<id>
	// counts the one member.
	PathResync = "/resync"
)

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
	// Syncs is whether role syncs run: SyncsOn, SyncsShadow (computed and logged, no role
	// changed) or SyncsOff (levels disabled: queued syncs wait).
	Syncs SyncsState `json:"syncs"`
	// Outbox is the role syncs waiting.
	Outbox Outbox `json:"outbox"`
}

// SyncsState is whether role syncs run, from the settings enabled and shadow.
type SyncsState string

// The sync states.
const (
	SyncsOn     SyncsState = "on"
	SyncsShadow SyncsState = "shadow"
	SyncsOff    SyncsState = "off"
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

// ResyncPreview is GET /resync: how many members a resync would queue now.
type ResyncPreview struct {
	Members int64 `json:"members"`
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
