import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { type Added, type List, MaxImage } from "@/api/gen/emoji";
import { apiError, fakeApi, me, renderApp } from "@/test/app";
import { candidates, emoji, emojiIds, emojiSection, list } from "./fixtures";
import { emojiPath, resolvePath, uploadPath } from "./model";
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
function emojiApi(gets: List[], answer: (s: Sent) => unknown = () => new Error("unexpected")) {
  const calls: string[] = [];
  const sent: Sent[] = [];
  const api = fakeApi({
    me: () => Promise.resolve(me({ sections: [emojiSection] })),
    get: <T,>(path: string) => {
      calls.push(path);
      const v = gets[Math.min(calls.length - 1, gets.length - 1)];
      return path === emojiPath
        ? Promise.resolve(v as T)
        : Promise.reject(new Error(`unexpected ${path}`));
    },
    send: <T,>(method: string, path: string, body?: unknown) => {
      const s = { method, path, body };
      sent.push(s);
      const v = answer(s);
      return v instanceof Error ? Promise.reject(v) : Promise.resolve(v as T);
    },
  });
  return { api, calls, sent };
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
    expect(await screen.findByText(`Adds rate limited until ${time}`)).toBeDefined();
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
    await user.type(screen.getByLabelText("Emoji or links"), "<:cat:1>");
    await user.click(screen.getByRole("button", { name: "Read" }));
    await user.click(await screen.findByRole("button", { name: "Add party" }));
    expect(await screen.findByText("Rate limited.")).toBeDefined();
    expect(await screen.findByText(/^Adds rate limited until/)).toBeDefined();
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
});
