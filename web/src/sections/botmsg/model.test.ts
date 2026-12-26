import { describe, expect, it } from "vitest";
import type { Channels } from "@/api/gen/botmsg";
import { bare, channels, helpers, readers, rules, uuid } from "./fixtures";
import {
  channelName,
  channelProblem,
  type Draft,
  draftOf,
  draftOk,
  inputOf,
  isMessageId,
  messagePath,
  pingable,
  pingProblem,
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
    expect(channelProblem(channels, bare, { ...empty, content: "hi" })).toBeUndefined();
    expect(channelProblem(channels, bare, embed)).toBe("Missing: Embed Links.");
    expect(channelProblem(channels, rules, embed)).toBeUndefined();
    expect(channelProblem(channels, null, embed)).toBeUndefined();
    expect(channelProblem(undefined, bare, embed)).toBeUndefined();
  });

  it.each([true, false])("counts the ping to the text (at the limit: %s)", (fits) => {
    const room = 2000 - `<@&${readers}>\n`.length;
    const d = { ...empty, content: "x".repeat(fits ? room : room + 1) };
    expect(draftOk(d, readers)).toBe(fits);
    expect(draftOk(d)).toBe(true);
    expect(draftOk(empty, readers)).toBe(false);
  });

  it.each<[boolean, boolean, boolean, string | undefined]>([
    [true, false, false, undefined],
    [true, false, true, undefined],
    [true, true, false, undefined],
    [true, true, true, undefined],
    [false, false, false, "You can't ping this role here."],
    [false, false, true, "You can't ping this role here."],
    [false, true, false, "Missing: Mention Everyone."],
    [false, true, true, undefined],
  ])("knows a ping: mentionable %s, sender %s, bot %s", (mentionable, sender, bot, want) => {
    const some: Channels = {
      channels: [],
      targets: [
        {
          channelId: rules,
          missing: [],
          missingEmbed: [],
          pings: sender,
          missingPing: bot ? [] : ["Mention Everyone"],
        },
      ],
      roles: [{ id: helpers, name: "helpers", color: 0, mentionable }],
    };
    expect(pingProblem(some, rules, helpers)).toBe(want);
    expect(pingable(some, rules)).toHaveLength(mentionable || sender ? 1 : 0);
    expect(pingProblem(some, rules, "5")).toBe("You can't ping this role here.");
    expect(pingProblem(some, rules, null)).toBeUndefined();
    expect(pingProblem(undefined, rules, helpers)).toBeUndefined();
  });

  it("names a channel, a deleted one too", () => {
    expect(channelName({ channel: "rules" })).toBe("#rules");
    expect(channelName({ channel: "" })).toBe("Deleted channel");
  });
});
