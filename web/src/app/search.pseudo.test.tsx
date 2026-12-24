import { screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { PathAccess } from "@/api/gen/accessapi";
import { PathMembers } from "@/api/gen/dashboard";
import { apiError, feature, renderApp } from "@/test/app";
import { server, viewer } from "@/test/features";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import { field, group } from "@/test/settings";
import { accessDoc } from "./access-fixtures";
import { sections } from "./sections";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

// Data shown as it comes: the server's names of features and settings, the member, the bot and the
// viewer.
const values = ["Zebra feature", "Zebra setting", "zebra member", "Helper", "Rowan", "R"];

it("leaves no English in en-XA", async () => {
  const s = server({
    me: viewer([feature({ name: "tags", title: "Zebra feature", mode: "shadow" })]),
    groups: [
      group({
        name: "tags",
        title: "Zebra feature",
        sections: [
          {
            title: "",
            scopes: [],
            fields: [field({ key: "x", kind: "bool", label: "Zebra setting" })],
          },
        ],
      }),
    ],
    gets: {
      [PathAccess]: accessDoc(),
      [PathMembers]: {
        items: [{ id: "1188000000000000472", name: "zebra member", avatar: "", left: true }],
      },
      "/api/audit": { items: [], next: "", people: {} },
    },
  });
  const { user } = renderApp(s.api, { path: "/audit", sections });
  await user.click(await screen.findByRole("button", { name: pseudo("Search") }));
  const box = await screen.findByRole("combobox", { name: pseudo("Search") });
  await user.type(box, "zebra");
  await screen.findByText("zebra member");
  expect(screen.getAllByRole("option")).toHaveLength(3);
  expectNoEnglish(renderedTexts(), values);

  s.api.get = () => Promise.reject(apiError(500, "internal"));
  await user.type(box, "x");
  await screen.findByText(pseudo("Search failed"));
  expectNoEnglish(renderedTexts(), values);
});
