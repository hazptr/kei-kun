import { act, fireEvent, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Me } from "@/api/gen/dashboard";
import * as autoresp from "@/sections/autoresp/fixtures";
import * as emoji from "@/sections/emoji/fixtures";
import * as github from "@/sections/github/fixtures";
import * as levels from "@/sections/levels/fixtures";
import * as shadowlog from "@/sections/shadowlog/fixtures";
import * as sticky from "@/sections/sticky/fixtures";
import { apiError, fakeApi, me, renderApp, status } from "@/test/app";
import {
  channels,
  field,
  group,
  kindsGroup,
  modulesFixture,
  modulesGroupFixture,
  profileGroup,
  roles,
} from "@/test/settings";
import rateLimits from "../../../internal/dashboard/ratelimit.go?raw";
import { accessDoc, checkOf, history } from "./access-fixtures";
import { sections } from "./sections";

// Every page refreshes itself (ADR 0029 §1): what each asks, how often, and what stays put when the
// answers come.

const ana = "1188000000000000472";
const person = { id: ana, name: "ana", avatar: "", left: false };
const people = { [ana]: person };

const caseRow = {
  number: 42,
  action: "ban",
  targetId: ana,
  moderatorId: ana,
  source: "bot",
  createdAt: "2026-12-11T21:15:00Z",
  expiresAt: null,
  ended: null,
  reason: "Spam",
  dm: "sent",
};

const tag = {
  id: 5,
  name: "faq",
  aliases: [],
  content: "Read the pinned message.",
  ownerId: ana,
  uses: 3,
  createdAt: "2026-12-01T10:00:00Z",
  updatedAt: "2026-12-11T21:15:00Z",
  updatedBy: ana,
  review: false,
  allowedRoles: [],
  deleteCall: false,
  embed: null,
  reviewNotes: [],
  people,
};

const honeypot = group({
  name: "antispam",
  sections: [
    {
      title: "Honeypot",
      scopes: [],
      fields: [
        field({ key: "honeypot_notice", kind: "bool", label: "Notice", value: true }),
        field({ key: "honeypot_notice_counter", kind: "bool", label: "Counter", value: true }),
      ],
    },
  ],
});

const notice = {
  heading: "Do not post here",
  textBan: "A ban.",
  textSoftban: "A kick.",
  counter: "Bans: {n}",
  alt: "Honeypot",
  bans: 7,
};

const hits = {
  items: [
    {
      id: 1,
      userId: ana,
      at: "2026-12-11T21:15:00Z",
      content: "Free nitro",
      files: [],
      action: "ban",
      shadow: false,
      failed: false,
      error: "",
      appId: null,
      case: 42,
    },
  ],
  next: "",
  people,
};

/** Every GET's answer, by path without its query. */
function answers(): Record<string, unknown> {
  return {
    "/api/status": status(),
    "/api/access": accessDoc(),
    "/api/access/history": history,
    [`/api/access/check/${ana}`]: checkOf(ana),
    "/api/audit": { items: [], next: "", people: {} },
    "/api/binding": { items: [], next: "", people: {} },
    "/api/modules": modulesFixture(),
    "/api/m/settings/groups": {
      groups: [
        honeypot,
        github.filingGroup([]),
        kindsGroup({ name: "kinds" }),
        modulesGroupFixture(),
        profileGroup(),
      ],
    },
    "/api/m/settings/history": { items: [], next: "", people: {} },
    "/api/m/settings/guild/channels": { channels },
    "/api/m/settings/guild/roles": { roles },
    "/api/m/settings/bot/description": { description: "Portal text" },
    "/api/m/antispam/notice": notice,
    "/api/m/antispam/hits": hits,
    "/api/m/shadowlog/entries": shadowlog.entries(shadowlog.everything),
    "/api/m/mod/cases": { items: [caseRow], next: "", people },
    "/api/m/mod/cases/42": {
      ...caseRow,
      jumpUrl: "",
      reasonEditedBy: null,
      reasonEditedAt: null,
      auditEntryId: null,
      extra: {},
      actions: [],
      people,
    },
    "/api/m/mod/channels": { channels: [] },
    "/api/m/mod/active/timeouts": { items: [], total: 0, people: {} },
    "/api/m/mod/active/bans": { items: [], next: "", people: {} },
    "/api/m/mod/active/channels": { items: [], people: {} },
    "/api/m/mod/lockdown": { lockdown: null, unlocking: 0, people: {} },
    "/api/m/mod/channel-actions": { items: [], next: "", people: {} },
    "/api/m/modlog/messages": {
      items: [],
      next: "",
      people: {},
      threads: {},
      from: "2026-12-01T00:00:00Z",
    },
    "/api/m/modlog/channels": { channels: [] },
    [`/api/m/modlog/people/${ana}`]: {
      person,
      inServer: true,
      left: false,
      joinedAt: null,
      createdAt: "2019-07-01T10:00:00Z",
      events: { items: [], next: "" },
      people: {},
    },
    "/api/m/tags/tags": { items: [], next: "", people: {} },
    "/api/m/tags/tags/5": tag,
    "/api/m/tags/roles": { roles: [] },
    "/api/m/autoresp/rules": autoresp.rules([autoresp.row()]),
    "/api/m/autoresp/rules/3": autoresp.rule({ id: 3 }),
    "/api/m/autoresp/channels": autoresp.channels,
    "/api/m/autoresp/roles": autoresp.roles,
    "/api/m/autoresp/image-reader": { state: "running" },
    "/api/m/sticky/stickies": sticky.stickies(sticky.row()),
    [`/api/m/sticky/stickies/${sticky.rules}`]: sticky.sticky(),
    "/api/m/sticky/channels": sticky.channels,
    "/api/m/emoji/emoji": emoji.managedList(),
    "/api/m/emoji/emoji/search": emoji.hotResults(),
    "/api/m/emoji/emoji/roles": emoji.roles(),
    "/api/m/emoji/suggestions": emoji.suggestions(),
    "/api/m/github/account": github.account(),
    "/api/m/github/forms": github.forms(),
    "/api/m/github/fixes": { items: [github.fix()], next: "" },
    "/api/m/levels/leaderboard": levels.board([levels.boardRow(1)]),
    "/api/m/github/filings": github.filings(github.filingRow()),
    "/api/m/github/filings/1042": github.filing(),
    "/api/m/github/blocks": github.blocks(),
    "/api/m/levels/rewards": levels.rewards({ outbox: { due: 0, retrying: 0 } }),
    "/api/m/levels/import": levels.importState(),
    "/api/m/levels/cards": levels.cards(),
    "/api/m/levels/resync": { members: 12, syncs: "on" },
    [`/api/m/levels/members/${ana}`]: levels.memberLevels(),
  };
}

const allCaps = [
  "access.manage",
  "antispam.hits",
  "autoresp.manage",
  "dashboard.audit",
  "dashboard.features",
  "dashboard.health",
  "dashboard.setup",
  "dashboard.use",
  "emoji.add",
  "github.connect",
  "github.filing",
  "levels.cards",
  "levels.import",
  "levels.rewards",
  "levels.xp",
  "settings.view",
  "sticky.manage",
];

function owner(): Me {
  const names = sections.map((s) => s.name);
  return me(
    {
      caps: allCaps,
      sections: names.map((name) => ({ name, title: `Section ${name}`, cap: "dashboard.use" })),
    },
    { admin: true },
  );
}

/** The app at `path` on fake timers over `server`, whose answers a test changes as it goes, and
 * every request it made, by path. */
async function open(path: string, server = answers()) {
  const calls: string[] = [];
  const answer = <T,>(p: string): Promise<T> => {
    const asked = p.split("?")[0] ?? "";
    calls.push(asked);
    const v = server[asked] ?? new Error(`unexpected get ${p}`);
    return v instanceof Error ? Promise.reject(v) : Promise.resolve(structuredClone(v) as T);
  };
  server["/api/me"] ??= owner();
  const api = fakeApi({
    me: () => answer("/api/me"),
    status: () => answer("/api/status"),
    get: answer,
    send: () => Promise.reject(apiError(500, "internal")),
  });
  const view = renderApp(api, { path, sections });
  for (let i = 0; i < 5; i++) {
    await pass(10);
  }
  return { ...view, calls, server };
}

/** Lets `ms` pass, timers and answers included. */
function pass(ms: number): Promise<void> {
  return act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

function counts(calls: readonly string[]): Record<string, number> {
  const out: Record<string, number> = {};
  for (const c of calls) {
    out[c] = (out[c] ?? 0) + 1;
  }
  return out;
}

function setHidden(hidden: boolean): void {
  vi.spyOn(document, "visibilityState", "get").mockReturnValue(hidden ? "hidden" : "visible");
  fireEvent(document, new Event("visibilitychange", { bubbles: true }));
}

beforeEach(() => {
  vi.useFakeTimers({ now: Date.parse("2026-12-22T12:00:00Z") });
});

afterEach(() => {
  vi.restoreAllMocks();
  setHidden(false);
  vi.useRealTimers();
});

// A user's reads a minute, as the server counts them.
const readCap = Number(/userReadCap\s*=\s*(\d+)/.exec(rateLimits)?.[1]);

// What every page asks besides its own: the session, and the modes for the navigation.
const everywhere = { "/api/me": 2, "/api/modules": 2 };
const settings = { "/api/m/settings/groups": 2 };

describe("a minute of each page", () => {
  it.each<[string, Record<string, number>]>([
    ["/", { "/api/status": 6, "/api/access": 2 }],
    ["/access", { "/api/access": 6, "/api/access/history": 6 }],
    [
      `/access?check=${ana}`,
      { "/api/access": 6, "/api/access/history": 6, [`/api/access/check/${ana}`]: 1 },
    ],
    ["/audit", { "/api/audit": 6 }],
    ["/audit/settings?group=antispam", { ...settings, "/api/m/settings/history": 6 }],
    ["/audit/binding", { "/api/binding": 6 }],
    [
      `/members/${ana}`,
      {
        "/api/m/antispam/hits": 2,
        "/api/m/github/blocks": 2,
        "/api/m/github/filings": 2,
        "/api/m/mod/active/timeouts": 6,
        "/api/m/mod/active/bans": 6,
        "/api/m/mod/cases": 6,
        "/api/m/modlog/messages": 6,
        // The header and the history share it.
        [`/api/m/modlog/people/${ana}`]: 6,
        "/api/m/modlog/channels": 1,
        [`/api/m/levels/members/${ana}`]: 6,
      },
    ],
    ["/m/antispam/settings", { ...settings, "/api/m/antispam/notice": 6 }],
    [
      "/m/settings/kinds",
      {
        ...settings,
        "/api/m/settings/guild/channels": 1,
        "/api/m/settings/guild/roles": 1,
      },
    ],
    ["/m/antispam/hits", { "/api/m/antispam/hits": 6 }],
    ["/m/tags/shadowlog", { "/api/m/shadowlog/entries": 6 }],
    ["/m/shadowlog", { "/api/m/shadowlog/entries": 6 }],
    ["/m/mod/cases", { "/api/m/mod/cases": 6 }],
    ["/m/mod/cases/42", { "/api/m/mod/cases/42": 6 }],
    [
      "/m/mod/active",
      {
        "/api/m/mod/active/timeouts": 6,
        "/api/m/mod/active/bans": 6,
        "/api/m/mod/active/channels": 6,
        "/api/m/mod/lockdown": 6,
      },
    ],
    [
      "/m/mod/channels",
      { "/api/m/mod/channels": 1, "/api/m/mod/lockdown": 6, "/api/m/mod/channel-actions": 6 },
    ],
    ["/m/modlog/messages", { "/api/m/modlog/messages": 6, "/api/m/modlog/channels": 1 }],
    ["/m/modlog/messages?q=hello", { "/api/m/modlog/messages": 1, "/api/m/modlog/channels": 1 }],
    ["/m/tags/list", { "/api/m/tags/tags": 6 }],
    ["/m/tags/5", { "/api/m/tags/tags/5": 6 }],
    ["/m/tags/new", { "/api/m/tags/roles": 1 }],
    ["/m/autoresp/settings", { "/api/access": 2 }],
    ["/m/autoresp/rules", { "/api/m/autoresp/rules": 6 }],
    [
      "/m/autoresp/3",
      {
        "/api/m/autoresp/rules/3": 6,
        "/api/m/autoresp/image-reader": 6,
        "/api/m/autoresp/channels": 1,
        "/api/m/autoresp/roles": 1,
      },
    ],
    ["/m/sticky/list", { "/api/m/sticky/stickies": 6 }],
    [`/m/sticky/${sticky.rules}`, { [`/api/m/sticky/stickies/${sticky.rules}`]: 6 }],
    ["/m/sticky/new", { "/api/m/sticky/channels": 1 }],
    ["/m/emoji/list", { "/api/m/emoji/emoji": 1 }],
    ["/m/emoji/vote", { "/api/m/emoji/suggestions": 6 }],
    ["/m/github/issues", { "/api/m/github/filings": 6 }],
    ["/m/github/issues/1042", { "/api/m/github/filings/1042": 6, "/api/m/github/blocks": 2 }],
    [
      "/m/github/filing",
      {
        ...settings,
        "/api/m/github/account": 6,
        "/api/m/github/forms": 6,
        "/api/m/github/blocks": 6,
        "/api/access": 2,
      },
    ],
    ["/m/github/fixes", { "/api/m/github/fixes": 6 }],
    ["/m/levels/leaderboard", { "/api/m/levels/leaderboard": 6 }],
    ["/m/levels/rewards", { ...settings, "/api/m/levels/rewards": 6 }],
    ["/m/levels/import", { "/api/m/levels/import": 2 }],
    ["/m/levels/cards", { "/api/m/levels/cards": 6 }],
  ])("%s", async (path, own) => {
    const { calls } = await open(path);
    // The page has loaded: everything it polls was asked once already.
    expect(calls).toEqual(expect.arrayContaining(Object.keys({ ...everywhere, ...own })));
    calls.length = 0;
    await pass(60_500);
    expect(counts(calls)).toEqual({ ...everywhere, ...own });
    // Five such tabs side by side stay under the server's limit.
    expect(calls.length * 5).toBeLessThan(readCap);
  });

  it.each<[string, string, unknown, number]>([
    [
      "/m/levels/rewards",
      "/api/m/levels/rewards",
      levels.rewards({ outbox: { due: 4, retrying: 0 } }),
      26,
    ],
    [
      "/m/levels/import",
      "/api/m/levels/import",
      levels.importState({ last: levels.lastImport({ marked: false }) }),
      16,
    ],
  ])("%s is still under it while something runs", async (path, api, state, most) => {
    const { calls } = await open(path, { ...answers(), [api]: state });
    calls.length = 0;
    await pass(60_500);
    expect(calls).toHaveLength(most);
    expect(most * 5).toBeLessThan(readCap);
  });

  it.each<[string, string, unknown, number]>([
    [
      "/m/levels/rewards",
      "/api/m/levels/rewards",
      levels.rewards({ syncs: "feature_off", outbox: { due: 4, retrying: 0 } }),
      6,
    ],
    [
      "/m/levels/import",
      "/api/m/levels/import",
      levels.importState({ last: levels.lastImport({ marked: false }), syncs: "feature_off" }),
      2,
    ],
    [
      "/m/sticky/list",
      "/api/m/sticky/stickies",
      sticky.stickies(sticky.row({}, { state: "feature_off" })),
      6,
    ],
  ])("%s doesn't hurry for what waits for its feature", async (path, api, state, want) => {
    const { calls } = await open(path, { ...answers(), [api]: state });
    calls.length = 0;
    await pass(60_500);
    expect(counts(calls)[api]).toBe(want);
  });

  it("reads what the search finds once as it opens", async () => {
    const { calls } = await open("/audit");
    calls.length = 0;
    fireEvent.keyDown(document.body, { key: "/" });
    await pass(60_500);
    expect(screen.getByRole("combobox", { name: "Search" })).toBeDefined();
    expect(counts(calls)).toEqual({
      ...everywhere,
      "/api/audit": 6,
      "/api/m/settings/groups": 1,
      "/api/access": 1,
    });
  });

  it("reads the bot's description from Discord once", async () => {
    const { calls } = await open("/m/settings/shared");
    expect(counts(calls)["/api/m/settings/bot/description"]).toBe(1);
    calls.length = 0;
    await pass(60_500);
    expect(counts(calls)).toEqual({ ...everywhere, ...settings });
  });

  it("asks every 3 s while role syncs wait or a sticky is being posted", async () => {
    const server = answers();
    server["/api/m/levels/rewards"] = levels.rewards({ outbox: { due: 4, retrying: 0 } });
    const rewards = await open("/m/levels/rewards", server);
    rewards.calls.length = 0;
    await pass(60_500);
    expect(counts(rewards.calls)["/api/m/levels/rewards"]).toBe(20);
    expect(rewards.calls.length).toBeLessThan(readCap / 5);
    rewards.unmount();

    server["/api/m/sticky/stickies"] = sticky.stickies(sticky.row({}, { state: "pending" }));
    const list = await open("/m/sticky/list", server);
    list.calls.length = 0;
    await pass(30_500);
    expect(counts(list.calls)["/api/m/sticky/stickies"]).toBe(10);
    // Posted: back to the default.
    server["/api/m/sticky/stickies"] = sticky.stickies(sticky.row());
    await pass(3_100);
    list.calls.length = 0;
    await pass(30_500);
    expect(counts(list.calls)["/api/m/sticky/stickies"]).toBe(3);
  });

  it("counts the members to resync once", async () => {
    const { calls } = await open("/m/levels/rewards");
    fireEvent.click(screen.getByRole("button", { name: "Sync roles" }));
    await pass(60_500);
    expect(screen.getByRole("alertdialog").textContent).toContain("12");
    expect(counts(calls)["/api/m/levels/resync"]).toBe(1);
  });
});

describe("a hidden tab", () => {
  it("asks nothing, and what is stale once it is visible", async () => {
    const { calls } = await open("/");
    setHidden(true);
    calls.length = 0;
    await pass(10 * 60_000);
    expect(calls).toEqual([]);
    setHidden(false);
    await pass(100);
    expect(counts(calls)).toEqual({
      ...everywhere,
      "/api/me": 1,
      "/api/modules": 1,
      "/api/status": 1,
      "/api/access": 1,
    });
  });
});

describe("what a page shows", () => {
  it("changes in place", async () => {
    const { server } = await open("/m/mod/cases/42");
    const heading = screen.getByRole("heading", { name: "Case 42" });
    server["/api/m/mod/cases/42"] = {
      ...(server["/api/m/mod/cases/42"] as object),
      reason: "Raid",
    };
    await pass(10_100);
    expect(screen.getByText("Raid")).toBeDefined();
    expect(screen.getByRole("heading", { name: "Case 42" })).toBe(heading);
  });

  it("stays when polls fail, without a word, and goes on", async () => {
    const { calls, server } = await open("/m/tags/5");
    const good = server["/api/m/tags/tags/5"];
    server["/api/m/tags/tags/5"] = apiError(500, "internal", "Down.");
    server["/api/me"] = apiError(503, "timeout", "Slow.");
    calls.length = 0;
    await pass(60_500);
    expect(counts(calls)["/api/m/tags/tags/5"]).toBe(6);
    expect(screen.getByText("Read the pinned message.")).toBeDefined();
    expect(screen.queryByRole("alert")).toBeNull();
    server["/api/m/tags/tags/5"] = { ...(good as object), content: "Ask away." };
    await pass(10_100);
    expect(screen.getByText("Ask away.")).toBeDefined();
  });

  it("isn't asked for again by itself when it never loaded", async () => {
    const server = answers();
    server["/api/m/tags/tags/5"] = apiError(500, "internal", "Down.");
    const { calls } = await open("/m/tags/5", server);
    const retry = screen.getByRole("button", { name: "Retry" });
    calls.length = 0;
    await pass(60_500);
    expect(counts(calls)["/api/m/tags/tags/5"]).toBeUndefined();
    expect(screen.getByRole("button", { name: "Retry" })).toBe(retry);
    server["/api/m/tags/tags/5"] = tag;
    fireEvent.click(retry);
    await pass(10);
    expect(screen.getByText("Read the pinned message.")).toBeDefined();
    calls.length = 0;
    await pass(10_100);
    expect(counts(calls)["/api/m/tags/tags/5"]).toBe(1);
  });

  it("keeps a picker's list when a later read of it fails", async () => {
    const { server } = await open("/m/sticky/new");
    server["/api/m/sticky/channels"] = apiError(500, "internal");
    await pass(60_500);
    fireEvent.click(screen.getByRole("button", { name: /^Channel/ }));
    await pass(10);
    expect(screen.getAllByRole("option").length).toBeGreaterThan(0);
    expect(screen.queryByText("List unavailable")).toBeNull();
  });

  it("says how long ago by a clock of its own", async () => {
    const server = answers();
    const at = "2026-12-22T11:59:00Z";
    server["/api/m/mod/cases/42"] = {
      ...(server["/api/m/mod/cases/42"] as object),
      createdAt: at,
    };
    await open("/m/mod/cases/42", server);
    const opened = () => document.querySelector(`time[datetime="${at}"]`)?.textContent;
    expect(opened()).toBe("1 minute ago");
    setHidden(true); // no answer renders the page meanwhile
    await pass(5 * 60_000);
    expect(opened()).toBe("6 minutes ago");
  });
});

describe("what a person is at", () => {
  it("keeps a half-typed colour, its focus and its selection on the Level cards page", async () => {
    const { calls, server } = await open("/m/levels/cards");
    const accent = screen.getByLabelText<HTMLInputElement>("Accent color");
    const previews = screen.getAllByRole<HTMLImageElement>("img", { name: /preview$/ });
    const drawn = previews.map((p) => p.src);
    expect(previews).toHaveLength(2);
    accent.focus();
    fireEvent.change(accent, { target: { value: "#ff8" } });
    accent.setSelectionRange(1, 3);
    for (let i = 0; i < 6; i++) {
      await pass(10_100);
      expect(accent.value).toBe("#ff8");
      expect(document.activeElement).toBe(accent);
      expect([accent.selectionStart, accent.selectionEnd]).toEqual([1, 3]);
    }
    expect(counts(calls)["/api/m/levels/cards"]).toBe(7);
    // The same elements with the same addresses: the browser draws neither card again.
    expect(screen.getAllByRole("img", { name: /preview$/ })).toEqual(previews);
    expect(previews.map((p) => p.src)).toEqual(drawn);

    // Someone else saves a look: the edit stays as typed, over the look it was made on.
    server["/api/m/levels/cards"] = levels.cards({
      accent: "#112233",
      background: "rings",
      version: 1,
    });
    await pass(10_100);
    expect(accent.value).toBe("#ff8");
    expect(document.activeElement).toBe(accent);
    expect(screen.getByRole("radio", { name: "Glow" }).getAttribute("aria-checked")).toBe("true");
    const shown = within(screen.getByRole("alert"));
    expect(shown.getByText("Changed elsewhere")).toBeDefined();
    expect(shown.getByText("#112233")).toBeDefined();
    fireEvent.click(shown.getByRole("button", { name: "Reload" }));
    await pass(10);
    expect(accent.value).toBe("#ff8");
    expect(screen.getByRole("radio", { name: "Rings" }).getAttribute("aria-checked")).toBe("true");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("draws the cards again only for a new look or picture", async () => {
    const { server } = await open("/m/levels/cards");
    const rank = () => screen.getByRole<HTMLImageElement>("img", { name: "Rank card preview" });
    const [first, src] = [rank(), rank().src];
    server["/api/m/levels/cards"] = levels.cards({ hasImage: true });
    await pass(11_000);
    expect(rank().src).toBe(src);
    server["/api/m/levels/cards"] = levels.cards({
      hasImage: true,
      imageRev: 1,
      background: "custom",
    });
    await pass(11_000);
    expect(rank()).toBe(first);
    expect(rank().src).not.toBe(src);
  });

  it("keeps the honeypot card's picture and an edit beside it while the bans count on", async () => {
    const { server } = await open("/m/antispam/settings");
    const picture = screen.getByRole("img", { name: "Honeypot" });
    const src = picture.getAttribute("src");
    server["/api/m/antispam/notice"] = { ...notice, bans: 8 };
    await pass(10_100);
    expect(screen.getByText("Bans: 8")).toBeDefined();
    expect(screen.getByRole("img", { name: "Honeypot" })).toBe(picture);
    expect(picture.getAttribute("src")).toBe(src);
  });

  it("leaves an open dialog and its focus alone", async () => {
    const { server } = await open(`/m/sticky/${sticky.rules}`);
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    await pass(100);
    const dialog = screen.getByRole("alertdialog");
    const cancel = within(dialog).getByRole("button", { name: "Cancel" });
    cancel.focus();
    server[`/api/m/sticky/stickies/${sticky.rules}`] = sticky.sticky(
      { updatedAt: "2026-12-22T12:00:05Z" },
      { state: "failed" },
    );
    await pass(10_100);
    expect(screen.getByRole("alertdialog")).toBe(dialog);
    expect(document.activeElement).toBe(cancel);
  });

  it("keeps a reason being written, and says once it was changed elsewhere", async () => {
    const server = answers();
    const path = "/api/m/mod/cases/42";
    const stored = { ...(server[path] as object), actions: ["reason"] };
    server[path] = stored;
    await open("/m/mod/cases/42", server);
    fireEvent.click(screen.getByRole("button", { name: "Edit reason" }));
    await pass(100);
    const text = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "Reason" });
    fireEvent.change(text, { target: { value: "Spam links" } });
    text.setSelectionRange(2, 5);
    server[path] = { ...stored, dm: "failed" };
    await pass(10_100);
    expect(screen.queryByText("Changed elsewhere")).toBeNull();
    server[path] = { ...stored, reason: "Raid" };
    await pass(10_100);
    expect(screen.getByText("Changed elsewhere")).toBeDefined();
    expect(screen.getByRole("textbox", { name: "Reason" })).toBe(text);
    expect(document.activeElement).toBe(text);
    expect([text.value, text.selectionStart, text.selectionEnd]).toEqual(["Spam links", 2, 5]);
  });

  it("leaves an open menu and an open picker alone", async () => {
    const { server, unmount } = await open("/m/emoji/list");
    const list = emoji.managedList();
    const trigger = screen.getByRole("button", { name: "Actions: wave" });
    trigger.focus();
    fireEvent.keyDown(trigger, { key: "Enter" });
    await pass(100);
    const menu = screen.getByRole("menu");
    const focused = document.activeElement;
    server["/api/m/emoji/emoji"] = { ...list, static: { used: 49, max: 50 } };
    await pass(60_500);
    expect(screen.getByRole("menu")).toBe(menu);
    expect(document.activeElement).toBe(focused);
    unmount();

    const picking = await open("/m/sticky/new");
    fireEvent.click(screen.getByRole("button", { name: /^Channel/ }));
    await pass(100);
    const search = screen.getByRole("combobox");
    fireEvent.change(search, { target: { value: "n" } });
    search.focus();
    const channelList = picking.server["/api/m/sticky/channels"] as typeof sticky.channels;
    picking.server["/api/m/sticky/channels"] = {
      channels: channelList.channels.map((c) => ({ ...c, name: `${c.name}-new` })),
    };
    await pass(60_500);
    expect(screen.getByRole("combobox")).toBe(search);
    expect(document.activeElement).toBe(search);
    expect((search as HTMLInputElement).value).toBe("n");
    expect(screen.getAllByRole("option")[0]?.textContent).toContain("-new");
  });
});

describe("a new version of the app", () => {
  const banner = () => screen.queryByText("New version");

  it("is offered once the server has one, ends the polling and stays", async () => {
    const { calls, server } = await open("/");
    server["/api/me"] = { ...owner(), app: "" }; // the build being replaced
    await pass(30_100);
    expect(banner()).toBeNull();
    server["/api/me"] = { ...owner(), app: "build-2" };
    await pass(30_100);
    expect(banner()).not.toBeNull();
    expect(screen.getByRole("button", { name: "Reload" })).toBeDefined();
    calls.length = 0;
    await pass(10 * 60_000);
    expect(calls).toEqual([]);
    // A page opened later loads and doesn't poll either.
    fireEvent.click(screen.getByRole("link", { name: "Access" }));
    await pass(10 * 60_000);
    expect(counts(calls)["/api/access/history"]).toBe(1);
    expect(counts(calls)["/api/access"] ?? 0).toBeLessThanOrEqual(1);
    server["/api/me"] = owner();
    setHidden(true);
    setHidden(false);
    await pass(100);
    expect(banner()).not.toBeNull();
  });

  it("isn't when the server names none", async () => {
    const server = answers();
    server["/api/me"] = { ...owner(), app: "" };
    const { calls } = await open("/", server);
    await pass(60_500);
    expect(banner()).toBeNull();
    server["/api/me"] = { ...owner(), app: "build-1" }; // the first one it is told of
    calls.length = 0;
    await pass(60_500);
    expect(banner()).toBeNull();
    expect(counts(calls)["/api/me"]).toBe(2);
  });
});
