import { fireEvent, screen } from "@testing-library/react";
import { describe, it } from "vitest";
import { answering, renderApp, staff } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { cards, levelsSection } from "./fixtures";
import { section } from "./routes";

describe("level cards page in en-XA", () => {
  it("leaves no English on the page and the removal dialog", async () => {
    const { api } = answering(staff([levelsSection], ["levels.cards"]), () =>
      cards({ hasImage: true, imageRev: 1 }),
    );
    const { user } = renderApp(api, { path: "/m/levels/cards", sections: [section] });
    fireEvent.error(await screen.findByRole("img", { name: pseudo("Rank card preview") }));
    const values = ["Levels", "Helper", "Rowan", "#6d7cff"];
    expectNoEnglish(renderedTexts(), values);
    await user.click(screen.getByRole("button", { name: pseudo("Remove") }));
    await screen.findByRole("alertdialog");
    expectNoEnglish(renderedTexts(), values);
  });
});
