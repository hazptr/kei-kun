import { screen } from "@testing-library/react";
import { afterEach, describe, it, vi } from "vitest";
import { fullTime } from "@/app/list";
import { relativeTime } from "@/app/strings";
import { renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { ana, entries, entriesApi, entriesUrl, everything, features, row } from "./fixtures";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

afterEach(() => {
  vi.useRealTimers();
});

describe("the shadow log", () => {
  it("renders no English of its own", async () => {
    const now = Date.parse("2026-12-23T12:00:00Z");
    vi.useFakeTimers({ shouldAdvanceTime: true, now });
    const { api } = entriesApi({
      [`${entriesUrl}?module=tags&member=${ana}`]: entries(everything),
    });
    const { user } = renderApp(api, {
      path: `/m/shadowlog?module=tags&member=${ana}`,
      sections: [section],
    });
    await screen.findByRole("table");
    await user.click(screen.getByRole("button", { name: pseudo("Filters") }));
    // The server's and the members' own text.
    const shown = everything.flatMap((r) => [
      r.label,
      r.content,
      r.detail.name ?? "",
      r.detail.text ?? "",
      r.detail.duration ?? "",
      ...(r.detail.links ?? []).map((l) => l.text),
    ]);
    const values = [
      "Shadow log",
      "Settings",
      "Rowan",
      "Helper",
      ...shown,
      ...features.map((f) => f.label),
      "Regular",
      "#help",
      "#404",
      "ana",
      "bo",
      relativeTime(row().at, now),
      fullTime(row().at),
    ];
    // The longest first: one can start with another.
    expectNoEnglish(
      renderedTexts(),
      values.sort((a, b) => b.length - a.length),
    );
  });
});
