import { screen } from "@testing-library/react";
import { describe, it } from "vitest";
import type { MemberLevels, XPChange } from "@/api/gen/levels";
import { fullTime } from "@/app/list";
import { ana, answering, apiError, renderApp, staff } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { levelsSection, memberLevels, xpChange } from "./fixtures";
import { memberLevelsPath, memberXPPath } from "./model";
import { section } from "./routes";

// Data shown as it comes: the section's title, the bot's and the viewer's names, the member's ID,
// numbers, avatars' initials (last: they are in names too).
const shown = [
  "Levels",
  "Helper",
  "Rowan",
  ana,
  "Event prize",
  "3 days ago",
  "1,500",
  "240",
  "1,234",
  "R",
  "5",
  "1",
];

describe("member page's Levels panel in en-XA", () => {
  it("leaves no English in the panel, its confirmation and its answer", async () => {
    const at = new Date(Date.now() - 3 * 86_400_000).toISOString();
    // The date in full is the relative time's title.
    const values = [fullTime(at), ...shown];
    let levels: MemberLevels = memberLevels({
      changes: [xpChange({ at }), xpChange({ id: 3, via: "import", at })],
    });
    const { api } = answering(
      staff([levelsSection], ["levels.rewards", "levels.xp"]),
      (path) => (path === memberLevelsPath(ana) ? levels : { members: 1, syncs: "on" }),
      ({ path, body }) => {
        if (path !== memberXPPath(ana)) {
          return { queued: 1, outbox: { due: 1, retrying: 0 } };
        }
        if ((body as XPChange).op !== "set") {
          return { oldXp: 1, newXp: 2, oldLevel: 0, newLevel: 0 };
        }
        levels = { ...levels, changes: [xpChange({ id: 9, at })] };
        return apiError(409, "conflict", "");
      },
    );
    const { user } = renderApp(api, { path: `/members/${ana}`, sections: [section] });
    await user.click(await screen.findByRole("button", { name: pseudo("Sync roles") }));
    await screen.findByText(pseudo("Members: {count}", { count: 1 }));
    expectNoEnglish(renderedTexts(), values);
    await user.click(screen.getByRole("button", { name: pseudo("Sync") }));
    await screen.findByRole("status");
    expectNoEnglish(renderedTexts(), values);

    await user.click(screen.getByRole("button", { name: pseudo("Adjust XP") }));
    await user.click(await screen.findByRole("radio", { name: pseudo("Set") }));
    await user.type(screen.getByLabelText(pseudo("XP")), "5");
    await user.type(screen.getByLabelText(pseudo("Reason")), "5");
    expectNoEnglish(renderedTexts(), values);
    await user.click(screen.getByRole("button", { name: pseudo("Set") }));
    await screen.findByRole("alert");
    expectNoEnglish(renderedTexts(), values);
    await user.click(screen.getByRole("radio", { name: pseudo("Add") }));
    await user.click(screen.getByRole("button", { name: pseudo("Add") }));
    await screen.findByText(pseudo("XP: {old} → {new}", { old: 1, new: 2 }));
    expectNoEnglish(renderedTexts(), values);
  });
});
