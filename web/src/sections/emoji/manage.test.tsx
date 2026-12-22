import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { DeleteResults, Edited, List } from "@/api/gen/emoji";
import { apiError, fakeApi, me, renderApp } from "@/test/app";
import { emoji, emojiIds, emojiSection, list, managedList, roleIds, roles } from "./fixtures";
import { deletePath, editPath, emojiPath, rolesPath } from "./model";
import { section } from "./routes";

interface Sent {
  readonly method: string;
  readonly path: string;
  readonly body: unknown;
}

/** A fake API: GET /emoji answers `got`, GET /emoji/roles the roles, every send `answer`. */
function manageApi(got: List, answer: (s: Sent) => unknown = () => new Error("unexpected")) {
  const sent: Sent[] = [];
  let lists = 0;
  const api = fakeApi({
    me: () => Promise.resolve(me({ sections: [emojiSection] })),
    get: <T,>(path: string) => {
      if (path === emojiPath) {
        lists++;
        return Promise.resolve(got as T);
      }
      if (path === rolesPath) {
        return Promise.resolve(roles() as T);
      }
      return Promise.reject(new Error(`unexpected ${path}`));
    },
    send: <T,>(method: string, path: string, body?: unknown) => {
      const s = { method, path, body };
      sent.push(s);
      const v = answer(s);
      return v instanceof Error ? Promise.reject(v) : Promise.resolve(v as T);
    },
  });
  return { api, sent, lists: () => lists };
}

function render(api: ReturnType<typeof manageApi>["api"]) {
  return renderApp(api, { path: "/m/emoji", sections: [section] });
}

function grid(): HTMLElement {
  return screen.getByRole("region", { name: "Server emoji" });
}

function edited(over: Parameters<typeof emoji>[0] = {}): Edited {
  return { emoji: emoji(over) };
}

describe("emoji management", () => {
  it("has no menu without emoji.manage, and none on an integration's emoji", async () => {
    render(manageApi(list()).api);
    await screen.findByText("wave");
    expect(within(grid()).queryByRole("button", { name: /^Actions/ })).toBeNull();
    expect(screen.queryByRole("button", { name: "Select" })).toBeNull();

    const m = manageApi(managedList());
    render(m.api);
    await screen.findAllByRole("button", { name: "Actions: wave" });
    expect(screen.queryByRole("button", { name: "Actions: sub_hype" })).toBeNull();
    screen.getByText("Roles: 2");
  });

  it("renames in place: Enter saves, Escape cancels", async () => {
    const m = manageApi(managedList(), () => edited({ name: "hello" }));
    const { user } = render(m.api);
    await user.click(await screen.findByRole("button", { name: "Actions: wave" }));
    await user.click(await screen.findByRole("menuitem", { name: "Rename" }));
    const input = screen.getByRole("textbox", { name: "New name: wave" });
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("textbox", { name: "New name: wave" })).toBeNull();
    expect(m.sent).toEqual([]);

    await user.click(screen.getByRole("button", { name: "Actions: wave" }));
    await user.click(await screen.findByRole("menuitem", { name: "Rename" }));
    const again = screen.getByRole("textbox", { name: "New name: wave" });
    expect(again).not.toBe(input);
    await user.clear(again);
    await user.type(again, "hello{Enter}");
    await waitFor(() =>
      expect(m.sent).toEqual([
        { method: "PATCH", path: editPath(emojiIds.wave), body: { name: "hello" } },
      ]),
    );
    await waitFor(() => expect(screen.queryByRole("textbox", { name: /New name/ })).toBeNull());
  });

  it("shows a refused rename on the tile", async () => {
    const m = manageApi(managedList(), () =>
      apiError(409, "refused", "Name in use: <:dance:1215000000000000402>."),
    );
    const { user } = render(m.api);
    await user.click(await screen.findByRole("button", { name: "Actions: wave" }));
    await user.click(await screen.findByRole("menuitem", { name: "Rename" }));
    const input = screen.getByRole("textbox", { name: "New name: wave" });
    await user.clear(input);
    await user.type(input, "dance{Enter}");
    await screen.findByText("Name in use: <:dance:1215000000000000402>.");
  });

  it("edits roles: held roles stay checked, a lost one by its ID", async () => {
    const m = manageApi(managedList(), () => edited({ id: emojiIds.lost, name: "lost" }));
    const { user } = render(m.api);
    await user.click(await screen.findByRole("button", { name: "Actions: lost" }));
    await user.click(await screen.findByRole("menuitem", { name: "Roles" }));
    const sheet = await screen.findByRole("dialog", { name: "Roles: lost" });
    await within(sheet).findByText("Twitch Subscriber");
    within(sheet).getByText(roleIds.gone);
    await user.click(within(sheet).getByRole("button", { name: "Add role" }));
    const options = await screen.findByRole("listbox");
    expect(
      within(options)
        .getAllByRole("option")
        .map((o) => o.textContent),
    ).toEqual(["Mods", "Server Booster", "Twitch Subscriber", roleIds.gone]);
    expect(
      within(options)
        .getByRole("option", { name: "Twitch Subscriber" })
        .getAttribute("aria-selected"),
    ).toBe("true");
    await user.click(within(options).getByRole("option", { name: "Server Booster" }));
    await user.keyboard("{Escape}");
    await user.click(within(sheet).getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(m.sent).toEqual([
        {
          method: "PATCH",
          path: editPath(emojiIds.lost),
          body: { roles: [roleIds.twitch, roleIds.gone, roleIds.booster] },
        },
      ]),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("opens the image on Discord's CDN in a new tab", async () => {
    const { user } = render(manageApi(managedList()).api);
    await user.click(await screen.findByRole("button", { name: "Actions: dance" }));
    const link = await screen.findByRole("menuitem", { name: /Open image/ });
    expect(link.getAttribute("href")).toBe(
      `https://cdn.discordapp.com/emojis/${emojiIds.dance}.webp?size=128&animated=true`,
    );
    expect(link.getAttribute("target")).toBe("_blank");
  });

  it("deletes one after its dialog", async () => {
    const m = manageApi(
      managedList(),
      (): DeleteResults => ({ results: [{ id: emojiIds.wave, done: true, msg: "Deleted wave." }] }),
    );
    const { user } = render(m.api);
    await user.click(await screen.findByRole("button", { name: "Actions: wave" }));
    await user.click(await screen.findByRole("menuitem", { name: "Delete" }));
    const dialog = await screen.findByRole("alertdialog", { name: "Delete wave?" });
    within(dialog).getByText("This can't be undone.");
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(m.sent).toEqual([]);

    await user.click(screen.getByRole("button", { name: "Actions: wave" }));
    await user.click(await screen.findByRole("menuitem", { name: "Delete" }));
    await user.click(
      within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Delete" }),
    );
    await waitFor(() =>
      expect(m.sent).toEqual([
        { method: "POST", path: deletePath, body: { ids: [emojiIds.wave] } },
      ]),
    );
    await screen.findByText("Deleted: 1");
  });

  it("selects several, deletes them, lists the failures and keeps them picked", async () => {
    const m = manageApi(
      managedList(),
      (): DeleteResults => ({
        results: [
          { id: emojiIds.dance, done: true, msg: "Deleted dance." },
          { id: emojiIds.wave, done: false, msg: "Rate limited." },
        ],
      }),
    );
    const { user } = render(m.api);
    await user.click(await screen.findByRole("button", { name: "Select" }));
    expect(
      (screen.getByRole("checkbox", { name: "Select sub_hype" }) as HTMLButtonElement).disabled,
    ).toBe(true);
    screen.getByText("0 selected");
    expect((screen.getByRole("button", { name: "Delete" }) as HTMLButtonElement).disabled).toBe(
      true,
    );
    await user.click(screen.getByRole("checkbox", { name: "Select dance" }));
    await user.click(screen.getByRole("checkbox", { name: "Select wave" }));
    screen.getByText("2 selected");
    await user.click(screen.getByRole("button", { name: "Delete" }));
    const dialog = await screen.findByRole("alertdialog", { name: "Delete 2 emoji?" });
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() =>
      expect(m.sent).toEqual([
        { method: "POST", path: deletePath, body: { ids: [emojiIds.dance, emojiIds.wave] } },
      ]),
    );
    await screen.findByText("Deleted: 1");
    screen.getByText("wave: Rate limited.");
    // The failed one stays picked, to try again.
    screen.getByText("1 selected");
    expect(screen.getByRole("checkbox", { name: "Select wave" }).getAttribute("aria-checked")).toBe(
      "true",
    );
  });

  it("caps the selection at 25", async () => {
    const many = Array.from({ length: 26 }, (_, i) =>
      emoji({ id: String(1215000000000000600n + BigInt(i)), name: `e${i}` }),
    );
    const { user } = render(manageApi(managedList({ emoji: many })).api);
    await user.click(await screen.findByRole("button", { name: "Select" }));
    for (let i = 0; i < 25; i++) {
      await user.click(screen.getByRole("checkbox", { name: `Select e${i}` }));
    }
    screen.getByText("25 selected");
    expect(
      (screen.getByRole("checkbox", { name: "Select e25" }) as HTMLButtonElement).disabled,
    ).toBe(true);
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("checkbox")).toBeNull();
  });
});
