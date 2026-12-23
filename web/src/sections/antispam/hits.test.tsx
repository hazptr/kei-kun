import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { sections } from "@/app/sections";
import { renderApp } from "@/test/app";
import { ana, bo, file, hit, hits, hitsApi, hitsUrl } from "./fixtures";
import { filterSearch, filtersOf, hitList, noFilters } from "./model";
import { section } from "./routes";

const page = "/m/antispam/hits";

function render(api: ReturnType<typeof hitsApi>["api"], path = page) {
  return renderApp(api, { path, sections });
}

async function rows(): Promise<HTMLElement[]> {
  return within(await screen.findByRole("table"))
    .getAllByRole("row")
    .slice(1);
}

describe("the hits", () => {
  it("say who posted, what the bot did and the case", async () => {
    const { api } = hitsApi({
      [hitsUrl]: hits([
        hit({ id: 4, userId: bo, action: "softban", failed: true, error: "403", case: null }),
        hit({ id: 3, shadow: true, case: null }),
        hit({ id: 2, error: "lift ban: 500" }),
        hit(),
      ]),
    });
    render(api);
    const [failed, shadow, stayed, banned] = await rows();
    expect(failed?.textContent).toMatch(/bo.*Free nitro.*Softban.*Failed.*403/);
    expect(shadow?.textContent).toMatch(/ana.*Free nitro.*Ban.*Shadow/);
    expect(stayed?.textContent).toMatch(/Ban.*lift ban: 500/);
    expect(stayed?.textContent).not.toContain("Failed");
    const last = within(banned as HTMLElement);
    expect(last.getByRole("link", { name: "ana" }).getAttribute("href")).toBe(`/members/${ana}`);
    expect(last.getByRole("link", { name: "Case 42" }).getAttribute("href")).toBe(
      "/m/mod/cases/42",
    );
    expect(within(shadow as HTMLElement).queryByRole("link", { name: /^Case/ })).toBeNull();
  });

  it("show a member's text as text and the files as the message log does", async () => {
    const { api } = hitsApi({
      [hitsUrl]: hits([
        hit({
          id: 2,
          content: "<b>Free</b> https://evil.example [here](https://evil.example)",
          files: [
            file(),
            file({ id: "5", filename: "a.zip", contentType: "", url: "javascript:alert(1)" }),
            file({ id: "6", filename: "old.png", expiresAt: "2026-12-01T00:00:00Z" }),
          ],
        }),
        hit({ content: "" }),
      ]),
    });
    render(api);
    const [first, empty] = await rows();
    const cell = first as HTMLElement;
    within(cell).getByText("<b>Free</b> https://evil.example [here](https://evil.example)");
    expect(cell.querySelector("b")).toBeNull();
    const links = within(cell)
      .getAllByRole("link")
      .map((a) => a.getAttribute("href"));
    expect(links).toEqual([`/members/${ana}`, file().url, "/m/mod/cases/42"]);
    within(cell).getByRole("img", { name: "scam.png" });
    within(cell).getByText("a.zip");
    within(cell).getByText("Expired");
    within(empty as HTMLElement).getByText("No text");
  });

  it("name the app a message came through, and each error on its line", async () => {
    const stranger = "1188000000000001234";
    const { api } = hitsApi({
      [hitsUrl]: hits([
        hit({ id: 3, appId: bo, error: "403\ndelete 7: 403" }),
        hit({ id: 2, appId: stranger }),
        hit(),
      ]),
    });
    render(api);
    const [named, unnamed, none] = await rows();
    within(named as HTMLElement).getByText("Via app: bo");
    expect(within(named as HTMLElement).getByText(/^403/).textContent).toBe("403\ndelete 7: 403");
    within(unnamed as HTMLElement).getByText(`Via app: ${stranger}`);
    expect(none?.textContent).not.toContain("Via app");
  });

  it("collapse a long text", async () => {
    const { api } = hitsApi({ [hitsUrl]: hits([hit({ content: "spam ".repeat(300) })]) });
    const { user } = render(api);
    await user.click(await screen.findByRole("button", { name: "More" }));
    screen.getByRole("button", { name: "Less" });
  });

  it("filter by member, case and dates, in the URL", async () => {
    const all = `member=${ana}&case=42&from=2026-12-01&to=2026-12-11`;
    const asked = hitList(filtersOf(new URLSearchParams(all))).path;
    const { api, calls } = hitsApi({
      [asked]: hits([hit()]),
      [hitsUrl]: hits([hit()]),
      [`${hitsUrl}?member=${ana}&case=42`]: hits([hit()]),
    });
    const { user, router } = render(api, `${page}?${all}`);
    await rows();
    expect(calls).toContain(asked);
    await user.click(screen.getByRole("button", { name: /^Remove From/ }));
    await waitFor(() =>
      expect(router.state.location.search).toBe(`?member=${ana}&case=42&to=2026-12-11`),
    );
    await user.click(screen.getByRole("button", { name: /^Remove To/ }));
    await waitFor(() => expect(router.state.location.search).toBe(`?member=${ana}&case=42`));
    screen.getByRole("button", { name: "Remove Member: ana" });
    screen.getByRole("button", { name: "Remove Case: #42" });
    await user.click(screen.getByRole("button", { name: "Clear" }));
    await waitFor(() => expect(router.state.location.search).toBe(""));
    await rows();
  });

  it("ask nothing for a range that holds no day", async () => {
    const { api, calls } = hitsApi({});
    render(api, `${page}?from=2026-12-11&to=2026-12-01`);
    await screen.findByText("From is after To.");
    expect(calls).toEqual([]);
  });

  it("name a case without linking it when the viewer can't open cases", async () => {
    const { api } = hitsApi({ [hitsUrl]: hits([hit()]) }, ["dashboard.use", "antispam.hits"]);
    render(api);
    const [row] = await rows();
    within(row as HTMLElement).getByText("#42");
    expect(within(row as HTMLElement).queryByRole("link", { name: "Case 42" })).toBeNull();
  });

  it("stay out of sight without antispam.hits", async () => {
    const { api, calls } = hitsApi({}, ["dashboard.use"]);
    render(api);
    await screen.findByRole("heading", { name: "Section unavailable" });
    expect(screen.queryByRole("link", { name: "Anti-spam" })).toBeNull();
    expect(calls).toEqual([]);
  });
});

describe("the member page", () => {
  it("shows the member's latest hits and leads to the rest", async () => {
    const { api } = hitsApi({ [`${hitsUrl}?member=${ana}&limit=5`]: hits([hit()]) });
    renderApp(api, { path: `/members/${ana}`, sections: [section] });
    const panel = within(await screen.findByRole("region", { name: "Honeypot hits" }));
    await panel.findByText("Free nitro");
    // The Moderation section is listed for the viewer.
    panel.getByRole("link", { name: "Case 42" });
    expect(panel.getByRole("link", { name: "All hits" }).getAttribute("href")).toBe(
      `${page}?member=${ana}`,
    );
  });
});

describe("the filters", () => {
  it("leave out what isn't valid", () => {
    const bad = "member=x&case=0&from=2026-02-30&to=1&shadow=true";
    expect(filtersOf(new URLSearchParams(bad))).toEqual(noFilters);
    expect(filtersOf(new URLSearchParams("case=2147483648")).case).toBe("");
  });

  it("take the last day there is", () => {
    const q = new URLSearchParams(
      hitList({ ...noFilters, from: "9999-12-31", to: "9999-12-31" }).path.split("?")[1],
    );
    expect(q.get("to")).toBe("9999-12-31T23:59:59.999Z");
    expect((q.get("from") ?? "") < (q.get("to") ?? "")).toBe(true);
  });

  it("ask through the end of To", () => {
    const f = { ...noFilters, from: "2026-12-01", to: "2026-12-01" };
    const q = new URLSearchParams(hitList(f).path.split("?")[1]);
    expect(Date.parse(q.get("to") ?? "") - Date.parse(q.get("from") ?? "")).toBe(86_400_000);
    expect(filterSearch(f).toString()).toBe("from=2026-12-01&to=2026-12-01");
  });
});
