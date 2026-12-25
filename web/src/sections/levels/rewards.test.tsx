import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Section } from "@/api/gen/dashboard";
import type { ResyncPreview, Rewards } from "@/api/gen/levels";
import { ApiError } from "@/app/api";
import { fakeApi, me, refetched, renderApp } from "@/test/app";
import { field, group, quiet } from "@/test/settings";
import { levelsSection, reward, rewards, role, roleIds, settingsSection } from "./fixtures";
import { outboxPollMs, resyncPath } from "./model";
import { section } from "./routes";

interface Sent {
  readonly method: string;
  readonly path: string;
  readonly body: unknown;
}

const base = "/api/m/levels/rewards";

/**
 * A fake API for the page: GET /rewards answers each of `gets` in turn (the last one again), every
 * other call `answer`; both recorded. `caps` are the viewer's besides staff's.
 */
function levelsApi(
  gets: (Rewards | Error)[],
  {
    answer = () => new Error("unexpected send"),
    caps = ["levels.rewards"],
    sections = [levelsSection, settingsSection],
    preview = { members: 42, syncs: "on" },
  }: {
    answer?: (s: Sent) => unknown;
    preview?: ResyncPreview | Error;
    caps?: string[];
    sections?: Section[];
  } = {},
) {
  const calls: string[] = [];
  const sent: Sent[] = [];
  const api = fakeApi({
    me: () => {
      const m = me({ sections });
      return Promise.resolve({ ...m, caps: [...m.caps, ...caps, "settings.view"] });
    },
    get: <T,>(path: string) => {
      if (path in quiet) {
        return Promise.resolve(quiet[path] as T);
      }
      calls.push(path);
      const v = gets[Math.min(calls.length - 1, gets.length - 1)];
      if (path === resyncPath) {
        return preview instanceof Error ? Promise.reject(preview) : Promise.resolve(preview as T);
      }
      if (path !== base) {
        return Promise.reject(new Error(`unexpected ${path}`));
      }
      return v instanceof Error ? Promise.reject(v) : Promise.resolve(v as T);
    },
    send: <T,>(method: string, path: string, body?: unknown) => {
      const s = { method, path, body };
      sent.push(s);
      const v = answer(s);
      return v instanceof Error ? Promise.reject(v) : Promise.resolve(v as T);
    },
  });
  return { api, calls, sent };
}

function render(api: ReturnType<typeof levelsApi>["api"], path = "/m/levels/rewards") {
  return renderApp(api, { path, sections: [section] });
}

function rows(): HTMLElement[] {
  return within(screen.getByRole("main")).getAllByRole("listitem");
}

function syncs(): HTMLElement {
  return screen.getByRole("region", { name: "Role syncs" });
}

function refusal(status: number, code: string, message: string, field = "role"): ApiError {
  return new ApiError(status, { code, message, fields: [{ field, code: "x", message }] });
}

describe("rewards page", () => {
  it("lists rewards by level with their states and the count", async () => {
    const { api } = levelsApi([rewards()]);
    render(api);
    expect(await screen.findByRole("heading", { level: 1, name: "Levels" })).toBeDefined();
    await screen.findByText("Regular");
    expect(rows().map((r) => r.textContent?.replace(/\s+/g, " ").trim())).toEqual([
      "Level 5Newcomer",
      "Level 10Regular",
      `Level 15Deleted role ${roleIds.gone}Deleted`,
      "Level 30AdminsAbove the bot",
      "Level 40BoosterManaged",
    ]);
    expect(screen.getByText("5 / 100")).toBeDefined();
  });

  it("says which are kept to who doesn't see the settings", async () => {
    const { api } = levelsApi([rewards({ mode: "replace" })], { sections: [levelsSection] });
    render(api);
    expect(await screen.findByText("Reward roles kept: Highest only")).toBeDefined();
  });

  it("offers no form and no Remove without levels.rewards", async () => {
    const { api } = levelsApi([rewards({ outbox: { due: 0, retrying: 0 } })], { caps: [] });
    render(api);
    await screen.findByText("Regular");
    expect(screen.queryByRole("form", { name: "Add reward" })).toBeNull();
    expect(screen.queryByRole("button", { name: /Remove reward/ })).toBeNull();
    expect(screen.queryByRole("button", { name: "Sync roles" })).toBeNull();
    // The outbox is shown to every viewer.
    expect(within(syncs()).getByText("None waiting")).toBeDefined();
  });

  it("says when there are no rewards", async () => {
    const { api } = levelsApi([rewards({ rewards: [] })]);
    render(api);
    expect(await screen.findByText("No rewards")).toBeDefined();
    expect(screen.getByText("0 / 100")).toBeDefined();
  });

  it("lists roles the viewer can't add as disabled, with the reason", async () => {
    const { api } = levelsApi([rewards()]);
    render(api);
    const select = await screen.findByRole("combobox", { name: "Role" });
    const options = within(select)
      .getAllByRole("option")
      .map((o) => `${o.textContent}${(o as HTMLOptionElement).disabled ? " (disabled)" : ""}`);
    expect(options).toEqual([
      "Select role",
      "Admins – above the bot (disabled)",
      "Helper – above the bot (disabled)",
      "Seniors – above your role (disabled)",
      "Free",
      "Booster – managed (disabled)",
      "Regular – level 10 (disabled)",
      "Newcomer – level 5 (disabled)",
    ]);
  });

  it("adds a reward: sends the level and role, shows the answer, clears the form", async () => {
    const after = rewards({
      rewards: [
        ...rewards().rewards,
        reward({ role: roleIds.free, level: 12, name: "Free", color: 0 }),
      ].sort((a, b) => a.level - b.level),
      roles: rewards().roles.map((r) =>
        r.id === roleIds.free ? role({ ...r, refusal: "rewarded", level: 12 }) : r,
      ),
    });
    const { api, sent } = levelsApi([rewards()], { answer: () => after });
    const { user } = render(api);
    const add = await screen.findByRole("button", { name: "Add" });
    expect((add as HTMLButtonElement).disabled).toBe(true);
    await user.type(screen.getByRole("spinbutton", { name: "Level" }), "12");
    expect((add as HTMLButtonElement).disabled).toBe(true);
    await user.selectOptions(screen.getByRole("combobox", { name: "Role" }), "Free");
    await user.click(add);
    await waitFor(() => expect(rows()).toHaveLength(6));
    expect(sent).toEqual([{ method: "POST", path: base, body: { level: 12, role: roleIds.free } }]);
    expect(rows()[2]?.textContent).toContain("Free");
    expect((screen.getByRole("spinbutton", { name: "Level" }) as HTMLInputElement).value).toBe("");
    expect((screen.getByRole("combobox", { name: "Role" }) as HTMLSelectElement).value).toBe("");
  });

  it("keeps the page and a reward half entered when a refetch fails", async () => {
    const { api } = levelsApi([rewards(), new Error("offline")]);
    const { user, queryClient } = render(api);
    await user.type(await screen.findByRole("spinbutton", { name: "Level" }), "20");
    await refetched(queryClient, ["levels"]);
    expect(screen.getByRole("spinbutton", { name: "Level" })).toHaveProperty("value", "20");
  });

  it("keeps Add off for a level outside 1 to 838", async () => {
    const { api } = levelsApi([rewards()]);
    const { user } = render(api);
    const level = await screen.findByRole("spinbutton", { name: "Level" });
    await user.selectOptions(screen.getByRole("combobox", { name: "Role" }), "Free");
    for (const v of ["0", "839", "2.5"]) {
      await user.clear(level);
      await user.type(level, v);
      expect((screen.getByRole("button", { name: "Add" }) as HTMLButtonElement).disabled).toBe(
        true,
      );
      expect(level.getAttribute("aria-invalid")).toBe("true");
    }
    await user.clear(level);
    await user.type(level, "838");
    expect((screen.getByRole("button", { name: "Add" }) as HTMLButtonElement).disabled).toBe(false);
  });

  it("shows a refusal and reloads the rewards, which moved meanwhile", async () => {
    const moved = rewards({
      roles: rewards().roles.map((r) =>
        r.id === roleIds.free ? role({ ...r, refusal: "rewarded", level: 7 }) : r,
      ),
    });
    const { api, calls } = levelsApi([rewards(), moved], {
      answer: () => refusal(422, "validation", "Already the reward of level 7."),
    });
    const { user } = render(api);
    await user.type(await screen.findByRole("spinbutton", { name: "Level" }), "12");
    await user.selectOptions(screen.getByRole("combobox", { name: "Role" }), "Free");
    await user.click(screen.getByRole("button", { name: "Add" }));
    expect(await screen.findByText("Already the reward of level 7.")).toBeDefined();
    await waitFor(() => expect(calls).toHaveLength(2));
    await screen.findByRole("option", { name: "Free – level 7" });
  });

  it("is full at 100 rewards", async () => {
    const many = Array.from({ length: 100 }, (_, i) =>
      reward({ role: String(1215000000000001000n + BigInt(i)), level: i + 1, name: `R${i}` }),
    );
    const { api } = levelsApi([rewards({ rewards: many })]);
    render(api);
    const full = await screen.findByRole("button", { name: "Rewards full" });
    expect((full as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByText("100 / 100")).toBeDefined();
  });

  it("removes a reward after confirming", async () => {
    const after = rewards({ rewards: rewards().rewards.filter((r) => r.role !== roleIds.regular) });
    const { api, sent } = levelsApi([rewards()], { answer: () => after });
    const { user } = render(api);
    await user.click(await screen.findByRole("button", { name: "Remove reward Regular" }));
    const dialog = await screen.findByRole("alertdialog", { name: "Remove reward Regular?" });
    await user.click(within(dialog).getByRole("button", { name: "Remove" }));
    await waitFor(() => expect(rows()).toHaveLength(4));
    expect(sent).toEqual([
      { method: "DELETE", path: `${base}/${roleIds.regular}`, body: undefined },
    ]);
    expect(screen.queryByText("Regular")).toBeNull();
  });

  it("names a deleted role by ID, and cancelling sends nothing", async () => {
    const { api, sent } = levelsApi([rewards()]);
    const { user } = render(api);
    await user.click(
      await screen.findByRole("button", { name: `Remove reward Deleted role ${roleIds.gone}` }),
    );
    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(sent).toEqual([]);
  });

  it("reloads after removing a reward someone else removed", async () => {
    const gone = rewards({ rewards: rewards().rewards.filter((r) => r.role !== roleIds.regular) });
    const { api, calls } = levelsApi([rewards(), gone], {
      answer: () => new ApiError(404, { code: "not_found", message: "Not found.", fields: [] }),
    });
    const { user } = render(api);
    await user.click(await screen.findByRole("button", { name: "Remove reward Regular" }));
    await user.click(
      within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Remove" }),
    );
    expect(await screen.findByText("Not found.")).toBeDefined();
    await waitFor(() => expect(calls).toHaveLength(2));
    await waitFor(() => expect(rows()).toHaveLength(4));
  });

  it("resyncs after confirming: shows the count queued and the outbox", async () => {
    const { api, calls, sent } = levelsApi([rewards()], {
      answer: () => ({ queued: 42, outbox: { due: 42, retrying: 0 } }),
    });
    const { user } = render(api);
    await user.click(await screen.findByRole("button", { name: "Sync roles" }));
    const dialog = await screen.findByRole("alertdialog", { name: "Sync reward roles?" });
    expect(await within(dialog).findByText("Members: 42")).toBeDefined();
    expect(calls).toContain(resyncPath);
    await user.click(within(dialog).getByRole("button", { name: "Sync" }));
    expect(await within(syncs()).findByRole("status")).toHaveProperty("textContent", "Queued: 42");
    const opener = screen.getByRole("button", { name: "Sync roles" });
    await waitFor(() => expect(document.activeElement).toBe(opener));
    expect(within(syncs()).getByText("42 waiting, 0 trying again")).toBeDefined();
    expect(sent).toEqual([{ method: "POST", path: "/api/m/levels/resync", body: {} }]);
  });

  it("cancelling the resync sends nothing", async () => {
    const { api, sent } = levelsApi([rewards()]);
    const { user } = render(api);
    await user.click(await screen.findByRole("button", { name: "Sync roles" }));
    await user.click(
      within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Cancel" }),
    );
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(sent).toEqual([]);
    const opener = screen.getByRole("button", { name: "Sync roles" });
    await waitFor(() => expect(document.activeElement).toBe(opener));
  });

  it("shows a refused resync", async () => {
    const { api } = levelsApi([rewards()], {
      answer: () => new ApiError(403, { code: "forbidden", message: "Forbidden.", fields: [] }),
    });
    const { user } = render(api);
    await user.click(await screen.findByRole("button", { name: "Sync roles" }));
    const dialog = await screen.findByRole("alertdialog");
    await within(dialog).findByText("Members: 42");
    await user.click(within(dialog).getByRole("button", { name: "Sync" }));
    expect(await within(syncs()).findByText("Forbidden.")).toBeDefined();
    await waitFor(() =>
      expect(document.activeElement).toBe(screen.getByRole("button", { name: "Sync roles" })),
    );
  });

  it("says when syncs don't run", async () => {
    const { api } = levelsApi([rewards({ syncs: "shadow" })]);
    render(api);
    expect(
      await within(await screen.findByRole("region", { name: "Role syncs" })).findByText("Shadow"),
    ).toBeDefined();
  });

  it("says when reward roles are off", async () => {
    const { api } = levelsApi([rewards({ syncs: "off" })]);
    render(api);
    await screen.findByText("Regular");
    expect(within(syncs()).getByText("Give reward roles: off")).toBeDefined();
    expect(within(syncs()).queryByText("Shadow")).toBeNull();
  });

  it("while Levels is Off keeps the rewards to edit and offers no sync", async () => {
    const { api } = levelsApi([rewards({ syncs: "feature_off", outbox: { due: 4, retrying: 0 } })]);
    render(api);
    await screen.findByText("Regular");
    expect(within(syncs()).getByText("Levels: Off")).toBeDefined();
    expect(within(syncs()).queryByRole("button")).toBeNull();
    expect(screen.getByRole("form", { name: "Add reward" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Remove reward Regular" })).toBeDefined();
  });

  it("has the settings of the rewards over them, and says when they give none", async () => {
    const levels = group({
      name: "levels",
      title: "Levels",
      sections: [
        {
          title: "XP",
          scopes: [],
          fields: [field({ key: "cooldown", kind: "int", label: "Cooldown", value: 60 })],
        },
        {
          title: "Rewards",
          scopes: [],
          fields: [
            field({ key: "reward_roles", kind: "bool", label: "Give reward roles", value: false }),
          ],
        },
      ],
    });
    const { api } = levelsApi([rewards({ syncs: "off" }), rewards()], {
      answer: () => ({ ...levels, version: levels.version + 1 }),
      caps: ["levels.rewards", "settings.levels"],
    });
    const get = api.get;
    const { user } = render({
      ...api,
      get: <T,>(path: string) =>
        path === "/api/m/settings/groups"
          ? Promise.resolve({ groups: [levels] } as T)
          : get<T>(path),
    });
    const form = within(await screen.findByRole("form", { name: "Levels" }));
    expect(form.queryByText("Cooldown")).toBeNull();
    expect(form.getByText("No roles given")).toBeDefined();
    await user.click(form.getByRole("switch", { name: "Give reward roles" }));
    expect(form.queryByText("No roles given")).toBeNull();
    // Saved, the sync's card follows at once.
    expect(within(syncs()).getByText("Give reward roles: off")).toBeDefined();
    await user.click(form.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(within(syncs()).queryByText("Give reward roles: off")).toBeNull());
  });

  it("offers no Resync while reward roles are off", async () => {
    const { api, sent } = levelsApi([rewards({ syncs: "off" })], {
      preview: { members: 42, syncs: "off" },
    });
    const { user } = render(api);
    await user.click(await screen.findByRole("button", { name: "Sync roles" }));
    const dialog = await screen.findByRole("alertdialog");
    await within(dialog).findByText("Give reward roles: off");
    expect(
      (within(dialog).getByRole("button", { name: "Sync" }) as HTMLButtonElement).disabled,
    ).toBe(true);
    expect(sent).toEqual([]);
  });

  it("reloads while syncs wait, and stops once the outbox is empty", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const { api, calls } = levelsApi([
        rewards({ outbox: { due: 120, retrying: 2 } }),
        rewards({ outbox: { due: 20, retrying: 1 } }),
        rewards({ outbox: { due: 0, retrying: 0 } }),
      ]);
      render(api);
      await screen.findByText("120 waiting, 2 trying again");
      await vi.advanceTimersByTimeAsync(outboxPollMs);
      await screen.findByText("20 waiting, 1 trying again");
      await vi.advanceTimersByTimeAsync(outboxPollMs);
      await screen.findByText("None waiting");
      await vi.advanceTimersByTimeAsync(outboxPollMs * 3);
      expect(calls).toHaveLength(3);
    } finally {
      vi.useRealTimers();
    }
  });

  it("offers no Resync until the count is in, nor with no member to resync", async () => {
    const { api } = levelsApi([rewards()], { preview: { members: 0, syncs: "on" } });
    const { user } = render(api);
    await user.click(await screen.findByRole("button", { name: "Sync roles" }));
    const dialog = await screen.findByRole("alertdialog");
    await within(dialog).findByText("Members: 0");
    expect(
      (within(dialog).getByRole("button", { name: "Sync" }) as HTMLButtonElement).disabled,
    ).toBe(true);
  });

  it("shows why the count failed, and offers no Resync", async () => {
    const { api } = levelsApi([rewards()], {
      preview: new ApiError(403, { code: "forbidden", message: "Forbidden.", fields: [] }),
    });
    const { user } = render(api);
    await user.click(await screen.findByRole("button", { name: "Sync roles" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(await within(dialog).findByText("Forbidden.")).toBeDefined();
    expect(
      (within(dialog).getByRole("button", { name: "Sync" }) as HTMLButtonElement).disabled,
    ).toBe(true);
  });

  it("doesn't reload for retries alone", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const { api, calls } = levelsApi([rewards({ outbox: { due: 0, retrying: 4 } })]);
      render(api);
      await screen.findByText("Regular");
      await vi.advanceTimersByTimeAsync(outboxPollMs * 3);
      expect(calls).toHaveLength(1);
    } finally {
      vi.useRealTimers();
    }
  });
});
