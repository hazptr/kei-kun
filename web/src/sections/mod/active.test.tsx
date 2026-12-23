import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { ActiveChannel, ActiveChannels } from "@/api/gen/mod";
import { fullTime } from "@/app/list";
import { fakeApi, me, refetched, renderApp } from "@/test/app";
import { action, general, history, lockdownStatus, media, rowan } from "./channels-fixtures";
import { section } from "./routes";

const base = "/api/m/mod";
const endsAt = "2026-12-12T14:01:00Z";

const item = (over: Partial<ActiveChannel> = {}): ActiveChannel => ({
  channelId: general,
  channelName: "general",
  type: 0,
  lock: { state: "active", endsAt, lockdown: false },
  moderatorId: rowan,
  reason: "raid",
  lockedAt: "2026-12-12T12:01:00Z",
  cause: "",
  canUnlock: true,
  ...over,
});

function setup(items: ActiveChannel[]) {
  const state = { items };
  const sent: unknown[] = [];
  const api = fakeApi({
    me: () =>
      Promise.resolve(
        me({
          caps: ["dashboard.use", "mod.cases.view"],
          sections: [{ name: "mod", title: "Moderation", cap: "mod.cases.view" }],
        }),
      ),
    get: <T,>(p: string) => {
      const answer: ActiveChannels = { items: state.items, people: history().people };
      const empty = { items: [], next: "", total: 0, people: {} };
      return p === `${base}/active/channels`
        ? Promise.resolve(answer as T)
        : p === `${base}/lockdown`
          ? Promise.resolve(lockdownStatus({ reason: "raid night" }) as T)
          : Promise.resolve(empty as T);
    },
    send: <T,>(method: string, p: string, body?: unknown) => {
      sent.push([method, p, body]);
      state.items = state.items.slice(1);
      return Promise.resolve(action({ action: "unlock", purge: null }) as T);
    },
  });
  return { ...renderApp(api, { path: "/m/mod/active", sections: [section] }), state, sent };
}

describe("the Active page", () => {
  it("lists the locked channels with their end, reason and what fails", async () => {
    setup([
      item(),
      item({
        channelId: media,
        channelName: "media",
        lock: { state: "lifting", endsAt: null, lockdown: false },
        reason: "",
        cause: "permissions",
        canUnlock: false,
      }),
    ]);
    expect(await screen.findByText(`Locked: Until ${fullTime(endsAt)}`)).toBeDefined();
    const rows = within(screen.getByRole("region", { name: "Channels" })).getAllByRole("listitem");
    expect(rows).toHaveLength(2);
    expect(within(rows[0] as HTMLElement).getByText("raid")).toBeDefined();
    expect(within(rows[0] as HTMLElement).getByText("Rowan")).toBeDefined();
    expect(within(rows[1] as HTMLElement).getByText("Unlocking")).toBeDefined();
    expect(within(rows[1] as HTMLElement).getByText("Failed: missing permissions")).toBeDefined();
    expect(screen.queryByRole("button", { name: "Unlock media" })).toBeNull();
  });

  it("shows the lockdown, and which locks are its", async () => {
    setup([item({ lock: { state: "active", endsAt: null, lockdown: true } })]);
    const card = within(await screen.findByRole("region", { name: "Lockdown" }));
    expect(card.getByText("raid night")).toBeDefined();
    const row = within(screen.getByRole("region", { name: "Channels" })).getByRole("listitem");
    expect(within(row).getByText("Lockdown")).toBeDefined();
  });

  it("never calls a lock Discord didn't answer about failed", async () => {
    setup([
      item({ lock: { state: "applying", endsAt: null, lockdown: false }, cause: "no_answer" }),
    ]);
    expect(await screen.findByText("No answer from Discord")).toBeDefined();
    expect(screen.queryByText(/Failed/)).toBeNull();
  });

  it("unlocks one, the dialog outliving a refetch", async () => {
    const view = setup([item()]);
    await view.user.click(await screen.findByRole("button", { name: "Unlock general" }));
    const dialog = within(await screen.findByRole("alertdialog"));
    await refetched(view.queryClient);
    await view.user.click(dialog.getByRole("button", { name: "Unlock" }));
    expect(await screen.findByText("No locked channels")).toBeDefined();
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(view.sent).toEqual([["POST", `${base}/channels/${general}/unlock`, {}]]);
  });
});
