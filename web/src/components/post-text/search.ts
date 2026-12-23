/** One that a search finds, by the name that matched. */
export interface Match<T> {
  readonly item: T;
  readonly name: string;
}

/**
 * The first `limit` of `items` for `query`, whatever the case: those of that name, then names starting
 * with it, then names holding it; within each the order of `items`.
 */
export function searchNames<T>(
  items: readonly T[],
  namesOf: (item: T) => readonly string[],
  query: string,
  limit: number,
): Match<T>[] {
  const q = query.toLowerCase();
  const tiers: [Match<T>[], Match<T>[], Match<T>[]] = [[], [], []];
  for (const item of items) {
    let best: readonly [number, string] | undefined;
    for (const name of namesOf(item)) {
      const lower = name.toLowerCase();
      const at = lower.indexOf(q);
      const tier = at < 0 ? 3 : lower === q ? 0 : at === 0 ? 1 : 2;
      if (tier < (best?.[0] ?? 3)) {
        best = [tier, name];
      }
    }
    if (best !== undefined) {
      tiers[best[0]]?.push({ item, name: best[1] });
    }
  }
  return tiers.flat().slice(0, limit);
}
