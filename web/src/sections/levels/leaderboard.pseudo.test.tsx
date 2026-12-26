import { screen } from "@testing-library/react";
import { describe, it } from "vitest";
import { answering, me, renderApp } from "@/test/app";
import { expectNoEnglish, renderedTexts } from "@/test/pseudo";
import { board, boardRow, levelsSection } from "./fixtures";
import { section } from "./routes";

describe("leaderboard page in en-XA", () => {
  it("leaves no English on the page", async () => {
    const { api } = answering(me({ sections: [levelsSection] }), () => board([boardRow(1)], "c"));
    renderApp(api, { path: "/m/levels/leaderboard", sections: [section] });
    await screen.findByRole("heading", { level: 1, name: "Levels" });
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
