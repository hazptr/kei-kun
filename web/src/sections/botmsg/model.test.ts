import { describe, expect, it } from "vitest";
import { bare, channels, rules, uuid } from "./fixtures";
import {
  channelName,
  type Draft,
  draftOf,
  draftOk,
  inputOf,
  isMessageId,
  messagePath,
  missingIn,
  sendPath,
} from "./model";

const empty: Draft = { content: "", embed: {} };

describe("bot message model", () => {
  it("builds a message's paths", () => {
    expect(messagePath("5")).toBe("/api/m/botmsg/messages/5");
    expect(sendPath("5")).toBe("/api/m/botmsg/messages/5/send");
  });

  it.each([
    [uuid, true],
    [uuid.replaceAll("-", ""), false],
    [uuid.toUpperCase(), false],
    [`${uuid}0`, false],
    ["sent", false],
    ["", false],
  ])("knows whether %j is an ID", (id, want) => {
    expect(isMessageId(id)).toBe(want);
  });

  it("sends what is there, the text as typed", () => {
    expect(inputOf({ content: " hi\n", embed: { title: " ", url: "" } })).toEqual({
      content: " hi\n",
    });
    expect(inputOf({ content: " \n", embed: { title: "t", url: "" } })).toEqual({
      content: "",
      embed: { title: "t" },
    });
    expect(draftOf({ content: "hi" })).toEqual({ content: "hi", embed: {} });
  });

  it.each<[string, Partial<Draft>, boolean]>([
    ["nothing", {}, false],
    ["a blank text", { content: " \n" }, false],
    ["a color alone", { embed: { color: 1 } }, false],
    ["a text", { content: "x".repeat(2000) }, true],
    ["a long text", { content: "x".repeat(2001), embed: { title: "t" } }, false],
    ["an embed", { embed: { title: "t" } }, true],
    ["a long title", { content: "hi", embed: { title: "x".repeat(257) } }, false],
    ["both", { content: "hi", embed: { title: "t" } }, true],
  ])("checks %s", (_, over, want) => {
    expect(draftOk({ ...empty, ...over })).toBe(want);
  });

  it("names what the bot lacks, for an embed only with one", () => {
    const embed: Draft = { ...empty, embed: { title: "t" } };
    expect(missingIn(channels, bare, { ...empty, content: "hi" })).toEqual([]);
    expect(missingIn(channels, bare, embed)).toEqual(["Embed Links"]);
    expect(missingIn(channels, rules, embed)).toEqual([]);
    expect(missingIn(channels, null, embed)).toEqual([]);
    expect(missingIn(undefined, bare, embed)).toEqual([]);
  });

  it("names a channel, a deleted one too", () => {
    expect(channelName({ channel: "rules" })).toBe("#rules");
    expect(channelName({ channel: "" })).toBe("Deleted channel");
  });
});
