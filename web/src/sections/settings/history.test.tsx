import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type {
  Group,
  History,
  HistoryEntry,
  Patch,
  Revision,
  SettingValue,
} from "@/api/gen/settingsapi";
import { ApiError } from "@/app/api";
import { dayStart } from "@/app/list";
import { apiError, fakeApi, me, refetched, renderApp } from "@/test/app";
import { channels, field, group, item, modulesGroupFixture, roles } from "@/test/settings";
import { channelsPath, groupPath, groupsPath, historyPath, revisionPath, rolesPath } from "./model";
import { section } from "./routes";

const ana = "1188000000000000472";
const people = { [ana]: { id: ana, name: "ana", avatar: "", left: false } };

const value = (text: string[], isDefault = false): SettingValue => ({ text, default: isDefault });

function entry(over: Partial<HistoryEntry> = {}): HistoryEntry {
  return {
    group: "antispam",
    title: "Anti-spam",
    revision: 5,
    at: "2026-12-11T21:15:00.5Z",
    by: ana,
    via: "dashboard",
    changes: [],
    unreadable: false,
    ...over,
  };
}

/** Anti-spam at revision 9: a number, a choice, a protected channel, records and a switch. */
function antispam(over: Partial<Group> = {}): Group {
  return group({
    name: "antispam",
    title: "Anti-spam",
    version: 9,
    sections: [
      {
        title: "Main",
        scopes: [],
        fields: [
          field({ key: "count", kind: "int", label: "Count", value: 3, default: 3 }),
          field({
            key: "mode",
            kind: "enum",
            label: "Mode",
            value: "a",
            default: "a",
            choices: [{ value: "a", label: "Alpha" }],
          }),
          field({ key: "wait", kind: "duration", label: "Wait", value: "5m", default: "1m" }),
          field({
            key: "log",
            kind: "channel",
            label: "Log",
            value: null,
            protected: true,
            readOnly: true,
          }),
          field({
            key: "steps",
            kind: "records",
            label: "Steps",
            value: [],
            default: [],
            items: [item({ key: "span", kind: "duration", label: "Span" })],
            maxItems: 3,
          }),
        ],
      },
    ],
    ...over,
  });
}

/** Anti-spam at `version` with these values in use. */
function antispamAt(version: number, values: Record<string, unknown>): Group {
  const g = antispam({ version });
  const sections = g.sections.map((s) => ({
    ...s,
    fields: s.fields.map((f) => ({
      ...f,
      value: Object.hasOwn(values, f.key) ? values[f.key] : f.value,
    })),
  }));
  return { ...g, sections };
}

interface Server {
  groups: Group[];
  history: Record<string, History>;
  revisions: Record<string, Revision>;
  save: (p: Patch) => Promise<Group>;
}

function open(path: string, over: Partial<Server> = {}, caps = ["settings.antispam"]) {
  const server: Server = {
    groups: [antispam()],
    history: {},
    revisions: {},
    save: () => Promise.reject(new Error("unexpected send")),
    ...over,
  };
  const calls: string[] = [];
  const sent: Patch[] = [];
  const signedIn = me({
    sections: [{ name: "settings", title: "Settings", cap: "settings.view" }],
  });
  const api = fakeApi({
    me: () => Promise.resolve({ ...signedIn, caps: [...signedIn.caps, "settings.view", ...caps] }),
    get: <T,>(p: string) => {
      calls.push(p);
      const v =
        server.history[p] ??
        server.revisions[p] ??
        {
          [groupsPath]: { groups: server.groups },
          [channelsPath]: { channels },
          [rolesPath]: { roles },
        }[p];
      return v === undefined
        ? Promise.reject(apiError(404, "not_found"))
        : Promise.resolve(structuredClone(v) as T);
    },
    send: <T,>(_method: string, p: string, body?: unknown) => {
      expect(p).toBe(groupPath("antispam"));
      sent.push(body as Patch);
      return server.save(body as Patch) as Promise<T>;
    },
  });
  return { ...renderApp(api, { path, sections: [section] }), calls, sent, server };
}

const page = (...items: HistoryEntry[]): History => ({ items, next: "", people });

describe("settings history", () => {
  it("lists revisions: group, who, from where, what changed", async () => {
    open("/audit/settings", {
      history: {
        [historyPath]: page(
          entry({
            changes: [
              {
                key: "wait",
                label: "Wait",
                entries: false,
                before: value(["1m"], true),
                after: value(["5m"]),
              },
              {
                key: "log",
                label: "Log",
                entries: false,
                before: value(["#news"]),
                after: value([]),
              },
              {
                key: "steps",
                label: "Steps",
                entries: true,
                before: value(["Span: 1m"]),
                after: value(["Span: 2m"]),
              },
            ],
          }),
          entry({ group: "gone", title: "gone", revision: 2, by: "", via: "cli" }),
          entry({ revision: 1, by: "", via: "seed" }),
        ),
      },
    });
    await screen.findByText("First start");
    const rows = within(screen.getByRole("main"))
      .getAllByRole("listitem")
      .map((r) => r.textContent ?? "");
    expect(rows).toHaveLength(3);
    expect(rows[0]).toContain("Anti-spamRevision 5");
    expect(rows[0]).toContain("ana");
    expect(rows[0]).toContain("Wait1m Default5m");
    expect(rows[0]).toContain("Log#newsNot set");
    expect(rows[0]).toContain("Steps−Span: 1m+Span: 2m");
    expect(rows[1]).toContain("Command line");
    expect(rows[1]).toContain("No changes");
    expect(rows[2]).toContain("First start");
    // The page's own tab, beside the audit trail's.
    expect(screen.getByRole("link", { name: "Settings", current: "page" })).toBeDefined();
  });

  it("filters by group, member and days, from the address and the form", async () => {
    const asked = `${historyPath}?${new URLSearchParams({
      group: "antispam",
      user: ana,
      from: dayStart("2026-12-01"),
      to: dayStart("2026-12-02", 1),
    })}`;
    const { user, router, calls } = open(
      `/audit/settings?group=antispam&member=${ana}&from=2026-12-01&to=2026-12-02`,
      { history: { [asked]: page(entry()), [historyPath]: page() } },
    );
    await screen.findByRole("button", { name: "Remove Page: Anti-spam" });
    expect(await screen.findByRole("button", { name: "Remove Member: ana" })).toBeDefined();
    expect(calls).toContain(asked);
    await user.click(screen.getByRole("button", { name: "Clear" }));
    await screen.findByText("No results.");
    await user.click(screen.getByRole("button", { name: "Filters" }));
    await user.selectOptions(screen.getByLabelText("Page"), "antispam");
    await waitFor(() => expect(router.state.location.search).toBe("?group=antispam"));
  });

  it("collapses a long change", async () => {
    const { user } = open("/audit/settings", {
      history: {
        [historyPath]: page(
          entry({
            changes: [
              {
                key: "text",
                label: "Text",
                entries: false,
                before: value([]),
                after: value(["x".repeat(600)]),
              },
            ],
          }),
        ),
      },
    });
    await user.click(await screen.findByRole("button", { name: "More" }));
    expect(screen.getByRole("button", { name: "Less" }).getAttribute("aria-expanded")).toBe("true");
  });

  it("offers Restore to who may save the group, but for its current revision and gone groups", async () => {
    const history = {
      [historyPath]: page(
        entry({ revision: 9 }),
        entry(),
        entry({ group: "gone", title: "gone", revision: 2 }),
        entry({ group: "modules", title: "Features", revision: 1 }),
      ),
    };
    const groups = [antispam(), modulesGroupFixture()];
    const first = open("/audit/settings", { history, groups }, [
      "settings.antispam",
      "settings.modules",
      "settings.gone",
    ]);
    const link = await screen.findByRole("link", { name: /^Restore/ });
    expect(link.getAttribute("aria-label")).toBe("Restore Anti-spam, revision 5");
    expect(link.getAttribute("href")).toBe("/m/settings/antispam?restore=5");
    first.unmount();

    open("/audit/settings", { history, groups }, ["settings.modules"]);
    await screen.findByText("Revision 5");
    expect(screen.queryByRole("link", { name: /^Restore/ })).toBeNull();
  });

  it("reads the groups again when a revision is newer than theirs", async () => {
    const { server, queryClient } = open("/audit/settings", {
      history: { [historyPath]: page(entry({ revision: 9 }), entry({ revision: 8 })) },
    });
    await screen.findByRole("link", { name: "Restore Anti-spam, revision 8" });
    server.history[historyPath] = page(
      entry({ revision: 10 }),
      entry({ revision: 9 }),
      entry({ revision: 8 }),
    );
    server.groups = [antispam({ version: 10 })];
    // Only the list is polled.
    await queryClient.refetchQueries({ queryKey: ["settings", "history"] });
    await screen.findByRole("link", { name: "Restore Anti-spam, revision 9" });
    expect(screen.queryByRole("link", { name: "Restore Anti-spam, revision 10" })).toBeNull();
  });

  it("shows a revision that can't be read, without Restore", async () => {
    open("/audit/settings", { history: { [historyPath]: page(entry({ unreadable: true })) } });
    expect(await screen.findByText("Unreadable")).toBeDefined();
    expect(screen.queryByText("No changes")).toBeNull();
    expect(screen.queryByRole("link", { name: /^Restore/ })).toBeNull();
  });

  it("is the audit page's tab for a viewer without the audit trail", async () => {
    const { calls, router } = (() => {
      const signedIn = me({
        caps: ["dashboard.use", "settings.view"],
        sections: [{ name: "settings", title: "Settings", cap: "settings.view" }],
      });
      const asked: string[] = [];
      const api = fakeApi({
        me: () => Promise.resolve(signedIn),
        get: <T,>(p: string) => {
          asked.push(p);
          return Promise.resolve((p === groupsPath ? { groups: [] } : page(entry())) as T);
        },
      });
      return { ...renderApp(api, { path: "/audit", sections: [section] }), calls: asked };
    })();
    await screen.findByText("Revision 5");
    expect(router.state.location.pathname).toBe("/audit/settings");
    expect(screen.queryByRole("link", { name: "Dashboard" })).toBeNull();
    expect(calls).not.toContain("/api/audit");
  });
});

describe("a group's page", () => {
  it("links to its history", async () => {
    open("/m/settings/antispam");
    const link = await screen.findByRole("link", { name: "History of Anti-spam" });
    expect(link.getAttribute("href")).toBe("/audit/settings?group=antispam");
  });
});

/** Revision 5: another count, a choice that is gone, no wait (its default), and what stays. */
const old: Revision = {
  revision: 5,
  values: { count: 7, mode: "z", log: "12", steps: [] },
  lost: ["honeypot", "old_key"],
};
const revisions = { [revisionPath("antispam", 5)]: old };

describe("restoring a revision", () => {
  it("fills in the form without saving, and names what it can't bring back", async () => {
    const { sent, router } = open("/m/settings/antispam?restore=5", { revisions });
    expect(await screen.findByText("Revision 5: filled in, not saved")).toBeDefined();
    expect(screen.getByText("Not restored: Log, honeypot, old_key")).toBeDefined();
    expect((screen.getByLabelText("Count") as HTMLInputElement).value).toBe("7");
    expect(screen.getByText("Unsaved (was 3)")).toBeDefined();
    expect((screen.getByLabelText("Mode") as HTMLSelectElement).value).toBe("z");
    expect(screen.getByText("Unsaved: reset to default")).toBeDefined();
    expect(screen.getAllByText("Unsaved changes: 3")).toBeDefined();
    expect(sent).toEqual([]);
    // Reloading the page doesn't fill it in again.
    expect(router.state.location.search).toBe("");
  });

  it("saves against the revision in use, and shows what no longer validates", async () => {
    let refuse = true;
    const { user, sent } = open("/m/settings/antispam?restore=5", {
      revisions,
      save: () =>
        refuse
          ? Promise.reject(
              new ApiError(422, {
                code: "validation",
                message: "Invalid settings.",
                fields: [
                  { field: "mode", code: "core.not_choice", message: "Mode must be Alpha." },
                ],
              }),
            )
          : Promise.resolve(antispam({ version: 10 })),
    });
    await user.click(await screen.findByRole("button", { name: "Save" }));
    expect(await screen.findByText("Mode must be Alpha.")).toBeDefined();
    expect(sent).toEqual([{ baseVersion: 9, values: { count: 7, mode: "z" }, reset: ["wait"] }]);
    refuse = false;
    await user.selectOptions(screen.getByLabelText("Mode"), "a");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await screen.findAllByText("Saved: revision 10");
    expect(sent[1]).toEqual({ baseVersion: 9, values: { count: 7 }, reset: ["wait"] });
    expect(screen.queryByText("Revision 5: filled in, not saved")).toBeNull();
  });

  it("conflicts when the group is saved elsewhere meanwhile", async () => {
    const { server, queryClient, user, sent } = open("/m/settings/antispam?restore=5", {
      revisions,
      save: () => Promise.resolve(antispam({ version: 11 })),
    });
    await screen.findByText("Revision 5: filled in, not saved");
    server.groups = [antispamAt(10, { count: 4 })];
    await refetched(queryClient);
    expect(await screen.findAllByText("Conflict: revision 10 saved elsewhere")).toHaveLength(2);
    expect((screen.getByRole("button", { name: "Save" }) as HTMLButtonElement).disabled).toBe(true);
    await user.click(screen.getByRole("button", { name: "Reload" }));
    expect(screen.getByText("Changed elsewhere: 4")).toBeDefined();
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]).toMatchObject({ baseVersion: 10, values: { count: 7 } });
  });

  // Revision 5 as the form's other settings are now: only what a test changes differs.
  const like = (values: Revision["values"], lost: string[] = []) => ({
    [revisionPath("antispam", 5)]: {
      revision: 5,
      values: { count: 3, mode: "a", wait: "5m", log: null, steps: [], ...values },
      lost,
    },
  });

  it("takes in, on Reload, a setting changed elsewhere meanwhile", async () => {
    const { server, queryClient, user, sent } = open("/m/settings/antispam?restore=5", {
      revisions: like({ count: 7 }),
      save: () => Promise.resolve(antispam({ version: 11 })),
    });
    await screen.findByText("Revision 5: filled in, not saved");
    expect(screen.queryByText(/^Not restored/)).toBeNull();
    server.groups = [antispamAt(10, { wait: "9m", log: "12" })];
    await refetched(queryClient);
    await user.click(await screen.findByRole("button", { name: "Reload" }));
    expect((screen.getByLabelText("Wait") as HTMLInputElement).value).toBe("5m");
    expect(screen.getByText("Changed elsewhere: 9m")).toBeDefined();
    expect(screen.getByText("Not restored: Log")).toBeDefined();
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]).toEqual({ baseVersion: 10, values: { count: 7, wait: "5m" }, reset: [] });
  });

  it("leaves out, on every Reload, what was taken back by hand", async () => {
    const { server, queryClient, user, sent } = open("/m/settings/antispam?restore=5", {
      revisions: like({ count: 7, wait: "2m" }),
      save: () => Promise.resolve(antispam({ version: 12 })),
    });
    const count = (await screen.findByLabelText("Count")) as HTMLInputElement;
    await user.clear(count);
    await user.type(count, "3");
    // Revision 10 has the count of revision 5, 11 another: it stays out all the same.
    for (const [version, n] of [
      [10, 7],
      [11, 4],
    ] as const) {
      server.groups = [antispamAt(version, { count: n })];
      await refetched(queryClient);
      await user.click(await screen.findByRole("button", { name: "Reload" }));
      expect((screen.getByLabelText("Count") as HTMLInputElement).value).toBe(String(n));
    }
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]).toEqual({ baseVersion: 11, values: { wait: "2m" }, reset: [] });
  });

  it("says so when a Reload leaves nothing to save", async () => {
    const { server, queryClient, user } = open("/m/settings/antispam?restore=5", {
      revisions: like({ count: 7 }),
    });
    await screen.findByText("Revision 5: filled in, not saved");
    server.groups = [antispamAt(10, { count: 7 })];
    await refetched(queryClient);
    await user.click(await screen.findByRole("button", { name: "Reload" }));
    expect(await screen.findByText("Revision 5: no changes")).toBeDefined();
    expect(screen.queryByText("Revision 5: filled in, not saved")).toBeNull();
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
  });

  it("fills in once the group turns out to be behind, when it held the revision", async () => {
    const { server, queryClient } = open("/m/settings/antispam?restore=5", { revisions: like({}) });
    await screen.findByText("Revision 5: no changes");
    server.groups = [antispamAt(10, { wait: "9m" })];
    await refetched(queryClient);
    expect(await screen.findByText("Revision 5: filled in, not saved")).toBeDefined();
    expect((screen.getByLabelText("Wait") as HTMLInputElement).value).toBe("5m");
    expect(screen.getByText("Changed elsewhere: 9m")).toBeDefined();
  });

  it("says so when the revision holds what is in use", async () => {
    open("/m/settings/antispam?restore=5", {
      revisions: {
        [revisionPath("antispam", 5)]: {
          revision: 5,
          values: { count: 3, mode: "a", wait: "5m", log: null, steps: [] },
          lost: [],
        },
      },
    });
    expect(await screen.findByText("Revision 5: no changes")).toBeDefined();
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
  });

  it("does nothing for a viewer who can't save the group", async () => {
    const { calls } = open("/m/settings/antispam?restore=5", { revisions }, []);
    await screen.findByRole("heading", { level: 1, name: "Anti-spam" });
    expect(calls).not.toContain(revisionPath("antispam", 5));
    expect(screen.queryByText("Revision 5: filled in, not saved")).toBeNull();
  });

  it("shows a revision that isn't there as an error", async () => {
    open("/m/settings/antispam?restore=6", { revisions });
    expect(await screen.findByRole("button", { name: "Retry" })).toBeDefined();
  });
});
