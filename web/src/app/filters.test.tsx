import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { searchDelayMs } from "@/app/search";
import { sections } from "@/app/sections";
import { fakeApi, me, renderApp } from "@/test/app";

// What the address of each filtered list means: the request it makes, the chips it shows, and what
// a change writes back. Addresses are shared and bookmarked, so they keep their meaning.

const ana = "1188000000000000472";
const bo = "1188000000000000101";
const general = "1200000000000000010";

// The clocks go forward on the day the ranges below hold: it has 23 hours.
const zone = "America/New_York";
const day = "2026-03-08";
const start = "2026-03-08T05:00:00.000Z";
const end = "2026-03-09T04:00:00.000Z";

interface FilteredList {
  readonly path: string;
  readonly api: string;
  /** An address with every filter, out of order, beside values that aren't valid. */
  readonly given: string;
  /** What it asks for. */
  readonly asked: string;
  readonly chips: readonly string[];
  /** The address without its first chip: what was valid, in the page's order. */
  readonly left: string;
  /** The address Clear leaves. */
  readonly cleared?: string;
  /** The list has From and To. */
  readonly days?: boolean;
}

const dates = `from=${day}&to=${day}`;
const chipDays = ["From: Mar 8", "To: Mar 8"];
const askedDays = `from=${start}&to=${end}`;

const lists: readonly FilteredList[] = [
  {
    path: "/audit",
    api: "/api/audit",
    given: `to=${day}&from=${day}&failed=true&section=tags&member=${ana}&member=${bo}&x=1`,
    asked: `failed=true&${askedDays}&section=tags&user=${ana}`,
    chips: [`Member: ${ana}`, "Page: tags", "Status: Failed", ...chipDays],
    left: `section=tags&failed=true&${dates}`,
    days: true,
  },
  {
    path: "/audit/settings",
    api: "/api/m/settings/history",
    given: `to=${day}&from=${day}&member=${ana}&group=levels&x=1`,
    asked: `${askedDays}&group=levels&user=${ana}`,
    chips: ["Page: levels", `Member: ${ana}`, ...chipDays],
    left: `member=${ana}&${dates}`,
    days: true,
  },
  {
    path: "/m/antispam/hits",
    api: "/api/m/antispam/hits",
    given: `to=${day}&from=${day}&case=41&member=${ana}&x=1`,
    asked: `case=41&${askedDays}&member=${ana}`,
    chips: [`Member: ${ana}`, "Case: #41", ...chipDays],
    left: `case=41&${dates}`,
    days: true,
  },
  {
    path: "/m/shadowlog",
    api: "/api/m/shadowlog/entries",
    given: `to=${day}&from=${day}&member=${ana}&module=tags&x=1`,
    asked: `${askedDays}&member=${ana}&module=tags`,
    chips: ["Feature: tags", `Member: ${ana}`, ...chipDays],
    left: `member=${ana}&${dates}`,
    days: true,
  },
  {
    path: "/m/tags/shadowlog",
    api: "/api/m/shadowlog/entries",
    given: `to=${day}&from=${day}&member=${ana}&module=levels`,
    asked: `${askedDays}&member=${ana}&module=tags`,
    chips: [`Member: ${ana}`, ...chipDays],
    left: dates,
    days: true,
  },
  {
    path: "/m/modlog/messages",
    api: "/api/m/modlog/messages",
    given:
      `message=1300000000000000001&to=${day}&from=${day}&channel=${general}&channel=x&author=${ana}` +
      `&author=${bo}&author=${ana}&kind=edited&q=+a%26b+&x=1`,
    asked: `author=${ana}&author=${bo}&channel=${general}&${askedDays}&kind=edited&message=1300000000000000001&q=a%26b`,
    chips: [
      `Author: ${ana}`,
      `Author: ${bo}`,
      "Channel: #general",
      ...chipDays,
      "Message: 1300000000000000001",
    ],
    left: `q=a%26b&kind=edited&author=${bo}&channel=${general}&${dates}&message=1300000000000000001`,
    days: true,
  },
  {
    path: "/m/mod/cases",
    api: "/api/m/mod/cases",
    given:
      `q=+spam+&to=${day}&from=${day}&active=true&source=bot&source=nowhere&action=kick&action=ban` +
      `&action=nuke&moderator=${bo}&member=${ana}&member=x&member=${ana}&x=1`,
    asked: `action=kick&action=ban&active=true&${askedDays}&member=${ana}&moderator=${bo}&q=spam&source=bot`,
    chips: [
      `Member: ${ana}`,
      `Moderator: ${bo}`,
      "Action: Kick",
      "Action: Ban",
      "Source: Command",
      "Timeout: Active",
      ...chipDays,
    ],
    left: `moderator=${bo}&action=kick&action=ban&source=bot&active=true&${dates}&q=spam`,
    cleared: "q=spam",
    days: true,
  },
  {
    path: "/m/mod/channels",
    api: "/api/m/mod/channel-actions",
    given: `q=+gen+&action=lock&action=nuke&moderator=${bo}&channel=${general}&channel=x&x=1`,
    asked: `action=lock&channel=${general}&moderator=${bo}`,
    chips: [`Channel: ${general}`, `Moderator: ${bo}`, "Action: Lock"],
    left: `moderator=${bo}&action=lock&q=gen`,
    cleared: "q=gen",
  },
  {
    path: "/m/github/issues",
    api: "/api/m/github/filings",
    given: `form=Bug+report&member=${ana}&state=filed&x=1`,
    asked: `form=Bug report&member=${ana}&state=filed`,
    chips: [`Member: ${ana}`, "Form: Bug report"],
    left: "state=filed&form=Bug+report",
    cleared: "state=filed",
  },
  {
    path: "/m/github/fixes",
    api: "/api/m/github/fixes",
    given: "status=waiting&x=1",
    asked: "status=waiting",
    chips: ["State: Waiting"],
    left: "",
  },
];

/** A query's parameters by name: their order means nothing, that of one's values is kept. */
function byName(query: string): string {
  const q = new URLSearchParams(query);
  q.sort();
  return [...q].map(([k, v]) => `${k}=${v}`).join("&");
}

const names = ["antispam", "github", "mod", "modlog", "settings", "shadowlog", "tags"];

/** The app at `path`, every list empty; what was asked of the list at `api`, by name. */
function open(path: string, api: string) {
  const calls: string[] = [];
  const answer = {
    items: [],
    next: "",
    people: {},
    features: [],
    channels: {},
    roles: {},
    threads: {},
    forms: [],
    groups: [],
    from: "2026-12-06T18:00:00Z",
  };
  const channels = [{ id: general, name: "general", type: 0, position: 0, parentId: null }];
  const view = renderApp(
    fakeApi({
      me: () =>
        Promise.resolve(
          me({
            sections: names.map((name) => ({ name, title: name, cap: "dashboard.use" })),
            caps: [
              ...["dashboard.use", "dashboard.audit", "settings.view", "shadowlog.view"],
              ...["antispam.hits", "github.filing", "mod.cases.view", "modlog.messages"],
            ],
          }),
        ),
      get: <T,>(asked: string) => {
        const u = new URL(asked, "http://x");
        if (u.pathname === api) {
          calls.push(byName(u.search));
        }
        const answers: Record<string, unknown> = {
          [api]: answer,
          "/api/members": answer,
          "/api/m/settings/groups": answer,
          "/api/m/modlog/channels": { channels },
        };
        return u.pathname in answers
          ? Promise.resolve(answers[u.pathname] as T)
          : Promise.reject(new Error(`unexpected ${asked}`));
      },
    }),
    { path, sections },
  );
  const search = () => view.router.state.location.search.replace(/^\?/, "");
  return { ...view, calls, search };
}

const removeButtons = () => screen.queryAllByRole("button", { name: /^Remove / });
const chips = () =>
  removeButtons().map((b) => b.getAttribute("aria-label")?.replace("Remove ", "") ?? "");

beforeEach(() => {
  vi.stubEnv("TZ", zone);
  vi.useFakeTimers({
    shouldAdvanceTime: true,
    now: Date.parse("2026-12-13T18:00:00Z"),
    toFake: ["Date"],
  });
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllEnvs();
});

describe.each(lists)("the address of $path", (l) => {
  it("asks the API for what is valid in it, and shows it", async () => {
    const { calls, search } = open(`${l.path}?${l.given}`, l.api);
    await screen.findByText("No results.");
    expect(calls).toEqual([byName(l.asked)]);
    await waitFor(() => expect(chips()).toEqual(l.chips));
    // Opening it doesn't rewrite it.
    expect(search()).toBe(l.given);
  });

  it("asks for the whole list without filters", async () => {
    const { calls } = open(l.path, l.api);
    await screen.findByText("No results.");
    expect(calls).toEqual([l.path === "/m/tags/shadowlog" ? "module=tags" : ""]);
    expect(chips()).toEqual([]);
  });

  it("is written back without what isn't valid, and Back leads to it again", async () => {
    const { user, router, search } = open(`${l.path}?${l.given}`, l.api);
    await screen.findByText("No results.");
    await user.click(removeButtons()[0] as HTMLElement);
    await waitFor(() => expect(search()).toBe(l.left));
    expect(router.state.historyAction).toBe("PUSH");
    expect(chips()).toEqual(l.chips.slice(1));
    await router.navigate(-1);
    await waitFor(() => expect(chips()).toEqual(l.chips));
    expect(search()).toBe(l.given);
    await user.click(screen.getByRole("button", { name: "Clear" }));
    await waitFor(() => expect(search()).toBe(l.cleared ?? ""));
    expect(chips()).toEqual([]);
  });
});

describe.each(lists.filter((l) => l.days))("the days of $path", (l) => {
  it("replace the address, and ask nothing when From is after To", async () => {
    const { user, router, calls, search } = open(`${l.path}?from=${day}`, l.api);
    await screen.findByText("No results.");
    await user.click(screen.getByRole("button", { name: "Filters" }));
    const to = screen.getByLabelText("To") as HTMLInputElement;
    expect((screen.getByLabelText("From") as HTMLInputElement).value).toBe(day);
    expect(to.min).toBe(day);
    fireEvent.change(to, { target: { value: day } });
    await waitFor(() => expect(search()).toBe(dates));
    expect(router.state.historyAction).toBe("REPLACE");
    await waitFor(() => expect(calls.at(-1)).toContain(`to=${end}`));
    const before = calls.length;
    fireEvent.change(to, { target: { value: "2026-03-01" } });
    await screen.findByText("From is after To.");
    expect(search()).toBe(`from=${day}&to=2026-03-01`);
    expect(to.getAttribute("aria-invalid")).toBe("true");
    expect(calls).toHaveLength(before);
  });
});

describe("the search in the address", () => {
  const long = "a".repeat(101);
  it.each([
    ["/m/modlog/messages", "/api/m/modlog/messages", `q=${"a".repeat(100)}`],
    ["/m/mod/cases", "/api/m/mod/cases", ""],
  ])("of %s holds 100 characters", async (path, api, asked) => {
    const { calls } = open(`${path}?q=${long}`, api);
    await screen.findByText("No results.");
    expect(calls).toEqual([asked]);
  });

  it.each([
    ["/m/modlog/messages", "/api/m/modlog/messages", "Search text"],
    ["/m/mod/cases", "/api/m/mod/cases", "Search"],
  ])("of %s changes on Enter alone", async (path, api, name) => {
    const { user, calls, router, search } = open(path, api);
    await screen.findByText("No results.");
    const box = screen.getByRole("searchbox", { name });
    await user.type(box, "spam");
    await new Promise((r) => setTimeout(r, 2 * searchDelayMs));
    expect(calls).toEqual([""]);
    expect(search()).toBe("");
    await user.keyboard("{Enter}");
    await waitFor(() => expect(calls).toEqual(["", "q=spam"]));
    expect(router.state.historyAction).toBe("PUSH");
    await router.navigate(-1);
    await waitFor(() => expect((box as HTMLInputElement).value).toBe(""));
  });
});
