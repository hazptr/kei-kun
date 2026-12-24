import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { type Added, type List, MaxImage, PathSearch } from "@/api/gen/emoji";
import { apiError, fakeApi, me, renderApp } from "@/test/app";
import {
  candidate,
  candidates,
  emoji,
  emojiIds,
  emojiSection,
  hotResults,
  list,
  searchResults,
  sevenTvIds,
} from "./fixtures";
import { apiBase, emojiPath, resolvePath, searchPath, uploadPath } from "./model";
import { section } from "./routes";

interface Sent {
  readonly method: string;
  readonly path: string;
  readonly body: unknown;
}

/**
 * A fake API for the page: GET /emoji answers each of `gets` in turn (the last one again), every
 * other call `answer`; both recorded.
 */
function emojiApi(
  gets: List[],
  answer: (s: Sent) => unknown = () => new Error("unexpected"),
  search: (path: string) => unknown = (path) => new Error(`unexpected ${path}`),
) {
  const calls: string[] = [];
  const searches: string[] = [];
  const sent: Sent[] = [];
  const api = fakeApi({
    me: () => Promise.resolve(me({ sections: [emojiSection] })),
    get: <T,>(path: string) => {
      if (path !== emojiPath) {
        searches.push(path);
        const v = search(path);
        return v instanceof Error ? Promise.reject(v) : Promise.resolve(v as T);
      }
      calls.push(path);
      const v = gets[Math.min(calls.length - 1, gets.length - 1)];
      return Promise.resolve(v as T);
    },
    send: <T,>(method: string, path: string, body?: unknown) => {
      const s = { method, path, body };
      sent.push(s);
      const v = answer(s);
      return v instanceof Error ? Promise.reject(v) : Promise.resolve(v as T);
    },
  });
  return { api, calls, searches, sent };
}

function render(api: ReturnType<typeof emojiApi>["api"]) {
  return renderApp(api, { path: "/m/emoji", sections: [section] });
}

function grid(): HTMLElement {
  return screen.getByRole("region", { name: "Server emoji" });
}

function added(name: string): Added {
  return { emoji: emoji({ id: "1215000000000000499", name }) };
}

/** A PNG's first bytes padded to `size`: enough for the picker and the preview. */
function png(name: string, size = 64): File {
  const bytes = new Uint8Array(size);
  bytes.set([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
  return new File([bytes], name, { type: "image/png" });
}

describe("emoji page", () => {
  it("shows the slots and the server's emoji from Discord's CDN", async () => {
    const { api } = emojiApi([list()]);
    render(api);
    expect(await screen.findByRole("heading", { level: 1, name: "Emoji" })).toBeDefined();
    expect(await screen.findByText("Static: 37/50 · Animated: 12/50")).toBeDefined();
    const tiles = within(grid()).getAllByRole("listitem");
    expect(tiles.map((li) => li.textContent)).toEqual([
      "dance",
      "lostUnavailable",
      "sub_hypeIntegration",
      "wave",
    ]);
    const dance = within(grid()).getByRole("img", { name: "dance" });
    expect(dance.getAttribute("src")).toBe(
      `https://cdn.discordapp.com/emojis/${emojiIds.dance}.webp?size=64&animated=true`,
    );
    expect(within(grid()).getByRole("img", { name: "wave" }).getAttribute("src")).toBe(
      `https://cdn.discordapp.com/emojis/${emojiIds.wave}.webp?size=64`,
    );
    expect(tiles[0]?.getAttribute("title")).toBe("Added by sam");
    expect(tiles[1]?.getAttribute("title")).toBe("Added by rowan\nUnavailable");
    expect(tiles[2]?.getAttribute("title")).toBe("Integration");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("is read-only without emoji.add", async () => {
    const { api } = emojiApi([list({ canAdd: false })]);
    render(api);
    await within(await screen.findByRole("region", { name: "Server emoji" })).findByText("wave");
    expect(screen.queryByRole("region", { name: "Add emoji" })).toBeNull();
    expect(screen.queryByRole("button", { name: /Add/ })).toBeNull();
  });

  it("says when the server has no emoji", async () => {
    const { api } = emojiApi([list({ emoji: [], static: { used: 0, max: 50 } })]);
    render(api);
    expect(await screen.findByText("No emoji")).toBeDefined();
  });

  it("shows the pause while adds are rate limited", async () => {
    const until = "2026-12-21T14:05:09Z";
    const { api } = emojiApi([list({ pausedUntil: until })]);
    render(api);
    const time = new Date(until).toLocaleTimeString(undefined, {
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
    });
    expect(await screen.findByText(`Writes paused until ${time}`)).toBeDefined();
  });

  it("shows the list's failure", async () => {
    const api = fakeApi({
      me: () => Promise.resolve(me({ sections: [emojiSection] })),
      get: () => Promise.reject(apiError(503, "discord_unavailable", "Discord unavailable.")),
    });
    renderApp(api, { path: "/m/emoji", sections: [section] });
    expect(await screen.findByText("Discord unavailable.")).toBeDefined();
  });

  it("reads a paste into rows and adds each under its name", async () => {
    const { api, calls, sent } = emojiApi([list(), list({ static: { used: 38, max: 50 } })], (s) =>
      s.path === resolvePath ? { candidates } : added("kitty"),
    );
    const { user } = render(api);
    await screen.findByText("Static: 37/50 · Animated: 12/50");
    await user.click(screen.getByRole("radio", { name: "Paste" }));
    const read = screen.getByRole("button", { name: "Read" });
    expect(read.hasAttribute("disabled")).toBe(true);
    await user.type(screen.getByLabelText("Emoji or links"), "<:cat:1> <a:party:2> link");
    await user.click(read);
    expect(sent[0]).toEqual({
      method: "POST",
      path: resolvePath,
      body: { text: "<:cat:1> <a:party:2> link" },
    });

    const cat = await screen.findByRole("textbox", { name: "Name: cat" });
    expect((cat as HTMLInputElement).value).toBe("cat");
    expect((screen.getByRole("textbox", { name: "Name: party" }) as HTMLInputElement).value).toBe(
      "party",
    );
    // A link has no name: Add waits for one.
    const link = screen.getByRole("textbox", { name: "Name: Link" });
    expect((link as HTMLInputElement).value).toBe("");
    expect(screen.getByRole("button", { name: "Add Link" }).hasAttribute("disabled")).toBe(true);
    await user.type(link, "x");
    expect(screen.getByRole("button", { name: "Add Link" }).hasAttribute("disabled")).toBe(true);
    await user.type(link, "y");
    expect(screen.getByRole("button", { name: "Add Link" }).hasAttribute("disabled")).toBe(false);

    await user.clear(cat);
    await user.type(cat, "kitty");
    await user.click(screen.getByRole("button", { name: "Add cat" }));
    expect(sent[1]).toEqual({
      method: "POST",
      path: emojiPath,
      body: { source: "discord", ref: `s:${emojiIds.cat}:cat`, name: "kitty" },
    });
    expect(await screen.findByText("Added")).toBeDefined();
    expect(screen.queryByRole("button", { name: "Add cat" })).toBeNull();
    // The slots move with the add.
    expect(await screen.findByText("Static: 38/50 · Animated: 12/50")).toBeDefined();
    expect(calls).toHaveLength(2);
  });

  it("shows a paste's refusal", async () => {
    const { api } = emojiApi([list()], () =>
      apiError(409, "refused", 'Not an emoji or emoji link: "hi"'),
    );
    const { user } = render(api);
    await screen.findByText("Static: 37/50 · Animated: 12/50");
    await user.click(screen.getByRole("radio", { name: "Paste" }));
    await user.type(screen.getByLabelText("Emoji or links"), "hi");
    await user.click(screen.getByRole("button", { name: "Read" }));
    expect(await screen.findByText('Not an emoji or emoji link: "hi"')).toBeDefined();
  });

  it("shows an add's refusal beside its row and reloads the list for the pause", async () => {
    const until = "2026-12-21T14:05:09Z";
    const { api, calls } = emojiApi([list(), list({ pausedUntil: until })], (s) =>
      s.path === resolvePath ? { candidates } : apiError(409, "refused", "Rate limited."),
    );
    const { user } = render(api);
    await screen.findByText("Static: 37/50 · Animated: 12/50");
    await user.click(screen.getByRole("radio", { name: "Paste" }));
    await user.type(screen.getByLabelText("Emoji or links"), "<:cat:1>");
    await user.click(screen.getByRole("button", { name: "Read" }));
    await user.click(await screen.findByRole("button", { name: "Add party" }));
    expect(await screen.findByText("Rate limited.")).toBeDefined();
    expect(await screen.findByText(/^Writes paused until/)).toBeDefined();
    expect(calls).toHaveLength(2);
    // The row can try again.
    expect(screen.getByRole("button", { name: "Add party" }).hasAttribute("disabled")).toBe(false);
  });

  it("uploads a file under its name, with a preview", async () => {
    const { api, sent } = emojiApi([list()], () => added("cat_face"));
    const { user } = render(api);
    await screen.findByText("Static: 37/50 · Animated: 12/50");
    await user.click(screen.getByRole("radio", { name: "Upload" }));
    const file = png("cat face.png");
    await user.upload(screen.getByLabelText("File"), file);
    const name = screen.getByRole("textbox", { name: "Name" }) as HTMLInputElement;
    expect(name.value).toBe("catface");
    const preview = await screen.findByRole("img", { name: "Preview" });
    expect(preview.getAttribute("src")).toMatch(/^data:image\/png;base64,/);
    await user.clear(name);
    await user.type(name, "cat_face");
    await user.click(screen.getByRole("button", { name: "Add" }));
    expect(await screen.findByRole("status")).toHaveProperty("textContent", "Added: cat_face");
    expect(sent).toHaveLength(1);
    expect(sent[0]?.path).toBe(uploadPath);
    const body = sent[0]?.body;
    expect(body).toBeInstanceOf(FormData);
    expect((body as FormData).get("name")).toBe("cat_face");
    expect((body as FormData).get("file")).toBeInstanceOf(File);
    // The form is empty for the next file.
    await waitFor(() => expect(name.value).toBe(""));
    expect(screen.queryByRole("img", { name: "Preview" })).toBeNull();
  });

  it("refuses a file over 256 KiB before sending it", async () => {
    const { api, sent } = emojiApi([list()]);
    const { user } = render(api);
    await screen.findByText("Static: 37/50 · Animated: 12/50");
    await user.click(screen.getByRole("radio", { name: "Upload" }));
    await user.upload(screen.getByLabelText("File"), png("big.png", MaxImage + 1));
    expect(await screen.findByText("Over 256 KiB.")).toBeDefined();
    expect(screen.getByRole("button", { name: "Add" }).hasAttribute("disabled")).toBe(true);
    expect(screen.queryByRole("img", { name: "Preview" })).toBeNull();
    expect(sent).toHaveLength(0);
  });

  it("shows an upload's refusal", async () => {
    const { api } = emojiApi([list()], () => apiError(409, "refused", "Name in use: :wave:."));
    const { user } = render(api);
    await screen.findByText("Static: 37/50 · Animated: 12/50");
    await user.click(screen.getByRole("radio", { name: "Upload" }));
    await user.upload(screen.getByLabelText("File"), png("wave.png"));
    await user.click(screen.getByRole("button", { name: "Add" }));
    expect(await screen.findByText("Name in use: :wave:.")).toBeDefined();
  });

  it("searches 7TV, previews through the bot and adds the pick under its name", async () => {
    const { api, searches, sent } = emojiApi(
      [list(), list({ animated: { used: 13, max: 50 } })],
      () => added("kitty"),
      (path) => (path.includes("period=") ? hotResults() : searchResults()),
    );
    const { user } = render(api);
    await screen.findByText("Static: 37/50 · Animated: 12/50");
    expect(screen.getByRole("radio", { name: "Search" }).getAttribute("aria-checked")).toBe("true");
    await screen.findByRole("button", { name: "Pick catKISS" });
    await user.type(screen.getByRole("searchbox", { name: "Search 7TV" }), " cat ");
    await user.click(within(screen.getByRole("main")).getByRole("button", { name: "Search" }));
    await screen.findByRole("button", { name: "Pick Cat" });
    const results = screen.getByRole("list", { name: "7TV results" });
    expect(searches).toEqual([searchPath("", 1, "week"), searchPath("cat", 1, "week")]);
    const tiles = within(results).getAllByRole("button");
    expect(tiles.map((b) => b.getAttribute("aria-label"))).toEqual([
      "Pick Cat",
      "Pick catJAM",
      "Pick huge",
    ]);
    expect(tiles[0]?.textContent).toBe("Cat96\u00a0px · 191\u00a0KiBAnimated");
    // Every preview is the bot's route, never 7TV's CDN (the CSP is unchanged).
    const imgs = Array.from(results.querySelectorAll("img"));
    expect(imgs).toHaveLength(3);
    for (const img of imgs) {
      expect(img.getAttribute("src")).toMatch(/^\/api\/m\/emoji\/emoji\/preview\/7tv\//);
    }
    // One over 256 KiB can't be picked.
    expect(tiles[2]?.hasAttribute("disabled")).toBe(true);
    expect(tiles[2]?.textContent).toContain("Over 256 KiB");

    // A pick scrolls its name row into view and focuses the name (on a phone it sits above
    // the grid).
    const scrolled = vi.fn();
    Element.prototype.scrollIntoView = scrolled;
    await user.click(tiles[0] as HTMLElement);
    expect(tiles[0]?.getAttribute("aria-pressed")).toBe("true");
    const name = screen.getByRole("textbox", { name: "Name" }) as HTMLInputElement;
    expect(name.value).toBe("Cat");
    expect(document.activeElement).toBe(name);
    expect(scrolled).toHaveBeenCalledWith({ block: "nearest" });
    Reflect.deleteProperty(Element.prototype, "scrollIntoView");
    await user.clear(name);
    await user.type(name, "kitty");
    await user.click(screen.getByRole("button", { name: "Add Cat" }));
    expect(sent[0]).toEqual({
      method: "POST",
      path: emojiPath,
      body: { source: "7tv", ref: sevenTvIds.cat, name: "kitty" },
    });
    expect(await screen.findByRole("status")).toHaveProperty("textContent", "Added: kitty");
    expect(await screen.findByText("Static: 37/50 · Animated: 13/50")).toBeDefined();
  });

  it("pages through results", async () => {
    const { api, searches } = emojiApi([list()], undefined, (path) =>
      path === searchPath("", 1, "week") ? searchResults() : searchResults({ page: 2, items: [] }),
    );
    const { user } = render(api);
    await screen.findByText("Static: 37/50 · Animated: 12/50");
    expect(await screen.findByText("Page 1 of 3")).toBeDefined();
    // An empty query submitted is the hot list already shown: nothing sent.
    await user.click(within(screen.getByRole("main")).getByRole("button", { name: "Search" }));
    expect(screen.getByRole("button", { name: "Previous page" }).hasAttribute("disabled")).toBe(
      true,
    );
    await user.click(screen.getByRole("button", { name: "Next page" }));
    expect(await screen.findByText("No results")).toBeDefined();
    expect(searches).toEqual([searchPath("", 1, "week"), searchPath("", 2, "week")]);
  });

  it("shows 7TV's hot list on open, this week's by default", async () => {
    const { api, searches } = emojiApi([list()], undefined, () => hotResults());
    render(api);
    expect(await screen.findByRole("heading", { name: "Hot on 7TV", level: 3 })).toBeDefined();
    const group = screen.getByRole("radiogroup", { name: "Period" });
    expect(
      within(group)
        .getAllByRole("radio")
        .map((r) => [r.textContent, r.getAttribute("aria-checked")]),
    ).toEqual([
      ["Today", "false"],
      ["This week", "true"],
      ["This month", "false"],
      ["All time", "false"],
    ]);
    await screen.findByRole("button", { name: "Pick catKISS" });
    expect(searches).toEqual([`${apiBase}${PathSearch}?q=&page=1&period=week`]);
  });

  it("changes the period from page 1, keeping the pick", async () => {
    const { api, searches } = emojiApi([list()], undefined, (path) =>
      path.includes("page=2") ? hotResults({ page: 2 }) : hotResults(),
    );
    const { user } = render(api);
    await user.click(await screen.findByRole("button", { name: "Pick catKISS" }));
    await user.click(screen.getByRole("button", { name: "Next page" }));
    await screen.findByText("Page 2 of 50");
    await user.click(screen.getByRole("radio", { name: "Today" }));
    await screen.findByText("Page 1 of 50");
    expect(searches).toEqual([
      searchPath("", 1, "week"),
      searchPath("", 2, "week"),
      searchPath("", 1, "day"),
    ]);
    expect(screen.getByRole("radio", { name: "Today" }).getAttribute("aria-checked")).toBe("true");
    expect((screen.getByRole("textbox", { name: "Name" }) as HTMLInputElement).value).toBe(
      "catKISS",
    );
  });

  it("takes a query of white space the bot folds away (U+0085) as the hot list", async () => {
    const { api, searches } = emojiApi([list()], undefined, (path) =>
      path.includes("period=") ? hotResults() : searchResults(),
    );
    const { user } = render(api);
    await screen.findByRole("button", { name: "Pick catKISS" });
    const box = screen.getByRole("searchbox", { name: "Search 7TV" });
    await user.type(box, "cat");
    await user.click(within(screen.getByRole("main")).getByRole("button", { name: "Search" }));
    await screen.findByRole("button", { name: "Pick Cat" });
    expect(screen.queryByRole("heading", { name: "Hot on 7TV" })).toBeNull();
    await user.clear(box);
    await user.type(box, "\u0085");
    await user.click(within(screen.getByRole("main")).getByRole("button", { name: "Search" }));
    expect(await screen.findByRole("heading", { name: "Hot on 7TV" })).toBeDefined();
    expect(screen.getByRole("radiogroup", { name: "Period" })).toBeDefined();
    await screen.findByRole("button", { name: "Pick catKISS" });
    expect(searches.at(-1)).toBe(searchPath("\u0085", 1, "week"));
    expect(searches.at(-1)).toContain("period=week");
  });

  it("hides the hot list for a query and brings it back for an empty one", async () => {
    const { api, searches } = emojiApi([list()], undefined, (path) =>
      path.includes("period=") ? hotResults() : searchResults(),
    );
    const { user } = render(api);
    await user.click(await screen.findByRole("radio", { name: "This month" }));
    await screen.findByRole("button", { name: "Pick catKISS" });
    const box = screen.getByRole("searchbox", { name: "Search 7TV" });
    await user.type(box, "cat");
    await user.click(within(screen.getByRole("main")).getByRole("button", { name: "Search" }));
    await screen.findByRole("button", { name: "Pick Cat" });
    expect(screen.queryByRole("heading", { name: "Hot on 7TV" })).toBeNull();
    expect(screen.queryByRole("radiogroup", { name: "Period" })).toBeNull();
    expect(searches.at(-1)).toBe(`${apiBase}${PathSearch}?q=cat&page=1`);
    await user.clear(box);
    await user.type(box, "  ");
    await user.click(within(screen.getByRole("main")).getByRole("button", { name: "Search" }));
    expect(await screen.findByRole("heading", { name: "Hot on 7TV" })).toBeDefined();
    expect(screen.getByRole("radio", { name: "This month" }).getAttribute("aria-checked")).toBe(
      "true",
    );
    await screen.findByRole("button", { name: "Pick catKISS" });
    expect(searches).toEqual([
      searchPath("", 1, "week"),
      searchPath("", 1, "month"),
      searchPath("cat", 1, "month"),
    ]);
  });

  it("shows a search's refusal and 7TV's outage", async () => {
    const until = "2026-12-21T14:05:09Z";
    const { api } = emojiApi([list({ sevenTvDownUntil: until })], undefined, () =>
      apiError(503, "source_busy", "7TV search busy."),
    );
    const { user } = render(api);
    const time = new Date(until).toLocaleTimeString(undefined, {
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
    });
    expect(await screen.findByText(`7TV unavailable until ${time}`)).toBeDefined();
    await user.type(screen.getByRole("searchbox", { name: "Search 7TV" }), "cat");
    await user.click(within(screen.getByRole("main")).getByRole("button", { name: "Search" }));
    expect(await screen.findByText("7TV search busy.")).toBeDefined();
  });

  it("hides Search while 7TV is off", async () => {
    const { api } = emojiApi([list({ sources: { sevenTv: false, bttv: true } })]);
    render(api);
    await screen.findByText("Static: 37/50 · Animated: 12/50");
    expect(screen.queryByRole("radio", { name: "Search" })).toBeNull();
    expect(screen.getByRole("radio", { name: "Paste" }).getAttribute("aria-checked")).toBe("true");
    expect(screen.getByLabelText("Emoji or links")).toBeDefined();
  });

  it("adds a pasted 7TV link by its source", async () => {
    const seven = candidate({
      source: "7tv",
      ref: sevenTvIds.cat,
      id: sevenTvIds.cat,
      animated: true,
      name: "Cat",
      preview: `/api/m/emoji/emoji/preview/7tv/${sevenTvIds.cat}`,
    });
    const { api, sent } = emojiApi([list()], (s) =>
      s.path === resolvePath ? { candidates: [seven] } : added("Cat"),
    );
    const { user } = render(api);
    await screen.findByText("Static: 37/50 · Animated: 12/50");
    await user.click(screen.getByRole("radio", { name: "Paste" }));
    await user.type(
      screen.getByLabelText("Emoji or links"),
      `https://7tv.app/emotes/${sevenTvIds.cat}`,
    );
    await user.click(screen.getByRole("button", { name: "Read" }));
    await user.click(await screen.findByRole("button", { name: "Add Cat" }));
    expect(sent[1]?.body).toEqual({ source: "7tv", ref: sevenTvIds.cat, name: "Cat" });
  });
});
