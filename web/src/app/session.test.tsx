import type { QueryClient } from "@tanstack/react-query";
import { act, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Status } from "@/api/gen/dashboard";
import { apiError, fakeApi, me, renderApp, status } from "@/test/app";
import { brandKey, meKey, setupKey, statusKey } from "./query";

/** The queries that still hold data, but the sign-in screen's own public /api/setup. */
function cached(queryClient: QueryClient): unknown[] {
  return queryClient
    .getQueryCache()
    .getAll()
    .filter(
      (q) =>
        q.state.data !== undefined &&
        q.queryKey[0] !== setupKey[0] &&
        q.queryKey[0] !== brandKey[0],
    )
    .map((q) => q.queryKey);
}

/** A promise and the functions that settle it. */
function deferred<T>() {
  let resolve: (v: T) => void = () => undefined;
  let reject: (e: unknown) => void = () => undefined;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

describe("session", () => {
  it("clears every cached response at sign-out", async () => {
    const { user, queryClient } = renderApp(fakeApi());
    await screen.findByText("No features");
    expect(queryClient.getQueryData(statusKey)).toBeDefined();
    await user.click(screen.getByRole("button", { name: "Sign out" }));
    await screen.findByRole("link", { name: "Sign in with Discord" });
    expect(cached(queryClient)).toEqual([]);
  });

  it("clears every cached response when a call finds the session gone", async () => {
    const meFn = vi.fn(() => Promise.resolve(me()));
    const statusFn = vi
      .fn<() => Promise<Status>>()
      .mockResolvedValueOnce(status())
      .mockRejectedValue(apiError(401, "unauthenticated"));
    const { queryClient } = renderApp(fakeApi({ me: meFn, status: statusFn }));
    await screen.findByText("No features");
    await act(() => queryClient.refetchQueries({ queryKey: statusKey }));
    await screen.findByRole("link", { name: "Sign in with Discord" });
    expect(cached(queryClient)).toEqual([]);
    expect(meFn).toHaveBeenCalledOnce();
  });

  it("routes a 401 on /api/me through the same end", async () => {
    const meFn = vi
      .fn()
      .mockResolvedValueOnce(me())
      .mockRejectedValue(apiError(401, "unauthenticated"));
    const { queryClient } = renderApp(fakeApi({ me: meFn }));
    await screen.findByText("No features");
    await act(() => queryClient.refetchQueries({ queryKey: meKey }));
    await screen.findByRole("link", { name: "Sign in with Discord" });
    expect(cached(queryClient)).toEqual([]);
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("keeps Access revoked when a plain 401 follows the revocation", async () => {
    const meCall = deferred<never>();
    const statusCall = deferred<never>();
    const meFn = vi.fn().mockResolvedValueOnce(me()).mockReturnValue(meCall.promise);
    const statusFn = vi
      .fn<() => Promise<Status>>()
      .mockResolvedValueOnce(status())
      .mockReturnValue(statusCall.promise);
    const { queryClient } = renderApp(fakeApi({ me: meFn, status: statusFn }));
    await screen.findByText("No features");
    // Both in flight at once: the revocation is found by one, the other then finds no session.
    void queryClient.refetchQueries({ queryKey: meKey });
    void queryClient.refetchQueries({ queryKey: statusKey });
    await act(async () => {
      statusCall.reject(apiError(401, "revoked"));
      meCall.reject(apiError(401, "unauthenticated"));
      await Promise.resolve();
    });
    expect((await screen.findByRole("alert")).textContent).toContain("Access revoked");
  });

  it("cancels the calls still in flight when a 401 ends the session", async () => {
    const meCall = deferred<never>();
    let statusSignal: AbortSignal | undefined;
    const meFn = vi.fn().mockResolvedValueOnce(me()).mockReturnValue(meCall.promise);
    const statusFn = vi
      .fn<(signal?: AbortSignal) => Promise<Status>>()
      .mockResolvedValueOnce(status())
      .mockImplementation((signal) => {
        statusSignal = signal;
        return new Promise(() => undefined);
      });
    const { queryClient } = renderApp(fakeApi({ me: meFn, status: statusFn }));
    await screen.findByText("No features");
    void queryClient.refetchQueries({ queryKey: meKey });
    void queryClient.refetchQueries({ queryKey: statusKey });
    await act(async () => {
      meCall.reject(apiError(401, "unauthenticated"));
      await Promise.resolve();
    });
    await screen.findByRole("link", { name: "Sign in with Discord" });
    // A revocation that would have come back later can't replace the outcome: its call is gone.
    expect(statusSignal?.aborted).toBe(true);
    expect(screen.queryByRole("alert")).toBeNull();
  });
});
