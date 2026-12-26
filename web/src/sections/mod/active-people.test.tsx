import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import {
  type ActionResult,
  type ActiveBan,
  type ActiveBans,
  type ActiveTimeout,
  type ActiveTimeouts,
  CodeDiscordNoAnswer,
} from "@/api/gen/mod";
import type { Section } from "@/app/sections";
import {
  ana,
  answering,
  apiError,
  inTurn,
  me,
  person,
  refetched,
  renderApp,
  rowan,
  sectionOf,
} from "@/test/app";
import { lockdownStatus } from "./channels-fixtures";
import { channelsPath } from "./channels-model";
import { section } from "./routes";

const base = "/api/m/mod";
const ben = "1188000000000000473";
const now = Date.parse("2026-12-12T12:00:00Z");
const people = {
  [ana]: person(ana, "ana"),
  [ben]: person(ben, "ben"),
  [rowan]: person(rowan, "Rowan"),
};

const timeout = (over: Partial<ActiveTimeout> = {}): ActiveTimeout => ({
  userId: ana,
  endsAt: "2026-12-12T14:00:00Z",
  case: 42,
  moderatorId: rowan,
  reason: "spam",
  canLift: true,
  ...over,
});

const ban = (over: Partial<ActiveBan> = {}): ActiveBan => ({
  userId: ben,
  endsAt: "2026-12-15T12:00:00Z",
  case: 41,
  moderatorId: rowan,
  reason: "raid",
  cause: "",
  canUnban: true,
  ...over,
});

interface State {
  timeouts: ActiveTimeout[];
  total?: number;
  bans: ActiveBan[];
  answers: unknown[];
}

/** A panel before the section's own. */
const before: Section = {
  name: "before",
  memberPanels: [
    { id: "before", title: "member.timeline", place: "side", component: () => <p>first</p> },
  ],
};

function setup(over: Partial<State> = {}, path = "/m/mod/active") {
  vi.useFakeTimers({ shouldAdvanceTime: true, now });
  const state: State = { timeouts: [], bans: [], answers: [], ...over };
  const answers = inTurn(...state.answers);
  const { api, calls, sent } = answering(
    me({
      caps: ["dashboard.use", "mod.cases.view"],
      sections: [
        sectionOf("mod", "Moderation", "mod.cases.view"),
        sectionOf("before", "Before", "mod.cases.view"),
      ],
    }),
    (p) => {
      if (p.startsWith(`${base}/active/timeouts`)) {
        const { timeouts: items, total = items.length } = state;
        return { items, total, people } satisfies ActiveTimeouts;
      }
      if (p.startsWith(`${base}/active/bans`)) {
        return { items: state.bans, next: "", people } satisfies ActiveBans;
      }
      if (p.startsWith("/api/members?q=")) {
        return { items: [people[ana]] };
      }
      return (
        {
          [`${base}/lockdown`]: lockdownStatus(),
          [channelsPath]: { channels: [{ id: "201", name: "rules", type: 0 }] },
        }[p] ?? { items: [], next: "", people: {} }
      );
    },
    () => {
      const answer = answers();
      if (!(answer instanceof Error)) {
        state.timeouts = [];
        state.bans = [];
      }
      return answer;
    },
  );
  return { ...renderApp(api, { path, sections: [section, before] }), state, sent, calls };
}

const done: ActionResult = { case: 43, dm: "", problem: "", change: "" };

const rowsOf = async (region: string) =>
  within(await screen.findByRole("region", { name: region })).findAllByRole("listitem");

describe("the Active page's people", () => {
  it("lists the timeouts and temporary bans with their end, case, moderator and reason", async () => {
    setup({
      timeouts: [
        timeout(),
        timeout({ userId: ben, case: null, moderatorId: null, reason: "", canLift: false }),
      ],
      total: 300,
      bans: [ban({ cause: "permissions" }), ban({ userId: ana, endsAt: "2026-12-12T11:59:00Z" })],
    });
    const timeouts = await rowsOf("Timeouts");
    expect(timeouts.map((r) => r.textContent)).toEqual([
      "anaEnds in 2 hours#42RowanspamUntimeout",
      "benEnds in 2 hours",
    ]);
    expect(screen.getByText("2 of 300")).toBeDefined();
    const bans = await rowsOf("Temporary bans");
    expect(bans.map((r) => r.textContent)).toEqual([
      "benEnds in 3 daysFailed: missing permissions#41RowanraidUnban",
      "anaEnding#41RowanraidUnban",
    ]);
    expect(screen.queryByRole("button", { name: "Untimeout ben" })).toBeNull();
  });

  it("names a channel in a reason", async () => {
    setup({ timeouts: [timeout({ reason: "See <#201>" })] });
    expect(await screen.findByText("See #rules")).toBeDefined();
  });

  it("says when there are none", async () => {
    setup();
    expect(await screen.findByText("No timeouts")).toBeDefined();
    expect(await screen.findByText("No temporary bans")).toBeDefined();
  });

  it.each([
    ["Untimeout ana", "Untimeout", `${base}/members/${ana}/untimeout`],
    ["Unban ben", "Unban", `${base}/members/${ben}/unban`],
  ])("%s: the dialog outlives its row", async (button, title, path) => {
    const view = setup({ timeouts: [timeout()], bans: [ban()], answers: [done] });
    await view.user.click(await screen.findByRole("button", { name: button }));
    const dialog = within(await screen.findByRole("alertdialog", { name: title }));
    await view.user.type(dialog.getByRole("textbox", { name: "Reason" }), "appeal");
    view.state.timeouts = [];
    view.state.bans = [];
    await refetched(view.queryClient);
    expect(screen.queryByRole("button", { name: button, hidden: true })).toBeNull();
    expect(dialog.getByRole("textbox", { name: "Reason" })).toHaveProperty("value", "appeal");
    await view.user.click(dialog.getByRole("button", { name: title }));
    expect((await screen.findByRole("status")).textContent).toBe("Case 43");
    await waitFor(() => expect(document.activeElement?.tagName).toBe("H2"));
    expect(view.sent).toEqual([
      {
        method: "POST",
        path: path,
        body: { reason: "appeal", once: expect.stringMatching(/^[0-9a-f]{32}$/) },
      },
    ]);
  });

  it("gives the focus of a row that goes to its list's heading, and leaves it elsewhere", async () => {
    const view = setup({ timeouts: [timeout(), timeout({ userId: ben })], answers: [done] });
    const cancel = async (button: string) => {
      const opener = await screen.findByRole("button", { name: button });
      await view.user.click(opener);
      await view.user.click(await screen.findByRole("button", { name: "Cancel" }));
      await waitFor(() => expect(document.activeElement).toBe(opener));
    };
    await cancel("Untimeout ana");
    view.state.timeouts = [timeout({ userId: ben })];
    await refetched(view.queryClient);
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Timeouts" }));
    await cancel("Untimeout ben");
    const elsewhere = screen.getByRole("link", { name: "Cases" });
    elsewhere.focus();
    view.state.timeouts = [];
    await refetched(view.queryClient);
    expect(screen.queryByRole("button", { name: "Untimeout ben" })).toBeNull();
    expect(document.activeElement).toBe(elsewhere);
  });

  it("loads the lists again after an unclear answer, and keeps the dialog", async () => {
    const view = setup({
      timeouts: [timeout()],
      answers: [apiError(502, CodeDiscordNoAnswer, "No answer from Discord.")],
    });
    await view.user.click(await screen.findByRole("button", { name: "Untimeout ana" }));
    const dialog = within(await screen.findByRole("alertdialog"));
    const asked = () => view.calls.filter((p) => p === `${base}/active/timeouts`).length;
    const before = asked();
    await view.user.click(dialog.getByRole("button", { name: "Untimeout" }));
    expect(await dialog.findByText("No answer from Discord.")).toBeDefined();
    await waitFor(() => expect(asked()).toBeGreaterThan(before));
    expect(dialog.getByRole("button", { name: "Untimeout" })).toHaveProperty("disabled", true);
  });
});

describe("the member page's Active", () => {
  it("shows the person's own and ends it", async () => {
    const view = setup({ timeouts: [timeout()], answers: [done] }, `/members/${ana}`);
    await view.user.click(await screen.findByRole("button", { name: "Untimeout ana" }));
    expect(view.calls).toEqual(
      expect.arrayContaining([
        `${base}/active/timeouts?member=${ana}`,
        `${base}/active/bans?member=${ana}`,
      ]),
    );
    const dialog = within(await screen.findByRole("alertdialog"));
    await view.user.click(dialog.getByRole("button", { name: "Untimeout" }));
    expect(await screen.findByText("Nothing active")).toBeDefined();
    expect(screen.getByRole("status").textContent).toBe("Case 43");
    await waitFor(() =>
      expect(document.activeElement?.contains(screen.getByText("Nothing active"))).toBe(true),
    );
    expect(document.activeElement).not.toBe(document.body);
  });

  it("keeps the dialog and its text when the phone is turned, and back", async () => {
    const turn = (to: number) =>
      act(() => {
        window.innerWidth = to;
        for (const l of listeners) {
          l();
        }
      });
    const listeners = new Set<() => void>();
    vi.stubGlobal("matchMedia", () => ({
      matches: false,
      addEventListener: (_: string, l: () => void) => listeners.add(l),
      removeEventListener: (_: string, l: () => void) => listeners.delete(l),
    }));
    const view = setup({ timeouts: [timeout()], answers: [done] }, `/members/${ana}`);
    await view.user.click(await screen.findByRole("button", { name: "Untimeout ana" }));
    const text = await screen.findByRole("textbox", { name: "Reason" });
    await view.user.type(text, "appeal");
    for (const [to, tabs] of [
      [390, 1],
      [844, 0],
      [390, 1],
    ] as const) {
      turn(to);
      expect(screen.queryAllByRole("tablist", { hidden: true })).toHaveLength(tabs);
      expect(screen.getByRole("textbox", { name: "Reason" })).toBe(text);
      expect(text).toHaveProperty("value", "appeal");
    }
    expect(
      screen.getByRole("tab", { name: "Active", hidden: true }).getAttribute("aria-selected"),
    ).toBe("true");
  });
});
