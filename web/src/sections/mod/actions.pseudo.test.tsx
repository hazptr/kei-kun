import { screen, within } from "@testing-library/react";
import { describe, it, vi } from "vitest";
import type { Case } from "@/api/gen/mod";
import { fullTime } from "@/app/list";
import { relativeTime } from "@/app/strings";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

const ana = "1188000000000000472";
const opened = "2026-12-11T21:15:00Z";
const now = Date.parse("2026-12-13T18:00:00Z");

// Data shown as it comes.
const values = [
  "Helper",
  "Moderation",
  "Rowan",
  "Spam links",
  "Saved name",
  "Saved text",
  "ana",
  fullTime(opened),
  relativeTime(opened, now),
];

const c: Case = {
  number: 42,
  action: "tempban",
  targetId: ana,
  moderatorId: "1100000000000000001",
  reason: "Spam links",
  source: "dashboard",
  createdAt: opened,
  expiresAt: opened,
  ended: { how: "changed", case: 43 },
  dm: "sent",
  jumpUrl: "",
  reasonEditedBy: null,
  reasonEditedAt: null,
  auditEntryId: null,
  extra: {},
  actions: [
    "reason",
    "warn",
    "note",
    "timeout",
    "untimeout",
    "kick",
    "ban",
    "tempban",
    "softban",
    "unban",
  ],
  people: {
    [ana]: { id: ana, name: "ana", avatar: "", left: false },
    "1100000000000000001": { id: "1100000000000000001", name: "Rowan", avatar: "", left: false },
  },
};

function render(answer: unknown, shown = c) {
  return renderApp(
    fakeApi({
      me: () =>
        Promise.resolve(
          me({ sections: [{ name: "mod", title: "Moderation", cap: "dashboard.use" }] }),
        ),
      get: <T,>(p: string) =>
        Promise.resolve(
          (p === "/api/m/mod/reasons"
            ? { items: [{ name: "Saved name", reason: "Saved text" }] }
            : shown) as T,
        ),
      send: <T,>() => Promise.resolve(answer as T),
    }),
    { path: "/m/mod/cases/42", sections: [section] },
  );
}

describe("a case's actions in en-XA", () => {
  it.each([
    ["Warn", "end_changed"],
    ["Note", ""],
    ["Timeout", ""],
    ["Untimeout", ""],
    ["Kick", ""],
    ["Ban", "was_temporary"],
    ["Tempban", "end_changed"],
    ["Softban", "not_lifted"],
    ["Softban", "lift_unknown"],
    ["Unban", ""],
  ])("leaves no English in the menu, %s and its result %s", async (action, change) => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now });
    const { user } = render({
      case: null,
      dm: "failed",
      problem: "case_not_recorded",
      change,
    });
    await user.click(await screen.findByRole("button", { name: pseudo("Actions") }));
    const item = await screen.findByRole("menuitem", { name: pseudo(action) });
    expectNoEnglish(renderedTexts(), values);
    await user.click(item);
    const dialog = await screen.findByRole("alertdialog");
    expectNoEnglish(renderedTexts(), values);
    for (const box of within(dialog).getAllByRole("textbox")) {
      await user.type(box, "1");
    }
    await user.click(within(dialog).getByRole("button", { name: pseudo(action) }));
    await screen.findByRole("status");
    expectNoEnglish(renderedTexts(), values);
    vi.useRealTimers();
  });

  it("leaves no English in Edit reason", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now });
    const { user } = render(c);
    await user.click(await screen.findByRole("button", { name: pseudo("Edit reason") }));
    await user.click(await screen.findByRole("button", { name: pseudo("Saved reasons") }));
    await screen.findByRole("menuitem");
    expectNoEnglish(renderedTexts(), values);
    vi.useRealTimers();
  });

  it("leaves no English in a case from the audit log that names nobody", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now });
    render(null, { ...c, moderatorId: null, source: "audit" });
    await screen.findByText(pseudo("Unknown"));
    expectNoEnglish(renderedTexts(), values);
    vi.useRealTimers();
  });
});
