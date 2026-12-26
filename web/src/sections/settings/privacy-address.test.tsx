import { screen, within } from "@testing-library/react";
import { expect, it } from "vitest";
import { answering, brand, renderApp, sectionOf, staff } from "@/test/app";
import { privacyGroup } from "@/test/settings";
import { groupsPath } from "./model";
import { section } from "./routes";

it("shows the privacy page's address once a saved contact publishes it", async () => {
  const g = privacyGroup();
  let published = false;
  const { api } = answering(
    staff([sectionOf("settings", "Settings")]),
    { [groupsPath]: { groups: [g] } },
    () => {
      published = true;
      return { ...g, version: g.version + 1 };
    },
  );
  api.brand = () => Promise.resolve(brand({ privacy: published }));
  const { user } = renderApp(api, { path: "/m/settings/shared", sections: [section] });
  await user.type(await screen.findByRole("textbox", { name: "Contact" }), "discord.gg/abc");
  expect(screen.queryByRole("figure")).toBeNull();
  await user.click(screen.getByRole("button", { name: "Save" }));
  const figure = await screen.findByRole("figure");
  expect(within(figure).getByRole("link").getAttribute("href")).toBe(
    `${window.location.origin}/privacy`,
  );
  expect(within(figure).getByRole("button", { name: "Copy link Address" })).toBeDefined();
});
