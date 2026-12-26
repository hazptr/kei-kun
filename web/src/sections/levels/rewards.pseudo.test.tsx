import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { MaxRewards } from "@/api/gen/levels";
import { answering, renderApp, staff } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { quiet } from "@/test/settings";
import { levelsSection, rewards, roleIds, settingsSection } from "./fixtures";
import { section } from "./routes";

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

/** The page over `over`; a resync would be for 7 members. */
function render(over?: Parameters<typeof rewards>[0]) {
  const { api } = answering(
    staff([levelsSection, settingsSection], ["levels.rewards", "settings.view"]),
    (path) =>
      quiet[path] ??
      (path.endsWith("/resync") ? { members: 7, syncs: over?.syncs ?? "on" } : rewards(over)),
    () => ({ queued: 7, outbox: { due: 7, retrying: 2 } }),
  );
  return renderApp(api, { path: "/m/levels/rewards", sections: [section] });
}

describe("rewards page in en-XA", () => {
  it("leaves no English on the page, the form and the removal dialog", async () => {
    const { user } = render();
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
    const { user } = render({ syncs: "off" });
    await screen.findByText(pseudo("Give reward roles: off"));
    await user.click(screen.getByRole("button", { name: pseudo("Sync roles") }));
    await within(await screen.findByRole("alertdialog")).findByText(
      pseudo("Give reward roles: off"),
    );
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English in the role syncs and the resync dialog", async () => {
    const { user } = render({ syncs: "shadow", outbox: { due: 0, retrying: 0 } });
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
