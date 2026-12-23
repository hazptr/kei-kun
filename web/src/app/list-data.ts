import {
  type QueryKey,
  queryOptions,
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { type RefObject, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { Page } from "@/api/gen/webapi";
import { type Api, useApi } from "./api";
import { mergePages, type Order, type Pages, rowsOf, waiting } from "./pages";
import { pollEvery, pollMs } from "./query";
import { t } from "./strings";

// The lists that load page by page (ADR 0013 §3), and how they stay live (ADR 0029 §4):
// docs/development.md#lists.

/** A list as ListState shows it. */
export interface List<T, P extends Page<T> = Page<T>> {
  /** The pages loaded so far; undefined until there is one. */
  readonly pages: readonly P[] | undefined;
  /** Their rows: one array per change, so a page can memoize what it builds from them. */
  readonly items: readonly T[];
  /** Why there are no pages; null while loading. A later failure says nothing. */
  readonly error: unknown;
  readonly retry: () => void;
  readonly hasMore: boolean;
  readonly loadingMore: boolean;
  /** Why Load more failed. */
  readonly moreError: unknown;
  readonly loadMore: () => void;
  /** The element around the rows, for a list that holds new rows back. */
  readonly root?: RefObject<HTMLDivElement | null>;
  readonly news?: News;
}

/** The rows held back while someone reads. */
export interface News {
  /** "3 new"; "" without any. */
  readonly label: string;
  /** What is announced: the label the button appeared with. */
  readonly announced: string;
  readonly show: () => void;
}

interface Source<P> {
  /** Holds the filters, so a change starts over. */
  readonly key: QueryKey;
  /** The first page's path, the filters in its query; ?before= continues it. */
  readonly path: string;
  /** Nothing is fetched while false. */
  readonly enabled?: boolean;
  /** The page in an answer that isn't one itself. */
  readonly read?: (answer: never) => P;
}

/** A newest-first list. */
export interface ListSource<T, P extends Page<T>> extends Source<P>, Order<T> {
  /** How often its first page is asked for; default pollMs. */
  readonly every?: number;
}

async function getPage<P>(
  api: Api,
  { path, read }: Source<P>,
  before: string,
  signal: AbortSignal,
): Promise<P> {
  const sep = path.includes("?") ? "&" : "?";
  const url = before === "" ? path : `${path}${sep}before=${encodeURIComponent(before)}`;
  const answer = await api.get<P>(url, signal);
  return read === undefined ? answer : read(answer as never);
}

const nextOf = (last: Page<unknown>) => (last.next === "" ? undefined : last.next);

function newestQuery<T, P extends Page<T>>(api: Api, source: ListSource<T, P>) {
  return queryOptions({
    queryKey: source.key,
    queryFn: ({ signal }) => getPage(api, source, "", signal),
    enabled: source.enabled ?? true,
    refetchInterval: pollEvery(source.every ?? pollMs),
  });
}

/** The first page of a newest-first list alone, live: what a header takes from it. */
export function useNewest<T, P extends Page<T>>(source: ListSource<T, P>) {
  return useQuery(newestQuery(useApi(), source));
}

/** Marks the element around a list's rows. */
export const listAttribute = "data-live-list";

/** Whether the focus, a text selection or an open menu is in a list. The list's own focus, where
 * showing new rows leaves it, isn't on any row. */
function inUse(list: Element): boolean {
  const { activeElement } = document;
  if (activeElement !== list && list.contains(activeElement)) {
    return true;
  }
  const selection = document.getSelection();
  return (
    list.querySelector('[aria-expanded="true"]') !== null ||
    (selection !== null && !selection.isCollapsed && selection.getRangeAt(0).intersectsNode(list))
  );
}

/** Whether someone reads the list: its top is scrolled out of view, or a list on the page is in
 * use, which rows coming into the one above it would push away. */
function isRead(list: Element | null): boolean {
  return (
    (list !== null && list.getBoundingClientRect().top < 0) ||
    [...document.querySelectorAll(`[${listAttribute}]`)].some(inUse)
  );
}

/** Scrolls to a list's top: to the page's when the list starts on its first screen, where a browser
 * lets rows coming in push the others down. */
function showTop(list: Element): void {
  const top = list.getBoundingClientRect().top + window.scrollY;
  window.scrollTo({ top: top < window.innerHeight / 2 ? 0 : top - topMargin });
}

/** What showTop leaves above a list further down, for the button. */
const topMargin = 24;

/**
 * A newest-first list. Only its first page is asked for again: rows on screen change in place, and
 * new ones go in while nobody reads, else they wait behind `news`. The pages loaded are a query of
 * their own, under the key and "pages".
 */
export function useList<T, P extends Page<T>>(source: ListSource<T, P>): List<T, P> {
  const api = useApi();
  const queryClient = useQueryClient();
  const root = useRef<HTMLDivElement>(null);
  const showing = useRef(false);
  const [announced, setAnnounced] = useState("");
  // Kept here, not read from the query: rows going in there would take its Retry away.
  const [failed, setFailed] = useState<{ readonly path: string; readonly error: unknown }>();
  const { enabled = true } = source;
  const newest = useQuery(newestQuery(api, source));
  const pagesKey = [...source.key, "pages"];
  const loaded = useInfiniteQuery({
    queryKey: pagesKey,
    // The first page alone comes from `newest`. More are read again when the list is opened again.
    enabled: (q) => enabled && (q.state.data?.pages.length ?? 0) > 1,
    refetchInterval: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    initialPageParam: "",
    queryFn: ({ pageParam, signal }) => getPage(api, source, pageParam, signal),
    getNextPageParam: (last: P) => nextOf(last),
    structuralSharing: (old, next) =>
      mergePages(
        old as Pages<P> | undefined,
        next as Pages<P>,
        source,
        !showing.current && isRead(root.current),
      ),
  });

  const first = newest.data;
  const pages = useMemo(
    () => loaded.data?.pages ?? (first === undefined ? undefined : [first]),
    [loaded.data, first],
  );
  const items = useMemo(() => rowsOf<T>(pages ?? []), [pages]);

  const put = (page: P) =>
    queryClient.setQueryData<Pages<P>>(
      pagesKey,
      { pages: [page], pageParams: [""] },
      // As old as its oldest read, so that opening the list again reads the later pages.
      { updatedAt: loaded.dataUpdatedAt || newest.dataUpdatedAt },
    );

  // The newest page goes into the list. Not while a page loads, nor when the list was read since.
  useLayoutEffect(() => {
    if (first === undefined) {
      setAnnounced("");
    } else if (!loaded.isFetching && newest.dataUpdatedAt >= loaded.dataUpdatedAt) {
      const label = newsLabel(put(first)?.pages ?? [], first, source);
      setAnnounced((was) => (label === "" || was === "" ? label : was));
    }
  });

  // Once the rows asked for are in: a browser keeps the row in view where it is while others come
  // in above it, so scrolling any earlier would be undone.
  // biome-ignore lint/correctness/useExhaustiveDependencies: runs when the rows changed
  useLayoutEffect(() => {
    if (showing.current && root.current !== null) {
      showing.current = false;
      root.current.focus({ preventScroll: true });
      showTop(root.current);
    }
  }, [items]);

  const label =
    announced === "" || first === undefined ? "" : newsLabel(pages ?? [], first, source);
  return {
    pages,
    items,
    error: first === undefined ? newest.error : null,
    retry: () => void newest.refetch(),
    hasMore: loaded.hasNextPage,
    loadingMore: loaded.isFetchingNextPage,
    moreError: failed?.path === source.path && !loaded.isFetchingNextPage ? failed.error : null,
    loadMore: () =>
      void loaded
        .fetchNextPage()
        .then((r) =>
          setFailed(r.isFetchNextPageError ? { path: source.path, error: r.error } : undefined),
        ),
    root,
    news: {
      label,
      announced,
      show: () => {
        if (first !== undefined) {
          showing.current = true;
          void queryClient.cancelQueries({ queryKey: pagesKey, exact: true });
          put(first);
          setAnnounced("");
        }
      },
    },
  };
}

function newsLabel<T>(pages: readonly Page<T>[], newest: Page<T>, order: Order<T>): string {
  const { count, more } = waiting(pages, newest, order);
  return count === 0 ? "" : t(more ? "list.newMore" : "list.new", { count });
}

/**
 * A list in an order of its own (by name), changed by hand a few times a day: every page loaded is
 * asked for again and changes in place, the less often the more there are, so that a long list
 * makes no more requests than a short one.
 */
export function useSortedList<T, P extends Page<T>>(source: Source<P>): List<T, P> {
  const api = useApi();
  const query = useInfiniteQuery({
    queryKey: source.key,
    enabled: source.enabled ?? true,
    refetchInterval: (q) =>
      // A poll would take a failed Load more's Retry away.
      q.state.status === "error" && q.state.fetchMeta?.fetchMore !== undefined
        ? false
        : pollEvery((d: Pages<P>) => pollMs * d.pages.length)(q),
    initialPageParam: "",
    queryFn: ({ pageParam, signal }) => getPage(api, source, pageParam, signal),
    getNextPageParam: (last: P) => nextOf(last),
  });
  const pages = query.data?.pages;
  return {
    pages,
    items: useMemo(() => rowsOf<T>(pages ?? []), [pages]),
    error: pages === undefined ? query.error : null,
    retry: () => void query.refetch(),
    hasMore: query.hasNextPage,
    loadingMore: query.isFetchingNextPage,
    moreError: query.isFetchNextPageError ? query.error : null,
    loadMore: () => void query.fetchNextPage(),
  };
}
