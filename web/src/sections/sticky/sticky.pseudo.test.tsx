import { screen } from "@testing-library/react";
import { describe, it, vi } from "vitest";
import type { State } from "@/api/gen/sticky";
import { fullTime } from "@/app/list";
import { relativeTime } from "@/app/strings";
import { renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { list, posted, row, rules, stickies, sticky, stickyApi, updated } from "./fixtures";
import { section } from "./routes";

const now = Date.parse("2026-12-13T18:00:00Z");
const created = sticky().createdAt;

// Data shown as it comes: the server's section title and problem, names, the sticky's own text,
// times.
const values = [
  "Helper", // the bot
  "Sticky messages",
  "Missing: Send Messages.",
  "Rowan",
  "sora",
  "Read first",
  "Be kind",
  "#rules",
  "rules",
  "news",
  "Info",
  "30s",
  relativeTime(created, now),
  relativeTime(updated, now),
  relativeTime(posted, now),
  fullTime(created),
  fullTime(updated),
  fullTime(posted),
];

const states: State[] = [
  "off",
  "removing",
  "pending",
  "posted",
  "retrying",
  "failed",
  "no_channel",
  "shadow",
];

function render(path: string, canManage = true) {
  const { api } = stickyApi(
    {
      [list]: stickies(
        ...states.map((state, i) =>
          row(
            {},
            {
              channelId: `${i + 1}`,
              channel: state === "no_channel" ? "" : "rules",
              state,
              problem: state === "failed" ? "Missing: Send Messages." : "",
            },
          ),
        ),
      ),
      [`${list}/${rules}`]: sticky(),
    },
    undefined,
    canManage,
  );
  return renderApp(api, { path, sections: [section] });
}

describe("sticky messages in en-XA", () => {
  it.each([true, false])("leaves no English in the list (manage: %s)", async (canManage) => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now });
    render("/m/sticky", canManage);
    await screen.findByText(pseudo("Channel deleted"));
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English on a sticky's page and the delete dialog", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now });
    const { user } = render(`/m/sticky/${rules}`);
    await screen.findByRole("heading", { name: "#rules", level: 1 });
    expectNoEnglish(renderedTexts(), values);
    await user.click(screen.getByRole("button", { name: pseudo("Delete") }));
    await screen.findByRole("alertdialog");
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English in the new sticky form, its picker and the text type", async () => {
    const { user } = render("/m/sticky/new");
    await screen.findByRole("heading", { name: pseudo("New sticky"), level: 1 });
    expectNoEnglish(renderedTexts(), values);
    await user.click(screen.getByRole("radio", { name: pseudo("Text") }));
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English in Not found", async () => {
    render("/m/sticky/x");
    await screen.findByRole("heading", { name: pseudo("Not found"), level: 1 });
    expectNoEnglish(renderedTexts(), values);
  });
});
