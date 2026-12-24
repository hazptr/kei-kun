import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { apiError, fakeApi, feature, me, renderApp } from "@/test/app";
import type { Section } from "./sections";

const sectionsMe = (admin: boolean) =>
  me(
    {
      features: [
        feature({ name: "tags", title: "Tags" }),
        feature({ name: "levels", title: "Levels", mode: "shadow" }),
        feature({ name: "emoji", title: "Emoji", mode: "off" }),
      ],
      sections: [
        { name: "settings", title: "Settings", cap: "dashboard.use" },
        { name: "tags", title: "Tags", cap: "dashboard.use" },
        { name: "levels", title: "Levels", cap: "dashboard.use" },
        { name: "shadowlog", title: "Shadow log", cap: "dashboard.setup" },
        { name: "audit", title: "Audit log", cap: "dashboard.setup" },
      ],
    },
    { admin },
  );

function Boom(): never {
  throw new Error("secret detail");
}

const bundled: Section[] = [
  {
    name: "settings",
    routes: [
      { index: true, element: <h1>Settings page</h1> },
      { path: "boom", element: <Boom /> },
    ],
  },
  { name: "tags-empty" },
  { name: "antispam", tabs: [] },
  { name: "audit", routes: [{ index: true, element: <h1>Audit page</h1> }] },
  { name: "levels", tabs: [{ path: "board", label: "levels.board", page: () => <p>Board</p> }] },
  { name: "emoji", tabs: [] },
  { name: "shadowlog" },
];

async function navLabels(): Promise<string[]> {
  const nav = await screen.findByRole("navigation", { name: "Navigation" });
  return within(nav)
    .getAllByRole("link")
    .map((a) => a.textContent ?? "");
}

describe("shell", () => {
  it("lists Overview, the features with a page and their modes, then General, Access and Audit", async () => {
    renderApp(fakeApi({ me: () => Promise.resolve(sectionsMe(false)) }), { sections: bundled });
    expect(await navLabels()).toEqual([
      "Overview",
      "LevelsShadow",
      "EmojiOff",
      "General",
      "Access",
      "Audit",
    ]);
    expect(screen.queryByText("Admin")).toBeNull();
  });

  it("adds the Shadow log for who may see it, and the Admin badge for an Admin", async () => {
    renderApp(fakeApi({ me: () => Promise.resolve(sectionsMe(true)) }), { sections: bundled });
    expect(await navLabels()).toEqual([
      "Overview",
      "LevelsShadow",
      "EmojiOff",
      "General",
      "Access",
      "Shadow log",
      "Audit",
    ]);
    expect(screen.getByText("Admin")).toBeDefined();
  });

  it("doesn't list a feature this build has no pages for", async () => {
    renderApp(fakeApi({ me: () => Promise.resolve(sectionsMe(false)) }), { sections: bundled });
    const nav = await screen.findByRole("navigation", { name: "Navigation" });
    expect(within(nav).queryByRole("link", { name: "Tags" })).toBeNull();
    expect(within(nav).queryByText("Unavailable")).toBeNull();
  });

  it("opens a page from the navigation", async () => {
    const { user } = renderApp(fakeApi({ me: () => Promise.resolve(sectionsMe(false)) }), {
      sections: bundled,
    });
    await user.click(await screen.findByRole("link", { name: "General" }));
    expect(await screen.findByRole("heading", { name: "Settings page" })).toBeDefined();
    // Only the current page's entry is highlighted.
    expect(screen.getByRole("link", { name: "General" }).getAttribute("data-active")).toBe("true");
    expect(screen.getByRole("link", { name: "Overview" }).getAttribute("data-active")).toBe(
      "false",
    );
  });

  it.each([
    ["absent from /api/me", "/m/antispam"],
    ["admin-only for a non-Admin", "/m/audit"],
    ["not in this build", "/m/tags"],
  ])("shows a section %s as unavailable", async (_, path) => {
    renderApp(fakeApi({ me: () => Promise.resolve(sectionsMe(false)) }), {
      path,
      sections: bundled,
    });
    expect(await screen.findByRole("heading", { name: "Page unavailable" })).toBeDefined();
  });

  it.each([
    ["an unknown path under a section", "/m/settings/nowhere"],
    ["a section without routes", "/m/tags-empty"],
  ])("answers %s with Not found", async (_, path) => {
    const m = me({
      sections: [
        { name: "tags-empty", title: "Empty", cap: "dashboard.use" },
        ...sectionsMe(false).sections,
      ],
    });
    renderApp(fakeApi({ me: () => Promise.resolve(m) }), { path, sections: bundled });
    expect(await screen.findByRole("heading", { name: "Not found" })).toBeDefined();
  });

  it("shows a page that throws as Error., not the exception's text", async () => {
    vi.spyOn(console, "error").mockImplementation(() => undefined);
    renderApp(fakeApi({ me: () => Promise.resolve(sectionsMe(false)) }), {
      path: "/m/settings/boom",
      sections: bundled,
    });
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Error.");
    expect(alert.textContent).not.toContain("secret detail");
  });

  it("answers an unknown path with Not found", async () => {
    renderApp(fakeApi(), { path: "/nowhere" });
    expect(await screen.findByRole("heading", { name: "Not found" })).toBeDefined();
  });

  it("signs out through the API and shows the sign-in screen", async () => {
    const logout = vi.fn(() => Promise.resolve());
    const { user } = renderApp(fakeApi({ logout }));
    await user.click(await screen.findByRole("button", { name: "Sign out" }));
    expect(await screen.findByRole("link", { name: "Sign in with Discord" })).toBeDefined();
    expect(logout).toHaveBeenCalledOnce();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("stays signed in and names a failed sign-out", async () => {
    const logout = () => Promise.reject(apiError(403, "csrf", "Refused"));
    const { user } = renderApp(fakeApi({ logout }));
    await user.click(await screen.findByRole("button", { name: "Sign out" }));
    expect((await screen.findByRole("alert")).textContent).toBe("Sign-out failed: Refused");
    expect(screen.getByRole("navigation", { name: "Navigation" })).toBeDefined();
  });

  it("goes to the sign-in screen when another call finds the session gone", async () => {
    renderApp(fakeApi({ status: () => Promise.reject(apiError(401, "revoked")) }));
    expect(await screen.findByRole("link", { name: "Sign in with Discord" })).toBeDefined();
    expect(screen.getByRole("alert").textContent).toContain("Access revoked");
  });

  it("names Discord being unavailable and retries", async () => {
    const meFn = vi
      .fn()
      .mockRejectedValueOnce(apiError(503, "discord_unavailable", "Discord unreachable."))
      .mockResolvedValue(me());
    const { user } = renderApp(fakeApi({ me: meFn }));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toBe("Discord unavailableRetry");
    await user.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("navigation", { name: "Navigation" })).toBeDefined();
  });

  it("puts the navigation in a sheet on a phone", async () => {
    window.innerWidth = 390;
    const { user } = renderApp(fakeApi({ me: () => Promise.resolve(sectionsMe(false)) }), {
      sections: bundled,
    });
    const trigger = await screen.findByRole("button", { name: "Toggle sidebar" });
    expect(screen.queryByRole("navigation", { name: "Navigation" })).toBeNull();
    await user.click(trigger);
    const sheet = await screen.findByRole("dialog", { name: "Navigation" });
    await user.click(within(sheet).getByRole("link", { name: "General" }));
    expect(await screen.findByRole("heading", { name: "Settings page" })).toBeDefined();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("closes the phone sheet with its Close button", async () => {
    window.innerWidth = 390;
    const { user } = renderApp(fakeApi());
    const trigger = await screen.findByRole("button", { name: "Toggle sidebar" });
    expect(trigger.getAttribute("aria-expanded")).toBe("false");
    await user.click(trigger);
    const sheet = await screen.findByRole("dialog", { name: "Navigation" });
    expect(trigger.getAttribute("aria-expanded")).toBe("true");
    await user.click(within(sheet).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("keeps the desktop sidebar collapsed across a reload", async () => {
    const first = renderApp(fakeApi());
    const trigger = await screen.findByRole("button", { name: "Toggle sidebar" });
    expect(trigger.getAttribute("aria-expanded")).toBe("true");
    await first.user.click(trigger);
    expect(trigger.getAttribute("aria-expanded")).toBe("false");
    first.unmount();
    renderApp(fakeApi());
    const again = await screen.findByRole("button", { name: "Toggle sidebar" });
    expect(again.getAttribute("aria-expanded")).toBe("false");
  });
});
