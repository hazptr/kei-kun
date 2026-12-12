import { QueryClient } from "@tanstack/react-query";
import { ApiError } from "./api";

export const meKey = ["me"] as const;
export const statusKey = ["status"] as const;
export const setupKey = ["setup"] as const;
export const brandKey = ["brand"] as const;

/** Poll interval of /api/brand while the bot isn't known yet. */
export const brandPollMs = 5_000;

/** Refetch interval of /api/brand once known (a new name or avatar). */
export const brandRefetchMs = 300_000;

/** Poll interval of /api/setup while signed out and the bot isn't in the server, its state isn't
 * known yet, or the last call failed. */
export const setupPollMs = 5_000;

/** Poll interval of /api/setup while signed out with the bot in the server (a later removal). */
export const setupIdlePollMs = 30_000;

/** Refetch interval of the overview's status. */
export const statusRefetchMs = 30_000;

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

/** The app's query client; tests pass retry false. */
export function createQueryClient(opts: { retry?: boolean } = {}): QueryClient {
  const retry = opts.retry ?? true;
  return new QueryClient({
    defaultOptions: {
      queries: {
        retry: (failures, err) => retry && shouldRetry(failures, err),
        staleTime: 10_000,
      },
      mutations: { retry: false },
    },
  });
}
