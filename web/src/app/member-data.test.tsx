import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import "@/app/App";
import { CapMemberData } from "@/api/gen/dashboard";
import { apiError, fakeApi, me, renderApp } from "@/test/app";

const ana = "1188000000000000472";

afterEach(() => {
  vi.restoreAllMocks();
});

/** The member page of someone the bot can't name, whose deletions answer `answer`. */
function open(
  caps: string[],
  answer: () => Promise<unknown> = () => Promise.resolve({ problem: "" }),
) {
  const sent: unknown[] = [];
  const viewer = me({});
  renderApp(
    fakeApi({
      me: () => Promise.resolve({ ...viewer, caps: [...viewer.caps, ...caps] }),
      get: <T,>() => Promise.resolve({ items: [] } as T),
      send: <T,>(method: string, path: string, body?: unknown) => {
        sent.push([method, path, body]);
        return answer() as Promise<T>;
      },
    }),
    { path: `/members/${ana}` },
  );
  return sent;
}

const trigger = () => screen.findByRole("button", { name: "Delete data" });
const path = `/api/members/${ana}/delete-data`;

describe("delete a member's data", () => {
  it("is there with its capability only", async () => {
    open([]);
    await screen.findByRole("link", { name: "Check access" });
    expect(screen.queryByRole("button", { name: "Delete data" })).toBeNull();
  });

  it("asks, then deletes without the moderation history", async () => {
    const sent = open([CapMemberData]);
    const user = userEvent.setup();
    await user.click(await trigger());
    const dialog = screen.getByRole("alertdialog", { name: `Delete the data of ${ana}?` });
    const box = within(dialog).getByRole("checkbox", { name: "Moderation history too" });
    expect(box.getAttribute("aria-checked")).toBe("false");
    within(dialog).getByText(/issues not yet on GitHub/);
    within(dialog).getByText("Cases, kicks and bans, honeypot hits, filing blocks");
    expect(sent).toEqual([]);
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(sent).toEqual([["POST", path, { moderation: false }]]);
    expect(document.activeElement).toBe(await trigger());
  });

  it("deletes the moderation history once ticked, and forgets the tick when cancelled", async () => {
    const sent = open([CapMemberData]);
    const user = userEvent.setup();
    await user.click(await trigger());
    await user.click(screen.getByRole("checkbox"));
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await user.click(await trigger());
    expect(screen.getByRole("checkbox").getAttribute("aria-checked")).toBe("false");
    await user.click(screen.getByRole("checkbox"));
    await user.click(screen.getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(sent).toEqual([["POST", path, { moderation: true }]]));
  });

  it("says when only files are left", async () => {
    const sent = open([CapMemberData], () =>
      Promise.resolve({ problem: "Data deleted, but some files couldn't be." }),
    );
    const user = userEvent.setup();
    await user.click(await trigger());
    await user.click(screen.getByRole("button", { name: "Delete" }));
    await screen.findByText("Data deleted, but some files couldn't be.");
    expect(screen.queryByRole("button", { name: "Delete" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(sent.length).toBe(1);
  });

  it("stays open while it runs and when it fails", async () => {
    let fail: (e: Error) => void = () => undefined;
    open(
      [CapMemberData],
      () =>
        new Promise((_, reject) => {
          fail = reject;
        }),
    );
    const user = userEvent.setup();
    await user.click(await trigger());
    await user.click(screen.getByRole("button", { name: "Delete" }));
    await user.keyboard("{Escape}");
    const button = within(screen.getByRole("alertdialog")).getByRole("button", { name: "Delete" });
    expect(button.hasAttribute("disabled")).toBe(true);
    fail(apiError(500, "internal", "Something went wrong."));
    await screen.findByText(/Something went wrong/);
    expect(button.hasAttribute("disabled")).toBe(false);
  });
});
