import {
  MaxRewardLevel,
  type Outbox,
  PathResync,
  PathReward,
  PathRewards,
  type Rewards,
  SyncsOff,
} from "@/api/gen/levels";

// The levels section's requests and the client-side checks its form hints at; the server is
// authoritative on both.

/** Where the section's API is mounted. */
export const apiBase = "/api/m/levels";

/** The app's path of the Rewards page. */
export const rewardsPage = "/m/levels/rewards";

/** The capability that adds and removes rewards (levels.rewards; Manage Roles required). */
export const capRewards = "levels.rewards";

/** The query key of the rewards. */
export const rewardsKey = ["levels", "rewards"] as const;

/** GET and POST /rewards's path. */
export const rewardsPath = `${apiBase}${PathRewards}`;

/** DELETE /rewards/{role}'s path. */
export function rewardPath(role: string): string {
  return `${apiBase}${PathReward.replace("{role}", encodeURIComponent(role))}`;
}

/** The query key of the members a resync would queue (GET /resync). */
export const resyncKey = ["levels", "resync"] as const;

/** GET and POST /resync's path. */
export const resyncPath = `${apiBase}${PathResync}`;

/** How often the page reloads the rewards while syncs are due and not off, to show them draining. */
export const outboxPollMs = 3000;

/** Whether rolesync works through the outbox: syncs due, and syncs not off. */
export function draining(r: Rewards): boolean {
  return r.outbox.due > 0 && r.syncs !== SyncsOff;
}

/** How many role syncs wait. */
export function waiting(o: Outbox): number {
  return o.due + o.retrying;
}

/** The level typed in the form: a whole number 1 to MaxRewardLevel, else undefined. */
export function levelOf(s: string): number | undefined {
  const v = s.trim();
  if (!/^\d{1,4}$/.test(v)) {
    return undefined;
  }
  const n = Number(v);
  return n >= 1 && n <= MaxRewardLevel ? n : undefined;
}

/** A role colour (RGB) as CSS; undefined for none (0). */
export function roleColor(color: number): string | undefined {
  return color === 0 ? undefined : `#${color.toString(16).padStart(6, "0")}`;
}
