import {
  type CommentState,
  type Entry,
  type Filings,
  PathBlock,
  PathBlocks,
  PathButton,
  PathClose,
  PathFiling,
  PathFilings,
  PathRemove,
  PathRetry,
  type Stage,
  StageFailed,
  StageFiled,
  StageWaiting,
} from "@/api/gen/filing";
import { isId } from "@/app/list";
import type { ListSource } from "@/app/list-data";
import type { MessageId } from "@/app/strings";
import { base } from "./model";

// What members filed and who may not file: the requests, and the list's filters as they are in the
// page's URL (ADR 0026 §13).

/** The capability of filings, their actions and blocks. */
export const capFiling = "github.filing";

export const buttonPath = `${base}${PathButton}`;
export const blocksPath = `${base}${PathBlocks}`;
const filingsPath = `${base}${PathFilings}`;

export const filingsKey = ["github", "filings"] as const;
export const blocksKey = ["github", "blocks"] as const;

/** Whether `user` is blocked. */
export function blockOfKey(user: string) {
  return [...blocksKey, "of", user] as const;
}
export function blockOfPath(user: string): string {
  return `${blocksPath}?user=${user}`;
}

/** DELETE's path of `user`'s block. */
export function blockPath(user: string): string {
  return `${base}${PathBlock.replace("{user}", user)}`;
}

/** The key and the paths of filing `n`. */
export function filingKey(n: number) {
  return ["github", "filing", n] as const;
}
const of = (path: string) => (n: number) => `${base}${path.replace("{number}", String(n))}`;
export const filingPath = of(PathFiling);
export const retryPath = of(PathRetry);
export const closePath = of(PathClose);
export const removePath = of(PathRemove);

export const states: readonly Stage[] = [StageWaiting, StageFiled, StageFailed];

export const stateLabels: Readonly<Record<Stage, MessageId>> = {
  waiting: "github.filing.waiting",
  filed: "github.filing.filed",
  failed: "github.filing.failed",
};

/** How the comment of Close went, where there is something to say. */
export const commentLabels: Readonly<Record<Exclude<CommentState, "">, MessageId>> = {
  sent: "github.comment.sent",
  unclear: "github.comment.unclear",
  failed: "github.comment.failed",
};

/** The list's filters; "" for none. */
export interface FilingFilters {
  readonly state: Stage | "";
  readonly member: string;
  readonly form: string;
}

export const noFilters: FilingFilters = { state: "", member: "", form: "" };

export function filtersOf(params: URLSearchParams): FilingFilters {
  const member = params.get("member") ?? "";
  return {
    state: states.find((s) => s === params.get("state")) ?? "",
    member: isId(member) ? member : "",
    form: params.get("form") ?? "",
  };
}

/** The filters as a query, the same in the page's URL and in the request. */
export function filterSearch(f: FilingFilters): URLSearchParams {
  return new URLSearchParams(Object.entries(f).filter(([, v]) => v !== ""));
}

/** The app's path of the list, filtered. */
export function issuesPath(f: Partial<FilingFilters> = {}): string {
  const s = filterSearch({ ...noFilters, ...f }).toString();
  return s === "" ? "/m/github/issues" : `/m/github/issues?${s}`;
}

/** The list of filings `f` leaves, at most `limit` a page. */
export function filingList(f: FilingFilters, limit?: number): ListSource<Entry, Filings> {
  const q = filterSearch(f);
  if (limit !== undefined) {
    q.set("limit", String(limit));
  }
  const s = q.toString();
  const path = s === "" ? filingsPath : `${filingsPath}?${s}`;
  return { key: [...filingsKey, path], path, id: (x) => x.number };
}

/** A filing's number from the URL: a positive whole number, else undefined. */
export function filingNumber(s: string | undefined): number | undefined {
  return s !== undefined && /^[1-9]\d{0,14}$/.test(s) ? Number(s) : undefined;
}
