import { act, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { Message, SendMessage } from "@/api/gen/botmsg";
import { ApiError, CodeNetwork } from "@/app/api";
import { apiError, deferred, refetched, refusal, renderApp } from "@/test/app";
import {
  botmsgApi,
  list,
  message,
  news,
  one,
  page,
  readers,
  row,
  rules,
  sentMessages,
  uuid,
} from "./fixtures";
import { section } from "./routes";

function render(api: ReturnType<typeof botmsgApi>["api"], path = "/m/botmsg") {
  return renderApp(api, { path, sections: [section] });
}

type User = ReturnType<typeof render>["user"];

async function pick(user: User, name: string) {
  await user.click(await screen.findByRole("button", { name: /^Channel/ }));
  await user.click(await screen.findByRole("option", { name }));
}

const button = (name: string | RegExp) => screen.getByRole<HTMLButtonElement>("button", { name });
const textbox = (name: string) => screen.getByRole<HTMLTextAreaElement>("textbox", { name });

describe("sent messages", () => {
  it("lists each one's channel, sender and preview, and which isn't confirmed", async () => {
    const { api } = botmsgApi({
      [list]: sentMessages(
        row(),
        row({ id: uuid.replace("0", "1"), channel: "news", title: "", confirmed: false }),
        row({ id: uuid.replace("0", "2"), channel: "" }),
      ),
    });
    render(api);
    const link = await screen.findByRole("link", { name: "#rules" });
    expect(link.getAttribute("href")).toBe(page);
    const text = (name: string) => {
      const item = screen.getByRole("link", { name }).closest("li");
      return (item as HTMLElement).textContent;
    };
    expect(text("#rules")).toMatch(/^#rulesSent.*RowanRead firstBe kind$/);
    expect(text("#rules")).not.toContain("Not confirmed");
    expect(text("#news")).toMatch(/^#newsNot confirmedSent.*RowanBe kind$/);
    expect(text("Deleted channel")).toContain("Read first");
    expect(screen.getByRole("link", { name: "New message" }).getAttribute("href")).toBe(
      "/m/botmsg/new",
    );
  });

  it("says when there is none", async () => {
    render(botmsgApi({}).api);
    await screen.findByText("No messages");
  });
});

describe("a new message", () => {
  it("goes to a channel the viewer may send to, named on the button, and opens", async () => {
    const { api, sent } = botmsgApi({ [one]: message() }, () => message());
    const { user, router } = render(api, "/m/botmsg/new");
    await user.type(await screen.findByRole("textbox", { name: "Title" }), "Read first");
    expect(button("Send").disabled).toBe(true);
    await user.click(button(/^Channel/));
    await screen.findByRole("option", { name: "news" });
    expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual([
      "rules",
      "news",
      "bare",
    ]);
    await user.click(screen.getByRole("option", { name: "rules" }));
    await user.type(textbox("Text"), "Hello");
    await user.click(button("Send to #rules"));
    await screen.findByRole("heading", { level: 1, name: "#rules" });
    expect(router.state.location.pathname).toBe(page);
    expect(router.state.historyAction).toBe("REPLACE");
    const body = {
      id: expect.stringMatching(/^[0-9a-f]{32}$/),
      channelId: rules,
      message: { content: "Hello", embed: { title: "Read first" } },
      pingRoleId: null,
    };
    expect(sent).toEqual([{ method: "POST", path: list, body }]);
  });

  it("is the same one when it is sent again after a lost answer", async () => {
    const answers: unknown[] = [apiError(0, CodeNetwork, ""), message()];
    const { api, sent } = botmsgApi({ [one]: message() }, () => answers.shift());
    const { user } = render(api, "/m/botmsg/new");
    await pick(user, "rules");
    await user.type(textbox("Text"), "Hello");
    await user.click(button("Send to #rules"));
    await screen.findByText("Server unreachable");
    expect(textbox("Text").value).toBe("Hello");
    await user.click(button("Send to #rules"));
    await screen.findByRole("heading", { level: 1, name: "#rules" });
    expect(sent).toHaveLength(2);
    expect(sent[1]).toEqual(sent[0]);
  });

  it("says when it was sent before it was changed, and keeps the change", async () => {
    const refused = new ApiError(409, {
      code: "already_sent",
      message: "Already sent to #rules.",
      fields: [],
      data: { id: uuid },
    });
    const answers: unknown[] = [apiError(0, CodeNetwork, ""), refused, message()];
    const { api, sent } = botmsgApi({ [one]: message() }, () => answers.shift());
    const { user } = render(api, "/m/botmsg/new");
    await pick(user, "rules");
    await user.type(textbox("Text"), "Hello");
    await user.click(button("Send to #rules"));
    await screen.findByText("Server unreachable");
    await user.type(textbox("Text"), " all");
    await user.click(button("Send to #rules"));
    const alert = (await screen.findByText("Already sent to #rules.")).closest("[role=alert]");
    const link = within(alert as HTMLElement).getByRole("link", { name: "Jump" });
    expect(link.getAttribute("href")).toBe(page);
    expect(link.getAttribute("target")).toBe("_blank");
    expect(textbox("Text").value).toBe("Hello all");
    // Sent once more, it is a message of its own.
    await user.click(button("Send to #rules"));
    await waitFor(() => expect(sent).toHaveLength(3));
    const ids = sent.map((s) => (s.body as SendMessage).id);
    expect(ids[1]).toBe(ids[0]);
    expect(ids[2]).not.toBe(ids[0]);
  });

  it("says by the button why it can't be sent, one reason at a time", async () => {
    const { user } = render(botmsgApi({}).api, "/m/botmsg/new");
    await screen.findByText("Channel missing.");
    const why = () => {
      const by = button(/^Send/).getAttribute("aria-describedby");
      return by === null ? null : document.getElementById(by)?.textContent;
    };
    expect(why()).toBe("Channel missing.");
    await pick(user, "rules");
    expect(why()).toBe("Text or embed missing.");
    await user.type(textbox("Text"), "Hello");
    expect(why()).toBeNull();
  });

  it("is sent once for two presses", async () => {
    const { api, sent } = botmsgApi({}, () => deferred<unknown>().promise);
    const { user } = render(api, "/m/botmsg/new");
    await pick(user, "rules");
    await user.type(textbox("Text"), "Hello");
    const send = button("Send to #rules");
    act(() => {
      send.click();
      send.click();
    });
    await waitFor(() => expect(send.matches(":disabled")).toBe(true));
    expect(sent).toHaveLength(1);
  });

  it("names what the bot lacks before it is sent, for an embed only with one", async () => {
    const { user } = render(botmsgApi({}).api, "/m/botmsg/new");
    await pick(user, "bare");
    await user.type(textbox("Text"), "Hello");
    expect(button("Send to #bare").disabled).toBe(false);
    await user.type(textbox("Title"), "T");
    // At the channel, and by the button.
    expect(screen.getAllByText("Missing: Embed Links.")).toHaveLength(2);
    expect(button("Send to #bare").disabled).toBe(true);
    await pick(user, "news");
    expect(screen.queryByText("Missing: Embed Links.")).toBeNull();
    expect(button("Send to #news").disabled).toBe(false);
  });

  it("keeps the form when Discord refuses it", async () => {
    const { api } = botmsgApi({}, () =>
      refusal(["channelId", "Missing: Send Messages."], ["content", "Too long."]),
    );
    const { user, router } = render(api, "/m/botmsg/new");
    await pick(user, "rules");
    await user.type(textbox("Text"), "Hello");
    await user.click(button("Send to #rules"));
    await screen.findByText("Missing: Send Messages.");
    screen.getByText("Too long.");
    expect(textbox("Text").value).toBe("Hello");
    expect(router.state.location.pathname).toBe("/m/botmsg/new");
  });

  it("shows how it will look, its channels named", async () => {
    const { user } = render(botmsgApi({}).api, "/m/botmsg/new");
    await user.type(await screen.findByRole("textbox", { name: "Text" }), `See <#${news}>`);
    await waitFor(() =>
      expect(screen.getByRole("region", { name: "Preview" }).textContent).toContain("See #news"),
    );
  });
});

describe("a sent message", () => {
  it("says when and by whom it was sent and edited, with its link", async () => {
    render(botmsgApi({ [one]: message() }).api, page);
    const link = await screen.findByRole("link", { name: "Jump" });
    expect(link.getAttribute("href")).toBe(message().url);
    expect(link.closest("dd")?.textContent).toContain("sora");
    expect(screen.getByText("Edited").nextElementSibling?.textContent).toContain("Rowan");
  });

  it("without an edit names none", async () => {
    render(botmsgApi({ [one]: message({ editedAt: null, editedBy: null }) }).api, page);
    await screen.findByRole("link", { name: "Jump" });
    expect(screen.queryByText("Edited")).toBeNull();
  });

  it("is copied as it stands in the form into a new one, with no channel", async () => {
    const { api, sent } = botmsgApi({ [one]: message() }, () => message());
    const { user, router } = render(api, page);
    await user.type(await screen.findByRole("textbox", { name: "Title" }), "!");
    await user.click(button("Copy"));
    await screen.findByRole("heading", { level: 1, name: "New message" });
    expect(router.state.location.pathname).toBe("/m/botmsg/new");
    expect(textbox("Title").value).toBe("Read first!");
    expect(button("Send").disabled).toBe(true);
    await pick(user, "news");
    await user.click(button("Send to #news"));
    await waitFor(() => expect(sent).toHaveLength(1));
    const body = sent[0]?.body as SendMessage;
    expect(body).toMatchObject({
      channelId: news,
      pingRoleId: null,
      message: {
        content: "",
        embed: { title: "Read first!", description: "Be kind", color: 0x5865f2 },
      },
    });
    expect(body.id).not.toBe(uuid.replaceAll("-", ""));
  });

  it("deleted in Discord keeps what was typed, to copy", async () => {
    const gets: Record<string, unknown> = { [one]: message() };
    const { user, queryClient } = render(botmsgApi(gets).api, page);
    await user.type(await screen.findByRole("textbox", { name: "Title" }), "!");
    gets[one] = apiError(404, "not_found");
    await refetched(queryClient);
    await screen.findByText("Deleted in Discord.");
    expect(screen.queryByRole("button", { name: "Delete" })).toBeNull();
    await user.click(button("Copy"));
    await screen.findByRole("heading", { level: 1, name: "New message" });
    expect(textbox("Title").value).toBe("Read first!");
  });

  it("whose save has no answer says so and keeps the text", async () => {
    const says = "No answer from Discord.";
    const { api } = botmsgApi({ [one]: message() }, () => apiError(502, "discord_no_answer", says));
    const { user } = render(api, page);
    await user.type(await screen.findByRole("textbox", { name: "Title" }), "!");
    await user.click(button("Save"));
    await screen.findByText(says);
    expect(textbox("Title").value).toBe("Read first!");
  });
});

describe("a ping", () => {
  const pickRole = async (user: User, name: string) => {
    await user.click(await screen.findByRole("button", { name: /^Ping/ }));
    await user.click(await screen.findByRole("option", { name }));
  };
  const dialog = (name = "Ping @readers in #rules?") => screen.findByRole("alertdialog", { name });
  const press = async (user: User, name: string, title?: string) =>
    user.click(within(await dialog(title)).getByRole("button", { name }));
  const closed = () => waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  /** A new message that pings readers in rules. */
  async function pinging(answer: Parameters<typeof botmsgApi>[1]) {
    const { api, sent } = botmsgApi({ [one]: message() }, answer);
    const app = render(api, "/m/botmsg/new");
    await pick(app.user, "rules");
    await pickRole(app.user, "readers");
    await app.user.type(textbox("Text"), "Hello");
    return { ...app, sent };
  }

  it("is asked about first, and sent once", async () => {
    const { user, sent } = await pinging(() => deferred<unknown>().promise);
    expect(screen.getByRole("region", { name: "Preview" }).textContent).toContain("@readers");
    await user.click(button("Send to #rules"));
    await press(user, "Cancel");
    await closed();
    expect(sent).toEqual([]);
    expect(textbox("Text").value).toBe("Hello");
    await user.click(button("Send to #rules"));
    const confirm = within(await dialog()).getByRole("button", { name: "Send" });
    act(() => {
      confirm.click();
      confirm.click();
    });
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]?.body).toMatchObject({ pingRoleId: readers, message: { content: "Hello" } });
  });

  it("is asked about for Enter in a field too", async () => {
    const { user, sent } = await pinging(() => message());
    await user.type(textbox("Title"), "T{Enter}");
    await dialog();
    expect(sent).toEqual([]);
  });

  it("is asked about when the page is left with Save", async () => {
    const { user, sent, router } = await pinging(() => message());
    await user.click(within(screen.getByRole("main")).getByRole("link", { name: "Bot messages" }));
    await press(user, "Save", "Unsaved changes");
    await dialog();
    expect(sent).toEqual([]);
    await press(user, "Send");
    await waitFor(() => expect(router.state.location.pathname).toBe("/m/botmsg/sent"));
    expect(sent).toHaveLength(1);
  });

  it("is asked about again after a lost answer and a changed text", async () => {
    const refused = new ApiError(409, {
      code: "already_sent",
      message: "Already sent to #rules.",
      fields: [],
      data: { id: uuid },
    });
    const answers: unknown[] = [apiError(0, CodeNetwork, ""), refused, message()];
    const { user, sent } = await pinging(() => answers.shift());
    await user.click(button("Send to #rules"));
    await press(user, "Send");
    await screen.findByText("Server unreachable");
    await user.type(textbox("Text"), " all");
    await user.click(button("Send to #rules"));
    await dialog();
    expect(sent).toHaveLength(1);
    await press(user, "Send");
    await screen.findByText("Already sent to #rules.");
    // Now it would be a second message with a second ping.
    await user.click(button("Send to #rules"));
    await dialog();
    expect(sent).toHaveLength(2);
    await press(user, "Cancel");
    await closed();
    expect(sent).toHaveLength(2);
    await user.click(button("Send to #rules"));
    await press(user, "Send");
    await waitFor(() => expect(sent).toHaveLength(3));
  });

  it("offers the roles the viewer may ping in the channel, never @everyone", async () => {
    const { user } = render(botmsgApi({}).api, "/m/botmsg/new");
    const offered = async () => {
      await user.click(await screen.findByRole("button", { name: /^Ping/ }));
      await screen.findByRole("option", { name: "readers" });
      const names = screen.getAllByRole("option").map((o) => o.textContent);
      await user.keyboard("{Escape}");
      return names;
    };
    expect((await screen.findByRole("button", { name: /^Ping/ })).textContent).toBe("No role");
    await pick(user, "news");
    expect(await offered()).toEqual(["readers"]);
    await pick(user, "rules");
    expect(await offered()).toEqual(["helpers", "readers"]);
  });

  it("says why it can't be sent, at the field and by the button", async () => {
    const { user } = render(botmsgApi({}).api, "/m/botmsg/new");
    await pick(user, "rules");
    await pickRole(user, "helpers");
    await user.type(textbox("Text"), "Hello");
    expect(button("Send to #rules").disabled).toBe(false);
    await pick(user, "news");
    expect(screen.getAllByText("You can't ping this role here.")).toHaveLength(2);
    expect(button("Send to #news").disabled).toBe(true);
    await pick(user, "bare");
    expect(screen.getAllByText("Missing: Mention Everyone.")).toHaveLength(2);
    expect(button("Send to #bare").disabled).toBe(true);
    await user.click(button("Clear Ping"));
    expect(button("Send to #bare").disabled).toBe(false);
  });

  it("shows on the sent message, and Copy leaves it out", async () => {
    const pinged = message({ ping: { roleId: readers, name: "readers" } });
    const { api, sent } = botmsgApi({ [one]: pinged }, () => pinged);
    const { user } = render(api, page);
    await screen.findByText("Pinged @readers");
    expect(screen.queryByRole("button", { name: /^Ping/ })).toBeNull();
    // An edit pings nobody, so nothing is asked.
    await user.type(textbox("Title"), "!");
    await user.click(button("Copy"));
    await screen.findByRole("heading", { level: 1, name: "New message" });
    expect(screen.getByRole("button", { name: /^Ping/ }).textContent).toBe("No role");
    await pick(user, "news");
    await user.click(button("Send to #news"));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]?.body).toMatchObject({ pingRoleId: null });
  });

  it("is asked about before a message that isn't confirmed is sent if missing", async () => {
    const ping = { roleId: readers, name: "readers" };
    const { api, sent } = botmsgApi({ [one]: message({ confirmed: false, url: "", ping }) }, () =>
      message({ ping, updatedAt: "2026-12-14T00:00:00Z" }),
    );
    const { user } = render(api, page);
    await user.click(await screen.findByRole("button", { name: "Send if missing" }));
    await dialog();
    expect(screen.queryByText("Pinged @readers")).toBeNull();
    expect(sent).toEqual([]);
    await press(user, "Send");
    await screen.findByText("Pinged @readers");
    expect(sent).toEqual([{ method: "POST", path: `${one}/send`, body: { pingRoleId: readers } }]);
  });
});

/** The form can be read only: Copy and Delete stay. */
function expectSealed() {
  expect(textbox("Title").matches(":disabled")).toBe(true);
  expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
  expect(screen.queryByRole("link", { name: "Cancel" })).toBeNull();
  expect(button("Copy").matches(":disabled")).toBe(false);
  expect(button("Delete").matches(":disabled")).toBe(false);
}

describe("a message that isn't confirmed", () => {
  const unsure = (): Message =>
    message({ confirmed: false, url: "", editedAt: null, editedBy: null });

  it("is sent again, once", async () => {
    const answer = deferred<unknown>();
    const { api, sent } = botmsgApi({ [one]: unsure() }, () => answer.promise);
    const { user } = render(api, page);
    await screen.findByText("Not confirmed");
    screen.getByText("It may have been posted.");
    expectSealed();
    await user.click(button("Send if missing"));
    await waitFor(() => expect(button("Send if missing").disabled).toBe(true));
    answer.resolve(message({ updatedAt: "2026-12-14T00:00:00Z" }));
    await waitFor(() => expect(screen.queryByText("Not confirmed")).toBeNull());
    expect(sent).toEqual([{ method: "POST", path: `${one}/send`, body: { pingRoleId: null } }]);
    expect(button("Save")).toBeDefined();
    expect(textbox("Title").matches(":disabled")).toBe(false);
  });

  it("says why it can't be sent again", async () => {
    const refused = new ApiError(422, {
      code: "validation",
      message: "Missing: Send Messages.",
      fields: [{ field: "channelId", code: "x", message: "Missing: Send Messages." }],
    });
    const { user } = render(botmsgApi({ [one]: unsure() }, () => refused).api, page);
    await user.click(await screen.findByRole("button", { name: "Send if missing" }));
    await screen.findByText("Missing: Send Messages.");
    expect(button("Send if missing").disabled).toBe(false);
  });
});

describe("a message of a deleted channel", () => {
  it.each([true, false])("can be copied and deleted (confirmed: %s)", async (confirmed) => {
    const gone = message({ channel: "", url: "", confirmed });
    const { user } = render(botmsgApi({ [one]: gone }).api, page);
    await screen.findByRole("heading", { level: 1, name: "Deleted channel" });
    expectSealed();
    expect(screen.queryByRole("button", { name: "Send if missing" })).toBeNull();
    expect(screen.queryByRole("link", { name: "Jump" })).toBeNull();
    await user.click(button("Delete"));
    const dialog = await screen.findByRole("alertdialog", { name: "Delete message?" });
    expect(within(dialog).getByRole("button", { name: "Delete" })).toBeDefined();
  });
});
