import { screen } from "@testing-library/react";
import { describe, it, vi } from "vitest";
import { fullTime } from "@/app/list";
import { relativeTime } from "@/app/strings";
import { renderApp } from "@/test/app";
import { expectNoEnglish, pseudo, renderedTexts } from "@/test/pseudo";
import {
  botmsgApi,
  editedAt,
  list,
  message,
  one,
  page,
  readers,
  row,
  sentAt,
  sentMessages,
} from "./fixtures";
import { section } from "./routes";

const now = Date.parse("2026-12-13T18:00:00Z");

// Data shown as it comes: the server's section title, names, the message's own text, times.
const values = [
  "Helper", // the bot
  "Bot messages",
  "Rowan",
  "sora",
  "Read first",
  "Be kind",
  "#rules",
  "@readers",
  "readers",
  relativeTime(sentAt, now),
  relativeTime(editedAt, now),
  fullTime(sentAt),
  fullTime(editedAt),
];

function render(path: string, over: Parameters<typeof message>[0] = {}) {
  const { api } = botmsgApi({
    [list]: sentMessages(row(), row({ id: "2", confirmed: false }), row({ id: "3", channel: "" })),
    [one]: message(over),
  });
  return renderApp(api, { path, sections: [section] });
}

describe("bot messages in en-XA", () => {
  it("leaves no English in the list", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now });
    render("/m/botmsg");
    await screen.findByText(pseudo("Not confirmed"));
    expectNoEnglish(renderedTexts(), values);
  });

  it.each([
    ["a sent message", { ping: { roleId: readers, name: "readers" } }, "#rules"],
    ["one not confirmed", { confirmed: false, url: "" }, "#rules"],
    ["one of a deleted channel", { channel: "", url: "" }, pseudo("Deleted channel")],
  ])("leaves no English on the page of %s and its delete dialog", async (_, over, title) => {
    vi.useFakeTimers({ shouldAdvanceTime: true, now });
    const { user } = render(page, over);
    await screen.findByRole("heading", { name: title, level: 1 });
    expectNoEnglish(renderedTexts(), values);
    await user.click(screen.getByRole("button", { name: pseudo("Delete") }));
    await screen.findByRole("alertdialog");
    expectNoEnglish(renderedTexts(), values);
  });

  it("leaves no English in the new message form", async () => {
    render("/m/botmsg/new");
    await screen.findByRole("heading", { name: pseudo("New message"), level: 1 });
    expectNoEnglish(renderedTexts(), values);
  });
});
