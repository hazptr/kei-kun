import { type Entries, PathEntries, type Row } from "@/api/gen/shadowlog";
import { days, type FiltersOf, type ListFilters, listFilters, one, person } from "@/app/filters";
import type { ListSource } from "@/app/list-data";

// The shadow log (ADR 0031): the list's filters as they are in the page's URL, and the requests
// they make.

const entriesApi = `/api/m/shadowlog${PathEntries}`;

/** What the list can be filtered by; `module`: a feature's name. */
export const entryFilters = listFilters({
  module: one((v) => /^[a-z0-9-]+$/.test(v)),
  member: person,
  ...days,
});
export type EntryFilters = FiltersOf<typeof entryFilters>;

/** The same on a feature's own page, whose address names no feature. */
export const ownFilters: ListFilters<EntryFilters> = {
  ...entryFilters,
  read: (address) => ({ ...entryFilters.read(address), module: "" }),
};

/** The entries `f` leaves. */
export function entryList(f: EntryFilters): ListSource<Row, Entries> {
  const path = entryFilters.request(entriesApi, f);
  return { key: ["shadowlog", "entries", path], path, id: (r) => r.id };
}
