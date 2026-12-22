import { screen, within } from "@testing-library/react";
import { afterEach, describe, it, vi } from "vitest";
import type { ChannelAction } from "@/api/gen/mod";
import { fullTime } from "@/app/list";
import { relativeTime } from "@/app/strings";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { armMs } from "./channel-dialogs";
import { action, ana, channels, general, history, preview, purgeOf } from "./channels-fixtures";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

const now = Date.parse("2026-12-13T18:00:00Z");
const at = "2026-12-12T12:01:00Z";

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
  ...["permissions", "rate_limited", "unknown_channel", "archived", "stopped", "busy"].map(
    (cause, i) => action({ id: String(i), state: i % 2 === 0 ? "failed" : "partial", cause }),
  ),
];

function render(search: string, answers: unknown[] = []) {
  vi.useFakeTimers({ shouldAdvanceTime: true, now });
  return renderApp(
    fakeApi({
      me: () =>
        Promise.resolve(
          me({ sections: [{ name: "mod", title: "Moderation", cap: "dashboard.use" }] }),
        ),
      get: <T,>(p: string) =>
        Promise.resolve(
          (p.endsWith("/channels") ? { channels: channels() } : history(...rows)) as T,
        ),
      send: <T,>() => Promise.resolve(answers.shift() as T),
    }),
    { path: `/m/mod/channels${search}`, sections: [section] },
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
