import { focusManager } from "@tanstack/react-query";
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
const setupInvite =
  "https://discord.com/oauth2/authorize?client_id=1&scope=bot+applications.commands&permissions=8";
const notAdded: Setup = {
  known: true,
  bound: false,
  publicBot: false,
  inServer: false,
  inviteUrl: setupInvite,
};
const publicBot: Setup = { known: true, bound: false, publicBot: true, inServer: false };
const unboundUnknown: Setup = { known: false, bound: false, publicBot: false, inServer: false };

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

  it("unbound: offers Add to server with the setup link in a new tab, and no sign-in", async () => {
    renderApp(fakeApi({ me: signedOut, setup: () => Promise.resolve(notAdded) }));
    expect(await screen.findByRole("heading", { name: "Bot not added" })).toBeDefined();
    const add = screen.getByRole("link", { name: "Add to server (opens in a new tab)" });
    expect(add.getAttribute("href")).toBe(setupInvite);
    expect(add.getAttribute("target")).toBe("_blank");
    expect(add.getAttribute("rel")).toBe("noopener noreferrer");
    expect(screen.queryByRole("link", { name: /Sign in/ })).toBeNull();
    expect(screen.queryByRole("heading", { name: "Sign in" })).toBeNull();
    expect(document.body.textContent).not.toContain("discord.com");
  });

  it("unbound with Public Bot on: says so, with no button and no sign-in", async () => {
    renderApp(fakeApi({ me: signedOut, setup: () => Promise.resolve(publicBot) }));
    expect(await screen.findByRole("heading", { name: "Public Bot on" })).toBeDefined();
    expect(screen.getByText("Turn off Public Bot in the Developer Portal.")).toBeDefined();
    expect(screen.queryByRole("link")).toBeNull();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("unbound and public: ignores a link the answer shouldn't carry", async () => {
    renderApp(
      fakeApi({
        me: signedOut,
        setup: () => Promise.resolve({ ...publicBot, inviteUrl: setupInvite }),
      }),
    );
    expect(await screen.findByRole("heading", { name: "Public Bot on" })).toBeDefined();
    expect(screen.queryByRole("link")).toBeNull();
  });

  it("unbound and not known yet: says the bot is connecting", async () => {
    renderApp(fakeApi({ me: signedOut, setup: () => Promise.resolve(unboundUnknown) }));
    expect(await screen.findByRole("heading", { name: "Bot connecting" })).toBeDefined();
    expect(screen.queryByRole("link")).toBeNull();
  });

  it("unbound: shows the title without a button when there is no link", async () => {
    renderApp(
      fakeApi({
        me: signedOut,
        setup: () =>
          Promise.resolve({ known: true, bound: false, publicBot: false, inServer: false }),
      }),
    );
    expect(await screen.findByRole("heading", { name: "Bot not added" })).toBeDefined();
    expect(screen.queryByRole("link")).toBeNull();
  });

  it("follows Public Bot turned off, then the bot added, polling every 5 s", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const setup = vi
      .fn<() => Promise<Setup>>()
      .mockResolvedValueOnce(publicBot)
      .mockResolvedValueOnce(notAdded)
      .mockResolvedValue(inServer);
    renderApp(fakeApi({ me: signedOut, setup }));
    await screen.findByRole("heading", { name: "Public Bot on" });
    await tick(5_000);
    expect(await screen.findByRole("heading", { name: "Bot not added" })).toBeDefined();
    await tick(5_000);
    expect(await screen.findByRole("link", { name: "Sign in with Discord" })).toBeDefined();
    expect(setup).toHaveBeenCalledTimes(3);
  });

  it("keeps polling every 5 s while unbound, whatever inServer says", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const setup = vi.fn(() => Promise.resolve({ ...notAdded, inServer: true }));
    renderApp(fakeApi({ me: signedOut, setup }));
    await screen.findByRole("heading", { name: "Bot not added" });
    expect(setup).toHaveBeenCalledTimes(1);
    await tick(5_000);
    expect(setup).toHaveBeenCalledTimes(2);
    await tick(5_000);
    expect(setup).toHaveBeenCalledTimes(3);
  });

  it("shows Bot connecting from the bind through the handoff gap, retrying in 5 s", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    // Bound: the setup server reports not known until it stops; polls then fail until the full
    // dashboard listens.
    const setup = vi
      .fn<() => Promise<Setup>>()
      .mockResolvedValueOnce(notAdded)
      .mockResolvedValueOnce(unboundUnknown)
      .mockRejectedValueOnce(apiError(0, "network"))
      .mockRejectedValueOnce(apiError(502, "bad_gateway"))
      .mockResolvedValue(inServer);
    renderApp(fakeApi({ me: signedOut, setup }));
    await screen.findByRole("heading", { name: "Bot not added" });

    await tick(5_000);
    expect(await screen.findByRole("heading", { name: "Bot connecting" })).toBeDefined();
    expect(screen.queryByRole("link")).toBeNull();

    await tick(5_000);
    expect(setup).toHaveBeenCalledTimes(3);
    expect(screen.getByRole("heading", { name: "Bot connecting" })).toBeDefined();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByRole("link")).toBeNull();

    await tick(5_000);
    expect(setup).toHaveBeenCalledTimes(4);
    expect(screen.getByRole("heading", { name: "Bot connecting" })).toBeDefined();

    await tick(5_000);
    expect(await screen.findByRole("link", { name: "Sign in with Discord" })).toBeDefined();
    expect(setup).toHaveBeenCalledTimes(5);
    // Bound and in: every 30 s from then on.
    await tick(25_000);
    expect(setup).toHaveBeenCalledTimes(5);
    await tick(5_000);
    expect(setup).toHaveBeenCalledTimes(6);
  });

  it("keeps an unbound answer when a poll fails, and retries in 5 s", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const setup = vi
      .fn<() => Promise<Setup>>()
      .mockResolvedValueOnce(notAdded)
      .mockRejectedValueOnce(apiError(0, "network"))
      .mockResolvedValue(publicBot);
    renderApp(fakeApi({ me: signedOut, setup }));
    await screen.findByRole("heading", { name: "Bot not added" });
    await tick(5_000);
    expect(setup).toHaveBeenCalledTimes(2);
    expect(screen.getByRole("heading", { name: "Bot not added" })).toBeDefined();
    expect(screen.getByRole("link", { name: "Add to server (opens in a new tab)" })).toBeDefined();
    await tick(5_000);
    expect(await screen.findByRole("heading", { name: "Public Bot on" })).toBeDefined();
  });

  it("polls again in 5 s, not 30 s, when a poll fails after settling", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const setup = vi
      .fn<() => Promise<Setup>>()
      .mockResolvedValueOnce(inServer)
      .mockRejectedValueOnce(apiError(0, "network"))
      .mockResolvedValue(inServer);
    renderApp(fakeApi({ me: signedOut, setup }));
    await screen.findByRole("link", { name: "Sign in with Discord" });
    await tick(30_000);
    expect(setup).toHaveBeenCalledTimes(2);
    expect(screen.getByRole("link", { name: "Sign in with Discord" })).toBeDefined();
    await tick(5_000);
    expect(setup).toHaveBeenCalledTimes(3);
  });

  it("keeps polling while the tab is in the background", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const setup = vi.fn(() => Promise.resolve(notAdded));
    renderApp(fakeApi({ me: signedOut, setup }));
    await screen.findByRole("heading", { name: "Bot not added" });
    try {
      focusManager.setFocused(false);
      await tick(5_000);
      expect(setup).toHaveBeenCalledTimes(2);
      await tick(5_000);
      expect(setup).toHaveBeenCalledTimes(3);
    } finally {
      focusManager.setFocused(undefined);
    }
  });

  it("bound: ignores publicBot", async () => {
    renderApp(
      fakeApi({ me: signedOut, setup: () => Promise.resolve({ ...notInServer, publicBot: true }) }),
    );
    expect(await screen.findByRole("heading", { name: "Bot not in the server" })).toBeDefined();
    expect(screen.queryByRole("heading", { name: "Public Bot on" })).toBeNull();
    expect(
      screen.getByRole("link", { name: "Add to server (opens in a new tab)" }).getAttribute("href"),
    ).toBe(invite);
  });

  it("announces the title in a polite live region", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const setup = vi
      .fn<() => Promise<Setup>>()
      .mockResolvedValueOnce(unboundUnknown)
      .mockResolvedValue(notAdded);
    renderApp(fakeApi({ me: signedOut, setup }));
    const heading = await screen.findByRole("heading", { name: "Bot connecting" });
    const region = heading.closest('[role="status"]');
    expect(region).not.toBeNull();
    await tick(5_000);
    await screen.findByRole("heading", { name: "Bot not added" });
    // The same region, its text changed: announced.
    expect(screen.getByRole("heading", { name: "Bot not added" }).closest('[role="status"]')).toBe(
      region,
    );
  });

  it("moves focus to the sign-in button when it was on Add to server", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const setup = vi
      .fn<() => Promise<Setup>>()
      .mockResolvedValueOnce(notInServer)
      .mockResolvedValue(inServer);
    renderApp(fakeApi({ me: signedOut, setup }));
    await screen.findByRole("heading", { name: "Bot not in the server" });
    act(() => screen.getByRole("link", { name: "Add to server (opens in a new tab)" }).focus());
    await tick(5_000);
    const signIn = await screen.findByRole("link", { name: "Sign in with Discord" });
    expect(document.activeElement).toBe(signIn);
  });

  it("moves focus to the heading on the swap to sign-in when it wasn't in the card", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const setup = vi
      .fn<() => Promise<Setup>>()
      .mockResolvedValueOnce(unknown)
      .mockResolvedValue(inServer);
    renderApp(fakeApi({ me: signedOut, setup }));
    await screen.findByRole("heading", { name: "Bot connecting" });
    expect(document.activeElement).toBe(document.body);
    await tick(5_000);
    const heading = await screen.findByRole("heading", { name: "Sign in" });
    expect(document.activeElement).toBe(heading);
  });

  it("leaves focus alone when the sign-in is the first screen", async () => {
    renderApp(fakeApi({ me: signedOut }));
    await screen.findByRole("link", { name: "Sign in with Discord" });
    expect(document.activeElement).toBe(document.body);
  });

  it("keeps the callback's outcome on the sign-in when the bot is in the server", async () => {
    renderApp(fakeApi({ me: signedOut }), { path: "/?signin=denied" });
    const alert = await screen.findByRole("alert");
    expect(within(alert).getByText("No dashboard access")).toBeDefined();
  });

  it("isn't asked while signed in", async () => {
    const setup = vi.fn(() => Promise.resolve(notInServer));
    renderApp(fakeApi({ setup }));
    await screen.findByRole("heading", { name: "Overview" });
    expect(setup).not.toHaveBeenCalled();
  });
});
