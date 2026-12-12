import { act, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Brand } from "@/api/gen/dashboard";
import { apiError, brand, fakeApi, renderApp } from "@/test/app";
import { avatarUrl, defaultAvatarUrl } from "./avatar";
import { brandStorageKey } from "./brand";
import { brandKey } from "./query";

/** Moves fake time on by ms and lets the app settle. */
function tick(ms: number) {
  return act(() => vi.advanceTimersByTimeAsync(ms));
}

const signedOut = () => Promise.reject(apiError(401, "unauthenticated"));
const sidebarName = "[data-sidebar=header] span";
const never = () => new Promise<Brand>(() => undefined);

/** Makes every image load (ok) or fail, as the avatar probes it. */
function images(ok: boolean) {
  class FakeImage extends EventTarget {
    src = "";
    crossOrigin: string | null = null;
    readonly complete = true;
    readonly naturalWidth = ok ? 64 : 0;
  }
  vi.stubGlobal("Image", FakeImage);
}

/** The img elements under el, by src. */
function srcs(el: HTMLElement): string[] {
  return [...el.querySelectorAll("img")].map((i) => i.getAttribute("src") ?? "");
}

describe("brand", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.useRealTimers();
    document.head.querySelector("link[rel=icon]")?.remove();
  });

  it("shows the bot's avatar and name in the shell header and sets the title", async () => {
    images(true);
    renderApp(fakeApi());
    const header = await screen.findByText("Helper", { selector: "[data-sidebar=header] span" });
    const sidebar = header.closest<HTMLElement>("[data-sidebar=header]");
    if (sidebar === null) {
      throw new Error("no sidebar header");
    }
    expect(srcs(sidebar)).toEqual([
      "https://cdn.discordapp.com/avatars/1215000000012582914/abc123.png?size=128",
    ]);
    await waitFor(() => expect(document.title).toBe("Helper"));
  });

  it("shows the bot on the sign-in screen", async () => {
    images(true);
    renderApp(fakeApi({ me: signedOut }));
    expect(await screen.findByRole("heading", { level: 1, name: "Helper" })).toBeDefined();
    expect(screen.getByRole("link", { name: "Sign in with Discord" })).toBeDefined();
    expect(srcs(document.body)).toEqual([
      "https://cdn.discordapp.com/avatars/1215000000012582914/abc123.png?size=128",
    ]);
  });

  it("shows the bot on the setup screen", async () => {
    renderApp(
      fakeApi({
        me: signedOut,
        setup: () =>
          Promise.resolve({ known: true, bound: true, publicBot: false, inServer: false }),
      }),
    );
    expect(await screen.findByRole("heading", { name: "Bot not in the server" })).toBeDefined();
    expect(screen.getByRole("heading", { level: 1, name: "Helper" })).toBeDefined();
  });

  it("shows the placeholder name and its initial while loading", async () => {
    images(true);
    renderApp(fakeApi({ me: signedOut, brand: never }));
    const h1 = await screen.findByRole("heading", { level: 1, name: "Dashboard" });
    expect(document.title).toBe("Dashboard");
    expect(srcs(document.body)).toEqual([]);
    expect(within(h1.parentElement ?? document.body).getByText("D")).toBeDefined();
    expect(document.body.textContent).not.toContain("kei-kun");
  });

  it("keeps the placeholder while the bot isn't known", async () => {
    renderApp(
      fakeApi({ me: signedOut, brand: () => Promise.resolve(brand({ known: false, name: "" })) }),
    );
    expect(await screen.findByRole("heading", { level: 1, name: "Dashboard" })).toBeDefined();
    expect(document.title).toBe("Dashboard");
  });

  it("keeps the placeholder when /api/brand fails", async () => {
    renderApp(
      fakeApi({ me: signedOut, brand: () => Promise.reject(apiError(429, "rate_limited")) }),
    );
    expect(await screen.findByRole("heading", { level: 1, name: "Dashboard" })).toBeDefined();
    expect(screen.getByRole("link", { name: "Sign in with Discord" })).toBeDefined();
  });

  it("falls back to the initial when the avatar fails to load", async () => {
    images(false);
    renderApp(fakeApi({ me: signedOut }));
    const h1 = await screen.findByRole("heading", { level: 1, name: "Helper" });
    expect(srcs(document.body)).toEqual([]);
    expect(await within(h1.parentElement ?? document.body).findByText("H")).toBeDefined();
  });

  it("uses Discord's default avatar when the bot has none", async () => {
    images(true);
    renderApp(fakeApi({ me: signedOut, brand: () => Promise.resolve(brand({ avatar: "" })) }));
    await screen.findByRole("heading", { level: 1, name: "Helper" });
    await waitFor(() =>
      expect(srcs(document.body)).toEqual(["https://cdn.discordapp.com/embed/avatars/3.png"]),
    );
  });

  it("follows a new name", async () => {
    let current = brand();
    const { queryClient } = renderApp(
      fakeApi({ me: signedOut, brand: () => Promise.resolve(current) }),
    );
    await screen.findByRole("heading", { level: 1, name: "Helper" });
    current = brand({ name: "Renamed" });
    await queryClient.refetchQueries({ queryKey: brandKey });
    expect(await screen.findByRole("heading", { level: 1, name: "Renamed" })).toBeDefined();
    await waitFor(() => expect(document.title).toBe("Renamed"));
  });

  it("points the tab icon at the avatar", async () => {
    const link = document.createElement("link");
    link.rel = "icon";
    link.href = "/favicon.png";
    document.head.append(link);
    renderApp(fakeApi({ me: signedOut }));
    await screen.findByRole("heading", { level: 1, name: "Helper" });
    await waitFor(() =>
      expect(link.href).toBe(
        "https://cdn.discordapp.com/avatars/1215000000012582914/abc123.png?size=64",
      ),
    );
  });

  it("shows the last load's brand at once, then the answer", async () => {
    images(true);
    window.localStorage.setItem(brandStorageKey, JSON.stringify(brand({ name: "Cached Bot" })));
    let answer: (b: Brand) => void = () => undefined;
    const pending = new Promise<Brand>((r) => {
      answer = r;
    });
    renderApp(fakeApi({ me: signedOut, brand: () => pending }));
    expect(await screen.findByRole("heading", { level: 1, name: "Cached Bot" })).toBeDefined();
    expect(document.title).toBe("Cached Bot");
    expect(srcs(document.body)).toEqual([
      "https://cdn.discordapp.com/avatars/1215000000012582914/abc123.png?size=128",
    ]);
    answer(brand({ name: "Fresh Bot" }));
    expect(await screen.findByRole("heading", { level: 1, name: "Fresh Bot" })).toBeDefined();
    expect(JSON.parse(window.localStorage.getItem(brandStorageKey) ?? "{}").name).toBe("Fresh Bot");
  });

  it("ignores a malformed stored brand", async () => {
    window.localStorage.setItem(brandStorageKey, "{not json");
    renderApp(fakeApi({ me: signedOut, brand: never }));
    expect(await screen.findByRole("heading", { level: 1, name: "Dashboard" })).toBeDefined();
  });

  it("keeps the avatar and shows the placeholder name when the name is empty", async () => {
    images(true);
    renderApp(fakeApi({ me: signedOut, brand: () => Promise.resolve(brand({ name: "" })) }));
    await waitFor(() =>
      expect(srcs(document.body)).toEqual([
        "https://cdn.discordapp.com/avatars/1215000000012582914/abc123.png?size=128",
      ]),
    );
    expect(screen.getByRole("heading", { level: 1, name: "Dashboard" })).toBeDefined();
  });

  it("takes the initial by code point", async () => {
    images(false);
    renderApp(fakeApi({ me: signedOut, brand: () => Promise.resolve(brand({ name: "😀 Bot" })) }));
    const h1 = await screen.findByRole("heading", { level: 1, name: "😀 Bot" });
    expect(await within(h1.parentElement ?? document.body).findByText("😀")).toBeDefined();
  });

  it("asks every 5 s until the bot is known, then every 5 minutes", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const fn = vi
      .fn<() => Promise<Brand>>()
      .mockResolvedValueOnce(brand({ known: false, name: "" }))
      .mockResolvedValue(brand());
    renderApp(fakeApi({ brand: fn }));
    await screen.findByText("Dashboard", { selector: sidebarName });
    expect(fn).toHaveBeenCalledTimes(1);
    await tick(4_000);
    expect(fn).toHaveBeenCalledTimes(1);
    await tick(1_000);
    expect(fn).toHaveBeenCalledTimes(2);
    expect(await screen.findByText("Helper", { selector: sidebarName })).toBeDefined();
    await tick(295_000 - 1_000);
    expect(fn).toHaveBeenCalledTimes(2);
    await tick(6_000);
    expect(fn).toHaveBeenCalledTimes(3);
  });

  it("doesn't retry a failure; the next poll asks again", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const fn = vi.fn<() => Promise<Brand>>().mockRejectedValue(apiError(500, "internal"));
    renderApp(fakeApi({ brand: fn }), { retry: true });
    await screen.findByText("Dashboard", { selector: sidebarName });
    await tick(4_000);
    expect(fn).toHaveBeenCalledTimes(1);
    await tick(1_000);
    expect(fn).toHaveBeenCalledTimes(2);
  });
});

describe("avatar URLs", () => {
  it.each([
    ["new username system", "1215000000012582914", "0", 3],
    ["new username system, index 0", "1215000000000000002", "0", 0],
    ["legacy discriminator", "1215000000012582914", "1337", 2],
    ["legacy discriminator mod 5 is 0", "1215000000012582914", "0005", 0],
    ["bad ID", "x", "0", 0],
  ])("default avatar: %s", (_, id, disc, index) => {
    expect(defaultAvatarUrl(id, disc)).toBe(
      `https://cdn.discordapp.com/embed/avatars/${index}.png`,
    );
  });

  it("builds the CDN URL at the given size, '' without a hash", () => {
    expect(avatarUrl({ id: "1", avatar: "h" })).toBe(
      "https://cdn.discordapp.com/avatars/1/h.png?size=64",
    );
    expect(avatarUrl({ id: "1", avatar: "h" }, 128)).toBe(
      "https://cdn.discordapp.com/avatars/1/h.png?size=128",
    );
    expect(avatarUrl({ id: "1", avatar: "" })).toBe("");
  });
});
