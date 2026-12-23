import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Leaderboard } from "@/api/gen/levels";
import { fakeApi, me, renderApp } from "@/test/app";
import { board, boardRow, levelsSection } from "./fixtures";
import { section } from "./routes";

const base = "/api/m/levels/leaderboard";

function open(answer: (path: string) => Leaderboard, path = "/m/levels") {
  const gets: string[] = [];
  const api = fakeApi({
    me: () => Promise.resolve(me({ sections: [levelsSection] })),
    get: <T,>(p: string) => {
      gets.push(p);
      return Promise.resolve(answer(p) as T);
    },
  });
  return { gets, ...renderApp(api, { path, sections: [section] }) };
}

const rows = () =>
  screen
    .getAllByRole("row")
    .slice(1)
    .map((r) =>
      within(r)
        .getAllByRole("cell")
        .map((c) => c.textContent),
    );

describe("leaderboard page", () => {
  it("is the section's first: place, member with a link, level, XP and messages", async () => {
    const { router } = open(() =>
      board([boardRow(1, { xp: 9000, level: 12, messages: null }), boardRow(2), boardRow(3)]),
    );
    const link = await screen.findByRole("link", { name: "Member 1" });
    expect(router.state.location.pathname).toBe("/m/levels/leaderboard");
    expect(link.getAttribute("href")).toBe(`/members/${boardRow(1).user}`);
    expect(rows()).toEqual([
      ["#1", expect.stringContaining("Member 1"), "12", "9,000", ""],
      ["#2", expect.stringContaining("Member 2"), "5", "1,500", "100"],
      ["#3", expect.stringContaining("Member 3"), "5", "1,500", "100"],
    ]);
  });

  it("goes on with Load more, someone in both pages once", async () => {
    const { gets, user } = open((p) =>
      p.includes("before=")
        ? board([boardRow(2), boardRow(3)])
        : board([boardRow(1), boardRow(2)], "c1"),
    );
    await user.click(await screen.findByRole("button", { name: "Load more" }));
    await screen.findByRole("link", { name: "Member 3" });
    expect(gets.at(-1)).toBe(`${base}?before=c1`);
    expect(rows().map((r) => r[0])).toEqual(["#1", "#2", "#3"]);
  });

  it("searches by name or ID, kept in the URL, each at their place", async () => {
    const { gets, user, router } = open((p) =>
      p.includes("q=") ? board([boardRow(7)]) : board([boardRow(1)]),
    );
    await user.type(await screen.findByRole("searchbox", { name: "Search members" }), "ana{Enter}");
    await screen.findByRole("link", { name: "Member 7" });
    expect(rows().map((r) => r[0])).toEqual(["#7"]);
    expect(gets.at(-1)).toBe(`${base}?q=ana`);
    await waitFor(() => expect(router.state.location.search).toBe("?q=ana"));
  });

  it("says when there is nobody", async () => {
    open(() => board([]), "/m/levels/leaderboard?q=zed");
    expect(await screen.findByText("No results.")).toBeDefined();
  });
});
