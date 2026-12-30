import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { CodeAlreadyWritten, type CreateUpdate, type Status, type Update } from "@/api/gen/updates";
import { ApiError, CodeNetwork } from "@/app/api";
import { apiError, deferred, inTurn, refetched, refusal, renderApp } from "@/test/app";
import {
  channels,
  draft,
  extension,
  help,
  list,
  one,
  page,
  postUrl,
  row,
  rowsOf,
  update,
  updated,
  updatesApi,
  uuid,
} from "./fixtures";
import { extensionsPath, statePath } from "./model";
import { section } from "./routes";

const channelsAt = "/api/m/updates/channels";
const later = "2026-12-14T00:00:00Z";

function render(api: ReturnType<typeof updatesApi>["api"], path = page) {
  return renderApp(api, { path, sections: [section] });
}

type User = ReturnType<typeof render>["user"];

const button = (name: string | RegExp) => screen.getByRole<HTMLButtonElement>("button", { name });
const noButton = (name: string | RegExp) =>
  expect(screen.queryByRole("button", { name })).toBeNull();
const textbox = (name: string) => screen.getByRole<HTMLTextAreaElement>("textbox", { name });
const why = (name: string | RegExp) => {
  const by = button(name).getAttribute("aria-describedby");
  return by === null ? null : document.getElementById(by)?.textContent;
};
const offered = () => screen.queryAllByRole("option").map((o) => o.textContent);

async function confirm(user: User, title: string, name: string) {
  const dialog = await screen.findByRole("alertdialog", { name: title });
  await user.click(within(dialog).getByRole("button", { name }));
}

async function type(user: User, name: string, text: string) {
  await user.type(await screen.findByRole("textbox", { name }), text);
}

describe("the lists", () => {
  it("have each update's title, what it is about and what is amiss with its post", async () => {
    const { api } = updatesApi({
      [statePath("up")]: rowsOf(
        row(),
        row({ id: "1", title: "Not sure", status: "not_confirmed", names: [] }),
        row({ id: "2", title: "Gone", status: "gone" }),
        row({ id: "3", title: "Waiting", unpublished: true, outdated: true }),
      ),
    });
    render(api, "/m/updates");
    const link = await screen.findByRole("link", { name: "Alpha is down" });
    expect(link.getAttribute("href")).toBe(page);
    const text = (name: string) =>
      (screen.getByRole("link", { name }).closest("li") as HTMLElement).textContent;
    expect(text("Alpha is down")).toMatch(/^Alpha is down(?!Up).*Alpha, Gamma$/);
    expect(text("Not sure")).toMatch(/^Not sureNot confirmed/);
    expect(text("Gone")).toMatch(/^GonePost gone/);
    expect(text("Waiting")).toMatch(/^WaitingNot published yetNot updated yet/);
    expect(screen.getByRole("link", { name: "New update" }).getAttribute("href")).toBe(
      "/m/updates/new",
    );
  });

  it("are one for each state", async () => {
    const { api } = updatesApi({
      [statePath("draft")]: rowsOf(row({ title: "Prepared", status: "draft" })),
      [statePath("ended")]: rowsOf(
        row({ title: "Solved", status: "ended" }),
        row({ id: "1", title: "Leaving", status: "removing" }),
      ),
    });
    const { user } = render(api, "/m/updates");
    await screen.findByText("No updates");
    await user.click(screen.getByRole("link", { name: "Drafts" }));
    await screen.findByRole("link", { name: "Prepared" });
    await user.click(screen.getByRole("link", { name: "Ended" }));
    const item = (await screen.findByRole("link", { name: "Leaving" })).closest("li");
    expect(item?.textContent).toMatch(/^LeavingRemoving/);
    expect(screen.getByRole("link", { name: "Solved" }).closest("li")?.textContent).not.toContain(
      "Ended",
    );
  });
});

describe("a new update", () => {
  it("is saved as a draft with every field, and opens", async () => {
    const { api, sent } = updatesApi({ [one]: draft() }, () => draft());
    const { user, router } = render(api, "/m/updates/new");
    await type(user, "Title", "Alpha is down");
    await type(user, "Text", "Moving.");
    await user.click(button("Add extension"));
    await user.click(await screen.findByRole("option", { name: /^Alpha/ }));
    await user.click(screen.getByRole("option", { name: /^Beta/ }));
    await user.keyboard("{Escape}");
    await user.click(button("Add name"));
    await user.type(screen.getByRole("combobox", { name: "Enter a name" }), "Gamma{Enter}");
    await user.keyboard("{Escape}");
    await type(user, "Short answer", "Wait.");
    await user.click(await screen.findByRole("checkbox", { name: "Publish" }));
    await user.click(button("Save draft"));
    await screen.findByRole("heading", { level: 1, name: "Alpha is down" });
    expect(router.state.location.pathname).toBe(page);
    expect(router.state.historyAction).toBe("REPLACE");
    const body: CreateUpdate = {
      id: expect.stringMatching(/^[0-9a-f]{32}$/),
      update: {
        title: "Alpha is down",
        text: "Moving.",
        extensions: ["all.alpha", "en.beta"],
        names: ["Gamma"],
        short: "Wait.",
        publish: false,
      },
    };
    expect(sent).toEqual([{ method: "POST", path: list, body }]);
  });

  it("is the same one when it is saved again after a lost answer", async () => {
    const { api, sent } = updatesApi(
      { [one]: draft() },
      inTurn(apiError(0, CodeNetwork, ""), draft()),
    );
    const { user } = render(api, "/m/updates/new");
    await type(user, "Title", "T");
    await type(user, "Text", "Moving.");
    await user.click(button("Save draft"));
    await screen.findByText("Server unreachable");
    await user.click(button("Save draft"));
    await screen.findByRole("heading", { level: 1, name: "Alpha is down" });
    expect(sent).toHaveLength(2);
    expect(sent[1]).toEqual(sent[0]);
  });

  it("says by the button what is missing", async () => {
    const { user } = render(updatesApi({}).api, "/m/updates/new");
    await screen.findByText("Title missing.");
    await type(user, "Title", "T");
    expect(why("Save draft")).toBe("Text missing.");
    await type(user, "Text", "Moving.");
    expect(why("Save draft")).toBeNull();
    expect(button("Save draft").disabled).toBe(false);
    await user.click(button("Add name"));
    await user.type(screen.getByRole("combobox"), "Gamma{Enter}{Escape}");
    expect(why("Save draft")).toBe("Short answer missing.");
    expect(button("Save draft").disabled).toBe(true);
  });

  it("shows each refusal at its field and keeps the texts", async () => {
    const { api } = updatesApi({}, () =>
      refusal(
        ["title", "Bad title."],
        ["text", "Too long."],
        ["names", "Alpha is a listed extension."],
      ),
    );
    const { user } = render(api, "/m/updates/new");
    await type(user, "Title", "T");
    await type(user, "Text", "Moving.");
    await user.click(button("Save draft"));
    await screen.findByText("Bad title.");
    screen.getByText("Too long.");
    expect(why("Add name")).toBe("Alpha is a listed extension.");
    expect(textbox("Text").value).toBe("Moving.");
  });

  it("says when it was saved before it was changed, and keeps the change", async () => {
    const refused = new ApiError(409, {
      code: CodeAlreadyWritten,
      message: "Already saved.",
      fields: [],
      data: { id: uuid },
    });
    const { api, sent } = updatesApi(
      { [one]: draft() },
      inTurn(apiError(0, CodeNetwork, ""), refused, draft()),
    );
    const { user, router } = render(api, "/m/updates/new");
    await type(user, "Title", "Alpha is down");
    await type(user, "Text", "Moving");
    await user.click(button("Save draft"));
    await screen.findByText("Server unreachable");
    await type(user, "Text", " soon");
    await user.click(button("Save draft"));
    const alert = (await screen.findByText("Already saved.")).closest("[role=alert]");
    const link = within(alert as HTMLElement).getByRole("link", { name: "Jump" });
    expect(link.getAttribute("href")).toBe(page);
    expect(link.getAttribute("target")).toBe("_blank");
    expect(textbox("Text").value).toBe("Moving soon");
    // Saved once more, it is an update of its own.
    await user.click(button("Save draft"));
    await waitFor(() => expect(router.state.location.pathname).toBe(page));
    const ids = sent.map((s) => (s.body as CreateUpdate).id);
    expect(ids[1]).toBe(ids[0]);
    expect(ids[2]).not.toBe(ids[0]);
  });

  it("can be published only from an announcement channel", async () => {
    const target = { name: "status", news: false, missing: [] };
    const { api } = updatesApi({ [channelsAt]: channels({ target }) });
    const { user } = render(api, "/m/updates/new");
    await type(user, "Title", "T");
    await screen.findByRole("region", { name: "Preview" });
    expect(screen.queryByRole("checkbox")).toBeNull();
  });

  it("shows the post, its channels named and with the versions", async () => {
    const { user } = render(updatesApi({}).api, "/m/updates/new");
    await type(user, "Title", "Alpha is down");
    await type(user, "Text", `See <#${help}>`);
    await user.click(button("Add extension"));
    await user.click(await screen.findByRole("option", { name: /^Alpha/ }));
    await user.keyboard("{Escape}");
    const preview = screen.getByRole("region", { name: "Preview" });
    within(preview).getByText("Alpha is down");
    expect(preview.textContent).toMatch(/See #help.*Updated .*2\d{3} · Alpha 1\.4\.10$/s);
    // The frame, the title, the text and the extension's room.
    screen.getByText(`${50 + 13 + `See <#${help}>`.length + 29} / 2,000`);
  });
});

describe("the extension picker", () => {
  const gamma = extension({ pkg: "en.gamma", name: "Gamma", lang: "en" });

  it("shows what the server finds, under whatever name", async () => {
    const { api, calls } = updatesApi({ [extensionsPath("old name")]: { items: [gamma] } });
    const { user } = render(api, "/m/updates/new");
    await screen.findByText("Title missing.");
    expect(calls).not.toContain(extensionsPath(""));
    await user.click(button("Add extension"));
    await waitFor(() => expect(offered()).toEqual(["Alpha all", "Beta en"]));
    await user.type(screen.getByRole("combobox"), "old name");
    await waitFor(() => expect(offered()).toEqual(["Gamma en"]));
    // Asked once the typing pauses.
    expect(calls.filter((c) => c.includes("extensions?q="))).toEqual([extensionsPath("old name")]);
    await user.keyboard("{Enter}{Escape}");
    // It keeps its name, whatever the list has next.
    await user.click(button("Add extension"));
    await waitFor(() => expect(offered()).toEqual(["Alpha all", "Beta en"]));
    screen.getByRole("button", { name: "Remove Gamma (en)" });
  });

  it("never picks what doesn't match while a search is under way", async () => {
    const answer = deferred<unknown>();
    const { api } = updatesApi({ [extensionsPath("gam")]: () => answer.promise });
    const { user } = render(api, "/m/updates/new");
    await user.click(await screen.findByRole("button", { name: "Add extension" }));
    await screen.findByRole("option", { name: /^Alpha/ });
    await user.type(screen.getByRole("combobox"), "gam{Enter}");
    expect(offered()).toEqual([]);
    screen.getByText("Loading");
    expect(screen.queryByRole("button", { name: /^Remove/ })).toBeNull();
    await act(async () => answer.resolve({ items: [gamma] }));
    await waitFor(() => expect(offered()).toEqual(["Gamma en"]));
  });

  it("marks one that is no longer listed, and a name that is by now", async () => {
    const u = draft({
      extensions: [extension({ listed: false, version: "" })],
      listedNames: ["Gamma"],
    });
    const { user } = render(updatesApi({ [one]: u }).api);
    await screen.findByRole("button", { name: "Remove Alpha (Not listed)" });
    expect(why("Add name")).toBe("Listed by now: Gamma");
    await user.click(button("Remove Gamma"));
    expect(why("Add name")).toBeNull();
  });
});

describe("a draft", () => {
  it("is saved in place, then posted in the channel, named on the button", async () => {
    const saved = draft({ input: { ...draft().input, title: "Alpha is down!" }, updatedAt: later });
    const up = update({ input: saved.input, updatedAt: "2026-12-14T00:01:00Z" });
    const { api, sent } = updatesApi({ [one]: draft() }, inTurn(saved, up));
    const { user, router } = render(api);
    await screen.findByRole("button", { name: "Post in #news" });
    expect(button("Save draft").disabled).toBe(true);
    await type(user, "Title", "!");
    expect(why("Post in #news")).toBe("Unsaved changes.");
    expect(button("Post in #news").disabled).toBe(true);
    await user.click(button("Save draft"));
    await screen.findByRole("heading", { level: 1, name: "Alpha is down!" });
    expect(router.state.location.pathname).toBe(page);
    await user.click(button("Post in #news"));
    await screen.findByRole("button", { name: "End" });
    expect(sent).toEqual([
      {
        method: "PATCH",
        path: one,
        body: { update: saved.input, baseUpdatedAt: updated },
      },
      { method: "POST", path: `${one}/post`, body: { baseUpdatedAt: later } },
    ]);
  });

  it("is posted once for two presses", async () => {
    const { api, sent } = updatesApi({ [one]: draft() }, () => deferred<unknown>().promise);
    render(api);
    const post = await screen.findByRole<HTMLButtonElement>("button", { name: "Post in #news" });
    act(() => post.click());
    await waitFor(() => expect(post.disabled).toBe(true));
    act(() => post.click());
    expect(sent).toHaveLength(1);
  });

  it("stays when Discord refuses it, and says why", async () => {
    const { api } = updatesApi({ [one]: draft() }, () =>
      apiError(400, "invalid", "Missing: Send Messages."),
    );
    const { user } = render(api);
    await user.click(await screen.findByRole("button", { name: "Post in #news" }));
    await screen.findByText("Missing: Send Messages.");
    expect(button("Post in #news").disabled).toBe(false);
    expect(textbox("Text").value).toBe("The site is moving.");
  });

  it.each([
    [null, "Post", "No channel set."],
    [
      { name: "news", news: true, missing: ["Send Messages"] },
      "Post in #news",
      "Missing: Send Messages.",
    ],
  ])("can't be posted with the channel %j", async (target, name, want) => {
    const { api } = updatesApi({ [one]: draft(), [channelsAt]: channels({ target }) });
    render(api);
    await screen.findByText(want);
    expect(why(name)).toBe(want);
    expect(button(name).disabled).toBe(true);
    // Its fields can.
    expect(textbox("Title").matches(":disabled")).toBe(false);
  });

  it("is discarded after a question, and the drafts open", async () => {
    const { api, sent } = updatesApi({ [one]: draft() }, () => ({ id: draft().id }));
    const { user, router } = render(api);
    await user.click(await screen.findByRole("button", { name: "Discard" }));
    await confirm(user, "Discard Alpha is down?", "Discard");
    await waitFor(() => expect(router.state.location.pathname).toBe("/m/updates/drafts"));
    expect(sent).toEqual([{ method: "DELETE", path: one, body: undefined }]);
  });
});

describe("one that is up", () => {
  it("says when and by whom it was written, edited and posted, with its link", async () => {
    render(updatesApi({ [one]: update() }).api);
    const link = await screen.findByRole("link", { name: "Jump" });
    expect(link.getAttribute("href")).toBe(postUrl);
    const line = (term: string) =>
      screen.queryAllByText(term).find((e) => e.tagName === "DT")?.nextElementSibling?.textContent;
    expect(line("Written")).toContain("sora");
    expect(line("Edited")).toContain("Rowan");
    expect(link.closest("dd")?.previousElementSibling?.textContent).toBe("Posted");
    expect(line("Ended")).toBeUndefined();
    noButton(/^Post/);
    noButton("Discard");
  });

  it("is ended after a question that names what links to its post", async () => {
    const linked = [
      { id: "1", title: "Beta is slow" },
      { id: "2", title: "Gamma" },
    ];
    const { api, sent } = updatesApi({ [one]: update({ linked }) }, () =>
      update({ status: "removing", endedAt: later, updatedAt: later }),
    );
    const { user } = render(api);
    await user.click(await screen.findByRole("button", { name: "End" }));
    const dialog = await screen.findByRole("alertdialog", { name: "End Alpha is down?" });
    within(dialog).getByText("Linked in: Beta is slow, Gamma");
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(sent).toEqual([]);
    await user.click(button("End"));
    await confirm(user, "End Alpha is down?", "End");
    await screen.findByText("Removing");
    expect(sent).toEqual([{ method: "POST", path: `${one}/end`, body: {} }]);
    noButton("End");
    noButton(/^Post/);
  });

  it("names no links without any", async () => {
    const { user } = render(updatesApi({ [one]: update() }).api);
    await user.click(await screen.findByRole("button", { name: "End" }));
    const dialog = await screen.findByRole("alertdialog", { name: "End Alpha is down?" });
    expect(dialog.textContent).not.toContain("Linked");
  });

  it("shows what its post waits for, and why", async () => {
    const u = update({ unpublished: true, outdated: true, problem: "Missing: View Channels." });
    render(updatesApi({ [one]: u }).api);
    await screen.findByText("Not published yet");
    screen.getByText("Not updated yet");
    screen.getByText("Missing: View Channels.");
  });

  it("changed elsewhere keeps what was typed until it is reloaded", async () => {
    const gets: Record<string, unknown> = { [one]: update() };
    const { user, queryClient } = render(updatesApi(gets).api);
    await type(user, "Title", "!");
    const theirs = { ...update().input, title: "Alpha is back" };
    gets[one] = update({ input: theirs, updatedAt: later });
    await refetched(queryClient);
    await screen.findByText("Changed elsewhere");
    expect(textbox("Title").value).toBe("Alpha is down!");
    expect(button("Save").disabled).toBe(true);
    await user.click(button("Discard and reload"));
    expect(textbox("Title").value).toBe("Alpha is back");
  });

  it("posted or ended elsewhere keeps what was typed, to be saved on it", async () => {
    const gets: Record<string, unknown> = { [one]: draft() };
    const { api, sent } = updatesApi(gets, () => update({ updatedAt: "2026-12-14T00:01:00Z" }));
    const { user, queryClient } = render(api);
    await type(user, "Title", "!");
    gets[one] = update({ editedAt: null, editedBy: null, updatedAt: later });
    await refetched(queryClient);
    await screen.findByText("Up");
    expect(screen.queryByText("Changed elsewhere")).toBeNull();
    expect(textbox("Title").value).toBe("Alpha is down!");
    await user.click(button("Save"));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]?.body).toMatchObject({
      update: { title: "Alpha is down!" },
      baseUpdatedAt: later,
    });
  });

  it("keeps what is typed while it is posted", async () => {
    const answer = deferred<unknown>();
    const { user } = render(updatesApi({ [one]: draft() }, () => answer.promise).api);
    await user.click(await screen.findByRole("button", { name: "Post in #news" }));
    await type(user, "Text", " Soon.");
    answer.resolve(update({ editedAt: null, editedBy: null, updatedAt: later }));
    await screen.findByText("Up");
    expect(screen.queryByText("Changed elsewhere")).toBeNull();
    expect(textbox("Text").value).toBe("The site is moving. Soon.");
    expect(button("Save").disabled).toBe(false);
  });

  it.each([
    ["the edit", later, "Rowan"],
    ["what came after it", "2026-12-14T00:01:00Z", null],
  ])("changed elsewhere names who made the last change, of %s", async (_, updatedAt, by) => {
    const gets: Record<string, unknown> = { [one]: update() };
    const { user, queryClient } = render(updatesApi(gets).api);
    await type(user, "Title", "!");
    const theirs = { ...update().input, title: "Alpha is back" };
    gets[one] = update({ input: theirs, editedAt: later, updatedAt });
    await refetched(queryClient);
    const notice = (await screen.findByText("Changed elsewhere")).closest("[role=alert]");
    expect(within(notice as HTMLElement).queryByText("Rowan") !== null).toBe(by !== null);
  });

  it("an answer that got lost is forgotten once the post shows", async () => {
    const gets: Record<string, unknown> = { [one]: draft() };
    const { user, queryClient } = render(updatesApi(gets, () => apiError(0, CodeNetwork, "")).api);
    await user.click(await screen.findByRole("button", { name: "Post in #news" }));
    await screen.findByText("Server unreachable");
    gets[one] = update({ updatedAt: later });
    await refetched(queryClient);
    await screen.findByText("Up");
    expect(screen.queryByText("Server unreachable")).toBeNull();
  });

  it.each<[string, Partial<Update>, boolean | undefined, boolean | undefined]>([
    ["published", {}, true, true],
    ["not published yet", { published: false }, true, false],
    ["in another text channel", { news: false, published: false }, undefined, undefined],
  ])("has the box Publish of its own channel: %s", async (_, over, checked, disabled) => {
    // The settings' channel is of the other kind.
    const target = { name: "other", news: over.news === false, missing: [] };
    const { api } = updatesApi({ [one]: update(over), [channelsAt]: channels({ target }) });
    render(api);
    await screen.findByRole("button", { name: "End" });
    const box = screen.queryByRole<HTMLButtonElement>("checkbox", { name: "Publish" });
    expect(box?.getAttribute("aria-checked")).toBe(checked?.toString());
    expect(box?.disabled).toBe(disabled);
  });

  it("takes a new version of its extension without a word", async () => {
    const gets: Record<string, unknown> = { [one]: update() };
    const { user, queryClient } = render(updatesApi(gets).api);
    await type(user, "Title", "!");
    gets[one] = update({ extensions: [extension({ version: "1.4.11" })] });
    await refetched(queryClient);
    expect(screen.queryByText("Changed elsewhere")).toBeNull();
    expect(button("Save").disabled).toBe(false);
  });

  it("is read again after a stale button was refused", async () => {
    const gets: Record<string, unknown> = { [one]: update({ status: "gone", url: "" }) };
    const { api, sent } = updatesApi(gets, () => {
      gets[one] = update({ status: "gone", url: "", updatedAt: later });
      return apiError(409, "conflict", "Update changed since you opened it.");
    });
    const { user } = render(api);
    await user.click(await screen.findByRole("button", { name: "Post again" }));
    await screen.findByText("Update changed since you opened it.");
    await waitFor(() => expect(button("Post again").disabled).toBe(false));
    await user.click(button("Post again"));
    await waitFor(() => expect(sent).toHaveLength(2));
    expect(sent.map((s) => s.body)).toEqual([{ baseUpdatedAt: updated }, { baseUpdatedAt: later }]);
  });
});

describe("a post that isn't as it should be", () => {
  it("not confirmed is sent if it is missing", async () => {
    const { api, sent } = updatesApi(
      { [one]: update({ status: "not_confirmed", url: "", postedAt: later }) },
      () => update({ updatedAt: later }),
    );
    const { user } = render(api);
    await screen.findByText("Not confirmed");
    button("End");
    await user.click(button("Send if missing"));
    await screen.findByRole("link", { name: "Jump" });
    expect(sent).toEqual([{ method: "POST", path: `${one}/send`, body: {} }]);
    noButton("Send if missing");
  });

  it("not confirmed says once why Discord refused it, and stays", async () => {
    const u = update({ status: "not_confirmed", url: "", published: false });
    const gets: Record<string, unknown> = { [one]: u };
    const reason = "Discord: Service unavailable";
    const { api } = updatesApi(gets, () => {
      gets[one] = { ...u, problem: reason };
      return apiError(422, "validation", reason);
    });
    const { user, queryClient } = render(api);
    await user.click(await screen.findByRole("button", { name: "Send if missing" }));
    await screen.findByText(reason);
    await refetched(queryClient);
    expect(screen.getAllByText(reason)).toHaveLength(1);
    screen.getByText("Not confirmed");
    button("Send if missing");
    button("End");
  });

  it.each<[Status, Partial<Update>, string, boolean]>([
    ["gone", {}, "Post gone", true],
    ["ended", { endedAt: later }, "Ended", false],
  ])("%s is posted again", async (status, over, mark, ends) => {
    const { api, sent } = updatesApi({ [one]: update({ status, url: "", ...over }) }, () =>
      update({ updatedAt: later }),
    );
    const { user } = render(api);
    const again = await screen.findByRole("button", { name: "Post again" });
    expect(screen.getAllByText(mark).length).toBeGreaterThan(0);
    expect(screen.queryAllByRole("button", { name: "End" })).toHaveLength(ends ? 1 : 0);
    await user.click(again);
    await screen.findByRole("link", { name: "Jump" });
    expect(sent).toEqual([
      { method: "POST", path: `${one}/post`, body: { baseUpdatedAt: updated } },
    ]);
  });

  it("removing says why it is still there", async () => {
    const u = update({ status: "removing", endedAt: later, problem: "Missing: View Channels." });
    render(updatesApi({ [one]: u }).api);
    await screen.findByText("Missing: View Channels.");
    noButton(/^Post/);
    noButton("End");
  });
});

describe("while the feature is Off", () => {
  it("a draft can be written and discarded, not posted", async () => {
    render(updatesApi({ [one]: draft() }, undefined, "off").api);
    await screen.findByText("Feature off");
    expect(textbox("Title").matches(":disabled")).toBe(false);
    button("Discard");
    noButton(/^Post/);
  });

  it.each<Status>(["up", "not_confirmed", "gone", "ended"])(
    "one %s is for reading",
    async (status) => {
      render(updatesApi({ [one]: update({ status }) }, undefined, "off").api);
      await screen.findByText("Feature off");
      expect(textbox("Title").matches(":disabled")).toBe(true);
      for (const name of [/^Post/, "End", "Send if missing", "Save", "Discard"]) {
        noButton(name);
      }
    },
  );
});

it("an address that names no update isn't found", async () => {
  render(updatesApi({}).api, "/m/updates/5");
  await screen.findByRole("heading", { name: "Not found" });
});
