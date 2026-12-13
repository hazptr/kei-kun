import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { ApiError } from "@/app/api";
import { fakeApi, me, renderApp } from "@/test/app";
import { levelsSection } from "./fixtures";
import { resyncPath } from "./model";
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
  answer = (): unknown => ({ queued: 1, outbox: { due: 1, retrying: 0 } }),
}: {
  caps?: string[];
  answer?: () => unknown;
} = {}) {
  const gets: string[] = [];
  const sent: Sent[] = [];
  const api = fakeApi({
    me: () => {
      const m = me({ sections: [levelsSection] });
      return Promise.resolve({ ...m, caps: [...m.caps, ...caps] });
    },
    get: <T,>(path: string) => {
      gets.push(path);
      return path === `${resyncPath}?member=${ana}`
        ? Promise.resolve({ members: 1 } as T)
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

describe("member page's Levels panel", () => {
  it("resyncs the member after confirming the count of 1", async () => {
    const { api, gets, sent } = memberApi();
    const { user } = renderApp(api, { path: `/members/${ana}`, sections: [section] });
    await user.click(await screen.findByRole("button", { name: "Resync roles" }));
    const dialog = await screen.findByRole("alertdialog", { name: "Resync reward roles?" });
    expect(await within(dialog).findByText("Members: 1")).toBeDefined();
    expect(gets).toEqual([`${resyncPath}?member=${ana}`]);
    await user.click(within(dialog).getByRole("button", { name: "Resync" }));
    expect((await screen.findByRole("status")).textContent).toBe("Queued: 1");
    expect(sent).toEqual([{ method: "POST", path: resyncPath, body: { member: ana } }]);
  });

  it("is absent without levels.rewards", async () => {
    const { api } = memberApi({ caps: [] });
    renderApp(api, { path: `/members/${ana}`, sections: [section] });
    await screen.findByRole("heading", { level: 1 });
    expect(screen.queryByRole("region", { name: "Levels" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Resync roles" })).toBeNull();
  });

  it("shows a refused resync", async () => {
    const { api } = memberApi({
      answer: () => new ApiError(403, { code: "forbidden", message: "Forbidden.", fields: [] }),
    });
    const { user } = renderApp(api, { path: `/members/${ana}`, sections: [section] });
    await user.click(await screen.findByRole("button", { name: "Resync roles" }));
    const dialog = await screen.findByRole("alertdialog");
    await within(dialog).findByText("Members: 1");
    await user.click(within(dialog).getByRole("button", { name: "Resync" }));
    expect(await screen.findByText("Forbidden.")).toBeDefined();
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  });
});
