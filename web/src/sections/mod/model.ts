import {
  type CaseRow,
  type Cases,
  ChangeEnd,
  ChangeLiftUnknown,
  ChangeNotLifted,
  ChangePermanent,
  MaxFilterIDs,
  PathActiveBans,
  PathActiveTimeouts,
  PathCase,
  PathCaseReason,
  PathCases,
} from "@/api/gen/mod";
import { dayStart, isId, validDay } from "@/app/list";
import type { ListSource } from "@/app/list-data";
import { type MessageId, t } from "@/app/strings";
import type { Offers } from "@/components/post-text/post-text";

// The case list's filters (ADR 0013 §5, §14) as they are in the page's URL, and the requests
// they make.

/** What the reason of a channel's action may hold: a log shows it escaped and Discord's audit log as it
 * is, so one of the server's emoji or a mention would read as its text. */
export const reasonOffers: Offers = { emoji: "standard" };

/** Where the section's API is mounted. */
export const apiBase = "/api/m/mod";

/** The capability of Warn and Note (mod.CapWarn). */
export const capWarn = "mod.warn";

/** The capability of Timeout and Untimeout (mod.CapTimeout). */
export const capTimeout = "mod.timeout";

/** The capability of Kick (mod.CapKick). */
export const capKick = "mod.kick";

/** The capability of the bans and Unban (mod.CapBan). */
export const capBan = "mod.ban";

/** The capability of the honeypot's hits (antispam.CapHits). */
export const capHits = "antispam.hits";

/** What Case.extra holds for a case a honeypot hit opened. */
export const extraHoneypot = "honeypot_message_id";

/** The app's path of the honeypot hit that opened case `n`. */
export function hitPath(n: number): string {
  return `/m/antispam/hits?case=${n}`;
}

/** The actions a case may record (cases.Actions()), in the filter's order, with their labels. */
export const actionLabels: Readonly<Record<string, MessageId>> = {
  warn: "mod.action.warn",
  note: "mod.action.note",
  timeout: "mod.action.timeout",
  untimeout: "mod.action.untimeout",
  kick: "mod.action.kick",
  ban: "mod.action.ban",
  tempban: "mod.action.tempban",
  unban: "mod.action.unban",
  softban: "mod.action.softban",
};

/** Where a case may come from (cases.Sources()), with their labels. */
export const sourceLabels: Readonly<Record<string, MessageId>> = {
  bot: "mod.source.bot",
  antispam: "mod.source.antispam",
  audit: "mod.source.audit",
  dashboard: "mod.source.dashboard",
  expiry: "mod.source.expiry",
};

/** What became of a case's DM. */
export const dmLabels: Readonly<Record<string, MessageId>> = {
  pending: "mod.dm.pending",
  sent: "mod.dm.sent",
  failed: "mod.dm.failed",
  off: "mod.dm.off",
  skipped: "mod.dm.skipped",
};

/** What an action did beside what it says (ActionResult.change). */
export const changeLabels: Readonly<Record<string, MessageId>> = {
  [ChangeEnd]: "mod.endChanged",
  [ChangePermanent]: "mod.wasTemporary",
  [ChangeNotLifted]: "mod.notLifted",
  [ChangeLiftUnknown]: "mod.liftUnknown",
};

/** How a temporary ban ended (Ended.how). */
export const endLabels: Readonly<Record<string, MessageId>> = {
  over: "mod.end.over",
  lifted: "mod.end.lifted",
  changed: "mod.end.changed",
  permanent: "mod.end.permanent",
};

/** The label of `value` in `labels`, else the value as it is (a value newer than this build). */
export function labelOf(labels: Readonly<Record<string, MessageId>>, value: string): string {
  const id = Object.hasOwn(labels, value) ? labels[value] : undefined;
  return id === undefined ? value : t(id);
}

/** The list's filters as they are in the URL. */
export interface CaseFilters {
  readonly members: readonly string[]; // user IDs
  readonly moderators: readonly string[];
  readonly actions: readonly string[];
  readonly sources: readonly string[];
  readonly active: boolean;
  readonly from: string; // YYYY-MM-DD, a local day
  readonly to: string; // YYYY-MM-DD, through the end of that day
  readonly q: string;
}

export const noFilters: CaseFilters = {
  members: [],
  moderators: [],
  actions: [],
  sources: [],
  active: false,
  from: "",
  to: "",
  q: "",
};

/** At most how many characters `q` may have (webapi.MaxText). */
export const maxQuery = 100;

/** The days a short search may span with no member (cases.MaxShortTextRange). */
const shortRangeDays = 90;

/** The filters in `params`; values that aren't valid are left out, repeats dropped, at most
 * MaxFilterIDs people of each kind. */
export function caseFilters(params: URLSearchParams): CaseFilters {
  const set = (name: string, ok: (v: string) => boolean) => [
    ...new Set(params.getAll(name).filter(ok)),
  ];
  const ids = (name: string) => set(name, isId).slice(0, MaxFilterIDs);
  const day = (name: string) => {
    const v = params.get(name) ?? "";
    return validDay(v) ? v : "";
  };
  const q = (params.get("q") ?? "").trim();
  return {
    members: ids("member"),
    moderators: ids("moderator"),
    actions: set("action", (v) => Object.hasOwn(actionLabels, v)),
    sources: set("source", (v) => Object.hasOwn(sourceLabels, v)),
    active: params.get("active") === "true",
    from: day("from"),
    to: day("to"),
    q: [...q].length <= maxQuery ? q : "",
  };
}

/** The filters as query parameters, each day written by `day` (`end`: the To day). */
function toParams(f: CaseFilters, day: (d: string, end: boolean) => string): URLSearchParams {
  const p = new URLSearchParams();
  const sets: [string, readonly string[]][] = [
    ["member", f.members],
    ["moderator", f.moderators],
    ["action", f.actions],
    ["source", f.sources],
  ];
  for (const [name, values] of sets) {
    for (const v of values) {
      p.append(name, v);
    }
  }
  if (f.active) {
    p.set("active", "true");
  }
  if (f.from !== "") {
    p.set("from", day(f.from, false));
  }
  if (f.to !== "") {
    p.set("to", day(f.to, true));
  }
  if (f.q !== "") {
    p.set("q", f.q);
  }
  return p;
}

/** The URL's search for the filters. */
export function filterSearch(f: CaseFilters): URLSearchParams {
  return toParams(f, (d) => d);
}

/** Whether From is after To: no day is in the range. */
export function badRange(f: CaseFilters): boolean {
  return f.from !== "" && f.to !== "" && f.from > f.to;
}

/**
 * Whether the search is short and can't be answered (the server's query_short): no run of 3
 * letters or digits, no member, and not both From and To at most 90 days apart.
 */
export function shortQuery(f: CaseFilters): boolean {
  if (f.q === "" || /[\p{L}\p{Nd}]{3}/u.test(f.q) || f.members.length > 0) {
    return false;
  }
  if (f.from === "" || f.to === "") {
    return true;
  }
  const span = Date.parse(dayStart(f.to, 1)) - Date.parse(dayStart(f.from));
  return span > shortRangeDays * 86_400_000;
}

/** The cases at `path` (casesQuery) as a list. */
export function caseList(path: string): ListSource<CaseRow, Cases> {
  return { key: ["mod", "cases", path], path, id: (c) => c.number };
}

/** GET /cases's path and query for the filters: "To" includes its whole day. */
export function casesQuery(f: CaseFilters): string {
  const s = toParams(f, (d, end) => dayStart(d, end ? 1 : 0)).toString();
  return s === "" ? `${apiBase}${PathCases}` : `${apiBase}${PathCases}?${s}`;
}

/** What every list of what is active is under: the Active page's and the member page's. */
export const activeKey = ["mod", "active"] as const;

/** GET /active/timeouts's and /active/bans's paths, of one person when given. */
export const timeoutsPath = (member?: string) => activePath(PathActiveTimeouts, member);
export const bansPath = (member?: string) => activePath(PathActiveBans, member);

function activePath(path: string, member: string | undefined): string {
  const query = member === undefined ? "" : `?member=${encodeURIComponent(member)}`;
  return `${apiBase}${path}${query}`;
}

/** GET /cases/{n}'s path. */
export function caseQuery(n: number): string {
  return `${apiBase}${PathCase.replace("{n}", String(n))}`;
}

/** The query key of case `n`. */
export function caseKey(n: number): readonly [string, string, number] {
  return ["mod", "case", n];
}

/** PATCH /cases/{n}/reason's path. */
export function reasonPath(n: number): string {
  return `${apiBase}${PathCaseReason.replace("{n}", String(n))}`;
}

/** The path of an action about a person: `path` is its route, /members/{user}/<action>. */
export function memberActionPath(path: string, userId: string): string {
  return `${apiBase}${path.replace("{user}", encodeURIComponent(userId))}`;
}

/** The app's path of case `n`. */
export function casePath(n: number): string {
  return `/m/mod/cases/${n}`;
}

/** A case number from the URL: a positive whole number, else undefined. */
export function caseNumber(s: string | undefined): number | undefined {
  if (s === undefined || !/^[1-9]\d{0,9}$/.test(s)) {
    return undefined;
  }
  const n = Number(s);
  return n <= 2_147_483_647 ? n : undefined;
}

/** The app's path of the case list, filtered. */
export function casesPath(f: Partial<CaseFilters> = {}): string {
  const s = filterSearch({ ...noFilters, ...f }).toString();
  return s === "" ? "/m/mod/cases" : `/m/mod/cases?${s}`;
}
