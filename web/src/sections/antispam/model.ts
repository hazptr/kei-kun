import { type Hit, type Hits, PathHits } from "@/api/gen/antispam";
import { days, type FiltersOf, listFilters, one, person } from "@/app/filters";
import type { ListSource } from "@/app/list-data";

// The honeypot's hits (ADR 0013 §12): the list's filters as they are in the page's URL, and the
// requests they make.

const hitsApi = `/api/m/antispam${PathHits}`;

/** The capability of the hits (antispam.CapHits). */
export const capHits = "antispam.hits";

/** What the list can be filtered by; `case`: the number of the case a hit opened. */
export const hitFilters = listFilters({
  member: person,
  case: one((v) => /^[1-9]\d{0,9}$/.test(v) && Number(v) <= 2_147_483_647),
  ...days,
});
export type HitFilters = FiltersOf<typeof hitFilters>;

/** The app's path of the list, filtered. */
export function hitsPath(f: Partial<HitFilters>): string {
  return hitFilters.link("/m/antispam/hits", f);
}

/** The hits `f` leaves, at most `limit` a page. */
export function hitList(f: Partial<HitFilters>, limit?: number): ListSource<Hit, Hits> {
  const path = hitFilters.request(hitsApi, f, limit);
  return { key: ["antispam", "hits", path], path, id: (h) => h.id };
}
