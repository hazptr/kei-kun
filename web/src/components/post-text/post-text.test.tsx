import { QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { type FormEvent, useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { EmojiChoice } from "@/api/gen/dashboard";
import { ApiContext } from "@/app/api";
import { createQueryClient } from "@/app/query";
import { tagFills } from "@/components/fill-ins";
import { apiError, deferred, fakeApi } from "@/test/app";
import { type Offers, PostText, type PostTextProps } from "./post-text";

// The placeholders' examples name the viewer.
vi.mock("@/app/session", async (original) => ({
  ...(await original<typeof import("@/app/session")>()),
  useSession: () => ({ me: { user: { id: "100", name: "Rowan", avatar: "" } } }),
}));

const server: EmojiChoice[] = [
  { id: "11", name: "smug_cat", animated: false },
  { id: "12", name: "wave", animated: true },
];

interface Setup {
  readonly text?: string;
  readonly offers?: Offers;
  readonly get?: (path: string) => Promise<unknown>;
  readonly field?: Partial<PostTextProps>;
}

function Form({
  text,
  offers,
  field,
  submitted,
}: {
  readonly text: string;
  readonly offers: Offers;
  readonly field: Partial<PostTextProps>;
  readonly submitted: () => void;
}) {
  const [value, setValue] = useState(text);
  return (
    <form
      onSubmit={(e: FormEvent) => {
        e.preventDefault();
        submitted();
      }}
    >
      <label htmlFor="f">Text</label>
      <PostText id="f" value={value} onChange={setValue} offers={offers} {...field} />
      <output>{value}</output>
      <button type="submit">Save</button>
    </form>
  );
}

/** A form with one field; the API answers the server's emoji. */
function setup({ text = "", offers = { emoji: "all" }, get, field = {} }: Setup = {}) {
  const asked: string[] = [];
  const submitted = vi.fn();
  const api = fakeApi({
    get: (<T,>(path: string) => {
      asked.push(path);
      return (get?.(path) ?? Promise.resolve({ emoji: server })) as Promise<T>;
    }) as never,
  });
  render(
    <ApiContext value={api}>
      <QueryClientProvider client={createQueryClient({ retry: false })}>
        <Form text={text} offers={offers} field={field} submitted={submitted} />
      </QueryClientProvider>
    </ApiContext>,
  );
  const el = screen.getByLabelText<HTMLTextAreaElement>("Text");
  /** What the form holds, "|" at the caret. */
  const state = () => {
    const stored = document.querySelector("output")?.textContent ?? "";
    expect(stored).toBe(el.value);
    return `${stored.slice(0, el.selectionStart)}|${stored.slice(el.selectionEnd)}`;
  };
  return { user: userEvent.setup(), el, state, asked, submitted };
}

const list = () => screen.findByRole("listbox", { name: "Emoji" });
const options = async () =>
  within(await list())
    .getAllByRole("option")
    .map((o) => o.textContent?.replace(/^[^:]*/, ""));
const closed = () => expect(screen.queryByRole("listbox")).toBeNull();
/** Lets what a closed list might still wait for come in. */
const settle = () => act(() => new Promise((r) => setTimeout(r, 30)));

describe("a text of one line", () => {
  it("makes Enter and pasted line breaks spaces, the caret where it was", async () => {
    const { user, el, state, submitted } = setup({ text: "ab", field: { oneLine: true } });
    await user.type(el, "{Enter}", { initialSelectionStart: 1, initialSelectionEnd: 1 });
    expect(state()).toBe("a |b");
    await user.paste("one\ntwo\n\nthree");
    expect(state()).toBe("a one two  three|b");
    expect(submitted).not.toHaveBeenCalled();
  });

  it("keeps line breaks in the others", async () => {
    const { user, el, state } = setup();
    await user.type(el, "a{Enter}b");
    expect(state()).toBe("a\nb|");
  });
});

describe("typing a colon", () => {
  it("lists at most ten, and a click puts one in at the caret", async () => {
    const { user, el, state } = setup({ text: "a b" });
    await user.type(el, ":sm", { initialSelectionStart: 2, initialSelectionEnd: 2 });
    const shown = await options();
    expect(shown).toHaveLength(10);
    // Names that start with it, the server's first.
    expect(shown.slice(0, 2)).toEqual([":smug_cat:", ":smiley:"]);
    await user.click(screen.getByRole("option", { name: ":smile:" }));
    expect(state()).toBe("a 😄|b");
    expect(document.activeElement).toBe(el);
    closed();
  });

  it("moves with the arrows, round both ends, and takes Enter without sending the form", async () => {
    const { user, el, state, submitted } = setup({ field: { multiline: false } });
    await user.type(el, ":thumbs");
    expect(await options()).toEqual([":thumbsup:", ":thumbsdown:"]);
    const on = () => document.getElementById(el.getAttribute("aria-activedescendant") ?? "");
    expect(on()?.textContent).toBe("👍:thumbsup:");
    await user.keyboard("{ArrowDown}");
    expect(on()?.textContent).toBe("👎:thumbsdown:");
    expect(on()?.getAttribute("aria-selected")).toBe("true");
    await user.keyboard("{ArrowDown}");
    expect(on()?.textContent).toBe("👍:thumbsup:");
    await user.keyboard("{ArrowUp}{Enter}");
    expect(state()).toBe("👎|");
    expect(submitted).not.toHaveBeenCalled();
    await user.keyboard("{Enter}");
    expect(submitted).toHaveBeenCalledOnce();
  });

  it("takes Tab, and leaves it alone with the list closed", async () => {
    const { user, el, state } = setup();
    await user.type(el, ":wav");
    await list();
    await user.keyboard("{Tab}");
    expect(state()).toBe("<a:wave:12>|");
    expect(document.activeElement).toBe(el);
    await user.keyboard("{Tab}");
    expect(document.activeElement).not.toBe(el);
  });

  it("closes on Escape and stays closed for that word", async () => {
    const { user, el, state } = setup();
    await user.type(el, ":smi");
    await list();
    await user.keyboard("{Escape}");
    closed();
    await user.keyboard("l{Enter}");
    await settle();
    closed();
    expect(state()).toBe(":smil\n|");
    await user.keyboard(":smi");
    await list();
  });

  it("closes when the caret or the focus goes elsewhere", async () => {
    const { user, el } = setup({ text: "word " });
    await user.type(el, ":smi");
    await list();
    act(() => el.setSelectionRange(0, 0));
    fireEvent.select(el);
    closed();
    await user.type(el, " :smi");
    await list();
    act(() => el.blur());
    closed();
  });

  it("is a text box; one of a single line a combobox while the list is there", async () => {
    const { user, el } = setup({ field: { multiline: false } });
    expect(el).toBe(screen.getByRole("textbox", { name: "Text" }));
    await user.type(el, ":smi");
    const box = await list();
    expect(el).toBe(screen.getByRole("combobox", { name: "Text" }));
    expect(el.getAttribute("aria-expanded")).toBe("true");
    expect(el.getAttribute("aria-controls")).toBe(box.id);
    cleanup();
    // A text area may have no other role.
    const area = setup();
    await area.user.type(area.el, ":smi");
    expect(area.el.getAttribute("aria-controls")).toBe((await list()).id);
    expect(area.el).toBe(screen.getByRole("textbox", { name: "Text" }));
  });
});

describe("a finished :name:", () => {
  it("becomes its emoji by itself", async () => {
    const { user, el, state } = setup({ text: "!" });
    await user.type(el, "hi :+1:", { initialSelectionStart: 0, initialSelectionEnd: 0 });
    await waitFor(() => expect(state()).toBe("hi 👍|!"));
    await user.keyboard(" :wave:");
    await waitFor(() => expect(state()).toBe("hi 👍 <a:wave:12>|!"));
  });

  it("does so when the names come in late, with what was typed since", async () => {
    const answer = deferred<unknown>();
    const { user, el, state } = setup({ get: () => answer.promise });
    await user.type(el, ":smile: and more");
    await settle();
    expect(state()).toBe(":smile: and more|");
    await act(async () => answer.resolve({ emoji: server }));
    await waitFor(() => expect(state()).toBe("😄 and more|"));
  });

  it("stays when there is no such emoji, and once an undo brought it back", async () => {
    const { user, el, state } = setup();
    await user.type(el, ":nothing_like_it:");
    await settle();
    expect(state()).toBe(":nothing_like_it:|");
    fireEvent.input(el, { target: { value: ":smile:" }, inputType: "historyUndo" });
    await settle();
    expect(state()).toBe(":smile:|");
  });
});

describe("where the emoji come from", () => {
  it("asks for the server's once, when first needed", async () => {
    const { user, el, asked } = setup();
    await user.type(el, "text ");
    await settle();
    expect(asked).toEqual([]);
    await user.type(el, ":smi");
    await list();
    await user.type(el, "l :wav");
    await list();
    expect(asked).toEqual(["/api/emoji"]);
  });

  it("offers the standard ones when the server's can't be read", async () => {
    const { user, el } = setup({
      get: () => Promise.reject(apiError(503, "discord_unavailable")),
    });
    await user.type(el, ":smi");
    expect(await options()).toContain(":smile:");
    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("button", { name: "Emoji" }));
    await screen.findByText("Server emoji unavailable");
    await screen.findByRole("option", { name: ":grinning:" });
  });

  it("offers the standard ones in a server without any", async () => {
    const { user, el } = setup({ get: () => Promise.resolve({ emoji: [] }) });
    await user.click(screen.getByRole("button", { name: "Emoji" }));
    await screen.findByRole("group", { name: "People" });
    expect(screen.queryByRole("group", { name: "Server" })).toBeNull();
    expect(screen.queryByText("Server emoji unavailable")).toBeNull();
    await user.keyboard("{Escape}");
    await user.type(el, ":smi");
    expect(await options()).toContain(":smile:");
  });

  it("neither asks for nor offers the server's where they'd show as text", async () => {
    const { user, el, asked, state } = setup({ offers: { emoji: "standard" } });
    await user.type(el, ":wav");
    expect((await options())[0]).toBe(":wave:");
    await user.keyboard("e:");
    await settle();
    expect(state()).toBe("👋|");
    expect(asked).toEqual([]);
  });
});

describe("mentions", () => {
  const offers: Offers = {
    emoji: "standard",
    roles: { key: ["x", "roles"], path: "/roles" },
    channels: { key: ["x", "channels"], path: "/channels" },
  };
  const roles = [
    { id: "1", name: "@everyone", color: 0 },
    { id: "2", name: "Senior Mod", color: 0 },
    { id: "3", name: "Mod Team", color: 0x123456 },
  ];
  const channels = [
    { id: "7", name: "modern", type: 4 },
    { id: "8", name: "mod-log", type: 0 },
  ];
  const get = (path: string) => Promise.resolve(path === "/roles" ? { roles } : { channels });
  const names = async (label: string) =>
    within(await screen.findByRole("listbox", { name: label }))
      .getAllByRole("option")
      .map((o) => o.textContent);

  it("lists the roles behind @ by name, says they don't ping, and writes the role", async () => {
    const { user, el, state, asked } = setup({ text: "hi ", offers, get });
    await user.type(el, "@m");
    expect(await names("Roles · No ping")).toEqual(["@Mod Team", "@Senior Mod"]);
    screen.getByText("Roles · No ping");
    await user.type(el, "od t");
    expect(await names("Roles · No ping")).toEqual(["@Mod Team"]);
    await user.keyboard("{Enter}");
    expect(state()).toBe("hi <@&3>|");
    await user.type(el, " @every");
    await settle();
    closed();
    expect(asked).toEqual(["/roles"]); // once, and no channels
    expect(window.localStorage.getItem("kei-kun-emoji-recent")).toBeNull();
  });

  it("lists the channels behind #, no categories, and writes the channel", async () => {
    const { user, el, state, asked } = setup({ offers, get });
    await user.type(el, "#123 #mod");
    expect(await names("Channels")).toEqual(["mod-log"]);
    await user.keyboard("{Tab}");
    expect(state()).toBe("#123 <#8>|");
    expect(asked).toEqual(["/channels"]);
  });

  it("asks for nothing and offers nothing where they aren't offered, or can't be read", async () => {
    const plain = setup({ get });
    await plain.user.type(plain.el, "@mod #mod");
    await settle();
    closed();
    expect(plain.asked).toEqual([]);
    cleanup();
    const failing = setup({ offers, get: () => Promise.reject(apiError(500, "internal")) });
    await failing.user.type(failing.el, "@mod");
    await settle();
    closed();
    await failing.user.keyboard("{Enter}");
    expect(failing.state()).toBe("@mod\n|");
  });
});

describe("a composition", () => {
  /** An input method writing `text`, its keys named `key`. */
  const compose = (el: HTMLTextAreaElement, text: string, key: string) => {
    fireEvent.keyDown(el, { key, keyCode: 229, isComposing: true });
    fireEvent.compositionStart(el);
    fireEvent.input(el, { target: { value: text }, inputType: "insertCompositionText" });
  };

  it("never opens the list while it runs, and may once it ends", async () => {
    const { user, el, state } = setup();
    await user.click(el);
    compose(el, ":smi", "Process");
    await settle();
    closed();
    fireEvent.compositionEnd(el);
    await list();
    // Its own Enter and arrows, in another one, choose nothing.
    fireEvent.keyDown(el, { key: "Enter", keyCode: 229, isComposing: true });
    expect(state()).toBe(":smi|");
  });

  it("closes the list when one starts", async () => {
    const { user, el, state } = setup();
    await user.type(el, ":smi");
    await list();
    fireEvent.keyDown(el, { key: "Process", keyCode: 229, isComposing: true });
    fireEvent.compositionStart(el);
    closed();
    fireEvent.input(el, { target: { value: ":smile:" }, inputType: "insertCompositionText" });
    await settle();
    expect(state()).toBe(":smile:|");
  });

  it("is plain typing on a keyboard that composes every word (Android)", async () => {
    const { user, el } = setup();
    await user.click(el);
    compose(el, ":smi", "Unidentified");
    await list();
  });
});

describe("the emoji button", () => {
  const open = async (user: ReturnType<typeof userEvent.setup>) => {
    await user.click(screen.getByRole("button", { name: "Emoji" }));
    return screen.findByRole("combobox", { name: "Search emoji" });
  };

  it("searches, puts the pick over the selection and gives the focus back", async () => {
    const { user, el, state } = setup({ text: "one two three" });
    await user.click(el);
    act(() => el.setSelectionRange(4, 7));
    const search = await open(user);
    await screen.findByRole("group", { name: "Server" });
    await user.type(search, "wave");
    expect(screen.getAllByRole("option")[0]?.getAttribute("aria-label")).toBe(":wave:");
    await user.keyboard("{ArrowRight}{ArrowLeft}{Enter}");
    await waitFor(() => expect(state()).toBe("one <a:wave:12>| three"));
    expect(document.activeElement).toBe(el);
  });

  it("puts it at the end of a field never focused", async () => {
    const { user, el, state } = setup({ text: "one" });
    el.setSelectionRange(0, 0);
    await open(user);
    await user.click(await screen.findByRole("option", { name: ":grinning:" }));
    await waitFor(() => expect(state()).toBe("one😀|"));
  });

  it("has what was used lately on top, without the server's where they don't fit", async () => {
    window.localStorage.setItem("kei-kun-emoji-recent", '["<a:wave:12>","👍","<:gone:9>"]');
    const { user } = setup({ offers: { emoji: "standard" } });
    await open(user);
    const recent = await screen.findByRole("group", { name: "Recent" });
    const names = within(recent)
      .getAllByRole("option")
      .map((o) => o.getAttribute("aria-label"));
    expect(names).toEqual([":thumbsup:"]);
  });

  it("opens as a sheet on a phone, the search not focused", async () => {
    window.innerWidth = 390;
    const { user, state } = setup();
    const search = await open(user);
    expect(screen.getByRole("dialog", { name: "Emoji" }).dataset.slot).toBe("sheet-content");
    expect(document.activeElement).not.toBe(search);
    await user.click(await screen.findByRole("option", { name: ":grinning:" }));
    await waitFor(() => expect(state()).toBe("😀|"));
  });
});

describe("the names can't be loaded", () => {
  afterEach(() => vi.doUnmock("./emoji-data"));

  it("keeps the field and its text, and says so in the picker", async () => {
    vi.doMock("./emoji-data", () => ({
      get emojiData() {
        throw new TypeError("Failed to fetch dynamically imported module");
      },
    }));
    const { user, el } = setup({ text: "typed" });
    await user.click(screen.getByRole("button", { name: "Emoji" }));
    await screen.findByText("Emoji unavailable");
    expect(el.isConnected).toBe(true);
    expect(el.value).toBe("typed");
    // The server's are there all the same.
    screen.getByRole("option", { name: ":smug_cat:" });
  });
});

describe("after an undo", () => {
  /** What the browser does: the text is back, and selected. */
  const undo = async (el: HTMLTextAreaElement, text: string, from: number, to = text.length) => {
    fireEvent.input(el, { target: { value: text }, inputType: "historyUndo" });
    el.setSelectionRange(from, to);
    await settle();
  };

  it("typing goes on behind the text that is back, not over it", async () => {
    const { user, el, state } = setup();
    await user.type(el, "hello :smile:");
    await waitFor(() => expect(state()).toBe("hello 😄|"));
    await undo(el, "hello :smile:", 6);
    await user.keyboard(" ok");
    expect(state()).toBe("hello :smile: ok|");
  });

  it("does so behind what a list's pick took the place of", async () => {
    const { user, el, state } = setup();
    await user.type(el, "hello :smi");
    await list();
    await user.keyboard("{Enter}");
    await undo(el, "hello :smi", 6);
    await user.keyboard("x");
    expect(state()).toBe("hello :smix|");
  });

  it("leaves another selection alone", async () => {
    const { user, el } = setup({ text: "one two" });
    await user.click(el);
    await undo(el, "one two", 4);
    expect([el.selectionStart, el.selectionEnd]).toEqual([4, 7]);
  });
});

describe("a pasted text", () => {
  it("is never changed, and opens no list", async () => {
    const { user, el, state } = setup({ offers: { emoji: "all", fills: tagFills } });
    await user.click(el);
    for (const text of ["step 1 :x:", " :smi", " {us"]) {
      await user.paste(text);
      await settle();
      closed();
    }
    expect(state()).toBe("step 1 :x: :smi {us|");
    // Nor does deleting in it open one; typing does.
    await user.keyboard("{Backspace}");
    await settle();
    closed();
    await user.keyboard("s");
    await screen.findByRole("option", { name: /^\{user\}/ });
    await user.keyboard("{Backspace}");
    await screen.findByRole("option", { name: /^\{user\}/ });
  });

  it("isn't changed when it is dropped", async () => {
    const { el, state } = setup();
    el.focus();
    fireEvent.input(el, { target: { value: "a :x:" }, inputType: "insertFromDrop" });
    await settle();
    expect(state()).toBe("a :x:|");
  });
});

describe("the placeholder button", () => {
  const offers = { fills: tagFills };
  const pick = async (user: ReturnType<typeof userEvent.setup>) => {
    await user.click(screen.getByRole("button", { name: "Placeholders" }));
    await user.click(await screen.findByRole("option", { name: /^\{user\}/ }));
  };

  it.each([
    ["at the caret within another's braces", "{args:}", 6, 6, "{args:{user}|}"],
    ["over a name selected between its braces", "hi {usr}!", 4, 7, "hi {user}|!"],
    ["over a placeholder selected whole", "hi {usr}!", 3, 8, "hi {user}|!"],
    ["behind a brace typed before", "hi {us}", 6, 6, "hi {user}|"],
    ["within a name", "hi {usr}", 5, 5, "hi {user}|"],
    ["over a word without braces", "hi usr}", 3, 6, "hi {user}|}"],
  ])("keeps the braces paired: %s", async (_, text, from, to, want) => {
    const { user, el, state } = setup({ text, offers });
    await user.click(el);
    act(() => el.setSelectionRange(from, to));
    await pick(user);
    expect(state()).toBe(want);
  });

  it("isn't there when none is listed", () => {
    setup({ offers: { fills: tagFills.map((f) => ({ ...f, unlisted: true as const })) } });
    expect(screen.queryByRole("button", { name: "Placeholders" })).toBeNull();
  });
});

describe("the Enter that ends a composition in Safari", () => {
  // compositionend first, then a keydown told by its code alone.
  it("chooses nothing in the list", async () => {
    const { user, el, state } = setup();
    await user.click(el);
    fireEvent.compositionStart(el);
    fireEvent.input(el, { target: { value: ":smi" }, inputType: "insertCompositionText" });
    fireEvent.compositionEnd(el);
    await list();
    fireEvent.keyDown(el, { key: "Enter", keyCode: 229, isComposing: false });
    expect(state()).toBe(":smi|");
    fireEvent.keyDown(el, { key: "Enter", keyCode: 13 });
    expect(state()).not.toBe(":smi|");
  });

  it("picks nothing in the picker", async () => {
    const { user, state } = setup();
    await user.click(screen.getByRole("button", { name: "Emoji" }));
    const search = await screen.findByRole("combobox", { name: "Search emoji" });
    await screen.findByRole("option", { name: ":grinning:" });
    fireEvent.keyDown(search, { key: "Enter", keyCode: 229, isComposing: false });
    await settle();
    screen.getByRole("dialog", { name: "Emoji" });
    expect(state()).toBe("|");
  });
});

it("opens the picker as a sheet for fingers, however wide the screen", async () => {
  const none = window.matchMedia;
  window.matchMedia = (q) => ({ ...none(q), matches: q === "(pointer: coarse)" });
  window.innerWidth = 844;
  const { user } = setup();
  await user.click(screen.getByRole("button", { name: "Emoji" }));
  const search = await screen.findByRole("combobox", { name: "Search emoji" });
  expect(screen.getByRole("dialog", { name: "Emoji" }).dataset.slot).toBe("sheet-content");
  expect(document.activeElement).not.toBe(search);
});

it("shows the standard emoji while the server's are slow, and keeps the marked one", async () => {
  const slow = deferred<unknown>();
  const { user, el, state } = setup({ get: () => slow.promise });
  await user.type(el, ":smi");
  expect((await options())[0]).toBe(":smiley:");
  const on = () => document.getElementById(el.getAttribute("aria-activedescendant") ?? "");
  await act(async () => slow.resolve({ emoji: [{ id: "9", name: "smi", animated: false }] }));
  await waitFor(async () => expect((await options())[0]).toBe(":smi:"));
  expect(on()?.textContent).toBe("😃:smiley:");
  await user.keyboard("{Enter}");
  expect(state()).toBe("😃|");
});
