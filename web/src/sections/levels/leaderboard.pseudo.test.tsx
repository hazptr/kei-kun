import { screen } from "@testing-library/react";
import { describe, it, vi } from "vitest";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { board, boardRow, levelsSection } from "./fixtures";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

describe("leaderboard page in en-XA", () => {
  it("leaves no English on the page", async () => {
    const api = fakeApi({
      me: () => Promise.resolve(me({ sections: [levelsSection] })),
      get: <T,>() => Promise.resolve(board([boardRow(1)], "c") as T),
    });
    renderApp(api, { path: "/m/levels/leaderboard", sections: [section] });
    await screen.findByRole("heading", { level: 1, name: pseudo("Leaderboard") });
    await screen.findByText("Member 1");
    expectNoEnglish(renderedTexts(), [
      "Levels",
      "Helper",
      "Rowan",
      "Member 1",
      "1,500",
      "100",
      "5",
      "M",
    ]);
  });
});
