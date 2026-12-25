import { act, cleanup, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Person } from "@/api/gen/people";
import type { ImportReport, Roles, Tag, TagRow, Tags } from "@/api/gen/tags";
import { ApiError } from "@/app/api";
import { apiError, deferred, fakeApi, me, refetched, renderApp, settled } from "@/test/app";
import { section } from "./routes";

const ana = "1188000000000000472";
const rowan = "1100000000000000001";

function person(id: string, name: string): Person {
  return { id, name, avatar: "", left: false };
}

const people: Record<string, Person> = {
  [ana]: person(ana, "ana"),
  [rowan]: person(rowan, "Rowan"),
};

function row(over: Partial<TagRow> = {}): TagRow {
  return {
    id: 5,
    name: "faq",
    aliases: ["questions", "help"],
    preview: "Read the pinned message first…",
    ownerId: ana,
    uses: 1234,
    updatedAt: "2026-12-11T21:15:00Z",
    review: false,
    allowedRoles: [],
    deleteCall: false,
    embed: false,
    ...over,
  };
}

const helper = "1188000000000000600";
const mods = "1188000000000000601";
const gone = "1188000000000000699";
const roles: Roles = {
  roles: [
    { id: mods, name: "Moderators", color: 0x3498db, position: 4 },
    { id: helper, name: "Helper", color: 0, position: 2 },
  ],
};
const rolesPath = "/api/m/tags/roles";

function page(items: TagRow[], next = ""): Tags {
  return { items, next, people };
}

function tag(over: Partial<Tag> = {}): Tag {
  return {
    id: 5,
    name: "faq",
    aliases: ["questions"],
    content: "Read the pinned message first.\n<b>Then</b> ask.",
    ownerId: ana,
    uses: 1234,
    createdAt: "2026-12-01T10:00:00Z",
    updatedAt: "2026-12-11T21:15:00Z",
    updatedBy: rowan,
    review: false,
    allowedRoles: [],
    deleteCall: false,
    embed: null,
    reviewNotes: [],
    people,
    ...over,
  };
}

interface Sent {
  readonly method: string;
  readonly path: string;
  readonly body: unknown;
}

/** A fake API: GETs answered from `gets` by path, every other call by `answer`; both recorded. */
function tagsApi(
  gets: Record<string, unknown>,
  answer: (s: Sent) => unknown = () => new Error("unexpected send"),
) {
  const calls: string[] = [];
  const sent: Sent[] = [];
  const settle = <T,>(v: unknown, what: string) => {
    if (v instanceof Error) {
      return Promise.reject(v);
    }
    return v === undefined
      ? Promise.reject(new Error(`unexpected ${what}`))
      : Promise.resolve(v as T);
  };
  const api = fakeApi({
    me: () =>
      Promise.resolve(me({ sections: [{ name: "tags", title: "Tags", cap: "dashboard.use" }] })),
    get: <T,>(path: string) => {
      calls.push(path);
      return settle<T>(gets[path], path);
    },
    send: <T,>(method: string, path: string, body?: unknown) => {
      const s = { method, path, body };
      sent.push(s);
      return settle<T>(answer(s), `${method} ${path}`);
    },
  });
  return { api, calls, sent };
}

/** A 422 naming the fields it refuses, each with one message. */
function refusal(fields: Record<string, string>): ApiError {
  const list = Object.entries(fields).map(([field, message]) => ({
    field,
    code: "",
    message,
  }));
  return new ApiError(422, {
    code: "validation",
    message: list[0]?.message ?? "",
    fields: list,
  });
}

/** What describes `control` besides its counter, state and hint: its refusal. */
function refusedAt(control: HTMLElement): string {
  const ids = control.getAttribute("aria-describedby")?.split(" ") ?? [];
  return ids
    .filter((id) => id.endsWith("-problem"))
    .map((id) => document.getElementById(id)?.textContent)
    .join(" ");
}

function render(api: ReturnType<typeof tagsApi>["api"], path = "/m/tags") {
  return renderApp(api, { path, sections: [section] });
}

const base = "/api/m/tags/tags";

function items(): HTMLElement[] {
  return within(screen.getByRole("main"))
    .getAllByRole("listitem")
    .filter(
      (li) =>
        !["Aliases", "Allowed roles"].includes(li.parentElement?.getAttribute("aria-label") ?? ""),
    );
}

afterEach(() => {
  vi.useRealTimers();
});

describe("tag list", () => {
  it("lists tags: name, aliases, review, uses, owner, time, preview; Load more sends before", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse("2026-12-12T21:15:00Z") });
    const { api, calls } = tagsApi({
      [base]: page(
        [row(), row({ id: 6, name: "rules", aliases: [], review: true, preview: "" })],
        "c1",
      ),
      [`${base}?before=c1`]: page([row({ id: 7, name: "zeta", aliases: [], ownerId: "42" })]),
    });
    const { user } = render(api);
    expect(await screen.findByRole("heading", { level: 1, name: "Tags" })).toBeDefined();
    await screen.findByRole("link", { name: "faq" });
    const [first, second] = items();
    expect(first?.textContent).toBe(
      "faqquestionshelpUses: 1,234anayesterdayRead the pinned message first…",
    );
    expect(second?.textContent).toBe("rulesNeeds reviewUses: 1,234anayesterday");
    expect(
      within(first as HTMLElement)
        .getByRole("link", { name: "faq" })
        .getAttribute("href"),
    ).toBe("/m/tags/5");
    expect(screen.getByRole("link", { name: "New tag" }).getAttribute("href")).toBe("/m/tags/new");
    await user.click(screen.getByRole("button", { name: "Load more" }));
    await screen.findByRole("link", { name: "zeta" });
    // An owner the page doesn't name shows as the ID.
    expect(items()[2]?.textContent).toContain("42");
    expect(calls).toEqual([base, `${base}?before=c1`]);
    expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
  });

  it("searches once typing pauses, and on Enter; clears", async () => {
    const { api, calls } = tagsApi({
      [base]: page([row()]),
      [`${base}?q=faq`]: page([row()]),
      [`${base}?q=rules+faq`]: page([]),
    });
    const { user, router } = render(api);
    await screen.findByRole("link", { name: "faq" });
    const box = screen.getByRole("searchbox", { name: "Search" });
    await user.type(box, " faq");
    await waitFor(() => expect(router.state.location.search).toBe("?q=faq"));
    await waitFor(() => expect(calls.at(-1)).toBe(`${base}?q=faq`));
    expect(calls).not.toContain(`${base}?q=f`);
    await user.clear(box);
    await user.type(box, "rules faq{Enter}");
    await waitFor(() => expect(router.state.location.search).toBe("?q=rules+faq"));
    await screen.findByText("No results.");
    await user.click(screen.getByRole("button", { name: "Clear search" }));
    await waitFor(() => expect(router.state.location.search).toBe(""));
    expect(document.activeElement).toBe(box);
  });
});

describe("new tag", () => {
  it("posts the name and body, then shows the tag", async () => {
    const created = tag({
      id: 9,
      name: "rules",
      aliases: [],
      content: "Be nice.",
      updatedBy: null,
    });
    const { api, sent } = tagsApi({ [base]: page([]) }, () => created);
    const { user, router } = render(api);
    await user.click(await screen.findByRole("link", { name: "New tag" }));
    expect(router.state.location.pathname).toBe("/m/tags/new");
    const create = screen.getByRole("button", { name: "Create" });
    expect(create.hasAttribute("disabled")).toBe(true);
    await user.type(screen.getByRole("textbox", { name: "Name" }), " rules ");
    await user.type(screen.getByRole("textbox", { name: "Text" }), "Be nice.");
    expect(screen.getByText("8 / 2,000")).toBeDefined();
    await user.click(create);
    await waitFor(() => expect(router.state.location.pathname).toBe("/m/tags/9"));
    expect(sent).toEqual([
      {
        method: "POST",
        path: base,
        body: { name: "rules", content: "Be nice.", allowedRoles: [], deleteCall: false },
      },
    ]);
    expect(await screen.findByRole("heading", { level: 1, name: "rules" })).toBeDefined();
    expect(screen.getByText("Be nice.")).toBeDefined();
  });

  it("holds Create while a name is over the limit", async () => {
    const { api } = tagsApi({});
    const { user } = render(api, "/m/tags/new");
    await user.type(await screen.findByRole("textbox", { name: "Name" }), "a".repeat(33));
    await user.type(screen.getByRole("textbox", { name: "Text" }), "x");
    expect(screen.getByText("33 / 32")).toBeDefined();
    expect(screen.getByRole("textbox", { name: "Name" }).getAttribute("aria-invalid")).toBe("true");
    expect(screen.getByRole("button", { name: "Create" }).hasAttribute("disabled")).toBe(true);
  });

  it("says how a name of two words is called", async () => {
    const { api } = tagsApi({});
    render(api, "/m/tags/new");
    const name = await screen.findByRole("textbox", { name: "Name" });
    const described = (name.getAttribute("aria-describedby") ?? "")
      .split(" ")
      .map((id) => document.getElementById(id)?.textContent);
    expect(described).toEqual(["0 / 32", 'With a tag "rule", "rule-10" also answers "rule 10".']);
  });

  it("shows each refusal at its field until that changes, and stays", async () => {
    const { api } = tagsApi({ [rolesPath]: roles }, () =>
      refusal({
        name: "The name faq is taken.",
        embed: "Embed color invalid.",
        content: "The text is empty.",
        allowedRoles: "Up to 25 roles.",
      }),
    );
    const { user, router } = render(api, "/m/tags/new");
    const name = await screen.findByRole("textbox", { name: "Name" });
    await user.type(name, "faq");
    const text = screen.getByRole("textbox", { name: "Text" });
    await user.type(text, "x");
    await user.click(screen.getByRole("button", { name: "Add embed" }));
    await user.type(screen.getByRole("textbox", { name: "Title" }), "t");
    await user.click(screen.getByRole("button", { name: "Create" }));
    await waitFor(() => expect(refusedAt(name)).toBe("The name faq is taken."));
    expect(refusedAt(text)).toBe("The text is empty.");
    expect(refusedAt(screen.getByRole("button", { name: "Add role" }))).toBe("Up to 25 roles.");
    expect(screen.getByText("Embed color invalid.")).toBeDefined();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(router.state.location.pathname).toBe("/m/tags/new");
    await waitFor(() => expect(document.activeElement).toBe(name));

    await user.type(name, "s");
    expect(refusedAt(name)).toBe("");
    expect(refusedAt(text)).toBe("The text is empty.");
    // A text may be empty beside an embed.
    await user.type(screen.getByRole("textbox", { name: "Title" }), "u");
    expect(screen.queryByText("Embed color invalid.")).toBeNull();
    expect(refusedAt(text)).toBe("");
  });

  it("shows a refusal that names no field above the buttons", async () => {
    const { api } = tagsApi({}, () => refusal({ "": "At most 1,000 tags." }));
    const { user } = render(api, "/m/tags/new");
    const name = await screen.findByRole("textbox", { name: "Name" });
    await user.type(name, "faq");
    await user.type(screen.getByRole("textbox", { name: "Text" }), "x");
    await user.click(screen.getByRole("button", { name: "Create" }));
    expect((await screen.findByRole("alert")).textContent).toBe("At most 1,000 tags.");
    expect(name.getAttribute("aria-invalid")).toBe("false");
    await waitFor(() =>
      expect(document.activeElement).toBe(screen.getByRole("button", { name: "Create" })),
    );
  });
});

describe("tag page", () => {
  const path = `${base}/5`;

  it("shows the tag: names, body as text, owner, uses, times, last editor", async () => {
    const { api } = tagsApi({ [path]: tag({ review: true }) });
    render(api, "/m/tags/5");
    expect(await screen.findByRole("heading", { level: 1, name: "faq" })).toBeDefined();
    expect(screen.getByText("Needs review")).toBeDefined();
    const body = document.querySelector("pre");
    expect(body?.textContent).toBe("Read the pinned message first.\n<b>Then</b> ask.");
    expect(body?.querySelector("b")).toBeNull();
    const terms = [...document.querySelectorAll("dt")].map((d) => d.textContent);
    expect(terms).toEqual([
      "Aliases",
      "Text",
      "Allowed roles",
      "Delete command message",
      "Owner",
      "Uses",
      "Created",
      "Updated",
      "Last editor",
    ]);
    expect(screen.getByText("ana")).toBeDefined();
    expect(screen.getByText("Rowan", { selector: "dd span" })).toBeDefined();
    expect(screen.getByText("1,234")).toBeDefined();
  });

  it("says Not found for a tag the server doesn't have", async () => {
    const { api } = tagsApi({ [`${base}/8`]: apiError(404, "not_found") });
    render(api, "/m/tags/8");
    expect(await screen.findByRole("heading", { level: 1, name: "Not found" })).toBeDefined();
  });

  it("edits the body: prefilled, Save patches it", async () => {
    const { api, sent } = tagsApi({ [path]: tag() }, (s) =>
      tag({ content: (s.body as { content: string }).content }),
    );
    const { user } = render(api, "/m/tags/5");
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    const box = screen.getByRole("textbox", { name: "Text" }) as HTMLTextAreaElement;
    expect(box.value).toBe(tag().content);
    await user.clear(box);
    await user.type(box, "Ask in #help.");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(document.querySelector("pre")?.textContent).toBe("Ask in #help."));
    expect(sent).toEqual([
      {
        method: "PATCH",
        path,
        body: {
          baseUpdatedAt: tag().updatedAt,
          content: "Ask in #help.",
          allowedRoles: [],
          deleteCall: false,
        },
      },
    ]);
    expect(screen.queryByRole("textbox", { name: "Text" })).toBeNull();
  });

  const theirs = () =>
    tag({ content: "Theirs.", updatedAt: "2026-12-12T00:00:00Z", updatedBy: ana });

  it("keeps the edit and its base when a refetch brings someone else's save", async () => {
    const gets: Record<string, unknown> = { [path]: tag() };
    const { api, sent } = tagsApi(gets);
    const { user, queryClient } = render(api, "/m/tags/5");
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    await user.type(screen.getByRole("textbox", { name: "Text" }), "!");
    gets[path] = theirs();
    await refetched(queryClient);
    const alert = await screen.findByRole("alert");
    expect(within(alert).getByText("Changed elsewhere")).toBeDefined();
    expect(within(alert).getByText("ana")).toBeDefined();
    const box = screen.getByRole("textbox", { name: "Text" });
    expect(box).toHaveProperty("value", `${tag().content}!`);
    expect(screen.getByRole("button", { name: "Save" })).toHaveProperty("disabled", true);
    expect(sent).toEqual([]);
    await user.click(within(alert).getByRole("button", { name: "Discard and reload" }));
    expect(screen.getByRole("textbox", { name: "Text" })).toHaveProperty("value", "Theirs.");
  });

  it("says a refused save's tag changed elsewhere, the edit kept", async () => {
    const gets: Record<string, unknown> = { [path]: tag() };
    const { api } = tagsApi(gets, () => {
      gets[path] = theirs();
      return apiError(409, "conflict", "Tag changed since you opened it.");
    });
    const { user } = render(api, "/m/tags/5");
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    await user.type(screen.getByRole("textbox", { name: "Text" }), "!");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await screen.findByText("Changed elsewhere");
    expect(screen.getByRole("textbox", { name: "Text" })).toHaveProperty(
      "value",
      `${tag().content}!`,
    );
  });

  it("keeps the edit when a refetch fails", async () => {
    const gets: Record<string, unknown> = { [path]: tag() };
    const { api } = tagsApi(gets);
    const { user, queryClient } = render(api, "/m/tags/5");
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    await user.type(screen.getByRole("textbox", { name: "Text" }), "!");
    gets[path] = new Error("offline");
    await refetched(queryClient);
    expect(screen.getByRole("textbox", { name: "Text" })).toHaveProperty(
      "value",
      `${tag().content}!`,
    );
    expect(screen.getByRole("button", { name: "Save" })).toHaveProperty("disabled", false);
  });

  it("shows the saved tag, not one read before the save and answered after it", async () => {
    const gets: Record<string, unknown> = { [path]: tag() };
    const { api } = tagsApi(gets, theirs);
    const { user, queryClient } = render(api, "/m/tags/5");
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    await user.type(screen.getByRole("textbox", { name: "Text" }), "!");
    const late = deferred<unknown>();
    gets[path] = late.promise;
    void queryClient.refetchQueries();
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(document.querySelector("pre")?.textContent).toBe("Theirs."));
    late.resolve(tag());
    await settled();
    expect(document.querySelector("pre")?.textContent).toBe("Theirs.");
  });

  it("takes no typing while the save runs", async () => {
    const answer = deferred<unknown>();
    const { api } = tagsApi({ [path]: tag() }, () => answer.promise);
    const { user } = render(api, "/m/tags/5");
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    const box = screen.getByRole("textbox", { name: "Text" });
    await user.type(box, "!");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await user.type(box, "lost");
    expect(box).toHaveProperty("value", `${tag().content}!`);
    answer.resolve(theirs());
    await waitFor(() => expect(document.querySelector("pre")?.textContent).toBe("Theirs."));
  });

  it("keeps a half-typed color when someone else's save shows in a refetch", async () => {
    const gets: Record<string, unknown> = {
      [path]: tag({ embed: { title: "T", color: 0x112233 } }),
    };
    const { api } = tagsApi(gets);
    const { user, queryClient } = render(api, "/m/tags/5");
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    await user.type(screen.getByRole("textbox", { name: "Color" }), "{Backspace}");
    gets[path] = tag({
      embed: { title: "T", color: 0xff0000 },
      updatedAt: "2026-12-12T00:00:00Z",
    });
    await refetched(queryClient);
    expect(screen.getByRole("textbox", { name: "Color" })).toHaveProperty("value", "#11223");
  });

  it("shows a refusal of the edit, and Cancel drops the edit", async () => {
    const { api } = tagsApi({ [path]: tag() }, () =>
      apiError(503, "member_unknown", "Your roles aren't known yet. Try again shortly."),
    );
    const { user } = render(api, "/m/tags/5");
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    await user.type(screen.getByRole("textbox", { name: "Text" }), "!");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(
      await screen.findByText("Your roles aren't known yet. Try again shortly."),
    ).toBeDefined();
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("textbox", { name: "Text" })).toBeNull();
    expect(document.querySelector("pre")?.textContent).toBe(tag().content);
  });

  it("shows the edit's refusals at their fields", async () => {
    const { api } = tagsApi(
      { [path]: tag({ embed: { title: "t" }, allowedRoles: [mods] }), [rolesPath]: roles },
      () => refusal({ embed: "Embed color invalid.", allowedRoles: "Role doesn't exist." }),
    );
    const { user } = render(api, "/m/tags/5");
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    await user.type(screen.getByRole("textbox", { name: "Title" }), "u");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("Embed color invalid.")).toBeDefined();
    const picker = screen.getByRole("button", { name: "Add role" });
    expect(refusedAt(picker)).toBe("Role doesn't exist.");
    expect(refusedAt(screen.getByRole("textbox", { name: "Text" }))).toBe("");
    expect(screen.queryByRole("alert")).toBeNull();
    await waitFor(() =>
      expect(document.activeElement).toBe(screen.getByRole("textbox", { name: "Title" })),
    );
  });

  it("deletes after the confirmation, back to the list", async () => {
    const { api, sent } = tagsApi({ [path]: tag(), [base]: page([]) }, () => ({
      id: 5,
      name: "faq",
    }));
    const { user, router } = render(api, "/m/tags/5");
    await user.click(await screen.findByRole("button", { name: "Delete" }));
    const dialog = screen.getByRole("alertdialog", { name: "Delete faq?" });
    expect(sent).toEqual([]);
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/m/tags/list"));
    expect(sent).toEqual([{ method: "DELETE", path, body: undefined }]);
    await screen.findByText("No results.");
    await waitFor(() => expect(document.activeElement?.textContent).toBe("Tags"));
  });

  it("keeps the tag when the confirmation is cancelled", async () => {
    const { api, sent } = tagsApi({ [path]: tag() });
    const { user } = render(api, "/m/tags/5");
    await user.click(await screen.findByRole("button", { name: "Delete" }));
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(sent).toEqual([]);
  });

  it("adds an alias and removes one, the name encoded in the path", async () => {
    const { api, sent } = tagsApi({ [path]: tag() }, (s) =>
      s.method === "POST"
        ? tag({ aliases: ["questions", "house rules"] })
        : tag({ aliases: ["questions"] }),
    );
    const { user } = render(api, "/m/tags/5");
    await user.click(await screen.findByRole("button", { name: "Add alias" }));
    await user.type(screen.getByRole("textbox", { name: "Alias" }), "house rules");
    await user.click(screen.getByRole("button", { name: "Add alias" }));
    const remove = await screen.findByRole("button", { name: "Remove alias house rules" });
    expect(screen.queryByRole("textbox", { name: "Alias" })).toBeNull();
    await user.click(remove);
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "Remove alias house rules" })).toBeNull(),
    );
    expect(sent).toEqual([
      { method: "POST", path: `${path}/aliases`, body: { alias: "house rules" } },
      { method: "DELETE", path: `${path}/aliases/house%20rules`, body: undefined },
    ]);
  });

  it("forgets a refusal once a save went through", async () => {
    const answers: unknown[] = [refusal({ allowedRoles: "Unknown role." }), tag()];
    const { api } = tagsApi({ [path]: tag() }, () => answers.shift());
    const { user } = render(api, "/m/tags/5");
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    await user.type(screen.getByRole("textbox", { name: "Text" }), "!");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await screen.findByText("Unknown role.");
    await user.type(screen.getByRole("textbox", { name: "Text" }), "!");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.queryByRole("textbox", { name: "Text" })).toBeNull());
    await user.click(screen.getByRole("button", { name: "Edit" }));
    expect(screen.queryByText("Unknown role.")).toBeNull();
  });

  it("shows a refused alias near its field", async () => {
    const { api } = tagsApi({ [path]: tag() }, () => refusal({ alias: "The name help is taken." }));
    const { user } = render(api, "/m/tags/5");
    await user.click(await screen.findByRole("button", { name: "Add alias" }));
    await user.type(screen.getByRole("textbox", { name: "Alias" }), "help{Enter}");
    expect(screen.getByText(/"rule-10" also answers "rule 10"/)).toBeDefined();
    expect(await screen.findByText("The name help is taken.")).toBeDefined();
    expect(screen.getByRole("textbox", { name: "Alias" })).toBeDefined();
  });

  describe("leaving", () => {
    const asked = async () =>
      within(await screen.findByRole("alertdialog", { name: "Unsaved changes" }));
    /** An alias typed on the tag's page and, with `body`, "!" in its editor; then the list asked for. */
    async function leaving(answer: Parameters<typeof tagsApi>[1], body = false) {
      const gets: Record<string, unknown> = { [path]: tag() };
      const { api, sent } = tagsApi(gets, answer);
      const app = render(api, "/m/tags/5");
      if (body) {
        await app.user.click(await screen.findByRole("button", { name: "Edit" }));
        await app.user.type(screen.getByRole("textbox", { name: "Text" }), "!");
      }
      await app.user.click(await screen.findByRole("button", { name: "Add alias" }));
      await app.user.type(screen.getByRole("textbox", { name: "Alias" }), "rooms");
      const leave = () =>
        app.user.click(within(screen.getByRole("main")).getByRole("link", { name: "Tags" }));
      return { ...app, gets, sent, leave };
    }

    it("saves a typed alias and the edited body, then goes", async () => {
      const { user, router, sent, leave } = await leaving(() => tag(), true);
      await leave();
      await user.click((await asked()).getByRole("button", { name: "Save" }));
      await waitFor(() => expect(router.state.location.pathname).toBe("/m/tags/list"));
      expect(sent.map((s) => `${s.method} ${s.path}`)).toEqual([
        `PATCH ${path}`,
        `POST ${path}/aliases`,
      ]);
    });

    it("stays with what was refused of the two", async () => {
      const { user, router, leave } = await leaving(
        (s) => (s.method === "POST" ? refusal({ alias: "The name rooms is taken." }) : tag()),
        true,
      );
      await leave();
      await user.click((await asked()).getByRole("button", { name: "Save" }));
      const alias = await screen.findByRole("textbox", { name: "Alias" });
      await waitFor(() => expect(document.activeElement).toBe(alias));
      expect(refusedAt(alias)).toBe("The name rooms is taken.");
      expect(router.state.location.pathname).toBe("/m/tags/5");
    });

    it("keeps an alias typed for a tag deleted meanwhile", async () => {
      const { user, router, queryClient, gets, leave } = await leaving(() => tag());
      gets[path] = apiError(404, "not_found");
      await refetched(queryClient);
      expect(screen.getByRole("textbox", { name: "Alias" })).toHaveProperty("value", "rooms");
      await leave();
      const dialog = await asked();
      expect(dialog.getByText("Deleted")).toBeDefined();
      await user.click(dialog.getByRole("button", { name: "Discard" }));
      await waitFor(() => expect(router.state.location.pathname).toBe("/m/tags/list"));
    });

    it("stays with the alias alone when only that is refused, its body saved", async () => {
      const { user, leave } = await leaving(
        (s) => (s.method === "POST" ? refusal({ alias: "Taken." }) : tag()),
        true,
      );
      await leave();
      await user.click((await asked()).getByRole("button", { name: "Save" }));
      await screen.findByText("Taken.");
      expect(await screen.findByRole("textbox", { name: "Alias" })).toHaveProperty(
        "value",
        "rooms",
      );
      await waitFor(() => expect(screen.queryByRole("textbox", { name: "Text" })).toBeNull());
    });

    it("says what was refused of the alias after an old refusal of the body", async () => {
      const { user, router, leave } = await leaving(
        () => apiError(503, "unavailable", "Try again shortly."),
        true,
      );
      await user.click(screen.getByRole("button", { name: "Save" }));
      await screen.findByText("Try again shortly.");
      await user.type(screen.getByRole("textbox", { name: "Text" }), "{Backspace}");
      await leave();
      await user.click((await asked()).getByRole("button", { name: "Save" }));
      await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
      expect(screen.getAllByText("Try again shortly.")).toHaveLength(2);
      const form = screen.getByRole("textbox", { name: "Alias" }).closest("form");
      await waitFor(() => expect(form?.contains(document.activeElement)).toBe(true));
      expect(router.state.location.pathname).toBe("/m/tags/5");
    });

    it("can't be asked for by what is typed while the alias is added", async () => {
      const answer = deferred<unknown>();
      const { user, router, leave } = await leaving(() => answer.promise);
      const alias = screen.getByRole("textbox", { name: "Alias" });
      await user.type(alias, "{Enter}");
      await waitFor(() => expect(alias.matches(":disabled")).toBe(true));
      await user.type(alias, "x");
      answer.resolve(tag());
      await waitFor(() => expect(screen.queryByRole("textbox", { name: "Alias" })).toBeNull());
      await leave();
      await waitFor(() => expect(router.state.location.pathname).toBe("/m/tags/list"));
    });

    it("doesn't ask after Cancel of the editor", async () => {
      const { api } = tagsApi({ [path]: tag() });
      const { user, router } = render(api, "/m/tags/5");
      await user.click(await screen.findByRole("button", { name: "Edit" }));
      await user.type(screen.getByRole("textbox", { name: "Text" }), "!");
      await user.click(screen.getByRole("button", { name: "Cancel" }));
      await user.click(within(screen.getByRole("main")).getByRole("link", { name: "Tags" }));
      await waitFor(() => expect(router.state.location.pathname).toBe("/m/tags/list"));
    });

    it("doesn't ask after Cancel", async () => {
      const { user, router, leave } = await leaving(() => tag());
      await user.click(screen.getByRole("button", { name: "Cancel" }));
      await leave();
      await waitFor(() => expect(router.state.location.pathname).toBe("/m/tags/list"));
    });
  });

  it("holds Add alias once the tag has 10", async () => {
    const aliases = Array.from({ length: 10 }, (_, i) => `a${i}`);
    const { api } = tagsApi({ [path]: tag({ aliases }) });
    render(api, "/m/tags/5");
    const add = await screen.findByRole("button", { name: "Add alias" });
    expect(add.hasAttribute("disabled")).toBe(true);
  });
});

describe("tag options", () => {
  const path = `${base}/5`;

  it("mentions roles, and channels from the settings pages' list where the viewer sees those", async () => {
    const channelsPath = "/api/m/settings/guild/channels";
    const channels = [{ id: "880", name: "rules", type: 0, position: 0, parentId: null }];
    const { api, calls } = tagsApi({ [rolesPath]: roles, [channelsPath]: { channels } });
    const who = await api.me();
    const typed = async (text: string) => {
      const box = await screen.findByLabelText<HTMLTextAreaElement>("Text");
      await user.clear(box);
      await user.type(box, text);
      return box;
    };
    let { user } = render(api, "/m/tags/new");
    await typed("#rul");
    await settled();
    expect(screen.queryByRole("option")).toBeNull();
    expect(calls).not.toContain(channelsPath);
    cleanup();

    const staff = { ...who, caps: [...who.caps, "settings.view"] };
    ({ user } = render({ ...api, me: () => Promise.resolve(staff) }, "/m/tags/new"));
    const box = await typed("@help");
    await user.click(await screen.findByRole("option", { name: "@Helper" }));
    await user.type(box, " #rul");
    await user.click(await screen.findByRole("option", { name: "rules" }));
    expect(box.value).toBe(`<@&${helper}> <#880>`);
    const shown = screen.getByRole("region", { name: "Preview" });
    await waitFor(() => expect(shown.textContent).toContain("@Helper #rules"));
  });

  it("badges restricted tags with their roles and tags that delete their calls", async () => {
    const { api, calls } = tagsApi({
      [base]: page([
        row({ allowedRoles: [helper, gone], deleteCall: true }),
        row({ id: 6, name: "rules", aliases: [], preview: "" }),
      ]),
      [rolesPath]: roles,
    });
    render(api);
    await screen.findByRole("link", { name: "faq" });
    const [first, second] = items();
    const badges = within(first as HTMLElement).getByRole("list", { name: "Allowed roles" });
    await waitFor(() => expect(badges.textContent).toBe("HelperDeleted role"));
    expect(within(first as HTMLElement).getByText("Deletes command")).toBeDefined();
    expect(second?.textContent).not.toContain("Deletes command");
    expect(within(second as HTMLElement).queryByRole("list", { name: "Allowed roles" })).toBeNull();
    expect(calls).toContain(rolesPath);
  });

  it("asks for no roles while no tag is restricted", async () => {
    const { api, calls } = tagsApi({ [base]: page([row()]) });
    render(api);
    await screen.findByRole("link", { name: "faq" });
    expect(calls).toEqual([base]);
  });

  it("creates a tag with allowed roles picked and its calls deleted", async () => {
    const created = tag({ id: 9, name: "mods", allowedRoles: [helper], deleteCall: true });
    const { api, sent } = tagsApi({ [rolesPath]: roles }, () => created);
    const { user } = render(api, "/m/tags/new");
    await user.type(await screen.findByRole("textbox", { name: "Name" }), "mods");
    await user.type(screen.getByRole("textbox", { name: "Text" }), "x");
    expect(screen.getByText("Everyone")).toBeDefined();
    await user.click(screen.getByRole("button", { name: "Add role" }));
    await user.click(await screen.findByRole("option", { name: "Helper" }));
    await user.keyboard("{Escape}");
    expect(screen.getByRole("button", { name: "Remove Helper" })).toBeDefined();
    expect(screen.getByText("1 / 25")).toBeDefined();
    const box = screen.getByRole("checkbox", { name: "Delete command message" });
    expect(box.getAttribute("aria-checked")).toBe("false");
    await user.click(box);
    expect(box.getAttribute("aria-checked")).toBe("true");
    await user.click(screen.getByRole("button", { name: "Create" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]?.body).toEqual({
      name: "mods",
      content: "x",
      allowedRoles: [helper],
      deleteCall: true,
    });
  });

  it("shows and edits the options: roles prefilled, the checkbox set, Save patches all", async () => {
    const restricted = tag({ allowedRoles: [helper, gone], deleteCall: true });
    const { api, sent } = tagsApi({ [path]: restricted, [rolesPath]: roles }, (s) =>
      tag({ ...(s.body as Partial<Tag>) }),
    );
    const { user } = render(api, "/m/tags/5");
    const shown = await screen.findByRole("list", { name: "Allowed roles" });
    await waitFor(() => expect(shown.textContent).toBe("HelperDeleted role"));
    expect(screen.getByText("On")).toBeDefined();
    await user.click(screen.getByRole("button", { name: "Edit" }));
    expect(screen.getByRole("button", { name: "Remove Helper" })).toBeDefined();
    const box = screen.getByRole("checkbox", { name: "Delete command message" });
    expect(box.getAttribute("aria-checked")).toBe("true");
    await user.click(screen.getByRole("button", { name: "Remove Deleted role" }));
    await user.click(screen.getByRole("button", { name: "Add role" }));
    await user.click(await screen.findByRole("option", { name: "Moderators" }));
    await user.keyboard("{Escape}");
    await user.click(box);
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]).toEqual({
      method: "PATCH",
      path,
      body: {
        baseUpdatedAt: restricted.updatedAt,
        content: restricted.content,
        allowedRoles: [helper, mods],
        deleteCall: false,
      },
    });
    await waitFor(() =>
      expect(screen.getByRole("list", { name: "Allowed roles" }).textContent).toBe(
        "HelperModerators",
      ),
    );
    expect(screen.getByText("Off")).toBeDefined();
  });

  it("names roles by ID, not Deleted role, while the roles can't be read", async () => {
    const { api } = tagsApi({
      [path]: tag({ allowedRoles: [helper] }),
      [rolesPath]: apiError(500, "internal"),
    });
    const { user } = render(api, "/m/tags/5");
    const shown = await screen.findByRole("list", { name: "Allowed roles" });
    await user.click(screen.getByRole("button", { name: "Edit" }));
    await waitFor(() =>
      expect(screen.getByRole("button", { name: `Remove ${helper}` })).toBeDefined(),
    );
    expect(shown.textContent).not.toContain("Deleted role");
    expect(screen.queryByText("Deleted role")).toBeNull();
  });

  it("labels the body once while editing", async () => {
    const { api } = tagsApi({ [path]: tag() });
    const { user } = render(api, "/m/tags/5");
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    expect(screen.getAllByText("Text")).toHaveLength(1);
  });
});

describe("tag embeds", () => {
  const path = `${base}/5`;
  const card = {
    title: "Rules",
    description: "Read them, {user}.",
    color: 0x5865f2,
    fields: [{ name: "Where", value: "#rules", inline: true }],
    footer: { text: "staff" },
  };

  it("badges tags with an embed", async () => {
    const { api } = tagsApi({ [base]: page([row({ embed: true })]) });
    render(api);
    const item = (await screen.findAllByText("faq"))[0]?.closest("li");
    expect(item && within(item).getByText("Embed")).toBeDefined();
  });

  it("creates an embed-only tag: Add embed, its parts, the preview, Create sends it", async () => {
    const { api, sent } = tagsApi({}, () => tag({ id: 9, content: "", embed: card }));
    const { user } = render(api, "/m/tags/new");
    await user.type(await screen.findByRole("textbox", { name: "Name" }), "rules");
    const create = screen.getByRole("button", { name: "Create" });
    expect(create.hasAttribute("disabled")).toBe(true);
    await user.click(screen.getByRole("button", { name: "Add embed" }));
    await user.type(screen.getByRole("textbox", { name: "Title" }), "Rules");
    await user.click(screen.getByRole("button", { name: "Color" }));
    await user.type(screen.getByRole("textbox", { name: "Color" }), "#5865f2");
    await user.click(screen.getByRole("button", { name: "Fields" }));
    await user.click(screen.getByRole("button", { name: "Add field" }));
    await user.type(screen.getByRole("textbox", { name: "Field name" }), "Where");
    // A field with a name and no value holds Create.
    expect(create.hasAttribute("disabled")).toBe(true);
    await user.type(screen.getByRole("textbox", { name: "Field value" }), "#rules");
    await user.click(screen.getByRole("checkbox", { name: "Inline" }));
    const preview = screen.getByRole("figure", { name: "Embed preview" });
    expect(within(preview).getByText("Rules")).toBeDefined();
    expect(within(preview).getByText("#rules")).toBeDefined();
    await user.click(create);
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]?.body).toEqual({
      name: "rules",
      content: "",
      allowedRoles: [],
      deleteCall: false,
      embed: {
        title: "Rules",
        color: 0x5865f2,
        fields: [{ name: "Where", value: "#rules", inline: true }],
      },
    });
  });

  it("drops an embed removed before Create", async () => {
    const { api, sent } = tagsApi({}, () => tag({ id: 9 }));
    const { user } = render(api, "/m/tags/new");
    await user.type(await screen.findByRole("textbox", { name: "Name" }), "x");
    await user.type(screen.getByRole("textbox", { name: "Text" }), "text");
    await user.click(screen.getByRole("button", { name: "Add embed" }));
    await user.type(screen.getByRole("textbox", { name: "Title" }), "t");
    await user.click(screen.getByRole("button", { name: "Remove embed" }));
    await user.click(screen.getByRole("button", { name: "Create" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]?.body).not.toHaveProperty("embed");
  });

  it("shows the embed and the review notes; Edit keeps the embed", async () => {
    const shown = tag({ embed: card, review: true, reviewNotes: ["{random}: random choice"] });
    const { api, sent } = tagsApi({ [path]: shown }, (s) => tag({ ...(s.body as Partial<Tag>) }));
    const { user } = render(api, "/m/tags/5");
    const preview = await screen.findByRole("figure", { name: "Embed preview" });
    expect(within(preview).getByText("Read them, Rowan.")).toBeDefined();
    expect(within(preview).getByText("staff")).toBeDefined();
    expect(screen.getByText("{random}: random choice")).toBeDefined();
    await user.click(screen.getByRole("button", { name: "Edit" }));
    expect((screen.getByRole("textbox", { name: "Title" }) as HTMLInputElement).value).toBe(
      "Rules",
    );
    // A cleared footer is left out.
    await user.clear(screen.getByRole("textbox", { name: "Footer" }));
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]?.body).toEqual({
      baseUpdatedAt: shown.updatedAt,
      content: shown.content,
      allowedRoles: [],
      deleteCall: false,
      embed: {
        title: "Rules",
        description: "Read them, {user}.",
        color: 0x5865f2,
        fields: [{ name: "Where", value: "#rules", inline: true }],
      },
    });
  });
});

describe("tag placeholders", () => {
  const path = `${base}/5`;

  /** The list's options, as they read. */
  const options = () => screen.getAllByRole("option").map((o) => o.textContent);

  it("explains them all behind the button, and leaves the part to write selected", async () => {
    const { user } = render(tagsApi({}).api, "/m/tags/new");
    const body = await screen.findByRole<HTMLTextAreaElement>("textbox", { name: "Text" });
    await user.type(body, "Hi !");
    act(() => body.setSelectionRange(3, 3));
    const [button] = screen.getAllByRole("button", { name: "Placeholders" });
    await user.click(button as HTMLElement);
    await screen.findByRole("listbox", { name: "Placeholders" });
    const shown = options();
    expect(shown).toHaveLength(15);
    expect(shown[0]).toBe("{user}Rowanthe member's name");
    expect(shown[1]).toBe("{mention}@Rowanpings the member");
    expect(shown[2]).toBe("{channel}the channel");
    const today = new Date().toLocaleDateString(undefined, {
      year: "numeric",
      month: "long",
      day: "numeric",
    });
    expect(shown[4]).toBe(`{date}${today}today's date`);
    expect(shown.filter((o) => o?.startsWith("{date:long}"))).toEqual([]); // {date} is the same
    const iso = new Date().toISOString().slice(0, 10);
    expect(shown[8]).toBe(`{date:YYYY-MM-DD}${iso}your own format, in UTC`);
    await user.click(button as HTMLElement);
    expect(screen.queryByRole("option")).toBeNull();
    await user.click(button as HTMLElement);
    await user.keyboard("{ArrowUp}{Enter}");
    expect(body.value).toBe("Hi {random:a|b|c}!");
    expect(document.activeElement).toBe(body);
    await user.keyboard("x|y");
    expect(body.value).toBe("Hi {random:x|y}!");
  });

  it("lists them behind a brace, closed once, and in an embed's links", async () => {
    const { user } = render(tagsApi({}).api, "/m/tags/new");
    const body = await screen.findByRole<HTMLTextAreaElement>("textbox", { name: "Text" });
    await user.type(body, "{{");
    expect(await screen.findAllByRole("option")).toHaveLength(15);
    await user.keyboard("}");
    expect(screen.queryByRole("option")).toBeNull();
    act(() => body.setSelectionRange(1, 1));
    await user.keyboard("da");
    expect(options()).toHaveLength(6);
    await user.keyboard("{Tab}");
    expect(body.value).toBe("{date}");
    await user.click(screen.getByRole("button", { name: "Add embed" }));
    const link = screen.getByRole<HTMLInputElement>("textbox", { name: "Title link" });
    await user.type(link, "https://e.org/?q={{args_u");
    expect(options()).toHaveLength(2);
    await user.keyboard("{Enter}");
    expect(link.value).toBe("https://e.org/?q={args_url}");
  });

  it("lists of the dates in a link only the pattern without a space, and names those that show as code", async () => {
    const { user } = render(tagsApi({}).api, "/m/tags/new");
    await user.click(await screen.findByRole("button", { name: "Add embed" }));
    const link = screen.getByRole<HTMLInputElement>("textbox", { name: "Title link" });
    await user.type(link, "https://e.org/{{da");
    expect(options().map((o) => o?.split("}")[0])).toEqual(["{date:YYYY-MM-DD"]);
    await user.keyboard("{Enter}");
    expect(link.value).toBe("https://e.org/{date:YYYY-MM-DD}");
    expect(screen.queryByText(/^Shows as code/)).toBeNull();
    await user.clear(link);
    await user.type(link, "https://e.org/{{date:short}{{mention}{{date:D MMMM YYYY}");
    screen.getByText("Shows as code: {date:short}");
    expect(screen.queryByText(/^Sent as written/)).toBeNull();
  });

  it("keeps the dates listed while a format is typed, and takes the whole one's place", async () => {
    const { user } = render(tagsApi({}).api, "/m/tags/new");
    const body = await screen.findByRole<HTMLTextAreaElement>("textbox", { name: "Text" });
    await user.type(body, "{{date:");
    const names = () => options().map((o) => /^\{date:[^}]*\}/.exec(o ?? "")?.[0]);
    expect(names()).toEqual([
      "{date:short}",
      "{date:time}",
      "{date:full}",
      "{date:YYYY-MM-DD}",
      "{date:D MMMM YYYY}",
    ]);
    await user.keyboard("t");
    expect(names()).toEqual(["{date:time}"]);
    await user.keyboard("{Enter}");
    expect(body.value).toBe("{date:time}");
    // Behind the colon of one that is there.
    await user.clear(body);
    await user.type(body, "{{date:Y-MM} x");
    act(() => body.setSelectionRange(6, 6));
    await user.keyboard("{Backspace}:");
    await user.keyboard("{ArrowDown}{Enter}");
    expect(body.value).toBe("{date:time} x");
  });

  it("explains a pattern's parts once one is chosen or typed", async () => {
    const { user } = render(tagsApi({}).api, "/m/tags/new");
    const body = await screen.findByRole<HTMLTextAreaElement>("textbox", { name: "Text" });
    const parts = () =>
      screen.queryByText(/^5 March 2026, 09:07: /)?.textContent?.replaceAll("\u00a0", " ");
    await user.type(body, "{{date:short} {{date:ti");
    expect(parts()).toBeUndefined();
    await user.clear(body);
    await user.type(body, "{{date:Y");
    expect(parts()).toBe(
      "5 March 2026, 09:07: YYYY 2026 · YY 26 · MMMM March · MMM Mar · MM 03 · DD 05 · D 5 · dddd Thursday · HH 09 · mm 07",
    );
    await user.keyboard("{Enter}");
    expect(body.value).toBe("{date:YYYY-MM-DD}");
    expect(parts()).toBeDefined();
    await user.clear(body);
    await user.type(body, "{{date:hh:mm}"); // a wrong guess
    expect(parts()).toBeDefined();
  });

  it("shows an author's and a footer's dates as the plain text they become", async () => {
    const { user } = render(tagsApi({}).api, "/m/tags/new");
    await user.click(await screen.findByRole("button", { name: "Add embed" }));
    await user.click(screen.getByRole("button", { name: "Footer" }));
    const footer = screen.getByRole<HTMLInputElement>("textbox", { name: "Footer" });
    await user.type(footer, "{{da");
    const day = new Date().toISOString().slice(0, 10).split("-").reverse().join("/");
    expect(options()[1]).toBe(`{date:short}${day}today in numbers, in UTC`);
    expect(options().filter((o) => !o?.endsWith(", in UTC"))).toEqual([]);
  });

  it("says what is sent as written", async () => {
    const { user } = render(tagsApi({}).api, "/m/tags/new");
    const body = await screen.findByRole("textbox", { name: "Text" });
    await user.type(body, "{{user} {{usr}");
    const note = screen.getByText("Sent as written: {usr}");
    expect(body.getAttribute("aria-describedby")?.split(" ")).toContain(note.id);
    await user.type(body, "{Backspace}");
    expect(screen.queryByText(/^Sent as written/)).toBeNull();
  });

  it("previews body and embed filled in", async () => {
    const { user } = render(tagsApi({}).api, "/m/tags/new");
    const body = await screen.findByRole("textbox", { name: "Text" });
    expect(screen.queryByRole("region", { name: "Preview" })).toBeNull();
    body.focus();
    await user.paste("Hi {mention}, {args:**all**}: [find](https://e.org/?q={args_url:a b})");
    const shown = screen.getByRole("region", { name: "Preview" });
    expect(shown.textContent).toBe("PreviewHi @Rowan, all: find");
    expect(within(shown).getByRole("link").getAttribute("href")).toBe("https://e.org/?q=a%20b");
    await user.click(screen.getByRole("button", { name: "Add embed" }));
    screen.getByRole("textbox", { name: "Title" }).focus();
    await user.paste("{random:one|two}");
    expect(screen.getByRole("figure", { name: "Embed preview" }).textContent).toBe("one");
  });

  it("shows a flagged tag as it is sent, and as it will be once saved", async () => {
    const shown = tag({ embed: { title: "{user} {random:a|b}" }, review: true });
    const { user } = render(tagsApi({ [path]: shown }).api, "/m/tags/5");
    const preview = await screen.findByRole("figure", { name: "Embed preview" });
    expect(preview.textContent).toBe("Rowan {random:a|b}");
    await user.click(screen.getByRole("button", { name: "Edit" }));
    expect(screen.getByRole("figure", { name: "Embed preview" }).textContent).toBe("Rowan a");
  });
});

describe("tag import", () => {
  const report: ImportReport = {
    dryRun: true,
    lines: [
      {
        action: "created",
        name: "guide",
        detail: "",
        translated: ["{delete}: Delete command message"],
        review: [],
      },
      {
        action: "conflict",
        name: "faq",
        detail: "text differs",
        translated: [],
        review: ["{random}: random choice"],
      },
    ],
    warnings: ["entry 3: no name, skipped"],
    created: 1,
    replaced: 0,
    unchanged: 0,
    conflicts: 1,
    skipped: 0,
    aliases: 0,
  };
  const importer = () =>
    me({
      caps: ["dashboard.use", "tags.manage", "tags.import"],
      sections: [{ name: "tags", title: "Tags", cap: "dashboard.use" }],
    });

  function importApi() {
    const forms: Record<string, string>[] = [];
    const api = fakeApi({
      me: () => Promise.resolve(importer()),
      get: <T,>() => Promise.resolve(page([]) as T),
      send: <T,>(_method: string, _path: string, body?: unknown) => {
        const f = body as FormData;
        forms.push({
          format: String(f.get("format")),
          dryRun: String(f.get("dryRun")),
          replace: String(f.get("replace")),
          file: (f.get("file") as File).name,
        });
        return Promise.resolve({ ...report, dryRun: f.get("dryRun") === "true" } as T);
      },
    });
    return { api, forms };
  }

  it("shows Import and Export on the list only with tags.import for Import", async () => {
    const { api } = importApi();
    render(api);
    const exp = await screen.findByRole("link", { name: "Export" });
    expect(exp.getAttribute("href")).toBe("/api/m/tags/tags/export");
    expect(screen.getByRole("link", { name: "Import" }).getAttribute("href")).toBe(
      "/m/tags/import",
    );
    cleanup();
    const { api: staff } = tagsApi({ [base]: page([]) });
    render(staff);
    await screen.findByRole("link", { name: "Export" });
    expect(screen.queryByRole("link", { name: "Import" })).toBeNull();
  });

  it("sends a dry run, shows the report, then imports; a change asks for a new dry run", async () => {
    const { api, forms } = importApi();
    const { user } = renderApp(api, { path: "/m/tags/import", sections: [section] });
    const run = await screen.findByRole("button", { name: "Import" });
    expect(run.hasAttribute("disabled")).toBe(true);
    await user.upload(
      screen.getByLabelText("File"),
      new File(["{}"], "carl.json", { type: "application/json" }),
    );
    await user.click(screen.getByRole("button", { name: "Preview" }));
    await screen.findByText("Preview: nothing imported yet.");
    expect(screen.getByText("entry 3: no name, skipped")).toBeDefined();
    expect(screen.getByText("Translated: {delete}: Delete command message")).toBeDefined();
    expect(screen.getByText("text differs")).toBeDefined();
    expect(
      screen.getByText("1 created, 0 replaced, 0 unchanged, 1 conflicts, 0 skipped, 0 aliases"),
    ).toBeDefined();
    expect(forms).toEqual([
      { format: "auto", dryRun: "true", replace: "false", file: "carl.json" },
    ]);
    // Replace changes what Import would do: the report goes, Import waits for a new dry run.
    await user.click(screen.getByRole("checkbox", { name: "Replace differing tags" }));
    expect(screen.queryByText("Preview: nothing imported yet.")).toBeNull();
    expect(run.hasAttribute("disabled")).toBe(true);
    await user.click(screen.getByRole("button", { name: "Preview" }));
    await screen.findByText("Preview: nothing imported yet.");
    await user.click(run);
    await screen.findByText("Imported.");
    expect(forms.map((f) => [f.dryRun, f.replace])).toEqual([
      ["true", "false"],
      ["true", "true"],
      ["false", "true"],
    ]);
  });

  it("sends the kei format when picked", async () => {
    const { api, forms } = importApi();
    const { user } = renderApp(api, { path: "/m/tags/import", sections: [section] });
    await user.selectOptions(await screen.findByRole("combobox", { name: "Format" }), "kei");
    await user.upload(
      screen.getByLabelText("File"),
      new File(["{}"], "tags.json", { type: "application/json" }),
    );
    await user.click(screen.getByRole("button", { name: "Preview" }));
    await waitFor(() => expect(forms).toHaveLength(1));
    expect(forms[0]?.format).toBe("kei");
  });

  it("sends a viewer without tags.import back to the list", async () => {
    const { api } = tagsApi({ [base]: page([]) });
    renderApp(api, { path: "/m/tags/import", sections: [section] });
    await screen.findByRole("heading", { name: "Tags", level: 1 });
  });
});
