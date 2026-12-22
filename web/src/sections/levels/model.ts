import {
  MapLevels,
  MaxImportFile,
  MaxRewardLevel,
  type Outbox,
  PathImport,
  PathImportDryRun,
  PathResync,
  PathReward,
  PathRewards,
  type Rewards,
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

/** How often the page reloads the rewards while syncs are due, to show them draining. */
export const outboxPollMs = 3000;

/** Whether rolesync works through the outbox: syncs due. */
export function draining(r: Rewards): boolean {
  return r.outbox.due > 0;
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

/** The app's path of the Import page. */
export const importPage = "/m/levels/import";

/** The capability that runs the Amari import (levels.import). */
export const capImport = "levels.import";

/** POST /import/dry-run's and POST /import's paths. */
export const importDryRunPath = `${apiBase}${PathImportDryRun}`;
export const importPath = `${apiBase}${PathImport}`;

/** The import's choices besides the file. */
export interface ImportChoices {
  readonly map: string;
  readonly replace: boolean;
  readonly allowIncomplete: boolean;
}

/** The choices a fresh page starts with. */
export const defaultChoices: ImportChoices = {
  map: MapLevels,
  replace: false,
  allowIncomplete: false,
};

/** The upload form of the dry run and the import. */
export function importBody(file: File, c: ImportChoices): FormData {
  const form = new FormData();
  form.set("file", file);
  form.set("map", c.map);
  form.set("replace", String(c.replace));
  form.set("allowIncomplete", String(c.allowIncomplete));
  return form;
}

/** Whether a file is over the import's limit. */
export function tooLarge(file: File): boolean {
  return file.size > MaxImportFile;
}

/** The import's limit in MiB, for the refusal. */
export const maxImportMiB = MaxImportFile / (1 << 20);

/** How a reward compares between Amari and here. */
export type RewardCompare = "match" | "differs" | "missing" | "extra";

/** A reward row's comparison: Amari's level against ours (0: none). */
export function compareReward(amari: number, ours: number): RewardCompare {
  if (amari === 0) {
    return "extra";
  }
  if (ours === 0) {
    return "missing";
  }
  return amari === ours ? "match" : "differs";
}
