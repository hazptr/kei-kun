import { screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { MaxRewards } from "@/api/gen/levels";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { levelsSection, rewards, roleIds, settingsSection } from "./fixtures";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

// Data shown as it comes: the server's section titles, role names and IDs, numbers.
const values = [
  "Levels",
  "Settings",
  "Rowan",
  "Helper",
  "Newcomer",
  "Regular",
  "Admins",
  "Booster",
  "Seniors",
  "Free",
  roleIds.gone,
  ...[5, 10, 15, 30, 40, MaxRewards].map((n) => n.toLocaleString()),
  // Avatars' initials (the viewer's, the bot's while its avatar loads), last: they are in names too.
  "R",
  "H",
];

describe("rewards page in en-XA", () => {
  it("leaves no English on the page, the form and the removal dialog", async () => {
    const { user } = renderApp(
      fakeApi({
        me: () => {
          const m = me({ sections: [levelsSection, settingsSection] });
          return Promise.resolve({ ...m, caps: [...m.caps, "levels.rewards", "settings.view"] });
        },
        get: <T,>() => Promise.resolve(rewards() as T),
      }),
      { path: "/m/levels/rewards", sections: [section] },
    );
    await screen.findByRole("heading", { name: pseudo("Rewards"), level: 1 });
    await screen.findByText("Regular");
    expectNoEnglish(renderedTexts(), values);
    // The picker's options.
    const options = within(screen.getByRole("combobox")).getAllByRole("option");
    expectNoEnglish(
      options.map((o) => o.textContent ?? ""),
      values,
    );
    await user.click(
      screen.getByRole("button", { name: pseudo("Remove reward {name}", { name: "Regular" }) }),
    );
    await screen.findByRole("alertdialog");
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English in the role syncs and the resync dialog", async () => {
    const { user } = renderApp(
      fakeApi({
        me: () => {
          const m = me({ sections: [levelsSection, settingsSection] });
          return Promise.resolve({ ...m, caps: [...m.caps, "levels.rewards", "settings.view"] });
        },
        get: <T,>(path: string) =>
          Promise.resolve(
            (path.endsWith("/resync")
              ? { members: 7 }
              : rewards({ syncs: "shadow", outbox: { due: 0, retrying: 0 } })) as T,
          ),
        send: <T,>() => Promise.resolve({ queued: 7, outbox: { due: 7, retrying: 2 } } as T),
      }),
      { path: "/m/levels/rewards", sections: [section] },
    );
    await screen.findByText("Regular");
    expect(screen.getByText(pseudo("Silent"))).toBeDefined();
    expectNoEnglish(renderedTexts(), values);
    await user.click(screen.getByRole("button", { name: pseudo("Resync") }));
    await screen.findByText(pseudo("Members: {count}", { count: 7 }));
    expectNoEnglish(renderedTexts(), [...values, "7"]);
    await user.click(screen.getByRole("button", { name: pseudo("Resync") }));
    await screen.findByRole("status");
    expectNoEnglish(renderedTexts(), [...values, "7", "2"]);
  });
});
