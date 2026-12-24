import { screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { MaxRewards } from "@/api/gen/levels";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { quiet } from "@/test/settings";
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
];

describe("rewards page in en-XA", () => {
  it("leaves no English on the page, the form and the removal dialog", async () => {
    const { user } = renderApp(
      fakeApi({
        me: () => {
          const m = me({ sections: [levelsSection, settingsSection] });
          return Promise.resolve({ ...m, caps: [...m.caps, "levels.rewards", "settings.view"] });
        },
        get: <T,>(path: string) => Promise.resolve((quiet[path] ?? rewards()) as T),
      }),
      { path: "/m/levels/rewards", sections: [section] },
    );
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

  it("leaves no English in the role syncs while reward roles are off", async () => {
    const { user } = renderApp(
      fakeApi({
        me: () => {
          const m = me({ sections: [levelsSection, settingsSection] });
          return Promise.resolve({ ...m, caps: [...m.caps, "levels.rewards", "settings.view"] });
        },
        get: <T,>(path: string) =>
          Promise.resolve(
            (quiet[path] ??
              (path.endsWith("/resync")
                ? { members: 7, syncs: "off" }
                : rewards({ syncs: "off" }))) as T,
          ),
      }),
      { path: "/m/levels/rewards", sections: [section] },
    );
    await screen.findByText(pseudo("Give reward roles: off"));
    await user.click(screen.getByRole("button", { name: pseudo("Sync roles") }));
    await within(await screen.findByRole("alertdialog")).findByText(
      pseudo("Give reward roles: off"),
    );
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English in the role syncs and and the resync dialog", async () => {
    const { user } = renderApp(
      fakeApi({
        me: () => {
          const m = me({ sections: [levelsSection, settingsSection] });
          return Promise.resolve({ ...m, caps: [...m.caps, "levels.rewards", "settings.view"] });
        },
        get: <T,>(path: string) =>
          Promise.resolve(
            (quiet[path] ??
              (path.endsWith("/resync")
                ? { members: 7, syncs: "shadow" }
                : rewards({ syncs: "shadow", outbox: { due: 0, retrying: 0 } }))) as T,
          ),
        send: <T,>() => Promise.resolve({ queued: 7, outbox: { due: 7, retrying: 2 } } as T),
      }),
      { path: "/m/levels/rewards", sections: [section] },
    );
    await screen.findByText("Regular");
    expect(screen.getByText(pseudo("Shadow"))).toBeDefined();
    expectNoEnglish(renderedTexts(), values);
    await user.click(screen.getByRole("button", { name: pseudo("Sync roles") }));
    await screen.findByText(pseudo("Members: {count}", { count: 7 }));
    expectNoEnglish(renderedTexts(), [...values, "7"]);
    await user.click(screen.getByRole("button", { name: pseudo("Sync") }));
    await screen.findByRole("status");
    expectNoEnglish(renderedTexts(), [...values, "7", "2"]);
  });
});
