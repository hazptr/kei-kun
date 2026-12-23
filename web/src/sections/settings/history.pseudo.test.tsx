import { screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { History, Revision } from "@/api/gen/settingsapi";
import { fullTime } from "@/app/list";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { field, group } from "@/test/settings";
import { groupsPath, historyPath, revisionPath } from "./model";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

const antispam = group({
  updatedAt: null,
  via: "",
  version: 3,
  sections: [
    {
      title: "Limits",
      scopes: [],
      fields: [field({ key: "count", kind: "int", label: "Count", value: 3 })],
    },
  ],
});

const row = {
  group: "antispam",
  title: "Anti-spam",
  at: "2026-12-11T21:15:00Z",
  by: "",
  unreadable: false,
};
const page: History = {
  items: [
    {
      ...row,
      revision: 2,
      via: "cli",
      changes: [
        {
          key: "count",
          label: "Count",
          entries: false,
          before: { text: [], default: true },
          after: { text: ["7"], default: false },
        },
      ],
    },
    { ...row, revision: 1, via: "seed", changes: [] },
  ],
  next: "",
  people: {},
};
const revision: Revision = { revision: 2, values: { count: 7 }, lost: ["old_key"] };

// Data shown as it comes: titles, labels, the bot, the viewer and times.
const values = [
  fullTime(row.at),
  "Anti-spam",
  "Limits",
  "Count",
  "Settings",
  "Rowan",
  "Helper",
  "7",
];

function open(path: string) {
  const data: Record<string, unknown> = {
    [groupsPath]: { groups: [antispam] },
    [historyPath]: page,
    [revisionPath("antispam", 2)]: revision,
  };
  const signedIn = me({
    sections: [{ name: "settings", title: "Settings", cap: "dashboard.use" }],
  });
  return renderApp(
    fakeApi({
      me: () => Promise.resolve({ ...signedIn, caps: [...signedIn.caps, "settings.antispam"] }),
      get: <T,>(p: string) => Promise.resolve(data[p] as T),
    }),
    { path, sections: [section] },
  );
}

describe("settings history in en-XA", () => {
  it("leaves no English in the list and its filters", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now: Date.parse("2026-12-12T21:15:00Z") });
    const { user } = open("/audit/settings");
    await screen.findByText(pseudo("First start"));
    await user.click(screen.getByRole("button", { name: pseudo("Filters") }));
    expect(
      screen.getByRole("link", {
        name: pseudo("Restore {group}, revision {revision}", { group: "Anti-spam", revision: 2 }),
      }),
    ).toBeDefined();
    // The setting's key is its title. Relative times are English until ADR 0007's catalogs.
    expectNoEnglish(renderedTexts(), [...values, "count", "yesterday"]);
    vi.useRealTimers();
  });

  it("leaves no English in a form filled in from a revision", async () => {
    open("/m/settings/antispam?restore=2");
    await screen.findByText(pseudo("Not restored: {settings}", { settings: "old_key" }));
    expectNoEnglish(renderedTexts(), values);
  });
});
