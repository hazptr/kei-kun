import { act, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Setup } from "@/api/gen/dashboard";
import { apiError, fakeApi, renderApp } from "@/test/app";

const invite =
  "https://discord.com/oauth2/authorize?client_id=1&scope=bot+applications.commands&permissions=8&guild_id=2&disable_guild_select=true";
const signedOut = () => Promise.reject(apiError(401, "unauthenticated"));
const notInServer: Setup = {
  known: true,
  bound: true,
  publicBot: false,
  inServer: false,
  inviteUrl: invite,
};
const inServer: Setup = { known: true, bound: true, publicBot: false, inServer: true };
const unknown: Setup = { known: false, bound: true, publicBot: false, inServer: false };

/** Moves fake time on by ms and lets the app settle. */
function tick(ms: number) {
  return act(() => vi.advanceTimersByTimeAsync(ms));
}

describe("sign-in setup state", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it("offers Add to server, opening the invite in a new tab, and no sign-in", async () => {
    renderApp(fakeApi({ me: signedOut, setup: () => Promise.resolve(notInServer) }));
    expect(await screen.findByRole("heading", { name: "Bot not in the server" })).toBeDefined();
    const add = screen.getByRole("link", { name: "Add to server (opens in a new tab)" });
    expect(add.getAttribute("href")).toBe(invite);
    expect(add.getAttribute("target")).toBe("_blank");
    expect(add.getAttribute("rel")).toBe("noopener noreferrer");
    expect(screen.queryByRole("link", { name: /Sign in/ })).toBeNull();
    expect(screen.queryByRole("heading", { name: "Sign in" })).toBeNull();
    expect(document.body.textContent).not.toContain("discord.com");
  });

  it("shows the title without a button when there is no link", async () => {
    renderApp(
      fakeApi({
        me: signedOut,
        setup: () =>
          Promise.resolve({ known: true, bound: true, publicBot: false, inServer: false }),
      }),
    );
    expect(await screen.findByRole("heading", { name: "Bot not in the server" })).toBeDefined();
    expect(screen.queryByRole("link")).toBeNull();
  });

  it("polls every 5 s and switches to sign-in once the bot joins, without a reload", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const setup = vi
      .fn<() => Promise<Setup>>()
      .mockResolvedValueOnce(notInServer)
      .mockResolvedValueOnce(notInServer)
      .mockResolvedValue(inServer);
    const { router } = renderApp(fakeApi({ me: signedOut, setup }), { path: "/m/cases" });
    await screen.findByRole("heading", { name: "Bot not in the server" });
    expect(setup).toHaveBeenCalledTimes(1);

    await tick(5_000);
    expect(setup).toHaveBeenCalledTimes(2);
    expect(screen.getByRole("heading", { name: "Bot not in the server" })).toBeDefined();

    await tick(5_000);
    const link = await screen.findByRole("link", { name: "Sign in with Discord" });
    expect(link.getAttribute("href")).toBe(`/auth/login?next=${encodeURIComponent("/m/cases")}`);
    expect(screen.queryByRole("heading", { name: "Bot not in the server" })).toBeNull();
    expect(router.state.location.pathname).toBe("/m/cases");

    // In the server: every 30 s from then on.
    await tick(25_000);
    expect(setup).toHaveBeenCalledTimes(3);
    await tick(5_000);
    expect(setup).toHaveBeenCalledTimes(4);
  });

  it("shows a removal while signed out within 30 s", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const setup = vi
      .fn<() => Promise<Setup>>()
      .mockResolvedValueOnce(inServer)
      .mockResolvedValue(notInServer);
    renderApp(fakeApi({ me: signedOut, setup }));
    await screen.findByRole("link", { name: "Sign in with Discord" });
    await tick(30_000);
    expect(await screen.findByRole("heading", { name: "Bot not in the server" })).toBeDefined();
  });

  it("says the bot is connecting before READY and polls until it is known", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const setup = vi
      .fn<() => Promise<Setup>>()
      .mockResolvedValueOnce(unknown)
      .mockResolvedValueOnce(unknown)
      .mockResolvedValue(notInServer);
    renderApp(fakeApi({ me: signedOut, setup }));
    expect(await screen.findByRole("heading", { name: "Bot connecting" })).toBeDefined();
    expect(screen.queryByRole("link")).toBeNull();
    await tick(5_000);
    expect(screen.getByRole("heading", { name: "Bot connecting" })).toBeDefined();
    await tick(5_000);
    expect(await screen.findByRole("heading", { name: "Bot not in the server" })).toBeDefined();
  });

  it("shows the sign-in when /api/setup fails, and keeps asking", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const setup = vi
      .fn<() => Promise<Setup>>()
      .mockRejectedValueOnce(apiError(500, "internal"))
      .mockResolvedValue(notInServer);
    renderApp(fakeApi({ me: signedOut, setup }));
    expect(await screen.findByRole("link", { name: "Sign in with Discord" })).toBeDefined();
    await tick(5_000);
    expect(await screen.findByRole("heading", { name: "Bot not in the server" })).toBeDefined();
  });

  it("keeps the last answer when a poll fails, and keeps polling", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const setup = vi
      .fn<() => Promise<Setup>>()
      .mockResolvedValueOnce(notInServer)
      .mockRejectedValueOnce(apiError(429, "rate_limited"))
      .mockResolvedValue(inServer);
    renderApp(fakeApi({ me: signedOut, setup }));
    await screen.findByRole("heading", { name: "Bot not in the server" });
    await tick(5_000);
    expect(setup).toHaveBeenCalledTimes(2);
    expect(screen.getByRole("heading", { name: "Bot not in the server" })).toBeDefined();
    expect(screen.queryByRole("link", { name: "Sign in with Discord" })).toBeNull();
    await tick(5_000);
    expect(await screen.findByRole("link", { name: "Sign in with Discord" })).toBeDefined();
  });

  it("keeps the callback's outcome on the sign-in when the bot is in the server", async () => {
    renderApp(fakeApi({ me: signedOut }), { path: "/?signin=denied" });
    const alert = await screen.findByRole("alert");
    expect(within(alert).getByText("Not staff")).toBeDefined();
  });

  it("isn't asked while signed in", async () => {
    const setup = vi.fn(() => Promise.resolve(notInServer));
    renderApp(fakeApi({ setup }));
    await screen.findByRole("heading", { name: "Overview" });
    expect(setup).not.toHaveBeenCalled();
  });
});
