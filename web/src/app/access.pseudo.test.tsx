import { screen } from "@testing-library/react";
import { describe, it, vi } from "vitest";
import { fakeApi, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { accessDoc, accessGet, history } from "./access-fixtures";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

// Data shown as it comes: the server's labels, help, titles, group, role and permission names,
// IDs, the history's lines and people, the member checked, the bot and the viewer; longest
// first, so a label inside a longer value doesn't split it.
const values = [
  "Moderation",
  ...["Ban", "Read", "Status", "Manage access"].flatMap((l) => [l, `${l} help`]),
  "No logs for",
  "4", // how many permissions
  "mod.ban",
  "mod.read",
  "status.view",
  "access.manage",
  "mod.exempt",
  "staff",
  "moderators",
  "helpers",
  "Staff",
  "Moderators",
  "Helpers",
  "Mods",
  "Ban Members",
  "Nothing declares it",
  "gone.cap",
  ...(history.items[0]?.changes ?? []),
  "ana",
  "a",
  "Rowan",
  "Helper",
].sort((a, b) => b.length - a.length);

describe("access page in en-XA", () => {
  it("leaves no English, marks, notices, the check and the history included", async () => {
    const doc = accessDoc({
      restart: true,
      skipped: [{ kind: "grant", id: "gone.cap", stale: true, reason: "Nothing declares it" }],
    });
    doc.groups = doc.groups.map((g) => (g.id === "moderators" ? { ...g, roles: [] } : g));
    renderApp(fakeApi({ get: accessGet(() => doc) }), {
      path: "/access?check=1188000000000000472",
    });
    await screen.findByText(pseudo("Missing: {permission}", { permission: "Ban Members" }));
    await screen.findByText(history.items[0]?.changes[0] ?? "");
    expectNoEnglish(renderedTexts(), values);
  });
});
