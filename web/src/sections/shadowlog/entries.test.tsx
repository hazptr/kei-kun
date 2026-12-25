import { screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderApp } from "@/test/app";
import { ana, bo, entries, entriesApi, entriesUrl, everything, help, row } from "./fixtures";
import { entryFilters, entryList } from "./model";
import { section } from "./routes";

const page = "/m/shadowlog";

function render(api: ReturnType<typeof entriesApi>["api"], path = page) {
  const pages = ["autoresp", "levels", "tags"].map((name) => ({
    name,
    tabs: [{ path: "list", label: "tags.title", page: () => null } as const],
  }));
  return renderApp(api, { path, sections: [section, ...pages] });
}

async function rows(): Promise<HTMLElement[]> {
  return within(await screen.findByRole("table"))
    .getAllByRole("row")
    .slice(1);
}

function hrefs(el: HTMLElement | undefined): (string | null)[] {
  return within(el as HTMLElement)
    .queryAllByRole("link")
    .map((a) => a.getAttribute("href"));
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("the shadow log", () => {
  it("says what each feature would have done, where and to whom", async () => {
    const { api } = entriesApi({ [entriesUrl]: entries(everything) });
    render(api);
    const [ups, roles, refs, timeout, auto, tag] = await rows();
    expect(ups?.textContent).toMatch(/Levels#help.*anaLevel 5.*boLevel 12.*Level-up/);
    expect(roles?.textContent).toMatch(/boLevel 10.*Role change\+ Regular− 77/);
    expect(hrefs(roles)).toEqual(["/m/levels", `/members/${bo}`]);
    expect(refs?.textContent).toMatch(/see #3Issue linkexample-org\/app#3/);
    expect(hrefs(refs)).toContain("https://github.com/example-org/app/issues/3");
    expect(timeout?.textContent).toMatch(/Timeout10mDelete: 3/);
    expect(auto?.textContent).toMatch(/#404/);
    expect(auto?.textContent).toMatch(/Auto response403 errorDelete messageImagePrivate channel/);
    expect(tag?.textContent).toMatch(/!faq pleaseTagfaqRead the pinned message\./);
    expect(hrefs(tag)).toEqual([
      "/m/tags",
      `https://discord.com/channels/1/${help}/8`,
      `/members/${ana}`,
    ]);
  });

  it("says when the message was deleted, and counts a delete once", async () => {
    const { api } = entriesApi({
      [entriesUrl]: entries([
        row({ id: 2, content: "", detail: { name: "faq", deleted: true } }),
        row({ kind: "delete", label: "Delete", detail: { messages: 1 } }),
      ]),
    });
    render(api);
    const [gone, late] = await rows();
    expect(gone?.textContent).toMatch(/anaMessage deletedTagfaq$/);
    expect(late?.textContent).toMatch(/!faq pleaseDelete$/);
  });

  it("shows a member's text as text", async () => {
    const { api } = entriesApi({ [entriesUrl]: entries(everything) });
    render(api);
    const spam = (await rows())[3] as HTMLElement;
    within(spam).getByText("<b>Free</b> nitro https://evil.example");
    expect(spam.querySelector("b")).toBeNull();
    expect(hrefs(spam)).not.toContain("https://evil.example");
  });

  it("links each feature the viewer has a page for", async () => {
    const answer = {
      [entriesUrl]: entries([row({ module: "autoresp" }), row({ id: 0, module: "gone" })]),
    };
    const { unmount } = render(entriesApi(answer).api);
    const [auto, gone] = await rows();
    expect(hrefs(auto)[0]).toBe("/m/autoresp");
    within(gone as HTMLElement).getByText("gone");
    unmount();
    render(entriesApi(answer, false).api);
    const [plain] = await rows();
    within(plain as HTMLElement).getByText("Auto responses");
    expect(hrefs(plain)).toEqual([row().url, `/members/${ana}`]);
  });

  it("filters by feature, member and dates, in the URL", async () => {
    const all = `module=tags&member=${ana}&from=2026-12-01&to=2026-12-11`;
    const asked = entryList(entryFilters.read(new URLSearchParams(all))).path;
    const { api, calls } = entriesApi({
      [asked]: entries([row()]),
      [`${entriesUrl}?module=tags&member=${ana}`]: entries([row()]),
      [`${entriesUrl}?module=levels&member=${ana}`]: entries([]),
      [entriesUrl]: entries([row()]),
    });
    const { user, router } = render(api, `${page}?${all}`);
    await rows();
    expect(calls).toContain(asked);
    screen.getByRole("button", { name: "Remove Feature: Tags" });
    screen.getByRole("button", { name: "Remove Member: ana" });
    await user.click(screen.getByRole("button", { name: /^Remove From/ }));
    await user.click(screen.getByRole("button", { name: /^Remove To/ }));
    await waitFor(() => expect(router.state.location.search).toBe(`?module=tags&member=${ana}`));
    await rows();
    await user.click(screen.getByRole("button", { name: /^Filters/ }));
    await user.selectOptions(screen.getByRole("combobox", { name: "Feature" }), "Levels");
    await waitFor(() => expect(router.state.location.search).toBe(`?module=levels&member=${ana}`));
    await screen.findByText("No results.");
    await user.click(screen.getByRole("button", { name: "Clear" }));
    await waitFor(() => expect(router.state.location.search).toBe(""));
  });

  it("asks nothing for dates out of order", async () => {
    const { api, calls } = entriesApi({});
    render(api, `${page}?from=2026-12-11&to=2026-12-01`);
    await screen.findByText("From is after To.");
    expect(calls.filter((c) => c.startsWith(entriesUrl))).toEqual([]);
  });

  it("loads older entries", async () => {
    const { api } = entriesApi({
      [entriesUrl]: entries([row({ id: 2 })], "c1"),
      [`${entriesUrl}?before=c1`]: entries([row({ content: "older" })]),
    });
    const { user } = render(api);
    await user.click(await screen.findByRole("button", { name: "Load more" }));
    await screen.findByText("older");
    expect(await rows()).toHaveLength(2);
  });
});

describe("the filters in the URL", () => {
  it("leaves out what isn't valid", () => {
    expect(
      entryFilters.read(new URLSearchParams("module=../x&member=x&from=2026-13-01&to=x")),
    ).toEqual(entryFilters.none);
    const f = { module: "tags", member: ana, from: "", to: "2026-12-11" };
    expect(entryFilters.read(entryFilters.search(f))).toEqual(f);
  });
});
