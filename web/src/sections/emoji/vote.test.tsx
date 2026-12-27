import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Suggestions } from "@/api/gen/emoji";
import { formatStarted } from "@/app/format";
import {
  answering,
  apiError,
  deferred,
  inTurn,
  me,
  pass,
  refetched,
  renderApp,
  sectionOf,
} from "@/test/app";
import { emojiSection, lastVote, suggesters, suggestion, suggestions, vote } from "./fixtures";
import {
  declinePath,
  stopPath,
  suggestionImage,
  suggestionPath,
  suggestionsPath,
  votesPath,
  winnerPath,
} from "./model";
import { section } from "./routes";

/** The Vote tab over `gets`, each answered in turn (the last one again); a write answers `answer`. */
function render(gets: Suggestions[], answer: unknown = {}, caps: string[] = []) {
  const { api, sent } = answering(
    me({
      sections: [emojiSection, sectionOf("settings", "Settings", "settings.view")],
      caps: ["dashboard.use", "emoji.add", ...caps],
    }),
    { [suggestionsPath]: inTurn(...gets) },
    () => answer,
  );
  return { ...renderApp(api, { path: "/m/emoji/vote", sections: [section] }), sent };
}

const list = () => screen.findByRole("list", { name: "Suggestions" });
const names = (el: HTMLElement) =>
  within(el)
    .getAllByRole("listitem")
    .map((li) => li.textContent);

describe("suggestions", () => {
  it("shows each with its image, its member and its kind", async () => {
    render([suggestions()]);
    const el = await list();
    expect(names(el)).toEqual([
      "foxnodanaStaticDecline",
      `pinkwow${suggesters.gone}AnimatedDecline`,
    ]);
    expect(within(el).getByRole("link", { name: "ana" }).getAttribute("href")).toBe(
      `/members/${suggesters.ana}`,
    );
    const images = [...el.querySelectorAll("img")].map((i) => i.getAttribute("src"));
    expect(images).toContain(suggestionImage(suggestion({ id: 9 })));
    expect(screen.queryByText("No vote channel")).toBeNull();
  });

  it("declines one and keeps the focus on the page", async () => {
    const { user, sent } = render([suggestions()], { id: 7 });
    await user.click(await screen.findByRole("button", { name: "Decline foxnod" }));
    await waitFor(() => expect(screen.queryByText("foxnod")).toBeNull());
    expect(sent).toMatchObject([{ method: "DELETE", path: suggestionPath(7) }]);
    expect(screen.getByText("pinkwow")).toBeDefined();
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Suggestions" }));
  });

  it("shows what replaced one that is gone, and says so", async () => {
    const after = suggestions({ items: [suggestion({ id: 12, name: "foxwave" })] });
    const { user } = render([suggestions(), after], apiError(404, "not_found", "Not found."));
    await user.click(await screen.findByRole("button", { name: "Decline foxnod" }));
    expect(await screen.findByText("foxnod: Not found.")).toBeDefined();
    expect(await screen.findByRole("button", { name: "Decline foxwave" })).toBeDefined();
    expect(screen.queryByRole("button", { name: "Decline foxnod" })).toBeNull();
  });

  it("asks for the vote channel, with a way there for who sees the settings", async () => {
    const none = suggestions({ items: [], open: false });
    const { unmount } = render([none]);
    expect(await screen.findByText("No vote channel")).toBeDefined();
    expect(screen.getByText("No suggestions")).toBeDefined();
    expect(within(screen.getByRole("main")).queryByRole("link", { name: "Settings" })).toBeNull();
    unmount();
    render([none], {}, ["settings.view"]);
    const alert = (await screen.findByText("No vote channel")).closest("[role=alert]");
    const link = within(alert as HTMLElement).getByRole("link", { name: "Settings" });
    expect(link.getAttribute("href")).toBe("/m/emoji/settings#vote_channel");
  });

  it("isn't there without emoji.add", async () => {
    const { api } = answering(me({ sections: [emojiSection], caps: ["dashboard.use"] }), {});
    renderApp(api, { path: "/m/emoji/vote", sections: [section] });
    await screen.findByRole("heading", { level: 1 });
    expect(screen.queryByRole("link", { name: "Vote" })).toBeNull();
    expect(screen.queryByText("Suggestions")).toBeNull();
  });
});

describe("declining several", () => {
  it("declines those selected once asked, also during a vote", async () => {
    const after = suggestions({ items: [suggestion({ id: 12, name: "foxwave" })], vote: vote() });
    const { user, sent } = render([suggestions({ vote: vote() }), after], { ids: [7, 9] });
    await user.click(await screen.findByRole("checkbox", { name: "Select all" }));
    await user.click(screen.getByRole("button", { name: "Decline" }));
    const dialog = await screen.findByRole("alertdialog", { name: "Decline 2 emoji?" });
    expect(sent).toEqual([]);
    await user.click(within(dialog).getByRole("button", { name: "Decline" }));
    expect(await screen.findByText("Declined: 2")).toBeDefined();
    expect(sent).toEqual([{ method: "POST", path: declinePath, body: { ids: [7, 9] } }]);
    expect(names(await list())).toEqual(["foxwaveanaStaticDecline"]);
    expect(screen.queryByRole("button", { name: "Decline" })).toBeNull();
  });

  it("no longer asks once those selected are gone", async () => {
    const after = suggestions({ items: [suggestion({ id: 12, name: "foxwave" })] });
    const { user, queryClient } = render([suggestions(), after]);
    await user.click(await screen.findByRole("checkbox", { name: "Select foxnod" }));
    await user.click(screen.getByRole("button", { name: "Decline" }));
    await screen.findByRole("alertdialog", { name: "Decline 1 emoji?" });
    await refetched(queryClient);
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    await user.click(screen.getByRole("checkbox", { name: "Select foxwave" }));
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  it("keeps the selection when it fails", async () => {
    const { user } = render([suggestions()], apiError(503, "unavailable", "Unavailable."));
    await user.click(await screen.findByRole("checkbox", { name: "Select foxnod" }));
    await user.click(screen.getByRole("button", { name: "Decline" }));
    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Decline" }));
    expect(await screen.findByText("Unavailable.")).toBeDefined();
    expect(screen.getByText("1 selected")).toBeDefined();
  });
});

describe("votes", () => {
  const start = () => screen.getByRole<HTMLButtonElement>("button", { name: "Start vote" });

  it("starts one on those picked, for the days chosen", async () => {
    const running = suggestions({ items: [], vote: vote() });
    const { user, sent } = render([suggestions(), running], vote());
    await user.click(await screen.findByRole("checkbox", { name: "Select pinkwow" }));
    expect(screen.getByText("1 selected")).toBeDefined();
    await user.click(screen.getByRole("checkbox", { name: "Select foxnod" }));
    await user.click(screen.getByRole("checkbox", { name: "Select pinkwow" }));
    const days = screen.getByRole<HTMLSelectElement>("combobox", { name: "Runs for" });
    expect(days.selectedOptions[0]?.textContent).toBe("3 days");
    await user.selectOptions(days, "7 days");
    await user.click(start());
    expect(await screen.findByRole("region", { name: "Vote" })).toBeDefined();
    expect(sent).toEqual([
      {
        method: "POST",
        path: votesPath,
        body: { ids: [7], days: 7, winners: 1, deletePoll: false },
      },
    ]);
    expect(screen.queryByRole("button", { name: "Start vote" })).toBeNull();
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Suggestions" }));
  });

  it("starts one with the winners it adds, no more than are picked, and its poll deleted", async () => {
    const { user, sent } = render([suggestions()], vote());
    const winners = await screen.findByRole<HTMLSelectElement>("combobox", { name: "Add winners" });
    const options = () => [...winners.options].map((o) => o.textContent);
    expect(winners.selectedOptions[0]?.textContent).toBe("1");
    expect(options()).toEqual(["None", "1"]);
    await user.click(screen.getByRole("checkbox", { name: "Select all" }));
    expect(options()).toEqual(["None", "1", "2"]);
    await user.selectOptions(winners, "2");
    await user.click(screen.getByRole("switch", { name: "Delete poll" }));
    await user.click(screen.getByRole("checkbox", { name: "Select foxnod" }));
    expect(winners.selectedOptions[0]?.textContent).toBe("1");
    await user.click(start());
    await waitFor(() =>
      expect(sent.map((s) => s.body)).toEqual([
        { ids: [9], days: 3, winners: 1, deletePoll: true },
      ]),
    );
  });

  it("starts one that adds nothing", async () => {
    const { user, sent } = render([suggestions()], vote());
    await user.click(await screen.findByRole("checkbox", { name: "Select foxnod" }));
    await user.selectOptions(screen.getByRole("combobox", { name: "Add winners" }), "None");
    await user.click(start());
    await waitFor(() => expect(sent).toMatchObject([{ body: { winners: 0 } }]));
  });

  it("says what the vote that runs does at its end", async () => {
    const { unmount } = render([suggestions({ vote: vote({ winners: 2, deletePoll: true }) })]);
    expect(await screen.findByText("Adds winners: 2 · Deletes poll")).toBeDefined();
    unmount();
    render([suggestions({ vote: vote() })]);
    await screen.findByRole("region", { name: "Vote" });
    expect(screen.queryByText(/Adds winners|Deletes poll/)).toBeNull();
  });

  it("shows what the vote added and why not, and no link to a poll that is gone", async () => {
    const [first, second] = lastVote().candidates.map((c) => ({ ...c, added: false }));
    if (first === undefined || second === undefined) {
      throw new Error("no candidates");
    }
    const adding = lastVote({
      winners: 2,
      adding: true,
      deletePoll: true,
      candidates: [first, second],
    });
    const done = {
      ...adding,
      adding: false,
      pollDeleted: true,
      url: "",
      candidates: [
        { ...first, added: true },
        { ...second, reason: "No free animated slots." },
      ],
    };
    const { queryClient } = render([suggestions({ last: adding }), suggestions({ last: done })]);
    const region = await screen.findByRole("region", { name: "Last vote" });
    within(region).getByText("Adding winners · Deletes poll");
    within(region).getByRole("link", { name: /Open poll/ });
    await refetched(queryClient);
    await screen.findByText("Poll deleted");
    expect(names(within(region).getByRole("list"))).toEqual([
      "foxhuganaVotes: 5Added",
      "pinkjamanaVotes: 2AddNo free animated slots.",
    ]);
    expect(within(region).queryByRole("link", { name: /Open poll/ })).toBeNull();
    within(region).getByRole("button", { name: "Add pinkjam" });
  });

  it("starts none without a pick, and none on more than ten", async () => {
    const items = Array.from({ length: 11 }, (_, i) => suggestion({ id: i + 1, name: `fox${i}` }));
    const { user } = render([suggestions({ items })]);
    await screen.findByRole("checkbox", { name: "Select fox0" });
    expect(start().disabled).toBe(true);
    await user.click(screen.getByRole("checkbox", { name: "Select all" }));
    screen.getByText("11 selected");
    screen.getByText("At most 10");
    expect(start().disabled).toBe(true);
    await user.click(screen.getByRole("checkbox", { name: "Select fox3" }));
    expect(start().disabled).toBe(false);
    expect(screen.queryByText("At most 10")).toBeNull();
  });

  it("says why it couldn't start, and drops a pick that is gone", async () => {
    const after = suggestions({ items: [suggestion({ id: 12, name: "foxwave" })] });
    const refused = apiError(409, "refused", "A picked suggestion is gone.");
    const { user } = render([suggestions(), after], refused);
    await user.click(await screen.findByRole("checkbox", { name: "Select foxnod" }));
    await user.click(start());
    expect(await screen.findByText("A picked suggestion is gone.")).toBeDefined();
    await screen.findByText("foxwave");
    expect(screen.queryByText("1 selected")).toBeNull();
    expect(start().disabled).toBe(true);
  });

  it("says why it couldn't start when the list showed it as starting meanwhile", async () => {
    const starting = suggestions({ items: [], vote: vote({ state: "starting", url: "" }) });
    const answer = deferred<unknown>();
    const { user, queryClient } = render(
      [suggestions(), starting, suggestions()],
      answer.promise.then(() => {
        throw apiError(409, "refused", "foxnod: Image refused.");
      }),
    );
    await user.click(await screen.findByRole("checkbox", { name: "Select foxnod" }));
    await user.selectOptions(screen.getByRole("combobox", { name: "Runs for" }), "7 days");
    await user.click(start());
    await refetched(queryClient);
    await screen.findByRole("region", { name: "Vote" });
    expect(screen.queryByRole("button", { name: "Start vote" })).toBeNull();
    answer.resolve(undefined);
    expect(await screen.findByText("foxnod: Image refused.")).toBeDefined();
    await waitFor(() => expect(start().disabled).toBe(false));
    expect(screen.queryByRole("region", { name: "Vote" })).toBeNull();
    screen.getByText("1 selected");
    const days = screen.getByRole<HTMLSelectElement>("combobox", { name: "Runs for" });
    expect(days.selectedOptions[0]?.textContent).toBe("7 days");
  });

  it("says that a stopped vote's poll was deleted, once the vote is gone", async () => {
    const deleted = apiError(404, "not_found", "The poll was deleted.");
    const { user } = render([suggestions({ items: [], vote: vote() }), suggestions()], deleted);
    await user.click(await screen.findByRole("button", { name: "Stop" }));
    const dialog = await screen.findByRole("alertdialog", { name: "Stop the vote?" });
    await user.click(within(dialog).getByRole("button", { name: "Stop" }));
    expect(await screen.findByText("The poll was deleted.")).toBeDefined();
    await screen.findByText("foxnod");
    expect(screen.queryByRole("region", { name: "Vote" })).toBeNull();
    expect(screen.getByText("The poll was deleted.")).toBeDefined();
  });

  it("asks again within seconds while the votes are counted", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const over = suggestions({ last: lastVote() });
    render([suggestions({ vote: vote({ state: "counting" }) }), over]);
    await screen.findByText("Counting votes");
    await pass(2_000);
    expect(screen.getByRole("list", { name: "Last vote" })).toBeDefined();
  });

  it("shows the one that runs, its poll and end, and stops it once asked", async () => {
    const counting = suggestions({ vote: vote({ state: "counting" }) });
    const { user, sent } = render([suggestions({ vote: vote() }), counting], { id: 4 });
    const region = await screen.findByRole("region", { name: "Vote" });
    expect(
      within(region)
        .getByRole("link", { name: /Open poll/ })
        .getAttribute("href"),
    ).toBe(vote().url);
    within(region).getByText(`Ends ${formatStarted(vote().endsAt)}`);
    expect(names(within(region).getByRole("list"))).toEqual(["foxhuganaStatic", "pinkjamAnimated"]);
    expect(screen.queryByRole("button", { name: "Start vote" })).toBeNull();
    await user.click(within(region).getByRole("button", { name: "Stop" }));
    const dialog = await screen.findByRole("alertdialog", { name: "Stop the vote?" });
    expect(sent).toEqual([]);
    await user.click(within(dialog).getByRole("button", { name: "Stop" }));
    expect(await screen.findByText("Counting votes")).toBeDefined();
    expect(sent).toMatchObject([{ method: "POST", path: stopPath(4) }]);
    expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
  });

  it("says why its poll can't be read, and has no poll or Stop while it starts", async () => {
    const problem = "Missing permissions in the vote channel.";
    const { unmount } = render([suggestions({ vote: vote({ problem }) })]);
    expect(await screen.findByText(problem)).toBeDefined();
    unmount();
    render([suggestions({ vote: vote({ state: "starting", url: "" }) })]);
    const region = await screen.findByRole("region", { name: "Vote" });
    within(region).getByText("Starting");
    expect(within(region).queryByRole("link", { name: /Open poll/ })).toBeNull();
    expect(within(region).queryByRole("button")).toBeNull();
  });

  it("shows the last result and adds one of it", async () => {
    const added = lastVote();
    const after = lastVote({ candidates: added.candidates.map((c) => ({ ...c, added: true })) });
    const { user, sent } = render([suggestions({ last: added }), suggestions({ last: after })], {
      emoji: {},
    });
    const result = await screen.findByRole("list", { name: "Last vote" });
    expect(names(result)).toEqual(["foxhuganaVotes: 5Add", "pinkjamanaVotes: 2Added"]);
    await user.click(within(result).getByRole("button", { name: "Add foxhug" }));
    await waitFor(() => expect(within(result).getAllByText("Added")).toHaveLength(2));
    expect(sent).toEqual([{ method: "POST", path: winnerPath(3), body: { name: "foxhug" } }]);
    await waitFor(() => expect(document.activeElement?.textContent).toBe("Added"));
    // A new vote can start beside it.
    expect(screen.getByRole("checkbox", { name: "Select foxnod" })).toBeDefined();
  });

  it("takes another name once an add was refused", async () => {
    const refused = apiError(409, "refused", ":foxhug: is already in use.");
    const { user, sent } = render([suggestions({ last: lastVote() })], refused);
    await user.click(await screen.findByRole("button", { name: "Add foxhug" }));
    expect(await screen.findByText(":foxhug: is already in use.")).toBeDefined();
    const name = screen.getByRole<HTMLInputElement>("textbox", { name: "Name: foxhug" });
    expect(name.value).toBe("foxhug");
    await user.clear(name);
    const add = screen.getByRole<HTMLButtonElement>("button", { name: "Add foxhug" });
    expect(add.disabled).toBe(true);
    await user.type(name, "foxhug2");
    await user.click(add);
    expect(sent.map((s) => s.body)).toEqual([{ name: "foxhug" }, { name: "foxhug2" }]);
  });
});
