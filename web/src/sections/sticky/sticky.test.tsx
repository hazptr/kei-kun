import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { ApiError } from "@/app/api";
import { apiError, deferred, refetched, renderApp, settled } from "@/test/app";
import { list, news, row, rules, stickies, sticky, stickyApi, updated } from "./fixtures";
import { section } from "./routes";

function render(api: ReturnType<typeof stickyApi>["api"], path = "/m/sticky") {
  return renderApp(api, { path, sections: [section] });
}

const one = `${list}/${rules}`;

describe("sticky list", () => {
  it("lists the channel, state, last post and preview", async () => {
    const { api } = stickyApi({
      [list]: stickies(
        row(),
        row(
          { title: "", preview: "Ask in help", enabled: true },
          {
            channelId: news,
            channel: "news",
            state: "failed",
            problem: "Missing: Send Messages.",
            postedAt: null,
          },
        ),
        row({ enabled: false }, { channelId: "3", channel: "", state: "no_channel" }),
      ),
    });
    render(api);
    const link = await screen.findByRole("link", { name: "#rules" });
    expect(link.getAttribute("href")).toBe(`/m/sticky/${rules}`);
    const items = screen.getAllByRole("listitem").filter((li) => within(li).queryByRole("switch"));
    expect(items).toHaveLength(3);
    const [first, second, third] = items.map((li) => li.textContent);
    expect(first).toContain("Posted");
    expect(first).toContain("Last post");
    expect(first).toContain("Read firstBe kind");
    expect(second).toBe("#newsFailedMissing: Send Messages.Ask in help");
    expect(third).toContain("Deleted channelChannel deleted");
  });

  it("says when there is none", async () => {
    render(stickyApi({ [list]: stickies() }).api);
    await screen.findByText("No stickies");
  });

  it("switches a sticky from the version it shows, then reads the list again", async () => {
    const gets: Record<string, unknown> = { [list]: stickies(row()) };
    const { api, sent, calls } = stickyApi(gets, () => {
      gets[list] = stickies(row({ enabled: false }, { state: "off" }));
      return sticky();
    });
    const { user } = render(api);
    const toggle = await screen.findByRole("switch", { name: "Enable #rules" });
    await user.click(toggle);
    await waitFor(() => expect(calls).toHaveLength(2));
    await waitFor(() => expect(toggle.getAttribute("aria-checked")).toBe("false"));
    expect(sent).toEqual([
      { method: "PATCH", path: `${one}/enabled`, body: { enabled: false, baseUpdatedAt: updated } },
    ]);
  });

  it("shows a refused switch and the sticky as it is now", async () => {
    const gets: Record<string, unknown> = { [list]: stickies(row()) };
    const { api } = stickyApi(gets, () => {
      gets[list] = stickies(row({ title: "Theirs" }));
      return apiError(409, "conflict", "Sticky changed since you opened it.");
    });
    const { user } = render(api);
    const toggle = await screen.findByRole("switch", { name: "Enable #rules" });
    await user.click(toggle);
    await screen.findByText("Sticky changed since you opened it.");
    await screen.findByText("Theirs");
    expect(toggle.getAttribute("aria-checked")).toBe("true");
  });

  it("offers no change without sticky.manage", async () => {
    render(stickyApi({ [list]: stickies(row()) }, undefined, false).api);
    await screen.findByRole("link", { name: "#rules" });
    expect(screen.queryByRole("switch")).toBeNull();
    expect(screen.queryByRole("link", { name: "New sticky" })).toBeNull();
  });
});

describe("sticky form", () => {
  it("fills nothing in, and says so of a text in braces", async () => {
    const { user } = render(stickyApi({}).api, "/m/sticky/new");
    await user.click(await screen.findByRole("radio", { name: "Text" }));
    const text = screen.getByRole("textbox", { name: "Text" });
    await user.type(text, "{{");
    await settled();
    expect(screen.queryByRole("option")).toBeNull();
    expect(screen.queryByRole("button", { name: "Placeholders" })).toBeNull();
    await user.type(text, "user}");
    screen.getByText("Sent as written: {user}");
  });

  it("opens on an embed and creates it in a text or announcement channel", async () => {
    const { api, sent } = stickyApi({ [list]: stickies() }, () => sticky());
    const { user, router } = render(api, "/m/sticky/new");
    const create = await screen.findByRole("button", { name: "Create" });
    expect(screen.getByRole("radio", { name: "Embed" }).getAttribute("aria-checked")).toBe("true");
    await user.type(screen.getByRole("textbox", { name: "Title" }), "Read first");
    expect(screen.getByRole("figure", { name: "Embed preview" }).textContent).toBe("Read first");
    expect(screen.queryByRole("button", { name: "Remove embed" })).toBeNull();
    expect(create.hasAttribute("disabled")).toBe(true); // no channel yet
    await user.click(screen.getByRole("button", { name: /^Channel/ }));
    await screen.findByRole("option", { name: "news" });
    expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual(["rules", "news"]);
    await user.click(screen.getByRole("option", { name: "news" }));
    await user.click(create);
    await waitFor(() => expect(router.state.location.pathname).toBe("/m/sticky/list"));
    expect(sent).toEqual([
      {
        method: "POST",
        path: list,
        body: {
          channelId: news,
          sticky: {
            kind: "embed",
            content: "",
            embed: { title: "Read first" },
            quiet: "30s",
            every: 10,
            enabled: true,
          },
        },
      },
    ]);
  });

  it("creates a text; switching the type loses neither body", async () => {
    const { api, sent } = stickyApi({ [list]: stickies() }, () => sticky());
    const { user } = render(api, "/m/sticky/new");
    await user.type(await screen.findByRole("textbox", { name: "Title" }), "Kept");
    await user.click(screen.getByRole("radio", { name: "Text" }));
    await user.type(screen.getByRole("textbox", { name: "Text" }), "Ask here");
    await user.click(screen.getByRole("radio", { name: "Embed" }));
    expect(screen.getByRole<HTMLInputElement>("textbox", { name: "Title" }).value).toBe("Kept");
    await user.click(screen.getByRole("radio", { name: "Text" }));
    await user.clear(screen.getByRole("spinbutton", { name: "Message count" }));
    await user.type(screen.getByRole("spinbutton", { name: "Message count" }), "25");
    await user.click(screen.getByRole("button", { name: /^Channel/ }));
    await user.click(await screen.findByRole("option", { name: "rules" }));
    await user.click(screen.getByRole("button", { name: "Create" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]?.body).toEqual({
      channelId: rules,
      sticky: { kind: "text", content: "Ask here", quiet: "30s", every: 25, enabled: true },
    });
  });

  it("shows refusals at their fields until they change", async () => {
    const { api } = stickyApi(
      {},
      () =>
        new ApiError(422, {
          code: "validation",
          message: "Channel has a sticky.",
          fields: [
            { field: "channelId", code: "x", message: "Channel has a sticky." },
            { field: "quiet", code: "x", message: "Quiet time not between 5s and 10m." },
          ],
        }),
    );
    const { user } = render(api, "/m/sticky/new");
    await user.type(await screen.findByRole("textbox", { name: "Title" }), "T");
    await user.click(screen.getByRole("button", { name: /^Channel/ }));
    await user.click(await screen.findByRole("option", { name: "rules" }));
    await user.click(screen.getByRole("button", { name: "Create" }));
    await screen.findByText("Channel has a sticky.");
    await user.type(screen.getByRole("textbox", { name: "Quiet time" }), "0");
    expect(screen.queryByText("Quiet time not between 5s and 10m.")).toBeNull();
    await user.click(screen.getByRole("button", { name: /^Channel/ }));
    await user.click(await screen.findByRole("option", { name: "news" }));
    expect(screen.queryByText("Channel has a sticky.")).toBeNull();
  });

  it("edits from the version it opened, and reloads after a conflict", async () => {
    const gets: Record<string, unknown> = { [one]: sticky() };
    const { api, sent } = stickyApi(gets, () =>
      apiError(409, "conflict", "Sticky changed since you opened it."),
    );
    const { user } = render(api, `/m/sticky/${rules}`);
    await screen.findByRole("heading", { name: "#rules", level: 1 });
    const title = () => screen.getByRole<HTMLInputElement>("textbox", { name: "Title" });
    await user.type(title(), "!");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await screen.findByText("Changed elsewhere");
    expect(sent[0]).toMatchObject({ method: "PATCH", path: one, body: { baseUpdatedAt: updated } });
    expect(title().value).toBe("Read first!");
    gets[one] = sticky({
      updatedAt: "2026-12-12T00:00:00Z",
      input: { ...sticky().input, embed: { title: "Theirs" } },
    });
    await user.click(screen.getByRole("button", { name: "Discard and reload" }));
    await waitFor(() => expect(title().value).toBe("Theirs"));
  });

  const theirs = () =>
    sticky({
      updatedAt: "2026-12-12T00:00:00Z",
      input: { ...sticky().input, embed: { title: "Theirs" } },
    });

  it("keeps the changes when a refetch brings someone else's save, or fails", async () => {
    const gets: Record<string, unknown> = { [one]: sticky() };
    const { api } = stickyApi(gets);
    const { user, queryClient } = render(api, `/m/sticky/${rules}`);
    const title = await screen.findByRole("textbox", { name: "Title" });
    await user.type(title, "!");
    gets[one] = new Error("offline");
    await refetched(queryClient);
    expect(screen.getByRole("textbox", { name: "Title" })).toHaveProperty("value", "Read first!");
    expect(screen.getByRole("button", { name: "Save" })).toHaveProperty("disabled", false);
    gets[one] = theirs();
    await refetched(queryClient);
    const alert = await screen.findByRole("alert");
    expect(within(alert).getByText("Changed elsewhere")).toBeDefined();
    expect(screen.getByRole("textbox", { name: "Title" })).toHaveProperty("value", "Read first!");
    expect(screen.getByRole("button", { name: "Save" })).toHaveProperty("disabled", true);
  });

  it("isn't put back by a sticky read before the save and answered after it", async () => {
    const gets: Record<string, unknown> = { [one]: sticky(), [list]: stickies(row()) };
    const { api } = stickyApi(gets, theirs);
    const { user, queryClient } = render(api, `/m/sticky/${rules}`);
    await user.type(await screen.findByRole("textbox", { name: "Title" }), "!");
    const late = deferred<unknown>();
    gets[one] = late.promise;
    void queryClient.refetchQueries();
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(JSON.stringify(queryClient.getQueriesData({}))).toContain("Theirs"));
    late.resolve(sticky());
    await settled();
    expect(JSON.stringify(queryClient.getQueriesData({}))).toContain("Theirs");
  });

  it("shows what became of it and deletes it", async () => {
    const { api, sent } = stickyApi({ [one]: sticky(), [list]: stickies() }, () => ({
      channelId: rules,
    }));
    const { user, router } = render(api, `/m/sticky/${rules}`);
    const link = await screen.findByRole("link", { name: "Jump" });
    expect(link.getAttribute("href")).toBe(sticky().post.url);
    expect(screen.getByText("Posted")).toBeDefined();
    await user.click(screen.getByRole("button", { name: "Delete" }));
    const dialog = await screen.findByRole("alertdialog", { name: "Delete sticky in #rules?" });
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/m/sticky/list"));
    expect(sent).toEqual([{ method: "DELETE", path: one, body: undefined }]);
  });

  it("says a sticky isn't there", async () => {
    render(stickyApi({ [one]: apiError(404, "not_found") }).api, `/m/sticky/${rules}`);
    await screen.findByRole("heading", { name: "Not found", level: 1 });
  });

  it("disables the fields without sticky.manage", async () => {
    render(stickyApi({ [one]: sticky() }, undefined, false).api, `/m/sticky/${rules}`);
    const title = await screen.findByRole("textbox", { name: "Title" });
    expect(title.closest("fieldset[disabled]")).not.toBeNull();
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Delete" })).toBeNull();
  });
});
