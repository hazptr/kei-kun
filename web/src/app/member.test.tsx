import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import "@/app/App"; // before a section, which the app's shell finds
import type { Me, Members } from "@/api/gen/dashboard";
import type { CaseRow, Cases } from "@/api/gen/mod";
import type { MemberEvent, MessageEntry, Messages, Profile } from "@/api/gen/modlog";
import type { Person } from "@/api/gen/people";
import {
  bansPath,
  casesQuery,
  noFilters as noCaseFilters,
  timeoutsPath,
} from "@/sections/mod/model";
import { section as modSection } from "@/sections/mod/routes";
import { messagesQuery, noFilters as noMessageFilters } from "@/sections/modlog/model";
import { section as modlogSection } from "@/sections/modlog/routes";
import { apiError, fakeApi, me, renderApp } from "@/test/app";
import type { Section } from "./sections";

const ana = "1188000000000000472";
const mod = "1100000000000000001";
const general = "1200000000000000010";

function person(id: string, name: string, over: Partial<Person> = {}): Person {
  return { id, name, avatar: "", left: false, ...over };
}

function event(over: Partial<MemberEvent>): MemberEvent {
  return {
    id: 1,
    kind: "joined",
    at: "2026-12-01T10:00:00Z",
    names: { username: "ana", globalName: null, nick: null },
    before: null,
    moderatorId: null,
    reason: null,
    case: null,
    rejoin: false,
    bypass: false,
    pending: false,
    ...over,
  };
}

function profile(events: MemberEvent[], next = "", over: Partial<Profile> = {}): Profile {
  return {
    person: person(ana, "ana", { avatar: `avatars/${ana}/abc` }),
    inServer: true,
    left: false,
    joinedAt: "2025-03-01T10:00:00Z",
    createdAt: "2019-07-01T10:00:00Z",
    events: { items: events, next },
    people: { [mod]: person(mod, "Rowan") },
    ...over,
  };
}

const timeline = [
  event({
    id: 4,
    kind: "banned",
    at: "2026-12-10T10:00:00Z",
    moderatorId: mod,
    reason: "Spam",
    case: 42,
  }),
  event({
    id: 3,
    kind: "renamed",
    at: "2026-12-05T10:00:00Z",
    names: { username: "ana", globalName: "Ana", nick: "anabel" },
    before: { username: "ana", globalName: "Ana", nick: null },
  }),
  event({ id: 2, kind: "joined", rejoin: true }),
];

function caseRow(over: Partial<CaseRow> = {}): CaseRow {
  return {
    number: 42,
    action: "ban",
    targetId: ana,
    moderatorId: mod,
    source: "bot",
    createdAt: "2026-12-10T10:00:00Z",
    expiresAt: null,
    ended: null,
    reason: "Spam links",
    dm: "sent",
    ...over,
  };
}

function messageEntry(): MessageEntry {
  return {
    id: 7,
    kind: "deleted",
    messageId: "1300000000000000001",
    channelId: general,
    parentId: null,
    authorId: ana,
    cached: true,
    bulk: false,
    content: "free nitro here",
    after: null,
    attachments: [],
    afterAttachments: null,
    sentAt: "2026-12-09T10:00:00Z",
    at: "2026-12-09T10:01:00Z",
    jump: `https://discord.com/channels/1/${general}`,
  };
}

const profilePath = `/api/m/modlog/people/${ana}`;
const casesPath = `${casesQuery({ ...noCaseFilters, members: [ana] })}&limit=10`;
const messagesPath = `${messagesQuery({ ...noMessageFilters, authors: [ana] })}&limit=10`;

const cases: Cases = { items: [caseRow()], next: "", people: {} };
const messages: Messages = {
  items: [messageEntry()],
  next: "",
  people: { [ana]: person(ana, "ana") },
  from: "2026-12-06T10:00:00Z",
  threads: {},
};

const both: Me["sections"] = [
  { name: "modlog", title: "Messages", cap: "dashboard.use" },
  { name: "mod", title: "Moderation", cap: "dashboard.use" },
];

/** A fake API answering GETs from `answers` by path, recording each path asked. */
function memberApi(answers: Record<string, unknown>, sections: Me["sections"] = both) {
  const calls: string[] = [];
  const api = fakeApi({
    me: () => Promise.resolve(me({ sections })),
    get: <T,>(path: string) => {
      calls.push(path);
      const v = path === "/api/m/modlog/channels" ? { channels: [] } : answers[path];
      if (v instanceof Error) {
        return Promise.reject(v);
      }
      return v === undefined
        ? Promise.reject(new Error(`unexpected ${path}`))
        : Promise.resolve(v as T);
    },
  });
  return { api, calls };
}

const all = {
  [profilePath]: profile(timeline),
  [timeoutsPath(ana)]: { items: [], total: 0, people: {} },
  [bansPath(ana)]: { items: [], next: "", people: {} },
  [casesPath]: cases,
  [messagesPath]: messages,
};

function open(
  api: ReturnType<typeof memberApi>["api"],
  path = `/members/${ana}`,
  sections: readonly Section[] = [modlogSection, modSection],
) {
  return renderApp(api, { path, sections });
}

/** A panel that throws while rendering. */
function Broken(): never {
  throw new Error("broken");
}

describe("member page", () => {
  it("shows the person, their timeline, cases and messages", async () => {
    const { api } = memberApi(all);
    open(api);
    const header = await screen.findByRole("heading", { level: 1, name: "ana" });
    const top = header.closest("section") as HTMLElement;
    expect(within(top).getByText("In server")).toBeDefined();
    expect(within(top).getByText(ana)).toBeDefined();
    expect(within(top).getByRole("button", { name: "Copy ID" })).toBeDefined();
    expect(within(top).getByText("Joined")).toBeDefined();
    expect(within(top).getByText("Created")).toBeDefined();
    expect(
      within(top)
        .getByRole("link", { name: "Open in Discord (opens in a new tab)" })
        .getAttribute("href"),
    ).toBe(`https://discord.com/users/${ana}`);
    expect(screen.getByText("Member", { selector: "header span" })).toBeDefined();

    const tl = screen.getByRole("region", { name: "Timeline" });
    const items = within(tl).getAllByRole("article");
    expect(items.map((a) => a.firstElementChild?.firstElementChild?.textContent)).toEqual([
      "Banned",
      "Renamed",
      "Joined",
    ]);
    const [ban, rename, join] = items as [HTMLElement, HTMLElement, HTMLElement];
    expect(within(ban).getByRole("link", { name: "Rowan" }).getAttribute("href")).toBe(
      `/members/${mod}`,
    );
    expect(within(ban).getByRole("link", { name: "Case 42" }).getAttribute("href")).toBe(
      "/m/mod/cases/42",
    );
    expect(ban.textContent).toContain("Spam");
    expect(rename.textContent).toContain("Ana → anabel");
    expect(within(join).getByText("Rejoin")).toBeDefined();

    const cs = screen.getByRole("region", { name: "Cases" });
    await within(cs).findByText("Spam links");
    expect(within(cs).getByRole("link", { name: "All cases" }).getAttribute("href")).toBe(
      `/m/mod/cases?member=${ana}`,
    );
    const ms = screen.getByRole("region", { name: "Messages" });
    await within(ms).findByText("free nitro here");
    expect(within(ms).getByRole("link", { name: "ana" }).getAttribute("href")).toBe(
      `/members/${ana}`,
    );
    expect(within(ms).getByRole("link", { name: "All messages" }).getAttribute("href")).toBe(
      `/m/modlog/messages?author=${ana}`,
    );
    // Desktop: the timeline in one column, the section panels in the other.
    expect(tl.parentElement).not.toBe(cs.parentElement);
    expect(cs.parentElement).toBe(ms.parentElement);
    expect(screen.queryByRole("tablist")).toBeNull();
  });

  it("loads more of the timeline", async () => {
    const { api, calls } = memberApi({
      ...all,
      [profilePath]: profile(timeline.slice(0, 2), "cur"),
      [`${profilePath}?before=cur`]: profile(timeline.slice(2)),
    });
    const { user } = open(api);
    const tl = await screen.findByRole("region", { name: "Timeline" });
    await within(tl).findByText("Renamed");
    await user.click(within(tl).getByRole("button", { name: "Load more" }));
    await within(tl).findByText("Rejoin");
    expect(within(tl).getAllByRole("article")).toHaveLength(3);
    expect(within(tl).queryByRole("button", { name: "Load more" })).toBeNull();
    expect(calls.filter((c) => c.startsWith(profilePath))).toEqual([
      profilePath,
      `${profilePath}?before=cur`,
    ]);
  });

  it("shows someone who left, unnamed", async () => {
    const { api } = memberApi({
      ...all,
      [profilePath]: profile([], "", {
        person: person(ana, "", { left: true }),
        inServer: false,
        left: true,
        joinedAt: null,
      }),
    });
    open(api);
    const header = await screen.findByRole("heading", { level: 1, name: ana });
    const top = header.closest("section") as HTMLElement;
    expect(within(top).getByText("Left")).toBeDefined();
    expect(within(top).queryByText("Joined")).toBeNull();
    const tl = screen.getByRole("region", { name: "Timeline" });
    expect(within(tl).getByText("No results.")).toBeDefined();
  });

  it("says Not in server for someone never in it", async () => {
    const { api } = memberApi({
      ...all,
      [profilePath]: profile([], "", {
        person: person(ana, "", { left: true }),
        inServer: false,
        left: false,
        joinedAt: null,
      }),
    });
    open(api);
    const header = await screen.findByRole("heading", { level: 1, name: ana });
    const top = header.closest("section") as HTMLElement;
    expect(within(top).getByText("Not in server")).toBeDefined();
    expect(within(top).queryByText("Left")).toBeNull();
  });

  it("leaves out the panels of a section the viewer doesn't have", async () => {
    const { api, calls } = memberApi(all, [
      { name: "modlog", title: "Messages", cap: "dashboard.use" },
    ]);
    open(api);
    const tl = await screen.findByRole("region", { name: "Timeline" });
    await within(tl).findByText("Banned");
    expect(screen.queryByRole("region", { name: "Cases" })).toBeNull();
    // The case number has no Moderation section to open in.
    expect(within(tl).queryByRole("link", { name: "Case 42" })).toBeNull();
    expect(within(tl).getByText("Case 42")).toBeDefined();
    expect(calls.some((c) => c.startsWith("/api/m/mod/"))).toBe(false);
  });

  it("names the person by ID without the Messages section", async () => {
    const { api, calls } = memberApi(all, [
      { name: "mod", title: "Moderation", cap: "dashboard.use" },
    ]);
    open(api);
    const cs = await screen.findByRole("region", { name: "Cases" });
    await within(cs).findByText("Spam links");
    expect(screen.getByRole("heading", { level: 1 }).textContent).toBe(ana);
    expect(screen.queryByRole("region", { name: "Timeline" })).toBeNull();
    expect(calls.some((c) => c.startsWith("/api/m/modlog/"))).toBe(false);
  });

  it("shows one panel's failure in its place, the rest loaded", async () => {
    const { api, calls } = memberApi({ ...all, [casesPath]: apiError(500, "internal", "Error.") });
    const { user } = open(api);
    const cs = await screen.findByRole("region", { name: "Cases" });
    await within(cs).findByRole("button", { name: "Retry" });
    await within(screen.getByRole("region", { name: "Timeline" })).findByText("Banned");
    await within(screen.getByRole("region", { name: "Messages" })).findByText("free nitro here");
    expect(screen.getByRole("heading", { level: 1, name: "ana" })).toBeDefined();
    // Retry asks again.
    const before = calls.filter((c) => c === casesPath).length;
    await user.click(within(cs).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(calls.filter((c) => c === casesPath).length).toBe(before + 1));
  });

  it("keeps a panel that throws to itself", async () => {
    const broken: Section = {
      name: "broken",
      memberPanels: [{ id: "broken", title: "member.cases", component: Broken }],
    };
    const { api } = memberApi(all, [
      ...both,
      { name: "broken", title: "Broken", cap: "dashboard.use" },
    ]);
    open(api, `/members/${ana}`, [modlogSection, broken]);
    await within(await screen.findByRole("region", { name: "Timeline" })).findByText("Banned");
    expect(await screen.findByText("Panel failed")).toBeDefined();
    expect(screen.getByRole("heading", { level: 1, name: "ana" })).toBeDefined();
  });

  it("puts the panels under tabs on phones", async () => {
    window.innerWidth = 390;
    const { api, calls } = memberApi(all);
    const { user } = open(api);
    await screen.findByRole("heading", { level: 1, name: "ana" });
    const tabs = screen.getByRole("tablist", { name: "Member history" });
    expect(
      within(tabs)
        .getAllByRole("tab")
        .map((t) => t.textContent),
    ).toEqual(["Timeline", "Active", "Cases", "Messages"]);
    expect(within(tabs).getByRole("tab", { name: "Timeline" }).getAttribute("aria-selected")).toBe(
      "true",
    );
    await within(screen.getByRole("tabpanel")).findByText("Banned");
    // Only the selected panel is mounted and asks for its data.
    expect(calls).not.toContain(casesPath);
    await user.click(within(tabs).getByRole("tab", { name: "Cases" }));
    await within(screen.getByRole("tabpanel")).findByText("Spam links");
    expect(screen.queryByText("Banned")).toBeNull();
    // Arrow keys move between tabs.
    await user.keyboard("{ArrowRight}");
    await within(screen.getByRole("tabpanel")).findByText("free nitro here");
  });

  it("answers Not found for a path that isn't an ID", async () => {
    const { api, calls } = memberApi(all);
    open(api, "/members/abc");
    await screen.findByRole("heading", { name: "Not found" });
    expect(calls).toEqual([]);
  });

  it("opens a member from the header's search", async () => {
    const found: Members = { items: [person(ana, "ana")] };
    const { api } = memberApi({ ...all, "/api/members?q=an": found });
    const { user, router } = open(api, "/");
    await screen.findByRole("button", { name: "Find member" });
    await user.keyboard("/");
    const box = await screen.findByRole("combobox", { name: "Find member" });
    await user.type(box, "an");
    await user.click(await screen.findByRole("option", { name: "ana" }));
    await waitFor(() => expect(router.state.location.pathname).toBe(`/members/${ana}`));
    await screen.findByRole("heading", { level: 1, name: "ana" });
  });
});
