import { act, fireEvent, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as autoresp from "@/sections/autoresp/fixtures";
import { fix } from "@/sections/github/fixtures";
import { action } from "@/sections/mod/channels-fixtures";
import { apiError, fakeApi, me, renderApp } from "@/test/app";
import { channels } from "@/test/settings";
import { accessDoc } from "./access-fixtures";
import { sections } from "./sections";

// The lists that load page by page while rows keep coming (ADR 0029 §4).

const ana = "1188000000000000472";
const person = { id: ana, name: "ana", avatar: "", left: false };
const people = { [ana]: person };
const from = "2026-12-15T00:00:00Z";

/** When row `n` was made: a minute apart, so no two message entries read as one by chance. */
const at = (n: number) => new Date(Date.parse("2026-12-20T00:00:00Z") + n * 60_000).toISOString();

interface Row {
  readonly n: number;
  readonly text: string;
}

/** A list of the app: where it is, its endpoint, a row on the wire and its page. */
interface Case {
  readonly path: string;
  readonly endpoint: string;
  readonly row: (r: Row) => object;
  readonly page: (items: object[], next: string) => object;
}

const plain = (items: object[], next: string) => ({ items, next, people });

const caseRow = ({ n, text }: Row) => ({
  number: n,
  action: "ban",
  targetId: ana,
  moderatorId: ana,
  source: "bot",
  createdAt: at(n),
  expiresAt: null,
  ended: null,
  reason: text,
  dm: "sent",
});

const messageRow = ({ n, text }: Row) => ({
  id: n,
  kind: "deleted",
  messageId: String(1_300_000_000_000_000_000n + BigInt(n)),
  channelId: "1100000000000000001",
  parentId: null,
  authorId: ana,
  cached: true,
  bulk: false,
  content: text,
  after: null,
  attachments: [],
  afterAttachments: null,
  sentAt: at(n),
  at: at(n),
  jump: "https://discord.com/channels/1/2",
});

const lists: Record<string, Case> = {
  cases: {
    path: "/m/mod/cases",
    endpoint: "/api/m/mod/cases",
    row: caseRow,
    page: plain,
  },
  "channel actions": {
    path: "/m/mod/channels",
    endpoint: "/api/m/mod/channel-actions",
    row: ({ n, text }) => action({ id: String(n), channelName: text, channelId: String(n) }),
    page: plain,
  },
  messages: {
    path: "/m/modlog/messages",
    endpoint: "/api/m/modlog/messages",
    row: messageRow,
    page: (items, next) => ({ items, next, people, threads: {}, from }),
  },
  audit: {
    path: "/audit",
    endpoint: "/api/audit",
    row: ({ n, text }) => ({
      id: n,
      userId: ana,
      method: "POST",
      route: "/x",
      section: "",
      summary: text,
      status: 200,
      at: at(n),
    }),
    page: plain,
  },
  fixes: {
    path: "/m/github/fixes",
    endpoint: "/api/m/github/fixes",
    row: ({ n, text }) => fix({ id: n, number: n, title: text, closedAt: at(n) }),
    page: plain,
  },
  binding: {
    path: "/audit/binding",
    endpoint: "/api/binding",
    row: ({ n, text }) => ({ id: n, at: at(n), action: text, guildId: "100" }),
    page: plain,
  },
  "access history": {
    path: "/access",
    endpoint: "/api/access/history",
    row: ({ n, text }) => ({ revision: n, at: at(n), by: ana, via: "cli", changes: [text] }),
    page: plain,
  },
  "a member's cases": {
    path: `/members/${ana}`,
    endpoint: "/api/m/mod/cases",
    row: caseRow,
    page: plain,
  },
  "a member's messages": {
    path: `/members/${ana}`,
    endpoint: "/api/m/modlog/messages",
    row: messageRow,
    page: (items, next) => ({ items, next, people, threads: {}, from }),
  },
  "a member's history": {
    path: `/members/${ana}`,
    endpoint: `/api/m/modlog/people/${ana}`,
    row: ({ n, text }) => ({
      id: n,
      kind: "kicked",
      at: at(n),
      names: { username: "ana", globalName: null, nick: null },
      before: null,
      moderatorId: ana,
      reason: text,
      case: null,
      rejoin: false,
      bypass: false,
      pending: false,
    }),
    page: (items, next) => ({
      person,
      inServer: true,
      left: false,
      joinedAt: null,
      createdAt: "2019-07-01T10:00:00Z",
      events: { items, next },
      people,
    }),
  },
};

const pageSize = 50;

/** The app at a list's page on fake timers; `rows` is the list as the server has it, oldest first. */
async function open(name: string, count: number) {
  const list = lists[name] as Case;
  const rows: Row[] = [];
  const add = (n: number) => {
    for (let i = 0; i < n; i++) {
      rows.push({ n: rows.length + 1, text: `row ${rows.length + 1}` });
    }
  };
  add(count);
  const failing = new Map<string, Error>();
  const calls: string[] = [];
  const answers: Record<string, unknown> = {
    "/api/access": accessDoc(),
    "/api/m/mod/channels": { channels: [] },
    "/api/m/mod/lockdown": { lockdown: null, unlocking: 0, people: {} },
    "/api/m/modlog/channels": { channels: [] },
    "/api/m/settings/groups": { groups: [] },
    "/api/m/settings/guild/channels": { channels },
    "/api/m/mod/cases/3": {
      ...caseRow({ n: 3, text: "row 3" }),
      jumpUrl: "",
      reasonEditedBy: null,
      reasonEditedAt: null,
      auditEntryId: null,
      extra: {},
      actions: [],
      people,
    },
  };
  const get = <T,>(url: string): Promise<T> => {
    calls.push(url);
    const failure = failing.get(url);
    if (failure !== undefined) {
      return Promise.reject(failure);
    }
    const u = new URL(url, "http://localhost");
    let answer = answers[u.pathname];
    const asked = Object.values(lists).find((l) => l.endpoint === u.pathname);
    if (asked !== undefined) {
      const limit = Number(u.searchParams.get("limit") ?? pageSize);
      const before = Number(u.searchParams.get("before") ?? Number.POSITIVE_INFINITY);
      const all = asked.endpoint === list.endpoint ? rows : [];
      const left = all.filter((r) => r.n < before).reverse();
      const items = left.slice(0, limit);
      const next = left.length > limit ? String(items.at(-1)?.n) : "";
      answer = asked.page(items.map(asked.row), next);
    }
    return answer === undefined
      ? Promise.reject(new Error(`unexpected ${url}`))
      : Promise.resolve(structuredClone(answer) as T);
  };
  const names = sections.map((s) => s.name);
  const api = fakeApi({
    me: () =>
      Promise.resolve(
        me(
          {
            caps: ["access.manage", "dashboard.audit", "dashboard.setup", "dashboard.use"],
            sections: names.map((n) => ({ name: n, title: `Section ${n}`, cap: "dashboard.use" })),
          },
          { admin: true },
        ),
      ),
    get,
  });
  const view = renderApp(api, { path: list.path, sections });
  for (let i = 0; i < 5; i++) {
    await pass(10);
  }
  return { ...view, rows, add, calls, failing, endpoint: list.endpoint };
}

function pass(ms: number): Promise<void> {
  return act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

const poll = () => pass(10_100);

/** Whether row `n` is on the page; a binding row shows its text as the action. */
const shown = (n: number) => screen.queryByText(`row ${n}`) !== null;
const container = (n: number) =>
  screen.getByText(`row ${n}`).closest<HTMLElement>("[data-live-list]") as HTMLElement;
const news = () => screen.queryByRole("button", { name: /new$/ });

/** Puts the top of row `n`'s list `y` px from the top of the window. */
function scrollTo(n: number, y: number): void {
  vi.spyOn(container(n), "getBoundingClientRect").mockReturnValue(new DOMRect(0, y, 100, 1000));
}

beforeEach(() => {
  vi.useFakeTimers({ now: Date.parse("2026-12-22T12:00:00Z") });
});

afterEach(() => {
  vi.restoreAllMocks();
  document.getSelection()?.removeAllRanges();
  vi.useRealTimers();
});

describe.each(Object.keys(lists))("%s", (name) => {
  it("takes new rows in while nobody reads", async () => {
    const { add } = await open(name, 3);
    const row = screen.getByText("row 3");
    add(2);
    await poll();
    expect(shown(5)).toBe(true);
    expect(news()).toBeNull();
    expect(screen.getByText("row 3")).toBe(row);
  });

  it("holds them back from someone reading, whose rows change in place", async () => {
    const { add, rows } = await open(name, 3);
    const list = container(3);
    // A time in a row opens to the full one, except in the access history.
    const button = within(list).queryAllByRole("button")[0];
    const row = screen.getByText("row 3");
    if (button === undefined) {
      document.getSelection()?.selectAllChildren(row);
    } else {
      button.focus();
      fireEvent.click(button);
      await pass(100);
      expect(screen.getByRole("dialog")).toBeDefined();
    }
    const focused = document.activeElement;
    add(1);
    rows[1] = { n: 2, text: "changed" };
    await poll();
    expect(shown(4)).toBe(false);
    expect(screen.getByText("changed")).toBeDefined();
    expect(screen.getByText("row 3")).toBe(row);
    expect(document.activeElement).toBe(focused);
    expect(screen.queryByRole("dialog") !== null).toBe(button !== undefined);
    add(1);
    await poll();
    fireEvent.click(screen.getByRole("button", { name: "2 new", hidden: true }));
    await pass(100);
    expect(shown(5) && shown(4)).toBe(true);
    expect(news()).toBeNull();
    expect(screen.getByText("row 3")).toBe(row);
  });
});

describe("reading", () => {
  it("is a list whose top is out of view", async () => {
    const { add } = await open("cases", 60);
    scrollTo(60, -300);
    add(1);
    await poll();
    expect(shown(61)).toBe(false);
    expect(news()?.textContent).toBe("1 new");
    scrollTo(60, 0);
    await poll();
    expect(shown(61)).toBe(true);
    expect(news()).toBeNull();
  });

  it("is text selected in it, not elsewhere", async () => {
    const { add } = await open("cases", 3);
    document.getSelection()?.selectAllChildren(screen.getByRole("heading", { level: 1 }));
    add(1);
    await poll();
    expect(shown(4)).toBe(true);
    document.getSelection()?.selectAllChildren(screen.getByText("row 3"));
    add(1);
    await poll();
    expect(shown(5)).toBe(false);
    expect(document.getSelection()?.toString()).toBe("row 3");
  });

  it("is another list on the page in use, which rows coming in above would push away", async () => {
    const { add } = await open("a member's cases", 3);
    const own = container(3);
    const other = [...document.querySelectorAll("[data-live-list]")].find((l) => l !== own);
    document.getSelection()?.selectAllChildren(other as Element);
    add(1);
    await poll();
    expect(shown(4)).toBe(false);
    document.getSelection()?.removeAllRanges();
    await poll();
    expect(shown(4)).toBe(true);
  });
});

describe("the button", () => {
  it("is announced once per appearance and brings the reader to the top", async () => {
    const { add } = await open("cases", 60);
    const list = container(60);
    const region = list.querySelector("[aria-live=polite]");
    const scroll = vi.spyOn(window, "scrollTo").mockReturnValue(undefined);
    scrollTo(60, -300);
    expect(region?.textContent).toBe("");
    add(1);
    await poll();
    add(1);
    await poll();
    expect(news()?.textContent).toBe("2 new");
    expect(region?.textContent).toBe("1 new");
    fireEvent.click(news() as HTMLElement);
    await pass(100);
    expect(scroll).toHaveBeenCalledExactlyOnceWith({ top: 0 });
    expect(document.activeElement).toBe(list);
    expect(region?.textContent).toBe("");
    // The list itself having the focus is not reading.
    scrollTo(60, 0);
    add(1);
    await poll();
    expect(shown(63)).toBe(true);
    expect(document.activeElement).toBe(list);
    expect(scroll).toHaveBeenCalledTimes(1);
  });

  it("says 50+ once rows may be missing in between, and the list starts over", async () => {
    const { add, calls } = await open("cases", 120);
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    await pass(100);
    expect(shown(21)).toBe(true);
    scrollTo(120, -300);
    add(400);
    await poll();
    expect(news()?.textContent).toBe("50+ new");
    fireEvent.click(news() as HTMLElement);
    await pass(100);
    expect(shown(520) && shown(471)).toBe(true);
    expect(shown(470) || shown(120)).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    await pass(100);
    expect(calls.at(-1)).toBe("/api/m/mod/cases?before=471");
    expect(shown(470) && shown(421)).toBe(true);
  });
});

describe("Load more", () => {
  it("goes on from the last row while rows wait, and drops none coming in meanwhile", async () => {
    const { add, calls } = await open("cases", 120);
    screen.getByRole("link", { name: "Case 100" }).focus();
    add(3);
    await poll();
    expect(news()?.textContent).toBe("3 new");
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    await pass(100);
    expect(calls.at(-1)).toBe("/api/m/mod/cases?before=71");
    expect(shown(121)).toBe(false);
    expect(news()?.textContent).toBe("3 new");
    fireEvent.click(news() as HTMLElement);
    await pass(100);
    const rows = screen.getAllByText(/^row \d+$/).map((e) => Number(e.textContent?.slice(4)));
    expect(rows).toEqual(Array.from({ length: 103 }, (_, i) => 123 - i));
    expect(calls.filter((c) => c.includes("before"))).toHaveLength(1);
  });

  it("asks for the first page only, however many are loaded", async () => {
    const { calls } = await open("cases", 200);
    for (let i = 0; i < 2; i++) {
      fireEvent.click(screen.getByRole("button", { name: "Load more" }));
      await pass(100);
    }
    calls.length = 0;
    await pass(60_500);
    const own = calls.filter((c) => c.startsWith("/api/m/mod/cases"));
    expect(own).toEqual(Array(6).fill("/api/m/mod/cases"));
  });

  it("keeps its failure and Retry while the list is asked for again", async () => {
    const { add, failing } = await open("cases", 60);
    failing.set("/api/m/mod/cases?before=11", apiError(500, "internal", "Down."));
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    await pass(100);
    const retry = screen.getByRole("button", { name: "Retry" });
    retry.focus();
    add(1);
    await poll();
    expect(document.activeElement).toBe(retry);
    failing.clear();
    fireEvent.click(retry);
    await pass(100);
    expect(shown(1)).toBe(true);
    expect(screen.queryByText("Down.")).toBeNull();
  });

  it("stays live after a failure, and when opened again", async () => {
    const { add, failing, router } = await open("cases", 60);
    failing.set("/api/m/mod/cases?before=11", apiError(500, "internal", "Down."));
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    await pass(100);
    add(1);
    await poll();
    expect(shown(61)).toBe(true);
    expect(screen.getByText("Down.")).toBeDefined();
    screen.getByRole("button", { name: "Retry" }).focus();
    add(1);
    await poll();
    expect(shown(62)).toBe(false);
    expect(news()?.textContent).toBe("1 new");
    await act(() => router.navigate("/m/mod/cases/3"));
    await pass(1_000);
    await act(() => router.navigate("/m/mod/cases"));
    await pass(100);
    expect(screen.queryByText("Down.")).toBeNull();
    add(1);
    await poll();
    expect(shown(63)).toBe(true);
  });
});

describe("a list opened again", () => {
  it("has the pages it had, all read again", async () => {
    const { rows, router } = await open("cases", 60);
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    await pass(100);
    await act(() => router.navigate("/m/mod/cases/3"));
    await pass(20_000);
    rows[2] = { n: 3, text: "edited" };
    await act(() => router.navigate("/m/mod/cases"));
    expect(shown(3)).toBe(true);
    await pass(100);
    expect(screen.getByText("edited")).toBeDefined();
    expect(shown(1)).toBe(true);
  });
});

describe("a list in an order of its own", () => {
  const url = "/api/m/autoresp/rules";

  async function openRules(pages: number) {
    let enabled = false;
    const calls: string[] = [];
    const sent: { resolve: () => void }[] = [];
    const rule = (id: number) =>
      autoresp.row({ id, name: `rule ${id}`, enabled: id === 1 && enabled });
    const api = fakeApi({
      me: () =>
        Promise.resolve(
          me({
            caps: ["dashboard.use", "autoresp.manage"],
            sections: [{ name: "autoresp", title: "Auto responses", cap: "dashboard.use" }],
          }),
        ),
      get: <T,>(path: string) => {
        calls.push(path);
        const n = Number(new URL(path, "http://localhost").searchParams.get("before") ?? 1);
        const answer = { ...autoresp.rules([rule(n)]), next: n < pages ? String(n + 1) : "" };
        return Promise.resolve(answer as T);
      },
      send: <T,>() => {
        enabled = true; // saved; the answer is still on its way
        return new Promise<T>((r) => {
          sent.push({ resolve: () => r(autoresp.rule({ id: 1, enabled: true }) as T) });
        });
      },
    });
    renderApp(api, { path: "/m/autoresp/rules", sections });
    await pass(100);
    for (let i = 1; i < pages; i++) {
      fireEvent.click(screen.getByRole("button", { name: "Load more" }));
      await pass(100);
    }
    calls.length = 0;
    return { calls, sent, save: () => (enabled = true) };
  }

  it("asks for every page, no more often in total than for one", async () => {
    const { calls, save } = await openRules(3);
    save();
    await pass(30_500);
    expect(calls.filter((c) => c.startsWith(url))).toEqual([
      url,
      `${url}?before=2`,
      `${url}?before=3`,
    ]);
    expect(screen.getByRole("switch", { name: /rule 1/ }).getAttribute("aria-checked")).toBe(
      "true",
    );
  });

  it("keeps a switch where it was put when a poll overtakes the save's answer", async () => {
    const { sent } = await openRules(1);
    const toggle = () =>
      screen.getByRole("switch", { name: /rule 1/ }).getAttribute("aria-checked");
    fireEvent.click(screen.getByRole("switch", { name: /rule 1/ }));
    await pass(10);
    expect(toggle()).toBe("true");
    await poll();
    expect(toggle()).toBe("true");
    sent[0]?.resolve();
    await pass(100);
    expect(toggle()).toBe("true");
  });
});
