import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Suggestions } from "@/api/gen/emoji";
import { apiError, fakeApi, me, renderApp } from "@/test/app";
import { emojiSection, suggesters, suggestion, suggestions } from "./fixtures";
import { suggestionImage, suggestionPath, suggestionsPath } from "./model";
import { section } from "./routes";

/** The Vote tab over `gets`, each answered in turn (the last one again); a decline answers `answer`. */
function render(gets: Suggestions[], answer: unknown = {}, caps: string[] = []) {
  const sent: string[] = [];
  let asked = 0;
  const settings = { name: "settings", title: "Settings", cap: "settings.view" };
  const api = fakeApi({
    me: () =>
      Promise.resolve(
        me({
          sections: [emojiSection, settings],
          caps: ["dashboard.use", "emoji.add", ...caps],
        }),
      ),
    get: <T,>(path: string) => {
      if (path !== suggestionsPath) {
        return Promise.reject(new Error(`unexpected ${path}`));
      }
      asked++;
      return Promise.resolve(gets[Math.min(asked, gets.length) - 1] as T);
    },
    send: <T,>(method: string, path: string) => {
      sent.push(`${method} ${path}`);
      return answer instanceof Error ? Promise.reject(answer) : Promise.resolve(answer as T);
    },
  });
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
    expect(sent).toEqual([`DELETE ${suggestionPath(7)}`]);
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
    const api = fakeApi({
      me: () => Promise.resolve(me({ sections: [emojiSection], caps: ["dashboard.use"] })),
      get: () => Promise.reject(new Error("unexpected")),
    });
    renderApp(api, { path: "/m/emoji/vote", sections: [section] });
    await screen.findByRole("heading", { level: 1 });
    expect(screen.queryByRole("link", { name: "Vote" })).toBeNull();
    expect(screen.queryByText("Suggestions")).toBeNull();
  });
});
