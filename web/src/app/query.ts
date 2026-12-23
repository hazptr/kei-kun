import { QueryClient, type QueryMeta } from "@tanstack/react-query";
import { ApiError } from "./api";

export const meKey = ["me"] as const;
export const statusKey = ["status"] as const;
export const setupKey = ["setup"] as const;
export const brandKey = ["brand"] as const;

/** Poll interval of /api/brand while the bot isn't known yet. */
export const brandPollMs = 5_000;

/** Refetch interval of /api/brand once known (a new name or avatar). */
export const brandRefetchMs = 300_000;

/** Poll interval of /api/setup while signed out until the bot is known, bound and in the server,
 * and after a failed call. */
export const setupPollMs = 5_000;

/** Poll interval of /api/setup while signed out, bound with the bot in the server (a later removal). */
export const setupIdlePollMs = 30_000;

/** How often a query is asked again unless it says otherwise (ADR 0029 §1): what is shown is live. */
export const pollMs = 10_000;

/** Poll interval of the session (/api/me), the settings groups, and a member's GitHub issues, block and
 * honeypot hits. */
export const sessionPollMs = 30_000;

/** Poll interval of what seldom changes: channels, roles, the emoji, the member check. */
export const slowPollMs = 60_000;

/** Whether the client's queries poll: one per client, on every query's meta. */
interface Polling {
  stopped: boolean;
}

/** What pollEvery reads of a query. */
interface Polled<T> {
  readonly state: { readonly data: T | undefined };
  readonly meta: QueryMeta | undefined;
}

/**
 * A query's refetchInterval: every `ms`, or as often as its data asks for. A query without data
 * isn't asked again by itself: its page shows the failure with Retry, or that there is nothing.
 */
export function pollEvery(ms: number): (q: Polled<unknown>) => number | false;
export function pollEvery<T>(ms: (data: T) => number): (q: Polled<T>) => number | false;
export function pollEvery<T>(ms: number | ((data: T) => number)) {
  return (q: Polled<T>): number | false => {
    const { data } = q.state;
    const polling = q.meta?.polling as Polling | undefined;
    if (data === undefined || polling?.stopped === true) {
      return false;
    }
    return typeof ms === "number" ? ms : ms(data);
  };
}

/** Ends the polling of every pollEvery query, shown now or later. */
export function stopPolling(client: QueryClient): void {
  const polling = client.getDefaultOptions().queries?.meta?.polling as Polling | undefined;
  if (polling === undefined) {
    return;
  }
  polling.stopped = true;
  for (const query of client.getQueryCache().getAll()) {
    for (const observer of query.observers) {
      observer.setOptions(observer.options); // works out its interval again
    }
  }
}

/** Retries after the first failure. */
export const maxRetries = 2;

/**
 * Whether a failed query is tried again: only what may pass on a second try, at most maxRetries
 * times. Network failures and 5xx are; 4xx (the answer won't change) and discord_unavailable
 * (the server holds that answer for 10 s) aren't.
 */
export function shouldRetry(failures: number, err: unknown): boolean {
  if (failures >= maxRetries || !(err instanceof ApiError) || err.discordUnavailable) {
    return false;
  }
  return err.status === 0 || err.status >= 500;
}

/**
 * The app's query client; tests pass retry false. Its queries poll every pollMs while they are
 * shown in a visible tab; a tab that becomes visible refetches what is older than that.
 */
export function createQueryClient(opts: { retry?: boolean } = {}): QueryClient {
  const retry = opts.retry ?? true;
  const polling: Polling = { stopped: false };
  return new QueryClient({
    defaultOptions: {
      queries: {
        retry: (failures, err) => retry && shouldRetry(failures, err),
        staleTime: pollMs,
        refetchInterval: pollEvery(pollMs),
        meta: { polling },
      },
      mutations: { retry: false },
    },
  });
}
