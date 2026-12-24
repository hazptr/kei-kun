import { screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { fullTime } from "@/app/list";
import { relativeTime } from "@/app/strings";
import { renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import {
  base,
  deletedRole,
  helpers,
  importApi,
  report,
  row,
  rule,
  rules,
  rulesApi,
  tested,
  updated,
} from "./fixtures";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

const now = Date.parse("2026-12-13T18:00:00Z");
const created = rule().createdAt;

// Data shown as it comes: the server's section title, names, the rule's own text, times.
const values = [
  "Helper", // the bot
  "Auto responses",
  "Rowan",
  "sora",
  "See the guide for kei",
  "See the guide",
  "install (?P<app>\\w+)",
  "install kei",
  "install",
  "support",
  "general",
  "Moderators",
  "Volunteers",
  "Questions",
  "kei",
  "{0}",
  "{1} {app}",
  "{2}",
  (1234).toLocaleString(),
  relativeTime(created, now),
  relativeTime(updated, now),
  fullTime(created),
  fullTime(updated),
];

function render(path: string, canManage = true) {
  const { api } = rulesApi(
    {
      [`${base}/rules`]: rules(
        [row({ notForRoles: [helpers, deletedRole] }), row({ id: 6, enabled: false })],
        "c1",
      ),
      [`${base}/rules/5`]: rule({ notForRoles: [helpers, deletedRole] }),
    },
    () => tested,
    canManage,
  );
  return renderApp(api, { path, sections: [section] });
}

afterEach(() => {
  vi.useRealTimers();
});

describe("auto responses in en-XA", () => {
  it.each([true, false])("leaves no English in the list (manage: %s)", async (canManage) => {
    render("/m/autoresp", canManage);
    await screen.findAllByText("See the guide");
    await screen.findByText(pseudo("Deleted role"));
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English on a rule's page, its test and the delete dialog", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now });
    const { user } = render("/m/autoresp/5");
    await screen.findByRole("heading", { name: "install", level: 1 });
    await user.click(screen.getByRole("button", { name: pseudo("Test") }));
    await screen.findByText(pseudo("Matches"));
    await waitFor(() => expect(document.body.textContent).toContain("support"));
    expectNoEnglish(renderedTexts(), values);
    await user.click(screen.getAllByRole("button", { name: pseudo("Add channel") })[0] as Element);
    await screen.findByRole("option", { name: "general" });
    expectNoEnglish(renderedTexts(), values);
    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("button", { name: pseudo("Delete") }));
    await screen.findByRole("alertdialog");
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English around a tag", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now });
    const off = { id: 9, name: "", state: "off" } as const;
    const tag = { id: 7, name: "guide", state: "ready" } as const;
    const { api } = rulesApi(
      {
        [`${base}/rules`]: rules([
          row({ preview: "", tag }),
          row({ id: 6, preview: "", tag: off }),
        ]),
        [`${base}/rules/5`]: rule({ response: "", tagId: 7, tag }),
      },
      () => ({ ...tested, response: "", embed: { title: "kei" } }),
    );
    const { user, router } = renderApp(api, { path: "/m/autoresp", sections: [section] });
    await screen.findByText(pseudo("Tags off"));
    expectNoEnglish(renderedTexts(), [...values, "guide"]);
    await router.navigate("/m/autoresp/5");
    await user.click(await screen.findByRole("button", { name: pseudo("Test") }));
    await screen.findByText(pseudo("Matches"));
    await user.click(screen.getByRole("button", { name: `${pseudo("Tag")} guide` }));
    await screen.findByRole("option", { name: "rules" });
    expectNoEnglish(renderedTexts(), [...values, "guide", "rules"]);
  });

  it("leaves no English in the new rule form", async () => {
    render("/m/autoresp/new");
    await screen.findByRole("heading", { name: pseudo("New rule"), level: 1 });
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English in the import and its report", async () => {
    const { user } = renderApp(importApi().api, {
      path: "/m/autoresp/import",
      sections: [section],
    });
    await screen.findByRole("heading", { name: pseudo("Import auto responses"), level: 1 });
    await user.upload(
      screen.getByLabelText(pseudo("File")),
      new File(["{}"], "dry.json", { type: "application/json" }),
    );
    await user.click(screen.getByRole("button", { name: pseudo("Preview") }));
    await screen.findByText("helpers only");
    // The report's lines come as the server writes them.
    const lines = report.lines.flatMap((l) => [l.name, l.detail, ...l.translated, ...l.off]);
    expectNoEnglish(renderedTexts(), [...lines, ...report.warnings, ...values]);
  });
});
