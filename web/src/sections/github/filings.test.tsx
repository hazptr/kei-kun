import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { sections } from "@/app/sections";
import { apiError, renderApp } from "@/test/app";
import { capFiling } from "./filings-model";
import {
  account,
  allCaps,
  ana,
  base,
  block,
  blockOfUrl,
  blocks,
  blocksUrl,
  filing,
  filingRow,
  filings,
  filingsUrl,
  githubApi,
} from "./fixtures";

const one = `${base}/filings/1042`;
const issues = "/m/github/issues";

function render(api: ReturnType<typeof githubApi>["api"], path = issues) {
  return renderApp(api, { path, sections });
}

const button = (name: string | RegExp) => screen.findByRole("button", { name });

describe("the filings", () => {
  const failed = filingRow({
    number: 1043,
    state: "failed",
    problem: "Not filed: GitHub refused it.",
    issue: null,
    url: "",
  });

  it("lists them with their member, issue and what went wrong", async () => {
    const { api } = githubApi({ [filingsUrl]: filings(failed, filingRow({ closed: true })) });
    render(api);
    const row = async (n: string) =>
      (await screen.findByRole("link", { name: n })).closest("tr") as HTMLElement;
    expect((await row("F-1043")).textContent).toContain("Not filed: GitHub refused it.");
    expect(within(await row("F-1043")).queryByRole("link", { name: /#57/ })).toBeNull();
    const filed = within(await row("F-1042"));
    expect(filed.getByRole("link", { name: /^example\/app#57/ }).getAttribute("href")).toBe(
      "https://github.com/example/app/issues/57",
    );
    expect(filed.getByRole("link", { name: "ana" }).getAttribute("href")).toBe(`/members/${ana}`);
    filed.getByText("Closed");
  });

  it("keeps an issue without the member whose data was deleted", async () => {
    const gone = { userId: "0", title: "" };
    const { api } = githubApi({
      [filingsUrl]: filings(filingRow(gone)),
      [one]: filing({ ...gone, text: "", people: {} }),
    });
    const { user } = render(api);
    const link = await screen.findByRole("link", { name: "F-1042" });
    const row = within(link.closest("tr") as HTMLElement);
    row.getByText("Deleted member");
    row.getByRole("link", { name: /^example\/app#57/ });
    await user.click(link);
    await screen.findByRole("heading", { name: "F-1042" });
    screen.getByText("Deleted member");
    expect(document.querySelector('a[href="/members/0"]')).toBeNull();
    expect(screen.queryByRole("button", { name: "Block" })).toBeNull();
  });

  it("filters by state, form and member, in the URL", async () => {
    const { api, calls } = githubApi({
      [`${filingsUrl}?state=failed`]: filings(failed),
      [`${filingsUrl}?state=failed&form=Bug+report`]: filings(failed),
      [`${filingsUrl}?state=failed&member=${ana}&form=Bug+report`]: filings(failed),
    });
    const { user, router } = render(api);
    await user.click(await screen.findByRole("radio", { name: "Failed" }));
    await screen.findByRole("link", { name: "F-1043" });
    await user.click(await button("Filters"));
    await user.selectOptions(screen.getByRole("combobox", { name: "Form" }), "Bug report");
    await waitFor(() => expect(router.state.location.search).toBe("?state=failed&form=Bug+report"));
    await router.navigate(`${issues}?state=failed&member=${ana}&form=Bug+report`);
    await user.click(await button("Remove Member: ana"));
    await waitFor(() => expect(router.state.location.search).toBe("?state=failed&form=Bug+report"));
    expect(calls).toContain(`${filingsUrl}?state=failed&member=${ana}&form=Bug+report`);
  });

  it("stay out of sight without github.filing", async () => {
    const caps = allCaps.filter((c) => c !== "github.filing");
    const { api, calls } = githubApi({ [`${base}/account`]: account() }, undefined, caps);
    render(api, "/m/github/filing");
    await screen.findByRole("heading", { name: "Filing button" });
    expect(screen.queryByRole("link", { name: "Issues" })).toBeNull();
    expect(screen.queryByRole("heading", { name: "Blocked members" })).toBeNull();
    expect(calls.filter((c) => c.startsWith(blocksUrl))).toEqual([]);
  });
});

describe("a filing", () => {
  it("shows a member's text as text", async () => {
    const { api } = githubApi({ [one]: filing({ unlabelled: ["bug"] }) });
    render(api, `${issues}/1042`);
    const text = await screen.findByRole("region", { name: "Text" });
    expect(text.querySelector("b")).toBeNull();
    expect(text.textContent).toContain("Open <b>any</b> chapter.");
    screen.getByText("Not set: bug");
  });

  it("closes the issue with a public comment", async () => {
    const { api, sent } = githubApi({ [one]: filing() }, () =>
      filing({
        closed: true,
        closedAt: "2026-12-22T10:00:00Z",
        closedBy: ana,
        comment: "unclear",
        actions: ["remove"],
      }),
    );
    const { user } = render(api, `${issues}/1042`);
    await user.click(await button("Close issue"));
    const dialog = await screen.findByRole("alertdialog", { name: "Close example/app#57?" });
    const comment = within(dialog).getByRole("textbox", { name: "Public comment (optional)" });
    await user.type(comment, " Known already ");
    await user.click(within(dialog).getByRole("button", { name: "Close issue" }));
    await screen.findByText("Unclear. Check the issue on GitHub.");
    expect(sent).toEqual([
      { method: "POST", path: `${one}/close`, body: { comment: "Known already" } },
    ]);
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(screen.queryByRole("button", { name: "Close issue" })).toBeNull();
  });

  it("sends no comment over the limit", async () => {
    const { user } = render(githubApi({ [one]: filing() }).api, `${issues}/1042`);
    await user.click(await button("Close issue"));
    const dialog = within(await screen.findByRole("alertdialog"));
    await user.click(dialog.getByRole("textbox"));
    await user.paste("x".repeat(2001));
    expect(dialog.getByRole("button", { name: "Close issue" }).hasAttribute("disabled")).toBe(true);
  });

  it("removes the text once confirmed, and says why it can't", async () => {
    let refuse = true;
    const { api, sent, calls } = githubApi({ [one]: filing() }, () =>
      refuse
        ? apiError(409, "refused", "Another account filed it.")
        : filing({ removed: true, title: "Removed (F-1042)", text: "", actions: [] }),
    );
    const { user } = render(api, `${issues}/1042`);
    await user.click(await button("Remove text"));
    const dialog = within(await screen.findByRole("alertdialog"));
    await user.click(dialog.getByRole("button", { name: "Remove text" }));
    await dialog.findByText("Another account filed it.");
    await waitFor(() => expect(calls.filter((c) => c === one).length).toBeGreaterThan(1));
    refuse = false;
    await user.click(dialog.getByRole("button", { name: "Remove text" }));
    await screen.findByText("Not kept");
    expect(sent.map((s) => s.path)).toEqual([`${one}/remove`, `${one}/remove`]);
  });

  it("retries a failed one", async () => {
    const failed = filing({ state: "failed", issue: null, problem: "Failed", actions: ["retry"] });
    const { api, sent } = githubApi({ [one]: failed }, () =>
      filing({ state: "waiting", issue: null, problem: "Queued", actions: [] }),
    );
    const { user } = render(api, `${issues}/1042`);
    await user.click(await button("Retry"));
    await screen.findByText("Queued");
    expect(sent.map((s) => s.path)).toEqual([`${one}/retry`]);
  });

  it("isn't found", async () => {
    render(githubApi({ [one]: apiError(404, "not_found") }).api, `${issues}/1042`);
    await screen.findByRole("heading", { name: "Not found" });
  });
});

describe("blocking", () => {
  it("blocks a member from the page of their filing", async () => {
    const gets: Record<string, unknown> = { [one]: filing(), [blockOfUrl]: blocks() };
    const { api, sent } = githubApi(gets, () => block({ until: null }));
    const { user } = render(api, `${issues}/1042`);
    await user.click(await button("Block"));
    const dialog = within(await screen.findByRole("alertdialog", { name: "Block from filing?" }));
    await user.click(dialog.getByRole("radio", { name: "Permanent" }));
    await user.type(dialog.getByRole("textbox", { name: "Reason (optional)" }), "Spam");
    await user.click(dialog.getByRole("button", { name: "Block" }));
    await waitFor(() =>
      expect(sent).toEqual([
        { method: "POST", path: blocksUrl, body: { userId: ana, days: 0, reason: "Spam" } },
      ]),
    );
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  });

  it("offers the standard emoji in the reason, and doesn't ask for the server's", async () => {
    const { api, calls } = githubApi({ [one]: filing(), [blockOfUrl]: blocks() });
    const { user } = render(api, `${issues}/1042`);
    await user.click(await button("Block"));
    const dialog = within(await screen.findByRole("alertdialog", { name: "Block from filing?" }));
    const reason = dialog.getByRole<HTMLInputElement>("textbox", { name: "Reason (optional)" });
    await user.type(reason, ":thumbsd");
    await screen.findByRole("option", { name: ":thumbsdown:" });
    await user.keyboard("{Enter}");
    expect(reason.value).toBe("👎");
    expect(screen.getByRole("alertdialog")).toBeDefined(); // Enter sent nothing
    expect(calls).not.toContain("/api/emoji");
  });

  it("shows the block and lifts it", async () => {
    const gets: Record<string, unknown> = { [one]: filing(), [blockOfUrl]: blocks(block()) };
    const { api, sent } = githubApi(gets, () => ({}));
    const { user } = render(api, `${issues}/1042`);
    await screen.findByText("Spam");
    await user.click(await button("Unblock"));
    await waitFor(() =>
      expect(sent).toEqual([{ method: "DELETE", path: `${blocksUrl}/${ana}`, body: undefined }]),
    );
  });

  it("lists who is blocked on the Filing tab; an unblocked one goes at once", async () => {
    const { api } = githubApi(
      { [`${base}/account`]: account(), [blocksUrl]: blocks(block()) },
      () => ({}),
    );
    const { user } = render(api, "/m/github/filing");
    await user.click(await button("Unblock ana"));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Unblock ana" })).toBeNull());
  });

  it("lists them for who may not see the account", async () => {
    const { api } = githubApi(
      {
        [`${base}/account`]: apiError(403, "forbidden"),
        [blocksUrl]: blocks(block()),
      },
      undefined,
      [capFiling],
    );
    render(api, "/m/github/filing");
    await button("Unblock ana");
  });
});

describe("the section", () => {
  it.each([
    [allCaps, "Issues"],
    [["settings.view"], "Settings"],
  ])("opens for %s on %s", async (caps, title) => {
    const { api } = githubApi({ [filingsUrl]: filings() }, undefined, caps);
    render(api, "/m/github");
    const link = await screen.findByRole("link", { name: title, current: "page" });
    expect(link.closest("nav")?.getAttribute("aria-label")).toBe("GitHub");
  });
});

describe("the member page's panel", () => {
  it("has the latest filings, the filtered list and Block", async () => {
    const { api } = githubApi({
      [`${filingsUrl}?member=${ana}&limit=10`]: filings(filingRow()),
    });
    render(api, `/members/${ana}`);
    const panel = within(await screen.findByRole("region", { name: "GitHub issues" }));
    await panel.findByRole("link", { name: "F-1042" });
    await panel.findByRole("button", { name: "Block" });
    expect(panel.getByRole("link", { name: "All issues" }).getAttribute("href")).toBe(
      `${issues}?member=${ana}`,
    );
  });
});

describe("the filing button", () => {
  async function pick(user: ReturnType<typeof render>["user"]) {
    await user.click(await button(/^Channel/));
    // Only channels the message goes to.
    expect(screen.queryByRole("option", { name: "voice" })).toBeNull();
    await user.click(await screen.findByRole("option", { name: "general" }));
  }

  it("is posted; the same press after a lost answer is the same post", async () => {
    let lost = true;
    const { api, sent } = githubApi({ [`${base}/account`]: account() }, () =>
      lost ? apiError(503, "discord_unavailable") : { url: "https://discord.com/channels/1/2/3" },
    );
    const { user } = render(api, "/m/github/filing");
    await pick(user);
    await user.click(await button("Post button"));
    await screen.findByRole("alert");
    lost = false;
    await user.click(await button("Post button"));
    const link = await screen.findByRole("link", { name: /^Posted/ });
    expect(link.getAttribute("href")).toBe("https://discord.com/channels/1/2/3");
    await user.click(await button("Post button"));
    await waitFor(() => expect(sent).toHaveLength(3));
    const once = sent.map((s) => (s.body as { once: string }).once);
    expect(once[0]).toMatch(/^[0-9a-f]{32}$/);
    expect(once[1]).toBe(once[0]);
    expect(once[2]).not.toBe(once[0]);
  });
});
