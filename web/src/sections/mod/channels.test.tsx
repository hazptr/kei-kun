import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { type Channel, type ChannelAction, CodeRefused, MaxReason } from "@/api/gen/mod";
import { fullTime } from "@/app/list";
import { pollMs } from "@/app/query";
import { apiError, fakeApi, me, refetched, renderApp } from "@/test/app";
import { armMs } from "./channel-dialogs";
import {
  action,
  ana,
  channels,
  general,
  history,
  lockdownStatus,
  media,
  preview,
  purgeOf,
} from "./channels-fixtures";
import { channelTree, delayText } from "./channels-model";
import { section } from "./routes";

const base = "/api/m/mod";
const page = "/m/mod/channels";

/** The page over `state`, which a test may change between reads; each change gets the next answer. */
function setup({
  rows = [],
  answers = [],
  caps = [],
  path = page,
  list = channels(),
}: {
  rows?: ChannelAction[];
  answers?: readonly unknown[];
  caps?: string[];
  path?: string;
  list?: readonly Channel[];
} = {}) {
  const state = {
    channels: list,
    rows,
    one: undefined as ChannelAction | undefined,
  };
  const sent: unknown[] = [];
  const got: string[] = [];
  const left = [...answers];
  const answer = (p: string): unknown => {
    if (p === `${base}/channels`) {
      return { channels: state.channels };
    }
    if (p === `${base}/lockdown`) {
      return lockdownStatus();
    }
    if (p.startsWith(`${base}/channel-actions/`)) {
      return state.one;
    }
    if (p.startsWith(`${base}/channel-actions`)) {
      return history(...state.rows);
    }
    return p.startsWith("/api/members?q=")
      ? { items: [{ id: ana, name: "ana", avatar: "", left: false }] }
      : undefined;
  };
  const api = fakeApi({
    me: () =>
      Promise.resolve(
        me({
          caps: ["dashboard.use", "mod.cases.view", ...caps],
          sections: [{ name: "mod", title: "Moderation", cap: "mod.cases.view" }],
        }),
      ),
    get: <T,>(p: string) => {
      got.push(p);
      const v = answer(p);
      return v === undefined
        ? Promise.reject(new Error(`unexpected ${p}`))
        : Promise.resolve(v as T);
    },
    send: <T,>(method: string, p: string, body?: unknown) => {
      sent.push([method, p, body]);
      const next = left.shift();
      return next instanceof Error ? Promise.reject(next) : Promise.resolve(next as T);
    },
  });
  return { ...renderApp(api, { path, sections: [section] }), state, sent, got };
}

type View = ReturnType<typeof setup>;

async function openDialog({ user }: View, name: string) {
  await user.click(await screen.findByRole("button", { name }));
  return within(await screen.findByRole("alertdialog"));
}

/** The purge dialog on the preview of the newest 340. */
async function previewed(view: View) {
  const dialog = await openDialog(view, "Purge general");
  await view.user.type(dialog.getByRole("textbox", { name: "Count" }), "340");
  await view.user.click(dialog.getByRole("button", { name: "Preview" }));
  await dialog.findByText("Messages: 340");
  return dialog;
}

/** Presses Delete once it is on. */
async function pressDelete({ user }: View, dialog: ReturnType<typeof within>) {
  const button = dialog.getByRole("button", { name: "Delete" });
  await waitFor(() => expect(disabled(button)).toBe(false));
  await user.click(button);
}

const disabled = (e: HTMLElement) => (e as HTMLButtonElement).disabled;

afterEach(() => vi.useRealTimers());

describe("the channels", () => {
  it("are by category with what may be done in each, threads behind their count", async () => {
    const { user } = setup();
    expect(await screen.findByRole("link", { name: "Channels" })).toBeDefined();
    const names = () => screen.getAllByTitle(/^(rules|general|media|plans|recipes)$/);
    await screen.findByText("general");
    expect(names().map((e) => e.textContent)).toEqual(["rules", "general", "media"]);
    expect(screen.getByRole("heading", { name: "Lounge" })).toBeDefined();
    expect(screen.getByText("Slowmode: 1h30m")).toBeDefined();
    const buttons = screen.getAllByRole("button", { name: /^(Purge|Slowmode) / });
    expect(buttons.map((b) => b.getAttribute("aria-label"))).toEqual([
      "Slowmode general",
      "Purge general",
      "Purge media",
    ]);
    const threads = screen.getByRole("button", { name: "Threads of general: 2" });
    expect(threads.getAttribute("aria-expanded")).toBe("false");
    await user.click(threads);
    expect(names().map((e) => e.textContent)).toEqual([
      "rules",
      "general",
      "plans",
      "recipes",
      "media",
    ]);
  });

  it("are searched by name, threads and categories too", async () => {
    const { user, router } = setup();
    await user.type(
      await screen.findByRole("searchbox", { name: "Search channels" }),
      "plan{Enter}",
    );
    await screen.findByText("plans");
    expect(screen.queryByText("recipes")).toBeNull();
    expect(screen.queryByText("media")).toBeNull();
    expect(router.state.location.search).toBe("?q=plan");
    const found = (q: string) =>
      channelTree(channels(), q).map((g) => [
        g.category?.name,
        ...g.channels.map((n) => [n.channel.name, n.threads.length]),
      ]);
    expect(found("LOUNGE")).toEqual([["Lounge", ["general", 2], ["media", 0]]]);
    expect(found("general")).toEqual([["Lounge", ["general", 2]]]);
    expect(found("none")).toEqual([]);
  });

  it("write a delay as it is typed", () => {
    expect([0, 5, 60, 90, 5400, 21600].map(delayText)).toEqual([
      "0",
      "5s",
      "1m",
      "1m30s",
      "1h30m",
      "6h",
    ]);
  });
});

describe("Slowmode", () => {
  it("sets the delay, shows it and returns the focus", async () => {
    const view = setup({ answers: [action({ action: "slowmode", purge: null, delay: 30 })] });
    const dialog = await openDialog(view, "Slowmode general");
    const delay = dialog.getByRole("textbox", { name: "Delay" });
    expect(delay).toHaveProperty("value", "1h30m");
    expect(disabled(dialog.getByRole("button", { name: "Save" }))).toBe(true);
    await view.user.clear(delay);
    await view.user.type(delay, "30s{Enter}");
    expect(await screen.findByText("Slowmode: 30s")).toBeDefined();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(view.sent).toEqual([["POST", `${base}/channels/${general}/slowmode`, { delay: "30s" }]]);
    await waitFor(() =>
      expect(document.activeElement).toBe(screen.getByRole("button", { name: "Slowmode general" })),
    );
    await waitFor(() =>
      expect(view.got.filter((p) => p === `${base}/channel-actions`)).toHaveLength(2),
    );
  });

  it("keeps what is typed through a refetch, and says when the delay changed elsewhere", async () => {
    const view = setup();
    const dialog = await openDialog(view, "Slowmode general");
    const delay = dialog.getByRole("textbox", { name: "Delay" });
    await view.user.clear(delay);
    await view.user.type(delay, "10s");
    await refetched(view.queryClient);
    expect(delay).toHaveProperty("value", "10s");
    expect(dialog.queryByRole("alert")).toBeNull();
    view.state.channels = channels({ delay: 60 });
    await refetched(view.queryClient);
    expect(dialog.getByText("Changed elsewhere")).toBeDefined();
    expect(disabled(dialog.getByRole("button", { name: "Save" }))).toBe(true);
    await view.user.click(dialog.getByRole("button", { name: "Discard and reload" }));
    expect(dialog.getByRole("textbox", { name: "Delay" })).toHaveProperty("value", "1m");
  });

  it("stays open with the refusal", async () => {
    const view = setup({
      answers: [apiError(409, CodeRefused, "Slowmode: 0 to 6h, whole seconds.")],
    });
    const dialog = await openDialog(view, "Slowmode general");
    await view.user.type(dialog.getByRole("textbox", { name: "Delay" }), "9{Enter}");
    expect(await dialog.findByText("Slowmode: 0 to 6h, whole seconds.")).toBeDefined();
  });
});

describe("Lock", () => {
  const lock = { state: "active", endsAt: null, lockdown: false };
  const locked = channels({ lock, actions: ["purge", "slowmode", "lock", "unlock"] });
  const open = channels({ actions: ["purge", "slowmode", "lock"] });
  const done = (over: Partial<ChannelAction> = {}) =>
    action({ action: "lock", purge: null, ...over });

  it("locks for a while, with a reason, and shows it", async () => {
    const view = setup({ answers: [done()], list: open });
    const dialog = await openDialog(view, "Lock general");
    expect(screen.queryByRole("button", { name: "Unlock general" })).toBeNull();
    await view.user.type(dialog.getByRole("textbox", { name: "Duration" }), " 2h ");
    await view.user.type(dialog.getByRole("textbox", { name: "Reason" }), "raid");
    const endsAt = "2026-12-12T14:01:00Z";
    view.state.channels = channels({ lock: { state: "active", endsAt, lockdown: false } });
    await view.user.click(dialog.getByRole("button", { name: "Lock" }));
    expect(await screen.findByText(`Locked: Until ${fullTime(endsAt)}`)).toBeDefined();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(view.sent).toEqual([
      ["POST", `${base}/channels/${general}/lock`, { for: "2h", reason: "raid" }],
    ]);
  });

  it("counts a reason, and doesn't send one over the limit", async () => {
    const view = setup({ answers: [done()], list: open });
    const dialog = await openDialog(view, "Lock general");
    const reason = dialog.getByRole("textbox", { name: "Reason" });
    const lock = dialog.getByRole<HTMLButtonElement>("button", { name: "Lock" });
    fireEvent.change(reason, { target: { value: "x".repeat(MaxReason + 1) } });
    expect(dialog.getByText(`${MaxReason + 1} / ${MaxReason}`)).toBeDefined();
    expect(reason.getAttribute("aria-invalid")).toBe("true");
    expect(lock.disabled).toBe(true);
    await view.user.type(reason, "{Enter}");
    expect(view.sent).toEqual([]);
    fireEvent.change(reason, { target: { value: "x".repeat(MaxReason) } });
    expect(lock.disabled).toBe(false);
  });

  it("without a time or reason sends neither, and says when it was locked already", async () => {
    const view = setup({ answers: [done({ state: "failed", cause: "already" })], list: open });
    const dialog = await openDialog(view, "Lock general");
    await view.user.click(dialog.getByRole("button", { name: "Lock" }));
    expect((await dialog.findByText("Failed: already locked")).className).not.toContain(
      "text-destructive",
    );
    expect(view.sent).toEqual([["POST", `${base}/channels/${general}/lock`, {}]]);
  });

  it("changes the end of a lock, keeping what is typed through a refetch", async () => {
    const view = setup({ answers: [done({ endChanged: true })], list: locked });
    const dialog = await openDialog(view, "Lock general again");
    await view.user.type(dialog.getByRole("textbox", { name: "Duration" }), "1d");
    await refetched(view.queryClient);
    expect(dialog.getByRole("textbox", { name: "Duration" })).toHaveProperty("value", "1d");
    await view.user.click(dialog.getByRole("button", { name: "Lock again" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(view.sent).toEqual([["POST", `${base}/channels/${general}/lock`, { for: "1d" }]]);
  });

  it("follows an unlock until it ends, and says what others had changed", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const running = done({
      action: "unlock",
      state: "running",
      cause: "no_answer",
      createdAt: new Date().toISOString(),
      finishedAt: null,
    });
    const view = setup({ answers: [running], list: locked });
    view.state.one = running;
    const dialog = await openDialog(view, "Unlock general");
    await view.user.click(dialog.getByRole("button", { name: "Unlock" }));
    expect(await dialog.findByText("Running: no answer from Discord")).toBeDefined();
    view.state.one = done({ action: "unlock", kept: 2 });
    view.state.channels = open;
    await vi.advanceTimersByTimeAsync(4100);
    expect(await dialog.findByText("Changed since: 2, kept")).toBeDefined();
    expect(dialog.getByText("Done")).toBeDefined();
    await waitFor(() => expect(screen.queryByText("Locked")).toBeNull());
    expect(view.sent).toEqual([["POST", `${base}/channels/${general}/unlock`, {}]]);
  });

  it("stays open with the refusal", async () => {
    const view = setup({ answers: [apiError(409, CodeRefused, "For: 1m to 4w.")], list: open });
    const dialog = await openDialog(view, "Lock general");
    await view.user.type(dialog.getByRole("textbox", { name: "Duration" }), "soon{Enter}");
    expect(await dialog.findByText("For: 1m to 4w.")).toBeDefined();
  });

  it("is read again soon while it is being made or taken back", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const view = setup({
      list: channels({ lock: { state: "lifting", endsAt: null, lockdown: false } }),
    });
    expect(await screen.findByText("Unlocking")).toBeDefined();
    view.state.channels = channels();
    await act(() => vi.advanceTimersByTimeAsync(pollMs + 100));
    expect(screen.queryByText("Unlocking")).toBeNull();
  });
});

describe("Purge", () => {
  it("needs a count from 1 to 500, or After", async () => {
    const view = setup();
    const dialog = await openDialog(view, "Purge general");
    const count = dialog.getByRole("textbox", { name: "Count" });
    const send = dialog.getByRole("button", { name: "Preview" });
    for (const [typed, ready] of [
      ["", false],
      ["0", false],
      ["501", false],
      ["500", true],
    ] as const) {
      await view.user.clear(count);
      if (typed !== "") {
        await view.user.type(count, typed);
      }
      expect(disabled(send), typed).toBe(!ready);
    }
    await view.user.clear(count);
    await view.user.type(dialog.getByRole("textbox", { name: "Before" }), "12");
    expect(disabled(send)).toBe(true);
    await view.user.type(dialog.getByRole("textbox", { name: "After" }), "11");
    expect(disabled(send)).toBe(false);
    expect(view.sent).toEqual([]);
  });

  it("deletes what the preview counted, by its token alone", async () => {
    const view = setup({ answers: [preview({ kept: "age" }), action()] });
    const dialog = await openDialog(view, "Purge media");
    await view.user.type(dialog.getByRole("textbox", { name: "Count" }), "340");
    await view.user.selectOptions(dialog.getByRole("combobox", { name: "Only" }), "links");
    await view.user.type(dialog.getByRole("textbox", { name: "Contains" }), "spam");
    await view.user.click(dialog.getByRole("button", { name: "Member Add" }));
    await view.user.type(await screen.findByRole("combobox", { name: "Find member" }), "ana");
    await view.user.click(await screen.findByRole("option", { name: "ana" }));
    await view.user.keyboard("{Escape}");
    await view.user.click(dialog.getByRole("button", { name: "Preview" }));
    expect(await dialog.findByText("Messages: 340")).toBeDefined();
    for (const text of [
      "media",
      fullTime("2026-12-12T10:00:00Z"),
      fullTime("2026-12-12T12:00:00Z"),
      "ana",
      "Links",
      "spam",
      "Older than 14 days: kept",
    ]) {
      expect(dialog.getByText(text)).toBeDefined();
    }
    expect(view.sent).toEqual([
      [
        "POST",
        `${base}/channels/${media}/purge/preview`,
        { count: 340, member: ana, only: "links", contains: "spam" },
      ],
    ]);
    await pressDelete(view, dialog);
    expect(await dialog.findByText("Deleted: 340")).toBeDefined();
    expect(view.sent[1]).toEqual(["POST", `${base}/channels/${media}/purge`, { token: "tok-1" }]);
    await view.user.click(dialog.getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  it("can't be edited while the preview loads, and shows what was asked", async () => {
    let answer: (p: unknown) => void = () => {};
    const view = setup({ answers: [new Promise((resolve) => (answer = resolve))] });
    const dialog = await openDialog(view, "Purge general");
    const count = dialog.getByRole("textbox", { name: "Count" });
    await view.user.type(count, "340");
    await view.user.click(dialog.getByRole("button", { name: "Preview" }));
    const contains = dialog.getByRole("textbox", { name: "Contains" });
    await view.user.type(contains, "spam");
    expect(contains).toHaveProperty("value", "");
    for (const field of [
      ...dialog.getAllByRole("textbox"),
      dialog.getByRole("combobox", { name: "Only" }),
      dialog.getByRole("button", { name: "Member Add" }),
    ]) {
      expect(field.matches(":disabled")).toBe(true);
    }
    // Whatever the form says by then, the preview is of the request.
    fireEvent.change(contains, { target: { value: "spam" } });
    answer(preview());
    await dialog.findByText("Messages: 340");
    expect(dialog.queryByText("spam")).toBeNull();
    expect(view.sent).toEqual([
      ["POST", `${base}/channels/${general}/purge/preview`, { count: 340 }],
    ]);
  });

  it("keeps its preview through a refetch, though the channel is gone", async () => {
    const view = setup({ answers: [preview()] });
    const dialog = await previewed(view);
    view.state.channels = [];
    await refetched(view.queryClient);
    expect(dialog.getByText("Messages: 340")).toBeDefined();
    expect(dialog.getByText("general")).toBeDefined();
  });

  it("isn't deleted by a second click or Enter on Preview", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: false });
    const view = setup({ answers: [preview()] });
    await vi.advanceTimersByTimeAsync(100);
    fireEvent.click(screen.getByRole("button", { name: "Purge general" }));
    const dialog = within(screen.getByRole("alertdialog"));
    fireEvent.change(dialog.getByRole("textbox", { name: "Count" }), { target: { value: "340" } });
    fireEvent.click(dialog.getByRole("button", { name: "Preview" }));
    await act(() => vi.advanceTimersByTimeAsync(100));
    const button = dialog.getByRole("button", { name: "Delete" });
    expect(document.activeElement).toBe(dialog.getByRole("button", { name: "Back" }));
    expect(disabled(button)).toBe(true);
    fireEvent.click(button);
    expect(view.sent).toHaveLength(1);
    await act(() => vi.advanceTimersByTimeAsync(armMs));
    expect(disabled(button)).toBe(false);
  });

  it("deletes nothing twice: after a failed Delete it takes a new preview", async () => {
    const view = setup({
      answers: [preview(), apiError(409, CodeRefused, "Expired."), preview({ token: "tok-2" })],
    });
    const dialog = await previewed(view);
    await pressDelete(view, dialog);
    expect(await dialog.findByText("Expired.")).toBeDefined();
    expect(disabled(dialog.getByRole("button", { name: "Delete" }))).toBe(true);
    await view.user.click(dialog.getByRole("button", { name: "Back" }));
    expect(dialog.getByRole("textbox", { name: "Count" })).toHaveProperty("value", "340");
    await view.user.click(dialog.getByRole("button", { name: "Preview" }));
    await dialog.findByText("Messages: 340");
    await waitFor(() =>
      expect(disabled(dialog.getByRole("button", { name: "Delete" }))).toBe(false),
    );
  });

  it("follows one still running until it ends", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const running = action({
      state: "running",
      createdAt: new Date().toISOString(),
      finishedAt: null,
      purge: purgeOf({ deleted: 0 }),
    });
    const view = setup({ answers: [preview(), running], rows: [running] });
    view.state.one = running;
    const dialog = await previewed(view);
    await pressDelete(view, dialog);
    expect(await dialog.findByText("Running")).toBeDefined();
    expect(dialog.queryByText(/^Deleted/)).toBeNull();
    const ended = action({
      state: "partial",
      cause: "permissions",
      purge: purgeOf({ deleted: 200 }),
    });
    view.state.one = ended;
    view.state.rows = [ended];
    await vi.advanceTimersByTimeAsync(4100);
    expect(await dialog.findByText("Deleted: 200 of 340")).toBeDefined();
    expect(dialog.getByText("Partial: missing permissions")).toBeDefined();
  });
});

describe("History", () => {
  const rows = [
    action({
      id: "9",
      state: "partial",
      unclear: true,
      purge: purgeOf({ deleted: 200, member: ana }),
    }),
    action({ id: "8", state: "interrupted", purge: purgeOf({ deleted: 0, contains: "spam" }) }),
    action({ id: "7", action: "slowmode", purge: null, delay: 0 }),
    action({
      id: "6",
      action: "slowmode",
      purge: null,
      delay: 90,
      state: "failed",
      cause: "archived",
    }),
  ];

  it("says what each did, and what isn't known", async () => {
    setup({ rows, caps: ["modlog.messages"] });
    const table = await screen.findByRole("table");
    const cells = within(table)
      .getAllByRole("row")
      .slice(1)
      .map((r) => {
        const c = within(r).getAllByRole("cell");
        return [c[0], c[3], c[4]].map((x) => x?.textContent);
      });
    expect(cells).toEqual([
      ["Purge", "Deleted: 200 of 340Member: ana", "No answer from Discord"],
      ["Purge", "Messages: 340Contains: spam", "Interrupted"],
      ["Slowmode", "Off", "Done"],
      ["Slowmode", "1m30s", "Failed: archived"],
    ]);
    const link = within(table).getByRole("link", { name: "Deleted: 200 of 340" });
    const day = new Date("2026-12-12T12:01:00Z").toLocaleDateString("sv");
    expect(link.getAttribute("href")).toBe(
      `/m/modlog/messages?channel=${general}&from=${day}&to=${day}`,
    );
  });

  it("says a lock's end and reason, and what it replaced", async () => {
    const endsAt = "2026-12-12T14:01:00Z";
    const lock = (over: Partial<ChannelAction>) => action({ action: "lock", purge: null, ...over });
    setup({
      rows: [
        lock({ id: "9", action: "unlock", kept: 1 }),
        lock({ id: "8", endChanged: true }),
        lock({ id: "7", endsAt, reason: "raid" }),
        lock({ id: "6", state: "interrupted", cause: "replaced" }),
      ],
    });
    const table = await screen.findByRole("table");
    const cells = within(table)
      .getAllByRole("row")
      .slice(1)
      .map((r) => {
        const c = within(r).getAllByRole("cell");
        return [c[0], c[3], c[4]].map((x) => x?.textContent);
      });
    expect(cells).toEqual([
      ["Unlock", "Changed since: 1, kept", "Done"],
      ["Lock", "End changedUntil unlocked", "Done"],
      ["Lock", `Until ${fullTime(endsAt)}raid`, "Done"],
      ["Lock", "Until unlocked", "Interrupted: replaced"],
    ]);
  });

  it("says how many channels a lockdown and its end were about, on the server", async () => {
    const down = (over: Partial<ChannelAction>) =>
      action({ channelId: null, channelName: "", purge: null, ...over });
    setup({
      rows: [
        down({
          id: "9",
          action: "lockdown_end",
          state: "running",
          lockdown: { channels: 80, done: null, failed: 0 },
        }),
        down({
          id: "8",
          action: "lockdown",
          state: "partial",
          reason: "raid",
          lockdown: { channels: 80, done: 78, failed: 2 },
        }),
      ],
    });
    const table = await screen.findByRole("table");
    const cells = within(table)
      .getAllByRole("row")
      .slice(1)
      .map((r) => {
        const c = within(r).getAllByRole("cell");
        return [c[0], c[1], c[3], c[4]].map((x) => x?.textContent);
      });
    expect(cells).toEqual([
      ["Lockdown end", "Server", "Channels: 80", "Running"],
      ["Lockdown", "Server", "Locked: 78 of 80Not locked: 2raid", "Partial"],
    ]);
  });

  it("links no messages for a viewer who can't read them", async () => {
    setup({ rows });
    const table = await screen.findByRole("table");
    expect(within(table).queryByRole("link", { name: /Deleted/ })).toBeNull();
  });

  it("filters by channel, moderator and action, from the URL", async () => {
    const { got, user, router } = setup({
      path: `${page}?channel=${general}&moderator=${ana}&action=purge&action=ban&channel=x`,
    });
    const chip = await screen.findByRole("button", { name: "Remove Channel: general" });
    expect(got).toContain(
      `${base}/channel-actions?channel=${general}&moderator=${ana}&action=purge`,
    );
    await user.click(chip);
    await waitFor(() =>
      expect(got).toContain(`${base}/channel-actions?moderator=${ana}&action=purge`),
    );
    await user.click(screen.getByRole("button", { name: "Clear" }));
    expect(router.state.location.search).toBe("");
  });

  it("shows how the running ones ended", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const running = ["9", "8"].map((id) =>
      action({ id, state: "running", createdAt: new Date().toISOString(), finishedAt: null }),
    );
    const view = setup({ rows: [...running, action()] });
    expect(await screen.findAllByText("Running")).toHaveLength(2);
    view.state.rows = [action({ id: "9" }), ...running.slice(1), action()];
    await act(() => vi.advanceTimersByTimeAsync(pollMs + 100));
    expect(screen.getAllByText("Running")).toHaveLength(1);
    expect(screen.getAllByText("Done")).toHaveLength(2);
    view.state.rows = [action({ id: "9" }), action({ id: "8", state: "failed", cause: "busy" })];
    await act(() => vi.advanceTimersByTimeAsync(pollMs));
    expect(screen.getByText("Failed: busy")).toBeDefined();
  });
});
