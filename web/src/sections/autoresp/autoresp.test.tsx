import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { EditRule, RuleRow } from "@/api/gen/autoresp";
import { apiError, deferred, refetched, renderApp, settled } from "@/test/app";
import {
  base,
  deletedRole,
  general,
  helpers,
  input,
  refusal,
  row,
  rule,
  rules,
  rulesApi,
  support,
  test,
  tested,
  updated,
} from "./fixtures";
import { section } from "./routes";

function render(api: ReturnType<typeof rulesApi>["api"], path = "/m/autoresp") {
  return renderApp(api, { path, sections: [section] });
}

const list = `${base}/rules`;

describe("rule list", () => {
  it("lists rules: name, match type, uses, pattern, response; Load more sends before", async () => {
    const { api, calls } = rulesApi({
      [list]: rules([row(), row({ id: 6, name: "hi", matchType: "starts_with" })], "c1"),
      [`${list}?before=c1`]: rules([row({ id: 7, name: "zeta" })]),
    });
    const { user } = render(api);
    const link = await screen.findByRole("link", { name: "install" });
    expect(link.getAttribute("href")).toBe("/m/autoresp/5");
    expect(link.closest("li")?.textContent).toBe(
      "installRegexUses: 1,234install (?P<app>\\w+)See the guide",
    );
    expect(screen.getByText("Starts with")).toBeDefined();
    expect(screen.getByRole("link", { name: "New rule" }).getAttribute("href")).toBe(
      "/m/autoresp/new",
    );
    await user.click(screen.getByRole("button", { name: "Load more" }));
    await screen.findByRole("link", { name: "zeta" });
    expect(calls).toEqual([list, `${list}?before=c1`]);
  });

  it("names the roles a rule is not for, a deleted one too", async () => {
    const { api, calls } = rulesApi({
      [list]: rules([row({ notForRoles: [helpers, deletedRole] }), row({ id: 6, name: "hi" })]),
    });
    render(api);
    await screen.findByText("Deleted role");
    const names = screen.getAllByRole("list", { name: "Not for roles" });
    expect(names.map((l) => [...l.children].map((c) => c.textContent))).toEqual([
      ["Volunteers", "Deleted role"],
    ]);
    expect(calls.filter((c) => c === `${base}/roles`)).toHaveLength(1);
  });

  it("searches", async () => {
    const { api } = rulesApi({ [list]: rules([row()]), [`${list}?q=nope`]: rules([]) });
    const { user, router } = render(api);
    await user.type(await screen.findByRole("searchbox", { name: "Search" }), "nope{Enter}");
    await screen.findByText("No results.");
    expect(router.state.location.search).toBe("?q=nope");
  });

  it("switches a rule from the version it shows, then reads the list again", async () => {
    const gets: Record<string, unknown> = { [list]: rules([row()]) };
    const { api, sent, calls } = rulesApi(gets, () => {
      gets[list] = rules([row({ enabled: false })]);
      return rule({ enabled: false });
    });
    const { user } = render(api);
    const toggle = await screen.findByRole("switch", { name: "Enable install" });
    expect(toggle.getAttribute("aria-checked")).toBe("true");
    await user.click(toggle);
    await waitFor(() => expect(calls).toHaveLength(2));
    await waitFor(() => expect(toggle.getAttribute("aria-checked")).toBe("false"));
    expect(sent).toEqual([
      {
        method: "PATCH",
        path: `${list}/5/enabled`,
        body: { enabled: false, baseUpdatedAt: updated },
      },
    ]);
  });

  it("shows a refused switch and the rule as it is now", async () => {
    const { api, calls } = rulesApi({ [list]: rules([row()]) }, () =>
      apiError(409, "conflict", "Rule changed since you opened it."),
    );
    const { user } = render(api);
    const toggle = await screen.findByRole("switch");
    await user.click(toggle);
    await screen.findByText("Rule changed since you opened it.");
    await waitFor(() => expect(calls).toHaveLength(2));
    expect(toggle.getAttribute("aria-checked")).toBe("true");
  });

  it("offers no change without autoresp.manage", async () => {
    const { api } = rulesApi(
      { [list]: rules([row(), row({ id: 6, name: "old", enabled: false })]) },
      undefined,
      false,
    );
    render(api);
    const old = await screen.findByRole("link", { name: "old" });
    expect(within(old.closest("li") as HTMLElement).getByText("Off")).toBeDefined();
    expect(screen.queryByRole("switch")).toBeNull();
    expect(screen.queryByRole("link", { name: "New rule" })).toBeNull();
  });
});

describe("rule form", () => {
  it("creates a rule with every field and opens the list", async () => {
    const { api, sent } = rulesApi({ [list]: rules([row()]) }, () => rule());
    const { user, router } = render(api, "/m/autoresp/new");
    const create = await screen.findByRole("button", { name: "Create" });
    expect(create.hasAttribute("disabled")).toBe(true);
    await user.type(screen.getByRole("textbox", { name: "Name" }), " greet ");
    await user.selectOptions(screen.getByRole("combobox", { name: "Match type" }), "Word");
    await user.type(screen.getByRole("textbox", { name: "Pattern" }), "hello");
    await user.click(screen.getByRole("checkbox", { name: "Ignore case" }));
    await user.type(screen.getByRole("textbox", { name: "Response" }), "Hi {{user}");
    const only = screen.getByRole("group", { name: "Only in" });
    await user.click(within(only).getByRole("button", { name: "Add channel" }));
    await user.click(await screen.findByRole("option", { name: "support" }));
    await user.keyboard("{Escape}");
    const not = screen.getByRole("group", { name: "Not in" });
    await user.click(within(not).getByRole("button", { name: "Add channel" }));
    await user.click(await screen.findByRole("option", { name: "general" }));
    await user.keyboard("{Escape}");
    const roles = screen.getByRole("group", { name: "Not for roles" });
    await user.click(within(roles).getByRole("button", { name: "Add role" }));
    await user.click(await screen.findByRole("option", { name: "Volunteers" }));
    await user.keyboard("{Escape}");
    const images = screen.getByRole("group", { name: "Read images in" });
    await screen.findAllByText("Image reader: running");
    await user.click(within(images).getByRole("button", { name: "Add channel" }));
    await user.click(await screen.findByRole("option", { name: "general" }));
    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("checkbox", { name: "Show extension" }));
    const cooldown = screen.getByRole("textbox", { name: "Cooldown" });
    await user.clear(cooldown);
    await user.type(cooldown, "1m");
    // On to start with, as the server's default.
    expect(screen.getByRole("checkbox", { name: "Send as reply" }).ariaChecked).toBe("true");
    await user.click(screen.getByRole("checkbox", { name: "Delete message" }));
    await user.click(screen.getByRole("checkbox", { name: "Enabled" }));
    await user.click(create);
    await waitFor(() => expect(router.state.location.pathname).toBe("/m/autoresp/rules"));
    expect(sent).toEqual([
      {
        method: "POST",
        path: list,
        body: {
          name: "greet",
          matchType: "word",
          pattern: "hello",
          ignoreCase: false,
          response: "Hi {user}",
          tagId: null,
          onlyIn: [support],
          notIn: [general],
          notForRoles: [helpers],
          reply: true,
          deleteMessage: true,
          cooldown: "1m",
          enabled: false,
          imagesIn: [general],
          showExtension: true,
        },
      },
    ]);
  });

  it("prefills a rule and saves it from the version it opened", async () => {
    const { api, sent } = rulesApi({ [`${list}/5`]: rule(), [list]: rules([]) }, () => rule());
    const { user, router } = render(api, "/m/autoresp/5");
    const response = await screen.findByRole("textbox", { name: "Response" });
    expect((response as HTMLTextAreaElement).value).toBe("See the guide");
    expect(await screen.findByRole("button", { name: "Remove support" })).toBeDefined();
    await user.type(response, "!");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/m/autoresp/rules"));
    expect(sent).toEqual([
      {
        method: "PATCH",
        path: `${list}/5`,
        body: { rule: input({ response: "See the guide!" }), baseUpdatedAt: updated },
      },
    ]);
  });

  it("keeps a role deleted in Discord through a save, until it is removed", async () => {
    const { api, sent } = rulesApi(
      { [`${list}/5`]: rule({ notForRoles: [helpers, deletedRole] }), [list]: rules([]) },
      () => apiError(500, "internal"),
    );
    const { user } = render(api, "/m/autoresp/5");
    const roles = await screen.findByRole("group", { name: "Not for roles" });
    const remove = await within(roles).findByRole("button", { name: "Remove Deleted role" });
    expect(within(roles).getByRole("button", { name: "Remove Volunteers" })).toBeDefined();
    const save = screen.getByRole("button", { name: "Save" });
    await user.click(save);
    await screen.findByRole("alert");
    await user.click(remove);
    await user.click(save);
    await waitFor(() => expect(sent).toHaveLength(2));
    expect(sent.map((s) => (s.body as EditRule).rule.notForRoles)).toEqual([
      [helpers, deletedRole],
      [helpers],
    ]);
  });

  it("shows a refusal at its fields until they change", async () => {
    const { api } = rulesApi({ [`${list}/5`]: rule() }, () =>
      refusal(
        ["name", "Name taken: help."],
        ["pattern", "Pattern invalid: missing closing ): ("],
        ["deleteMessage", "Delete the message: needs Manage Messages."],
      ),
    );
    const { user } = render(api, "/m/autoresp/5");
    await user.click(await screen.findByRole("button", { name: "Save" }));
    await screen.findByText("Delete the message: needs Manage Messages.");
    const deletes = screen.getByRole("checkbox", { name: "Delete message" });
    expect(deletes.getAttribute("aria-invalid")).toBe("true");
    const name = screen.getByRole("textbox", { name: "Name" });
    const pattern = screen.getByRole("textbox", { name: "Pattern" });
    await screen.findByText("Name taken: help.");
    expect(name.getAttribute("aria-invalid")).toBe("true");
    const problem = screen.getByText("Pattern invalid: missing closing ): (").parentElement;
    expect(pattern.getAttribute("aria-describedby")).toContain(problem?.id);
    expect(screen.queryByRole("alert")).toBeNull();
    await user.type(pattern, "a");
    expect(screen.queryByText("Pattern invalid: missing closing ): (")).toBeNull();
    expect(screen.getByText("Name taken: help.")).toBeDefined();
    expect(pattern.getAttribute("aria-invalid")).toBe("false");
  });

  it("says a refused save's rule changed elsewhere, and reloads it", async () => {
    const gets: Record<string, unknown> = { [`${list}/5`]: rule() };
    const { api } = rulesApi(gets, () =>
      apiError(409, "conflict", "Rule changed since you opened it."),
    );
    const { user } = render(api, "/m/autoresp/5");
    const name = await screen.findByRole("textbox", { name: "Name" });
    await user.type(name, " mine");
    await user.click(screen.getByRole("button", { name: "Save" }));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Changed elsewhere");
    expect((name as HTMLInputElement).value).toBe("install mine");
    expect(screen.getByRole("button", { name: "Save" })).toHaveProperty("disabled", true);
    gets[`${list}/5`] = rule({ name: "theirs", updatedAt: "2026-12-12T00:00:00Z" });
    await user.click(within(alert).getByRole("button", { name: "Discard and reload" }));
    await screen.findByRole("heading", { level: 1, name: "theirs" });
    expect((screen.getByRole("textbox", { name: "Name" }) as HTMLInputElement).value).toBe(
      "theirs",
    );
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("keeps the changes to a rule deleted elsewhere on screen", async () => {
    const gets: Record<string, unknown> = { [`${list}/5`]: rule() };
    const { api } = rulesApi(gets);
    const { user, queryClient } = render(api, "/m/autoresp/5");
    await user.type(await screen.findByRole("textbox", { name: "Name" }), " mine");
    gets[`${list}/5`] = apiError(404, "not_found");
    await refetched(queryClient);
    expect((await screen.findByRole("alert")).textContent).toContain("Deleted");
    expect(screen.getByRole("textbox", { name: "Name" })).toHaveProperty("value", "install mine");
    expect(screen.getByRole("button", { name: "Save" })).toHaveProperty("disabled", true);
  });

  it("keeps the changes and their base when a refetch brings someone else's save", async () => {
    const gets: Record<string, unknown> = { [`${list}/5`]: rule() };
    const { api, sent } = rulesApi(gets, () => rule());
    const { user, queryClient } = render(api, "/m/autoresp/5");
    await user.type(await screen.findByRole("textbox", { name: "Name" }), " mine");
    gets[`${list}/5`] = rule({ name: "theirs", updatedAt: "2026-12-12T00:00:00Z" });
    await refetched(queryClient);
    const alert = await screen.findByRole("alert");
    expect(within(alert).getByText("Changed elsewhere")).toBeDefined();
    expect(screen.getByRole("textbox", { name: "Name" })).toHaveProperty("value", "install mine");
    expect(screen.getByRole("button", { name: "Save" })).toHaveProperty("disabled", true);
    expect(sent).toEqual([]);
    await user.click(within(alert).getByRole("button", { name: "Discard and reload" }));
    expect(screen.getByRole("textbox", { name: "Name" })).toHaveProperty("value", "theirs");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("keeps the changes when a refetch fails", async () => {
    const gets: Record<string, unknown> = { [`${list}/5`]: rule() };
    const { api, sent } = rulesApi(gets, () => rule());
    const { user, queryClient } = render(api, "/m/autoresp/5");
    await user.type(await screen.findByRole("textbox", { name: "Name" }), " mine");
    gets[`${list}/5`] = new Error("offline");
    await refetched(queryClient);
    expect(screen.getByRole("textbox", { name: "Name" })).toHaveProperty("value", "install mine");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]?.body).toMatchObject({ baseUpdatedAt: updated });
  });

  it("isn't put back by a rule read before the save and answered after it", async () => {
    const gets: Record<string, unknown> = { [`${list}/5`]: rule(), [list]: rules([row()]) };
    const { api } = rulesApi(gets, () => rule({ name: "mine", updatedAt: "2026-12-12T00:00:00Z" }));
    const { user, queryClient } = render(api, "/m/autoresp/5");
    await user.type(await screen.findByRole("textbox", { name: "Name" }), " mine");
    const late = deferred<unknown>();
    gets[`${list}/5`] = late.promise;
    void queryClient.refetchQueries();
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(JSON.stringify(queryClient.getQueriesData({}))).toContain('"name":"mine"'),
    );
    late.resolve(rule());
    await settled();
    expect(JSON.stringify(queryClient.getQueriesData({}))).toContain('"name":"mine"');
  });

  it("deletes after a confirmation", async () => {
    const { api, sent } = rulesApi({ [`${list}/5`]: rule(), [list]: rules([]) }, () => ({
      id: 5,
      name: "install",
    }));
    const { user, router } = render(api, "/m/autoresp/5");
    await user.click(await screen.findByRole("button", { name: "Delete" }));
    const dialog = await screen.findByRole("alertdialog", { name: "Delete install?" });
    expect(sent).toEqual([]);
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/m/autoresp/rules"));
    expect(sent).toEqual([{ method: "DELETE", path: `${list}/5`, body: undefined }]);
  });

  it("is read only without autoresp.manage", async () => {
    const { api } = rulesApi({ [`${list}/5`]: rule(), [list]: rules([]) }, undefined, false);
    const { router } = render(api, "/m/autoresp/5");
    const pattern = await screen.findByRole("textbox", { name: "Pattern" });
    expect(pattern.matches(":disabled")).toBe(true);
    expect(screen.getByRole("checkbox", { name: "Enabled" }).matches(":disabled")).toBe(true);
    for (const name of ["Save", "Delete", "Test"]) {
      expect(screen.queryByRole("button", { name })).toBeNull();
    }
    await router.navigate("/m/autoresp/new");
    await waitFor(() => expect(router.state.location.pathname).toBe("/m/autoresp/rules"));
  });

  it("says a rule is not found", async () => {
    const { api } = rulesApi({ [`${list}/9`]: apiError(404, "not_found") });
    const { router } = render(api, "/m/autoresp/9");
    await screen.findByRole("heading", { name: "Not found" });
    await router.navigate("/m/autoresp/x");
    await screen.findByRole("heading", { name: "Not found" });
  });
});

describe("placeholders", () => {
  it("offers a response its own, and a regex's groups", async () => {
    const { api } = rulesApi({});
    const { user } = render(api, "/m/autoresp/new");
    const response = await screen.findByRole("textbox", { name: "Response" });
    const inserts = async () => {
      await user.click(screen.getByRole("button", { name: "Placeholders" }));
      const found = within(await screen.findByRole("listbox", { name: "Placeholders" }))
        .getAllByRole("option")
        .map((o) => o.textContent?.replace(/\}.*/, "}") ?? "");
      await user.keyboard("{Escape}");
      return found;
    };
    expect(await inserts()).toEqual(["{user}", "{mention}", "{channel}"]);
    await user.type(response, "{{1}");
    screen.getByText("Sent as written: {1}");
    await user.selectOptions(screen.getByRole("combobox", { name: "Match type" }), "Regex");
    await user.click(screen.getByRole("textbox", { name: "Pattern" }));
    await user.paste("(?P<app>\\w+) down");
    expect(await inserts()).toEqual(["{user}", "{mention}", "{channel}", "{0}", "{1}", "{app}"]);
    expect(screen.queryByText(/^Sent as written/)).toBeNull();
  });
});

describe("tags", () => {
  const guide = { id: 7, name: "guide", state: "ready" } as const;
  const stored = () => rule({ response: "", tagId: 7, tag: guide });

  it("shows a rule's tag in the list, or why it can't answer", async () => {
    const at = (id: number, tag: RuleRow["tag"]) => row({ id, name: `r${id}`, preview: "", tag });
    const { api } = rulesApi({
      [list]: rules([
        at(1, guide),
        at(2, { id: 9, name: "", state: "missing" }),
        at(3, { id: 9, name: "", state: "off" }),
        at(4, { id: 9, name: "", state: "loading" }),
      ]),
    });
    render(api);
    const link = await screen.findByRole("link", { name: "r1" });
    expect(link.closest("li")?.textContent).toContain("guide");
    for (const [name, label] of [
      ["r2", "Tag missing"],
      ["r3", "Tags off"],
      ["r4", "Tags loading"],
    ] as const) {
      expect(screen.getByRole("link", { name }).closest("li")?.textContent).toContain(label);
    }
  });

  it("sets a rule to a tag found by its name, and keeps the text until it is saved", async () => {
    const { api, sent } = rulesApi({ [`${list}/5`]: rule(), [list]: rules([]) }, () => stored());
    const { user } = render(api, "/m/autoresp/5");
    const answer = await screen.findByRole("combobox", { name: "Answer" });
    await user.selectOptions(answer, "Tag");
    expect(screen.queryByRole("textbox", { name: "Response" })).toBeNull();
    const save = screen.getByRole("button", { name: "Save" });
    expect(save).toHaveProperty("disabled", true);
    expect(screen.getByRole("button", { name: "Test" })).toHaveProperty("disabled", true);
    await user.selectOptions(answer, "Text");
    expect(screen.getByRole("textbox", { name: "Response" })).toHaveProperty(
      "value",
      "See the guide",
    );
    await user.selectOptions(answer, "Tag");
    await user.click(screen.getByRole("button", { name: "Tag Not set" }));
    await user.type(screen.getByRole("combobox", { name: "Search tags" }), "GUI");
    expect(
      within(screen.getByRole("listbox", { name: "Tag" }))
        .getAllByRole("option")
        .map((o) => o.textContent),
    ).toEqual(["guide"]);
    await user.keyboard("{Enter}");
    await user.click(save);
    await waitFor(() => expect(sent).toHaveLength(1));
    expect((sent[0]?.body as EditRule | undefined)?.rule).toEqual(
      input({ response: "", tagId: 7 }),
    );
  });

  it("names the rule's own tag when the viewer may not pick it, or it is gone", async () => {
    const gets: Record<string, unknown> = {
      [`${list}/5`]: rule({
        response: "",
        tagId: 9,
        tag: { id: 9, name: "inner", state: "ready" },
      }),
      [`${list}/6`]: rule({
        id: 6,
        response: "",
        tagId: 10,
        tag: { id: 10, name: "", state: "missing" },
      }),
    };
    const { api } = rulesApi(gets);
    const { router } = render(api, "/m/autoresp/5");
    await screen.findByRole("button", { name: "Tag inner" });
    await router.navigate("/m/autoresp/6");
    await screen.findByRole("button", { name: "Tag Tag missing" });
  });

  it("says the tags are off", async () => {
    const { api } = rulesApi({
      [`${list}/5`]: rule(),
      [`${base}/tags`]: { state: "off", tags: [] },
    });
    const { user } = render(api, "/m/autoresp/5");
    await user.selectOptions(await screen.findByRole("combobox", { name: "Answer" }), "Tag");
    await screen.findByText("Tags off");
  });

  it("shows a refused tag at the picker until another answer is chosen", async () => {
    const { api } = rulesApi({ [`${list}/5`]: stored() }, () =>
      refusal(["tagId", "Tag not available."]),
    );
    const { user } = render(api, "/m/autoresp/5");
    await screen.findByRole("button", { name: "Tag guide" });
    await user.click(screen.getByRole("button", { name: "Save" }));
    await screen.findByText("Tag not available.");
    await user.selectOptions(screen.getByRole("combobox", { name: "Answer" }), "Text");
    await user.selectOptions(screen.getByRole("combobox", { name: "Answer" }), "Tag");
    expect(screen.queryByText("Tag not available.")).toBeNull();
    expect(screen.getByRole("button", { name: "Tag guide" })).toBeDefined();
  });

  it("tests the tag and previews its embed", async () => {
    const answers = [
      { ...tested, response: "", embed: { title: "Guide for kei", description: "Start here" } },
      { ...tested, embed: { title: "Guide for kei" } },
    ];
    const { api, sent } = rulesApi({ [`${list}/5`]: stored() }, () => answers.shift());
    const { user } = render(api, "/m/autoresp/5");
    const button = await screen.findByRole("button", { name: "Test" });
    await user.click(button);
    const response = await screen.findByRole("region", { name: "Response" });
    expect(within(response).getByRole("figure", { name: "Embed preview" }).textContent).toBe(
      "Guide for keiStart here",
    );
    expect(response.textContent).not.toContain("Empty");
    expect(sent[0]?.body).toEqual({ ...test, response: "", tagId: 7, message: "" });
    await user.click(button);
    await screen.findByText("See the guide for kei");
  });
});

describe("images", () => {
  const readerPath = `${base}/image-reader`;
  const stored = () =>
    rule({ matchType: "contains", pattern: "HTTP error 403", imagesIn: [general] });
  const image = new File(["x"], "shot.png", { type: "image/png" });

  it("marks the rules that read images", async () => {
    const { api } = rulesApi({ [list]: rules([row({ readsImages: true }), row({ id: 6 })]) });
    render(api);
    expect(await screen.findAllByRole("img", { name: "Reads images" })).toHaveLength(1);
  });

  it("without a reader says so, adds no channel and tests no image, but lets channels go", async () => {
    const { api, sent } = rulesApi(
      { [`${list}/5`]: stored(), [readerPath]: { state: "not_running" }, [list]: rules([]) },
      () => stored(),
    );
    const { user } = render(api, "/m/autoresp/5");
    expect(await screen.findAllByText("Image reader: not running")).toHaveLength(2);
    const images = screen.getByRole("group", { name: "Read images in" });
    expect(within(images).getByRole("button", { name: "Add channel" })).toHaveProperty(
      "disabled",
      true,
    );
    expect(screen.getByLabelText("Image")).toHaveProperty("disabled", true);
    await user.click(within(images).getByRole("button", { name: "Remove general" }));
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect((sent[0]?.body as EditRule | undefined)?.rule.imagesIn).toEqual([]);
  });

  it("keeps the added channel when the page is read again", async () => {
    const { api } = rulesApi({ [`${list}/5`]: rule() });
    const { user, queryClient } = render(api, "/m/autoresp/5");
    await screen.findAllByText("Image reader: running");
    const images = screen.getByRole("group", { name: "Read images in" });
    await user.click(within(images).getByRole("button", { name: "Add channel" }));
    await user.click(await screen.findByRole("option", { name: "general" }));
    await user.keyboard("{Escape}");
    await refetched(queryClient);
    expect(within(images).getByRole("button", { name: "Remove general" })).toBeDefined();
  });

  it("drops a refusal for images once the rule reads none", async () => {
    const { api } = rulesApi({ [`${list}/5`]: stored() }, () =>
      refusal(["matchType", "Match type can't read images."]),
    );
    const { user } = render(api, "/m/autoresp/5");
    await user.click(await screen.findByRole("button", { name: "Save" }));
    await screen.findByText("Match type can't read images.");
    const type = screen.getByRole("combobox", { name: "Match type" });
    expect(type.getAttribute("aria-invalid")).toBe("true");
    await user.click(await screen.findByRole("button", { name: "Remove general" }));
    expect(screen.queryByText("Match type can't read images.")).toBeNull();
    expect(type.getAttribute("aria-invalid")).toBe("false");
  });

  it("tests an image in place of the message and shows what was read", async () => {
    const { api, sent } = rulesApi({ [`${list}/5`]: stored() }, () => ({
      ...tested,
      captures: [],
      extension: "**Example Scans** 1.6.12",
      lines: [
        { text: "<b>HTTP error 403", confidence: 0.984 },
        { text: "Retry", confidence: 0.61 },
      ],
    }));
    const { user } = render(api, "/m/autoresp/5");
    const message = await screen.findByRole("textbox", { name: "Message" });
    await user.type(message, "hello");
    await screen.findAllByText("Image reader: running");
    await user.upload(screen.getByLabelText("Image"), image);
    expect(message).toHaveProperty("disabled", true);
    await user.click(screen.getByRole("button", { name: "Test" }));
    const read = await screen.findByRole("region", { name: "Text read" });
    expect([...read.querySelectorAll("li")].map((l) => l.textContent)).toEqual([
      "<b>HTTP error 40398%",
      "Retry61%",
    ]);
    expect(screen.getByRole("region", { name: "Extension" }).textContent).toBe(
      "Extension**Example Scans** 1.6.12",
    );
    expect(sent.map((s) => `${s.method} ${s.path}`)).toEqual([`POST ${base}/test-image`]);
    const form = sent[0]?.body as FormData;
    expect(form.get("file")).toHaveProperty("name", "shot.png");
    expect(JSON.parse(form.get("rule") as string)).toEqual({
      ...test,
      matchType: "contains",
      pattern: "HTTP error 403",
      message: "",
    });
    await user.click(screen.getByRole("button", { name: "Remove image" }));
    expect(screen.queryByRole("region", { name: "Text read" })).toBeNull();
    expect(message).toHaveProperty("disabled", false);
    expect(message).toHaveProperty("value", "hello");
  });

  it("says why an image wasn't read, and when it has no text", async () => {
    const answers: unknown[] = [
      apiError(409, "refused", "Image unreadable."),
      { matches: false, captures: [], response: "", embed: null, extension: "", lines: [] },
    ];
    const { api } = rulesApi({ [`${list}/5`]: stored() }, () => answers.shift());
    const { user } = render(api, "/m/autoresp/5");
    await screen.findAllByText("Image reader: running");
    await user.upload(screen.getByLabelText("Image"), image);
    await user.click(screen.getByRole("button", { name: "Test" }));
    await screen.findByText("Image unreadable.");
    await user.click(screen.getByRole("button", { name: "Test" }));
    await screen.findByText("No match");
    expect(screen.getByRole("region", { name: "Text read" }).textContent).toBe("Text readNone");
  });
});

describe("Test box", () => {
  it("has the server test the unsaved rule and shows the captures and response", async () => {
    const { api, sent } = rulesApi({ [`${list}/5`]: rule() }, () => tested);
    const { user } = render(api, "/m/autoresp/5");
    const pattern = await screen.findByRole("textbox", { name: "Pattern" });
    await user.type(pattern, "!");
    const message = screen.getByRole("textbox", { name: "Message" });
    await user.type(message, "install kei");
    await user.click(screen.getByRole("button", { name: "Test" }));
    await screen.findByText("Matches");
    expect(sent).toEqual([
      { method: "POST", path: `${base}/test`, body: { ...test, pattern: `${test.pattern}!` } },
    ]);
    const captures = screen.getByRole("region", { name: "Captures" });
    expect(captures.textContent).toBe("Captures{0}install kei{1} {app}kei{2}Unused");
    expect(screen.getByRole("region", { name: "Response" }).textContent).toBe(
      "ResponseSee the guide for kei",
    );
    // The result was for what the fields held.
    await user.type(pattern, "?");
    expect(screen.queryByText("Matches")).toBeNull();
    expect(sent).toHaveLength(1);
  });

  it("drops an answer to fields changed since", async () => {
    const answers: { resolve: (v: unknown) => void; reject: (e: Error) => void }[] = [];
    const { api } = rulesApi(
      { [`${list}/5`]: rule() },
      () => new Promise((resolve, reject) => answers.push({ resolve, reject })),
    );
    const { user } = render(api, "/m/autoresp/5");
    const pattern = await screen.findByRole("textbox", { name: "Pattern" });
    const button = screen.getByRole("button", { name: "Test" });
    await user.click(button);
    await user.type(pattern, "x");
    answers[0]?.reject(refusal(["pattern", "Pattern invalid: x"]));
    await waitFor(() => expect(button.hasAttribute("disabled")).toBe(false));
    expect(screen.queryByText("Pattern invalid: x")).toBeNull();
    expect(pattern.getAttribute("aria-invalid")).toBe("false");
    await user.click(button);
    await user.type(pattern, "y");
    answers[1]?.resolve(tested);
    await waitFor(() => expect(button.hasAttribute("disabled")).toBe(false));
    expect(screen.queryByText("Matches")).toBeNull();
  });

  it("says no match, and an empty response", async () => {
    const answers = [
      { matches: false, captures: [], response: "", embed: null, extension: "", lines: [] },
      { matches: true, captures: [], response: "", embed: null, extension: "", lines: [] },
    ];
    const { api } = rulesApi({ [`${list}/5`]: rule() }, () => answers.shift());
    const { user } = render(api, "/m/autoresp/5");
    await user.click(await screen.findByRole("button", { name: "Test" }));
    await screen.findByText("No match");
    await user.click(screen.getByRole("button", { name: "Test" }));
    await screen.findByText("Empty");
    expect(screen.queryByRole("region", { name: "Captures" })).toBeNull();
  });

  it("shows an invalid pattern at the pattern too", async () => {
    const reason = "Pattern invalid: invalid or unsupported Perl syntax: (?=";
    const { api } = rulesApi({ [`${list}/5`]: rule() }, () => refusal(["pattern", reason]));
    const { user } = render(api, "/m/autoresp/5");
    await user.click(await screen.findByRole("button", { name: "Test" }));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toBe(reason);
    const pattern = screen.getByRole("textbox", { name: "Pattern" });
    expect(pattern.getAttribute("aria-invalid")).toBe("true");
    expect(screen.getAllByText(reason)).toHaveLength(2);
    await user.selectOptions(screen.getByRole("combobox", { name: "Match type" }), "Contains");
    expect(screen.queryByText(reason)).toBeNull();
  });
});
