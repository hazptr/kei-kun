import {
  type AlreadyWritten,
  type Channels,
  CodeAlreadyWritten,
  type Extension,
  type Input,
  MaxPost,
  MaxShort,
  MaxShown,
  MaxTitle,
  PathChannels,
  PathEnd,
  PathExtensions,
  PathPost,
  PathSend,
  PathUpdate,
  PathUpdates,
  type State,
  StateDraft,
  StateEnded,
  StateUp,
  type Status,
  StatusDraft,
  StatusEnded,
  StatusRemoving,
  type Update,
} from "@/api/gen/updates";
import { ApiError } from "@/app/api";
import type { RecordKind } from "@/app/record";
import { t } from "@/app/strings";

// The Status updates section's requests, what a post is made of and the client-side limits its form
// hints at; the server is authoritative on all of it.

const apiBase = "/api/m/updates";
const appBase = "/m/updates";

export const newPath = `${appBase}/new`;

const pages: Readonly<Record<State, string>> = {
  [StateUp]: `${appBase}/up`,
  [StateDraft]: `${appBase}/drafts`,
  [StateEnded]: `${appBase}/ended`,
};

/** The app's path of the list an update of `status` is in. */
export function listOf(status: Status): string {
  switch (status) {
    case StatusDraft:
      return pages[StateDraft];
    case StatusRemoving:
    case StatusEnded:
      return pages[StateEnded];
    default:
      return pages[StateUp];
  }
}

/** The query keys: the lists, the channels, a search of the extensions and one update. */
export const listKey = ["updates", "list"] as const;
export const channelsKey = ["updates", "channels"] as const;
export function extensionsKey(q: string): readonly [string, string, string] {
  return ["updates", "extensions", q];
}
export function updateKey(id: string): readonly [string, string, string] {
  return ["updates", "update", id];
}

export const updatesPath = `${apiBase}${PathUpdates}`;
export const channelsPath = `${apiBase}${PathChannels}`;

/** The path of the list of `state`. */
export function statePath(state: State): string {
  return `${updatesPath}?state=${state}`;
}

/** The path of the extensions `q` finds; the first ones for "". */
export function extensionsPath(q: string): string {
  const path = `${apiBase}${PathExtensions}`;
  return q === "" ? path : `${path}?q=${encodeURIComponent(q)}`;
}

const at = (path: string) => (id: string) => `${apiBase}${path.replace("{id}", id)}`;

/** The paths of an update and of what is done with it. */
export const updatePath = at(PathUpdate);
export const postPath = at(PathPost);
export const sendPath = at(PathSend);
export const endPath = at(PathEnd);

/** Where updates are, for the parts the record pages share; only a draft is deleted. */
export const updates: RecordKind<Update> = {
  listPath: pages[StateDraft],
  listKey,
  key: (u) => updateKey(u.id),
  path: (u) => updatePath(u.id),
};

/** The app's path of an update. */
export function updatePage(id: string): string {
  return `${appBase}/${id}`;
}

/** Whether `id` can name an update: a UUID, as the server writes it. */
export function isUpdateId(id: string): boolean {
  return /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(id);
}

/** An update's fields as the form edits them: the extensions with what they are called. */
export interface Draft extends Omit<Input, "extensions" | "names"> {
  readonly extensions: readonly Extension[];
  readonly names: readonly string[];
}

export function draftOf({ input, extensions }: Update): Draft {
  return { ...input, extensions };
}

/** Whether the fields of `a` and `b` are the same, whatever was done with the post. */
export function sameInput(a: Update, b: Update): boolean {
  return JSON.stringify(a.input) === JSON.stringify(b.input);
}

/** The update a 409 says was written before from the same form; undefined for another error. */
export function writtenBefore(error: unknown): string | undefined {
  return error instanceof ApiError && error.code === CodeAlreadyWritten
    ? (error.data as AlreadyWritten).id
    : undefined;
}

/** `d` as sent. */
export function inputOf(d: Draft): Input {
  return { ...d, extensions: d.extensions.map((x) => x.pkg), names: [...d.names] };
}

/** How many characters `s` has as the server counts them. */
export function characters(s: string): number {
  return [...s.trim()].length;
}

/** The text without the line breaks around it, as it is posted. */
const posted = (text: string) => text.replace(/^\n+|\n+$/g, "");

/** What `d` takes of a post in UTF-16 code units, whatever versions its extensions get; `frame` is
 * Channels.room. */
export function postLength(d: Draft, frame: number): number {
  const line = d.extensions.slice(0, MaxShown).reduce((n, x) => n + x.room, 0);
  return frame + d.title.trim().length + posted(d.text).length + line;
}

/** Whether `d` needs a short answer: hints about something give it. */
function needsShort(d: Draft): boolean {
  return d.extensions.length + d.names.length > 0;
}

/** What `d` lacks to be saved, for next to the button; undefined for nothing. What is over its limit says so at
 * its field. */
export function lacks(d: Draft): string | undefined {
  if (d.title.trim() === "") {
    return t("updates.noTitle");
  }
  if (d.text.trim() === "") {
    return t("updates.noText");
  }
  return needsShort(d) && d.short.trim() === "" ? t("updates.noShort") : undefined;
}

/** Whether `d` may be saved. */
export function draftOk(d: Draft, frame: number): boolean {
  return (
    lacks(d) === undefined &&
    characters(d.title) <= MaxTitle &&
    characters(d.short) <= MaxShort &&
    postLength(d, frame) <= MaxPost
  );
}

/** Why nothing can be posted now; undefined when it can, and while the channels load. */
export function postProblem(channels: Channels | undefined): string | undefined {
  if (channels === undefined) {
    return undefined;
  }
  if (channels.target === null) {
    return t("updates.noChannel");
  }
  const { missing } = channels.target;
  return missing.length === 0
    ? undefined
    : t("updates.missing", { permissions: missing.join(", ") });
}

/** `d` as a post, dated `date`; `word` is the first one of its last line. */
export function postText(d: Draft, word: string, date: string): string {
  const day = `<t:${Math.floor(Date.parse(date) / 1000)}:D>`;
  const versions = d.extensions
    .slice(0, MaxShown)
    .map((x) => x.shown)
    .filter((shown) => shown !== "");
  return `## ${d.title.trim()}\n${posted(d.text)}\n-# ${[`${word} ${day}`, ...versions].join(" · ")}`;
}

/** What the last line of `u`'s post is dated: when it was posted, or changed since; `now` for one without a post. */
export function postDate(u: Update, now: string): string {
  if (u.postedAt === null || u.status === StatusDraft) {
    return now;
  }
  return u.editedAt !== null && Date.parse(u.editedAt) > Date.parse(u.postedAt)
    ? u.editedAt
    : u.postedAt;
}
