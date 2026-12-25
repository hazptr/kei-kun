import { screen, within } from "@testing-library/react";
import { describe, it, vi } from "vitest";
import { MaxImage } from "@/api/gen/emoji";
import { formatStarted } from "@/app/format";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import {
  candidates,
  emojiSection,
  lastVote,
  list,
  searchResults,
  suggesters,
  suggestions,
  vote,
} from "./fixtures";
import { emojiPath, resolvePath, suggestionsPath } from "./model";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

// Data shown as it comes: the section title, the viewer, the bot, emoji and creator names, numbers.
const values = [
  "Emoji",
  "Rowan",
  "Helper",
  "dance",
  "lost",
  "sub_hype",
  "wave",
  "rowan",
  "sam",
  // A 7TV name before the server emoji it contains.
  "catJAM",
  "cat",
  "party",
  "Cat",
  "huge",
  ...[96, 191, 128, 86, 1, 3].map((n) => n.toLocaleString()),
  ...[37, 50, 12, 256].map((n) => n.toLocaleString()),
];

function render() {
  return renderApp(
    fakeApi({
      me: () => Promise.resolve(me({ sections: [emojiSection] })),
      get: <T,>(path: string) =>
        Promise.resolve(
          (path === emojiPath
            ? list({
                pausedUntil: "2026-12-21T14:05:09Z",
                sevenTvDownUntil: "2026-12-21T14:05:09Z",
              })
            : searchResults()) as T,
        ),
      send: <T,>(_: string, path: string) =>
        Promise.resolve((path === resolvePath ? { candidates } : {}) as T),
    }),
    { path: "/m/emoji", sections: [section] },
  );
}

describe("emoji page in en-XA", () => {
  it("leaves no English on the list, the pause and Paste's rows", async () => {
    const { user } = render();
    await screen.findByRole("heading", { name: "Emoji", level: 1 });
    await screen.findByText("wave");
    const time = new Date("2026-12-21T14:05:09Z").toLocaleTimeString(undefined, {
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
    });
    expectNoEnglish(renderedTexts(), [...values, time]);
    await user.click(screen.getByRole("radio", { name: pseudo("Paste") }));
    await user.type(screen.getByLabelText(pseudo("Emoji or links")), "x");
    await user.click(screen.getByRole("button", { name: pseudo("Read") }));
    await screen.findByRole("textbox", { name: pseudo("Name: {emoji}", { emoji: "cat" }) });
    // The typed text is the viewer's.
    expectNoEnglish(renderedTexts(), [...values, time, "x"]);
  });

  it("leaves no English on Upload and its refusal", async () => {
    const { user } = render();
    await screen.findByText("wave");
    await user.click(screen.getByRole("radio", { name: pseudo("Upload") }));
    const big = new File([new Uint8Array(MaxImage + 1)], "big.png", { type: "image/png" });
    await user.upload(screen.getByLabelText(pseudo("File")), big);
    await screen.findByText(pseudo("Over {kib} KiB.", { kib: 256 }));
    expectNoEnglish(renderedTexts(), [...values, "big"]);
  });

  it("leaves no English on the hot list and its period selector", async () => {
    const { user } = render();
    await screen.findByRole("heading", { name: pseudo("Hot on 7TV"), level: 3 });
    screen.getByRole("radiogroup", { name: pseudo("Period") });
    await user.click(screen.getByRole("radio", { name: pseudo("All time") }));
    await screen.findByRole("list", { name: pseudo("7TV results") });
    const time = new Date("2026-12-21T14:05:09Z").toLocaleTimeString(undefined, {
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
    });
    expectNoEnglish(renderedTexts(), [...values, time]);
  });

  it("leaves no English on Search, its results and the pick", async () => {
    const { user } = render();
    await screen.findByText("wave");
    await user.click(
      within(screen.getByRole("main")).getByRole("button", { name: pseudo("Search") }),
    );
    await screen.findByRole("list", { name: pseudo("7TV results") });
    await user.click(
      screen.getByRole("button", { name: pseudo("Pick {emoji}", { emoji: "Cat" }) }),
    );
    const time = new Date("2026-12-21T14:05:09Z").toLocaleTimeString(undefined, {
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
    });
    expectNoEnglish(renderedTexts(), [...values, time]);
  });

  it.each([
    ["picking", { last: lastVote() }],
    ["without a channel", { open: false }],
    ["running", { vote: vote() }],
    ["counting", { vote: vote({ state: "counting" }) }],
    ["starting", { vote: vote({ state: "starting", url: "" }) }],
  ])("leaves no English on Vote, %s", async (_, over) => {
    renderApp(
      fakeApi({
        me: () =>
          Promise.resolve(me({ sections: [emojiSection], caps: ["dashboard.use", "emoji.add"] })),
        get: <T,>(path: string) =>
          Promise.resolve((path === suggestionsPath ? suggestions(over) : {}) as T),
      }),
      { path: "/m/emoji/vote", sections: [section] },
    );
    await screen.findByText("foxnod");
    expectNoEnglish(renderedTexts(), [
      suggesters.gone,
      ...values,
      ...["foxnod", "pinkwow", "foxhug", "pinkjam", "ana", formatStarted(vote().endsAt)],
      ...[0, 2, 5, 7, 10].map((n) => n.toLocaleString()),
    ]);
  });
});
