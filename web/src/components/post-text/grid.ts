/**
 * Where `key` leads from cell `at` of a grid of groups of `sizes` cells, each group starting a row of
 * `columns`; null for a key that moves nothing.
 */
export function step(
  key: string,
  at: number,
  sizes: readonly number[],
  columns: number,
): number | null {
  const last = sizes.reduce((a, b) => a + b, 0) - 1;
  let group = 0;
  let start = 0;
  while (at >= start + (sizes[group] ?? 1)) {
    start += sizes[group] ?? 1;
    group++;
  }
  const size = sizes[group] ?? 1;
  const cell = at - start;
  switch (key) {
    case "ArrowRight":
      return Math.min(at + 1, last);
    case "ArrowLeft":
      return Math.max(at - 1, 0);
    case "ArrowDown": {
      if (cell + columns < size) {
        return at + columns;
      }
      // A shorter last row below: its end. No row below: the next group's first.
      if (Math.floor(cell / columns) < Math.floor((size - 1) / columns)) {
        return start + size - 1;
      }
      const next = sizes[group + 1];
      return next === undefined ? at : start + size + Math.min(cell % columns, next - 1);
    }
    case "ArrowUp": {
      if (cell >= columns) {
        return at - columns;
      }
      const above = sizes[group - 1];
      if (above === undefined) {
        return at;
      }
      const lastRow = Math.floor((above - 1) / columns) * columns;
      return start - above + Math.min(lastRow + cell, above - 1);
    }
    default:
      return null;
  }
}
