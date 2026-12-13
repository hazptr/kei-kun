import { screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Person } from "@/api/gen/people";
import type { Tag, TagRow, Tags } from "@/api/gen/tags";
import { apiError, fakeApi, me, renderApp } from "@/test/app";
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
    ...over,
  };
}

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

function render(api: ReturnType<typeof tagsApi>["api"], path = "/m/tags") {
  return renderApp(api, { path, sections: [section] });
}

const base = "/api/m/tags/tags";

function items(): HTMLElement[] {
  return within(screen.getByRole("main"))
    .getAllByRole("listitem")
    .filter((li) => li.parentElement?.getAttribute("aria-label") !== "Aliases");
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
    await user.type(screen.getByRole("textbox", { name: "Body" }), "Be nice.");
    expect(screen.getByText("8 / 2,000")).toBeDefined();
    await user.click(create);
    await waitFor(() => expect(router.state.location.pathname).toBe("/m/tags/9"));
    expect(sent).toEqual([
      { method: "POST", path: base, body: { name: "rules", content: "Be nice." } },
    ]);
    expect(await screen.findByRole("heading", { level: 1, name: "rules" })).toBeDefined();
    expect(screen.getByText("Be nice.")).toBeDefined();
  });

  it("holds Create while a name is over the limit", async () => {
    const { api } = tagsApi({});
    const { user } = render(api, "/m/tags/new");
    await user.type(await screen.findByRole("textbox", { name: "Name" }), "a".repeat(33));
    await user.type(screen.getByRole("textbox", { name: "Body" }), "x");
    expect(screen.getByText("33 / 32")).toBeDefined();
    expect(screen.getByRole("textbox", { name: "Name" }).getAttribute("aria-invalid")).toBe("true");
    expect(screen.getByRole("button", { name: "Create" }).hasAttribute("disabled")).toBe(true);
  });

  it("shows the server's refusal as it comes and stays", async () => {
    const { api } = tagsApi({}, () => apiError(409, "refused", "The name faq is taken."));
    const { user, router } = render(api, "/m/tags/new");
    await user.type(await screen.findByRole("textbox", { name: "Name" }), "faq");
    await user.type(screen.getByRole("textbox", { name: "Body" }), "x");
    await user.click(screen.getByRole("button", { name: "Create" }));
    expect(await screen.findByText("The name faq is taken.")).toBeDefined();
    expect(router.state.location.pathname).toBe("/m/tags/new");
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
      "Body",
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
    const box = screen.getByRole("textbox", { name: "Body" }) as HTMLTextAreaElement;
    expect(box.value).toBe(tag().content);
    await user.clear(box);
    await user.type(box, "Ask in #help.");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(document.querySelector("pre")?.textContent).toBe("Ask in #help."));
    expect(sent).toEqual([{ method: "PATCH", path, body: { content: "Ask in #help." } }]);
    expect(screen.queryByRole("textbox", { name: "Body" })).toBeNull();
  });

  it("shows a refusal of the edit, and Cancel drops the edit", async () => {
    const { api } = tagsApi({ [path]: tag() }, () =>
      apiError(503, "member_unknown", "Your roles aren't known yet. Try again shortly."),
    );
    const { user } = render(api, "/m/tags/5");
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    await user.type(screen.getByRole("textbox", { name: "Body" }), "!");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(
      await screen.findByText("Your roles aren't known yet. Try again shortly."),
    ).toBeDefined();
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("textbox", { name: "Body" })).toBeNull();
    expect(document.querySelector("pre")?.textContent).toBe(tag().content);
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
    await waitFor(() => expect(router.state.location.pathname).toBe("/m/tags"));
    expect(sent).toEqual([{ method: "DELETE", path, body: undefined }]);
    await screen.findByText("No results.");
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

  it("shows a refused alias near its field", async () => {
    const { api } = tagsApi({ [path]: tag() }, () =>
      apiError(409, "refused", "The name help is taken."),
    );
    const { user } = render(api, "/m/tags/5");
    await user.click(await screen.findByRole("button", { name: "Add alias" }));
    await user.type(screen.getByRole("textbox", { name: "Alias" }), "help{Enter}");
    expect(await screen.findByText("The name help is taken.")).toBeDefined();
    expect(screen.getByRole("textbox", { name: "Alias" })).toBeDefined();
  });

  it("holds Add alias once the tag has 10", async () => {
    const aliases = Array.from({ length: 10 }, (_, i) => `a${i}`);
    const { api } = tagsApi({ [path]: tag({ aliases }) });
    render(api, "/m/tags/5");
    const add = await screen.findByRole("button", { name: "Add alias" });
    expect(add.hasAttribute("disabled")).toBe(true);
  });
});
