import { screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { PathModules } from "@/api/gen/dashboard";
import { formatStarted } from "@/app/format";
import { fakeApi, me, renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { modulesFixture, modulesGroupFixture } from "@/test/settings";
import { groupsPath } from "./model";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

// Data shown as it comes: the server's labels (silent switches and log categories too), names, details and problems, the viewer and the bot.
const values = [
  formatStarted("2026-12-18T10:00:00Z"), // modes.since's title: a date as the locale writes it
  "bogus is not a setting",
  "Prefix: silent",
  "Off leaves the honeypot notice posted.",
  "Mod log",
  "Messages",
  "Moderation",
  "Feature modules",
  "Anti-spam",
  "Settings",
  "Modules",
  "logpost",
  "slow",
  "Tags",
  "Rowan",
  "Helper",
  "R",
];

describe("Modules page in en-XA", () => {
  it.each([true, false])("leaves no English (restart policy %s)", async (available) => {
    const data: Record<string, unknown> = {
      [groupsPath]: { groups: [modulesGroupFixture()] },
      [PathModules]: modulesFixture(available),
    };
    renderApp(
      fakeApi({
        me: () =>
          Promise.resolve(
            me(
              { sections: [{ name: "settings", title: "Settings", cap: "dashboard.use" }] },
              { admin: true },
            ),
          ),
        get: <T,>(p: string) => Promise.resolve(data[p] as T),
      }),
      { path: "/m/settings/modules", sections: [section] },
    );
    await screen.findByRole("heading", { level: 1, name: pseudo("Modules") });
    await screen.findByText("bogus is not a setting");
    expectNoEnglish(renderedTexts(), values);
  });

  it("shows the Off note under anti-spam's control at Off only", async () => {
    const note = "Off leaves the honeypot notice posted.";
    const data: Record<string, unknown> = {
      [groupsPath]: { groups: [modulesGroupFixture()] },
      [PathModules]: modulesFixture(),
    };
    const { user } = renderApp(
      fakeApi({
        me: () =>
          Promise.resolve(
            me(
              { sections: [{ name: "settings", title: "Settings", cap: "dashboard.use" }] },
              { admin: true },
            ),
          ),
        get: <T,>(p: string) => Promise.resolve(data[p] as T),
      }),
      { path: "/m/settings/modules", sections: [section] },
    );
    const antispam = await screen.findByRole("radiogroup", {
      name: pseudo("Mode: {module}", { module: "Anti-spam" }),
    });
    expect(screen.queryByText(note)).toBeNull();
    await user.click(within(antispam).getByRole("radio", { name: pseudo("Off") }));
    const shown = screen.getAllByText(note);
    expect(shown).toHaveLength(1);
    expect(antispam.getAttribute("aria-describedby")).toBe(shown[0]?.id);
    // Tags shows Off too, with no note of its own.
    const tags = screen.getByRole("radiogroup", {
      name: pseudo("Mode: {module}", { module: "Tags" }),
    });
    expect(
      within(tags)
        .getByRole("radio", { name: pseudo("Off") })
        .getAttribute("aria-checked"),
    ).toBe("true");
    expect(tags.getAttribute("aria-describedby")).toBeNull();
    expectNoEnglish(renderedTexts(), values);
  });
});
