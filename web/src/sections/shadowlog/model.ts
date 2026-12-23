import { type Entries, PathEntries, type Row } from "@/api/gen/shadowlog";
import { dayStart, isId, validDay } from "@/app/list";
import type { ListSource } from "@/app/list-data";

// The shadow log (ADR 0031): the list's filters as they are in the page's URL, and the requests
// they make.

const entriesApi = `/api/m/shadowlog${PathEntries}`;

/** The list's filters; "" for none. */
export interface EntryFilters {
  readonly module: string; // a feature's name
  readonly member: string; // a user ID
  readonly from: string; // YYYY-MM-DD, a local day
  readonly to: string; // YYYY-MM-DD, through the end of that day
}

export const noFilters: EntryFilters = { module: "", member: "", from: "", to: "" };

/** The filters in `params`; values that aren't valid are left out. */
export function filtersOf(params: URLSearchParams): EntryFilters {
  const one = (name: string, ok: (v: string) => boolean) => {
    const v = params.get(name) ?? "";
    return ok(v) ? v : "";
  };
  return {
    module: one("module", (v) => /^[a-z0-9-]+$/.test(v)),
    member: one("member", isId),
    from: one("from", validDay),
    to: one("to", validDay),
  };
}

/** The URL's search for the filters. */
export function filterSearch(f: EntryFilters): URLSearchParams {
  return new URLSearchParams(Object.entries(f).filter(([, v]) => v !== ""));
}

/** Whether From is after To: no day is in the range. */
export function badRange(f: EntryFilters): boolean {
  return f.from !== "" && f.to !== "" && f.from > f.to;
}

/** The entries `f` leaves: "To" includes its whole day. */
export function entryList(f: EntryFilters): ListSource<Row, Entries> {
  const s = filterSearch({
    ...f,
    from: f.from === "" ? "" : dayStart(f.from),
    to: f.to === "" ? "" : dayStart(f.to, 1),
  }).toString();
  const path = s === "" ? entriesApi : `${entriesApi}?${s}`;
  return { key: ["shadowlog", "entries", path], path, id: (r) => r.id };
}
