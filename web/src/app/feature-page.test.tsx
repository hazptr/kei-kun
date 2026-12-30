import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { PathAccess } from "@/api/gen/accessapi";
import type { FeatureModule } from "@/api/gen/dashboard";
import type { Group } from "@/api/gen/settingsapi";
import { ApiError } from "@/app/api";
import { sections } from "@/app/sections";
import { account } from "@/sections/github/fixtures";
import { accountPath } from "@/sections/github/model";
import * as stickies from "@/sections/sticky/fixtures";
import { problem, settled } from "@/test/app";
import { adminCaps, features, open, type ServerOpts, server, viewer } from "@/test/features";
import { field, group } from "@/test/settings";
import { accessDoc } from "./access-fixtures";

/** A group with one switch per key. */
function groupOf(name: string, title: string, ...keys: string[]): Group {
  return group({
    name,
    title,
    sections: keys.map((key) => ({
      title: `Card ${key}`,
      scopes: [],
      fields: [field({ key, kind: "bool", label: key, value: false })],
    })),
  });
}

const groups = [
  groupOf("shared", "General", "log_mod"),
  groupOf("extensions", "Extension list", "note"),
  ...["mod", "modlog", "antispam", "tags", "extannounce", "extlookup", "emoji"].map((name) =>
    groupOf(name, name, "note", ...(name === "modlog" ? ["log_messages"] : [])),
  ),
  groupOf("levels", "Levels", "cooldown", "reward_roles", "reward_mode"),
  groupOf("github", "GitHub", "hints", "references"),
  groupOf("filing", "Issue filing", "mode", "forms"),
];

function running(name: string, over: Partial<FeatureModule> = {}): FeatureModule {
  return {
    name,
    label: name,
    modes: ["off", "shadow", "on"],
    running: "on",
    stored: "on",
    problems: [],
    silent: [],
    offNote: "",
    onNote: "",
    ...over,
  };
}

/** Every feature running as `modes` says, else On, those of `over` as given. */
function site(
  modes: Readonly<Record<string, string>> = {},
  over: readonly FeatureModule[] = [],
  opts: ServerOpts & { readonly caps?: readonly string[]; readonly down?: readonly string[] } = {},
) {
  const all = features(modes);
  const modules = all.map(
    ({ name, mode }) =>
      over.find((f) => f.name === name) ?? running(name, { running: mode, stored: mode }),
  );
  return server({
    me: viewer(all, opts.caps ?? adminCaps, opts.down),
    groups,
    modules: {
      version: 1,
      features: modules,
      problems: [],
      restart: { available: true, startedAt: "2026-12-18T10:00:00Z" },
    },
    ...opts,
  });
}

/** The tabs in the bar, the open one in brackets. */
async function tabs(title: string) {
  const bar = await screen.findByRole("navigation", { name: title });
  return within(bar)
    .getAllByRole("link")
    .map((a) => (a.getAttribute("aria-current") === "page" ? `[${a.textContent}]` : a.textContent));
}

describe("old addresses", () => {
  // What Discord messages and bookmarks hold.
  it.each([
    ["/modules", "/"],
    ["/m/settings/modules", "/"],
    ["/m/settings", "/m/settings/shared"],
    ["/m/settings/shared", "/m/settings/shared"],
    ["/m/settings/extensions#note", "/m/settings/extensions#note"],
    ["/m/settings/antispam", "/m/antispam/settings"],
    ["/m/settings/github#hints", "/m/github/settings#hints"],
    ["/m/settings/github?restore=5", "/m/github/settings?restore=5"],
    ["/m/settings/extlookup", "/m/extlookup/settings"],
    ["/m/settings/levels", "/m/levels/settings"],
    ["/m/settings/levels#cooldown", "/m/levels/settings#cooldown"],
    ["/m/settings/levels#reward_roles", "/m/levels/rewards#reward_roles"],
    ["/m/levels/settings#reward_roles", "/m/levels/rewards#reward_roles"],
    ["/m/settings/shared#log_messages", "/m/modlog/settings#log_messages"],
    ["/m/settings/filing#mode", "/m/github/filing#mode"],
    ["/m/github/setup", "/m/github/filing"],
    ["/m/github", "/m/github/issues"],
    ["/m/tags", "/m/tags/list"],
    ["/m/tags?q=faq", "/m/tags/list?q=faq"],
    ["/m/autoresp?q=log", "/m/autoresp/rules?q=log"],
    ["/m/sticky", "/m/sticky/list"],
    ["/m/botmsg", "/m/botmsg/sent"],
    ["/m/updates", "/m/updates/up"],
    ["/m/emoji", "/m/emoji/list"],
    ["/m/mod", "/m/mod/cases"],
    ["/m/modlog?user=1", "/m/modlog/messages?user=1"],
    ["/m/antispam", "/m/antispam/hits"],
    ["/m/levels", "/m/levels/leaderboard"],
    ["/m/shadowlog?module=tags", "/m/shadowlog?module=tags"],
  ])("%s opens %s", async (from, to) => {
    const { router } = open(from, site());
    const at = () => {
      const { pathname, search, hash } = router.state.location;
      return `${pathname}${search}${hash}`;
    };
    await screen.findByRole("heading", { level: 1 });
    await waitFor(() => expect(at()).toBe(to));
    expect(screen.queryByText("Page unavailable")).toBeNull();
    expect(screen.queryByText("Not found")).toBeNull();
  });
});

/** The features whose content is prepared while they are Off. */
const prepared = ["tags", "autoresp", "sticky", "updates", "levels"];

describe("a feature that is Off or down", () => {
  /** Every address of a feature's own: its tabs, their old ones and what they lead to. */
  const addresses = sections
    .filter((s) => s.tabs !== undefined)
    .flatMap((s) =>
      [
        ...(s.tabs ?? []).flatMap((tab) => [tab.path, ...(tab.was ?? [])]),
        ...(s.routes ?? []).map((r) => (r.path ?? "").replace(/:\w+/, "5")),
      ].map((path) => [s.name, path] as const),
    );
  /** Where `path` of a feature without its section ends: Filing stays, and Anti-spam's hits while it
   * is Off. */
  const end = (name: string, path: string, off: boolean) => {
    if (name === "sticky" || name === "botmsg") {
      return `/m/${name}`;
    }
    if (name === "github" && ["filing", "setup"].includes(path)) {
      return "/m/github/filing";
    }
    return name === "antispam" && off ? "/m/antispam/hits" : `/m/${name}/settings`;
  };

  it.each(addresses)("%s/%s opens what is there of it", async (name, path) => {
    for (const off of prepared.includes(name) ? [false] : [true, false]) {
      const s = off ? site({ [name]: "off" }) : site({}, [], { down: [name] });
      const { router, unmount } = open(`/m/${name}/${path}`, s);
      await screen.findByRole("heading", { level: 1 });
      await waitFor(() => expect(router.state.location.pathname).toBe(end(name, path, off)));
      expect(screen.queryByText("Page unavailable")).toBeNull();
      unmount();
    }
  });
});

describe("a feature's tabs", () => {
  it.each([
    ["mod", "Moderation", ["[Cases]", "Settings", "Active", "Channels"]],
    ["modlog", "Logging", ["[Messages]", "Settings"]],
    ["antispam", "Anti-spam", ["[Honeypot hits]", "Settings"]],
    ["tags", "Tags", ["[Tags]", "Settings", "Import"]],
    ["autoresp", "Auto responses", ["[Rules]", "Settings", "Import"]],
    ["updates", "Status updates", ["[Up]", "Settings", "Drafts", "Ended"]],
    ["levels", "Levels", ["[Leaderboard]", "Settings", "Rewards", "Cards", "Import"]],
    ["github", "GitHub", ["[Issues]", "Settings", "Filing", "Fixes"]],
    ["emoji", "Emoji", ["[Emoji]", "Settings"]],
  ])("of %s, for an admin", async (name, title, want) => {
    open(`/m/${name}`, site());
    await waitFor(async () => expect(await tabs(title)).toEqual(want));
  });

  it("are left out where there is only one", async () => {
    open("/m/extlookup", site());
    await screen.findByRole("form", { name: "extlookup" });
    expect(screen.queryByRole("navigation", { name: "Extension lookup" })).toBeNull();
  });

  it("stay where the viewer moved the bar", async () => {
    open("/m/levels/leaderboard", site());
    const bar = await screen.findByRole("navigation", { name: "Levels" });
    await screen.findByRole("radiogroup", { name: "Mode: levels" });
    await settled();
    // Wide enough to be cut: the edges' arrows come and go with the scrolling.
    Object.defineProperties(bar, { scrollWidth: { value: 400 }, clientWidth: { value: 300 } });
    bar.scrollLeft = 60;
    fireEvent.scroll(bar);
    await settled();
    expect(bar.scrollLeft).toBe(60);
  });

  it("are the ones the viewer holds", async () => {
    open("/m/github", site({}, [], { caps: ["dashboard.use"] }));
    await waitFor(async () => expect(await tabs("GitHub")).toEqual(["[Filing]", "Fixes"]));
  });

  it("of an Off feature are those that work then", async () => {
    const { router } = open("/m/github", site({ github: "off" }));
    await waitFor(async () => expect(await tabs("GitHub")).toEqual(["[Settings]", "Filing"]));
    await router.navigate("/m/github/filing");
    await screen.findByRole("form", { name: "Issue filing" });
    await router.navigate("/m/github/issues");
    await waitFor(async () => expect(await tabs("GitHub")).toEqual(["[Settings]", "Filing"]));
  });

  it("keep a tab the viewer may not open closed, whatever the address", async () => {
    const { router } = open("/m/levels/import", site({}, [], { caps: ["dashboard.use"] }));
    await screen.findByRole("heading", { name: "Page unavailable" });
    await router.navigate("/m/levels/settings");
    await screen.findByRole("heading", { name: "Page unavailable" });
    await router.navigate("/m/levels/shadowlog");
    await screen.findByRole("heading", { name: "Page unavailable" });
    expect(await tabs("Levels")).toEqual(["Leaderboard", "Rewards"]);
  });
});

describe("a feature that is Off", () => {
  it.each(Object.entries(features()).map(([, f]) => [f.name, f.title]))(
    "%s has a page to turn it on",
    async (name, title) => {
      const modules = [running(name, { running: "off", stored: "off" })];
      open(`/m/${name}`, site({ [name]: "off" }, modules));
      await screen.findByRole("heading", { level: 1, name: title });
      expect(screen.queryByText("Page unavailable")).toBeNull();
      const nav = screen.getByRole("navigation", { name: "Navigation" });
      expect(within(nav).getByRole("link", { name: `${title}Off` })).toBeDefined();
      const mode = await screen.findByRole("radiogroup", { name: /^Mode: / });
      expect(within(mode).getByRole("radio", { name: "Off", checked: true })).toBeDefined();
      expect(within(mode).getByRole("radio", { name: "On" })).toBeDefined();
    },
  );

  it.each([
    ["tags", "Tags", ["Tags", "[Settings]", "Import"]],
    ["autoresp", "Auto responses", ["Rules", "[Settings]", "Import"]],
    ["updates", "Status updates", ["Up", "[Settings]", "Drafts", "Ended"]],
    ["levels", "Levels", ["Leaderboard", "[Settings]", "Rewards", "Cards", "Import"]],
  ])("%s has every tab, its settings first", async (name, title, want) => {
    const { router } = open(`/m/${name}`, site({ [name]: "off" }));
    await waitFor(async () => expect(await tabs(title)).toEqual(want));
    const first = sections.find((s) => s.name === name)?.tabs?.[0]?.path;
    await router.navigate(`/m/${name}/${first}`);
    await waitFor(() => expect(router.state.location.pathname).toBe(`/m/${name}/${first}`));
    expect(screen.queryByText("Page unavailable")).toBeNull();
  });

  it("Sticky messages has its list", async () => {
    const s = site({ sticky: "off" }, [], {
      gets: { [stickies.list]: stickies.stickies(stickies.row({}, { state: "feature_off" })) },
    });
    const { router } = open("/m/sticky", s);
    expect(await screen.findByText("Feature off")).toBeDefined();
    expect(router.state.location.pathname).toBe("/m/sticky/list");
  });

  it("shows Anti-spam's hits, which answer in every mode", async () => {
    open("/m/antispam", site({ antispam: "off" }));
    await waitFor(async () =>
      expect(await tabs("Anti-spam")).toEqual(["Honeypot hits", "[Settings]"]),
    );
  });
});

describe("a feature the viewer can open nothing of", () => {
  it("isn't in the menu, and its address is unavailable", async () => {
    open("/m/antispam", site({}, [], { caps: ["dashboard.use"] }));
    await screen.findByRole("heading", { level: 1, name: "Page unavailable" });
    const nav = screen.getByRole("navigation", { name: "Navigation" });
    expect(within(nav).queryByRole("link", { name: "Anti-spam" })).toBeNull();
    expect(within(nav).getByRole("link", { name: "Tags" })).toBeDefined();
  });
});

describe("the menu", () => {
  it("marks what isn't On and what waits for a restart", async () => {
    open("/", site({ tags: "off", levels: "shadow" }, [running("sticky", { stored: "off" })]));
    const nav = await screen.findByRole("navigation", { name: "Navigation" });
    const entry = (name: RegExp) => within(nav).getByRole("link", { name }).textContent;
    await waitFor(() => expect(entry(/^Sticky/)).toBe("Sticky messagesOnOffOff after restart"));
    expect(entry(/^Tags/)).toBe("TagsOff");
    expect(entry(/^Levels/)).toBe("LevelsShadow");
    expect(entry(/^Emoji/)).toBe("Emoji");
  });
});

describe("the Shadow log tab", () => {
  const log = {
    "/api/m/shadowlog/entries": {
      items: [],
      next: "",
      people: {},
      channels: {},
      roles: {},
      features: [],
    },
  };

  it("is there while the feature or a part of it only logs", async () => {
    const part = running("github", {
      silent: [{ key: "github.hints", name: "Issue hints", label: "Issue hints: Shadow" }],
    });
    const { router } = open("/m/levels", site({ levels: "shadow" }, [part]));
    await waitFor(async () => expect(await tabs("Levels")).toContain("Shadow log"));
    await router.navigate("/m/github");
    await waitFor(async () => expect(await tabs("GitHub")).toContain("Shadow log"));
    await router.navigate("/m/tags");
    expect(await tabs("Tags")).not.toContain("Shadow log");
  });

  it("stays while it is open, and goes with it", async () => {
    const s = site({ levels: "shadow" }, [], { gets: log });
    const { state, queryClient, user } = open("/m/levels/shadowlog", s);
    await waitFor(async () => expect(await tabs("Levels")).toContain("[Shadow log]"));
    state.me = viewer(features());
    state.modules = {
      ...state.modules,
      features: state.modules.features.map((f) => ({ ...f, running: "on", stored: "on" })),
    };
    await queryClient.invalidateQueries();
    await waitFor(() =>
      expect(screen.queryByRole("link", { name: "Shadow: logged, not posted" })).toBeNull(),
    );
    expect(await tabs("Levels")).toContain("[Shadow log]");
    await user.click(screen.getByRole("link", { name: "Leaderboard" }));
    await waitFor(async () => expect(await tabs("Levels")).not.toContain("Shadow log"));
  });
});

describe("what a feature still needs", () => {
  const modlog = running("modlog", {
    problems: [
      problem({
        text: "No channel",
        part: "modlog.log_messages",
        fix: { invite: "", join: false, group: "modlog", key: "log_messages", title: "Logging" },
      }),
      problem({ text: "Kick Members missing", fix: null }),
    ],
  });

  it("is over its tabs, each leading to where it changes", async () => {
    open("/m/modlog/messages", site({}, [modlog]));
    const link = await screen.findByRole("link", { name: "No channel" });
    expect(link.getAttribute("href")).toBe("/m/modlog/settings#log_messages");
    expect(screen.getByText("Kick Members missing").closest("a")).toBeNull();
  });

  it("is on the card it is about on the Settings tab, the rest over the form", async () => {
    open("/m/modlog/settings", site({}, [modlog]));
    const form = await screen.findByRole("form", { name: "modlog" });
    expect(await within(form).findByText("No channel")).toBeDefined();
    expect(screen.getAllByText("No channel")).toHaveLength(1);
    expect(within(form).queryByText("Kick Members missing")).toBeNull();
    expect(screen.getAllByText("Kick Members missing")).toHaveLength(1);
  });

  it("says that it, or a part of it, only logs", async () => {
    const part = running("github", {
      silent: [{ key: "github.hints", name: "Issue hints", label: "Issue hints: Shadow" }],
    });
    const { router } = open("/m/levels", site({ levels: "shadow" }, [part]));
    const all = await screen.findByRole("link", { name: "Shadow: logged, not posted" });
    expect(all.getAttribute("href")).toBe("/m/levels/shadowlog");
    await router.navigate("/m/github/fixes");
    const hints = await screen.findByRole("link", { name: "Issue hints: Shadow" });
    expect(hints.getAttribute("href")).toBe("/m/github/settings#hints");
    await router.navigate("/m/github/settings");
    const form = await screen.findByRole("form", { name: "GitHub" });
    expect(
      within(form).getByRole("link", { name: "Shadow: logged, not posted" }).getAttribute("href"),
    ).toBe("/m/github/shadowlog");
  });
});

describe("the settings another tab holds", () => {
  const cards = () =>
    screen.queryAllByRole("heading", { level: 2, name: /^Card/ }).map((h) => h.textContent);

  it("aren't on the Settings tab", async () => {
    const { router } = open("/m/levels/settings", site());
    await screen.findByRole("form", { name: "Levels" });
    expect(cards()).toEqual(["Card cooldown"]);
    await router.navigate("/m/levels/rewards");
    await waitFor(() => expect(cards()).toEqual(["Card reward_roles", "Card reward_mode"]));
  });

  const all = ["Card cooldown", "Card reward_roles", "Card reward_mode"];
  const at = ({ router }: ReturnType<typeof open>) =>
    `${router.state.location.pathname}${router.state.location.hash}`;

  it("are on the Settings tab while the feature is down, and so are their links", async () => {
    const app = open("/m/levels", site({}, [], { down: ["levels"] }));
    await screen.findByRole("form", { name: "Levels" });
    expect(cards()).toEqual(all);
    expect(screen.queryByRole("link", { name: "Rewards" })).toBeNull();
    for (const old of ["/m/settings/levels#reward_mode", "/m/levels/rewards#reward_mode"]) {
      await app.router.navigate("/");
      await app.router.navigate(old);
      await waitFor(() => expect(at(app)).toBe("/m/levels/settings#reward_mode"));
      expect(screen.queryByText("Page unavailable")).toBeNull();
    }
  });

  it("can be corrected where health says so while they keep the feature down", async () => {
    const bad = running("levels", {
      problems: [
        problem({
          state: "down",
          text: "Reward mode: not a mode",
          fix: { invite: "", join: false, group: "levels", key: "reward_mode", title: "Levels" },
        }),
      ],
    });
    const s = site({}, [bad], {
      down: ["levels"],
      sends: () => Promise.resolve(groupOf("levels", "Levels", "cooldown", "reward_mode")),
    });
    const { user, sent } = open("/m/levels/settings", s);
    const card = (await screen.findByRole("heading", { name: "Card reward_mode" })).closest(
      "[data-slot=card]",
    ) as HTMLElement;
    const link = await within(card).findByRole("link", { name: "Reward mode: not a mode" });
    expect(link.getAttribute("href")).toBe("/m/levels/settings#reward_mode");
    await user.click(within(card).getByRole("switch", { name: "reward_mode" }));
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(sent.map((x) => x.path)).toEqual(["/api/m/settings/groups/levels"]));
  });

  it("of GitHub's Filing stay there, without the account", async () => {
    const app = open("/m/settings/filing#mode", site({}, [], { down: ["github"] }));
    await screen.findByRole("form", { name: "Issue filing" });
    expect(at(app)).toBe("/m/github/filing#mode");
    expect(await tabs("GitHub")).toEqual(["Settings", "[Filing]"]);
    expect(screen.queryByText("Error")).toBeNull();
  });

  it("are asked about before a dirty form is left for them", async () => {
    const app = open("/m/levels/settings", site());
    await app.user.click(await screen.findByRole("switch", { name: "cooldown" }));
    await app.router.navigate("/m/levels/settings#reward_roles");
    const dialog = within(await screen.findByRole("alertdialog", { name: "Unsaved changes" }));
    await app.user.click(dialog.getByRole("button", { name: "Stay" }));
    expect(screen.getByRole("switch", { name: "cooldown", checked: true })).toBeDefined();
    expect(app.router.state.location.pathname).toBe("/m/levels/settings");
  });

  it("are on General only where no feature has them", async () => {
    open("/m/settings", site());
    expect(await tabs("General")).toEqual(["[Mod log and language]", "Extension list"]);
  });
});

describe("a restart by someone else", () => {
  /** The server came back with `modes`, and `down` not working. */
  async function restarted(
    { state, queryClient }: ReturnType<typeof open>,
    modes: Readonly<Record<string, string>>,
    down: readonly string[] = [],
  ) {
    state.me = viewer(features(modes), adminCaps, down);
    await queryClient.invalidateQueries();
    await settled();
  }
  const form = (name: string) => screen.findByRole("form", { name });
  const on = (name: string) => screen.queryByRole("switch", { name, checked: true });
  const filing = { gets: { [accountPath]: account() } };

  it.each([
    ["On", { github: "off" }, {}],
    ["Off", {}, { github: "off" }],
  ])("that turns GitHub %s keeps what is unsaved on Filing", async (_, before, after) => {
    const app = open("/m/github/filing", site(before, [], filing));
    await form("Issue filing");
    await app.user.click(screen.getByRole("switch", { name: "mode" }));
    await restarted(app, after);
    expect(on("mode")).not.toBeNull();
    expect(screen.getByText("Unsaved changes: 1")).toBeDefined();
  });

  it("that finds Levels down keeps what is unsaved on Rewards, then goes to Settings", async () => {
    const app = open("/m/levels/rewards", site());
    await form("Levels");
    await app.user.click(screen.getByRole("switch", { name: "reward_roles" }));
    await restarted(app, {}, ["levels"]);
    expect(on("reward_roles")).not.toBeNull();
    await app.user.click(screen.getByRole("button", { name: "Discard" }));
    await waitFor(() => expect(app.router.state.location.pathname).toBe("/m/levels/settings"));
    expect(screen.queryByText("Page unavailable")).toBeNull();
  });

  it("that turns Emoji Off goes from its list to Settings", async () => {
    const app = open("/m/emoji/list", site());
    await screen.findByRole("heading", { level: 1, name: "Emoji" });
    await restarted(app, { emoji: "off" });
    await form("emoji");
    expect(app.router.state.location.pathname).toBe("/m/emoji/settings");
    expect(screen.queryByText("Page unavailable")).toBeNull();
  });

  const saves = {
    sends: () => Promise.resolve(groupOf("levels", "Levels", "cooldown", "reward_roles")),
  };

  it.each(["Discard", "Save"])(
    "that takes Rewards away leaves it for the page asked for, by %s",
    async (button) => {
      const app = open("/m/levels/rewards", site({}, [], saves));
      await form("Levels");
      await app.user.click(screen.getByRole("switch", { name: "reward_roles" }));
      await restarted(app, {}, ["levels"]);
      const went: string[] = [];
      app.router.subscribe((s) => went.push(s.location.pathname));
      await app.user.click(screen.getByRole("link", { name: "Audit" }));
      const dialog = within(await screen.findByRole("alertdialog"));
      await app.user.click(dialog.getByRole("button", { name: button }));
      await waitFor(() => expect(app.router.state.location.pathname).toBe("/audit"));
      await settled();
      expect(app.router.state.location.pathname).toBe("/audit");
      expect(went).not.toContain("/m/levels/settings");
    },
  );

  it("that moves the address's setting is followed once it is saved, without asking", async () => {
    const app = open(
      "/m/levels/settings#reward_roles",
      site({}, [], { ...saves, down: ["levels"] }),
    );
    await form("Levels");
    await app.user.click(screen.getByRole("switch", { name: "reward_roles" }));
    await restarted(app, {});
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(on("reward_roles")).not.toBeNull();
    await app.user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(app.router.state.location.pathname).toBe("/m/levels/rewards"));
    expect(app.router.state.location.hash).toBe("#reward_roles");
  });
});

describe("a save on a tab after another tab's settings changed", () => {
  const levels = (version: number, ...on: string[]): Group => {
    const g = groupOf("levels", "Levels", "cooldown", "reward_roles");
    return {
      ...g,
      version,
      sections: g.sections.map((s) => ({
        ...s,
        fields: s.fields.map((f) =>
          on.includes(f.key) ? { ...f, value: true, stored: true, isDefault: false } : f,
        ),
      })),
    };
  };
  /** The server at version 2, with `theirs` changed since the page loaded version 1. */
  const moved = (theirs: string) =>
    site({}, [], {
      groups: [levels(1)],
      sends: (_, body) => {
        const { baseVersion } = body as { baseVersion: number };
        return baseVersion === 2
          ? Promise.resolve(levels(3, "cooldown", theirs))
          : Promise.reject(
              new ApiError(409, {
                code: "conflict",
                message: "",
                fields: [],
                data: levels(2, theirs),
              }),
            );
      },
    });

  it("goes through on the newer revision", async () => {
    const { user, sent } = open("/m/levels/settings", moved("reward_roles"));
    await user.click(await screen.findByRole("switch", { name: "cooldown" }));
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.queryByText("Unsaved changes: 1")).toBeNull());
    expect(sent.map((s) => s.body)).toEqual([
      { baseVersion: 1, values: { cooldown: true }, reset: [] },
      { baseVersion: 2, values: { cooldown: true }, reset: [] },
    ]);
  });

  it("goes through from the leave dialog too", async () => {
    const { user, router } = open("/m/levels/settings", moved("reward_roles"));
    await user.click(await screen.findByRole("switch", { name: "cooldown" }));
    await user.click(screen.getByRole("link", { name: "Audit" }));
    const dialog = within(await screen.findByRole("alertdialog"));
    await user.click(dialog.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/audit"));
  });

  it("stops at a change of a setting in the form", async () => {
    const { user, sent } = open("/m/levels/settings", moved("cooldown"));
    await user.click(await screen.findByRole("switch", { name: "cooldown" }));
    await user.click(screen.getByRole("button", { name: "Save" }));
    await screen.findByRole("button", { name: "Reload" });
    expect(sent).toHaveLength(1);
  });

  it("says so when it can't", async () => {
    let version = 1;
    const s = site({}, [], {
      groups: [levels(1)],
      sends: () => {
        version++;
        return Promise.reject(
          new ApiError(409, {
            code: "conflict",
            message: "",
            fields: [],
            data: levels(version, "reward_roles"),
          }),
        );
      },
    });
    const { user, sent } = open("/m/levels/settings", s);
    await user.click(await screen.findByRole("switch", { name: "cooldown" }));
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("Not saved")).toBeDefined();
    expect(sent).toHaveLength(3);
  });
});

describe("Restart required", () => {
  it("shows on General for a setting of its own while a mode waits", async () => {
    const shared = { ...groupOf("shared", "General", "log_mod"), restart: true };
    const s = site({}, [running("tags", { stored: "off" })], { groups: [shared] });
    open("/m/settings/shared", s);
    await screen.findByRole("form", { name: "General" });
    expect(await screen.findByText("Restart required")).toBeDefined();
  });

  it("shows once on a feature's page", async () => {
    const tags = { ...groupOf("tags", "Tags", "note"), restart: true };
    const s = site({}, [running("tags", { stored: "off" })], { groups: [tags] });
    open("/m/tags/settings", s);
    await screen.findByRole("form", { name: "Tags" });
    await settled();
    expect(screen.getAllByText("Restart required")).toHaveLength(1);
  });
});

describe("the links of a feature's settings", () => {
  it("lead to its permissions, its history and the extension list", async () => {
    open("/m/tags/settings", site());
    const links = async (name: string | RegExp) =>
      (await screen.findByRole("link", { name })).getAttribute("href");
    expect(await links("Permissions")).toBe("/access#tags");
    expect(await links(/^History/)).toBe("/audit/settings?group=tags");
  });

  it("don't lead who can't open it to the shadow log", async () => {
    const part = running("github", {
      silent: [{ key: "github.hints", name: "Issue hints", label: "Issue hints: Shadow" }],
    });
    open("/m/github/settings", site({}, [part], { caps: ["dashboard.use", "settings.view"] }));
    const form = await screen.findByRole("form", { name: "GitHub" });
    const said = await within(form).findByText("Shadow: logged, not posted");
    expect(said.closest("a")).toBeNull();
  });

  it("lead to a feature without a group, whose list is there, and from Access back", async () => {
    const doc = accessDoc();
    const scope = doc.declarers[0]?.scopes[0];
    if (scope === undefined) {
      throw new Error("no list");
    }
    const scopes = [
      { ...scope, id: "autoresp.exempt", label: "Never replied to", editor: "access.manage" },
    ];
    doc.declarers.push({ name: "autoresp", title: "Auto responses", caps: [], scopes });
    const { user } = open(
      "/m/autoresp/settings",
      site({ autoresp: "off" }, [], { gets: { [PathAccess]: doc } }),
    );
    const form = await screen.findByRole("form", { name: "Auto responses" });
    expect(await within(form).findByRole("group", { name: "Never replied to" })).toBeDefined();
    expect(screen.queryByRole("link", { name: /^History/ })).toBeNull();
    await user.click(screen.getByRole("link", { name: "Permissions" }));
    const back = await screen.findByRole("link", { name: "Never replied to" });
    expect(back.getAttribute("href")).toBe("/m/autoresp/settings#autoresp.exempt");
  });
});
