import { screen, within } from "@testing-library/react";
import { afterEach, describe, it, vi } from "vitest";
import type { ActiveBans, ActiveChannels, ActiveTimeouts, ChannelAction } from "@/api/gen/mod";
import { fullTime } from "@/app/list";
import { relativeTime } from "@/app/strings";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { armMs } from "./channel-dialogs";
import {
  action,
  ana,
  channels,
  general,
  history,
  lockdownPreview,
  lockdownStatus,
  preview,
  purgeOf,
  rowan,
} from "./channels-fixtures";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

const now = Date.parse("2026-12-13T18:00:00Z");
const at = "2026-12-12T12:01:00Z";
const later = "2026-12-15T18:00:00Z";

// Data shown as it comes.
const values = [
  "Helper",
  "Moderation",
  "Rowan",
  "ana",
  "Lounge",
  "rules",
  "general",
  "media",
  "plans",
  "recipes",
  "spam",
  "1h30m",
  "1m30s",
  relativeTime(at, now),
  fullTime(at),
  relativeTime(later, now),
  fullTime(later),
  ...[0, 1, 2, 3, 4].map((i) => `${ana}${i}`), // members without a name
  fullTime("2026-12-12T10:00:00Z"),
  fullTime("2026-12-12T12:00:00Z"),
  "R", // avatars' initials: last, or they'd break up a time's AM
  "A",
  "H",
];

const limited = purgeOf({ deleted: 200, member: ana, only: "bots", contains: "spam" });
const rows: ChannelAction[] = [
  action({ id: "9", unclear: true, purge: limited }),
  action({ id: "8", state: "interrupted" }),
  action({ id: "7", action: "slowmode", purge: null, delay: 0 }),
  action({ id: "6", action: "slowmode", purge: null, delay: 90 }),
  action({ id: "5a", action: "lock", purge: null, reason: "spam", endsAt: at }),
  action({ id: "5b", action: "lock", purge: null, endChanged: true }),
  action({ id: "5c", action: "unlock", purge: null, kept: 2, state: "failed", cause: "no_answer" }),
  action({ id: "5d", action: "lock", purge: null, state: "failed", cause: "already" }),
  action({ id: "5e", action: "lock", purge: null, state: "interrupted", cause: "replaced" }),
  ...["lockdown", "lockdown_end"].map((name, i) =>
    action({
      id: `4${i}`,
      action: name,
      channelId: null,
      channelName: "",
      purge: null,
      endsAt: at,
      lockdown: { channels: 80, done: 78, failed: 2 },
    }),
  ),
  action({
    id: "42",
    action: "lockdown",
    channelId: null,
    channelName: "",
    purge: null,
    lockdown: { channels: 80, done: null, failed: 0 },
  }),
  ...["permissions", "rate_limited", "unknown_channel", "archived", "stopped", "busy"].map(
    (cause, i) => action({ id: String(i), state: i % 2 === 0 ? "failed" : "partial", cause }),
  ),
];

const listed = channels({
  actions: ["slowmode", "purge", "lock", "unlock"],
  lock: { state: "active", endsAt: at, lockdown: false },
});
const active: ActiveChannels = {
  items: ["applying", "active", "lifting"].map((state, i) => ({
    channelId: `${general}${i}`,
    channelName: "general",
    type: 0,
    lock: { state, endsAt: i === 1 ? at : null, lockdown: false },
    moderatorId: rowan,
    reason: "spam",
    lockedAt: at,
    cause: ["", "no_answer", "other"][i] ?? "",
    canUnlock: true,
  })),
  people: history().people,
};

const entry = (endsAt: string) => ({
  userId: ana,
  endsAt,
  case: 7,
  moderatorId: rowan,
  reason: "spam",
});
const timeouts: ActiveTimeouts = {
  items: [at, later].map((end, i) => ({ ...entry(end), userId: `${ana}${i}`, canLift: true })),
  total: 300,
  people: history().people,
};
const bans: ActiveBans = {
  items: ["", "permissions", "rate_limited", "no_answer", "other"].map((cause, i) => ({
    ...entry(i === 0 ? later : at),
    userId: `${ana}${i}`,
    cause,
    canUnban: true,
  })),
  next: "",
  people: history().people,
};

const none = lockdownStatus();
const running = lockdownStatus(
  {
    reason: "spam",
    endsAt: at,
    locked: 70,
    locking: 7,
    failed: ["permissions", "open"].map((cause, i) => ({
      channelId: `${general}${i}`,
      channelName: "general",
      type: 0,
      cause,
    })),
    hiddenFailed: 2,
  },
  3,
);

function render(search: string, answers: unknown[] = [], page = "channels", down = none) {
  vi.useFakeTimers({ shouldAdvanceTime: true, now });
  return renderApp(
    fakeApi({
      me: () =>
        Promise.resolve(
          me({
            caps: ["dashboard.use", "mod.lockdown"],
            sections: [{ name: "mod", title: "Moderation", cap: "dashboard.use" }],
          }),
        ),
      get: <T,>(p: string) =>
        Promise.resolve(
          (p.endsWith("/lockdown")
            ? down
            : p.endsWith("/active/channels")
              ? active
              : p.endsWith("/active/timeouts")
                ? timeouts
                : p.endsWith("/active/bans")
                  ? bans
                  : p.endsWith("/channels")
                    ? { channels: listed }
                    : history(...rows)) as T,
        ),
      send: <T,>() => Promise.resolve(answers.shift() as T),
    }),
    { path: `/m/mod/${page}${search}`, sections: [section] },
  );
}

afterEach(() => vi.useRealTimers());

describe("the Channels page in en-XA", () => {
  it("leaves no English in the channels, the history and its filters", async () => {
    const { user } = render(`?channel=${general}&moderator=${ana}&action=purge`);
    await screen.findByRole("table");
    await user.click(
      await screen.findByRole("button", {
        name: pseudo("Threads of {name}: {count}", { name: "general", count: 2 }),
      }),
    );
    await user.click(screen.getByRole("button", { name: pseudo("Filters") }));
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English in Slowmode", async () => {
    const { user } = render("");
    await user.click(
      await screen.findByRole("button", { name: pseudo("Slowmode {name}", { name: "general" }) }),
    );
    await screen.findByRole("alertdialog");
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English in Lock again, its result, and Unlock", async () => {
    const { user } = render("", [action({ action: "lock", purge: null, kept: 1 })]);
    await user.click(
      await screen.findByRole("button", {
        name: pseudo("Lock {name} again", { name: "general" }),
      }),
    );
    const dialog = within(await screen.findByRole("alertdialog"));
    expectNoEnglish(renderedTexts(), values);
    await user.click(dialog.getByRole("button", { name: pseudo("Lock again") }));
    await user.click(await dialog.findByRole("button", { name: pseudo("Close") }));
    await user.click(
      screen.getByRole("button", { name: pseudo("Unlock {name}", { name: "general" }) }),
    );
    await screen.findByRole("alertdialog");
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English in Lockdown, running and in its dialog", async () => {
    const { user, unmount } = render("", [
      lockdownPreview({ held: 3, lacking: 2, silenced: true }),
    ]);
    await user.click(await screen.findByRole("button", { name: pseudo("Lockdown") }));
    await screen.findByText(pseudo("Already locked: {count}", { count: 3 }));
    expectNoEnglish(renderedTexts(), values);
    unmount();
    const active = render("", [], "active", running);
    await screen.findByText(pseudo("Unlocking: {count}", { count: 3 }));
    expectNoEnglish(renderedTexts(), values);
    active.unmount();
    render("", [], "active", lockdownStatus(null, 3));
    await screen.findByRole("button", { name: pseudo("Retry") });
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English in Active", async () => {
    render("", [], "active");
    await screen.findAllByText("general");
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English in Purge, its preview and its result", async () => {
    const { user } = render("", [preview({ kept: "scan" }), action({ purge: limited })]);
    await user.click(
      await screen.findByRole("button", { name: pseudo("Purge {name}", { name: "general" }) }),
    );
    const dialog = within(await screen.findByRole("alertdialog"));
    expectNoEnglish(renderedTexts(), values);
    await user.type(dialog.getByRole("textbox", { name: pseudo("Count") }), "340");
    await user.click(dialog.getByRole("button", { name: pseudo("Preview") }));
    const button = await dialog.findByRole("button", { name: pseudo("Delete") });
    expectNoEnglish(renderedTexts(), values);
    await vi.advanceTimersByTimeAsync(armMs);
    await user.click(button);
    await dialog.findByRole("button", { name: pseudo("Close") });
    expectNoEnglish(renderedTexts(), values);
  });
});
