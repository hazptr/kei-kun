import { QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { type FormEvent, useState } from "react";
import { describe, expect, it, vi } from "vitest";
import type { EmojiChoice } from "@/api/gen/dashboard";
import { ApiContext } from "@/app/api";
import { createQueryClient } from "@/app/query";
import { apiError, deferred, fakeApi } from "@/test/app";
import { type Offers, PostText, type PostTextProps } from "./post-text";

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

  it("is a text box, and a combobox while the list is there", async () => {
    const { user, el } = setup();
    expect(el).toBe(screen.getByRole("textbox", { name: "Text" }));
    await user.type(el, ":smi");
    const box = await list();
    expect(el).toBe(screen.getByRole("combobox", { name: "Text" }));
    expect(el.getAttribute("aria-expanded")).toBe("true");
    expect(el.getAttribute("aria-controls")).toBe(box.id);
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

it("puts in nothing that a length limit would cut", async () => {
  const { user, el, state } = setup({ field: { multiline: false, maxLength: 6 } });
  await user.type(el, ":wav");
  await list();
  await user.keyboard("{Enter}");
  expect(state()).toBe(":wav|");
});
