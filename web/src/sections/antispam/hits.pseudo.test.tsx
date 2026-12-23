import { screen } from "@testing-library/react";
import { afterEach, describe, it, vi } from "vitest";
import { fullTime } from "@/app/list";
import { relativeTime } from "@/app/strings";
import { renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { ana, bo, file, hit, hits, hitsApi, hitsUrl } from "./fixtures";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

afterEach(() => {
  vi.useRealTimers();
});

describe("the hits", () => {
  it("render no English of their own", async () => {
    const now = Date.parse("2026-12-23T12:00:00Z");
    vi.useFakeTimers({ shouldAdvanceTime: true, now });
    const { api } = hitsApi({
      [`${hitsUrl}?member=${ana}`]: hits([
        hit({ id: 3, action: "softban", failed: true, error: "403", case: null, content: "" }),
        hit({
          id: 2,
          shadow: true,
          appId: bo,
          files: [file({ expiresAt: "2026-12-01T00:00:00Z" })],
        }),
        hit(),
      ]),
    });
    const { user } = renderApp(api, {
      path: `/m/antispam/hits?member=${ana}`,
      sections: [section],
    });
    await screen.findByRole("table");
    await user.click(screen.getByRole("button", { name: pseudo("Filters") }));
    expectNoEnglish(renderedTexts(), [
      "Anti-spam",
      "Rowan",
      "Helper",
      "ana",
      "Free nitro",
      "scam.png",
      "245 kB",
      relativeTime(hit().at, now),
      fullTime(hit().at),
      "403",
      "42",
    ]);
  });
});
