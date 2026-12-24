import { cleanup, screen, waitFor, within } from "@testing-library/react";
import { type ComponentType, useState } from "react";
import { afterEach, describe, expect, it } from "vitest";
import type { Embed } from "@/api/gen/reply";
import type { Offers } from "@/components/post-text/post-text";
import { fakeApi, me, renderApp, settled } from "@/test/app";
import type { MentionNames } from "./discord-markdown";
import { EmbedEditor, EmbedPreview } from "./embed";
import { tagFills } from "./fill-ins";

afterEach(cleanup);

const ana = "1188000000000000472";

/** `element` as a page of the app. */
function page(Page: ComponentType) {
  const asked: string[] = [];
  const api = fakeApi({
    me: () => Promise.resolve(me({ sections: [{ name: "x", title: "X", cap: "dashboard.use" }] })),
    get: <T,>(path: string) => {
      asked.push(path);
      if (path === "/api/emoji") {
        return Promise.resolve({ emoji: [{ id: "1", name: "smug_cat", animated: false }] } as T);
      }
      if (path === "/roles") {
        return Promise.resolve({ roles: [{ id: "7", name: "Helper", color: 0 }] } as T);
      }
      if (path === "/channels") {
        return Promise.resolve({ channels: [{ id: "8", name: "help", type: 0 }] } as T);
      }
      return Promise.resolve({
        items: [{ id: ana, name: "ana", avatar: "", left: false }],
      } as T);
    },
  });
  const sections = [{ name: "x", routes: [{ index: true, element: <Page /> }] }];
  return { ...renderApp(api, { path: "/m/x", sections }), asked };
}

function preview(embed: Embed, names?: MentionNames) {
  return page(() => <EmbedPreview embed={embed} {...(names !== undefined && { names })} />);
}

const figure = () => screen.findByRole("figure", { name: "Embed preview" });

describe("embed preview", () => {
  it("draws Markdown as elements and HTML as text", async () => {
    preview({
      title: "**Rules** <@100>",
      description:
        "# Start\n<img src=x onerror=alert(1)> **b** [site](https://example.org/a) [bad](javascript:alert(1))\n- one\n- two\n> q\n```\ncode\n```",
      footer: { text: "**plain**" },
    });
    const f = await figure();
    expect(within(f).getByText("Rules").tagName).toBe("STRONG");
    expect(f.textContent).toContain("Rules <@100>"); // a title names no one
    expect(f.textContent).toContain("<img src=x onerror=alert(1)>");
    expect(f.querySelector("img")).toBeNull();
    const links = within(f).getAllByRole("link");
    expect(links.map((a) => a.getAttribute("href"))).toEqual(["https://example.org/a"]);
    expect(links[0]?.getAttribute("rel")).toBe("noopener noreferrer");
    expect(
      within(f)
        .getAllByRole("listitem")
        .map((li) => li.textContent),
    ).toEqual(["one", "two"]);
    expect(within(f).getByText("q").tagName).toBe("BLOCKQUOTE");
    expect(within(f).getByText("code").tagName).toBe("CODE");
    expect(within(f).getByText("**plain**")).toBeDefined();
  });

  it("names mentions: the viewer, a member looked up, the section's roles and channels", async () => {
    const { asked } = preview(
      { description: `<@100> <@${ana}> <@&7> <#8> <#9>` },
      { roles: [{ id: "7", name: "Helper" }], channels: [{ id: "8", name: "rules" }] },
    );
    const f = await figure();
    await waitFor(() => expect(f.textContent).toBe("@Rowan @ana @Helper #rules #9"));
    expect(asked.filter((p) => p.includes("q="))).toHaveLength(1);
  });

  it("names a channel in the title and field names, and shows other mentions' code", async () => {
    const text = "<#8> <@100>";
    preview(
      { title: text, fields: [{ name: text, value: "v" }], author: { name: text } },
      { channels: [{ id: "8", name: "rules" }] },
    );
    const f = await figure();
    expect(within(f).getAllByText("#rules")).toHaveLength(2);
    expect(f.textContent).toBe("<#8> <@100>#rules <@100>#rules <@100>v");
  });

  it("draws a role's mention in its color", async () => {
    preview(
      { description: "<@&7> <@&8>" },
      {
        roles: [
          { id: "7", name: "Helper", color: 0x00ff7f },
          { id: "8", name: "Plain", color: 0 },
        ],
      },
    );
    const f = await figure();
    expect(within(f).getByText("@Helper").getAttribute("style")).toContain("#00ff7f");
    expect(within(f).getByText("@Plain").getAttribute("style")).toBeNull();
  });

  it("shows times in the viewer's zone", async () => {
    preview({ description: "<t:1765584000:D>" });
    const time = within(await figure()).getByText(
      new Date(1765584000000).toLocaleDateString(undefined, {
        year: "numeric",
        month: "long",
        day: "numeric",
      }),
    );
    expect(time.getAttribute("datetime")).toBe("2025-12-13T00:00:00.000Z");
  });

  it("opens a spoiler by keyboard and keeps the focus there", async () => {
    const { user } = preview({ description: "a ||[secret](https://example.org)||" });
    const f = await figure();
    expect(within(f).queryByRole("link")).toBeNull();
    const spoiler = within(f).getByRole("button", { name: "Spoiler" });
    spoiler.focus();
    await user.keyboard("{Enter}");
    expect(within(f).getByRole("link", { name: "secret" })).toBeDefined();
    expect(f.contains(document.activeElement)).toBe(true);
  });
});

const offers: Offers = {
  emoji: "all",
  roles: { key: ["x", "roles"], path: "/roles" },
  channels: { key: ["x", "channels"], path: "/channels" },
};

describe("embed editor", () => {
  function editor(first: Embed) {
    const set: { refuse: (v: boolean) => void } = { refuse: () => undefined };
    const shown = page(() => {
      const [value, setValue] = useState(first);
      const [refused, setRefused] = useState(false);
      set.refuse = setRefused;
      return (
        <EmbedEditor id="e" value={value} offers={offers} refused={refused} onChange={setValue} />
      );
    });
    return { ...shown, set };
  }
  const part = (name: string) => screen.findByRole("button", { name: new RegExp(`^${name}`) });
  const isOpen = (b: HTMLElement) => b.getAttribute("aria-expanded") === "true";

  it("folds the empty parts and opens the filled ones", async () => {
    editor({ title: "t", footer: { text: "f" }, color: 0xff0000 });
    expect(isOpen(await part("Footer"))).toBe(true);
    expect(isOpen(await part("Color"))).toBe(true);
    for (const name of ["Author", "Fields", "Images"]) {
      expect(isOpen(await part(name))).toBe(false);
    }
    expect(screen.queryByRole("textbox", { name: "Author" })).toBeNull();
  });

  it("opens and folds by keyboard, a folded part saying what it holds", async () => {
    const { user } = editor({});
    const author = await part("Author");
    author.focus();
    await user.keyboard("{Enter}{Tab}Ana");
    const input = screen.getByRole("textbox", { name: "Author" }) as HTMLInputElement;
    expect(input.value).toBe("Ana");
    // Emptied, it stays open under the cursor.
    await user.clear(input);
    expect(isOpen(author)).toBe(true);
    await user.type(input, "Bo");
    author.focus();
    await user.keyboard(" ");
    expect(isOpen(author)).toBe(false);
    expect(author.textContent).toBe("AuthorBo");
  });

  it("keeps a wrong part open", async () => {
    const { user } = editor({});
    const color = await part("Color");
    await user.click(color);
    await user.type(screen.getByRole("textbox", { name: "Color" }), "re");
    await user.click(color);
    expect(isOpen(color)).toBe(true);
    const field = screen.getByRole("textbox", { name: "Color" });
    expect(field.getAttribute("aria-invalid")).toBe("true");
    await user.clear(field);
    await user.click(color);
    expect(isOpen(color)).toBe(false);
  });

  it("asks for the name an icon needs, and says both once folded", async () => {
    const { user } = editor({});
    const author = await part("Author");
    await user.click(author);
    const name = screen.getByRole("textbox", { name: "Author" });
    await user.type(screen.getByRole("textbox", { name: "Author icon link" }), "https://i");
    expect(name.getAttribute("aria-invalid")).toBe("true");
    expect(screen.getByText("Required")).toBeDefined();
    await user.type(name, "Bo");
    expect(screen.queryByText("Required")).toBeNull();
    await user.click(author);
    expect(author.textContent).toBe("AuthorBo · https://i");
  });

  it("opens what is filled when the server refuses the embed", async () => {
    const { user, set } = editor({ image: { url: "https://bad" } });
    const images = await part("Images");
    await user.click(images);
    expect(isOpen(images)).toBe(false);
    set.refuse(true);
    await waitFor(() => expect(isOpen(images)).toBe(true));
    expect(isOpen(await part("Footer"))).toBe(false);
  });

  it("moves the focus to an added field, and to Add field after a removal", async () => {
    const { user } = editor({});
    await user.click(await part("Fields"));
    await user.click(screen.getByRole("button", { name: "Add field" }));
    expect(document.activeElement).toBe(screen.getByRole("textbox", { name: "Field name" }));
    await user.click(screen.getByRole("button", { name: "Remove field 1" }));
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Add field" }));
  });

  it("offers the server's emoji but in the author and the footer, and none in links", async () => {
    const all = { title: "t", url: "https://example.org", author: { name: "a" } };
    const { user } = editor({ ...all, footer: { text: "f" }, fields: [{ name: "n", value: "v" }] });
    const shows = async (name: string) => {
      const field = screen.getByLabelText(name);
      await user.clear(field);
      await user.type(field, ":smug");
      await settled();
      const found = screen.queryByRole("option", { name: ":smug_cat:" }) !== null;
      await user.clear(field);
      return found;
    };
    await part("Footer");
    await user.type(screen.getByRole("textbox", { name: "Title" }), " :smug");
    await screen.findByRole("option", { name: ":smug_cat:" }); // the emoji are in
    for (const name of ["Title", "Description", "Field name", "Field value"]) {
      expect([name, await shows(name)]).toEqual([name, true]);
    }
    for (const name of ["Author", "Footer", "Title link", "Author icon link"]) {
      expect([name, await shows(name)]).toEqual([name, false]);
    }
    // Mentions only where Discord shows their names.
    const mentions = async (name: string, typed = "@help", option = "@Helper") => {
      const field = screen.getByLabelText(name);
      await user.type(field, typed);
      await settled();
      const found = screen.queryByRole("option", { name: option }) !== null;
      await user.clear(field);
      return found;
    };
    for (const name of ["Description", "Field value"]) {
      expect([name, await mentions(name)]).toEqual([name, true]);
    }
    for (const name of ["Title", "Field name", "Author", "Footer", "Title link"]) {
      expect([name, await mentions(name)]).toEqual([name, false]);
    }
    for (const name of ["Title", "Description", "Field name", "Field value"]) {
      expect([name, await mentions(name, "#he", "help")]).toEqual([name, true]);
    }
    for (const name of ["Author", "Footer", "Title link"]) {
      expect([name, await mentions(name, "#he", "help")]).toEqual([name, false]);
    }
    // One button for each text, none for a link.
    expect(screen.getAllByRole("button", { name: "Emoji" })).toHaveLength(6);
  });

  it("lists a mention only in the description and field values, and never as a ping", async () => {
    const all = { title: "t", url: "https://example.org", author: { name: "a" } };
    const first = { ...all, footer: { text: "f" }, fields: [{ name: "n", value: "v" }] };
    const { user } = page(() => {
      const [value, setValue] = useState<Embed>(first);
      const text = { fills: tagFills };
      return <EmbedEditor id="e" value={value} offers={text} refused={false} onChange={setValue} />;
    });
    const listed = async (name: string) => {
      const field = screen.getByLabelText(name);
      await user.clear(field);
      await user.type(field, "{{");
      const found = (await screen.findAllByRole("option")).map((o) => o.textContent ?? "");
      await user.clear(field);
      return found.filter((x) => /^\{(mention|channel)\}/.test(x));
    };
    await part("Footer");
    for (const name of ["Description", "Field value"]) {
      const [mention, channel] = await listed(name);
      expect([name, mention]).toEqual([name, expect.stringContaining("mentions the member")]);
      expect(channel).toBeDefined();
    }
    const channel = expect.stringContaining("the channel");
    for (const [name, want] of [
      ["Title", [channel]],
      ["Field name", [channel]],
      ["Author", []],
      ["Footer", []],
      ["Title link", []],
    ] as const) {
      expect([name, await listed(name)]).toEqual([name, want]);
      // One already there is filled in, so not "Sent as written".
      await user.type(screen.getByLabelText(name), "{{mention}");
      await settled();
      expect(screen.queryByText(/^Sent as written/)).toBeNull();
    }
  });
});
