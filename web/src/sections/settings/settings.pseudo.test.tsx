import { screen } from "@testing-library/react";
import { describe, it, vi } from "vitest";
import type { Group } from "@/api/gen/settingsapi";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { channels, group, roles, scopesGroup } from "@/test/settings";
import { channelsPath, groupsPath, rolesPath } from "./model";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

function render(g: Group) {
  const data: Record<string, unknown> = {
    [groupsPath]: { groups: [g] },
    [channelsPath]: { channels },
    [rolesPath]: { roles },
  };
  return renderApp(
    fakeApi({
      me: () =>
        Promise.resolve(
          me({ sections: [{ name: "settings", title: "Settings", cap: "dashboard.use" }] }),
        ),
      get: <T,>(p: string) => Promise.resolve(data[p] as T),
    }),
    { path: `/m/settings/${g.name}`, sections: [section] },
  );
}

// Data shown as it comes: the server's titles, labels, group names and keys, the viewer and the
// bot; longer first, as each is cut out in order.
const values = [
  "Anti-spam exempt",
  "antispam.exempt",
  "Settings",
  "Anti-spam",
  "antispam",
  "shadow",
  "Shadow mode",
  "Mode",
  "Exemptions",
  "Staff",
  "Trusted",
  "Rowan",
  "Helper", // the bot
  "R",
];

describe("settings scope line in en-XA", () => {
  it("leaves no English, keys shown", async () => {
    const { user } = render(group({ ...scopesGroup(), updatedAt: null, version: 0, via: "" }));
    await screen.findByRole("heading", { name: "Anti-spam", level: 1 });
    await screen.findByText(pseudo("Read-only: set in Access"));
    await user.click(screen.getByRole("switch", { name: pseudo("Show keys") }));
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English with no groups and the default", async () => {
    const g = scopesGroup();
    const [mode, ex] = g.sections;
    if (mode === undefined || ex === undefined) {
      throw new Error("sections");
    }
    const line = {
      scope: "antispam.exempt",
      label: "Anti-spam exempt",
      groups: [],
      isDefault: true,
    };
    render({
      ...g,
      updatedAt: null,
      version: 0,
      via: "",
      sections: [mode, { ...ex, scopes: [line] }],
    });
    await screen.findByText(pseudo("No groups"));
    await screen.findByText(pseudo("Default"));
    expectNoEnglish(renderedTexts(), values);
  });
});
