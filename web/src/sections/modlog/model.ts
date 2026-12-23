import {
  type Channel,
  DefaultRangeDays,
  KindDeleted,
  KindEdited,
  MaxFilterIDs,
  MaxTextRangeDays,
  type MemberEvent,
  type MessageEntry,
  type MessageFile,
  type Messages,
  PathChannels,
  PathMessages,
  PathPerson,
  type Profile,
} from "@/api/gen/modlog";
import type { Person } from "@/api/gen/people";
import type { Page } from "@/api/gen/webapi";
import { newer } from "@/app/form-base";
import { dayStart, isId, validDay } from "@/app/list";
import type { ListSource } from "@/app/list-data";

// The Messages page's model (ADR 0013 §6, §14): its filters as the URL holds them and as the API
// takes them, the chat layout's grouping, mentions named, and what an attachment can show.

const base = "/api/m/modlog";
export const messagesPath = `${base}${PathMessages}`;
export const channelsPath = `${base}${PathChannels}`;
export const channelsKey = ["modlog", "channels"] as const;
/** The app's path of the Messages page. */
export const messagesRoute = "/m/modlog/messages";
/** The messages at `path` (messagesQuery) as a list. */
export function messageList(path: string): ListSource<MessageEntry, Messages> {
  return {
    key: ["modlog", "messages", path],
    path,
    // A default range starts later with every answer: to the hour, the same page reads the same.
    read: (m: Messages) => ({ ...m, from: m.from.replace(/:\d\d:\d\d(\.\d+)?/, ":00:00") }),
    id: (e) => e.id,
  };
}

/** A person's profile as the list of their member history. */
export interface ProfilePage extends Profile, Page<MemberEvent> {}

/** A person's member history, newest first. */
export function profileList(id: string): ListSource<MemberEvent, ProfilePage> {
  return {
    key: ["modlog", "person", id],
    path: profilePath(id),
    read: (p: Profile) => ({ ...p, ...p.events }),
    id: (e) => e.id,
    // An audit entry's event has the entry's time, earlier than when it was recorded.
    newer: (a, b) => (a.at === b.at ? a.id > b.id : newer(a.at, b.at)),
  };
}

/** GET /people/{id}'s path. */
export function profilePath(id: string): string {
  return `${base}${PathPerson.replace("{id}", id)}`;
}

export type Kind = "" | typeof KindDeleted | typeof KindEdited;

/** The filters as they are in the page's URL. */
export interface MessageFilters {
  readonly q: string;
  readonly kind: Kind;
  readonly authors: readonly string[]; // user IDs
  readonly channels: readonly string[]; // channel IDs: a channel includes its threads
  readonly from: string; // YYYY-MM-DD, a local day
  readonly to: string; // YYYY-MM-DD, through the end of that day
  readonly message: string; // one message's rows
}

export const noFilters: MessageFilters = {
  q: "",
  kind: "",
  authors: [],
  channels: [],
  from: "",
  to: "",
  message: "",
};

function ids(params: URLSearchParams, name: string): string[] {
  return [...new Set(params.getAll(name).filter(isId))].slice(0, MaxFilterIDs);
}

/** The filters in `params`; values that aren't valid are left out. */
export function messageFilters(params: URLSearchParams): MessageFilters {
  const one = (name: string, ok: (v: string) => boolean) => {
    const v = params.get(name) ?? "";
    return ok(v) ? v : "";
  };
  const kind = params.get("kind");
  return {
    q: (params.get("q") ?? "").trim().slice(0, 100),
    kind: kind === KindDeleted || kind === KindEdited ? kind : "",
    authors: ids(params, "author"),
    channels: ids(params, "channel"),
    from: one("from", validDay),
    to: one("to", validDay),
    message: one("message", isId),
  };
}

/** The URL's search for the filters. */
export function filterSearch(f: MessageFilters): URLSearchParams {
  const q = new URLSearchParams();
  if (f.q !== "") {
    q.set("q", f.q);
  }
  if (f.kind !== "") {
    q.set("kind", f.kind);
  }
  for (const a of f.authors) {
    q.append("author", a);
  }
  for (const c of f.channels) {
    q.append("channel", c);
  }
  if (f.from !== "") {
    q.set("from", f.from);
  }
  if (f.to !== "") {
    q.set("to", f.to);
  }
  if (f.message !== "") {
    q.set("message", f.message);
  }
  return q;
}

/** GET /messages' path for the filters: "To" includes its whole day. */
export function messagesQuery(f: MessageFilters): string {
  const q = new URLSearchParams();
  for (const a of f.authors) {
    q.append("author", a);
  }
  for (const c of f.channels) {
    q.append("channel", c);
  }
  if (f.kind !== "") {
    q.set("kind", f.kind);
  }
  if (f.from !== "") {
    q.set("from", dayStart(f.from));
  }
  if (f.to !== "") {
    q.set("to", dayStart(f.to, 1));
  }
  if (f.q !== "") {
    q.set("q", f.q);
  }
  if (f.message !== "") {
    q.set("message", f.message);
  }
  const s = q.toString();
  return s === "" ? messagesPath : `${messagesPath}?${s}`;
}

/** Whether From is after To: no day is in the range. */
export function badRange(f: MessageFilters): boolean {
  return f.from !== "" && f.to !== "" && f.from > f.to;
}

const dayMs = 86_400_000;

/**
 * Whether a text search's range is longer than the server takes (MaxTextRangeDays): From to the
 * end of To, or to `now` without To. Without From the range is the default week.
 */
export function textRangeTooLong(f: MessageFilters, now = Date.now()): boolean {
  if (f.q === "" || f.from === "") {
    return false;
  }
  const end = f.to === "" ? now : Date.parse(dayStart(f.to, 1));
  return end - Date.parse(dayStart(f.from)) > MaxTextRangeDays * dayMs;
}

/** The local day of a time, YYYY-MM-DD. */
export function localDay(iso: string): string {
  const d = new Date(iso);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

/** Consecutive entries of one author: one header, newest first. */
export interface Group {
  readonly authorId: string | null;
  readonly entries: readonly MessageEntry[];
}

/** One day's groups, under a divider. */
export interface Day {
  readonly day: string; // YYYY-MM-DD, local
  readonly groups: readonly Group[];
}

/** How far apart two entries of one author may be and still share a header. */
export const groupGapMs = 7 * 60_000;

/**
 * The chat layout of `items` (newest first): a day per local date, and in it consecutive entries
 * of one author no more than groupGapMs apart under one header. Entries without an author (a
 * delete of a message not cached) stand alone: they may be anyone's.
 */
export function groupEntries(items: readonly MessageEntry[]): Day[] {
  const days: { day: string; groups: { authorId: string | null; entries: MessageEntry[] }[] }[] =
    [];
  let prev: MessageEntry | undefined;
  for (const e of items) {
    const day = localDay(e.at);
    let current = days.at(-1);
    if (current === undefined || current.day !== day) {
      current = { day, groups: [] };
      days.push(current);
      prev = undefined;
    }
    const group = current.groups.at(-1);
    if (
      group !== undefined &&
      prev !== undefined &&
      e.authorId !== null &&
      e.authorId === group.authorId &&
      Math.abs(Date.parse(prev.at) - Date.parse(e.at)) <= groupGapMs
    ) {
      group.entries.push(e);
    } else {
      current.groups.push({ authorId: e.authorId, entries: [e] });
    }
    prev = e;
  }
  return days;
}

/**
 * A key per run of entries (a group, a day) that stays with the run: the one an entry of it had
 * (`was`, by entry ID), else one made from its first entry's ID. Rows come in at both ends of a run.
 */
export function runKeys(
  runs: readonly (readonly MessageEntry[])[],
  was: ReadonlyMap<number, number>,
): Map<number, number> {
  const used = new Set<number>();
  const keys = new Map<number, number>();
  for (const run of runs) {
    const had = run.map((e) => was.get(e.id)).find((k) => k !== undefined && !used.has(k));
    // Negative where a run before has the ID as its key.
    const first = run[0]?.id ?? 0;
    const key = had ?? (used.has(first) ? -first : first);
    used.add(key);
    for (const e of run) {
      keys.set(e.id, key);
    }
  }
  return keys;
}

/** What names the people, channels and threads on the page, and mentions in its text. */
export interface Names {
  readonly people: Readonly<Record<string, Person>>;
  readonly channels: ReadonlyMap<string, Channel>;
  readonly threads: Readonly<Record<string, string>>;
}

/**
 * The text as Discord shows it, for mentions this page can name: `<@id>` as @name, `<#id>` as
 * #name, a custom emoji as :name:. Others stay as written.
 */
export function displayText(text: string, names: Names): string {
  return text
    .replace(/<@!?(\d{1,20})>/g, (whole, id: string) => {
      const name = names.people[id]?.name ?? "";
      return name === "" ? whole : `@${name}`;
    })
    .replace(/<#(\d{1,20})>/g, (whole, id: string) => {
      const c = names.channels.get(id);
      return c === undefined ? whole : `#${c.name}`;
    })
    .replace(/<a?:(\w{1,32}):\d{1,20}>/g, ":$1:");
}

const cdnHost = "cdn.discordapp.com";

/** Whether `url` is on Discord's CDN over https: the one image host the CSP allows. */
export function onCdn(url: string): boolean {
  try {
    const u = new URL(url);
    return u.protocol === "https:" && u.hostname === cdnHost && u.port === "";
  } catch {
    return false;
  }
}

/** What an attachment shows: a preview, a link, or its name and Expired. */
export type FileView = "image" | "file" | "expired";

/**
 * The view of `f` at `now`: expired once its link's expiry has passed or its image failed to load
 * (Discord expired or removed it early); an image on the CDN previews (the CSP's one image host);
 * anything else links.
 */
export function fileView(f: MessageFile, now: number, failed: boolean): FileView {
  if (failed) {
    return "expired";
  }
  if (f.expiresAt !== null) {
    const at = Date.parse(f.expiresAt);
    if (!Number.isNaN(at) && at <= now) {
      return "expired";
    }
  }
  return f.contentType.startsWith("image/") && onCdn(f.url) ? "image" : "file";
}

const sizeUnits = ["byte", "kilobyte", "megabyte", "gigabyte"] as const;

/** A file size in the viewer's locale: "240 kB", "4.2 MB". */
export function fileSize(bytes: number): string {
  let v = Math.max(0, bytes);
  let i = 0;
  while (v >= 1000 && i < sizeUnits.length - 1) {
    v /= 1000;
    i++;
  }
  return new Intl.NumberFormat(undefined, {
    style: "unit",
    unit: sizeUnits[i],
    unitDisplay: "short",
    maximumFractionDigits: i === 0 ? 0 : 1,
  }).format(v);
}

/** A run of text, and whether it matches the search. */
export interface Marked {
  readonly text: string;
  readonly match: boolean;
}

/**
 * `text` split at the matches of `q`, in any case as the server's ILIKE finds them (simple case
 * folding, so lengths never change); one unmatched run without a `q`.
 */
export function markMatches(text: string, q: string): Marked[] {
  if (q === "" || text === "") {
    return text === "" ? [] : [{ text, match: false }];
  }
  const re = new RegExp(q.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"), "giu");
  const out: Marked[] = [];
  let last = 0;
  for (const m of text.matchAll(re)) {
    const at = m.index;
    if (at > last) {
      out.push({ text: text.slice(last, at), match: false });
    }
    out.push({ text: m[0], match: true });
    last = at + m[0].length;
  }
  if (last < text.length) {
    out.push({ text: text.slice(last), match: false });
  }
  return out;
}

/** Whether `text` holds `q` in any case. */
export function hasMatch(text: string, q: string): boolean {
  return q !== "" && markMatches(text, q).some((m) => m.match);
}

/**
 * The days a list without From covers, from the page's `from` (the default week, or the retention
 * when shorter) to `now`, rounded; DefaultRangeDays before the first page answers.
 */
export function rangeDays(from: string | undefined, now = Date.now()): number {
  const at = from === undefined ? Number.NaN : Date.parse(from);
  if (Number.isNaN(at)) {
    return DefaultRangeDays;
  }
  return Math.max(1, Math.round((now - at) / dayMs));
}

/** Whether a text is long enough to start collapsed. */
export function longText(text: string): boolean {
  return text.length > 700 || text.split("\n").length > 12;
}

/** Whether `url` may be linked: https only. */
export function linkable(url: string): boolean {
  try {
    return new URL(url).protocol === "https:";
  } catch {
    return false;
  }
}
