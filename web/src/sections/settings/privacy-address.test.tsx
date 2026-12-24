import { screen, within } from "@testing-library/react";
import { expect, it } from "vitest";
import { brand, fakeApi, me, renderApp } from "@/test/app";
import { privacyGroup } from "@/test/settings";
import { groupsPath } from "./model";
import { section } from "./routes";

it("shows the privacy page's address once a saved contact publishes it", async () => {
  const g = privacyGroup();
  let published = false;
  const { user } = renderApp(
    fakeApi({
      me: () =>
        Promise.resolve(
          me({ sections: [{ name: "settings", title: "Settings", cap: "dashboard.use" }] }),
        ),
      brand: () => Promise.resolve(brand({ privacy: published })),
      get: <T,>(path: string) =>
        path === groupsPath ? Promise.resolve({ groups: [g] } as T) : Promise.reject(new Error()),
      send: <T,>() => {
        published = true;
        return Promise.resolve({ ...g, version: g.version + 1 } as T);
      },
    }),
    { path: "/m/settings/shared", sections: [section] },
  );
  await user.type(await screen.findByRole("textbox", { name: "Contact" }), "discord.gg/abc");
  expect(screen.queryByRole("figure")).toBeNull();
  await user.click(screen.getByRole("button", { name: "Save" }));
  const figure = await screen.findByRole("figure");
  expect(within(figure).getByRole("link").getAttribute("href")).toBe(
    `${window.location.origin}/privacy`,
  );
  expect(within(figure).getByRole("button", { name: "Copy link Address" })).toBeDefined();
});
