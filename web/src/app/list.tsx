import {
  type InfiniteData,
  type QueryKey,
  type UseInfiniteQueryResult,
  useInfiniteQuery,
} from "@tanstack/react-query";
import { RotateCw, XIcon } from "lucide-react";
import { type ReactNode, useEffect, useState } from "react";
import { CodeRateLimited, CodeTooBroad, type Page } from "@/api/gen/webapi";
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { ApiError, useApi } from "./api";
import { ErrorState, Loading } from "./states";
import { relativeTime, t } from "./strings";

// The list conventions of ADR 0013 §3 and §14 as the pages see them: keyset pages continued by
// Load more, the empty and error states, removable filter chips and times.

/**
 * A keyset list at `path` (its filters already in the query string): pages of `Page<T>` continued
 * with ?before=<next>; the key holds the filters, so a change starts over from the newest page.
 * Nothing is fetched while `enabled` is false.
 */
export function useList<T>(
  key: QueryKey,
  path: string,
  enabled = true,
): UseInfiniteQueryResult<InfiniteData<Page<T>, string>> {
  const api = useApi();
  return useInfiniteQuery({
    queryKey: key,
    enabled,
    initialPageParam: "",
    queryFn: ({ pageParam, signal }) => {
      const sep = path.includes("?") ? "&" : "?";
      const url = pageParam === "" ? path : `${path}${sep}before=${encodeURIComponent(pageParam)}`;
      return api.get<Page<T>>(url, signal);
    },
    getNextPageParam: (last) => (last.next === "" ? undefined : last.next),
  });
}

/** The rows of every page loaded so far. */
export function listItems<T>(data: InfiniteData<Page<T>, string> | undefined): T[] {
  return data?.pages.flatMap((p) => p.items) ?? [];
}

interface ListStateProps<T> {
  readonly query: UseInfiniteQueryResult<InfiniteData<Page<T>, string>>;
  /** The rows, rendered once there are some. */
  readonly children: (items: T[]) => ReactNode;
}

/**
 * A list's states: loading, the failure (too broad and rate limited as their own lines, anything
 * else with Retry), "No results.", or the rows with Load more while there is a next page. A failed
 * refetch keeps the rows it had, under the failure.
 */
export function ListState<T>({ query, children }: ListStateProps<T>) {
  if (query.isPending) {
    return <Loading />;
  }
  if (query.isError && query.data === undefined) {
    return <ListError error={query.error} onRetry={() => void query.refetch()} />;
  }
  const refetchError = query.isRefetchError && (
    <ListError error={query.error} onRetry={() => void query.refetch()} />
  );
  const items = listItems(query.data);
  if (items.length === 0) {
    return (
      <div className="flex flex-col gap-4">
        {refetchError}
        <p className="py-8 text-center text-muted-foreground text-sm">{t("list.noResults")}</p>
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-4">
      {refetchError}
      {children(items)}
      {query.isFetchNextPageError && (
        <ListError error={query.error} onRetry={() => void query.fetchNextPage()} />
      )}
      {query.hasNextPage && (
        <div className="flex justify-center">
          <Button
            variant="outline"
            size="sm"
            disabled={query.isFetchingNextPage}
            onClick={() => void query.fetchNextPage()}
          >
            {t("list.loadMore")}
          </Button>
        </div>
      )}
    </div>
  );
}

/** A list's failure: the server's too-broad line, the rate limit with its wait, or the error. */
export function ListError({
  error,
  onRetry,
}: {
  readonly error: unknown;
  readonly onRetry: () => void;
}) {
  if (error instanceof ApiError && error.code === CodeTooBroad) {
    return (
      <Alert>
        <AlertTitle>{error.message}</AlertTitle>
      </Alert>
    );
  }
  if (error instanceof ApiError && error.code === CodeRateLimited) {
    return <RateLimited error={error} onRetry={onRetry} />;
  }
  return <ErrorState error={error} onRetry={onRetry} />;
}

/** The rate limit: the wait counting down, and Retry once it has passed. */
function RateLimited({
  error,
  onRetry,
}: {
  readonly error: ApiError;
  readonly onRetry: () => void;
}) {
  const [left, setLeft] = useState(error.retryAfter ?? 0);
  useEffect(() => {
    const until = Date.now() + (error.retryAfter ?? 0) * 1000;
    const tick = () => {
      const s = Math.max(0, Math.ceil((until - Date.now()) / 1000));
      setLeft(s);
      return s;
    };
    if (tick() === 0) {
      return;
    }
    const id = setInterval(() => {
      if (tick() === 0) {
        clearInterval(id);
      }
    }, 1000);
    return () => clearInterval(id);
  }, [error]);
  return (
    <Alert>
      <AlertTitle>{t("list.rateLimited")}</AlertTitle>
      {left > 0 && <AlertDescription>{t("list.retryIn", { seconds: left })}</AlertDescription>}
      <AlertAction>
        <Button variant="outline" size="sm" disabled={left > 0} onClick={onRetry}>
          <RotateCw aria-hidden />
          {t("state.retry")}
        </Button>
      </AlertAction>
    </Alert>
  );
}

interface ChipProps {
  readonly name: string;
  readonly value: string;
  readonly onRemove: () => void;
}

/** An active filter: its name and value, and a button removing it. */
export function FilterChip({ name, value, onRemove }: ChipProps) {
  return (
    <span className="inline-flex h-8 items-center gap-1.5 rounded-md bg-muted pr-1 pl-2.5 text-sm">
      <span className="text-muted-foreground">{name}</span>
      <span className="max-w-48 truncate">{value}</span>
      <Button
        variant="ghost"
        size="icon-xs"
        aria-label={t("list.remove", { name: t("list.chip", { name, value }) })}
        onClick={onRemove}
      >
        <XIcon aria-hidden />
      </Button>
    </span>
  );
}

/** The full time in the viewer's locale and zone: "Dec 11, 2026, 21:15:04". */
export function fullTime(iso: string): string {
  const v = Date.parse(iso);
  return Number.isNaN(v)
    ? iso
    : new Date(v).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "medium" });
}

/** A time relative to now, with the full time on hover and on tap. */
export function When({ at }: { readonly at: string }) {
  const full = fullTime(at);
  return (
    <Popover>
      <PopoverTrigger asChild>
        <button
          type="button"
          className="cursor-default whitespace-nowrap text-left text-muted-foreground text-sm"
          title={full}
        >
          <time dateTime={at}>{relativeTime(at, Date.now())}</time>
        </button>
      </PopoverTrigger>
      <PopoverContent className="w-auto px-3 py-2 text-sm">{full}</PopoverContent>
    </Popover>
  );
}
