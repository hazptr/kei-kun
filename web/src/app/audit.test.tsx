import { screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { AuditEntry, BindingEntry, Me } from "@/api/gen/dashboard";
import type { Page } from "@/api/gen/webapi";
import { apiError, fakeApi, me, renderApp } from "@/test/app";
import { auditFilters, auditQuery } from "./audit";
import { dayLabel } from "./list";

function entry(over: Partial<AuditEntry> = {}): AuditEntry {
  return {
    id: 1,
    userId: "1188000000000000472",
    method: "PATCH",
    route: "/api/m/mod/cases/{n}/reason",
    section: "mod",
    status: 200,
    summary: "case 1281: reason",
    at: "2026-12-11T21:15:00Z",
    ...over,
  };
}

function page<T>(items: T[], next = ""): Page<T> {
  return { items, next };
}

const sectionsMe = (admin: boolean): Me =>
  me({ sections: [{ name: "mod", title: "Moderation", cap: "dashboard.use" }] }, { admin });

/** A fake API answering GETs from `pages` by path, recording each path asked. */
function listApi(pages: Record<string, unknown>, admin = false) {
  const calls: string[] = [];
  const api = fakeApi({
    me: () => Promise.resolve(sectionsMe(admin)),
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

function rows(): HTMLElement[] {
  return within(screen.getByRole("table")).getAllByRole("row").slice(1);
}

afterEach(() => {
  vi.useRealTimers();
});

describe("audit page", () => {
  it("lists the audit trail: member, change, section, status, when", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse("2026-12-12T21:15:00Z") });
    const { api, calls } = listApi({
      "/api/audit": page([
        entry({ id: 2 }),
        entry({
          id: 1,
          summary: "",
          section: "",
          method: "POST",
          route: "/api/logout",
          status: 403,
        }),
      ]),
    });
    renderApp(api, { path: "/audit" });
    await screen.findByRole("table");
    expect(screen.getByRole("heading", { name: "Audit" })).toBeDefined();
    const [first, second] = rows();
    expect(first?.textContent).toBe("1188000000000000472case 1281: reasonmod200yesterday");
    expect(second?.textContent).toContain("POST /api/logout");
    expect(second?.textContent).toContain("–403");
    expect(calls).toEqual(["/api/audit"]);
    expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
    expect(screen.queryByRole("link", { name: "Binding" })).toBeNull();
  });

  it("reads the filters from the URL into the request and shows them as chips", async () => {
    const f = {
      member: "42",
      section: "mod",
      failed: true,
      from: "2026-12-01",
      to: "2026-12-02",
    };
    const path = auditQuery(f);
    const { api, calls } = listApi({
      [path]: page([entry()]),
      "/api/audit?section=mod&failed=true": page([]),
    });
    const { user, router } = renderApp(api, {
      path: "/audit?member=42&section=mod&failed=true&from=2026-12-01&to=2026-12-02",
    });
    await screen.findByRole("table");
    const q = new URL(path, "http://x").searchParams;
    expect(q.get("user")).toBe("42");
    expect(q.get("section")).toBe("mod");
    expect(q.get("failed")).toBe("true");
    expect(q.get("from")).toBe(new Date(2026, 11, 1).toISOString());
    expect(q.get("to")).toBe(new Date(2026, 11, 3).toISOString());
    expect(calls).toEqual([path]);
    for (const name of ["Member: 42", "Section: mod", "Status: Failed"]) {
      expect(screen.getByRole("button", { name: `Remove ${name}` })).toBeDefined();
    }
    await user.click(screen.getByRole("button", { name: "Remove Member: 42" }));
    await user.click(screen.getByRole("button", { name: /^Remove From/ }));
    await user.click(screen.getByRole("button", { name: /^Remove To/ }));
    await screen.findByText("No results.");
    expect(router.state.location.search).toBe("?section=mod&failed=true");
    expect(calls.at(-1)).toBe("/api/audit?section=mod&failed=true");
  });

  it("drops filter values that aren't valid", () => {
    expect(
      auditFilters(
        new URLSearchParams("member=abc&section=Mod&failed=yes&from=12/01&to=2026-12-02"),
      ),
    ).toEqual({ member: "", section: "", failed: false, from: "", to: "2026-12-02" });
    expect(auditQuery(auditFilters(new URLSearchParams("member=x")))).toBe("/api/audit");
  });

  it("drops days that aren't on the calendar", () => {
    for (const day of ["2026-13-45", "2026-02-30", "2026-00-10", "2026-04-31"]) {
      expect(auditFilters(new URLSearchParams(`from=${day}&to=${day}`))).toMatchObject({
        from: "",
        to: "",
      });
    }
    expect(auditFilters(new URLSearchParams("from=2028-02-29"))).toMatchObject({
      from: "2028-02-29",
    });
  });

  it("shows the year of a day in another year", () => {
    const now = new Date(2026, 11, 12);
    expect(dayLabel("2026-12-01", now)).not.toContain("2026");
    expect(dayLabel("2025-12-01", now)).toContain("2025");
  });

  it("says From is after To and asks nothing for a range without days", async () => {
    const { api, calls } = listApi({});
    renderApp(api, { path: "/audit?from=2026-12-05&to=2026-12-01" });
    expect(await screen.findByText("From is after To.")).toBeDefined();
    expect(calls).toEqual([]);
  });

  it("keeps a section the viewer has no entry for selected in the form", async () => {
    const { api } = listApi({ "/api/audit?section=gone": page([entry({ section: "gone" })]) });
    const { user } = renderApp(api, { path: "/audit?section=gone" });
    await screen.findByRole("table");
    await user.click(screen.getByRole("button", { name: "Filters" }));
    expect((screen.getByLabelText("Section") as HTMLSelectElement).value).toBe("gone");
  });

  it("offers only the sections with pages", async () => {
    const api = fakeApi({
      me: () =>
        Promise.resolve(
          me({
            sections: [
              { name: "mod", title: "Moderation", cap: "dashboard.use" },
              { name: "antispam", title: "Anti-spam", cap: "dashboard.use" },
            ],
          }),
        ),
      get: <T,>() => Promise.resolve(page([entry()]) as T),
    });
    const { user } = renderApp(api, { path: "/audit", sections: [{ name: "mod" }] });
    await screen.findByRole("table");
    await user.click(screen.getByRole("button", { name: "Filters" }));
    const options = within(screen.getByLabelText("Section")).getAllByRole("option");
    expect(options.map((o) => o.textContent)).toEqual(["All", "Moderation"]);
  });

  it("puts a filter changed in the form into the URL, and Clear removes them all", async () => {
    const { api, calls } = listApi({
      "/api/audit": page([entry()]),
      "/api/audit?failed=true": page([entry({ status: 500 })]),
      "/api/audit?section=mod&failed=true": page([entry({ status: 500 })]),
      "/api/audit?user=7&section=mod&failed=true": page([entry({ status: 500 })]),
    });
    const { user, router } = renderApp(api, { path: "/audit", sections: [{ name: "mod" }] });
    await screen.findByRole("table");
    await user.click(screen.getByRole("button", { name: "Filters" }));
    await user.click(screen.getByRole("switch", { name: "Failed" }));
    await waitFor(() => expect(router.state.location.search).toBe("?failed=true"));
    await user.selectOptions(screen.getByLabelText("Section"), "mod");
    await waitFor(() => expect(router.state.location.search).toBe("?section=mod&failed=true"));
    await user.type(screen.getByLabelText("Member"), "7{Enter}");
    await waitFor(() =>
      expect(router.state.location.search).toBe("?member=7&section=mod&failed=true"),
    );
    await screen.findByRole("button", { name: "Remove Member: 7" });
    expect(calls.at(-1)).toBe("/api/audit?user=7&section=mod&failed=true");
    await user.click(screen.getByRole("button", { name: "Clear" }));
    await waitFor(() => expect(router.state.location.search).toBe(""));
    expect(screen.queryByRole("button", { name: /^Remove/ })).toBeNull();
  });

  it("names each row's member, linking to their member page", async () => {
    const people = { "55": { id: "55", name: "ana", avatar: "", left: false } };
    const { api } = listApi({
      "/api/audit": { ...page([entry({ userId: "55" }), entry({ id: 2, userId: "66" })]), people },
      "/api/audit?user=55": { ...page([entry({ userId: "55" })]), people },
    });
    const { router } = renderApp(api, { path: "/audit" });
    await screen.findByRole("table");
    expect(screen.getByRole("link", { name: "ana" }).getAttribute("href")).toBe("/members/55");
    // A member the page doesn't name shows as the ID.
    expect(screen.getByRole("link", { name: "66" }).getAttribute("href")).toBe("/members/66");
    // The member chip names them too.
    await router.navigate("/audit?member=55");
    await screen.findByRole("button", { name: "Remove Member: ana" });
  });

  it("loads the next page with the cursor until there is none", async () => {
    const { api, calls } = listApi({
      "/api/audit": page([entry({ id: 3, summary: "c" }), entry({ id: 2, summary: "b" })], "cur"),
      "/api/audit?before=cur": page([entry({ id: 1, summary: "a" })]),
    });
    const { user } = renderApp(api, { path: "/audit" });
    await screen.findByRole("table");
    await user.click(screen.getByRole("button", { name: "Load more" }));
    await waitFor(() => expect(rows()).toHaveLength(3));
    expect(rows().map((r) => within(r).getAllByRole("cell")[1]?.textContent)).toEqual([
      "c",
      "b",
      "a",
    ]);
    expect(calls).toEqual(["/api/audit", "/api/audit?before=cur"]);
    expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
  });

  it("says No results. for an empty list", async () => {
    const { api } = listApi({ "/api/audit": page([]) });
    renderApp(api, { path: "/audit" });
    expect(await screen.findByText("No results.")).toBeDefined();
  });

  it("shows the server's too-broad line", async () => {
    const { api } = listApi({
      "/api/audit": apiError(422, "too_broad", "Too broad. Narrow the search."),
    });
    renderApp(api, { path: "/audit" });
    expect(await screen.findByText("Too broad. Narrow the search.")).toBeDefined();
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("shows a rate limit with its wait", async () => {
    const limited = Object.assign(apiError(429, "rate_limited", "Rate limited."), {
      retryAfter: 30,
    });
    const { api } = listApi({ "/api/audit": limited });
    renderApp(api, { path: "/audit" });
    expect(await screen.findByText("Too many requests.")).toBeDefined();
    expect(screen.getByText("Wait: 30 s")).toBeDefined();
  });

  it("offers Retry on a rate limit once its wait has passed", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const limited = Object.assign(apiError(429, "rate_limited", "Rate limited."), {
      retryAfter: 3,
    });
    const pages: Record<string, unknown> = { "/api/audit": limited };
    const { api, calls } = listApi(pages);
    renderApp(api, { path: "/audit" });
    const retry = await screen.findByRole("button", { name: "Retry" });
    expect((retry as HTMLButtonElement).disabled).toBe(true);
    pages["/api/audit"] = page([entry()]);
    vi.advanceTimersByTime(3000);
    await waitFor(() => expect((retry as HTMLButtonElement).disabled).toBe(false));
    expect(screen.queryByText(/^Wait:/)).toBeNull();
    retry.click();
    await screen.findByRole("table");
    expect(calls).toEqual(["/api/audit", "/api/audit"]);
  });

  it("keeps the rows under the failure of a refetch", async () => {
    const pages: Record<string, unknown> = { "/api/audit": page([entry()]) };
    const { api } = listApi(pages);
    const { queryClient } = renderApp(api, { path: "/audit" });
    const table = await screen.findByRole("table");
    pages["/api/audit"] = apiError(500, "internal", "Internal error.");
    await queryClient.refetchQueries({ queryKey: ["audit"] });
    const failure = await screen.findByText("Internal error.");
    expect(rows()).toHaveLength(1);
    expect(failure.compareDocumentPosition(table) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0);
    expect(screen.getByRole("button", { name: "Retry" })).toBeDefined();
  });

  it("shows any other failure with Retry", async () => {
    const { api } = listApi({ "/api/audit": apiError(500, "internal", "Internal error.") });
    renderApp(api, { path: "/audit" });
    expect(await screen.findByText("Internal error.")).toBeDefined();
    expect(screen.getByRole("button", { name: "Retry" })).toBeDefined();
  });

  it("lists cards on a phone", async () => {
    window.innerWidth = 390;
    const { api } = listApi({ "/api/audit": page([entry(), entry({ id: 2, status: 403 })]) });
    renderApp(api, { path: "/audit" });
    const items = await screen.findAllByRole("listitem");
    expect(screen.queryByRole("table")).toBeNull();
    expect(items.filter((li) => li.textContent?.includes("case 1281: reason"))).toHaveLength(2);
  });
});

describe("binding tab", () => {
  const log: BindingEntry[] = [
    { id: 3, at: "2026-12-10T10:00:00Z", action: "adopted", guildId: "100" },
    { id: 2, at: "2026-12-09T10:00:00Z", action: "unbound", guildId: "100" },
    { id: 1, at: "2026-12-08T10:00:00Z", action: "bound", guildId: "100" },
  ];

  it("shows the binding log to an Admin", async () => {
    const { api, calls } = listApi({ "/api/audit": page([]), "/api/binding": page(log) }, true);
    const { user } = renderApp(api, { path: "/audit" });
    await screen.findByText("No results.");
    await user.click(screen.getByRole("link", { name: "Binding" }));
    await screen.findByRole("table");
    expect(
      rows().map((r) =>
        within(r)
          .getAllByRole("cell")
          .slice(0, 2)
          .map((c) => c.textContent),
      ),
    ).toEqual([
      ["Adopted", "100"],
      ["Unbound", "100"],
      ["Bound", "100"],
    ]);
    expect(calls).toContain("/api/binding");
  });

  it("is absent for staff, and its path goes back to the dashboard tab", async () => {
    const { api, calls } = listApi({ "/api/audit": page([]) });
    const { router } = renderApp(api, { path: "/audit/binding" });
    await screen.findByText("No results.");
    expect(router.state.location.pathname).toBe("/audit");
    expect(screen.queryByRole("link", { name: "Binding" })).toBeNull();
    expect(screen.getByRole("navigation", { name: "Audit logs" }).className).toContain(
      "grid-cols-1",
    );
    expect(calls).not.toContain("/api/binding");
  });
});
