import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { ApiError } from "@/app/api";
import { renderApp, settled } from "@/test/app";
import { list, news, row, rules, stickies, sticky, stickyApi } from "./fixtures";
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

  it("shows what became of it", async () => {
    render(stickyApi({ [one]: sticky() }).api, `/m/sticky/${rules}`);
    const link = await screen.findByRole("link", { name: "Jump" });
    expect(link.getAttribute("href")).toBe(sticky().post.url);
    expect(screen.getByText("Posted")).toBeDefined();
  });

  it("disables the fields without sticky.manage", async () => {
    render(stickyApi({ [one]: sticky() }, undefined, false).api, `/m/sticky/${rules}`);
    const title = await screen.findByRole("textbox", { name: "Title" });
    expect(title.closest("fieldset[disabled]")).not.toBeNull();
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Delete" })).toBeNull();
  });
});
