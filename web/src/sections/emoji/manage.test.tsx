import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { DeleteResults, Edited, List } from "@/api/gen/emoji";
import {
  apiError,
  deferred,
  dropFocus,
  fakeApi,
  me,
  refetched,
  renderApp,
  settled,
} from "@/test/app";
import { emoji, emojiIds, emojiSection, list, managedList, roleIds, roles } from "./fixtures";
import { deletePath, editPath, emojiPath, rolesPath } from "./model";
import { section } from "./routes";

interface Sent {
  readonly method: string;
  readonly path: string;
  readonly body: unknown;
}

/** A fake API: GET /emoji answers `got` (read each time), GET /emoji/roles the roles, every send `answer`. */
function manageApi(
  got: List | (() => unknown),
  answer: (s: Sent) => unknown = () => new Error("unexpected"),
) {
  const sent: Sent[] = [];
  let lists = 0;
  const api = fakeApi({
    me: () => Promise.resolve(me({ sections: [emojiSection] })),
    get: <T,>(path: string) => {
      if (path === emojiPath) {
        lists++;
        const v = typeof got === "function" ? got() : got;
        return v instanceof Error ? Promise.reject(v) : Promise.resolve(v as T);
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
        {
          method: "PATCH",
          path: editPath(emojiIds.wave),
          body: { name: "hello", baseName: "wave" },
        },
      ]),
    );
    await waitFor(() => expect(screen.queryByRole("textbox", { name: /New name/ })).toBeNull());
  });

  it("shows a refused rename on the tile, where Escape still cancels", async () => {
    const answer = deferred<Error>();
    const m = manageApi(managedList(), () => answer.promise.then((e) => Promise.reject(e)));
    const { user } = render(m.api);
    await user.click(await screen.findByRole("button", { name: "Actions: wave" }));
    await user.click(await screen.findByRole("menuitem", { name: "Rename" }));
    const input = screen.getByRole("textbox", { name: "New name: wave" });
    await user.clear(input);
    await user.type(input, "dance{Enter}");
    await waitFor(() => expect(input.matches(":disabled")).toBe(true));
    dropFocus();
    answer.resolve(apiError(409, "refused", "Name in use: <:dance:1215000000000000402>."));
    await screen.findByText("Name in use: <:dance:1215000000000000402>.");
    await waitFor(() => expect(document.activeElement).toBe(input));
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("textbox", { name: "New name: wave" })).toBeNull();
  });

  /** The managed list with wave changed. */
  const waveAs = (over: Parameters<typeof emoji>[0]) => {
    const l = managedList();
    return { ...l, emoji: l.emoji.map((e) => (e.id === emojiIds.wave ? emoji(over) : e)) };
  };

  it("keeps a rename when someone else's shows in a refetch, or the refetch fails", async () => {
    let got: unknown = managedList();
    const m = manageApi(() => got);
    const { user, queryClient } = render(m.api);
    await user.click(await screen.findByRole("button", { name: "Actions: wave" }));
    await user.click(await screen.findByRole("menuitem", { name: "Rename" }));
    await user.type(screen.getByRole("textbox", { name: "New name: wave" }), "2");
    got = new Error("offline");
    await refetched(queryClient);
    expect(screen.getByRole("textbox", { name: /^New name/ })).toHaveProperty("value", "wave2");
    // The same emoji again, with another role: not what the rename is made on.
    got = waveAs({ roles: [roleIds.mods] });
    await refetched(queryClient);
    expect(screen.queryByText("Changed elsewhere")).toBeNull();
    got = waveAs({ name: "theirs" });
    await refetched(queryClient);
    await screen.findByText("Changed elsewhere");
    expect(screen.getByRole("textbox", { name: /^New name/ })).toHaveProperty("value", "wave2");
    await user.type(screen.getByRole("textbox", { name: /^New name/ }), "{Enter}");
    expect(m.sent).toEqual([]);
  });

  it("shows the renamed emoji, not a list read before the save and answered after it", async () => {
    let got: unknown = managedList();
    const m = manageApi(
      () => got,
      () => {
        got = waveAs({ name: "hello" });
        return edited({ name: "hello" });
      },
    );
    const { user, queryClient } = render(m.api);
    await user.click(await screen.findByRole("button", { name: "Actions: wave" }));
    await user.click(await screen.findByRole("menuitem", { name: "Rename" }));
    const late = deferred<unknown>();
    got = late.promise;
    void queryClient.refetchQueries();
    await user.type(screen.getByRole("textbox", { name: "New name: wave" }), "2{Enter}");
    await screen.findByRole("button", { name: "Actions: hello" });
    late.resolve(managedList());
    await settled();
    expect(screen.getByRole("button", { name: "Actions: hello" })).toBeDefined();
  });

  it("renames again before the list is read again", async () => {
    let got: unknown = managedList();
    const m = manageApi(
      () => got,
      () => {
        got = new Promise(() => undefined);
        return edited({ name: "hello" });
      },
    );
    const { user } = render(m.api);
    await user.click(await screen.findByRole("button", { name: "Actions: wave" }));
    await user.click(await screen.findByRole("menuitem", { name: "Rename" }));
    await user.type(screen.getByRole("textbox", { name: "New name: wave" }), "2{Enter}");
    await user.click(await screen.findByRole("button", { name: "Actions: hello" }));
    await user.click(await screen.findByRole("menuitem", { name: "Rename" }));
    await user.type(screen.getByRole("textbox", { name: "New name: hello" }), "3{Enter}");
    await waitFor(() => expect(m.sent).toHaveLength(2));
    expect(m.sent[1]).toMatchObject({ body: { baseName: "hello" } });
  });

  it("keeps a roles edit when someone else's shows in a refetch", async () => {
    let got: unknown = managedList();
    const m = manageApi(() => got);
    const { user, queryClient } = render(m.api);
    await user.click(await screen.findByRole("button", { name: "Actions: wave" }));
    await user.click(await screen.findByRole("menuitem", { name: "Roles" }));
    const sheet = await screen.findByRole("dialog", { name: "Roles: wave" });
    await user.click(await within(sheet).findByRole("button", { name: "Add role" }));
    await user.click(await screen.findByRole("option", { name: "Server Booster" }));
    await user.keyboard("{Escape}");
    got = waveAs({ roles: [roleIds.mods] });
    await refetched(queryClient);
    await within(sheet).findByText("Changed elsewhere");
    expect(within(sheet).getByText("Server Booster")).toBeDefined();
    expect(within(sheet).getByRole("button", { name: "Save" })).toHaveProperty("disabled", true);
    await user.click(within(sheet).getByRole("button", { name: "Discard and reload" }));
    expect(within(sheet).getByText("Mods")).toBeDefined();
    expect(within(sheet).queryByText("Server Booster")).toBeNull();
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
          body: {
            roles: [roleIds.twitch, roleIds.gone, roleIds.booster],
            baseRoles: [roleIds.twitch, roleIds.gone],
          },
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
