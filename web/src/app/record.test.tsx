import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import * as autoresp from "@/sections/autoresp/fixtures";
import { capManage as capRules, rulesPath } from "@/sections/autoresp/model";
import { section as autorespSection } from "@/sections/autoresp/routes";
import * as botmsg from "@/sections/botmsg/fixtures";
import { section as botmsgSection } from "@/sections/botmsg/routes";
import * as sticky from "@/sections/sticky/fixtures";
import { capManage as capStickies } from "@/sections/sticky/model";
import { section as stickySection } from "@/sections/sticky/routes";
import * as tags from "@/sections/tags/fixtures";
import { tagsQuery } from "@/sections/tags/model";
import { section as tagsSection } from "@/sections/tags/routes";
import {
  answering,
  apiError,
  deferred,
  dropFocus,
  me,
  refetched,
  renderApp,
  settled,
} from "@/test/app";
import { ApiError, CodeNetwork } from "./api";
import { meKey } from "./query";
import type { Section } from "./sections";

// What the pages of a tag, an auto response, a sticky and a bot message have in common: loading, not found, deletion,
// what was typed when a save fails or the record is gone, and what a change does to the list and the page seen
// before. Each one's own fields are tested in its section.

const later = "2026-12-12T00:00:00Z";

const tag = tags.tag({ aliases: [], content: "Read first" });
const tagRow = tags.row({ aliases: [], preview: "Read first" });

interface Kind {
  readonly section: Section;
  readonly title: string;
  /** What its deletion asks. */
  readonly asks: string;
  readonly back: string;
  readonly list: string;
  readonly page: string;
  /** An address no record can have. */
  readonly bad: string;
  /** The record's path in the API. */
  readonly path: string;
  readonly stored: { readonly updatedAt: string };
  /** The field the tests type in, and what it holds. */
  readonly field: string;
  readonly value: string;
  /** Its name in a refusal. */
  readonly refused: string;
  /** Whether Edit opens the form. */
  readonly edit?: boolean;
  /** What a save sends once "!" was typed. */
  readonly sent: unknown;
  /** The list's path in the API. */
  readonly rows: string;
  /** The record with another value in its field, and its row, which shows that too. */
  readonly as: (value: string, updatedAt: string) => unknown;
  readonly row: (value: string) => unknown;
  /** What its page says once it is deleted elsewhere; "Deleted" for none. */
  readonly gone?: string;
  /** Its switch in the list, the record and the row once that is off. */
  readonly off?: { readonly name: string; readonly record: unknown; readonly row: unknown };
}

const rule = autoresp.rule();
const post = sticky.sticky();
const message = botmsg.message();
const kinds: Record<string, Kind> = {
  "a tag": {
    section: tagsSection,
    title: "faq",
    asks: "Delete faq?",
    back: "Tags",
    list: "/m/tags/list",
    page: "/m/tags/5",
    bad: "/m/tags/05",
    path: "/api/m/tags/tags/5",
    stored: tag,
    field: "Text",
    value: tag.content,
    refused: "content",
    edit: true,
    sent: {
      content: "Read first!",
      allowedRoles: [],
      deleteCall: false,
      baseUpdatedAt: tag.updatedAt,
    },
    rows: tagsQuery(""),
    as: (content, updatedAt) => ({ ...tag, content, updatedAt }),
    row: (preview) => ({ ...tagRow, preview }),
  },
  "an auto response": {
    section: autorespSection,
    title: "install",
    asks: "Delete install?",
    back: "Auto responses",
    list: "/m/autoresp/rules",
    page: "/m/autoresp/5",
    bad: "/m/autoresp/05",
    path: `${autoresp.base}/rules/5`,
    stored: rule,
    field: "Name",
    value: rule.name,
    refused: "name",
    sent: { rule: autoresp.input({ name: "install!" }), baseUpdatedAt: rule.updatedAt },
    rows: rulesPath(),
    as: (name, updatedAt) => autoresp.rule({ name, updatedAt }),
    row: (name) => autoresp.row({ name }),
    off: {
      name: "Enable install",
      record: autoresp.rule({ enabled: false, updatedAt: later }),
      row: autoresp.row({ enabled: false, updatedAt: later }),
    },
  },
  "a sticky message": {
    section: stickySection,
    title: "#rules",
    asks: "Delete sticky in #rules?",
    back: "Sticky messages",
    list: "/m/sticky/list",
    page: `/m/sticky/${sticky.rules}`,
    bad: "/m/sticky/rules",
    path: `${sticky.list}/${sticky.rules}`,
    stored: post,
    field: "Title",
    value: "Read first",
    refused: "embed",
    sent: {
      sticky: { ...post.input, embed: { ...post.input.embed, title: "Read first!" } },
      baseUpdatedAt: post.updatedAt,
    },
    rows: sticky.list,
    as: (title, updatedAt) => ({
      ...post,
      input: { ...post.input, embed: { ...post.input.embed, title } },
      updatedAt,
    }),
    row: (title) => sticky.row({ title }),
    off: {
      name: "Enable #rules",
      record: { ...post, input: { ...post.input, enabled: false }, updatedAt: later },
      row: sticky.row({ enabled: false, updatedAt: later }),
    },
  },
  "a bot message": {
    section: botmsgSection,
    title: "#rules",
    asks: "Delete message in #rules?",
    back: "Bot messages",
    list: "/m/botmsg/sent",
    page: botmsg.page,
    bad: "/m/botmsg/x",
    path: botmsg.one,
    stored: message,
    field: "Title",
    value: "Read first",
    refused: "embed",
    sent: {
      message: { content: "", embed: { ...message.input.embed, title: "Read first!" } },
      baseUpdatedAt: message.updatedAt,
    },
    rows: botmsg.list,
    as: (title, updatedAt) =>
      botmsg.message({
        input: { content: "", embed: { ...message.input.embed, title } },
        updatedAt,
      }),
    row: (title) => botmsg.row({ title }),
    gone: "Deleted in Discord.",
  },
};

/** Opens a record's page, or `path`: `gets` answers the record's path and its list's, `answer` every
 * change; both recorded. */
function open(
  kind: Kind,
  stored: unknown,
  answer: () => unknown = () => new Error("unexpected"),
  path = kind.page,
) {
  const gets = { stored, asked: 0, rows: [kind.row(kind.value)] };
  const lists: Record<string, unknown> = {
    [`${autoresp.base}/channels`]: autoresp.channels,
    [`${autoresp.base}/roles`]: autoresp.roles,
    [`${autoresp.base}/image-reader`]: { state: "running" },
    [`${sticky.base}/channels`]: sticky.channels,
    [`${botmsg.base}/channels`]: botmsg.channels,
    "/api/m/tags/roles": { roles: [] },
  };
  const viewer = me({
    sections: [{ name: kind.section.name, title: kind.back, cap: "dashboard.use" }],
  });
  /** What /api/me says: the viewer's rights, and whether the feature is On. */
  const session = { caps: [...viewer.caps, capRules, capStickies], on: true };
  const { api, sent } = answering(
    () => ({
      ...viewer,
      caps: session.caps,
      ...(!session.on && { sections: [], features: [] }),
    }),
    (path) => {
      if (path === kind.path) {
        gets.asked++;
        return gets.stored;
      }
      // Every other read is a list: empty, the pickers' aside.
      return path === kind.rows
        ? { items: gets.rows, next: "", people: {} }
        : (lists[path] ?? { items: [], next: "", people: {} });
    },
    answer,
  );
  const app = renderApp(api, { path, sections: [kind.section] });
  /** Reads /api/me again with `change`. */
  const becomes = async (change: Partial<typeof session>) => {
    Object.assign(session, change);
    await refetched(app.queryClient, meKey);
  };
  return { ...app, gets, sent, becomes };
}

type Opened = ReturnType<typeof open>;

/** The form with "!" typed in its field. */
async function typed(kind: Kind, { user }: Opened) {
  if (kind.edit === true) {
    await user.click(await screen.findByRole("button", { name: "Edit" }));
  }
  await user.type(await screen.findByRole("textbox", { name: kind.field }), "!");
}

const box = (kind: Kind) => screen.getByRole<HTMLInputElement>("textbox", { name: kind.field });
const save = () => screen.getByRole<HTMLButtonElement>("button", { name: "Save" });
const main = () => within(screen.getByRole("main"));

describe.each(Object.entries(kinds))("the page of %s", (_, kind) => {
  it("says it loads, then shows the record under a link back to the list", async () => {
    const answer = deferred<unknown>();
    open(kind, answer.promise);
    await screen.findByRole("main");
    const status = await main().findByText("Loading");
    expect(main().queryByRole("heading", { level: 1 })).toBeNull();
    answer.resolve(kind.stored);
    await screen.findByRole("heading", { level: 1, name: kind.title });
    expect(status.isConnected).toBe(false);
    const back = main().getByRole("link", { name: kind.back });
    expect(back.getAttribute("href")).toBe(kind.list);
  });

  it("says Not found for an address no record has, and asks nothing", async () => {
    const { gets } = open({ ...kind, page: kind.bad }, kind.stored);
    await screen.findByRole("heading", { level: 1, name: "Not found" });
    expect(main().getByRole("link", { name: kind.back }).getAttribute("href")).toBe(kind.list);
    expect(gets.asked).toBe(0);
  });

  it("says Not found for a record that isn't there", async () => {
    open(kind, apiError(404, "not_found"));
    await screen.findByRole("heading", { level: 1, name: "Not found" });
    expect(main().getByRole("link", { name: kind.back }).getAttribute("href")).toBe(kind.list);
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("offers a retry when the first read fails", async () => {
    const { gets, user } = open(kind, apiError(500, "internal", "Internal error."));
    await screen.findByText("Internal error.");
    gets.stored = kind.stored;
    await user.click(screen.getByRole("button", { name: "Retry" }));
    await screen.findByRole("heading", { level: 1, name: kind.title });
  });

  it("goes to Not found when it is deleted elsewhere with nothing typed", async () => {
    const { gets, queryClient } = open(kind, kind.stored);
    await screen.findByRole("heading", { level: 1, name: kind.title });
    gets.stored = apiError(404, "not_found");
    await refetched(queryClient);
    await screen.findByRole("heading", { level: 1, name: "Not found" });
    expect(screen.queryByRole("textbox", { name: kind.field })).toBeNull();
  });

  it("keeps what was typed when it is deleted elsewhere", async () => {
    const app = open(kind, kind.stored);
    await typed(kind, app);
    app.gets.stored = apiError(404, "not_found");
    await refetched(app.queryClient);
    expect((await screen.findByRole("alert")).textContent).toBe(kind.gone ?? "Deleted");
    expect(box(kind).value).toBe(`${kind.value}!`);
    expect(save().disabled).toBe(true);
  });

  it("keeps what was typed when someone else saves it, until it is reloaded", async () => {
    const app = open(kind, kind.stored);
    await typed(kind, app);
    app.gets.stored = kind.as("Theirs", later);
    await refetched(app.queryClient);
    const alert = await screen.findByRole("alert");
    expect(within(alert).getByText("Changed elsewhere")).toBeDefined();
    expect(within(alert).getByText("Rowan")).toBeDefined();
    expect(box(kind).value).toBe(`${kind.value}!`);
    expect(save().disabled).toBe(true);
    await app.user.click(within(alert).getByRole("button", { name: "Discard and reload" }));
    expect(box(kind).value).toBe("Theirs");
    expect(screen.queryByRole("alert")).toBeNull();
    expect(app.sent).toEqual([]);
  });

  it("keeps what was typed when a later read fails, and saves it", async () => {
    const app = open(kind, kind.stored, () => kind.as(`${kind.value}!`, later));
    await typed(kind, app);
    app.gets.stored = new Error("offline");
    await refetched(app.queryClient);
    expect(box(kind).value).toBe(`${kind.value}!`);
    await app.user.click(save());
    await waitFor(() =>
      expect(app.sent).toEqual([{ method: "PATCH", path: kind.path, body: kind.sent }]),
    );
  });

  it.each([
    ["the server fails", apiError(500, "internal", "Internal error."), "Internal error."],
    ["it can't be reached", apiError(0, CodeNetwork, ""), "Server unreachable"],
    ["it is refused", apiError(409, "refused", "Limit reached."), "Limit reached."],
  ])("keeps what was typed when %s, and sends it again", async (_why, refusal, says) => {
    const answers: unknown[] = [refusal, { ...kind.stored, updatedAt: later }];
    const app = open(kind, kind.stored, () => answers.shift());
    await typed(kind, app);
    await app.user.click(save());
    expect((await screen.findByRole("alert")).textContent).toContain(says);
    expect(box(kind).value).toBe(`${kind.value}!`);
    await app.user.click(save());
    await waitFor(() => expect(app.sent).toHaveLength(2));
    const request = { method: "PATCH", path: kind.path, body: kind.sent };
    expect(app.sent).toEqual([request, request]);
  });

  it("keeps what was typed when a save finds it deleted", async () => {
    const app = open(kind, kind.stored, () => {
      app.gets.stored = apiError(404, "not_found");
      return apiError(404, "not_found", "Not found.");
    });
    await typed(kind, app);
    await app.user.click(save());
    await screen.findByText(kind.gone ?? "Deleted");
    expect(box(kind).value).toBe(`${kind.value}!`);
    expect(save().disabled).toBe(true);
  });

  it("stays when its deletion is refused, and says why", async () => {
    const { user, router, sent } = open(kind, kind.stored, () =>
      apiError(503, "unavailable", "Try again shortly."),
    );
    await user.click(await screen.findByRole("button", { name: "Delete" }));
    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));
    await screen.findByText("Try again shortly.");
    expect(router.state.location.pathname).toBe(kind.page);
    expect(sent).toEqual([{ method: "DELETE", path: kind.path, body: undefined }]);
    await waitFor(() =>
      expect(document.activeElement).toBe(screen.getByRole("button", { name: "Delete" })),
    );
  });

  it("leaves for the list once deleted, and Back doesn't return to it", async () => {
    const { user, router, sent } = open(kind, kind.stored, () => ({}));
    await user.click(await screen.findByRole("button", { name: "Delete" }));
    const dialog = await screen.findByRole("alertdialog", { name: kind.asks });
    expect(sent).toEqual([]);
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(router.state.location.pathname).toBe(kind.list));
    expect(router.state.historyAction).toBe("REPLACE");
    expect(sent).toEqual([{ method: "DELETE", path: kind.path, body: undefined }]);
    await waitFor(() => expect(document.activeElement?.textContent).toBe(kind.back));
  });

  it("sends one save for two clicks before Save is off", async () => {
    const app = open(kind, kind.stored, () => deferred<unknown>().promise);
    await typed(kind, app);
    act(() => {
      save().click();
      save().click();
    });
    await settled();
    expect(app.sent).toHaveLength(1);
  });

  describe("opened from its list", () => {
    /** The list, then the record's page. */
    async function fromList(answer: () => unknown) {
      const app = open(kind, kind.stored, answer, kind.list);
      await screen.findByRole("main");
      await app.user.click(await main().findByRole("link", { name: kind.title }));
      await screen.findByRole("heading", { level: 1, name: kind.title });
      return app;
    }
    /** Back on the list, through the page's link unless the change went there. */
    async function toList(app: Opened) {
      if (app.router.state.location.pathname !== kind.list) {
        await app.user.click(main().getByRole("link", { name: kind.back }));
      }
      await waitFor(() => expect(app.router.state.location.pathname).toBe(kind.list));
    }
    /** Shows its field again, as it is now. */
    async function shown(app: Opened) {
      await act(() => app.router.navigate(kind.page));
      if (kind.edit === true) {
        await app.user.click(await screen.findByRole("button", { name: "Edit" }));
      }
      return (await screen.findByRole<HTMLInputElement>("textbox", { name: kind.field })).value;
    }

    it("shows a save in the list", async () => {
      const app = await fromList(() => {
        app.gets.rows = [kind.row(`${kind.value}!`)];
        return kind.as(`${kind.value}!`, later);
      });
      await typed(kind, app);
      await app.user.click(save());
      await waitFor(() => expect(screen.queryByRole("button", { name: "Save" })).toBeNull());
      await toList(app);
      expect(await main().findByText(`${kind.value}!`)).toBeDefined();
      expect(main().queryByText(kind.value)).toBeNull();
    });

    it("keeps a newer version read while the save was under way", async () => {
      const answer = deferred<unknown>();
      const app = await fromList(() => answer.promise);
      await typed(kind, app);
      await app.user.click(save());
      app.gets.stored = kind.as("Theirs", "2026-12-13T00:00:00Z");
      await refetched(app.queryClient);
      answer.resolve(kind.as(`${kind.value}!`, later));
      await waitFor(() => expect(screen.queryByRole("button", { name: "Save" })).toBeNull());
      await toList(app);
      expect(await shown(app)).toBe("Theirs");
    });

    it("isn't put back by a read from before the save, answered after it", async () => {
      const app = await fromList(() => kind.as("Mine", later));
      await typed(kind, app);
      const late = deferred<unknown>();
      app.gets.stored = late.promise;
      void app.queryClient.refetchQueries();
      await app.user.click(save());
      await waitFor(() => expect(screen.queryByRole("button", { name: "Save" })).toBeNull());
      late.resolve(kind.stored);
      await settled();
      await toList(app);
      app.gets.stored = deferred<unknown>().promise;
      expect(await shown(app)).toBe("Mine");
    });

    it("can't be deleted twice, and leaves neither its row nor its page", async () => {
      const answer = deferred<unknown>();
      const app = await fromList(() => answer.promise);
      const remove = () => screen.getByRole<HTMLButtonElement>("button", { name: "Delete" });
      await app.user.click(remove());
      const dialog = await screen.findByRole("alertdialog");
      await app.user.click(within(dialog).getByRole("button", { name: "Delete" }));
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
      await settled();
      expect(remove().disabled).toBe(true);
      app.gets.rows = [];
      app.gets.stored = apiError(404, "not_found");
      answer.resolve({});
      await toList(app);
      await settled();
      expect(main().queryByRole("link", { name: kind.title })).toBeNull();
      await act(() => app.router.navigate(kind.page));
      await screen.findByRole("heading", { level: 1, name: "Not found" });
    });
  });

  describe("after a refused save gives the focus", () => {
    const refusal = (field: string) =>
      new ApiError(422, {
        code: "validation",
        message: "Refused.",
        fields: [{ field, code: "x", message: "Refused." }],
      });
    /** Answers a save, sent with a click, only once its form is disabled, as a server does. */
    async function refused(
      answer: ApiError,
      app: Opened,
      first: { resolve: (v: unknown) => void },
    ) {
      await typed(kind, app);
      await app.user.click(save());
      await waitFor(() => expect(box(kind).matches(":disabled")).toBe(true));
      dropFocus();
      first.resolve(answer);
    }
    const start = () => {
      const first = deferred<unknown>();
      const app = open(kind, kind.stored, () =>
        first.promise.then((v) => (v instanceof Error ? Promise.reject(v) : v)),
      );
      return { app, first };
    };

    it("to the refused field", async () => {
      const { app, first } = start();
      await refused(refusal(kind.refused), app, first);
      await screen.findByText("Refused.");
      await waitFor(() => expect(document.activeElement).toBe(box(kind)));
    });

    it("back to Save when it names no field", async () => {
      const { app, first } = start();
      await refused(apiError(503, "unavailable", "Try again shortly."), app, first);
      await screen.findByText("Try again shortly.");
      await waitFor(() => expect(document.activeElement).toBe(save()));
    });

    it("to the notice that it changed elsewhere, then to Save once it is reloaded", async () => {
      const { app, first } = start();
      await refused(apiError(409, "conflict", "Changed."), app, first);
      const notice = await screen.findByRole("alert");
      await waitFor(() => expect(document.activeElement).toBe(notice));
      expect(notice.textContent).toContain("Changed elsewhere");
      expect(box(kind).value).toBe(`${kind.value}!`);
      await app.user.tab();
      expect(document.activeElement?.textContent).toBe("Discard and reload");
      app.gets.stored = { ...kind.stored, updatedAt: later };
      await app.user.keyboard("{Enter}");
      await waitFor(() => expect(box(kind).value).toBe(kind.value));
      await waitFor(() => expect(document.activeElement).toBe(save()));
    });

    it("to the notice that it was deleted", async () => {
      const { app, first } = start();
      app.gets.stored = kind.stored;
      const answer = apiError(404, "not_found", "Not found.");
      await typed(kind, app);
      app.gets.stored = answer;
      await app.user.click(save());
      first.resolve(answer);
      const notice = await screen.findByText(kind.gone ?? "Deleted");
      await waitFor(() => expect(document.activeElement).toBe(notice.closest("[role=alert]")));
    });

    it("nowhere when the viewer went elsewhere meanwhile", async () => {
      const { app, first } = start();
      await typed(kind, app);
      await app.user.click(save());
      const elsewhere = main().getByRole("link", { name: kind.back });
      act(() => elsewhere.focus());
      first.resolve(refusal(kind.refused));
      await screen.findByText("Refused.");
      await settled();
      expect(document.activeElement).toBe(elsewhere);
    });
  });
});

const managed = [
  ["auto response", "an auto response", "/m/autoresp/new", "Name"],
  ["sticky message", "a sticky message", "/m/sticky/new", "Title"],
] as const;

describe.each(managed)("without the right to change a %s any more", (_, name, path, field) => {
  const kind = kinds[name] as Kind;
  const none = { caps: ["dashboard.use", "dashboard.audit"] };

  it.each([
    ["a new one", path, field],
    ["a stored one", kind.page, kind.field],
  ])("%s keeps what was typed, says why it can't be saved, and can be left", async (...of) => {
    const [, page, label] = of;
    const app = open(kind, kind.stored, undefined, page);
    const input = await screen.findByRole<HTMLInputElement>("textbox", { name: label });
    await app.user.type(input, "!");
    await app.becomes(none);
    expect(at(app)).toBe(page);
    expect(input.isConnected && input.value.endsWith("!")).toBe(true);
    expect(main().getByText("Read-only")).toBeDefined();
    expect(main().queryByRole("button", { name: /Save|Create/ })).toBeNull();
    await act(async () => app.router.navigate("/audit"));
    const dialog = within(await asked());
    expect(dialog.getByText("Read-only")).toBeDefined();
    expect(dialog.getByRole<HTMLButtonElement>("button", { name: "Save" }).disabled).toBe(true);
    await press(app, "Stay");
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await act(async () => app.router.navigate("/audit"));
    await press(app, "Discard");
    await waitFor(() => expect(at(app)).toBe("/audit"));
    await settled();
    expect(at(app)).toBe("/audit");
    expect(app.sent).toEqual([]);
  });

  it("a new one with nothing typed opens the list", async () => {
    const app = open(kind, kind.stored, undefined, path);
    await screen.findByRole("textbox", { name: field });
    await app.becomes(none);
    await waitFor(() => expect(at(app)).toBe(kind.list));
  });
});

describe("a feature switched Off by someone else", () => {
  it.each(Object.values(kinds).map((kind) => [kind.section.name, kind] as const))(
    "keeps what is typed on a page of %s until it is discarded",
    async (_, kind) => {
      const app = open(kind, kind.stored);
      await typed(kind, app);
      await app.becomes({ on: false });
      expect(box(kind).value).toBe(`${kind.value}!`);
      await act(async () => app.router.navigate("/audit"));
      await press(app, "Discard");
      await waitFor(() => expect(at(app)).toBe("/audit"));
    },
  );

  it.each(Object.values(kinds).map((kind) => [kind.section.name, kind] as const))(
    "closes a page of %s with nothing typed",
    async (_, kind) => {
      const app = open(kind, kind.stored);
      await screen.findByRole("heading", { level: 1, name: kind.title });
      await app.becomes({ on: false });
      await waitFor(() =>
        expect(screen.queryByRole("heading", { level: 1, name: kind.title })).toBeNull(),
      );
    },
  );
});

const switched = Object.entries(kinds).flatMap(([name, kind]) =>
  kind.off === undefined ? [] : [[name, kind, kind.off] as const],
);

describe.each(switched)("the switch of %s", (_, kind, off) => {
  it("shows in the list at once, and on the page seen before", async () => {
    const answer = deferred<unknown>();
    const app = open(kind, kind.stored, () => answer.promise);
    await screen.findByRole("heading", { level: 1, name: kind.title });
    await app.user.click(main().getByRole("link", { name: kind.back }));
    const toggle = await screen.findByRole("switch", { name: off.name });
    expect(toggle.getAttribute("aria-checked")).toBe("true");
    await app.user.click(toggle);
    await waitFor(() => expect(toggle.getAttribute("aria-checked")).toBe("false"));
    app.gets.rows = [off.row];
    answer.resolve(off.record);
    await waitFor(() => expect(toggle.matches(":disabled")).toBe(false));
    expect(toggle.getAttribute("aria-checked")).toBe("false");
    await app.user.click(main().getByRole("link", { name: kind.title }));
    const enabled = await screen.findByRole("checkbox", { name: "Enabled" });
    expect(enabled.getAttribute("aria-checked")).toBe("false");
    const body = { enabled: false, baseUpdatedAt: kind.stored.updatedAt };
    expect(app.sent).toEqual([{ method: "PATCH", path: `${kind.path}/enabled`, body }]);
  });

  it("says why it is refused, and shows the row as it is now", async () => {
    const app = open(
      kind,
      kind.stored,
      () => {
        app.gets.rows = [kind.row("Theirs")];
        return apiError(409, "conflict", "Changed since you opened it.");
      },
      kind.list,
    );
    const toggle = await screen.findByRole("switch");
    await app.user.click(toggle);
    await screen.findByText("Changed since you opened it.");
    await screen.findByText("Theirs");
    expect(screen.getByRole("switch").getAttribute("aria-checked")).toBe("true");
  });
});

const asked = () => screen.findByRole("alertdialog", { name: "Unsaved changes" });
const press = async ({ user }: Opened, name: string) =>
  user.click(within(await asked()).getByRole("button", { name }));
const at = ({ router }: Opened) => router.state.location.pathname;
/** Follows the link back to the list. */
const toBack = (kind: Kind, { user }: Opened) =>
  user.click(main().getByRole("link", { name: kind.back }));
/** Whether closing or reloading the tab asks. */
const unloadAsks = () => {
  const e = new Event("beforeunload", { cancelable: true });
  window.dispatchEvent(e);
  return e.defaultPrevented;
};

describe.each(Object.entries(kinds))("leaving the page of %s", (_, kind) => {
  /** The page with "!" typed in its field, and the list asked for. */
  async function leaving(answer?: () => unknown) {
    const app = open(kind, kind.stored, answer);
    await typed(kind, app);
    await toBack(kind, app);
    await asked();
    return app;
  }

  it("asks with something typed: Stay keeps it, Discard goes on without it", async () => {
    const app = await leaving();
    expect(at(app)).toBe(kind.page);
    await press(app, "Stay");
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(at(app)).toBe(kind.page);
    expect(box(kind).value).toBe(`${kind.value}!`);
    await waitFor(() =>
      expect(document.activeElement).toBe(main().getByRole("link", { name: kind.back })),
    );
    await toBack(kind, app);
    await press(app, "Discard");
    await waitFor(() => expect(at(app)).toBe(kind.list));
    expect(app.sent).toEqual([]);
  });

  it("saves, then goes where the viewer was going", async () => {
    const answer = deferred<unknown>();
    const app = open(kind, kind.stored, () => answer.promise);
    await typed(kind, app);
    await act(async () => app.router.navigate("/audit"));
    await press(app, "Save");
    expect(app.sent).toEqual([{ method: "PATCH", path: kind.path, body: kind.sent }]);
    expect(at(app)).toBe(kind.page);
    expect(within(await asked()).getByRole("button", { name: "Saving" })).toBeDefined();
    answer.resolve(kind.as(`${kind.value}!`, later));
    await waitFor(() => expect(at(app)).toBe("/audit"));
    await settled();
    expect(at(app)).toBe("/audit");
  });

  it("stays when that save is refused, at what was refused", async () => {
    const app = await leaving(
      () =>
        new ApiError(422, {
          code: "validation",
          message: "Refused.",
          fields: [{ field: kind.refused, code: "x", message: "Refused." }],
        }),
    );
    await press(app, "Save");
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(at(app)).toBe(kind.page);
    expect(box(kind).value).toBe(`${kind.value}!`);
    await waitFor(() => expect(document.activeElement).toBe(box(kind)));
    await toBack(kind, app);
    await asked();
  });

  it("asks before the browser's Back, and goes there after Discard", async () => {
    const app = open(kind, kind.stored, undefined, kind.list);
    await screen.findByRole("main");
    await app.user.click(await main().findByRole("link", { name: kind.title }));
    await typed(kind, app);
    await act(() => app.router.navigate(-1));
    await asked();
    expect(at(app)).toBe(kind.page);
    await press(app, "Discard");
    await waitFor(() => expect(at(app)).toBe(kind.list));
  });

  it("asks before the tab closes and before signing out", async () => {
    const app = open(kind, kind.stored);
    await screen.findByRole("heading", { level: 1, name: kind.title });
    expect(unloadAsks()).toBe(false);
    await typed(kind, app);
    expect(unloadAsks()).toBe(true);
    await app.user.click(screen.getByRole("button", { name: "Sign out" }));
    await press(app, "Discard");
    await screen.findByRole("link", { name: "Sign in with Discord" });
  });

  it("doesn't ask with nothing changed, nor with a change taken back", async () => {
    const app = open(kind, kind.stored);
    await typed(kind, app);
    await app.user.type(box(kind), "{Backspace}");
    expect(box(kind).value).toBe(kind.value);
    expect(unloadAsks()).toBe(false);
    await toBack(kind, app);
    await waitFor(() => expect(at(app)).toBe(kind.list));
    await act(() => app.router.navigate(kind.page));
    await screen.findByRole("heading", { level: 1, name: kind.title });
    await toBack(kind, app);
    await waitFor(() => expect(at(app)).toBe(kind.list));
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  it("doesn't ask after a save", async () => {
    const app = open(kind, kind.stored, () => kind.as(`${kind.value}!`, later));
    await typed(kind, app);
    await app.user.click(save());
    await waitFor(() => expect(screen.queryByRole("button", { name: "Save" })).toBeNull());
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(unloadAsks()).toBe(false);
    if (at(app) !== kind.list) {
      await toBack(kind, app);
    }
    await waitFor(() => expect(at(app)).toBe(kind.list));
  });

  it("doesn't ask after a deletion with something typed", async () => {
    const app = open(kind, kind.stored, () => ({}));
    await typed(kind, app);
    await app.user.click(screen.getByRole("button", { name: "Delete" }));
    const dialog = await screen.findByRole("alertdialog");
    await app.user.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(at(app)).toBe(kind.list));
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  it("goes where the viewer was going once a deletion under way is done", async () => {
    const answer = deferred<unknown>();
    const app = open(kind, kind.stored, () => answer.promise);
    await typed(kind, app);
    await app.user.click(screen.getByRole("button", { name: "Delete" }));
    const dialog = await screen.findByRole("alertdialog");
    await app.user.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await act(async () => app.router.navigate("/audit"));
    await asked();
    answer.resolve({});
    await waitFor(() => expect(at(app)).toBe("/audit"));
  });

  it.each([
    ["changed", { ...kind.stored, updatedAt: later }, "Changed elsewhere"],
    ["deleted", apiError(404, "not_found"), "Deleted"],
  ])("can only discard once it was %s elsewhere", async (_how, now, says) => {
    const app = open(kind, kind.stored);
    await typed(kind, app);
    app.gets.stored = now;
    await refetched(app.queryClient);
    await toBack(kind, app);
    const dialog = within(await asked());
    expect(dialog.getByText(says)).toBeDefined();
    expect(dialog.getByRole<HTMLButtonElement>("button", { name: "Save" }).disabled).toBe(true);
    await press(app, "Discard");
    await waitFor(() => expect(at(app)).toBe(kind.list));
    expect(app.sent).toEqual([]);
  });

  it("asks after a stale save", async () => {
    const app = open(kind, kind.stored, () => {
      app.gets.stored = { ...kind.stored, updatedAt: later };
      return apiError(409, "conflict", "Changed.");
    });
    await typed(kind, app);
    await app.user.click(save());
    await screen.findByText("Changed elsewhere");
    await toBack(kind, app);
    await asked();
    expect(at(app)).toBe(kind.page);
  });
});

describe.each([
  ["tag", kinds["a tag"], "/m/tags/new", "Name"],
  ["auto response", kinds["an auto response"], "/m/autoresp/new", "Name"],
  ["sticky message", kinds["a sticky message"], "/m/sticky/new", "Title"],
  ["bot message", kinds["a bot message"], "/m/botmsg/new", "Title"],
] as const)("leaving a new %s", (_, kind, path, field) => {
  if (kind === undefined) {
    throw new Error("no such kind");
  }

  it("asks once something is typed, and not with it taken back", async () => {
    const app = open(kind, kind.stored, undefined, path);
    const input = await screen.findByRole("textbox", { name: field });
    expect(unloadAsks()).toBe(false);
    await app.user.type(input, "a");
    await toBack(kind, app);
    // It can't be saved as it is.
    const dialog = within(await asked());
    expect(dialog.getByRole<HTMLButtonElement>("button", { name: "Save" }).disabled).toBe(true);
    await press(app, "Stay");
    await app.user.type(input, "{Backspace}");
    await toBack(kind, app);
    await waitFor(() => expect(at(app)).toBe(kind.list));
  });
});
