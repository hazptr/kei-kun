import { type Hit, type Hits, PathHits } from "@/api/gen/antispam";
import { dayStart, isId, validDay } from "@/app/list";
import type { ListSource } from "@/app/list-data";

// The honeypot's hits (ADR 0013 §12): the list's filters as they are in the page's URL, and the
// requests they make.

const hitsApi = `/api/m/antispam${PathHits}`;

/** The capability of the hits (antispam.CapHits). */
export const capHits = "antispam.hits";

/** The list's filters; "" for none. */
export interface HitFilters {
  readonly member: string; // a user ID
  readonly case: string; // the number of the case a hit opened
  readonly from: string; // YYYY-MM-DD, a local day
  readonly to: string; // YYYY-MM-DD, through the end of that day
}

export const noFilters: HitFilters = { member: "", case: "", from: "", to: "" };

/** The filters in `params`; values that aren't valid are left out. */
export function filtersOf(params: URLSearchParams): HitFilters {
  const one = (name: string, ok: (v: string) => boolean) => {
    const v = params.get(name) ?? "";
    return ok(v) ? v : "";
  };
  return {
    member: one("member", isId),
    case: one("case", (v) => /^[1-9]\d{0,9}$/.test(v) && Number(v) <= 2_147_483_647),
    from: one("from", validDay),
    to: one("to", validDay),
  };
}

/** The URL's search for the filters. */
export function filterSearch(f: HitFilters): URLSearchParams {
  return new URLSearchParams(Object.entries(f).filter(([, v]) => v !== ""));
}

/** Whether From is after To: no day is in the range. */
export function badRange(f: HitFilters): boolean {
  return f.from !== "" && f.to !== "" && f.from > f.to;
}

/** The app's path of the list, filtered. */
export function hitsPath(f: Partial<HitFilters> = {}): string {
  const s = filterSearch({ ...noFilters, ...f }).toString();
  return s === "" ? "/m/antispam/hits" : `/m/antispam/hits?${s}`;
}

/** The hits `f` leaves, at most `limit` a page: "To" includes its whole day. */
export function hitList(f: HitFilters, limit?: number): ListSource<Hit, Hits> {
  const q = filterSearch({
    ...f,
    from: f.from === "" ? "" : dayStart(f.from),
    to: f.to === "" ? "" : dayStart(f.to, 1),
  });
  if (limit !== undefined) {
    q.set("limit", String(limit));
  }
  const s = q.toString();
  const path = s === "" ? hitsApi : `${hitsApi}?${s}`;
  return { key: ["antispam", "hits", path], path, id: (h) => h.id };
}
