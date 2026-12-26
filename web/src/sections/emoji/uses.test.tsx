import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { DeleteResults, List } from "@/api/gen/emoji";
import { dayLabel } from "@/app/list";
import { answering, me, refetched, renderApp, type Sent } from "@/test/app";
import { emoji, emojiIds, emojiSection, list, managedList } from "./fixtures";
import { deletePath, emojiPath, usedEmoji } from "./model";
import { section } from "./routes";

const day = 24 * 60 * 60 * 1000;

function render(got: List | (() => unknown), answer?: (s: Sent) => unknown) {
  const { api, sent } = answering(me({ sections: [emojiSection] }), { [emojiPath]: got }, answer);
  return { ...renderApp(api, { path: "/m/emoji", sections: [section] }), sent };
}

/** The names of the emoji, in their order. */
function names(): (string | null)[] {
  const grid = screen.getByRole("region", { name: "Server emoji" });
  return within(grid)
    .getAllByRole("img")
    .map((img) => img.getAttribute("alt"));
}

describe("the uses of emoji", () => {
  it("sorts by them, those used as often by name", async () => {
    let got = list();
    const { user, queryClient } = render(() => got);
    const sort = await screen.findByRole("combobox", { name: "Sort" });
    expect(sort).toHaveProperty("value", "name");
    expect(names()).toEqual(["dance", "lost", "sub_hype", "wave"]);
    await user.selectOptions(sort, "Most used");
    expect(names()).toEqual(["dance", "sub_hype", "wave", "lost"]);
    await user.selectOptions(sort, "Least used");
    expect(names()).toEqual(["lost", "sub_hype", "wave", "dance"]);
    got = list({ uses: { [emojiIds.lost]: 5 } });
    await refetched(queryClient);
    expect(names()).toEqual(["dance", "sub_hype", "wave", "lost"]);
    await user.selectOptions(sort, "Name");
    expect(names()).toEqual(["dance", "lost", "sub_hype", "wave"]);
  });

  it("deletes the least used, still sorted while selecting", async () => {
    const { user, sent } = render(
      managedList(),
      (): DeleteResults => ({ results: [{ id: emojiIds.lost, done: true, msg: "" }] }),
    );
    await user.selectOptions(await screen.findByRole("combobox", { name: "Sort" }), "Least used");
    await user.click(screen.getByRole("button", { name: "Select" }));
    expect(names()).toEqual(["lost", "sub_hype", "wave", "dance"]);
    const box = screen.getByRole("checkbox", { name: "Select lost" });
    expect(document.getElementById(box.getAttribute("aria-describedby") ?? "")?.textContent).toBe(
      "Uses: 0",
    );
    await user.click(box);
    await user.click(screen.getByRole("button", { name: "Delete" }));
    await user.click(
      within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Delete" }),
    );
    await screen.findByText("Deleted: 1");
    expect(sent).toEqual([{ method: "POST", path: deletePath, body: { ids: [emojiIds.lost] } }]);
  });

  it("keeps the tiles in place while selecting, until another sort", async () => {
    let got = managedList();
    const { user, queryClient } = render(() => got);
    const sort = await screen.findByRole("combobox", { name: "Sort" });
    await user.selectOptions(sort, "Least used");
    await user.click(screen.getByRole("button", { name: "Select" }));
    const added = emoji({ id: "1215000000000000499", name: "added" });
    got = managedList({
      emoji: [added, ...got.emoji.filter((e) => e.id !== emojiIds.sub)],
      uses: { [emojiIds.lost]: 5000, [emojiIds.dance]: 1240, [emojiIds.wave]: 12 },
    });
    await refetched(queryClient);
    expect(names()).toEqual(["lost", "wave", "dance", "added"]);
    screen.getByText("5,000");
    await user.selectOptions(sort, "Most used");
    expect(names()).toEqual(["lost", "dance", "wave", "added"]);
    await user.selectOptions(sort, "Least used");
    got = managedList({ uses: {} });
    await refetched(queryClient);
    expect(names()).toEqual(["wave", "dance", "lost", "sub_hype"]);
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(names()).toEqual(["dance", "lost", "sub_hype", "wave"]);
  });

  it("keeps the tiles in place while renaming, a deleted one's too", async () => {
    let got = managedList();
    const { user, queryClient } = render(() => got);
    await user.selectOptions(await screen.findByRole("combobox", { name: "Sort" }), "Least used");
    await user.click(screen.getByRole("button", { name: "Actions: lost" }));
    await user.click(await screen.findByRole("menuitem", { name: "Rename" }));
    /** The place of the tile with the name field. */
    const place = () =>
      within(screen.getByRole("region", { name: "Server emoji" }))
        .getAllByRole("listitem")
        .findIndex((li) => within(li).queryByRole("textbox") !== null);
    expect(place()).toBe(0);
    got = managedList({ uses: { [emojiIds.lost]: 5000 } });
    await refetched(queryClient);
    expect(place()).toBe(0);
    got = managedList({ emoji: got.emoji.filter((e) => e.id !== emojiIds.lost) });
    await refetched(queryClient);
    expect(place()).toBe(0);
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(names()).toEqual(["sub_hype", "wave", "dance"]);
  });

  it("says since when they are counted until all days are", async () => {
    let got = list({ countedSince: "2026-12-03" });
    const { queryClient } = render(() => got);
    await screen.findByText(
      `Uses in 30 days, once per member a day. Counted since ${dayLabel("2026-12-03")}.`,
    );
    got = list();
    await refetched(queryClient);
    screen.getByText("Uses in 30 days, once per member a day.");
  });

  it("says nothing of uses without emoji", async () => {
    render(list({ emoji: [], uses: {} }));
    await screen.findByText("No emoji");
    expect(screen.queryByText(/^Uses in/)).toBeNull();
    expect(screen.queryByRole("combobox", { name: "Sort" })).toBeNull();
  });

  it("marks an emoji as new for 30 days", async () => {
    const at = Date.parse("2026-12-26T12:00:00Z");
    const made = (ago: number) => emoji({ createdAt: new Date(at - ago).toISOString() });
    const fresh = (ago: number) => usedEmoji(list({ emoji: [made(ago)] }), "name", at)[0]?.fresh;
    expect([0, 30 * day - 1000, 30 * day].map(fresh)).toEqual([true, true, false]);

    render(list({ emoji: [emoji({ createdAt: new Date().toISOString() })], uses: {} }));
    const grid = await screen.findByRole("region", { name: "Server emoji" });
    expect(within(grid).getByRole("listitem").textContent).toBe("waveUses: 0New");
  });
});
