import { screen, within } from "@testing-library/react";
import { describe, it } from "vitest";
import { type DeleteResults, UseDays } from "@/api/gen/emoji";
import { answering, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { emojiIds, emojiSection, managedList, roleIds, roles, searchResults } from "./fixtures";
import { emojiPath, rolesPath } from "./model";
import { section } from "./routes";

// Data shown as it comes: the section title, the viewer, the bot, emoji and 7TV names, role
// names and IDs, numbers, the server's refusal.
const values = [
  "Emoji",
  "Rowan",
  "Helper",
  "dance",
  "lost",
  "sub_hype",
  "wave",
  // The hot 7TV row under the add panel.
  "catJAM",
  "Cat",
  "huge",
  "Twitch Subscriber",
  "Server Booster",
  "Mods",
  roleIds.gone,
  "Rate limited.",
  // The longest first: no part of one is taken out before it.
  ...[1240, UseDays, 96, 191, 128, 86, 3, 37, 50, 12, 256, 0, 1, 2].map((n) => n.toLocaleString()),
];

const results: DeleteResults = {
  results: [
    { id: emojiIds.dance, done: true, msg: "Deleted dance." },
    { id: emojiIds.wave, done: false, msg: "Rate limited." },
  ],
};

function render() {
  const { api } = answering(
    me({ sections: [emojiSection] }),
    (path) => (path === emojiPath ? managedList() : path === rolesPath ? roles() : searchResults()),
    () => results,
  );
  return renderApp(api, { path: "/m/emoji", sections: [section] });
}

describe("emoji management in en-XA", () => {
  it("leaves no English on the menu, rename and the roles sheet", async () => {
    const { user } = render();
    await screen.findByText("wave");
    expectNoEnglish(renderedTexts(), values);
    await user.click(
      screen.getByRole("button", { name: pseudo("Actions: {emoji}", { emoji: "lost" }) }),
    );
    await screen.findByRole("menu");
    expectNoEnglish(renderedTexts(), values);
    await user.click(screen.getByRole("menuitem", { name: pseudo("Rename") }));
    screen.getByRole("textbox", { name: pseudo("New name: {emoji}", { emoji: "lost" }) });
    expectNoEnglish(renderedTexts(), values);
    await user.keyboard("{Escape}");
    await user.click(
      screen.getByRole("button", { name: pseudo("Actions: {emoji}", { emoji: "lost" }) }),
    );
    await user.click(await screen.findByRole("menuitem", { name: pseudo("Roles") }));
    const sheet = await screen.findByRole("dialog");
    await within(sheet).findByText("Twitch Subscriber");
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English on one delete's dialog", async () => {
    const { user } = render();
    await user.click(
      await screen.findByRole("button", { name: pseudo("Actions: {emoji}", { emoji: "wave" }) }),
    );
    await user.click(await screen.findByRole("menuitem", { name: pseudo("Delete") }));
    await screen.findByRole("alertdialog");
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English on Select, its dialog and the failures", async () => {
    const { user } = render();
    await user.click(await screen.findByRole("button", { name: pseudo("Select") }));
    await user.click(
      screen.getByRole("checkbox", { name: pseudo("Select {emoji}", { emoji: "dance" }) }),
    );
    await user.click(
      screen.getByRole("checkbox", { name: pseudo("Select {emoji}", { emoji: "wave" }) }),
    );
    expectNoEnglish(renderedTexts(), values);
    await user.click(screen.getByRole("button", { name: pseudo("Delete") }));
    const dialog = await screen.findByRole("alertdialog");
    expectNoEnglish(renderedTexts(), values);
    await user.click(within(dialog).getByRole("button", { name: pseudo("Delete") }));
    await screen.findByText(
      pseudo("{name}: {message}", { name: "wave", message: "Rate limited." }),
    );
    expectNoEnglish(renderedTexts(), values);
  });
});
