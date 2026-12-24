import { screen, within } from "@testing-library/react";
import { describe, it, vi } from "vitest";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pageBody, pseudo, renderedTexts } from "@/test/pseudo";
import { quiet } from "@/test/settings";
import {
  importGuild,
  importReport,
  importState,
  lastImport,
  levelsSection,
  roleIds,
  settingsSection,
} from "./fixtures";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

// Data shown as it comes: the server's section titles, the file's names and IDs, numbers (the
// largest first, so a short one doesn't take a piece of a long one), the export's time.
const report = importReport({
  refusals: ["guild", "incomplete", "curve", "imported"],
  warnings: ["incomplete"],
  imported: 300,
  mismatchCount: 3,
  mismatches: [{ user: "1215000000000000702", name: "Casey", exp: 100, level: 7, curve: 2 }],
});
const values = [
  "Levels",
  "Settings",
  "Rowan",
  "Helper",
  "Test server",
  "Avery",
  "Blake",
  "Casey",
  "Newcomer",
  "Regular",
  "Admins",
  importGuild,
  roleIds.free,
  new Date(Date.parse(report.file.takenAt)).toLocaleString(undefined, {
    dateStyle: "medium",
    timeStyle: "short",
  }),
  ...[
    0, 1, 2, 3, 5, 7, 10, 12, 13, 20, 22, 25, 30, 40, 50, 100, 120, 140, 200, 300, 1000, 1100, 1210,
    1250, 3326, 9349, 9761, 32384,
  ]
    .reverse()
    .map((n) => n.toLocaleString()),
];

/** renderedTexts with each table cell apart: adjacent numbers would otherwise run together. */
function texts(): string[] {
  const body = pageBody();
  for (const c of body.querySelectorAll("td, th")) {
    c.textContent = ` ${c.textContent ?? ""} `;
  }
  const [title, , ...attrs] = renderedTexts();
  return [title ?? "", body.textContent ?? "", ...attrs];
}

describe("import page in en-XA", () => {
  it("leaves no English on the page and the report", async () => {
    const { user } = renderApp(
      fakeApi({
        me: () => {
          const m = me({ sections: [levelsSection, settingsSection] });
          return Promise.resolve({ ...m, caps: [...m.caps, "levels.import", "settings.view"] });
        },
        get: <T,>(path: string) =>
          Promise.resolve(
            (quiet[path] ??
              importState({ last: lastImport({ marked: false, synced: false }) })) as T,
          ),
        send: <T,>(_m: string, path: string) =>
          Promise.resolve((path.endsWith("dry-run") ? report : importReport()) as T),
      }),
      { path: "/m/levels/import", sections: [section] },
    );
    await screen.findByRole("heading", { name: pseudo("Amari export") });
    expectNoEnglish(renderedTexts(), values);
    await user.upload(
      screen.getByLabelText(pseudo("File")),
      new File(["{}"], "a.json", { type: "application/json" }),
    );
    await user.click(screen.getByRole("button", { name: pseudo("Preview") }));
    await screen.findByRole("heading", { name: pseudo("Report") });
    expectNoEnglish(texts(), values);
    const options = within(screen.getByRole("combobox")).getAllByRole("option");
    expectNoEnglish(
      options.map((o) => o.textContent ?? ""),
      values,
    );
  });
});
