import { onlineManager } from "@tanstack/react-query";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { PathAccess } from "@/api/gen/accessapi";
import { type Me, type Members, PathMembers } from "@/api/gen/dashboard";
import { apiError, deferred, renderApp } from "@/test/app";
import { server, viewer } from "@/test/features";
import { realAccess, realFeatures, realSettings } from "@/test/real";
import { sections } from "./sections";

// The search's dialog (ADR 0032 §10): how it opens, what it shows meanwhile, keys and focus.

const ana = "1188000000000000472";
const ben = "1188000000000000473";
const groupsPath = "/api/m/settings/groups";

const members: Members = {
  items: [
    { id: ana, name: "level ana", avatar: "", left: false },
    { id: ben, name: "", avatar: "", left: true },
  ],
};

interface Opts {
  readonly me?: Me;
  readonly path?: string;
  /** Answers by path, instead of the server's. */
  readonly gets?: Readonly<Record<string, () => Promise<unknown>>>;
}

/** The app over the bot's own settings and permissions; members answer `none` of them by default. */
function open({ me = viewer(realFeatures()), path = "/audit", gets = {} }: Opts = {}) {
  const s = server({
    me,
    groups: realSettings.groups,
    gets: { [PathAccess]: realAccess, [PathMembers]: { items: [] }, "/api/audit": page },
  });
  const asked: string[] = [];
  const api = {
    ...s.api,
    get: <T,>(url: string): Promise<T> => {
      asked.push(url);
      return (gets[url.split("?")[0] ?? ""]?.() as Promise<T> | undefined) ?? s.api.get<T>(url);
    },
  };
  return { ...renderApp(api, { path, sections }), asked };
}

const page = { items: [], next: "", people: {} };

const box = () => screen.findByRole("button", { name: "Search" });
const field = () => screen.findByRole("combobox", { name: "Search" });
const dialog = () => screen.queryByRole("dialog", { name: "Search" });
const textOf = (el: Element | null) => el?.textContent?.replace(/\s+/g, " ").trim();
const options = () => screen.queryAllByRole("option").map(textOf);
const active = async () => {
  const id = (await field()).getAttribute("aria-activedescendant") ?? "";
  return textOf(document.getElementById(id));
};

describe("the search opens", () => {
  it("from the box in the menu", async () => {
    const { user } = open();
    await user.click(await box());
    expect(document.activeElement).toBe(await field());
    // Nothing until something is typed.
    expect(options()).toEqual([]);
    expect(screen.queryByText("Nothing found")).toBeNull();
  });

  it.each(["/", "{Control>}k{/Control}", "{Meta>}k{/Meta}"])("with %s", async (keys) => {
    const { user } = open();
    await box();
    await user.keyboard(keys);
    expect(((await field()) as HTMLInputElement).value).toBe("");
  });

  it("in a field with Ctrl+K, not with /", async () => {
    const { user } = open({ path: "/m/tags/list", gets: { "/api/m/tags/tags": async () => page } });
    const input = await screen.findByRole("searchbox");
    await user.type(input, "a/b");
    expect((input as HTMLInputElement).value).toBe("a/b");
    expect(dialog()).toBeNull();
    await user.keyboard("{Control>}k{/Control}");
    await field();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(document.activeElement).toBe(input));
  });

  it("not over another dialog", async () => {
    const { user } = open();
    await box();
    const other = document.createElement("div");
    other.setAttribute("role", "alertdialog");
    document.body.append(other);
    await user.keyboard("/{Control>}k{/Control}");
    expect(dialog()).toBeNull();
    other.remove();
  });

  it("from the top bar on a phone, and over the menu's place", async () => {
    window.innerWidth = 390;
    const { user } = open();
    await user.click(await box());
    await field();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(dialog()).toBeNull());
    await user.click(screen.getByRole("button", { name: "Toggle sidebar" }));
    const menu = await screen.findByRole("dialog", { name: "Navigation" });
    await user.click(within(menu).getByRole("button", { name: "Search" }));
    const input = await field();
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Navigation" })).toBeNull());
    expect(document.activeElement).toBe(input);
  });

  it("from the top bar while the menu is collapsed", async () => {
    const { user } = open();
    await box();
    expect(within(screen.getByRole("banner")).queryByRole("button", { name: "Search" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Toggle sidebar" }));
    await user.click(within(screen.getByRole("banner")).getByRole("button", { name: "Search" }));
    await field();
  });
});

describe("the search shows", () => {
  it("each result with its place and mode, by kind, members last", async () => {
    const { user } = open({
      me: viewer(realFeatures({ levels: "shadow" })),
      gets: { [PathMembers]: () => Promise.resolve(members) },
    });
    await user.click(await box());
    await user.type(await field(), "level");
    await screen.findByRole("option", { name: "level ana" });
    const kinds = screen.getAllByRole("group").map((g) => g.getAttribute("aria-labelledby") ?? "");
    expect(kinds.map((id) => document.getElementById(id)?.textContent)).toEqual([
      "Pages",
      "Settings",
      "Access",
      "Members",
    ]);
    expect(options()[0]).toBe("Levels Shadow");
    expect(
      screen.getByRole("option", { name: "Level-up announcements Levels › Settings Shadow" }),
    ).toBeDefined();
    expect(screen.getByRole("option", { name: `${ben} Left` })).toBeDefined();
    expect(within(screen.getByRole("dialog")).getByRole("status").textContent).toBe(
      `Results: ${options().length}`,
    );
  });

  it("nothing before it knows everything but the members", async () => {
    const groups = deferred<unknown>();
    const { user } = open({ gets: { [groupsPath]: () => groups.promise } });
    await user.click(await box());
    await user.type(await field(), "level up");
    await waitFor(() => expect(options()).toEqual([]));
    groups.resolve(realSettings);
    expect(await screen.findByRole("option", { name: /^Level-up announcements/ })).toBeDefined();
  });

  it("Nothing found only once the members answered", async () => {
    const answer = deferred<unknown>();
    const { user, asked } = open({ gets: { [PathMembers]: () => answer.promise } });
    await user.click(await box());
    await user.type(await field(), "xyzzy");
    await waitFor(() => expect(asked).toContain(`${PathMembers}?q=xyzzy`));
    expect(screen.queryByText("Nothing found")).toBeNull();
    answer.resolve({ items: [] });
    expect(await screen.findByText("Nothing found")).toBeDefined();
    // Typed on: that was the answer to another text.
    await user.type(await field(), "z");
    expect(screen.queryByText("Nothing found")).toBeNull();
  });

  it("nothing of the members while offline", async () => {
    const { user } = open();
    await user.click(await box());
    await user.type(await field(), "xyzzy");
    await screen.findByText("Nothing found");
    onlineManager.setOnline(false);
    try {
      await user.type(await field(), "z");
      await act(() => new Promise((done) => setTimeout(done, 400)));
      expect(screen.queryByText("Nothing found")).toBeNull();
    } finally {
      act(() => onlineManager.setOnline(true));
    }
    expect(await screen.findByText("Nothing found")).toBeDefined();
  });

  it.each([
    ["the settings", groupsPath, "Levels"],
    ["the members", PathMembers, "Levels"],
  ])("Search failed over the rest when %s don't answer", async (_, path, first) => {
    const { user } = open({
      gets: { [path]: () => Promise.reject(apiError(500, "internal")) },
    });
    await user.click(await box());
    await user.type(await field(), "level");
    expect(await screen.findByText("Search failed")).toBeDefined();
    expect(options()[0]).toBe(first);
  });

  it("no settings to who can't see them, and doesn't ask for them", async () => {
    const { user, asked } = open({
      me: viewer(realFeatures(), ["dashboard.use", "dashboard.audit"]),
    });
    await user.click(await box());
    await user.type(await field(), "cooldown");
    expect(await screen.findByText("Nothing found")).toBeDefined();
    expect(asked).not.toContain(groupsPath);
  });
});

describe("a result", () => {
  it("is picked with the arrows and Enter, and takes the focus on its page", async () => {
    const { user, router } = open({ gets: { "/api/m/levels/rewards": () => new Promise(never) } });
    await user.click(await box());
    await user.type(await field(), "tags cooldown");
    await screen.findByRole("option", { name: /^Cooldown/ });
    await user.clear(await field());
    await user.type(await field(), "cooldown");
    await waitFor(() => expect(options().length).toBeGreaterThan(2));
    expect(await active()).toBe(options()[0]);
    await user.keyboard("{ArrowDown}");
    expect(await active()).toBe(options()[1]);
    await user.keyboard("{ArrowUp}{ArrowUp}");
    expect(await active()).toBe(options().at(-1));
    await user.keyboard("{ArrowDown}{Enter}");
    await waitFor(() => expect(document.activeElement?.textContent).toBe("Cooldown"));
    expect(document.activeElement?.hasAttribute("data-setting-name")).toBe(true);
    expect(dialog()).toBeNull();
    expect(router.state.location).toMatchObject({
      pathname: "/m/tags/settings",
      hash: "#cooldown",
    });
  });

  it("on the page that is open already takes the focus too", async () => {
    const { user } = open({ path: "/m/tags/settings" });
    await screen.findByText("Cooldown");
    await user.keyboard("{Control>}k{/Control}");
    await user.type(await field(), "tags cooldown");
    await user.click(await screen.findByRole("option", { name: /^Cooldown/ }));
    await waitFor(() => expect(document.activeElement?.textContent).toBe("Cooldown"));
  });

  it("that is open already adds nothing to go back through", async () => {
    const { user, router } = open();
    for (const _ of [1, 2]) {
      await user.keyboard("{Control>}k{/Control}");
      await user.type(await field(), "tags cooldown");
      await user.click(await screen.findByRole("option", { name: /^Cooldown/ }));
      await waitFor(() => expect(document.activeElement?.textContent).toBe("Cooldown"));
    }
    await act(() => router.navigate(-1));
    expect(router.state.location.pathname).toBe("/audit");
  });

  it("isn't picked by the Enter that ends a composition", async () => {
    const { user, router } = open();
    await user.click(await box());
    const input = await field();
    await user.type(input, "levels");
    await waitFor(() => expect(options()).not.toEqual([]));
    fireEvent.keyDown(input, { key: "Enter", keyCode: 229 });
    expect(router.state.location.pathname).toBe("/audit");
  });

  it("asks first with unsaved changes", async () => {
    const { user, router } = open({ path: "/m/emoji/settings" });
    await user.click(await screen.findByRole("switch", { name: "7TV" }));
    await user.keyboard("{Control>}k{/Control}");
    await user.type(await field(), "tags cooldown");
    await user.click(await screen.findByRole("option", { name: /^Cooldown/ }));
    const ask = await screen.findByRole("alertdialog", { name: "Unsaved changes" });
    await user.click(within(ask).getByRole("button", { name: "Stay" }));
    expect(router.state.location.pathname).toBe("/m/emoji/settings");
  });
});

const never = () => undefined;

it("Escape gives the focus back", async () => {
  const { user } = open();
  await user.click(await box());
  await field();
  await user.keyboard("{Escape}");
  const back = await box();
  await waitFor(() => expect(document.activeElement).toBe(back));
});

it("Escape gives the focus to nothing when nothing had it", async () => {
  const { user } = open();
  await box();
  await user.keyboard("/");
  await field();
  await user.keyboard("{Escape}");
  await waitFor(() => expect(dialog()).toBeNull());
  expect(document.activeElement).toBe(document.body);
});

it("keeps to what the on-screen keyboard leaves", async () => {
  const view = Object.assign(new EventTarget(), { height: 700 });
  vi.stubGlobal("visualViewport", view);
  const { user } = open();
  await user.click(await box());
  const room = async () =>
    (await field()).closest<HTMLElement>("[style]")?.style.getPropertyValue("--room");
  expect(await room()).toBe("700px");
  view.height = 380;
  act(() => {
    view.dispatchEvent(new Event("resize"));
  });
  expect(await room()).toBe("380px");
  vi.unstubAllGlobals();
});
