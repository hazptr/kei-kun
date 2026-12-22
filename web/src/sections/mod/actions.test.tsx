import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import {
  type ActionResult,
  type Case,
  type Cases,
  CodeDiscordNoAnswer,
  CodeRefused,
  MaxReason,
} from "@/api/gen/mod";
import { CodeTimedOut } from "@/api/gen/webapi";
import { apiError, fakeApi, me, renderApp } from "@/test/app";
import { casesQuery, noFilters } from "./model";
import { section } from "./routes";

const ana = "1188000000000000472";
const mod = "1100000000000000001";

function fullCase(over: Partial<Case> = {}): Case {
  return {
    number: 42,
    action: "ban",
    targetId: ana,
    moderatorId: mod,
    reason: "Spam links",
    source: "dashboard",
    createdAt: "2026-12-11T21:15:00Z",
    expiresAt: null,
    dm: "sent",
    jumpUrl: "",
    reasonEditedBy: null,
    reasonEditedAt: null,
    auditEntryId: null,
    extra: {},
    actions: ["reason", "warn", "note"],
    people: {
      [ana]: { id: ana, name: "ana", avatar: "", left: false },
      [mod]: { id: mod, name: "Rowan", avatar: "", left: false },
    },
    ...over,
  };
}

const casePage = "/m/mod/cases/42";
const caseApi = "/api/m/mod/cases/42";
const panel = `${casesQuery({ ...noFilters, members: [ana] })}&limit=10`;
const noCases: Cases = { items: [], next: "", people: {} };

/** The app on `path`, answering each change with the next of `answers`. */
function setup(
  path: string,
  answers: readonly unknown[] = [],
  { caps = ["mod.warn"], c = fullCase() }: { caps?: string[]; c?: Case } = {},
) {
  const sent: unknown[] = [];
  const got: string[] = [];
  const left = [...answers];
  const api = fakeApi({
    me: () =>
      Promise.resolve(
        me({
          caps: ["dashboard.use", "mod.cases.view", ...caps],
          sections: [{ name: "mod", title: "Moderation", cap: "mod.cases.view" }],
        }),
      ),
    get: <T,>(p: string) => {
      got.push(p);
      if (p === `/api/members?q=${ana}`) {
        return Promise.resolve({
          items: [{ id: ana, name: "ana", avatar: "", left: false }],
        } as T);
      }
      return p === caseApi || p === panel
        ? Promise.resolve((p === caseApi ? c : noCases) as T)
        : Promise.reject(new Error(`unexpected ${p}`));
    },
    send: <T,>(method: string, p: string, body?: unknown) => {
      sent.push([method, p, body]);
      const next = left.shift();
      return next instanceof Error ? Promise.reject(next) : Promise.resolve(next as T);
    },
  });
  return { ...renderApp(api, { path, sections: [section] }), sent, got };
}

type User = ReturnType<typeof setup>["user"];

async function choose(user: User, action: string) {
  await user.click(await screen.findByRole("button", { name: "Actions" }));
  await user.click(await screen.findByRole("menuitem", { name: action }));
  return screen.findByRole("alertdialog", { name: action });
}

function result(over: Partial<ActionResult> = {}): ActionResult {
  return { case: 43, dm: "sent", problem: "", ...over };
}

describe("Actions", () => {
  it("warns from the member page: DM on, the case linked, the list loaded again", async () => {
    const { user, sent, got } = setup(`/members/${ana}`, [result()]);
    const dialog = await choose(user, "Warn");
    const submit = within(dialog).getByRole("button", { name: "Warn" });
    expect(submit).toHaveProperty("disabled", true);
    expect(await within(dialog).findByText("ana")).toBeDefined();
    const reason = within(dialog).getByRole("textbox", { name: "Reason" });
    expect(document.activeElement).toBe(reason);
    await user.type(reason, " rude ");
    expect(within(dialog).getByText(`4 / ${MaxReason}`)).toBeDefined();
    expect(got.filter((p) => p === panel)).toHaveLength(1);
    await user.click(submit);
    const status = await screen.findByRole("status");
    expect(status.textContent).toBe("Case 43DM: Sent");
    expect(within(status).getByRole("link", { name: "Case 43" }).getAttribute("href")).toBe(
      "/m/mod/cases/43",
    );
    expect(screen.queryByRole("alertdialog")).toBeNull();
    await waitFor(() =>
      expect(document.activeElement).toBe(screen.getByRole("button", { name: "Actions" })),
    );
    expect(sent).toEqual([
      ["POST", `/api/m/mod/members/${ana}/warn`, { reason: "rude", dm: true }],
    ]);
    await waitFor(() => expect(got.filter((p) => p === panel)).toHaveLength(2));
  });

  it("warns without a DM", async () => {
    const { user, sent } = setup(casePage, [result({ dm: "off" })]);
    const dialog = await choose(user, "Warn");
    expect(within(dialog).getByText("ana")).toBeDefined();
    await user.type(within(dialog).getByRole("textbox"), "rude");
    await user.click(within(dialog).getByRole("checkbox", { name: "DM" }));
    await user.click(within(dialog).getByRole("button", { name: "Warn" }));
    expect((await screen.findByRole("status")).textContent).toBe("Case 43DM: Off");
    expect(sent).toEqual([
      ["POST", `/api/m/mod/members/${ana}/warn`, { reason: "rude", dm: false }],
    ]);
  });

  it("adds a note from a case", async () => {
    const { user, sent } = setup(casePage, [result({ dm: "" })]);
    const dialog = await choose(user, "Note");
    expect(within(dialog).queryByRole("checkbox")).toBeNull();
    await user.type(within(dialog).getByRole("textbox", { name: "Text" }), "watch");
    await user.click(within(dialog).getByRole("button", { name: "Note" }));
    expect((await screen.findByRole("status")).textContent).toBe("Case 43");
    expect(sent).toEqual([["POST", `/api/m/mod/members/${ana}/note`, { text: "watch" }]]);
  });

  it.each([
    [{ dm: "sent", problem: "dm_not_recorded" }, "Case 43DM: SentDM result not recorded"],
    [{ case: null, dm: "sent", problem: "case_not_recorded" }, "DM: SentDone. Case not recorded."],
  ])("says what couldn't be recorded: %o", async (over, text) => {
    const { user } = setup(casePage, [result(over)]);
    const dialog = await choose(user, "Warn");
    await user.type(within(dialog).getByRole("textbox"), "x");
    await user.click(within(dialog).getByRole("button", { name: "Warn" }));
    expect((await screen.findByRole("status")).textContent).toBe(text);
  });

  it.each([
    [409, CodeRefused, "Protected member."],
    [403, CodeTimedOut, "You're timed out."],
    [503, "discord_unavailable", "Discord unavailable."],
    [502, CodeDiscordNoAnswer, "No answer from Discord."],
  ])(
    "keeps the dialog and its text on %i %s, and loads the cases again",
    async (status, code, message) => {
      const { user, got, sent } = setup(`/members/${ana}`, [
        apiError(status, code, message),
        result(),
      ]);
      const dialog = await choose(user, "Warn");
      await user.type(within(dialog).getByRole("textbox"), "rude");
      await user.click(within(dialog).getByRole("button", { name: "Warn" }));
      expect(await within(dialog).findByText(message)).toBeDefined();
      expect(within(dialog).getByRole("textbox")).toHaveProperty("value", "rude");
      await waitFor(() => expect(got.filter((p) => p === panel)).toHaveLength(2));
      await user.click(within(dialog).getByRole("button", { name: "Warn" }));
      await screen.findByRole("status");
      expect(sent).toHaveLength(2);
    },
  );

  it("refuses a text over the limit and closes on Cancel", async () => {
    const { user, sent } = setup(casePage);
    const dialog = await choose(user, "Warn");
    const box = within(dialog).getByRole("textbox");
    await user.click(box);
    await user.paste("é".repeat(MaxReason + 1));
    expect(within(dialog).getByRole("button", { name: "Warn" })).toHaveProperty("disabled", true);
    expect(box.getAttribute("aria-invalid")).toBe("true");
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(sent).toEqual([]);
  });

  it("offers nothing the viewer may not do", async () => {
    const page = setup(`/members/${ana}`, [], { caps: [] });
    await screen.findByRole("heading", { name: "Cases" });
    expect(screen.queryByRole("button", { name: "Actions" })).toBeNull();
    page.unmount();
    const none = setup(casePage, [], { c: fullCase({ actions: [] }) });
    await screen.findByRole("heading", { name: "Case 42" });
    expect(screen.queryByRole("button", { name: "Actions" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Edit reason" })).toBeNull();
    none.unmount();
    // An action newer than this build is left out.
    setup(casePage, [], { c: fullCase({ actions: ["reason", "void"] }) });
    await screen.findByRole("button", { name: "Edit reason" });
    expect(screen.queryByRole("button", { name: "Actions" })).toBeNull();
  });
});

describe("Edit reason", () => {
  it("saves the new reason and shows the case as answered", async () => {
    const { user, sent, got } = setup(casePage, [
      fullCase({ reason: "Raid", reasonEditedBy: mod, reasonEditedAt: "2026-12-12T09:00:00Z" }),
    ]);
    await user.click(await screen.findByRole("button", { name: "Edit reason" }));
    const dialog = await screen.findByRole("alertdialog", { name: "Edit reason" });
    const box = within(dialog).getByRole("textbox", { name: "Reason" });
    expect(box).toHaveProperty("value", "Spam links");
    const save = within(dialog).getByRole("button", { name: "Save" });
    expect(save).toHaveProperty("disabled", true); // unchanged
    await user.clear(box);
    expect(save).toHaveProperty("disabled", true); // empty
    await user.type(box, "Raid");
    await user.click(save);
    await screen.findByText("Raid");
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(screen.getByText("Edited")).toBeDefined();
    expect(sent).toEqual([["PATCH", `${caseApi}/reason`, { reason: "Raid" }]]);
    expect(got.filter((p) => p === caseApi)).toHaveLength(1);
  });

  it("keeps the dialog on a refusal", async () => {
    const { user } = setup(casePage, [apiError(403, CodeTimedOut, "You're timed out.")]);
    await user.click(await screen.findByRole("button", { name: "Edit reason" }));
    const dialog = await screen.findByRole("alertdialog");
    await user.type(within(dialog).getByRole("textbox"), "!");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));
    expect(await within(dialog).findByText("You're timed out.")).toBeDefined();
  });
});
