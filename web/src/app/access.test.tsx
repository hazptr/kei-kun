import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Access, Patch } from "@/api/gen/accessapi";
import { ApiError } from "@/app/api";
import { fakeApi, me, renderApp } from "@/test/app";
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
