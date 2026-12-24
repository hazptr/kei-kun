import {
  CardAurora,
  type CardBackground,
  CardCustom,
  CardGlow,
  CardPlain,
  CardRings,
  CardWaves,
  type ImportReport,
  MapLevels,
  MaxImportFile,
  MaxRewardLevel,
  MaxXPAmount,
  type Outbox,
  PathCardImage,
  PathCardPreview,
  PathCards,
  PathImport,
  PathImportDryRun,
  PathLeaderboard,
  PathMember,
  PathMemberXP,
  PathResync,
  PathReward,
  PathRewards,
  type Rewards,
  SyncsFeatureOff,
  XPAdd,
  type XPOp,
  XPRemove,
  XPSet,
} from "@/api/gen/levels";

// The levels section's requests and the client-side checks its form hints at; the server is
// authoritative on both.

/** Where the section's API is mounted. */
export const apiBase = "/api/m/levels";

/** The query key of the leaderboard. */
export const boardKey = ["levels", "leaderboard"] as const;

/** GET /leaderboard's path for a search. */
export function boardQuery(q: string): string {
  const path = `${apiBase}${PathLeaderboard}`;
  return q === "" ? path : `${path}?${new URLSearchParams({ q }).toString()}`;
}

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

/** The capability that changes members' XP (levels.xp). */
export const capXP = "levels.xp";

/** The query key of a member's levels. */
export function memberKey(id: string) {
  return ["levels", "member", id] as const;
}

/** GET /members/{user}'s path. */
export function memberLevelsPath(id: string): string {
  return `${apiBase}${PathMember.replace("{user}", encodeURIComponent(id))}`;
}

/** POST /members/{user}/xp's path. */
export function memberXPPath(id: string): string {
  return `${apiBase}${PathMemberXP.replace("{user}", encodeURIComponent(id))}`;
}

/** The XP changes, in the order offered. */
export const xpOps: readonly XPOp[] = [XPAdd, XPRemove, XPSet];

/** The amount typed for a change: a whole number the change takes, else undefined. */
export function amountOf(op: XPOp, s: string): number | undefined {
  const v = s.trim();
  if (!/^\d{1,10}$/.test(v)) {
    return undefined;
  }
  const n = Number(v);
  return n >= (op === XPSet ? 0 : 1) && n <= MaxXPAmount ? n : undefined;
}

/** The query key of the members a resync would queue (GET /resync). */
export const resyncKey = ["levels", "resync"] as const;

/** GET and POST /resync's path. */
export const resyncPath = `${apiBase}${PathResync}`;

/** How often the page reloads the rewards while syncs are due, to show them draining. */
export const outboxPollMs = 3000;

/** Whether rolesync works through the outbox: syncs due, in a feature that runs. */
export function draining(r: Rewards): boolean {
  return r.outbox.due > 0 && r.syncs !== SyncsFeatureOff;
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

/** The query key of the import that runs and the last one (GET /import). */
export const importKey = ["levels", "import"] as const;

/** How often the import's state is read while one runs or the members who left aren't marked yet. */
export const importPollMs = 5_000;

/** How many rewards differ between Amari and here. */
export function rewardsDiffer(rewards: ImportReport["rewards"]): number {
  return rewards.filter((r) => compareReward(r.amari, r.ours) !== "match").length;
}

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

/** The capability that changes how the cards look (levels.cards). */
export const capCards = "levels.cards";

/** The query key of the cards' look. */
export const cardsKey = ["levels", "cards"] as const;

/** GET and POST /cards's path, and the uploaded background's (POST, DELETE). */
export const cardsPath = `${apiBase}${PathCards}`;
export const cardImagePath = `${apiBase}${PathCardImage}`;

/** The backgrounds, in the order offered. */
export const cardBackgrounds: readonly CardBackground[] = [
  CardGlow,
  CardAurora,
  CardWaves,
  CardRings,
  CardPlain,
  CardCustom,
];

/** How long the look must stay unchanged before the previews are drawn again. */
export const previewDelayMs = 250;

/** The colour typed, as #rrggbb; undefined when it isn't one. */
export function accentOf(s: string): string | undefined {
  const m = /^#?([0-9a-f]{6})$/i.exec(s.trim());
  return m?.[1] === undefined ? undefined : `#${m[1].toLowerCase()}`;
}

/** The upload form of a background. */
export function cardImageBody(file: File): FormData {
  const form = new FormData();
  form.set("file", file);
  return form;
}

/** GET /cards/preview: a card (CardRank, CardBoard) in a look. */
export function cardPreviewUrl(
  card: string,
  accent: string,
  background: CardBackground,
  rev: number,
): string {
  const q = new URLSearchParams({ card, accent, background, rev: String(rev) });
  return `${apiBase}${PathCardPreview}?${q.toString()}`;
}

/** The settings of the levels group edited on the Rewards tab. */
export const rewardSettings: readonly string[] = ["reward_roles", "reward_mode"];
