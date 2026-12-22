import { fireEvent, screen } from "@testing-library/react";
import { describe, it, vi } from "vitest";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { cards, levelsSection } from "./fixtures";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

describe("level cards page in en-XA", () => {
  it("leaves no English on the page and the removal dialog", async () => {
    const api = fakeApi({
      me: () => {
        const m = me({ sections: [levelsSection] });
        return Promise.resolve({ ...m, caps: [...m.caps, "levels.cards"] });
      },
      get: <T,>() => Promise.resolve(cards({ hasImage: true, imageRev: 1 }) as T),
    });
    const { user } = renderApp(api, { path: "/m/levels/cards", sections: [section] });
    fireEvent.error(await screen.findByRole("img", { name: pseudo("Rank card preview") }));
    const values = ["Levels", "Helper", "Rowan", "#6d7cff", "R", "H"];
    expectNoEnglish(renderedTexts(), values);
    await user.click(screen.getByRole("button", { name: pseudo("Remove") }));
    await screen.findByRole("alertdialog");
    expectNoEnglish(renderedTexts(), values);
  });
});
