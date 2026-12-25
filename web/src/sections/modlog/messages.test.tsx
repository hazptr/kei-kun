import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Members } from "@/api/gen/dashboard";
import {
  type Channels,
  type FileCopy,
  MaxFilterIDs,
  type MessageEntry,
  type MessageFile,
  type Messages,
} from "@/api/gen/modlog";
import type { Person } from "@/api/gen/people";
import { apiError, deferred, dropFocus, fakeApi, me, refetched, renderApp } from "@/test/app";
import { messagesQuery } from "./model";
import { section } from "./routes";

const sora = "1188000000000000101";
const mint = "1188000000000000202";
const general = "1200000000000000010";
const dev = "1200000000000000020";
const area = "1200000000000000030";
const thread = "1200000000000000099";
const list = "/api/m/modlog/messages";
const channelsPath = "/api/m/modlog/channels";

const now = new Date(2026, 11, 13, 18, 0);
const local = (day: number, h: number, m: number) => new Date(2026, 11, day, h, m).toISOString();

function entry(over: Partial<MessageEntry> = {}): MessageEntry {
  return {
    id: 1,
    kind: "deleted",
    messageId: "1300000000000000001",
    channelId: general,
    parentId: null,
    authorId: sora,
    cached: true,
    bulk: false,
    content: "hello",
    after: null,
    attachments: [],
    afterAttachments: null,
    sentAt: local(13, 16, 0),
    at: local(13, 16, 27),
    jump: `https://discord.com/channels/1/${general}`,
    ...over,
  };
}

function person(id: string, name: string, over: Partial<Person> = {}): Person {
  return { id, name, avatar: "", left: false, ...over };
}

const people = { [sora]: person(sora, "sora.k"), [mint]: person(mint, "mint_tea") };

const weekAgo = new Date(2026, 11, 6, 18, 0).toISOString();

function page(items: MessageEntry[], next = "", over: Partial<Messages> = {}): Messages {
  return { items, next, people, from: weekAgo, threads: {}, ...over };
}

const channels: Channels = {
  channels: [
    { id: general, name: "general", type: 0, position: 0, parentId: null },
    { id: area, name: "Projects", type: 4, position: 0, parentId: null },
    { id: dev, name: "dev", type: 0, position: 1, parentId: area },
  ],
};

function file(over: Partial<MessageFile> = {}): MessageFile {
  return {
    id: "1400000000000000001",
    filename: "screenshot.png",
    url: "https://cdn.discordapp.com/attachments/1/2/screenshot.png?ex=6760c2a0&is=1&hm=abc",
    size: 245_000,
    contentType: "image/png",
    expiresAt: new Date(2026, 11, 14).toISOString(),
    copy: null,
    ...over,
  };
}

/** A file with a stored copy, its Discord link run out. */
function copied(id: string, filename: string, over: Partial<FileCopy> = {}): MessageFile {
  return file({
    id,
    filename,
    expiresAt: new Date(2026, 11, 12).toISOString(),
    copy: { state: "stored", url: `/api/m/modlog/files/${id}`, size: 1000, kind: "image", ...over },
  });
}

/** A fake API answering GETs from `answers` by path, recording each path asked. */
function listApi(answers: Record<string, unknown>) {
  const calls: string[] = [];
  const api = fakeApi({
    me: () =>
      Promise.resolve(
        me({ sections: [{ name: "modlog", title: "Messages", cap: "dashboard.use" }] }),
      ),
    get: <T,>(path: string) => {
      calls.push(path);
      const v =
        path === channelsPath
          ? channels
          : (answers[path] ?? (path.startsWith(list) ? answers["*"] : undefined));
      if (v instanceof Error) {
        return Promise.reject(v);
      }
      return v === undefined
        ? Promise.reject(new Error(`unexpected ${path}`))
        : Promise.resolve(v as T);
    },
  });
  return { api, calls: () => calls.filter((c) => c !== channelsPath) };
}

function open(api: ReturnType<typeof fakeApi>, path = "/m/modlog/messages") {
  return renderApp(api, { path, sections: [section] });
}

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now });
});

afterEach(() => {
  vi.useRealTimers();
});

describe("messages page", () => {
  it("lays entries out as a chat: day dividers, one header per run of an author", async () => {
    const { api, calls } = listApi({
      [list]: page(
        [
          entry({ id: 6, bulk: true, content: "FREE nitro", at: local(13, 16, 28) }),
          entry({
            id: 5,
            channelId: thread,
            parentId: dev,
            content: "in a thread",
            at: local(13, 16, 25),
          }),
          entry({ id: 4, authorId: mint, content: "mint's", at: local(13, 15, 0) }),
          entry({ id: 3, content: "later run", at: local(13, 9, 14) }),
          entry({ id: 2, content: "yesterday's", at: local(12, 22, 20) }),
          entry({ id: 1, authorId: null, cached: false, content: "", at: local(12, 19, 40) }),
        ],
        "",
        { threads: { [thread]: "crash-reports" } },
      ),
    });
    open(api);
    const today = await screen.findByRole("region", { name: "Today" });
    const yesterday = screen.getByRole("region", { name: "Yesterday" });
    expect(screen.getByRole("heading", { name: "Messages", level: 1 })).toBeDefined();
    // Today: sora (6, 5), mint (4), sora again (3, over 7 minutes later).
    // Each header's name opens the member page.
    const todayHeaders = within(today)
      .getAllByRole("link", { name: /^(sora\.k|mint_tea)$/ })
      .map((l) => [l.textContent, l.getAttribute("href")]);
    expect(todayHeaders).toEqual([
      ["sora.k", `/members/${sora}`],
      ["mint_tea", `/members/${mint}`],
      ["sora.k", `/members/${sora}`],
    ]);
    expect(within(today).getAllByRole("article")).toHaveLength(4);
    expect(within(today).getByText("Bulk")).toBeDefined();
    expect(within(today).getAllByRole("link", { name: "Filter by #general" })).toHaveLength(3);
    // A thread's entry names its channel and marks the thread.
    const inThread = within(today).getByText("in a thread").closest("article");
    expect(inThread?.textContent).toContain("#devcrash-reports");
    // Yesterday: sora, then an uncached delete under its own header, which alone says so.
    expect(within(yesterday).getAllByRole("article")).toHaveLength(2);
    expect(within(yesterday).getAllByText("Not kept")).toHaveLength(1);
    expect(calls()).toEqual([list]);
    expect(screen.getByText("Last 7 days")).toBeDefined();
    // Every entry links to its message's history, deletes included.
    expect(within(today).getAllByRole("link", { name: "History" })).toHaveLength(4);
  });

  it("keeps one section per run of a day when times run out of order", async () => {
    // A bulk delete across midnight: recorded times alternate between two days.
    const { api } = listApi({
      [list]: page(
        [
          entry({ id: 4, content: "four", at: local(13, 0, 1) }),
          entry({ id: 3, content: "three", at: local(12, 23, 59) }),
          entry({ id: 2, content: "two", at: local(13, 0, 0) }),
          entry({ id: 1, content: "one", at: local(12, 23, 58) }),
        ],
        "c1",
      ),
      [`${list}?before=c1`]: page([entry({ id: 0, content: "zero", at: local(12, 23, 57) })]),
    });
    const { user } = open(api);
    await screen.findByText("four");
    const sections = () => screen.getAllByRole("region").map((r) => r.getAttribute("aria-label"));
    expect(sections()).toEqual(["Today", "Yesterday", "Today", "Yesterday"]);
    expect(screen.getAllByRole("article").map((a) => a.querySelector("p")?.textContent)).toEqual([
      "four",
      "three",
      "two",
      "one",
    ]);
    await user.click(screen.getByRole("button", { name: "Load more" }));
    await screen.findByText("zero");
    expect(screen.getAllByRole("article")).toHaveLength(5);
    expect(sections()).toEqual(["Today", "Yesterday", "Today", "Yesterday"]);
  });

  it("names the range from the page: the retention when under a week, none with To", async () => {
    const { api } = listApi({
      [list]: page([entry()], "", { from: new Date(2026, 11, 12, 18, 0).toISOString() }),
      [messagesQuery({ to: "2026-12-10" })]: page([entry()]),
    });
    const { router } = open(api);
    await screen.findByText("Last 24 hours");
    await router.navigate("/m/modlog/messages?to=2026-12-10");
    await screen.findByRole("button", { name: /^Remove To/ });
    expect(screen.queryByText(/^Last/)).toBeNull();
  });

  it("marks the search's matches, opening a long text to show one", async () => {
    const long = `${"filler line\n".repeat(20)}the Nitro link`;
    const { api } = listApi({
      [messagesQuery({ q: "nitro" })]: page([
        entry({ id: 2, content: "free NITRO here" }),
        entry({ id: 1, content: long }),
      ]),
    });
    open(api, "/m/modlog/messages?q=nitro");
    await screen.findAllByRole("article");
    const marks = [...document.querySelectorAll("mark")].map((m) => m.textContent);
    expect(marks).toEqual(["NITRO", "Nitro"]);
    expect(screen.getByRole("button", { name: "Less" })).toBeDefined();
  });

  it("shows an edit as a word diff, with Before and After whole", async () => {
    const { api } = listApi({
      [list]: page([
        entry({
          kind: "edited",
          content: "Meet at 8 tonight for the tournament",
          after: "Meet at 9 tonight for the finals",
          afterAttachments: [],
          jump: `https://discord.com/channels/1/${general}/1300000000000000001`,
        }),
      ]),
      [messagesQuery({ message: "1300000000000000001" })]: page([]),
    });
    const { user, router } = open(api);
    const article = await screen.findByRole("article");
    const text = within(article);
    expect(text.getByText("Edited")).toBeDefined();
    expect([...article.querySelectorAll("del")].map((d) => d.textContent)).toEqual([
      "removed 8",
      "removed tournament",
    ]);
    expect([...article.querySelectorAll("ins")].map((d) => d.textContent)).toEqual([
      "added 9",
      "added finals",
    ]);
    expect(article.querySelector("del")?.textContent).toBe("removed 8");
    await user.click(text.getByRole("radio", { name: "Before" }));
    expect(text.getByText("Meet at 8 tonight for the tournament")).toBeDefined();
    expect(article.querySelector("del")).toBeNull();
    await user.click(text.getByRole("radio", { name: "After" }));
    expect(text.getByText("Meet at 9 tonight for the finals")).toBeDefined();
    const jump = text.getByRole("link", { name: /^Jump/ });
    expect(jump.getAttribute("href")).toBe(
      `https://discord.com/channels/1/${general}/1300000000000000001`,
    );
    expect(jump.getAttribute("target")).toBe("_blank");
    await user.click(text.getByRole("link", { name: "History" }));
    expect(router.state.location.search).toBe("?message=1300000000000000001");
  });

  it("keeps an entry and its view when rows of its run come in above and below, and shows whitespace edits", async () => {
    const edit = entry({
      id: 2,
      kind: "edited",
      content: "line one line two",
      after: "line one\nline two",
      afterAttachments: [],
    });
    const answers: Record<string, unknown> = { [list]: page([edit]) };
    const { api } = listApi(answers);
    const { user, queryClient } = open(api);
    const article = await screen.findByRole("article");
    expect(article.querySelector("ins")?.textContent).toBe("added ↵\n");
    expect(article.querySelector("del")?.textContent).toBe("removed ·");
    await user.click(within(article).getByRole("radio", { name: "Before" }));
    // The view's button has the focus: someone reads, and the new entry waits.
    const newer = entry({ id: 3, content: "newer", at: local(13, 16, 29) });
    answers[list] = page([newer, edit], "c1");
    answers[`${list}?before=c1`] = page([entry({ id: 1, content: "older" })]);
    await refetched(queryClient);
    expect(screen.queryByText("newer")).toBeNull();
    await user.click(screen.getByRole("button", { name: "1 new" }));
    await screen.findByText("newer");
    await user.click(screen.getByRole("button", { name: "Load more" }));
    await screen.findByText("older");
    expect(screen.getAllByRole("link", { name: "sora.k" })).toHaveLength(1);
    const again = screen.getAllByRole("article")[1] as HTMLElement;
    expect(again).toBe(article);
    expect(within(again).getByRole("radio", { name: "Before" }).getAttribute("aria-checked")).toBe(
      "true",
    );
  });

  it("marks a file an edit took off, the text the same or too long to diff", async () => {
    const files = [copied("31", "kept.png"), copied("32", "off.png")];
    const after = files.slice(0, 1);
    const long = "a ".repeat(2100);
    const { api } = listApi({
      [list]: page([
        entry({
          id: 2,
          kind: "edited",
          after: "hello",
          attachments: files,
          afterAttachments: after,
        }),
        entry({
          id: 1,
          kind: "edited",
          content: long,
          after: long,
          attachments: [copied("41", "kept2.png"), copied("42", "off.txt", { kind: "other" })],
          afterAttachments: [copied("41", "kept2.png")],
        }),
      ]),
    });
    const { user } = open(api);
    const first = (await screen.findByText("off.png")).closest("article") as HTMLElement;
    const tagged = () =>
      screen.getAllByText("Taken off").map((el) => el.closest("li")?.textContent ?? "");
    expect(tagged()).toHaveLength(2);
    expect(tagged()[0]).toContain("off.png");
    expect(tagged()[1]).toContain("off.txt");
    expect(within(first).getByRole("img", { name: "off.png" })).toBeDefined(); // still to be seen
    await user.click(within(first).getByRole("radio", { name: "After" }));
    expect(within(first).queryByText("off.png")).toBeNull();
    await user.click(within(first).getByRole("radio", { name: "Before" }));
    expect(within(first).getByText("off.png")).toBeDefined();
    expect(within(first).queryByText("Taken off")).toBeNull();
  });

  it("opens an edit too long to diff on After", async () => {
    const { api } = listApi({
      [list]: page([
        entry({ kind: "edited", content: "a ".repeat(2100), after: "b", afterAttachments: [] }),
      ]),
    });
    open(api);
    const article = await screen.findByRole("article");
    expect(within(article).queryByRole("radio", { name: "Diff" })).toBeNull();
    expect(within(article).getByRole("radio", { name: "After" }).getAttribute("aria-checked")).toBe(
      "true",
    );
    expect(within(article).getByText("b")).toBeDefined();
  });

  it("shows an uncached edit's text after only", async () => {
    const { api } = listApi({
      [list]: page([
        entry({
          kind: "edited",
          cached: false,
          content: "",
          after: "new text",
          afterAttachments: [],
        }),
      ]),
    });
    open(api);
    const article = await screen.findByRole("article");
    expect(within(article).getByText("new text")).toBeDefined();
    expect(within(article).getByText("Not kept")).toBeDefined();
    expect(within(article).queryByRole("radio", { name: "Before" })).toBeNull();
  });

  it("previews CDN images and turns one that fails to load into Expired", async () => {
    const { api } = listApi({
      [list]: page([
        entry({ id: 3, attachments: [file()] }),
        entry({
          id: 2,
          attachments: [
            file({ id: "2", filename: "old.png", expiresAt: new Date(2026, 11, 12).toISOString() }),
          ],
        }),
        entry({
          id: 1,
          attachments: [
            file({ id: "3", filename: "log.txt", contentType: "text/plain", size: 18_000 }),
          ],
        }),
      ]),
    });
    open(api);
    const img = await screen.findByRole("img", { name: "screenshot.png" });
    expect(img.getAttribute("src")).toMatch(/^https:\/\/cdn\.discordapp\.com\//);
    // Past its expiry: name, size and Expired, no image and no link.
    expect(screen.queryByRole("img", { name: "old.png" })).toBeNull();
    const old = screen.getByText("old.png").closest("div");
    expect(old?.textContent).toContain("Expired");
    expect(within(old as HTMLElement).queryByRole("link")).toBeNull();
    // A file links.
    expect(screen.getByRole("link", { name: /log\.txt/ }).getAttribute("href")).toContain(
      "cdn.discordapp.com",
    );
    fireEvent.error(img);
    await waitFor(() => expect(screen.queryByRole("img", { name: "screenshot.png" })).toBeNull());
    const shot = screen.getByText("screenshot.png").closest("div");
    expect(shot?.textContent).toContain("Expired");
  });

  it("shows the bot's copies: an image, a tap for a big one, a video, a download", async () => {
    const { api } = listApi({
      [list]: page([
        entry({
          attachments: [
            copied("11", "cat.png"),
            copied("12", "big.png", { size: 2_000_001 }),
            copied("13", "clip.mp4", { kind: "video", size: 9_000_000 }),
            copied("14", "page.html", { kind: "other" }),
          ],
        }),
      ]),
    });
    const { user, container } = open(api);
    const img = await screen.findByRole("img", { name: "cat.png" });
    expect(img.getAttribute("src")).toBe("/api/m/modlog/files/11");
    expect(img.getAttribute("loading")).toBe("lazy");
    expect(img.closest("a")?.getAttribute("href")).toBe("/api/m/modlog/files/11");

    expect(container.innerHTML).not.toContain("files/12"); // nothing loads before the tap
    await user.click(screen.getByRole("button", { name: "Tap to load" }));
    expect(screen.getByRole("img", { name: "big.png" }).getAttribute("src")).toContain("files/12");

    const video = container.querySelector("video");
    expect(video?.getAttribute("src")).toBe("/api/m/modlog/files/13");
    expect(video?.getAttribute("preload")).toBe("none");
    expect(video?.autoplay).toBe(false);

    const download = screen.getByRole("link", { name: "page.html" });
    expect(download.getAttribute("href")).toBe("/api/m/modlog/files/14");
    expect(download.getAttribute("download")).toBe("page.html");
    expect(screen.queryByText("Expired")).toBeNull();
    expect(screen.queryByRole("button", { name: /^Remove file/ })).toBeNull(); // not theirs to remove

    // What the browser can't show, a codec it lacks, stays a download.
    fireEvent.error(video as HTMLVideoElement);
    const clip = await screen.findByRole("link", { name: "clip.mp4" });
    expect(clip.getAttribute("href")).toBe("/api/m/modlog/files/13");
    expect(clip.getAttribute("download")).toBe("clip.mp4");
    fireEvent.error(img);
    expect((await screen.findByRole("link", { name: "cat.png" })).hasAttribute("download")).toBe(
      true,
    );
    expect(screen.queryByText("Expired")).toBeNull();
  });

  it("names a removed file and one too large to copy", async () => {
    const past = { expiresAt: new Date(2026, 11, 12).toISOString() };
    const none = { url: "", size: -1, kind: "other" };
    const { api } = listApi({
      [list]: page([
        entry({
          attachments: [
            file({ id: "21", filename: "gone.png", copy: { state: "removed", ...none } }),
            file({ id: "22", filename: "big.png", copy: { state: "too_large", ...none } }),
            file({ id: "23", filename: "old.png", ...past, copy: { state: "too_large", ...none } }),
            file({ id: "24", filename: "failed.png", ...past, copy: { state: "failed", ...none } }),
          ],
        }),
      ]),
    });
    open(api);
    const row = async (name: string) => (await screen.findByText(name)).closest("li");
    const removed = await row("gone.png");
    expect(removed?.textContent).toContain("Removed");
    expect(removed?.querySelector("a, img")).toBeNull(); // Discord may still have it
    expect(screen.getByRole("img", { name: "big.png" })).toBeDefined(); // Discord's while it lives
    expect((await row("old.png"))?.textContent).toContain("Too large");
    expect((await row("failed.png"))?.textContent).toContain("Expired");
  });

  it("removes a copy after a confirmation, for who may", async () => {
    let kept = true;
    const sent: string[] = [];
    const refusal = deferred<Error>();
    let fail = true;
    const { api } = listApi({});
    const admin = me({
      sections: [{ name: "modlog", title: "Messages", cap: "dashboard.use" }],
      caps: ["dashboard.use", "modlog.files.remove"],
    });
    const gone = { state: "removed", url: "", kind: "other" };
    const { user } = open({
      ...api,
      me: () => Promise.resolve(admin),
      get: <T,>(path: string) =>
        Promise.resolve(
          (path === channelsPath
            ? channels
            : page([entry({ attachments: [copied("11", "cat.png", kept ? {} : gone)] })])) as T,
        ),
      send: <T,>(method: string, path: string) => {
        sent.push(`${method} ${path}`);
        if (fail) {
          return refusal.promise.then((e) => Promise.reject(e));
        }
        kept = false;
        return Promise.resolve({ copies: 1 } as T);
      },
    });
    const button = await screen.findByRole("button", { name: "Remove file: cat.png" });
    await user.click(button);
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(sent).toEqual([]);
    await waitFor(() => expect(document.activeElement).toBe(button));

    await user.click(button);
    const dialog = screen.getByRole("alertdialog", { name: "Remove cat.png?" });
    const send = within(dialog).getByRole("button", { name: "Remove" });
    await user.click(send);
    await waitFor(() => expect(send.matches(":disabled")).toBe(true));
    dropFocus();
    refusal.resolve(apiError(500, "internal", "Something failed"));
    await within(dialog).findByText("Something failed");
    await waitFor(() => expect(document.activeElement).toBe(send));
    fail = false;
    await user.click(within(dialog).getByRole("button", { name: "Remove" }));
    await screen.findByText("Removed");
    expect(sent).toEqual(Array(2).fill("POST /api/m/modlog/files/11/remove"));
    expect(screen.queryByRole("img", { name: "cat.png" })).toBeNull();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    await waitFor(() => expect(document.activeElement?.tagName).toBe("H1"));
  });

  it("puts filters in the URL and the request, as chips", async () => {
    const filtered = messagesQuery({
      kind: "deleted",
      author: [sora],
      channel: [general],
      from: "2026-12-01",
    });
    const { api, calls } = listApi({
      [list]: page([entry()]),
      "*": page([entry()]),
      [filtered]: page([entry()]),
      [messagesQuery({ kind: "deleted", channel: [general], from: "2026-12-01" })]: page([]),
      [messagesQuery({ kind: "deleted" })]: page([]),
    });
    const { user, router } = open(api, `/m/modlog/messages?author=${sora}`);
    await screen.findByRole("article");
    // The channel chip filters the list.
    await user.click(await screen.findByRole("link", { name: "Filter by #general" }));
    await user.click(screen.getByRole("radio", { name: "Deleted" }));
    await user.click(screen.getByRole("button", { name: "Filters" }));
    fireEvent.change(screen.getByLabelText("From"), { target: { value: "2026-12-01" } });
    await waitFor(() => expect(calls().at(-1)).toBe(filtered));
    // A settled date replaces the history entry rather than adding one.
    expect(router.state.historyAction).toBe("REPLACE");
    expect(router.state.location.search).toBe(
      `?kind=deleted&author=${sora}&channel=${general}&from=2026-12-01`,
    );
    expect(screen.queryByText("Last 7 days")).toBeNull();
    for (const chip of ["Author: sora.k", "Channel: #general"]) {
      expect(screen.getByRole("button", { name: `Remove ${chip}` })).toBeDefined();
    }
    await user.click(screen.getByRole("button", { name: "Remove Author: sora.k" }));
    await screen.findByText("No results.");
    expect(router.state.location.search).toBe(`?kind=deleted&channel=${general}&from=2026-12-01`);
    await user.click(screen.getByRole("button", { name: "Remove Channel: #general" }));
    await user.click(screen.getByRole("button", { name: /^Remove From/ }));
    await waitFor(() => expect(router.state.location.search).toBe("?kind=deleted"));
    await user.click(screen.getByRole("button", { name: "Clear" }));
    await waitFor(() => expect(router.state.location.search).toBe(""));
  });

  it("adds authors from the member search and channels from the logged ones", async () => {
    const members: Members = {
      items: [person(mint, "mint_tea"), person(sora, "sora.k", { left: true })],
    };
    const { api, calls } = listApi({
      [list]: page([]),
      "/api/members?q=mi": members,
      [messagesQuery({ author: [mint] })]: page([], "", { people: {} }),
      [messagesQuery({ author: [mint], channel: [dev] })]: page([]),
    });
    const { user, router } = open(api);
    await screen.findByText("No results.");
    await user.click(screen.getByRole("button", { name: "Filters" }));
    const author = screen.getByRole("group", { name: "Author" });
    await user.click(within(author).getByRole("button", { name: "Author Add" }));
    await user.type(screen.getByRole("combobox", { name: "Find member" }), "mi");
    await user.click(await screen.findByRole("option", { name: "mint_tea" }));
    await waitFor(() => expect(router.state.location.search).toBe(`?author=${mint}`));
    expect(screen.getByRole("option", { name: "sora.k Left" })).toBeDefined();
    expect(screen.getByRole("option", { name: "mint_tea" }).getAttribute("aria-selected")).toBe(
      "true",
    );
    await user.keyboard("{Escape}");
    // Named from the pick, though the page named nobody.
    expect(screen.getByRole("button", { name: "Remove Author: mint_tea" })).toBeDefined();
    const channel = screen.getByRole("group", { name: "Channel" });
    await user.click(within(channel).getByRole("button", { name: "Add channel" }));
    const projects = screen.getByRole("group", { name: "Projects" });
    await user.click(within(projects).getByRole("option", { name: "dev" }));
    await waitFor(() =>
      expect(router.state.location.search).toBe(`?author=${mint}&channel=${dev}`),
    );
    expect(calls()).toContain("/api/members?q=mi");
  });

  it("leaves the address alone when a channel over the limit is picked", async () => {
    const q = new URLSearchParams({ message: "5" });
    for (let i = 0; i < MaxFilterIDs; i++) {
      q.append("channel", `${1300 + i}`);
    }
    const { api, calls } = listApi({ "*": page([]) });
    const { user, router } = open(api, `/m/modlog/messages?${q}`);
    await screen.findByText("No results.");
    await user.click(screen.getByRole("button", { name: "Filters" }));
    const channel = screen.getByRole("group", { name: "Channel" });
    await user.click(within(channel).getByRole("button", { name: "Add channel" }));
    const { key } = router.state.location;
    const before = calls().length;
    await user.click(screen.getByRole("option", { name: "dev" }));
    expect(router.state.location.key).toBe(key);
    expect(router.state.location.search).toBe(`?${q}`);
    expect(calls()).toHaveLength(before);
    // One removed makes room.
    await user.keyboard("{Escape}");
    await user.click(within(channel).getByRole("button", { name: "Remove 1300" }));
    await user.click(within(channel).getByRole("button", { name: "Add channel" }));
    await user.click(screen.getByRole("option", { name: "dev" }));
    await waitFor(() =>
      expect(new URLSearchParams(router.state.location.search).getAll("channel")).toContain(dev),
    );
  });

  it("sends the text search on Enter and holds it to 31 days", async () => {
    const { api, calls } = listApi({
      [list]: page([]),
      [messagesQuery({ q: "nitro" })]: page([entry({ content: "free nitro" })]),
    });
    const { user, router } = open(api);
    await screen.findByText("No results.");
    await user.type(screen.getByRole("searchbox", { name: "Search text" }), "nitro{Enter}");
    await screen.findByText("nitro", { selector: "mark" });
    expect(router.state.location.search).toBe("?q=nitro");
    expect(document.activeElement).toBe(screen.getByRole("searchbox", { name: "Search text" }));
    const before = calls().length;
    await user.click(screen.getByRole("button", { name: "Filters" }));
    fireEvent.change(screen.getByLabelText("From"), { target: { value: "2026-10-01" } });
    await screen.findByText("Search: at most 31 days.");
    expect(calls()).toHaveLength(before);
  });

  it("keeps focus in the search field when Clear search removes itself", async () => {
    const { api } = listApi({
      [list]: page([]),
      [messagesQuery({ q: "nitro" })]: page([]),
    });
    const { user, router } = open(api, "/m/modlog/messages?q=nitro");
    await screen.findByText("No results.");
    const box = screen.getByRole("searchbox", { name: "Search text" });
    await user.click(screen.getByRole("button", { name: "Clear search" }));
    await waitFor(() => expect(router.state.location.search).toBe(""));
    expect(screen.queryByRole("button", { name: "Clear search" })).toBeNull();
    expect(document.activeElement).toBe(box);
  });

  it("explains a range too long and a search too broad in one line each", async () => {
    const tooLong = messagesQuery({ from: "2026-01-01" });
    const { api } = listApi({
      [tooLong]: apiError(400, "range_too_long", "Date range too long: at most 30 days."),
      [list]: apiError(422, "too_broad", "Too broad. Narrow the search."),
    });
    const { router } = open(api, "/m/modlog/messages?from=2026-01-01");
    await screen.findByText("Date range too long: at most 30 days.");
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
    await router.navigate("/m/modlog/messages");
    await screen.findByText("Too broad. Narrow the search.");
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("refuses From after To without asking the server", async () => {
    const { api, calls } = listApi({});
    open(api, "/m/modlog/messages?from=2026-12-10&to=2026-12-01");
    await screen.findByText("From is after To.");
    expect(calls()).toEqual([]);
  });

  it("opens the section at its page, keeping the filters", async () => {
    const { api } = listApi({ [messagesQuery({ kind: "edited" })]: page([]) });
    const { router } = open(api, "/m/modlog?kind=edited");
    await screen.findByText("No results.");
    expect(router.state.location.pathname).toBe("/m/modlog/messages");
    expect(router.state.location.search).toBe("?kind=edited");
  });
});
