import {
  type AddEmoji,
  DefaultVoteDays,
  type Emoji,
  type List,
  MaxCandidates,
  MaxDelete,
  MaxEmojiRoles,
  MaxImage,
  MaxName,
  MinName,
  PathDecline,
  PathDelete,
  PathEmoji,
  PathResolve,
  PathRoles,
  PathSearch,
  PathSuggestion,
  PathSuggestionAdd,
  PathSuggestionImage,
  PathSuggestions,
  PathUpload,
  PathVoteStop,
  PathVotes,
  type Period,
  PeriodAll,
  PeriodDay,
  PeriodMonth,
  PeriodWeek,
  type Suggestion,
  UseDays,
} from "@/api/gen/emoji";
import type { MessageId } from "@/app/strings";

// The emoji section's requests and the client-side checks its forms hint at; the server is
// authoritative on both.

/** Where the section's API is mounted. */
export const apiBase = "/api/m/emoji";

/** The query key of the server's emoji. */
export const listKey = ["emoji", "list"] as const;

/** GET /emoji (the list) and POST /emoji (an add)'s path. */
export const emojiPath = `${apiBase}${PathEmoji}`;

/** POST /emoji/resolve's path. */
export const resolvePath = `${apiBase}${PathResolve}`;

/** POST /emoji/upload's path. */
export const uploadPath = `${apiBase}${PathUpload}`;

/** The hot list's periods, in the selector's order, with their labels. */
export const periods: readonly (readonly [Period, MessageId])[] = [
  [PeriodDay, "emoji.periodDay"],
  [PeriodWeek, "emoji.periodWeek"],
  [PeriodMonth, "emoji.periodMonth"],
  [PeriodAll, "emoji.periodAll"],
];

/** White space as the bot's query folding counts it (Go's unicode.IsSpace). */
const blank = /^[\t\n\v\f\r \u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]*$/u;

/** Whether a search shows the hot list: its query is white space only, as the bot folds it. */
export function isHot(query: string): boolean {
  return blank.test(query);
}

/**
 * GET /emoji/search's path for a query and a page; with an empty query, the hot list for the
 * period (the server refuses a period with a query).
 */
export function searchPath(query: string, page: number, period: Period): string {
  const params = new URLSearchParams({ q: query, page: String(page) });
  if (isHot(query)) {
    params.set("period", period);
  }
  return `${apiBase}${PathSearch}?${params.toString()}`;
}

/** The query key of a 7TV search page; the period only for the hot list. */
export function searchKey(query: string, page: number, period: Period) {
  return ["emoji", "search", query, page, isHot(query) ? period : null] as const;
}

/** A server emoji with how often it was used in the last days, and whether it is too new for all of them. */
export interface UsedEmoji extends Emoji {
  readonly uses: number;
  readonly fresh: boolean;
}

/** The orders of the server's emoji, with their labels. */
export const sorts = [
  ["name", "emoji.sortName"],
  ["most", "emoji.sortMost"],
  ["least", "emoji.sortLeast"],
] as const satisfies readonly (readonly [string, MessageId])[];

export type Sort = (typeof sorts)[number][0];

/** The list's emoji in the order `by`, those used as often by name. */
export function usedEmoji(list: List, by: Sort, now: number): readonly UsedEmoji[] {
  const newest = now - UseDays * 24 * 60 * 60 * 1000;
  const all = list.emoji.map((e) => ({
    ...e,
    uses: list.uses[e.id] ?? 0,
    fresh: Date.parse(e.createdAt) > newest,
  }));
  if (by === "name") {
    return all;
  }
  return all.sort((a, b) => (by === "most" ? b.uses - a.uses : a.uses - b.uses));
}

/** The emoji in the order of `ids`, those it lacks at the end. */
export function inOrder(emoji: readonly UsedEmoji[], ids: readonly string[]): readonly UsedEmoji[] {
  const place = new Map(ids.map((id, i) => [id, i]));
  const at = (e: UsedEmoji) => place.get(e.id) ?? ids.length;
  return [...emoji].sort((a, b) => at(a) - at(b));
}

/** Bytes in KiB, rounded up, as the bot counts them. */
export function kib(bytes: number): number {
  return Math.ceil(bytes / 1024);
}

/** The image types the file picker offers; the server decides by the bytes. */
export const imageTypes = "image/png,image/jpeg,image/gif,image/webp,image/avif";

const namePattern = new RegExp(`^[A-Za-z0-9_]{${MinName},${MaxName}}$`);

/** Whether a name is one Discord takes: 2–32 letters, digits or _. */
export function validName(name: string): boolean {
  return namePattern.test(name);
}

/** The name a file suggests: its name without the extension, other characters dropped. */
export function fileName(file: string): string {
  const dot = file.lastIndexOf(".");
  const stem = dot > 0 ? file.slice(0, dot) : file;
  return stem.replace(/[^A-Za-z0-9_]/g, "").slice(0, MaxName);
}

/** Whether a file is past the size Discord takes. */
export function tooLarge(size: number): boolean {
  return size > MaxImage;
}

/** The limit in KiB, for the refusal. */
export const maxImageKiB = MaxImage / 1024;

/** A server emoji's image on Discord's CDN, animated when it is. */
export function emojiImage(id: string, animated: boolean): string {
  const base = `https://cdn.discordapp.com/emojis/${encodeURIComponent(id)}.webp?size=64`;
  return animated ? `${base}&animated=true` : base;
}

/** POST /emoji's body for a candidate (a source and its ref) under a name. */
export function addBody(source: string, ref: string, name: string): AddEmoji {
  return { source, ref, name };
}

/** POST /emoji/upload's multipart body. */
export function uploadBody(name: string, file: File): FormData {
  const form = new FormData();
  form.set("name", name);
  form.set("file", file);
  return form;
}

/** A pause's end as the viewer's clock shows it: "14:05:09"; "" when it doesn't parse. */
export function pauseTime(iso: string): string {
  const v = Date.parse(iso);
  if (Number.isNaN(v)) {
    return "";
  }
  return new Date(v).toLocaleTimeString(undefined, {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

/** PATCH /emoji/{id}'s path. */
export function editPath(id: string): string {
  return `${apiBase}${PathEmoji}/${encodeURIComponent(id)}`;
}

/** POST /emoji/delete's path. */
export const deletePath = `${apiBase}${PathDelete}`;

/** GET /emoji/roles's path. */
export const rolesPath = `${apiBase}${PathRoles}`;

/** The query key of the roles an emoji's roles may add. */
export const rolesKey = ["emoji", "roles"] as const;

/** The query key of the members' suggestions. */
export const suggestionsKey = ["emoji", "suggestions"] as const;

/** GET /suggestions's path. */
export const suggestionsPath = `${apiBase}${PathSuggestions}`;

/** DELETE /suggestions/{id}'s path. */
export function suggestionPath(id: number): string {
  return `${apiBase}${PathSuggestion.replace("{id}", String(id))}`;
}

/** A suggestion's image, through the bot. */
export function suggestionImage({ id, hash }: Pick<Suggestion, "id" | "hash">): string {
  return `${apiBase}${PathSuggestionImage.replace("{id}", String(id)).replace("{hash}", hash)}`;
}

/** POST /suggestions/{id}/add's path. */
export function winnerPath(id: number): string {
  return `${apiBase}${PathSuggestionAdd.replace("{id}", String(id))}`;
}

/** POST /suggestions/decline's path. */
export const declinePath = `${apiBase}${PathDecline}`;

/** POST /votes's path. */
export const votesPath = `${apiBase}${PathVotes}`;

/** POST /votes/{id}/stop's path. */
export function stopPath(id: number): string {
  return `${apiBase}${PathVoteStop.replace("{id}", String(id))}`;
}

/** How many suggestions a vote takes. */
export const maxCandidates = MaxCandidates;

/** How long a vote may run, in days, with the labels. */
export const voteDays: readonly (readonly [number, MessageId])[] = [
  [1, "emoji.oneDay"],
  [DefaultVoteDays, "emoji.threeDays"],
  [7, "emoji.sevenDays"],
];

/** Where the vote channel is set. */
export const voteSetting = "/m/emoji/settings#vote_channel";

/** How many emoji one delete takes. */
export const maxDelete = MaxDelete;

/** How many roles an emoji may hold: MaxEmojiRoles, or as many as it held when that is more. */
export function rolesFit(roles: readonly string[], held: readonly string[]): boolean {
  return roles.length <= Math.max(MaxEmojiRoles, held.length);
}

/** An emoji's image on Discord's CDN at 128 px, animated when it is: Open image. */
export function openImageUrl(id: string, animated: boolean): string {
  const base = `https://cdn.discordapp.com/emojis/${encodeURIComponent(id)}.webp?size=128`;
  return animated ? `${base}&animated=true` : base;
}
