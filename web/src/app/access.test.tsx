import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Access, Grant, Patch } from "@/api/gen/accessapi";
import type { Me } from "@/api/gen/dashboard";
import { ApiError } from "@/app/api";
import {
  answering,
  deferred,
  inTurn,
  me,
  refetched,
  renderApp,
  type Sent,
  sectionOf,
  settled,
} from "@/test/app";
import { realAccess } from "@/test/real";
import { accessDoc, accessGets } from "./access-fixtures";

/** The Access page of `doc`, or of what it answers when asked. */
function renderAccess(
  doc: Access | (() => unknown),
  {
    answer,
    who = me(),
    path = "/access#mod",
  }: { answer?: (s: Sent) => unknown; who?: Me; path?: string } = {},
) {
  const { api, sent } = answering(
    who,
    accessGets(typeof doc === "function" ? doc : () => doc),
    answer,
  );
  return { ...renderApp(api, { path }), sent };
}

/** The row holding the label of a permission or a list of members. */
function row(label: string): HTMLElement {
  const el = screen.getAllByText(label, { selector: "span" })[0];
  const r = el?.closest<HTMLElement>(".grid");
  if (r === null || r === undefined) {
    throw new Error(`no row ${label}`);
  }
  return r;
}

/** The button that adds to a row's list. */
const add = "Add role or group";

describe("access nav", () => {
  it("lists Access for dashboard.use and hides it without", async () => {
    renderAccess(accessDoc(), { path: "/" });
    const nav = await screen.findByRole("navigation", { name: "Navigation" });
    expect(within(nav).getByRole("link", { name: "Access" }).getAttribute("href")).toBe("/access");
  });

  it("hides the entry and the page from a viewer without dashboard.use", async () => {
    renderAccess(accessDoc(), { who: me({ caps: ["dashboard.health"] }), path: "/access" });
    expect(await screen.findByText("Page unavailable")).toBeDefined();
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
    expect(within(ban).getByText("In Discord, visible with Ban Members")).toBeDefined();
    expect(within(row("Read")).getByText("Sensitive")).toBeDefined();
    expect(within(row("Read")).getByText("In Discord, visible with Manage Messages")).toBeDefined();
    expect(within(row("Status")).queryByText(/In Discord/)).toBeNull();
    expect(within(row("Read")).getByText("Not default")).toBeDefined();
    expect(within(row("Manage access")).getByText("Owner and Administrators only")).toBeDefined();
    expect(within(row("Manage access")).queryByRole("button", { name: add })).toBeNull();
  });

  it("is read-only without access.manage", async () => {
    renderAccess(accessDoc({ manage: false }));
    await screen.findByText("Read-only: needs Manage access");
    expect(within(row("Ban")).queryByRole("button", { name: add })).toBeNull();
    expect(within(row("Ban")).getByRole("switch")).toHaveProperty("disabled", true);
    expect(screen.queryByRole("button", { name: /^Delete/ })).toBeNull();
    expect(screen.queryByText("New group")).toBeNull();
  });

  it("shows a feature's lists of members, which its page changes", async () => {
    renderAccess(accessDoc(), { who: me({ sections: [sectionOf("settings", "Settings")] }) });
    const link = await screen.findByRole("link", { name: "No logs for" });
    const line = within(link.closest("li") as HTMLElement);
    expect(line.getByText("Staff")).toBeDefined();
    expect(line.queryByRole("button")).toBeNull();
    expect(line.getByRole("link").getAttribute("href")).toBe("/m/settings/test#mod.exempt");
  });

  it("opens the feature a link is about, and nothing else", async () => {
    const doc = accessDoc();
    const [mod] = doc.declarers;
    if (mod === undefined) {
      throw new Error("no declarer");
    }
    doc.declarers.push({ name: "tags", title: "Tags", caps: [], scopes: [] });
    // A browser focuses nothing in a closed row.
    const focus = HTMLElement.prototype.focus;
    const spy = vi.spyOn(HTMLElement.prototype, "focus").mockImplementation(function (
      this: HTMLElement,
      options,
    ) {
      if (this.closest("details")?.open !== false || this.closest("summary") !== null) {
        focus.call(this, options);
      }
    });
    const { user, router } = renderAccess(doc, { path: "/access#mod.read" });
    const details = (title: string) =>
      screen.getByRole("heading", { level: 3, name: title }).closest("details");
    await screen.findByRole("heading", { level: 3, name: "Moderation" });
    await waitFor(() => expect(document.activeElement?.textContent).toBe("Read"));
    expect(details("Moderation")?.open).toBe(true);
    expect(details("Tags")?.open).toBe(false);
    await user.click(screen.getByText("Moderation"));
    expect(details("Moderation")?.open).toBe(false);
    // The same link again opens it again.
    await act(() => router.navigate("/access#mod.read"));
    expect(details("Moderation")?.open).toBe(true);
    await act(() => router.navigate("/access#group.helpers"));
    expect(document.activeElement?.textContent).toBe("Helpers");
    await act(() => router.navigate("/access#mod.exempt"));
    expect(document.activeElement?.textContent).toBe("No logs for");
    spy.mockRestore();
  });

  it("shows IDs only when asked", async () => {
    const { user } = renderAccess(accessDoc());
    await screen.findByText("Ban", { selector: "span" });
    expect(screen.queryByText("mod.ban")).toBeNull();
    await user.click(screen.getByRole("switch", { name: "Show setting IDs" }));
    for (const id of ["mod.ban", "mod.exempt", "moderators"]) {
      expect(screen.getByText(id, { selector: "code" })).toBeDefined();
    }
    await user.click(screen.getByRole("switch", { name: "Show setting IDs" }));
  });

  it("counts what a built-in group is used for, the defaults included", async () => {
    renderAccess(realAccess);
    await screen.findByRole("heading", { name: "Groups" });
    expect(row("Staff").textContent).toContain("Permissions: 37, exceptions: 7");
    expect(row("Moderators").textContent).toContain("Permissions: 44, exceptions: 7");
    expect(screen.queryByText("Not used")).toBeNull();
  });

  it("names what uses a group, and makes a new one's ID from its name", async () => {
    const answer = () => accessDoc({ revision: 4 });
    const { user, sent } = renderAccess(accessDoc(), { answer });
    expect(await screen.findByText("Used by: Read")).toBeDefined();
    const names = screen.getAllByRole("textbox", { name: "Name" });
    await user.type(names[names.length - 1] as HTMLElement, "Hélpers{Enter}");
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]?.body).toEqual({
      baseRevision: 3,
      groups: [{ id: "helpers-2", name: "Hélpers", roles: [] }],
    });
  });

  it("names the roles that can't open the dashboard, and lets them", async () => {
    const doc = accessDoc();
    const [mod] = doc.declarers;
    const read = mod?.caps.find((c) => c.id === "mod.read");
    if (mod === undefined || read === undefined) {
      throw new Error("no permission");
    }
    const use = { groups: ["staff"], roles: [], hand: false };
    mod.caps.push({ ...read, id: "dashboard.use", label: "Use the dashboard", grant: use });
    const answer = () => accessDoc({ revision: 4 });
    const { user, sent } = renderAccess(doc, { answer });
    await screen.findByText("Read", { selector: "span" });
    expect(within(row("Read")).getByText("No dashboard: Helpers")).toBeDefined();
    // Mods can open it: Moderators are Staff.
    expect(within(row("Ban")).queryByText(/^No dashboard/)).toBeNull();
    await user.click(within(row("Read")).getByRole("button", { name: "Allow dashboard, Read" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]?.body).toEqual({
      baseRevision: 3,
      grants: [{ capability: "dashboard.use", ...use, roles: ["23"] }],
    });
  });

  it("asks to confirm widening a dangerous grant, then saves the record against the revision", async () => {
    const answer = () => accessDoc({ revision: 4 });
    const { user, sent } = renderAccess(accessDoc(), { answer });
    await screen.findByText("Ban", { selector: "span" });
    await user.click(within(row("Ban")).getByRole("button", { name: add }));
    await user.click(await screen.findByRole("option", { name: "Helpers Group" }));
    const save = within(row("Ban")).getByRole("button", { name: "Save" });
    await user.click(save);
    await screen.findByRole("alertdialog");
    await user.keyboard("{Escape}");
    await waitFor(() => expect(document.activeElement).toBe(save));
    await user.click(save);
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText("Allow Ban?")).toBeDefined();
    expect(sent).toEqual([]);
    await user.click(within(dialog).getByRole("button", { name: "Allow" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    const body = sent[0]?.body as Patch;
    expect(body).toEqual({
      baseRevision: 3,
      grants: [{ capability: "mod.ban", groups: ["moderators", "helpers"], roles: [], hand: true }],
    });
    await waitFor(() => expect(document.activeElement?.tagName).toBe("H1"));
  });

  it("offers @everyone only where the capability allows it", async () => {
    const { user } = renderAccess(accessDoc());
    await screen.findByText("Status", { selector: "span" });
    const adds = within(row("Status")).getAllByRole("button", { name: add });
    await user.click(adds[0] as HTMLElement);
    expect(await screen.findByRole("option", { name: "@everyone" })).toBeDefined();
    await user.keyboard("{Escape}");
    await user.click(within(row("Read")).getAllByRole("button", { name: add })[0] as HTMLElement);
    await screen.findByRole("option", { name: "Helpers Group" });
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
    const { user } = renderAccess(accessDoc(), { answer: () => refused });
    await screen.findByText("Read", { selector: "span" });
    await user.click(within(row("Read")).getAllByRole("button", { name: add })[0] as HTMLElement);
    await user.click(await screen.findByRole("option", { name: "Mods" }));
    await user.click(within(row("Read")).getByRole("button", { name: "Save" }));
    expect(
      await within(row("Read")).findByText("Read: reaches @everyone through All."),
    ).toBeDefined();
    expect(within(row("Ban")).queryByRole("alert")).toBeNull();
  });

  it("removes a skipped record and resets an override", async () => {
    const answer = () => accessDoc();
    const { user, sent } = renderAccess(
      accessDoc({
        skipped: [{ kind: "grant", id: "gone.cap", stale: true, reason: "Nothing declares it" }],
      }),
      { answer },
    );
    await user.click(await screen.findByRole("button", { name: "Remove permission gone.cap" }));
    await user.click(screen.getByRole("button", { name: "Reset Read" }));
    await waitFor(() => expect(sent).toHaveLength(2));
    expect(sent.map((s) => s.body)).toEqual([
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
    await user.click(within(row(label)).getByRole("button", { name: add }));
    await user.click(await screen.findByRole("option", { name: "Helpers Group" }));
  };

  it("refuses to save a grant another admin changed, and keeps the edit", async () => {
    let doc = accessDoc();
    const { user, queryClient, sent } = renderAccess(() => doc);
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
    expect(sent).toEqual([]);
  });

  it("saves against the new revision when another record changed", async () => {
    let doc = accessDoc();
    const answer = () => accessDoc({ revision: 5 });
    const { user, queryClient, sent } = renderAccess(() => doc, { answer });
    await addHelpers(user, "Status");
    doc = later({}, "mod.read", { roles: ["22"] });
    await refetched(queryClient, ["access"]);
    expect(within(row("Read")).getByText("Mods")).toBeDefined();
    expect(within(row("Status")).queryByRole("alert")).toBeNull();
    await user.click(within(row("Status")).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]?.body).toMatchObject({ baseRevision: 4 });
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
    const { user } = renderAccess(() => doc, {
      answer: () => {
        doc = theirs;
        return conflict;
      },
    });
    await addHelpers(user, "Status");
    await user.click(within(row("Status")).getByRole("button", { name: "Save" }));
    await within(row("Status")).findByText("Changed elsewhere");
    expect(within(row("Status")).getByText("Helpers")).toBeDefined();
  });

  it("keeps the edit of a group another admin changed or deleted", async () => {
    let doc = accessDoc();
    const { user, queryClient } = renderAccess(() => doc);
    const [name] = await screen.findAllByRole<HTMLInputElement>("textbox", { name: "Name" });
    if (name === undefined) {
      throw new Error("no name");
    }
    await user.type(name, "!");
    const d = accessDoc({ revision: 4 });
    doc = {
      ...d,
      groups: d.groups.map((g) => (g.id === "helpers" ? { ...g, roles: ["22"] } : g)),
    };
    await refetched(queryClient, ["access"]);
    expect(screen.getAllByText("Changed elsewhere")).toHaveLength(1);
    expect(name.value).toBe("Helpers!");
    doc = accessDoc({ revision: 5, groups: d.groups.filter((g) => g.id !== "helpers") });
    await refetched(queryClient, ["access"]);
    expect(await screen.findByText("Deleted")).toBeDefined();
    expect(name.value).toBe("Helpers!");
  });

  it("keeps the page when a refetch fails", async () => {
    let doc: unknown = accessDoc();
    const { user, queryClient } = renderAccess(() => doc);
    await addHelpers(user, "Status");
    doc = new Error("offline");
    await refetched(queryClient, ["access"]);
    expect(within(row("Status")).getByText("Helpers")).toBeDefined();
  });

  it("keeps what was edited while the row's save was running", async () => {
    const first = deferred<unknown>();
    const { user, sent } = renderAccess(accessDoc(), {
      answer: inTurn(first.promise, deferred<unknown>().promise),
    });
    await addHelpers(user, "Status");
    await user.click(within(row("Status")).getByRole("button", { name: "Save" }));
    await user.click(within(row("Status")).getByRole("button", { name: add }));
    await user.click(await screen.findByRole("option", { name: "Mods" }));
    first.resolve(later({}, "status.view", { groups: ["staff", "helpers"] }));
    const save = await within(row("Status")).findByRole("button", { name: "Save" });
    await waitFor(() => expect(save).toHaveProperty("disabled", false));
    expect(within(row("Status")).getByText("Mods")).toBeDefined();
    expect(within(row("Status")).queryByRole("alert")).toBeNull();
    await user.click(save);
    expect(sent[1]?.body).toMatchObject({ baseRevision: 4 });
  });

  it("shows what was saved, not a document read before the save and answered after it", async () => {
    const late = deferred<unknown>();
    let doc: unknown = accessDoc();
    const { user, queryClient } = renderAccess(() => doc, {
      answer: () => later({}, "status.view", { groups: ["staff", "helpers"] }),
    });
    await addHelpers(user, "Status");
    doc = late.promise;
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
    renderAccess(accessDoc(), { path: "/access?check=1188000000000000472" });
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
    renderAccess(accessDoc(), { path: "/members/1188000000000000472" });
    const link = await screen.findByRole("link", { name: "Check access" });
    expect(link.getAttribute("href")).toBe("/access?check=1188000000000000472");
  });

  it("shows no notice while Moderators has roles", async () => {
    renderAccess(accessDoc(), { path: "/" });
    await screen.findByText("v1.2.3");
    expect(screen.queryByText("Moderators has no roles")).toBeNull();
  });
});
