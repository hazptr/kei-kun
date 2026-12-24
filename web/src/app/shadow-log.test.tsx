import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Me } from "@/api/gen/dashboard";
import { fakeApi, me, moduleRow, renderApp, status } from "@/test/app";
import { modulesFixture } from "@/test/settings";
import { accessDoc } from "./access-fixtures";
import { sections } from "./sections";

// Where a feature that is silent leads to what it would have done.

const viewer = me({
  sections: [
    { name: "settings", title: "Settings", cap: "dashboard.use" },
    { name: "shadowlog", title: "Shadow log", cap: "dashboard.use" },
    { name: "antispam", title: "Anti-spam", cap: "dashboard.use" },
    { name: "tags", title: "Tags", cap: "dashboard.use" },
  ],
});
const without = me({ sections: [{ name: "settings", title: "Settings", cap: "dashboard.use" }] });

function show(path: string, as: Me) {
  return renderApp(
    fakeApi({
      me: () => Promise.resolve(as),
      status: () =>
        Promise.resolve(
          status({
            modules: [
              moduleRow({ module: "antispam", label: "Anti-spam", mode: "shadow" }),
              moduleRow({
                module: "tags",
                label: "Tags",
                mode: "on",
                silent: [
                  { key: "github.hints", name: "Issue hints", label: "Issue hints: Shadow" },
                ],
              }),
              moduleRow({ module: "levels", label: "Levels", mode: "on" }),
              moduleRow({
                module: "github",
                label: "GitHub",
                mode: "off",
                silent: [{ key: "github.hints", name: "Hints", label: "Hints: silent" }],
              }),
            ],
          }),
        ),
      get: <T,>(p: string) =>
        p === "/api/modules"
          ? Promise.resolve(modulesFixture() as T)
          : Promise.resolve(accessDoc() as T),
    }),
    { path, sections },
  );
}

const links = () =>
  screen
    .queryAllByRole("link", { name: /^Shadow log: / })
    .map((a) => [a.getAttribute("aria-label"), a.getAttribute("href")]);

describe("the Overview", () => {
  it("links what is silent, in Shadow or by a switch, to its entries", async () => {
    show("/", viewer);
    await screen.findByRole("list", { name: "Features" });
    expect(links()).toEqual([
      ["Shadow log: Anti-spam", "/m/antispam/shadowlog"],
      ["Shadow log: Tags", "/m/tags/shadowlog"],
    ]);
  });

  it("links nothing for a viewer without the shadow log", async () => {
    show("/", without);
    await screen.findByRole("list", { name: "Features" });
    expect(links()).toEqual([]);
  });
});
