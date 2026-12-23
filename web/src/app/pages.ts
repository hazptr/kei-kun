import { type InfiniteData, replaceEqualDeep } from "@tanstack/react-query";
import type { Page } from "@/api/gen/webapi";

// How a newest-first list takes in a fresh read of itself (ADR 0029 §4).

/** The pages a list has loaded, newest first. */
export type Pages<P> = InfiniteData<P, string>;

/** What tells a row from the others: its number, or a text the list orders by `newer`. */
export type RowId = number | string;

/** What tells a list's rows apart and orders them. */
export interface Order<T> {
  readonly id: (row: T) => RowId;
  /** Whether the list has `a` before `b`; default: a higher ID. */
  readonly newer?: ((a: T, b: T) => boolean) | undefined;
}

function isNewer<T>({ id, newer }: Order<T>, a: T, b: T): boolean {
  return newer === undefined ? id(a) > id(b) : newer(a, b);
}

/** The rows of every page. */
export function rowsOf<T>(pages: readonly Page<T>[]): T[] {
  return pages.flatMap((p) => p.items);
}

/** Whether rows may be missing between what is shown and the newest page. */
function gap<T>(shown: readonly T[], newest: Page<T>, order: Order<T>): boolean {
  const [top, low] = [shown[0], newest.items.at(-1)];
  return newest.next !== "" && top !== undefined && low !== undefined && isNewer(order, low, top);
}

/** The rows of the newest page a list doesn't show yet; `more`: there are others behind them. */
export function waiting<T>(
  pages: readonly Page<T>[],
  newest: Page<T>,
  order: Order<T>,
): { readonly count: number; readonly more: boolean } {
  const shown = rowsOf(pages);
  const ids = new Set(shown.map(order.id));
  const oldest = shown.at(-1);
  const count = newest.items.filter(
    (r) => !ids.has(order.id(r)) && (oldest === undefined || isNewer(order, r, oldest)),
  ).length;
  return { count, more: gap(shown, newest, order) };
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

/** A page's own fields as `fresh` has them; its maps (the people its rows name) hold both pages'. */
function joined<P extends object>(old: P, fresh: P): P {
  const out = { ...old, ...fresh } as Record<string, unknown>;
  for (const [key, was] of Object.entries(old)) {
    if (isRecord(was) && isRecord(out[key])) {
      out[key] = { ...was, ...out[key] };
    }
  }
  return out as P;
}

/**
 * `shown` after a read of its first page, of all its pages or of one page more. While someone reads
 * (`hold`), rows only get their new content: none comes or goes above the end. Otherwise the list
 * starts with the fresh rows and keeps the older ones it had, or starts over when rows may be
 * missing in between. It doesn't grow by what comes in on top: a
 * page at the end goes once the others hold as many rows as were loaded.
 */
export function mergePages<T, P extends Page<T>>(
  shown: Pages<P> | undefined,
  fresh: Pages<P>,
  order: Order<T>,
  hold: boolean,
): Pages<P> {
  if (shown === undefined) {
    return fresh;
  }
  const merged = hold ? inPlace(shown, fresh, order) : replaced(shown, fresh, order);
  return replaceEqualDeep(shown, merged) === shown ? shown : merged;
}

/** Each row as `now` has it; the same object when nothing changed. */
function updated<T>(rows: readonly T[], now: ReadonlyMap<RowId, T>, id: Order<T>["id"]): T[] {
  return rows.map((r) => {
    const n = now.get(id(r));
    return n === undefined ? r : replaceEqualDeep(r, n);
  });
}

function byId<T>(rows: readonly T[], id: Order<T>["id"]): Map<RowId, T> {
  return new Map(rows.map((r) => [id(r), r]));
}

function inPlace<T, P extends Page<T>>(
  shown: Pages<P>,
  fresh: Pages<P>,
  { id }: Order<T>,
): Pages<P> {
  const now = byId(rowsOf<T>(fresh.pages), id);
  const had = byId(rowsOf<T>(shown.pages), id);
  const first = fresh.pages[0];
  const pages = shown.pages.map((p, i) => ({
    ...(i === 0 && first !== undefined ? joined(p, first) : p),
    items: updated(p.items, now, id),
    next: p.next,
  }));
  const loaded = fresh.pages
    .slice(pages.length)
    .map((p) => ({ ...p, items: p.items.filter((r) => !had.has(id(r))) }));
  return {
    pages: [...pages, ...loaded],
    pageParams: [...shown.pageParams, ...fresh.pageParams.slice(pages.length)],
  };
}

function replaced<T, P extends Page<T>>(
  shown: Pages<P>,
  fresh: Pages<P>,
  order: Order<T>,
): Pages<P> {
  const rows = rowsOf<T>(shown.pages);
  const had = byId(rows, order.id);
  const [newest] = fresh.pages;
  const last = newest?.items.at(-1);
  if (
    fresh.pages.length >= shown.pages.length ||
    newest === undefined ||
    last === undefined ||
    newest.next === "" ||
    gap(rows, newest, order)
  ) {
    return {
      ...fresh,
      pages: fresh.pages.map((p) => ({
        ...p,
        items: p.items.map((r) => replaceEqualDeep(had.get(order.id(r)), r)),
      })),
    };
  }
  const pages = shown.pages.map((p, i) => {
    const older = p.items.filter((r) => isNewer(order, last, r));
    if (i > 0) {
      return { ...p, items: older };
    }
    const top = newest.items.map((r) => replaceEqualDeep(had.get(order.id(r)), r));
    return { ...joined(p, newest), items: [...top, ...older], next: p.next };
  });
  const loaded = newest.items.length * pages.length;
  let count = rowsOf<T>(pages).length;
  for (let end = pages.at(-1); end !== undefined && pages.length > 1; end = pages.at(-1)) {
    count -= end.items.length;
    if (count < loaded) {
      break;
    }
    pages.pop();
  }
  return { pages, pageParams: shown.pageParams.slice(0, pages.length) };
}
