import { cleanup, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { MemberLevels } from "@/api/gen/levels";
import { ApiError } from "@/app/api";
import type { Section } from "@/app/sections";
import { fakeApi, feature, me, refetched, renderApp } from "@/test/app";
import { levelsSection, memberLevels, xpChange } from "./fixtures";
import { memberLevelsPath, memberXPPath, resyncPath } from "./model";
import { section } from "./routes";

const ana = "1188000000000000472";

interface Sent {
  readonly method: string;
  readonly path: string;
  readonly body: unknown;
}

/** A fake API for the member page with the levels section; `caps` are the viewer's besides staff's. */
function memberApi({
  caps = ["levels.rewards"],
  levels = memberLevels,
  answer = (): unknown => ({ queued: 1, outbox: { due: 1, retrying: 0 } }),
  mode = "on",
  sections = [levelsSection.name],
}: {
  caps?: string[];
  levels?: () => MemberLevels | Error;
  answer?: () => unknown;
  mode?: string;
  sections?: string[];
} = {}) {
  const gets: string[] = [];
  const sent: Sent[] = [];
  const api = fakeApi({
    me: () => {
      const m = me({
        sections: sections.map((name) => ({ ...levelsSection, name })),
        features: [feature({ name: "levels", mode })],
      });
      return Promise.resolve({ ...m, caps: [...m.caps, ...caps] });
    },
    get: <T,>(path: string) => {
      gets.push(path);
      if (path === memberLevelsPath(ana)) {
        const l = levels();
        return l instanceof Error ? Promise.reject(l) : Promise.resolve(l as T);
      }
      return path === `${resyncPath}?member=${ana}`
        ? Promise.resolve({ members: 1, syncs: "on" } as T)
        : Promise.reject(new Error(`unexpected ${path}`));
    },
    send: <T,>(method: string, path: string, body?: unknown) => {
      sent.push({ method, path, body });
      const v = answer();
      return v instanceof Error ? Promise.reject(v) : Promise.resolve(v as T);
    },
  });
  return { api, gets, sent };
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("member page's Levels panel", () => {
  it("resyncs the member after confirming the count of 1", async () => {
    const { api, gets, sent } = memberApi();
    const { user } = renderApp(api, { path: `/members/${ana}`, sections: [section] });
    await user.click(await screen.findByRole("button", { name: "Sync roles" }));
    const dialog = await screen.findByRole("alertdialog", { name: "Sync reward roles?" });
    expect(await within(dialog).findByText("Members: 1")).toBeDefined();
    expect(gets).toContain(`${resyncPath}?member=${ana}`);
    await user.click(within(dialog).getByRole("button", { name: "Sync" }));
    expect((await screen.findByRole("status")).textContent).toBe("Queued: 1");
    expect(sent).toEqual([{ method: "POST", path: resyncPath, body: { member: ana } }]);
  });

  /** Shows the member page beside another section's panel, on a phone with `width` 390. */
  async function shown(mode: string, width: number) {
    vi.stubGlobal("innerWidth", width);
    const other: Section = {
      name: "other",
      memberPanels: [
        { id: "other", title: "levels.board", place: "main", component: () => <p>Other panel</p> },
      ],
    };
    const { api, gets } = memberApi({ mode, sections: ["levels", "other"] });
    renderApp(api, { path: `/members/${ana}`, sections: [section, other] });
    return gets;
  }

  it.each(["shadow", "on"])("is there while Levels is %s", async (mode) => {
    await shown(mode, 1280);
    expect(await screen.findByRole("region", { name: "Levels" })).toBeDefined();
    cleanup();
    await shown(mode, 390);
    expect(await screen.findByRole("tab", { name: "Levels" })).toBeDefined();
  });

  it("isn't there while Levels is Off", async () => {
    const gets = await shown("off", 1280);
    await screen.findByText("Other panel");
    expect(screen.queryByRole("region", { name: "Levels" })).toBeNull();
    expect(gets).not.toContain(memberLevelsPath(ana));
    cleanup();
    await shown("off", 390);
    await screen.findByText("Other panel");
    expect(screen.queryByRole("tab", { name: "Levels" })).toBeNull();
    expect(screen.queryByRole("region", { name: "Levels" })).toBeNull();
  });

  it("shows only their level without levels.xp and levels.rewards", async () => {
    const { changes: _, ...rest } = memberLevels();
    const { api } = memberApi({ caps: [], levels: () => rest });
    renderApp(api, { path: `/members/${ana}`, sections: [section] });
    const panel = await screen.findByRole("region", { name: "Levels" });
    await within(panel).findByText("1,500");
    expect(panel.textContent).toBe("LevelsLevel5Rank#2XP1,500This week240Messages1,234350 / 475");
    expect(within(panel).queryByRole("button")).toBeNull();
  });

  it("shows the last changes, imported XP without messages, and nobody ranked", async () => {
    const { api } = memberApi({
      caps: ["levels.xp"],
      levels: () => memberLevels({ messages: null, rank: 0 }),
    });
    renderApp(api, { path: `/members/${ana}`, sections: [section] });
    const list = await screen.findByRole("list", { name: "XP changes" });
    const [first, second] = within(list).getAllByRole("listitem");
    expect(first?.textContent).toMatch(/^1,000 → 1,500.*Event prize.*RowanDashboard$/);
    expect(second?.textContent).toMatch(/^0 → 1,000.*Import$/);
    const panel = screen.getByRole("region", { name: "Levels" });
    expect(within(panel).getByText("Not ranked")).toBeDefined();
    expect(within(panel).queryByText("Messages")).toBeNull();
    expect(screen.queryByRole("button", { name: "Sync roles" })).toBeNull();
  });

  it("keeps the resync when their level can't be read", async () => {
    const { api } = memberApi({ levels: () => new Error("down") });
    renderApp(api, { path: `/members/${ana}`, sections: [section] });
    expect(await screen.findByRole("button", { name: "Retry" })).toBeDefined();
    expect(screen.getByRole("button", { name: "Sync roles" })).toBeDefined();
  });

  it("shows a refused resync", async () => {
    const { api } = memberApi({
      answer: () => new ApiError(403, { code: "forbidden", message: "Forbidden.", fields: [] }),
    });
    const { user } = renderApp(api, { path: `/members/${ana}`, sections: [section] });
    await user.click(await screen.findByRole("button", { name: "Sync roles" }));
    const dialog = await screen.findByRole("alertdialog");
    await within(dialog).findByText("Members: 1");
    await user.click(within(dialog).getByRole("button", { name: "Sync" }));
    expect(await screen.findByText("Forbidden.")).toBeDefined();
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  });
});

describe("Adjust XP", () => {
  const done = { oldXp: 1500, newXp: 1600, oldLevel: 5, newLevel: 5 };

  /** The member page with the dialog open. */
  async function open(o: Parameters<typeof memberApi>[0] = {}) {
    const fake = memberApi({ caps: ["levels.xp"], answer: () => done, ...o });
    const { user, queryClient } = renderApp(fake.api, {
      path: `/members/${ana}`,
      sections: [section],
    });
    await user.click(await screen.findByRole("button", { name: "Adjust XP" }));
    const dialog = await screen.findByRole("alertdialog", { name: "Adjust XP" });
    const field = (name: string) => within(dialog).getByLabelText(name);
    const button = (name: string) =>
      within(dialog).getByRole<HTMLButtonElement>("button", { name });
    return { ...fake, user, queryClient, dialog, field, button };
  }

  it("gives XP with a reason, says what it did and reads the member again", async () => {
    const { user, field, button, sent, gets } = await open();
    expect(document.activeElement).toBe(field("XP"));
    expect(button("Add").disabled).toBe(true);
    await user.type(field("XP"), "100");
    expect(button("Add").disabled).toBe(true);
    await user.type(field("Reason"), " Event ");
    const before = gets.length;
    await user.click(button("Add"));
    expect((await screen.findByRole("status")).textContent).toBe("XP: 1,500 → 1,600");
    expect(sent).toEqual([
      {
        method: "POST",
        path: memberXPPath(ana),
        body: { op: "add", amount: 100, reason: "Event", once: expect.stringMatching(/^\w{32}$/) },
      },
    ]);
    await waitFor(() => expect(gets.slice(before)).toContain(memberLevelsPath(ana)));
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Adjust XP" }));
  });

  it("takes 0 only to set, and a whole number up to the cap", async () => {
    const { user, dialog, field, button } = await open();
    await user.type(field("Reason"), "r");
    for (const [op, amount, ok] of [
      ["Add", "0", false],
      ["Add", "1", true],
      ["Remove", "0", false],
      ["Set", "0", true],
      ["Set", "1000000000", true],
      ["Set", "1000000001", false],
      ["Add", "1.5", false],
      ["Add", "-5", false],
    ] as const) {
      await user.click(within(dialog).getByRole("radio", { name: op }));
      await user.clear(field("XP"));
      await user.type(field("XP"), amount);
      expect([op, amount, !button(op).disabled]).toEqual([op, amount, ok]);
    }
  });

  it("sends the same request again after a failure", async () => {
    let fail = true;
    const { user, field, button, sent } = await open({
      answer: () => {
        const v = fail
          ? new ApiError(500, { code: "internal", message: "Internal error.", fields: [] })
          : done;
        fail = false;
        return v;
      },
    });
    await user.type(field("XP"), "100");
    await user.type(field("Reason"), "r");
    await user.click(button("Add"));
    expect(await screen.findByText("Internal error.")).toBeDefined();
    await user.click(button("Add"));
    await screen.findByRole("status");
    expect(sent).toHaveLength(2);
    expect(sent[1]?.body).toEqual(sent[0]?.body);
  });

  it("shows a refusal at its field until it changes", async () => {
    const refused = {
      code: "validation",
      message: "XP: no change.",
      fields: [{ field: "amount", code: "levels.xp.same", message: "XP: no change." }],
    };
    const { user, dialog, field, button } = await open({
      answer: () => new ApiError(422, refused),
    });
    await user.click(within(dialog).getByRole("radio", { name: "Set" }));
    await user.type(field("XP"), "1500");
    await user.type(field("Reason"), "r");
    await user.click(button("Set"));
    expect(await within(dialog).findAllByText("XP: no change.")).toHaveLength(1);
    expect(field("XP").getAttribute("aria-invalid")).toBe("true");
    await user.type(field("XP"), "1");
    expect(within(dialog).queryByText("XP: no change.")).toBeNull();
  });

  it("holds a set back when someone else changed the XP, and keeps the edits over theirs", async () => {
    let levels = memberLevels();
    let stale = true;
    const { user, dialog, field, button, sent } = await open({
      levels: () => levels,
      answer: () => {
        if (!stale) {
          return done;
        }
        stale = false;
        levels = memberLevels({
          xp: 9000,
          changes: [xpChange({ id: 9, oldXp: 1500, newXp: 9000 }), ...(levels.changes ?? [])],
        });
        return new ApiError(409, { code: "conflict", message: "Changed.", fields: [] });
      },
    });
    await user.click(within(dialog).getByRole("radio", { name: "Set" }));
    await user.type(field("XP"), "100");
    await user.type(field("Reason"), "r");
    await user.click(button("Set"));
    const notice = await within(dialog).findByRole("alert");
    await waitFor(() => expect(notice.textContent).toContain("1,500 → 9,000"));
    expect(notice.textContent).toContain("Rowan");
    expect(button("Set").disabled).toBe(true);
    await user.click(within(dialog).getByRole("button", { name: "Reload" }));
    expect((field("XP") as HTMLInputElement).value).toBe("100");
    await user.click(button("Set"));
    await screen.findByRole("status");
    expect(sent.map((s) => (s.body as { base?: number }).base)).toEqual([7, 9]);
  });

  it("adds whatever someone else changed meanwhile", async () => {
    let levels = memberLevels();
    const { user, queryClient, dialog, field, button, sent } = await open({ levels: () => levels });
    await user.type(field("XP"), "100");
    levels = memberLevels({ xp: 9000, changes: [xpChange({ id: 9 })] });
    await user.type(field("Reason"), "r");
    await refetched(queryClient);
    await within(dialog).findByText("9,000");
    expect(within(dialog).queryByRole("alert")).toBeNull();
    await user.click(button("Add"));
    await screen.findByRole("status");
    expect(sent[0]?.body).not.toHaveProperty("base");
  });
});
