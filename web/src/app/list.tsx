import {
  type InfiniteData,
  type QueryKey,
  type UseInfiniteQueryResult,
  useInfiniteQuery,
} from "@tanstack/react-query";
import { RotateCw, XIcon } from "lucide-react";
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { CodeRateLimited, CodeTooBroad, type Page } from "@/api/gen/webapi";
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { ApiError, useApi } from "./api";
import { ErrorState, Loading } from "./states";
import { relativeTime, t } from "./strings";

// The list conventions of ADR 0013 §3 and §14 as the pages see them: keyset pages continued by
// Load more, the empty and error states, removable filter chips and times.

/**
 * A keyset list at `path` (its filters already in the query string): pages of `Page<T>` continued
 * with ?before=<next>; the key holds the filters, so a change starts over from the newest page.
 * Nothing is fetched while `enabled` is false. `refetchOnFocus` false keeps a list from asking for
 * every loaded page again when the window regains focus.
 */
export function useList<T, P extends Page<T> = Page<T>>(
  key: QueryKey,
  path: string,
  enabled = true,
  refetchOnFocus = true,
): UseInfiniteQueryResult<InfiniteData<P, string>> {
  const api = useApi();
  return useInfiniteQuery({
    queryKey: key,
    enabled,
    refetchOnWindowFocus: refetchOnFocus,
    initialPageParam: "",
    queryFn: ({ pageParam, signal }) => {
      const sep = path.includes("?") ? "&" : "?";
      const url = pageParam === "" ? path : `${path}${sep}before=${encodeURIComponent(pageParam)}`;
      return api.get<P>(url, signal);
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
  /** Error codes whose server message is the whole answer: one line, no Retry. */
  readonly lines?: readonly string[];
  /** The rows, rendered once there are some. */
  readonly children: (items: T[]) => ReactNode;
}

/**
 * A list's states: loading, the failure (too broad and rate limited as their own lines, anything
 * else with Retry), "No results.", or the rows with Load more while there is a next page. A failed
 * refetch keeps the rows it had, under the failure.
 */
export function ListState<T>({ query, lines, children }: ListStateProps<T>) {
  // One array per change of the data, so a page can memoize what it builds from the rows.
  const items = useMemo(() => listItems(query.data), [query.data]);
  if (query.isPending) {
    return <Loading />;
  }
  if (query.isError && query.data === undefined) {
    return <ListError error={query.error} lines={lines} onRetry={() => void query.refetch()} />;
  }
  const refetchError = query.isRefetchError && (
    <ListError error={query.error} lines={lines} onRetry={() => void query.refetch()} />
  );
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
        <ListError error={query.error} lines={lines} onRetry={() => void query.fetchNextPage()} />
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

/**
 * A list's failure: the server's too-broad line (and those of `lines`' codes), the rate limit
 * with its wait, or the error.
 */
export function ListError({
  error,
  lines,
  onRetry,
}: {
  readonly error: unknown;
  readonly lines?: readonly string[] | undefined;
  readonly onRetry: () => void;
}) {
  if (
    error instanceof ApiError &&
    (error.code === CodeTooBroad || lines?.includes(error.code) === true)
  ) {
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

const idPattern = /^[1-9]\d{0,19}$/;
const maxId = 2n ** 63n - 1n;

/** Whether `v` is a Discord ID as the API takes one: decimal, no leading zero, 1 to 2⁶³−1. */
export function isId(v: string): boolean {
  return idPattern.test(v) && BigInt(v) <= maxId;
}

const datePattern = /^\d{4}-\d{2}-\d{2}$/;

/** Whether `day` is a calendar day written YYYY-MM-DD: 2026-02-28, not 2026-02-30 or 2026-13-45. */
export function validDay(day: string): boolean {
  if (!datePattern.test(day)) {
    return false;
  }
  const [y, m, d] = day.split("-").map(Number);
  const date = new Date(Date.UTC(y ?? 0, (m ?? 1) - 1, d ?? 1));
  return date.toISOString().startsWith(day);
}

/** The local midnight starting `day` (YYYY-MM-DD), `days` later, as RFC 3339. */
export function dayStart(day: string, days = 0): string {
  const [y, m, d] = day.split("-").map(Number);
  return new Date(y ?? 0, (m ?? 1) - 1, (d ?? 1) + days).toISOString();
}

/** A day in the viewer's locale: "Dec 11", with the year when it isn't this year's. */
export function dayLabel(day: string, now = new Date()): string {
  const date = new Date(dayStart(day));
  return date.toLocaleDateString(undefined, {
    month: "short",
    day: "numeric",
    year: date.getFullYear() === now.getFullYear() ? undefined : "numeric",
  });
}

/** How long a date field waits after the last change before it filters. */
export const dayInputDelayMs = 400;

interface DayInputProps {
  readonly id: string;
  readonly value: string; // YYYY-MM-DD or ""
  readonly min?: string | undefined;
  readonly max?: string | undefined;
  readonly invalid?: boolean;
  /** A settled valid day, or "" once cleared; the page puts it in the URL. */
  readonly onCommit: (day: string) => void;
}

/**
 * A date field for a list filter: what is typed settles for dayInputDelayMs before it is
 * committed, so stepping through a day's digits doesn't fetch, or add a history entry, per key.
 */
export function DayInput({ id, value, min, max, invalid, onCommit }: DayInputProps) {
  const [text, setText] = useState(value);
  const [seen, setSeen] = useState(value);
  if (value !== seen) {
    // The URL changed elsewhere (a chip removed, Clear): show it.
    setSeen(value);
    setText(value);
  }
  const commit = useRef(onCommit);
  commit.current = onCommit;
  useEffect(() => {
    if (text === value || (text !== "" && !validDay(text))) {
      return;
    }
    const timer = setTimeout(() => commit.current(text), dayInputDelayMs);
    return () => clearTimeout(timer);
  }, [text, value]);
  return (
    <Input
      id={id}
      type="date"
      value={text}
      min={min === "" ? undefined : min}
      max={max === "" ? undefined : max}
      aria-invalid={invalid === true}
      onChange={(e) => setText(e.target.value)}
    />
  );
}
