import { screen } from "@testing-library/react";
import { describe, it, vi } from "vitest";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { levelsSection } from "./fixtures";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

const ana = "1188000000000000472";

// Data shown as it comes: the section's title, the bot's and the viewer's names, the member's ID,
// numbers, avatars' initials (last: they are in names too).
const values = ["Levels", "Helper", "Rowan", ana, "1", "R", "H"];

describe("member page's Levels panel in en-XA", () => {
  it("leaves no English in the panel, its confirmation and its answer", async () => {
    const { user } = renderApp(
      fakeApi({
        me: () => {
          const m = me({ sections: [levelsSection] });
          return Promise.resolve({ ...m, caps: [...m.caps, "levels.rewards"] });
        },
        get: <T,>() => Promise.resolve({ members: 1 } as T),
        send: <T,>() => Promise.resolve({ queued: 1, outbox: { due: 1, retrying: 0 } } as T),
      }),
      { path: `/members/${ana}`, sections: [section] },
    );
    await user.click(await screen.findByRole("button", { name: pseudo("Resync roles") }));
    await screen.findByText(pseudo("Members: {count}", { count: 1 }));
    expectNoEnglish(renderedTexts(), values);
    await user.click(screen.getByRole("button", { name: pseudo("Resync") }));
    await screen.findByRole("status");
    expectNoEnglish(renderedTexts(), values);
  });
});
