import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Access, Grant, Patch } from "@/api/gen/accessapi";
import { ApiError } from "@/app/api";
import { deferred, fakeApi, me, refetched, renderApp, settled } from "@/test/app";
import { accessDoc, accessGet } from "./access-fixtures";

function renderAccess(doc: Access, over: Parameters<typeof fakeApi>[0] = {}, path = "/access") {
  return renderApp(fakeApi({ get: accessGet(() => doc), ...over }), { path });
}

/** The row holding a capability's or scope's label. */
function row(label: string): HTMLElement {
  const el = screen.getAllByText(label, { selector: "span" })[0];
  const r = el?.closest<HTMLElement>("div.grid");
  if (r === null || r === undefined) {
    throw new Error(`no row ${label}`);
  }
  return r;
}

describe("access nav", () => {
  it("lists Access for dashboard.use and hides it without", async () => {
    renderApp(fakeApi({ get: accessGet(() => accessDoc()) }));
    const nav = await screen.findByRole("navigation", { name: "Navigation" });
    expect(within(nav).getByRole("link", { name: "Access" }).getAttribute("href")).toBe("/access");
  });

  it("hides the entry and the page from a viewer without dashboard.use", async () => {
    renderApp(fakeApi({ me: () => Promise.resolve(me({ caps: ["dashboard.health"] })) }), {
      path: "/access",
    });
    expect(await screen.findByText("Section unavailable")).toBeDefined();
    const nav = screen.getByRole("navigation", { name: "Navigation" });
    expect(within(nav).queryByRole("link", { name: "Access" })).toBeNull();
  });
});

describe("access page", () => {
  it("shows the catalog with its marks, the Required permission and the Discord note", async () => {
    renderAccess(accessDoc());
    await screen.findByRole("heading", { name: "Moderation" });
    const ban = row("Ban");
    expect(within(ban).getByText("Dangerous")).toBeDefined();
    expect(within(ban).getByText("Also needs Ban Members")).toBeDefined();
    expect(within(ban).getByText("Picker: Ban Members")).toBeDefined();
    expect(within(row("Read")).getByText("Sensitive")).toBeDefined();
    expect(within(row("Read")).getByText("Changed")).toBeDefined();
    expect(within(row("Manage access")).getByText("Owner and Administrators only")).toBeDefined();
    expect(within(row("Manage access")).queryByRole("button", { name: "Add group" })).toBeNull();
  });

  it("is read-only without access.manage, the scope still editable by its editor", async () => {
    const doc = accessDoc({ manage: false });
    renderAccess(doc);
    await screen.findByText("Read-only: needs Manage access");
    expect(within(row("Ban")).queryByRole("button", { name: "Add group" })).toBeNull();
    expect(within(row("Ban")).getByRole("switch")).toHaveProperty("disabled", true);
    expect(screen.queryByRole("button", { name: /^Delete/ })).toBeNull();
    expect(within(row("Exempt")).getByRole("button", { name: "Add group" })).toBeDefined();
  });

  it("shows a scope read-only to a viewer who isn't its editor", async () => {
    const doc = accessDoc({ manage: false });
    const scope = doc.declarers[0]?.scopes[0];
    if (scope !== undefined) {
      doc.declarers[0] = {
        ...(doc.declarers[0] ?? { name: "", title: "", caps: [] }),
        scopes: [{ ...scope, editable: false }],
      };
    }
    renderAccess(doc);
    await screen.findByText("Exempt");
    expect(within(row("Exempt")).queryByRole("button", { name: "Add group" })).toBeNull();
    expect(within(row("Exempt")).getByText("Editable with Edit test")).toBeDefined();
  });

  it("asks to confirm widening a dangerous grant, then saves the record against the revision", async () => {
    const send = vi.fn((_m: string, _p: string, body?: unknown) => {
      void body;
      return Promise.resolve(accessDoc({ revision: 4 }) as never);
    });
    const { user } = renderAccess(accessDoc(), { send });
    await screen.findByText("Ban", { selector: "span" });
    await user.click(within(row("Ban")).getByRole("button", { name: "Add group" }));
    await user.click(await screen.findByRole("option", { name: "Helpers" }));
    await user.click(within(row("Ban")).getByRole("button", { name: "Save" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText("Grant Ban?")).toBeDefined();
    expect(send).not.toHaveBeenCalled();
    await user.click(within(dialog).getByRole("button", { name: "Grant" }));
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1));
    const body = send.mock.calls[0]?.[2] as Patch;
    expect(body).toEqual({
      baseRevision: 3,
      grants: [{ capability: "mod.ban", groups: ["moderators", "helpers"], roles: [], hand: true }],
    });
  });

  it("offers @everyone only where the capability allows it", async () => {
    const { user } = renderAccess(accessDoc());
    await screen.findByText("Status", { selector: "span" });
    const adds = within(row("Status")).getAllByRole("button", { name: "Add role" });
    await user.click(adds[0] as HTMLElement);
    expect(await screen.findByRole("option", { name: "@everyone" })).toBeDefined();
    await user.keyboard("{Escape}");
    await user.click(
      within(row("Read")).getAllByRole("button", { name: "Add role" })[0] as HTMLElement,
    );
    await screen.findByRole("option", { name: "Helpers" });
    expect(screen.queryByRole("option", { name: "@everyone" })).toBeNull();
  });

  it("shows a refused @everyone grant's message at its record", async () => {
    const refused = new ApiError(422, {
      code: "access_refused",
      message: "Refused",
      fields: [
        {
          field: "grants.mod.read",
          code: "accessapi.refused_everyone",
          message: "Read: reaches @everyone through All.",
        },
      ],
    });
    const { user } = renderAccess(accessDoc(), { send: () => Promise.reject(refused) });
    await screen.findByText("Read", { selector: "span" });
    await user.click(
      within(row("Read")).getAllByRole("button", { name: "Add role" })[0] as HTMLElement,
    );
    await user.click(await screen.findByRole("option", { name: "Mods" }));
    await user.click(within(row("Read")).getByRole("button", { name: "Save" }));
    expect(
      await within(row("Read")).findByText("Read: reaches @everyone through All."),
    ).toBeDefined();
    expect(within(row("Ban")).queryByRole("alert")).toBeNull();
  });

  it("removes a skipped record and resets an override", async () => {
    const send = vi.fn(() => Promise.resolve(accessDoc() as never));
    const { user } = renderAccess(
      accessDoc({
        skipped: [{ kind: "grant", id: "gone.cap", stale: true, reason: "Nothing declares it" }],
      }),
      { send },
    );
    await user.click(await screen.findByRole("button", { name: "Remove grant gone.cap" }));
    await user.click(screen.getByRole("button", { name: "Reset Read" }));
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2));
    expect(send.mock.calls.map((c) => (c as unknown[])[2])).toEqual([
      { baseRevision: 3, resetGrants: ["gone.cap"] },
      { baseRevision: 3, resetGrants: ["mod.read"] },
    ]);
  });

  /** The document after another admin's save (revision 4): a capability's grant, or other fields. */
  const later = (over: Partial<Access>, capability = "", grant: Partial<Grant> = {}): Access => {
    const doc = accessDoc({ revision: 4, ...over });
    return {
      ...doc,
      declarers: doc.declarers.map((d) => ({
        ...d,
        caps: d.caps.map((c) =>
          c.id === capability ? { ...c, grant: { ...c.grant, ...grant } } : c,
        ),
      })),
    };
  };
  const addHelpers = async (user: ReturnType<typeof renderAccess>["user"], label: string) => {
    await screen.findByText(label, { selector: "span" });
    await user.click(within(row(label)).getByRole("button", { name: "Add group" }));
    await user.click(await screen.findByRole("option", { name: "Helpers" }));
  };

  it("refuses to save a grant another admin changed, and keeps the edit", async () => {
    let doc = accessDoc();
    const send = vi.fn(() => Promise.reject(new Error("unexpected send")));
    const { user, queryClient } = renderAccess(doc, { get: accessGet(() => doc), send });
    await addHelpers(user, "Status");
    doc = later({}, "status.view", { roles: ["22"] });
    await refetched(queryClient, ["access"]);
    const alert = await within(row("Status")).findByRole("alert");
    expect(within(alert).getByText("Changed elsewhere")).toBeDefined();
    expect(within(alert).getByText("Revision 4")).toBeDefined();
    expect(within(row("Status")).getByText("Helpers")).toBeDefined();
    expect(within(row("Status")).queryByText("Mods")).toBeNull();
    expect(within(row("Status")).getByRole("button", { name: "Save" })).toHaveProperty(
      "disabled",
      true,
    );
    expect(within(row("Ban")).queryByRole("alert")).toBeNull();
    await user.click(within(alert).getByRole("button", { name: "Discard and reload" }));
    expect(within(row("Status")).getByText("Mods")).toBeDefined();
    expect(within(row("Status")).queryByText("Helpers")).toBeNull();
    expect(send).not.toHaveBeenCalled();
  });

  it("saves against the new revision when another record changed", async () => {
    let doc = accessDoc();
    const send = vi.fn((_m: string, _p: string, body?: unknown) => {
      void body;
      return Promise.resolve(accessDoc({ revision: 5 }) as never);
    });
    const { user, queryClient } = renderAccess(doc, { get: accessGet(() => doc), send });
    await addHelpers(user, "Status");
    doc = later({}, "mod.read", { roles: ["22"] });
    await refetched(queryClient, ["access"]);
    expect(within(row("Read")).getByText("Mods")).toBeDefined();
    expect(within(row("Status")).queryByRole("alert")).toBeNull();
    await user.click(within(row("Status")).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(send).toHaveBeenCalledTimes(1));
    expect(send.mock.calls[0]?.[2]).toMatchObject({ baseRevision: 4 });
  });

  it("shows a refused save's newer document as a conflict of the record it changed", async () => {
    const theirs = later({}, "status.view", { roles: ["22"] });
    const conflict = new ApiError(409, {
      code: "conflict",
      message: "Conflict",
      fields: [],
      data: theirs,
    });
    let doc = accessDoc();
    const { user } = renderAccess(doc, {
      get: accessGet(() => doc),
      send: () => {
        doc = theirs;
        return Promise.reject(conflict);
      },
    });
    await addHelpers(user, "Status");
    await user.click(within(row("Status")).getByRole("button", { name: "Save" }));
    await within(row("Status")).findByText("Changed elsewhere");
    expect(within(row("Status")).getByText("Helpers")).toBeDefined();
  });

  it("keeps the edits of a scope and of a group another admin changed or deleted", async () => {
    let doc = accessDoc();
    const { user, queryClient } = renderAccess(doc, { get: accessGet(() => doc) });
    await addHelpers(user, "Exempt");
    const name = screen.getAllByRole<HTMLInputElement>("textbox", {
      name: "Name",
    })[0] as HTMLInputElement;
    await user.type(name, "!");
    const d = accessDoc({ revision: 4 });
    doc = {
      ...d,
      groups: d.groups.map((g) => (g.id === "helpers" ? { ...g, roles: ["22"] } : g)),
      declarers: d.declarers.map((x) => ({
        ...x,
        scopes: x.scopes.map((s) => ({ ...s, groups: ["moderators"] })),
      })),
    };
    await refetched(queryClient, ["access"]);
    expect(screen.getAllByText("Changed elsewhere")).toHaveLength(2);
    expect(within(row("Exempt")).getByText("Helpers")).toBeDefined();
    expect(within(row("Exempt")).queryByText("Moderators")).toBeNull();
    expect(name.value).toBe("Helpers!");
    doc = accessDoc({ revision: 5, groups: d.groups.filter((g) => g.id !== "helpers") });
    await refetched(queryClient, ["access"]);
    expect(await screen.findByText("Deleted")).toBeDefined();
    expect(name.value).toBe("Helpers!");
  });

  it("keeps the page when a refetch fails", async () => {
    let fail = false;
    const get = accessGet(() => accessDoc());
    const { user, queryClient } = renderAccess(accessDoc(), {
      get: (path) => (fail ? Promise.reject(new Error("offline")) : get(path)),
    });
    await addHelpers(user, "Status");
    fail = true;
    await refetched(queryClient, ["access"]);
    expect(within(row("Status")).getByText("Helpers")).toBeDefined();
  });

  it("keeps what was edited while the row's save was running", async () => {
    const answers = [deferred<unknown>(), deferred<unknown>()];
    const bodies: unknown[] = [];
    const { user } = renderAccess(accessDoc(), {
      send: <T,>(_m: string, _p: string, body?: unknown) => {
        bodies.push(body);
        return answers[bodies.length - 1]?.promise as Promise<T>;
      },
    });
    await addHelpers(user, "Status");
    await user.click(within(row("Status")).getByRole("button", { name: "Save" }));
    await user.click(within(row("Status")).getByRole("button", { name: "Add role" }));
    await user.click(await screen.findByRole("option", { name: "Mods" }));
    answers[0]?.resolve(later({}, "status.view", { groups: ["staff", "helpers"] }));
    const save = await within(row("Status")).findByRole("button", { name: "Save" });
    await waitFor(() => expect(save).toHaveProperty("disabled", false));
    expect(within(row("Status")).getByText("Mods")).toBeDefined();
    expect(within(row("Status")).queryByRole("alert")).toBeNull();
    await user.click(save);
    expect(bodies[1]).toMatchObject({ baseRevision: 4 });
  });

  it("shows what was saved, not a document read before the save and answered after it", async () => {
    const late = deferred<unknown>();
    let slow = false;
    const get = accessGet(() => accessDoc());
    const { user, queryClient } = renderAccess(accessDoc(), {
      get: <T,>(path: string) =>
        slow && path === "/api/access" ? (late.promise as Promise<T>) : get<T>(path),
      send: () =>
        Promise.resolve(later({}, "status.view", { groups: ["staff", "helpers"] }) as never),
    });
    await addHelpers(user, "Status");
    slow = true;
    void queryClient.refetchQueries({ queryKey: ["access"], exact: true });
    await user.click(within(row("Status")).getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(within(row("Status")).queryByRole("button", { name: /^Sav/ })).toBeNull(),
    );
    late.resolve(accessDoc());
    await settled();
    expect(within(row("Status")).getByText("Helpers")).toBeDefined();
  });

  it("checks the member ?check= names", async () => {
    renderAccess(accessDoc(), {}, "/access?check=1188000000000000472");
    const list = await screen.findByText("Missing: Ban Members");
    expect(list).toBeDefined();
    expect(screen.getByText("Groups: Helpers")).toBeDefined();
    expect(screen.getAllByText("Helpers").length).toBeGreaterThan(0);
  });

  it("shows the history", async () => {
    renderAccess(accessDoc());
    expect(await screen.findByText("Read: override, + Helpers")).toBeDefined();
    expect(screen.getByText("First start", { exact: false })).toBeDefined();
  });

  it("names an empty Moderators group", async () => {
    const doc = accessDoc();
    doc.groups = doc.groups.map((g) => (g.id === "moderators" ? { ...g, roles: [] } : g));
    renderAccess(doc);
    expect(await screen.findByText("Moderators has no roles")).toBeDefined();
  });
});

describe("access elsewhere", () => {
  it("links the member page to the member check", async () => {
    renderAccess(accessDoc(), {}, "/members/1188000000000000472");
    const link = await screen.findByRole("link", { name: "Check access" });
    expect(link.getAttribute("href")).toBe("/access?check=1188000000000000472");
  });

  it("shows the empty Moderators notice on the Overview, linking to Access", async () => {
    const doc = accessDoc();
    doc.groups = doc.groups.map((g) => (g.id === "moderators" ? { ...g, roles: [] } : g));
    renderAccess(doc, {}, "/");
    expect(await screen.findByText("Moderators has no roles")).toBeDefined();
    expect(screen.getByRole("link", { name: "Open Access" }).getAttribute("href")).toBe("/access");
  });

  it("shows no notice while Moderators has roles", async () => {
    renderAccess(accessDoc(), {}, "/");
    await screen.findByText("v1.2.3");
    expect(screen.queryByText("Moderators has no roles")).toBeNull();
  });
});
