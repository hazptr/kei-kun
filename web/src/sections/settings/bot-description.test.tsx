import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Patch } from "@/api/gen/settingsapi";
import { apiError, fakeApi, me, renderApp } from "@/test/app";
import { pseudo } from "@/test/pseudo";
import { profileGroup } from "@/test/settings";
import { descriptionPath } from "./bot-description";
import { groupsPath } from "./model";
import { section } from "./routes";

vi.mock("@/app/strings", async (importOriginal) =>
  (await import("@/test/pseudo")).pseudoStrings(importOriginal),
);

/** The shared group's page; `answer` gives Discord's description. */
async function open(
  over: Parameters<typeof profileGroup>[0] = {},
  answer: () => Promise<string> = () => Promise.resolve("From the portal\nsecond line"),
) {
  const g = profileGroup(over);
  const sent: Patch[] = [];
  const asked = vi.fn(answer);
  const view = renderApp(
    fakeApi({
      me: () =>
        Promise.resolve(
          me({ sections: [{ name: "settings", title: "Settings", cap: "dashboard.use" }] }),
        ),
      get: async <T,>(path: string) => {
        if (path === descriptionPath) {
          return { description: await asked() } as T;
        }
        if (path === "/api/emoji") {
          return { emoji: [{ id: "71", name: "partycat", animated: false }] } as T;
        }
        expect(path).toBe(groupsPath);
        return { groups: [g] } as T;
      },
      send: <T,>(_method: string, _path: string, body?: unknown) => {
        sent.push(body as Patch);
        return Promise.resolve({ ...g, version: g.version + 1 } as T);
      },
    }),
    { path: "/m/settings/shared", sections: [section] },
  );
  await screen.findByRole("form", { name: "General" });
  return { ...view, asked, sent };
}

const description = () => screen.getByRole("textbox", { name: "Description" });

describe("the bot's description", () => {
  it("shows what Discord has while the setting is empty", async () => {
    const { user, asked } = await open();
    const figure = await screen.findByRole("figure");
    expect(within(figure).getByText(pseudo("In Discord now"))).toBeDefined();
    expect(within(figure).getByText(/From the portal/).textContent).toBe(
      "From the portal\nsecond line",
    );
    expect(asked).toHaveBeenCalledTimes(1);
    await user.type(description(), "Mine");
    expect(screen.queryByRole("figure")).toBeNull();
    expect(asked).toHaveBeenCalledTimes(1);
  });

  it("says when Discord has none", async () => {
    await open({}, () => Promise.resolve(""));
    const figure = await screen.findByRole("figure");
    expect(within(figure).getByText(pseudo("Not set"))).toBeDefined();
  });

  it("isn't asked for while the setting has a text", async () => {
    const { asked } = await open({ bot_description: "Mine" });
    expect(description()).toHaveProperty("value", "Mine");
    expect(screen.queryByRole("figure")).toBeNull();
    expect(asked).not.toHaveBeenCalled();
  });

  it("offers Retry when Discord can't be asked, the form usable", async () => {
    let up = false;
    const { user } = await open({}, () =>
      up ? Promise.resolve("Back") : Promise.reject(apiError(503, "discord_unavailable")),
    );
    const retry = await screen.findByRole("button", { name: pseudo("Retry") });
    expect(description()).toBeDefined();
    up = true;
    await user.click(retry);
    expect(await screen.findByText("Back")).toBeDefined();
  });

  it("doesn't show an earlier answer when it asks again", async () => {
    let answer = () => Promise.resolve("Old");
    const { user, asked } = await open({}, () => answer());
    await screen.findByText("Old");
    await user.type(description(), "Mine");
    let fail = (_: unknown) => {};
    answer = () => new Promise<string>((_, reject) => (fail = reject));
    await user.clear(description());
    await waitFor(() => expect(asked).toHaveBeenCalledTimes(2));
    expect(screen.queryByText("Old")).toBeNull();
    fail(apiError(503, "discord_unavailable"));
    expect(await screen.findByRole("button", { name: pseudo("Retry") })).toBeDefined();
    expect(screen.queryByText("Old")).toBeNull();
  });
});

it("offers the server's emoji in the description, only the standard ones in the status text", async () => {
  const { user } = await open({ bot_status_type: "watching" });
  const status = screen.getByRole<HTMLInputElement>("textbox", { name: "Status text" });
  await user.type(status, ":thumbs");
  await user.click(await screen.findByRole("option", { name: ":thumbsup:" }));
  expect(status.value).toBe("👍");
  await user.type(status, " :party");
  await screen.findByRole("option", { name: ":partying_face:" });
  expect(screen.queryByRole("option", { name: ":partycat:" })).toBeNull();
  await user.keyboard("{Escape}");

  const field = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "Description" });
  await user.type(field, ":party");
  await user.click(await screen.findByRole("option", { name: ":partycat:" }));
  expect(field.value).toBe("<:partycat:71>");
});

describe("the bot's status", () => {
  const text = () => screen.queryByRole("textbox", { name: "Status text" });

  it("asks for a text only with a status, and saves both", async () => {
    const { user, sent } = await open();
    expect(text()).toBeNull();
    await user.selectOptions(screen.getByRole("combobox", { name: "Status" }), "watching");
    await user.type(text() as HTMLElement, "the logs");
    await user.click(screen.getByRole("button", { name: pseudo("Save") }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]?.values).toEqual({ bot_status_type: "watching", bot_status_text: "the logs" });
  });

  it("keeps a stored text out of view with None", async () => {
    await open({ bot_status_text: "kept" });
    expect(text()).toBeNull();
  });
});
