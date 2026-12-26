import { screen, waitFor, within } from "@testing-library/react";
import { expect, it } from "vitest";
import type { Channel } from "@/api/gen/pickers";
import { answering, apiError, renderApp, sectionOf, staff } from "@/test/app";
import { pseudo } from "@/test/pseudo";
import { channels, field, group } from "@/test/settings";
import { leftOutPath } from "./channels-left-out";
import { channelsPath, groupsPath } from "./model";
import { section } from "./routes";

const channel = (id: string, name: string): Channel => ({
  id,
  name,
  type: 0,
  position: 0,
  parentId: null,
});
const leftOut = (...names: string[]) =>
  pseudo("Channels left out: {channels}", { channels: names.join(", ") });

/** The starboard's settings with `board` picked, and what each starboard leaves out. */
async function open(board: string, answers: Readonly<Record<string, unknown>>) {
  const g = group({
    name: "starboard",
    module: "starboard",
    title: "Starboard",
    sections: [
      {
        title: "",
        scopes: [],
        fields: [
          field({
            key: "channel",
            kind: "channel",
            label: "Channel",
            value: board,
            optional: true,
          }),
          field({
            key: "ignored_channels",
            kind: "channels",
            label: "Ignored channels",
            value: [],
            default: [],
          }),
        ],
      },
    ],
  });
  const { api, calls } = answering(staff([sectionOf("settings", "Settings")]), {
    [groupsPath]: { groups: [g] },
    [channelsPath]: { channels },
    ...answers,
  });
  const view = renderApp(api, { path: "/m/settings/starboard", sections: [section] });
  const form = await screen.findByRole("form", { name: "Starboard" });
  return { ...view, form, calls };
}

it("names the channels left out for the starboard picked, before it is saved", async () => {
  const { user, form } = await open("201", {
    [leftOutPath("201")]: { channels: [channel("8", "staff"), channel("9", "archive")] },
    [leftOutPath("202")]: { channels: [channel("8", "staff")] },
  });
  expect(await within(form).findByText(leftOut("#staff", "#archive"))).toBeDefined();
  await user.click(within(form).getByRole("button", { name: "Channel honeypot" }));
  await user.click(await screen.findByRole("option", { name: "general" }));
  expect(await within(form).findByText(leftOut("#staff"))).toBeDefined();
});

it("says nothing without a starboard, nor when none is left out", async () => {
  const none = await open("", {});
  expect(none.calls.filter((c) => c.includes("left-out"))).toEqual([]);
  none.unmount();
  const { form, calls } = await open("201", { [leftOutPath("201")]: { channels: [] } });
  await waitFor(() => expect(calls).toContain(leftOutPath("201")));
  expect(within(form).queryByText(/#/)).toBeNull();
});

it("offers Retry when the channels can't be read", async () => {
  let up = false;
  const { user, form } = await open("201", {
    [leftOutPath("201")]: () => (up ? { channels: [channel("8", "staff")] } : apiError(503, "x")),
  });
  const retry = await within(form).findByRole("button", { name: pseudo("Retry") });
  up = true;
  await user.click(retry);
  expect(await within(form).findByText(leftOut("#staff"))).toBeDefined();
});
