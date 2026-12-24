import { focusManager } from "@tanstack/react-query";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Members } from "@/api/gen/dashboard";
import type { Case, CaseRow, Cases } from "@/api/gen/mod";
import type { Person } from "@/api/gen/people";
import { apiError, fakeApi, me, renderApp } from "@/test/app";
import { channelsPath } from "./channels-model";
import { casesQuery, noFilters } from "./model";
import { section } from "./routes";

const ana = "1188000000000000472";
const bo = "1188000000000000999";
const mod = "1100000000000000001";

function person(id: string, name: string, over: Partial<Person> = {}): Person {
  return { id, name, avatar: "", left: false, ...over };
}

const anaP = person(ana, "ana", { avatar: `avatars/${ana}/abc` });
const boP = person(bo, "bo", { left: true });
const modP = person(mod, "Rowan");
const people: Record<string, Person> = { [ana]: anaP, [bo]: boP, [mod]: modP };

function row(over: Partial<CaseRow> = {}): CaseRow {
  return {
    number: 42,
    action: "ban",
    targetId: ana,
    moderatorId: mod,
    source: "bot",
    createdAt: "2026-12-11T21:15:00Z",
    expiresAt: null,
    ended: null,
    reason: "Spam links in #general",
    dm: "sent",
    ...over,
  };
}

function cases(items: CaseRow[], next = ""): Cases {
  return { items, next, people };
}

function fullCase(over: Partial<Case> = {}): Case {
  return {
    number: 42,
    action: "timeout",
    targetId: ana,
    moderatorId: mod,
    reason: "Spam links\nin #general",
    source: "bot",
    createdAt: "2026-12-11T21:15:00Z",
    expiresAt: "2026-12-12T21:15:00Z",
    ended: null,
    dm: "failed",
    jumpUrl: "https://discord.com/channels/1/2/3",
    reasonEditedBy: null,
    reasonEditedAt: null,
    auditEntryId: null,
    extra: {},
    actions: [],
    people,
    ...over,
  };
}

/** A fake API answering GETs from `pages` by path, recording each path asked. */
function listApi(pages: Record<string, unknown>) {
  const calls: string[] = [];
  const api = fakeApi({
    me: () =>
      Promise.resolve(
        me({ sections: [{ name: "mod", title: "Moderation", cap: "dashboard.use" }] }),
      ),
    get: <T,>(path: string) => {
      calls.push(path);
      const v = pages[path];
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

function render(api: ReturnType<typeof listApi>["api"], path = "/m/mod/cases") {
  return renderApp(api, { path, sections: [section] });
}

function rows(): HTMLElement[] {
  return within(screen.getByRole("table")).getAllByRole("row").slice(1);
}

const base = "/api/m/mod/cases";

/** The case page's link back to the list (the navigation has its own "Cases"). */
function backLink(): HTMLElement {
  const nav = screen.getByRole("navigation", { name: "Navigation" });
  const link = screen.getAllByRole("link", { name: "Cases" }).find((l) => !nav.contains(l));
  if (link === undefined) {
    throw new Error("no back link");
  }
  return link;
}

afterEach(() => {
  vi.useRealTimers();
});

describe("case list", () => {
  it("lists cases in a table: number, action, member, moderator, reason, when; Load more", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse("2026-12-12T21:15:00Z") });
    const { api, calls } = listApi({
      [base]: cases(
        [
          row(),
          row({
            number: 41,
            action: "timeout",
            targetId: bo,
            reason: "",
            expiresAt: "2026-12-14T21:15:00Z",
            ended: null,
          }),
        ],
        "c1",
      ),
      [`${base}?before=c1`]: cases([row({ number: 40, action: "warn", targetId: "7" })]),
    });
    const { user } = render(api);
    await screen.findByRole("table");
    expect(screen.getByRole("heading", { level: 1, name: "Moderation" })).toBeDefined();
    const nav = screen.getByRole("navigation", { name: "Moderation" });
    expect(within(nav).getByRole("link", { name: "Cases" }).getAttribute("href")).toBe(
      "/m/mod/cases",
    );
    const [first, second] = rows();
    expect(first?.textContent).toBe("#42BananaRowanSpam links in #generalyesterday");
    expect(second?.textContent).toBe("#41TimeoutEnds in 2 daysboRowanNo reasonyesterday");
    expect(
      within(first as HTMLElement)
        .getByRole("link", { name: "Case 42" })
        .getAttribute("href"),
    ).toBe("/m/mod/cases/42");
    // Names open the member page.
    expect(
      within(first as HTMLElement)
        .getByRole("link", { name: "ana" })
        .getAttribute("href"),
    ).toBe(`/members/${ana}`);
    expect(
      within(first as HTMLElement)
        .getByRole("link", { name: "Rowan" })
        .getAttribute("href"),
    ).toBe(`/members/${mod}`);
    const avatar = (first as HTMLElement).querySelector("img");
    expect(avatar?.getAttribute("src")).toBe(
      `https://cdn.discordapp.com/avatars/${ana}/abc.png?size=64`,
    );
    await user.click(screen.getByRole("button", { name: "Load more" }));
    await waitFor(() => expect(rows()).toHaveLength(3));
    // A person the page doesn't name shows as the ID.
    expect(rows()[2]?.textContent).toContain("#40Warn7Rowan");
    expect(calls).toEqual([base, `${base}?before=c1`]);
    expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
  });

  it("shows a native case whose audit entry names nobody", async () => {
    const { api } = listApi({ [base]: cases([row({ source: "audit", moderatorId: null })]) });
    render(api);
    await screen.findByRole("table");
    const cell = within(rows()[0] as HTMLElement).getByText("Unknown");
    expect(cell.closest("a")).toBeNull();
  });

  it("shows a card per case on phones", async () => {
    window.innerWidth = 390;
    const { api } = listApi({ [base]: cases([row()]) });
    render(api);
    const link = await screen.findByRole("link", { name: "Case 42" });
    expect(screen.queryByRole("table")).toBeNull();
    const card = link.closest("li") as HTMLElement;
    expect(within(card).getByText("Spam links in #general")).toBeDefined();
    expect(within(card).getByRole("link", { name: "ana" }).getAttribute("href")).toBe(
      `/members/${ana}`,
    );
  });

  it.each([1280, 390])(
    "names a reason's channels at %i px: not one unseen, nor one cut",
    async (width) => {
      window.innerWidth = width;
      const { api, calls } = listApi({
        [base]: cases([row({ reason: "See <#201> and <#404>, then <#20" }), row({ number: 41 })]),
        [channelsPath]: { channels: [{ id: "201", name: "rules", type: 0 }] },
      });
      render(api);
      expect(await screen.findByText("See #rules and <#404>, then <#20")).toBeDefined();
      expect(calls.filter((p) => p === channelsPath)).toHaveLength(1);
    },
  );

  it("opens /m/mod as the case list", async () => {
    const { api } = listApi({ [base]: cases([]) });
    const { router } = render(api, "/m/mod");
    await screen.findByText("No results.");
    expect(router.state.location.pathname).toBe("/m/mod/cases");
  });

  it("reads the filters from the URL into the request and shows them as named chips", async () => {
    const f = {
      ...noFilters,
      members: [ana],
      moderators: [mod],
      actions: ["ban", "kick"],
      sources: ["antispam"],
      active: true,
      from: "2026-12-01",
      to: "2026-12-02",
      q: "spam",
    };
    const path = casesQuery(f);
    const rest = casesQuery({ ...f, members: [], actions: ["kick"], from: "", to: "" });
    const { api, calls } = listApi({
      [path]: cases([row()]),
      [rest]: cases([]),
      [casesQuery({ ...f, members: [], actions: [], from: "", to: "" })]: cases([]),
    });
    const { user, router } = render(
      api,
      `/m/mod/cases?member=${ana}&moderator=${mod}&action=ban&action=kick&source=antispam&active=true&from=2026-12-01&to=2026-12-02&q=spam`,
    );
    await screen.findByRole("table");
    expect(calls[0]).toBe(path);
    expect((screen.getByRole("searchbox", { name: "Search" }) as HTMLInputElement).value).toBe(
      "spam",
    );
    for (const name of [
      "Member: ana",
      "Moderator: Rowan",
      "Action: Ban",
      "Action: Kick",
      "Source: Anti-spam",
      "Timeout: Active",
    ]) {
      expect(screen.getByRole("button", { name: `Remove ${name}` })).toBeDefined();
    }
    await user.click(screen.getByRole("button", { name: "Remove Member: ana" }));
    await user.click(screen.getByRole("button", { name: "Remove Action: Ban" }));
    await user.click(screen.getByRole("button", { name: /^Remove From/ }));
    await user.click(screen.getByRole("button", { name: /^Remove To/ }));
    await screen.findByText("No results.");
    expect(router.state.location.search).toBe(
      `?moderator=${mod}&action=kick&source=antispam&active=true&q=spam`,
    );
    expect(calls.at(-1)).toBe(rest);
    // The empty page names nobody: the first page's people are kept, so no lookup is needed.
    expect(calls.some((c) => c.startsWith("/api/members"))).toBe(false);
    expect(screen.getByRole("button", { name: "Remove Moderator: Rowan" })).toBeDefined();
    await user.click(screen.getByRole("button", { name: "Clear" }));
    await waitFor(() => expect(router.state.location.search).toBe("?q=spam"));
  });

  it("searches the reason on Enter and clears it", async () => {
    const { api, calls } = listApi({
      [base]: cases([row()]),
      [`${base}?q=spam+links`]: cases([row()]),
    });
    const { user, router } = render(api);
    await screen.findByRole("table");
    const box = screen.getByRole("searchbox", { name: "Search" });
    await user.type(box, "  spam links {Enter}");
    await waitFor(() => expect(router.state.location.search).toBe("?q=spam+links"));
    await waitFor(() => expect(calls.at(-1)).toBe(`${base}?q=spam+links`));
    expect(document.activeElement).toBe(box);
    await user.click(screen.getByRole("button", { name: "Clear search" }));
    await waitFor(() => expect(router.state.location.search).toBe(""));
    // The button is gone; focus stays in the field rather than dropping to the page.
    expect(screen.queryByRole("button", { name: "Clear search" })).toBeNull();
    expect(document.activeElement).toBe(box);
  });

  it("asks for its first page only when the window regains focus", async () => {
    const { api, calls } = listApi({
      [base]: cases([row()], "c1"),
      [`${base}?before=c1`]: cases([row({ number: 41 })]),
    });
    const { user, queryClient } = render(api);
    queryClient.setDefaultOptions({ queries: { staleTime: 0 } });
    await screen.findByRole("table");
    await user.click(screen.getByRole("button", { name: "Load more" }));
    await waitFor(() => expect(rows()).toHaveLength(2));
    const before = calls.length;
    focusManager.setFocused(false);
    focusManager.setFocused(true);
    focusManager.setFocused(undefined);
    await new Promise((r) => setTimeout(r, 50));
    expect(calls.slice(before)).toEqual([base]);
  });

  it("holds back a short search with one line, and says the same for the server's query_short", async () => {
    const { api, calls } = listApi({
      [`${base}?member=${ana}&q=ab`]: apiError(400, "query_short", "Search needs more."),
      [`/api/members?q=${ana}`]: { items: [anaP] },
    });
    const { router } = render(api, "/m/mod/cases?q=ab");
    await screen.findByText("Short search: add a member or a range of 90 days at most.");
    expect(calls.filter((c) => c.startsWith(base))).toEqual([]);
    await router.navigate(`/m/mod/cases?member=${ana}&q=ab`);
    await waitFor(() => expect(calls).toContain(`${base}?member=${ana}&q=ab`));
    expect(
      await screen.findByText("Short search: add a member or a range of 90 days at most."),
    ).toBeDefined();
    expect(screen.queryByText("Search needs more.")).toBeNull();
  });

  it("says From is after To without asking", async () => {
    const { api, calls } = listApi({});
    render(api, "/m/mod/cases?from=2026-12-02&to=2026-12-01");
    await screen.findByText("From is after To.");
    expect(calls).toEqual([]);
  });

  it("shows the server's too-broad line", async () => {
    const { api } = listApi({
      [`${base}?q=the`]: apiError(422, "too_broad", "Too broad. Narrow the search."),
    });
    render(api, "/m/mod/cases?q=the");
    expect(await screen.findByText("Too broad. Narrow the search.")).toBeDefined();
  });

  it("picks members through the member search, actions and Active in the filters", async () => {
    const none = cases([]);
    const { api, calls } = listApi({
      [base]: none,
      [`${base}?member=${ana}`]: none,
      [`${base}?member=${ana}&action=kick`]: none,
      [`${base}?member=${ana}&action=kick&active=true`]: none,
      "/api/members?q=an": { items: [anaP, boP] } satisfies Members,
    });
    const { user, router } = render(api);
    await screen.findByText("No results.");
    await user.click(screen.getByRole("button", { name: "Filters" }));
    const member = screen.getByRole("group", { name: "Member" });
    await user.click(within(member).getByRole("button", { name: "Member Add" }));
    await user.type(screen.getByRole("combobox", { name: "Find member" }), "an");
    const option = await screen.findByRole("option", { name: "ana" });
    expect(screen.getByRole("option", { name: "bo Left" })).toBeDefined();
    await user.click(option);
    await waitFor(() => expect(router.state.location.search).toBe(`?member=${ana}`));
    expect(screen.getByRole("option", { name: "ana" }).getAttribute("aria-selected")).toBe("true");
    await user.keyboard("{Escape}");
    expect(screen.getByRole("button", { name: "Remove Member: ana" })).toBeDefined();
    await user.click(screen.getByRole("button", { name: "Kick", pressed: false }));
    await waitFor(() => expect(router.state.location.search).toBe(`?member=${ana}&action=kick`));
    await user.click(screen.getByRole("switch", { name: "Active" }));
    await waitFor(() =>
      expect(router.state.location.search).toBe(`?member=${ana}&action=kick&active=true`),
    );
    expect(calls.at(-1)).toBe(`${base}?member=${ana}&action=kick&active=true`);
  });

  it("keeps focus in the member search when an option is clicked", async () => {
    const none = cases([]);
    const { api } = listApi({
      [base]: none,
      [`${base}?member=${ana}`]: none,
      "/api/members?q=an": { items: [anaP, boP] } satisfies Members,
    });
    const { user, router } = render(api);
    await screen.findByText("No results.");
    await user.click(screen.getByRole("button", { name: "Filters" }));
    await user.click(screen.getByRole("button", { name: "Member Add" }));
    const box = screen.getByRole("combobox", { name: "Find member" });
    await user.type(box, "an");
    await user.click(await screen.findByRole("option", { name: "ana" }));
    await waitFor(() => expect(router.state.location.search).toBe(`?member=${ana}`));
    expect(document.activeElement).toBe(box);
  });

  it("ignores an Enter that confirms a composition, and one before the search settles", async () => {
    const { api, calls } = listApi({
      [base]: cases([]),
      "/api/members?q=an": { items: [anaP] } satisfies Members,
    });
    const { user, router } = render(api);
    await screen.findByText("No results.");
    await user.click(screen.getByRole("button", { name: "Filters" }));
    await user.click(screen.getByRole("button", { name: "Member Add" }));
    const box = screen.getByRole("combobox", { name: "Find member" });
    await user.type(box, "an");
    await screen.findByRole("option", { name: "ana" });
    // Chrome and Firefox flag the composing Enter; Safari sends keyCode 229 with isComposing false.
    fireEvent.keyDown(box, { key: "Enter", isComposing: true });
    fireEvent.keyDown(box, { key: "Enter", keyCode: 229 });
    // A newer text than the results are for: Enter waits for its search.
    await user.type(box, "a");
    fireEvent.keyDown(box, { key: "Enter" });
    await new Promise((r) => setTimeout(r, 50));
    expect(router.state.location.search).toBe("");
    expect(screen.getByRole("option", { name: "ana" }).getAttribute("aria-selected")).toBe("false");
    expect(calls.filter((c) => c.startsWith(base))).toEqual([base]);
  });

  it("names a picked member's chip from the picker at once, without a lookup", async () => {
    const { api, calls } = listApi({
      [base]: cases([]),
      "/api/members?q=an": { items: [anaP] } satisfies Members,
    });
    // The filtered list never answers: the chip can only be named from the picker.
    const get = api.get;
    api.get = <T,>(path: string) => {
      if (path !== `${base}?member=${ana}`) {
        return get<T>(path);
      }
      calls.push(path);
      return new Promise<T>(() => {});
    };
    const { user, router } = render(api);
    await screen.findByText("No results.");
    await user.click(screen.getByRole("button", { name: "Filters" }));
    await user.click(screen.getByRole("button", { name: "Member Add" }));
    await user.type(screen.getByRole("combobox", { name: "Find member" }), "an");
    await user.click(await screen.findByRole("option", { name: "ana" }));
    await user.keyboard("{Escape}");
    expect(router.state.location.search).toBe(`?member=${ana}`);
    // Named on the first render after the pick: the raw ID never shows.
    expect(screen.getByRole("button", { name: "Remove Member: ana" })).toBeDefined();
    expect(screen.queryByRole("button", { name: `Remove Member: ${ana}` })).toBeNull();
    expect(screen.queryByText(ana)).toBeNull();
    await new Promise((r) => setTimeout(r, 50));
    expect(calls).toContain(`${base}?member=${ana}`);
    expect(calls.some((c) => c === `/api/members?q=${ana}`)).toBe(false);
  });
});

describe("case list limits", () => {
  const snowflakes = (n: number) =>
    Array.from({ length: n }, (_, i) => String(1188000000000001000n + BigInt(i)));

  it("keeps 25 people per filter and names at most 5 unnamed chips through the member search", async () => {
    const many = snowflakes(30);
    const calls: string[] = [];
    const api = fakeApi({
      me: () =>
        Promise.resolve(
          me({ sections: [{ name: "mod", title: "Moderation", cap: "dashboard.use" }] }),
        ),
      get: <T,>(path: string) => {
        calls.push(path);
        if (path.startsWith("/api/members?q=")) {
          const id = path.slice("/api/members?q=".length);
          return Promise.resolve({ items: [person(id, `p${id.slice(-2)}`)] } as T);
        }
        return Promise.resolve(cases([]) as T);
      },
    });
    render(api, `/m/mod/cases?${many.map((id) => `member=${id}`).join("&")}&member=0&member=x`);
    await screen.findByText("No results.");
    const list = new URL(calls[0] ?? "", "http://x");
    expect(list.searchParams.getAll("member")).toEqual(many.slice(0, 25));
    await waitFor(() => expect(calls.filter((c) => c.startsWith("/api/members"))).toHaveLength(5));
    expect(calls.filter((c) => c.startsWith("/api/members"))).toEqual(
      many.slice(0, 5).map((id) => `/api/members?q=${id}`),
    );
    expect(await screen.findByRole("button", { name: "Remove Member: p00" })).toBeDefined();
    expect(screen.getByRole("button", { name: `Remove Member: ${many[5]}` })).toBeDefined();
  });

  it("spends no lookup on a chip already named, and looks up an ID in both filters once", async () => {
    const many = snowflakes(7);
    const calls: string[] = [];
    const api = fakeApi({
      me: () =>
        Promise.resolve(
          me({ sections: [{ name: "mod", title: "Moderation", cap: "dashboard.use" }] }),
        ),
      get: <T,>(path: string) => {
        calls.push(path);
        if (path.startsWith("/api/members?q=")) {
          const id = path.slice("/api/members?q=".length);
          return Promise.resolve({ items: [person(id, `p${id.slice(-2)}`)] } as T);
        }
        return Promise.resolve(cases([]) as T);
      },
    });
    const ids = many.slice(0, 6);
    const { queryClient } = render(
      api,
      `/m/mod/cases?${ids.map((id) => `member=${id}`).join("&")}&moderator=${many[1]}&moderator=${many[6]}`,
    );
    // Two chips are named already (a member picked earlier): they don't take lookup slots.
    for (const id of [many[0], many[2]]) {
      queryClient.setQueryData(["person", id], person(id as string, "known"));
    }
    await screen.findByText("No results.");
    await waitFor(() => expect(calls.filter((c) => c.startsWith("/api/members"))).toHaveLength(5));
    await new Promise((r) => setTimeout(r, 50));
    expect(calls.filter((c) => c.startsWith("/api/members"))).toEqual(
      [many[1], many[3], many[4], many[5], many[6]].map((id) => `/api/members?q=${id}`),
    );
  });

  it("turns the member search off once a filter holds 25", async () => {
    const many = snowflakes(25);
    const { api } = listApi({});
    api.get = <T,>(path: string) =>
      Promise.resolve((path.startsWith("/api/members") ? { items: [] } : cases([])) as T);
    const { user } = render(api, `/m/mod/cases?${many.map((id) => `member=${id}`).join("&")}`);
    await screen.findByText("No results.");
    await user.click(screen.getByRole("button", { name: "Filters" }));
    const member = screen.getByRole("group", { name: "Member" });
    await user.click(within(member).getByRole("button", { name: "Member Add" }));
    expect(await screen.findByText("Max: 25")).toBeDefined();
    expect(
      (screen.getByRole("combobox", { name: "Find member" }) as HTMLInputElement).disabled,
    ).toBe(true);
  });

  it("commits a date once it has settled, and Enter on an unchanged search adds no entry", async () => {
    const { api, calls } = listApi({});
    api.get = <T,>(path: string) => {
      calls.push(path);
      return Promise.resolve(cases([]) as T);
    };
    const { user, router } = render(api, "/m/mod/cases?q=spam");
    await screen.findByText("No results.");
    const before = router.state.historyAction;
    await user.type(screen.getByRole("searchbox", { name: "Search" }), "{Enter}");
    expect(router.state.historyAction).toBe(before);
    expect(router.state.location.search).toBe("?q=spam");
    await user.click(screen.getByRole("button", { name: "Filters" }));
    const from = screen.getByLabelText("From");
    await user.type(from, "2026-12-01");
    expect(router.state.location.search).toBe("?q=spam");
    await waitFor(() => expect(router.state.location.search).toBe("?from=2026-12-01&q=spam"));
    expect(router.state.historyAction).toBe("REPLACE");
    await waitFor(() => expect(calls.filter((c) => c.includes("from="))).toHaveLength(1));
  });
});

describe("case page", () => {
  it("leads to the honeypot hit that opened the case, for who may see hits", async () => {
    const from = { honeypot_message_id: "1300000000000000001" };
    for (const [caps, extra, shown] of [
      [["dashboard.use", "antispam.hits"], from, true],
      [["dashboard.use", "antispam.hits"], {}, false],
      [["dashboard.use"], from, false],
    ] as const) {
      const { api } = listApi({ [`${base}/42`]: fullCase({ extra }) });
      api.me = () =>
        Promise.resolve(
          me({
            caps: [...caps],
            sections: [{ name: "mod", title: "Moderation", cap: "dashboard.use" }],
          }),
        );
      const view = render(api, "/m/mod/cases/42");
      await screen.findByRole("heading", { name: /42/ });
      expect(
        screen.queryByRole("link", { name: "Honeypot hit" })?.getAttribute("href") ?? null,
      ).toBe(shown ? "/m/antispam/hits?case=42" : null);
      view.unmount();
    }
  });

  it("shows the case read-only: people, reason, times, source, DM, jump and the member's cases", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse("2026-12-13T21:15:00Z") });
    const { api } = listApi({
      [`${base}/42`]: fullCase({
        reasonEditedBy: bo,
        reasonEditedAt: "2026-12-12T21:15:00Z",
      }),
    });
    render(api, "/m/mod/cases/42");
    await screen.findByRole("heading", { level: 1, name: "Case 42" });
    const terms = screen.getAllByRole("term").map((e) => e.textContent);
    expect(terms).toEqual([
      "Member",
      "Moderator",
      "Reason",
      "Opened",
      "Expired",
      "Source",
      "DM",
      "Edited",
    ]);
    const values = screen.getAllByRole("definition").map((e) => e.textContent);
    expect(values).toEqual([
      "ana",
      "Rowan",
      "Spam links\nin #general",
      "2 days ago",
      "yesterday",
      "Command",
      "Failed",
      "boyesterday",
    ]);
    expect(screen.getByText("Timeout")).toBeDefined();
    const jump = screen.getByRole("link", { name: "Jump (opens in a new tab)" });
    expect(jump.getAttribute("href")).toBe("https://discord.com/channels/1/2/3");
    expect(jump.getAttribute("target")).toBe("_blank");
    expect(screen.getByRole("link", { name: "Cases of ana" }).getAttribute("href")).toBe(
      `/m/mod/cases?member=${ana}`,
    );
    expect(screen.getByRole("link", { name: "ana" }).getAttribute("href")).toBe(`/members/${ana}`);
    expect(screen.getByRole("link", { name: "Rowan" }).getAttribute("href")).toBe(
      `/members/${mod}`,
    );
  });

  it("names a channel in the reason", async () => {
    const { api } = listApi({
      [`${base}/42`]: fullCase({ reason: "Read <#201>.\nTwice." }),
      [channelsPath]: { channels: [{ id: "201", name: "rules", type: 0 }] },
    });
    render(api, "/m/mod/cases/42");
    const reason = await screen.findByText(/^Read #rules\./);
    expect(reason.textContent).toBe("Read #rules.\nTwice.");
  });

  it("shows a native case: its source, and Unknown for nobody", async () => {
    const { api } = listApi({
      [`${base}/42`]: fullCase({ source: "audit", moderatorId: null, auditEntryId: "9" }),
    });
    render(api, "/m/mod/cases/42");
    await screen.findByRole("heading", { level: 1, name: "Case 42" });
    const values = screen.getAllByRole("definition").map((e) => e.textContent);
    expect(values[1]).toBe("Unknown");
    expect(values).toContain("Discord");
  });

  it("leaves out what a case doesn't have", async () => {
    const { api } = listApi({
      [`${base}/7`]: fullCase({
        number: 7,
        action: "warn",
        reason: "",
        expiresAt: null,
        ended: null,
        dm: "",
        jumpUrl: "",
        targetId: "5",
      }),
    });
    render(api, "/m/mod/cases/7");
    await screen.findByRole("heading", { level: 1, name: "Case 7" });
    expect(screen.queryByRole("link", { name: /^Jump/ })).toBeNull();
    const terms = screen.getAllByRole("term").map((e) => e.textContent);
    expect(terms).toEqual(["Member", "Moderator", "Reason", "Opened", "Source", "DM"]);
    const values = screen.getAllByRole("definition").map((e) => e.textContent);
    expect(values[0]).toBe("5");
    expect(values[2]).toBe("No reason");
    expect(values[5]).toBe("–");
  });

  it("goes back to the filtered list it was opened from", async () => {
    const { api } = listApi({
      [`${base}?action=ban`]: cases([row()]),
      [`${base}/42`]: fullCase(),
    });
    const { user, router } = render(api, "/m/mod/cases?action=ban");
    await user.click(await screen.findByRole("link", { name: "Case 42" }));
    await screen.findByRole("heading", { level: 1, name: "Case 42" });
    await user.click(backLink());
    await screen.findByRole("table");
    expect(router.state.location.search).toBe("?action=ban");
  });

  it("says Not found for a missing case and a number that isn't one", async () => {
    const { api, calls } = listApi({
      [`${base}/9`]: apiError(404, "not_found", "Case not found."),
    });
    const { router } = render(api, "/m/mod/cases/9");
    await screen.findByRole("heading", { level: 1, name: "Not found" });
    await router.navigate("/m/mod/cases/abc");
    await screen.findByRole("heading", { level: 1, name: "Not found" });
    expect(calls).toEqual([`${base}/9`]);
  });

  it("shows another failure with Retry", async () => {
    const { api } = listApi({ [`${base}/9`]: apiError(500, "internal", "Internal error.") });
    render(api, "/m/mod/cases/9");
    expect(await screen.findByText("Internal error.")).toBeDefined();
    expect(screen.getByRole("button", { name: "Retry" })).toBeDefined();
  });
});
