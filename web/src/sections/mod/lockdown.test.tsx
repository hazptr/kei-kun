import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { CodeRefused, type LockdownStatus, MaxReason } from "@/api/gen/mod";
import { fullTime } from "@/app/list";
import { apiError, fakeApi, me, refetched, renderApp } from "@/test/app";
import {
  action,
  channels,
  general,
  history,
  lockdownPreview,
  lockdownStatus,
} from "./channels-fixtures";
import { lockdownPollMs } from "./lockdown";
import { section } from "./routes";

const base = "/api/m/mod";

/** The Channels page over `state.down`, which a test may change; a change takes the next answer, which
 * may set it. */
function setup({
  down = lockdownStatus(),
  answers = [],
  caps = ["mod.lockdown"],
}: {
  down?: LockdownStatus;
  answers?: unknown[];
  caps?: string[];
} = {}) {
  const state = { down, previews: 0, preview: lockdownPreview() as unknown };
  const sent: unknown[] = [];
  let reads = 0;
  const settle = <T,>(v: unknown) =>
    v instanceof Error ? Promise.reject<T>(v) : Promise.resolve(v as T);
  const api = fakeApi({
    me: () =>
      Promise.resolve(
        me({
          caps: ["dashboard.use", "mod.cases.view", ...caps],
          sections: [{ name: "mod", title: "Moderation", cap: "mod.cases.view" }],
        }),
      ),
    get: <T,>(p: string) => {
      if (p === `${base}/lockdown`) {
        reads++;
        return settle<T>(state.down);
      }
      return settle<T>(p === `${base}/channels` ? { channels: channels() } : history());
    },
    send: <T,>(_: string, p: string, body?: unknown) => {
      if (p === `${base}/lockdown/preview`) {
        state.previews++;
        return settle<T>(state.preview);
      }
      sent.push([p, body]);
      return settle<T>(answers.shift());
    },
  });
  const view = renderApp(api, { path: "/m/mod/channels", sections: [section] });
  return { ...view, state, sent, reads: () => reads };
}

const started = action({
  action: "lockdown",
  channelId: null,
  channelName: "",
  purge: null,
  state: "running",
  lockdown: { channels: 80, done: null, failed: 0 },
});
const disabled = (e: HTMLElement) => (e as HTMLButtonElement).disabled;
const startButton = () => screen.findByRole("button", { name: "Lockdown" });

async function opened(view: ReturnType<typeof setup>) {
  await view.user.click(await startButton());
  return within(await screen.findByRole("alertdialog"));
}

afterEach(() => vi.useRealTimers());

describe("Lockdown", () => {
  it("starts in two presses, saying first what it would lock", async () => {
    const view = setup({ answers: [started] });
    view.state.preview = lockdownPreview({ held: 3, lacking: 2, silenced: true });
    const dialog = await opened(view);
    expect(await dialog.findByText("Channels: 80")).toBeDefined();
    expect(dialog.getByText("Already locked: 3")).toBeDefined();
    expect(dialog.getByText("No permission: 2")).toBeDefined();
    expect(dialog.getByText("You couldn't write either")).toBeDefined();
    view.state.down = lockdownStatus({ locked: 0, locking: 80 });
    await view.user.click(dialog.getByRole("button", { name: "Lock" }));
    const card = within(await screen.findByRole("region", { name: "Lockdown" }));
    expect(card.getByText("Locked: 0 of 80")).toBeDefined();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(screen.queryByRole("button", { name: "Lockdown" })).toBeNull();
    expect(view.sent).toEqual([[`${base}/lockdown`, { version: "v1" }]]);
  });

  it("doesn't start with a reason over the limit", async () => {
    const view = setup({ answers: [started] });
    const dialog = await opened(view);
    await dialog.findByText("Channels: 80");
    const reason = dialog.getByRole("textbox", { name: "Reason" });
    fireEvent.change(reason, { target: { value: "x".repeat(MaxReason + 1) } });
    expect(disabled(dialog.getByRole("button", { name: "Lock" }))).toBe(true);
    fireEvent.change(reason, { target: { value: "raid" } });
    expect(disabled(dialog.getByRole("button", { name: "Lock" }))).toBe(false);
  });

  it("keeps what is typed through a refetch, and sends it", async () => {
    const view = setup({ answers: [started] });
    const dialog = await opened(view);
    await view.user.type(dialog.getByRole("textbox", { name: "Duration" }), " 2h ");
    await view.user.type(dialog.getByRole("textbox", { name: "Reason" }), "raid");
    await refetched(view.queryClient);
    await view.user.click(dialog.getByRole("button", { name: "Lock" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(view.sent).toEqual([[`${base}/lockdown`, { for: "2h", reason: "raid", version: "v1" }]]);
  });

  it("shows the channels again when they changed, and locks those", async () => {
    const view = setup({ answers: [apiError(409, "conflict", "Out of date."), started] });
    const dialog = await opened(view);
    await dialog.findByText("Channels: 80");
    view.state.preview = lockdownPreview({ count: 81, version: "v2" });
    await view.user.click(dialog.getByRole("button", { name: "Lock" }));
    expect(await dialog.findByText("Channels: 81")).toBeDefined();
    expect(dialog.getAllByRole("alert").map((a) => a.textContent)).toEqual(["Channels changed"]);
    await waitFor(() => expect(disabled(dialog.getByRole("button", { name: "Lock" }))).toBe(false));
    await view.user.click(dialog.getByRole("button", { name: "Lock" }));
    await waitFor(() => expect(view.sent).toHaveLength(2));
    expect(view.sent[1]).toEqual([`${base}/lockdown`, { version: "v2" }]);
  });

  it("can't start without a preview, and says why there is none", async () => {
    const view = setup();
    view.state.preview = apiError(409, CodeRefused, "Nothing to lock.");
    const dialog = await opened(view);
    expect(await dialog.findByText("Nothing to lock.")).toBeDefined();
    expect(disabled(dialog.getByRole("button", { name: "Lock" }))).toBe(true);
    await view.user.type(dialog.getByRole("textbox", { name: "Duration" }), "1h{Enter}");
    expect(view.sent).toEqual([]);
  });

  it("stays open with the refusal", async () => {
    const view = setup({ answers: [apiError(409, CodeRefused, "For: 1m to 4w.")] });
    const dialog = await opened(view);
    await dialog.findByText("Channels: 80");
    await view.user.type(dialog.getByRole("textbox", { name: "Duration" }), "soon{Enter}");
    expect(await dialog.findByText("For: 1m to 4w.")).toBeDefined();
    expect(dialog.getByRole("textbox", { name: "Duration" })).toHaveProperty("value", "soon");
  });

  it("says how it goes, what failed, and ends in one press", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const endsAt = "2026-12-12T14:01:00Z";
    const failed = [
      { channelId: general, channelName: "general", type: 0, cause: "permissions" },
      { channelId: "1", channelName: "news", type: 5, cause: "open" },
    ];
    const ended = action({ ...started, action: "lockdown_end" });
    const down = { reason: "raid", endsAt, locked: 40, locking: 36, failed, hiddenFailed: 3 };
    const view = setup({ down: lockdownStatus(down), answers: [ended] });
    const card = within(await screen.findByRole("region", { name: "Lockdown" }));
    for (const text of ["Locked: 40 of 80", "Rowan", "raid", `Until ${fullTime(endsAt)}`]) {
      expect(card.getByText(text)).toBeDefined();
    }
    expect(card.getByText("Not locked: 5")).toBeDefined();
    expect(card.getByText("Failed: missing permissions")).toBeDefined();
    expect(card.getByText("Failed: still open")).toBeDefined();
    expect(card.getByText("Hidden: 3")).toBeDefined();
    view.state.down = lockdownStatus({ ...down, locked: 76, locking: 0 });
    await act(() => vi.advanceTimersByTimeAsync(lockdownPollMs + 100));
    expect(card.getByText("Locked: 76 of 80")).toBeDefined();
    view.state.down = lockdownStatus(null, 76);
    await view.user.click(card.getByRole("button", { name: "End lockdown" }));
    expect(await screen.findByText("Unlocking: 76")).toBeDefined();
    expect(screen.queryByRole("region", { name: "Lockdown" })).toBeNull();
    expect(view.sent).toEqual([[`${base}/lockdown/end`, { id: "7" }]]);
    view.state.down = lockdownStatus();
    await act(() => vi.advanceTimersByTimeAsync(lockdownPollMs + 100));
    expect(screen.queryByText(/^Unlocking/)).toBeNull();
    const before = view.reads();
    await act(() => vi.advanceTimersByTimeAsync(lockdownPollMs + 100));
    expect(view.reads()).toBe(before);
  });

  it("keeps the card with the reason when the end is refused", async () => {
    const view = setup({
      down: lockdownStatus({}),
      answers: [apiError(502, "discord_no_answer", "Discord didn't answer.")],
    });
    await view.user.click(await screen.findByRole("button", { name: "End lockdown" }));
    expect(await screen.findByText("Discord didn't answer.")).toBeDefined();
    expect(disabled(screen.getByRole("button", { name: "End lockdown" }))).toBe(false);
  });

  it("doesn't end another lockdown than the one shown", async () => {
    const view = setup({
      down: lockdownStatus({}),
      answers: [apiError(409, "conflict", ""), null],
    });
    const end = await screen.findByRole("button", { name: "End lockdown" });
    view.state.down = lockdownStatus({ id: "9", reason: "again" });
    await view.user.click(end);
    expect(await screen.findByText("Another lockdown by now")).toBeDefined();
    expect(await screen.findByText("again")).toBeDefined();
    await view.user.click(screen.getByRole("button", { name: "End lockdown" }));
    await waitFor(() => expect(view.sent).toHaveLength(2));
    expect(view.sent).toEqual([
      [`${base}/lockdown/end`, { id: "7" }],
      [`${base}/lockdown/end`, { id: "9" }],
    ]);
  });

  it("tries what is still being unlocked again now, for who may while no other runs", async () => {
    const view = setup({ down: lockdownStatus(null, 84), answers: [null] });
    await view.user.click(await screen.findByRole("button", { name: "Retry" }));
    await waitFor(() => expect(view.sent).toEqual([[`${base}/lockdown/end`, {}]]));
    view.state.down = lockdownStatus({}, 84);
    await refetched(view.queryClient);
    await screen.findByRole("region", { name: "Lockdown" });
    expect(screen.getByText("Unlocking: 84")).toBeDefined();
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("offers no retry to a viewer who can't end one", async () => {
    setup({ down: lockdownStatus(null, 84), caps: [] });
    expect(await screen.findByText("Unlocking: 84")).toBeDefined();
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("is only shown to a viewer who can't change it", async () => {
    const view = setup({ down: lockdownStatus({}), caps: [] });
    expect(await screen.findByRole("region", { name: "Lockdown" })).toBeDefined();
    expect(screen.queryByRole("button", { name: "End lockdown" })).toBeNull();
    view.state.down = lockdownStatus();
    await refetched(view.queryClient);
    await waitFor(() => expect(screen.queryByRole("region", { name: "Lockdown" })).toBeNull());
    expect(screen.queryByRole("button", { name: "Lockdown" })).toBeNull();
  });
});
