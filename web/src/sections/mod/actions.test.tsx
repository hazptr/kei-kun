import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import {
  type ActionResult,
  type Case,
  type Cases,
  CodeDiscordFailed,
  CodeDiscordNoAnswer,
  CodeRefused,
  MaxReason,
  type SavedReason,
} from "@/api/gen/mod";
import { CodeConflict, CodeTimedOut } from "@/api/gen/webapi";
import { apiError, fakeApi, me, renderApp } from "@/test/app";
import { channelsPath } from "./channels-model";
import { caseKey, casesQuery, noFilters } from "./model";
import { section } from "./routes";

const ana = "1188000000000000472";
const mod = "1100000000000000001";
const anId: unknown = expect.stringMatching(/^[0-9a-f]{32}$/);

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
    ended: null,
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

const reasonsPath = "/api/m/mod/reasons";
const saved: readonly SavedReason[] = [
  { name: "Off topic", reason: "Not here, see <#201>" },
  { name: "Spam", reason: "No advertising" },
];
const casePage = "/m/mod/cases/42";
const caseApi = "/api/m/mod/cases/42";
const panel = `${casesQuery({ ...noFilters, members: [ana] })}&limit=10`;
const noCases: Cases = { items: [], next: "", people: {} };

/** The app on `path`, answering each change with the next of `answers`. */
function setup(
  path: string,
  answers: readonly unknown[] = [],
  {
    caps = ["mod.warn"],
    c = fullCase(),
    others = [],
    reasons = [],
  }: {
    caps?: string[];
    c?: Case;
    others?: readonly Case[];
    reasons?: readonly SavedReason[];
  } = {},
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
      if (p.startsWith("/api/m/mod/active/")) {
        return Promise.resolve({ items: [], next: "", total: 0, people: {} } as T);
      }
      if (p === reasonsPath) {
        return Promise.resolve({ items: reasons } as T);
      }
      if (p === channelsPath) {
        return Promise.resolve({
          channels: [
            {
              id: "201",
              name: "rules",
              type: 0,
              parentId: null,
              delay: 0,
              actions: [],
              lock: null,
            },
          ],
        } as T);
      }
      const other = others.find((o) => p === `/api/m/mod/cases/${o.number}`);
      if (other !== undefined) {
        return Promise.resolve(other as T);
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
  return { case: 43, dm: "sent", problem: "", change: "", ...over };
}

describe("Actions", () => {
  it("offers the standard emoji alone in a reason, and Escape closes their list first", async () => {
    const { user, got } = setup(`/members/${ana}`, []);
    const dialog = await choose(user, "Warn");
    await user.type(within(dialog).getByRole("textbox", { name: "Reason" }), ":thumbs");
    await screen.findByRole("option", { name: ":thumbsup:" });
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("option")).toBeNull();
    expect(screen.getByRole("alertdialog", { name: "Warn" })).toBe(dialog);
    expect(got).not.toContain("/api/emoji");
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  it.each([
    ["Warn", "mod.warn"],
    ["Timeout", "mod.timeout"],
    ["Untimeout", "mod.timeout"],
    ["Kick", "mod.kick"],
    ["Ban", "mod.ban"],
    ["Tempban", "mod.ban"],
    ["Softban", "mod.ban"],
    ["Unban", "mod.ban"],
  ])("completes a channel in the reason of %s, from Moderation's own list", async (action, cap) => {
    const { user, got } = setup(`/members/${ana}`, [], { caps: [cap] });
    const dialog = await choose(user, action);
    const reason = within(dialog).getByRole("textbox", { name: "Reason" });
    await user.type(reason, "See #ru");
    await user.click(await screen.findByRole("option", { name: "rules" }));
    expect(reason).toHaveProperty("value", "See <#201>");
    expect(got.some((p) => p.startsWith("/api/m/settings/"))).toBe(false);
  });

  it.each([1280, 390])(
    "puts a saved reason in place of the text at %i px, to edit and send",
    async (width) => {
      window.innerWidth = width;
      const { user, sent, got } = setup(`/members/${ana}`, [result()], { reasons: saved });
      const dialog = await choose(user, "Warn");
      const reason = within(dialog).getByRole("textbox", { name: "Reason" });
      await user.type(reason, "rude");
      await user.click(await within(dialog).findByRole("button", { name: "Saved reasons" }));
      const items = await screen.findAllByRole("menuitem");
      await waitFor(() =>
        expect(items.map((i) => i.textContent)).toEqual([
          "Off topicNot here, see #rules",
          "SpamNo advertising",
        ]),
      );
      await user.click(await screen.findByRole("menuitem", { name: /Spam/ }));
      await waitFor(() => expect(reason).toHaveProperty("value", "No advertising"));
      expect(document.activeElement).toBe(reason);
      await user.keyboard("!");
      await user.click(within(dialog).getByRole("button", { name: "Warn" }));
      await screen.findByRole("status");
      expect(sent).toEqual([
        [
          "POST",
          `/api/m/mod/members/${ana}/warn`,
          { reason: "No advertising!", dm: true, once: anId },
        ],
      ]);
      expect(got.some((p) => p.startsWith("/api/m/settings/"))).toBe(false);
    },
  );

  it.each(["Read #rules", "Hello :wave:"])(
    "takes the saved reason %s as it is: no list opens, nothing is filled in",
    async (text) => {
      const { user } = setup(`/members/${ana}`, [], { reasons: [{ name: "Own", reason: text }] });
      const dialog = await choose(user, "Warn");
      const reason = within(dialog).getByRole<HTMLTextAreaElement>("textbox", { name: "Reason" });
      // The channels and the emoji are loaded.
      await user.type(reason, "#ru");
      await screen.findByRole("option", { name: "rules" });
      await user.clear(reason);
      await user.type(reason, ":wave");
      await screen.findByRole("option", { name: ":wave:" });
      await user.click(within(dialog).getByRole("button", { name: "Saved reasons" }));
      await user.click(await screen.findByRole("menuitem", { name: /Own/ }));
      await waitFor(() => expect(reason.value).toBe(text));
      await act(() => new Promise((r) => setTimeout(r, 50)));
      expect(screen.queryByRole("option")).toBeNull();
      expect(reason.value).toBe(text);
      // Typing opens it as ever.
      await user.type(reason, " #ru");
      await screen.findByRole("option", { name: "rules" });
    },
  );

  it("goes on behind the old text after a picked reason is undone", async () => {
    const { user } = setup(`/members/${ana}`, [], { reasons: saved });
    const dialog = await choose(user, "Warn");
    const reason = within(dialog).getByRole<HTMLTextAreaElement>("textbox", { name: "Reason" });
    await user.type(reason, "rude");
    await user.click(await within(dialog).findByRole("button", { name: "Saved reasons" }));
    await user.click(await screen.findByRole("menuitem", { name: /Spam/ }));
    await waitFor(() => expect(reason.value).toBe("No advertising"));
    // What the browser does: the text is back, and selected.
    fireEvent.input(reason, { target: { value: "rude" }, inputType: "historyUndo" });
    reason.setSelectionRange(0, 4);
    await waitFor(() => expect(reason.selectionStart).toBe(4));
    await user.keyboard("!");
    expect(reason.value).toBe("rude!");
  });

  it("keeps the text and the dialog when the saved reasons close without a pick", async () => {
    const { user } = setup(`/members/${ana}`, [], { reasons: saved });
    const dialog = await choose(user, "Warn");
    const reason = within(dialog).getByRole("textbox", { name: "Reason" });
    await user.type(reason, "rude");
    const button = await within(dialog).findByRole("button", { name: "Saved reasons" });
    await user.click(button);
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("menuitem")).toBeNull();
    expect(screen.getByRole("alertdialog", { name: "Warn" })).toBe(dialog);
    expect(reason).toHaveProperty("value", "rude");
    expect(document.activeElement).toBe(button);
  });

  it("offers saved reasons in Edit reason, not for a note", async () => {
    const { user, got } = setup(casePage, [], { reasons: saved });
    await user.click(await screen.findByRole("button", { name: "Edit reason" }));
    await user.click(await screen.findByRole("button", { name: "Saved reasons" }));
    await user.click(await screen.findByRole("menuitem", { name: /Spam/ }));
    await waitFor(() =>
      expect(screen.getByRole("textbox", { name: "Reason" })).toHaveProperty(
        "value",
        "No advertising",
      ),
    );
    await user.keyboard("{Escape}");
    const asked = got.filter((p) => p === reasonsPath).length;
    const note = await choose(user, "Note");
    expect(within(note).queryByRole("button", { name: "Saved reasons" })).toBeNull();
    expect(got.filter((p) => p === reasonsPath)).toHaveLength(asked);
  });

  it("has no Saved reasons without any", async () => {
    const { user, got } = setup(`/members/${ana}`);
    const dialog = await choose(user, "Warn");
    await waitFor(() => expect(got).toContain(reasonsPath));
    expect(within(dialog).queryByRole("button", { name: "Saved reasons" })).toBeNull();
  });

  it("completes a channel in Edit reason", async () => {
    const { user } = setup(casePage);
    await user.click(await screen.findByRole("button", { name: "Edit reason" }));
    const reason = screen.getByRole("textbox", { name: "Reason" });
    await user.clear(reason);
    await user.type(reason, "#ru");
    await user.click(await screen.findByRole("option", { name: "rules" }));
    expect(reason).toHaveProperty("value", "<#201>");
  });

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
      ["POST", `/api/m/mod/members/${ana}/warn`, { reason: "rude", dm: true, once: anId }],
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
      ["POST", `/api/m/mod/members/${ana}/warn`, { reason: "rude", dm: false, once: anId }],
    ]);
  });

  it("adds a note from a case", async () => {
    const { user, sent } = setup(casePage, [result({ dm: "" })]);
    const dialog = await choose(user, "Note");
    expect(within(dialog).queryByRole("checkbox")).toBeNull();
    await user.type(within(dialog).getByRole("textbox", { name: "Text" }), "watch");
    await user.click(within(dialog).getByRole("button", { name: "Note" }));
    expect((await screen.findByRole("status")).textContent).toBe("Case 43");
    expect(sent).toEqual([
      ["POST", `/api/m/mod/members/${ana}/note`, { text: "watch", once: anId }],
    ]);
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
    [409, CodeRefused, "No mod actions on this member."],
    [403, CodeTimedOut, "You're timed out."],
    [503, "discord_unavailable", "Discord unavailable."],
    [502, CodeDiscordFailed, "Kick failed: missing permissions."],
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
      expect(sent[1]).toEqual(sent[0]); // the same ID: done once at most
    },
  );

  it("doesn't send an action again that Discord gave no answer to", async () => {
    const { user, sent, got } = setup(
      `/members/${ana}`,
      [apiError(502, CodeDiscordNoAnswer, "No answer from Discord."), result()],
      { caps: ["mod.kick"] },
    );
    const dialog = await choose(user, "Kick");
    const submit = within(dialog).getByRole("button", { name: "Kick" });
    await user.click(submit);
    expect(await within(dialog).findByText("No answer from Discord.")).toBeDefined();
    await waitFor(() => expect(got.filter((p) => p === panel)).toHaveLength(2));
    await user.type(within(dialog).getByRole("textbox"), "rude{Control>}{Enter}{/Control}");
    expect(submit).toHaveProperty("disabled", true);
    expect(sent).toHaveLength(1);
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    // A new dialog is a decision of its own.
    const again = await choose(user, "Kick");
    await user.click(within(again).getByRole("button", { name: "Kick" }));
    await screen.findByRole("status");
    const ids = sent.map((s) => ((s as unknown[])[2] as { once: string }).once);
    expect(new Set(ids).size).toBe(2);
  });

  it("sends a double click once", async () => {
    const { user, sent } = setup(casePage, [result(), result()], {
      c: fullCase({ actions: ["kick"] }),
    });
    const dialog = await choose(user, "Kick");
    await user.dblClick(within(dialog).getByRole("button", { name: "Kick" }));
    await screen.findByRole("status");
    expect(sent).toHaveLength(1);
  });

  it.each<[string, string, Record<string, string>, Record<string, unknown>, readonly string[]]>([
    ["Timeout", "timeout", { Duration: " 10m " }, { duration: "10m", dm: true }, ["mod.timeout"]],
    ["Untimeout", "untimeout", {}, {}, ["mod.timeout"]],
    ["Kick", "kick", {}, { dm: true }, ["mod.kick"]],
    ["Ban", "ban", { "Delete messages": "2h" }, { deleteMessages: "2h", dm: true }, ["mod.ban"]],
    ["Softban", "softban", {}, { deleteMessages: "1d", dm: true }, ["mod.ban"]],
    ["Unban", "unban", {}, {}, ["mod.ban"]],
  ])("%s: its fields, the reason optional", async (label, path, fields, want, caps) => {
    const { user, sent } = setup(`/members/${ana}`, [result({ dm: "" })], { caps: [...caps] });
    const dialog = await choose(user, label);
    for (const [name, value] of Object.entries(fields)) {
      await user.type(within(dialog).getByRole("textbox", { name }), value);
    }
    expect(within(dialog).queryByRole("checkbox", { name: "DM" }) !== null).toBe("dm" in want);
    await user.click(within(dialog).getByRole("button", { name: label }));
    expect((await screen.findByRole("status")).textContent).toBe("Case 43");
    expect(sent).toEqual([
      ["POST", `/api/m/mod/members/${ana}/${path}`, { ...want, reason: "", once: anId }],
    ]);
  });

  it.each([
    [["mod.warn"], ["Warn", "Note"]],
    [["mod.timeout"], ["Timeout", "Untimeout"]],
    [["mod.kick"], ["Kick"]],
    [["mod.ban"], ["Ban", "Tempban", "Softban", "Unban"]],
  ])("offers with %s only %s", async (caps, labels) => {
    const { user } = setup(`/members/${ana}`, [], { caps });
    await user.click(await screen.findByRole("button", { name: "Actions" }));
    const items = await screen.findAllByRole("menuitem");
    expect(items.map((i) => i.textContent)).toEqual(labels);
  });

  it.each([
    ["was_temporary", "Case 43Was temporary"],
    ["not_lifted", "Case 43Ban not lifted"],
    ["lift_unknown", "Case 43Ban may not be lifted"],
  ])("says that %s", async (change, text) => {
    const { user } = setup(casePage, [result({ dm: "", change })], {
      c: fullCase({ actions: ["softban"] }),
    });
    const dialog = await choose(user, "Softban");
    await user.click(within(dialog).getByRole("button", { name: "Softban" }));
    expect((await screen.findByRole("status")).textContent).toBe(text);
  });

  it("gives each dialog an ID of its own", async () => {
    const { user, sent } = setup(casePage, [result(), result()]);
    for (const text of ["one", "two"]) {
      const dialog = await choose(user, "Note");
      await user.type(within(dialog).getByRole("textbox"), text);
      await user.click(within(dialog).getByRole("button", { name: "Note" }));
      await screen.findByRole("status");
    }
    const ids = sent.map((s) => ((s as unknown[])[2] as { once: string }).once);
    expect(ids).toEqual([anId, anId]);
    expect(new Set(ids).size).toBe(2);
  });

  it("leaves the last result with its case", async () => {
    const { user, router } = setup(casePage, [result()], {
      others: [fullCase({ number: 41 })],
    });
    await screen.findByRole("heading", { name: "Case 42" });
    await router.navigate("/m/mod/cases/41");
    await screen.findByRole("heading", { name: "Case 41" });
    const dialog = await choose(user, "Warn");
    await user.type(within(dialog).getByRole("textbox"), "x");
    await user.click(within(dialog).getByRole("button", { name: "Warn" }));
    await screen.findByRole("status");
    await router.navigate(casePage); // cached: no loading state in between
    await screen.findByRole("heading", { name: "Case 42" });
    expect(screen.queryByRole("status")).toBeNull();
  });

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

  it("bans for a time: the duration first, the reason optional", async () => {
    const { user, sent } = setup(`/members/${ana}`, [result()], { caps: ["mod.ban"] });
    const dialog = await choose(user, "Tempban");
    const submit = within(dialog).getByRole("button", { name: "Tempban" });
    const duration = within(dialog).getByRole("textbox", { name: "Duration" });
    expect(document.activeElement?.id).toBe(duration.id);
    expect(submit).toHaveProperty("disabled", true);
    await user.type(duration, " 7d ");
    expect(submit).toHaveProperty("disabled", false);
    await user.click(submit);
    expect((await screen.findByRole("status")).textContent).toBe("Case 43DM: Sent");
    expect(sent).toEqual([
      [
        "POST",
        `/api/m/mod/members/${ana}/tempban`,
        { duration: "7d", reason: "", deleteMessages: "", dm: true, once: anId },
      ],
    ]);
  });

  it("moves a temporary ban's end from its case, and loads the case again", async () => {
    const { user, sent, got } = setup(
      casePage,
      [apiError(409, CodeRefused, "Duration: invalid."), result({ dm: "", change: "end_changed" })],
      {
        c: fullCase({ action: "tempban", expiresAt: "2099-01-01T00:00:00Z", actions: ["tempban"] }),
      },
    );
    const dialog = await choose(user, "Tempban");
    const duration = within(dialog).getByRole("textbox", { name: "Duration" });
    await user.type(duration, "soon");
    await user.type(within(dialog).getByRole("textbox", { name: "Reason" }), "again");
    await user.type(within(dialog).getByRole("textbox", { name: "Delete messages" }), "1d");
    await user.click(within(dialog).getByRole("checkbox", { name: "DM" }));
    await user.click(within(dialog).getByRole("button", { name: "Tempban" }));
    expect(await within(dialog).findByText("Duration: invalid.")).toBeDefined();
    await user.clear(duration);
    await user.type(duration, "2w");
    await user.click(within(dialog).getByRole("button", { name: "Tempban" }));
    expect((await screen.findByRole("status")).textContent).toBe("Case 43End changed");
    expect((sent[1] as unknown[])[2]).toEqual({
      duration: "2w",
      reason: "again",
      deleteMessages: "1d",
      dm: false,
      once: anId,
    });
    await waitFor(() => expect(got.filter((p) => p === caseApi).length).toBeGreaterThan(2));
  });

  it("keeps an open dialog when the page loads its case again", async () => {
    const { user, queryClient } = setup(casePage, [], { c: fullCase({ actions: ["tempban"] }) });
    const dialog = await choose(user, "Tempban");
    await user.type(within(dialog).getByRole("textbox", { name: "Duration" }), "7d");
    act(() =>
      queryClient.setQueryData(caseKey(42), fullCase({ reason: "Raid", actions: ["tempban"] })),
    );
    await screen.findByText("Raid");
    expect(within(dialog).getByRole("textbox", { name: "Duration" })).toHaveProperty("value", "7d");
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

describe("A temporary ban's case", () => {
  const ban = (over: Partial<Case>) =>
    setup(casePage, [], {
      c: fullCase({ action: "tempban", expiresAt: "2026-12-12T21:15:00Z", ...over }),
    });

  it("says how it ended and links the case that ended it", async () => {
    ban({ ended: { how: "permanent", case: 47 } });
    expect((await screen.findByText("Ended")).nextSibling?.textContent).toBe("PermanentCase 47");
    expect(screen.getByRole("link", { name: "Case 47" }).getAttribute("href")).toBe(
      "/m/mod/cases/47",
    );
    expect(screen.queryByText("Ends")).toBeNull();
  });

  it("names no case when none ended it", async () => {
    ban({ ended: { how: "lifted", case: null } });
    expect((await screen.findByText("Ended")).nextSibling?.textContent).toBe("Lifted");
  });

  it("isn't expired until the bot lifted it", async () => {
    ban({});
    expect(await screen.findByText("Ends")).toBeDefined();
    expect(screen.queryByText("Expired")).toBeNull();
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
    expect(sent).toEqual([
      ["PATCH", `${caseApi}/reason`, { reason: "Raid", baseReason: "Spam links" }],
    ]);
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

  it("keeps what was typed when the reason changes elsewhere, and saves on the newer one", async () => {
    const theirs = fullCase({
      reason: "Ads",
      reasonEditedBy: mod,
      reasonEditedAt: "2026-12-12T09:00:00Z",
    });
    const { user, sent, queryClient, got } = setup(casePage, [
      apiError(409, CodeConflict, "Conflict."),
      fullCase({ reason: "Ads, twice" }),
    ]);
    await user.click(await screen.findByRole("button", { name: "Edit reason" }));
    const dialog = await screen.findByRole("alertdialog");
    const box = within(dialog).getByRole("textbox");
    const save = within(dialog).getByRole("button", { name: "Save" });
    await user.type(box, "!");
    await user.click(save);
    expect(await within(dialog).findByText("Changed elsewhere")).toBeDefined();
    await waitFor(() => expect(got.filter((p) => p === caseApi).length).toBeGreaterThan(1));
    act(() => queryClient.setQueryData(caseKey(42), theirs));
    expect(await within(dialog).findByText("Rowan")).toBeDefined();
    expect(box).toHaveProperty("value", "Spam links!");
    expect(save).toHaveProperty("disabled", true);
    await user.click(within(dialog).getByRole("button", { name: "Discard and reload" }));
    await waitFor(() => expect(box).toHaveProperty("value", "Ads"));
    await user.type(box, ", twice");
    await user.click(save);
    await screen.findByText("Ads, twice");
    expect(sent.map((s) => (s as unknown[])[2])).toEqual([
      { reason: "Spam links!", baseReason: "Spam links" },
      { reason: "Ads, twice", baseReason: "Ads" },
    ]);
  });

  it("loads the case again when the answer was lost", async () => {
    const { user, got } = setup(casePage, [apiError(503, "timeout", "Timed out.")]);
    await user.click(await screen.findByRole("button", { name: "Edit reason" }));
    const dialog = await screen.findByRole("alertdialog");
    await user.type(within(dialog).getByRole("textbox"), "!");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));
    await within(dialog).findByText("Timed out.");
    await waitFor(() => expect(got.filter((p) => p === caseApi)).toHaveLength(2));
  });
});
