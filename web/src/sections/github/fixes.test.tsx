import { screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Fix } from "@/api/gen/github";
import { sections } from "@/app/sections";
import { apiError, renderApp } from "@/test/app";
import { base, fix, githubApi } from "./fixtures";

const page = (...items: Fix[]) => ({ items, next: "" });

function setup(gets: Record<string, unknown>, path = "/m/github/fixes") {
  const { api, calls } = githubApi(gets);
  return { ...renderApp(api, { path, sections }), calls };
}

afterEach(() => vi.unstubAllGlobals());

const rows = async () => (await screen.findAllByRole("row")).slice(1);

describe("the fixes", () => {
  it("show the issue, what it is out in, and where it was told", async () => {
    setup({
      [`${base}/fixes`]: page(
        fix({
          channels: [
            {
              id: "21",
              name: "support",
              jump: "https://discord.com/channels/1/21/5",
              result: "sent",
            },
            { id: "22", name: "", jump: "https://discord.com/channels/1/22/6", result: "locked" },
          ],
          total: 5,
        }),
        fix({
          id: 2,
          number: 13,
          title: "Images are blurry",
          status: "waiting",
          extensions: [],
          publishedAt: null,
          channels: [
            { id: "21", name: "support", jump: "https://discord.com/channels/1/21/7", result: "" },
          ],
        }),
      ),
    });
    const [out, waiting] = (await rows()).map((r) => within(r)) as [
      ReturnType<typeof within>,
      ReturnType<typeof within>,
    ];
    const href = (e: HTMLElement) => e.getAttribute("href");
    expect(href(out.getByRole("link", { name: "Reader shows no pages" }))).toBe(
      "https://github.com/example/app/issues/12",
    );
    expect(out.getByText("example/app#12")).toBeDefined();
    expect(out.getByText("Published")).toBeDefined();
    expect(out.getByText("Example Scans 1.6.9")).toBeDefined();
    expect(href(out.getByRole("link", { name: "support" }))).toBe(
      "https://discord.com/channels/1/21/5",
    );
    // A channel the bot no longer knows shows its ID.
    expect(href(out.getByRole("link", { name: "22" }))).toBe("https://discord.com/channels/1/22/6");
    expect(out.getByText("Sent")).toBeDefined();
    expect(out.getByText("Locked")).toBeDefined();
    expect(out.getByText("3 more")).toBeDefined();
    expect(waiting.getByText("Waiting")).toBeDefined();
    expect(waiting.getByRole("listitem").textContent).toBe("support");
  });

  it("are filtered by state, in the address", async () => {
    const { user, router, calls } = setup({
      [`${base}/fixes`]: page(fix()),
      [`${base}/fixes?status=by_hand`]: page(),
    });
    await rows();
    await user.click(screen.getByRole("button", { name: "Filters" }));
    await user.click(screen.getByRole("radio", { name: "By hand" }));
    expect(await screen.findByText("No results.")).toBeDefined();
    expect(router.state.location.search).toBe("?status=by_hand");
    await user.click(screen.getByRole("button", { name: "Remove State: By hand" }));
    await rows();
    expect(router.state.location.search).toBe("");
    expect(calls).toContain(`${base}/fixes?status=by_hand`);
  });

  it("ignore a state there isn't", async () => {
    setup({ [`${base}/fixes`]: page(fix()) }, "/m/github/fixes?status=toString");
    expect(await rows()).toHaveLength(1);
  });

  it("are cards on a phone", async () => {
    vi.stubGlobal("innerWidth", 390);
    setup({ [`${base}/fixes`]: page(fix()) });
    expect(await screen.findByRole("link", { name: "Reader shows no pages" })).toBeDefined();
    expect(screen.queryByRole("table")).toBeNull();
    expect(screen.getByText("Sent")).toBeDefined();
  });

  it("say why they didn't load", async () => {
    setup({ [`${base}/fixes`]: apiError(500, "internal") });
    expect(await screen.findByRole("button", { name: "Retry" })).toBeDefined();
  });
});
