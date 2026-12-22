import { describe, expect, it } from "vitest";
import { pollMs } from "@/app/query";
import { post } from "./fixtures";
import {
  channelName,
  type Draft,
  draftOf,
  draftOk,
  emptyDraft,
  enabledPath,
  inputOf,
  pollFor,
  stickyPath,
} from "./model";

describe("sticky model", () => {
  it("builds a sticky's paths", () => {
    expect(stickyPath("5")).toBe("/api/m/sticky/stickies/5");
    expect(enabledPath("5")).toBe("/api/m/sticky/stickies/5/enabled");
  });

  it("sends the body its type names, trimmed", () => {
    const d: Draft = { ...emptyDraft, content: "hi", embed: { title: "t", url: "" }, quiet: " 5s" };
    expect(inputOf(d)).toEqual({
      kind: "embed",
      content: "",
      embed: { title: "t" },
      quiet: "5s",
      every: 10,
      enabled: true,
    });
    const text = inputOf({ ...d, kind: "text" });
    expect(text.content).toBe("hi");
    expect(text).not.toHaveProperty("embed");
    expect(draftOf(text).embed).toEqual({});
  });

  it.each<[string, Partial<Draft>, boolean]>([
    ["an empty embed", {}, false],
    ["an embed", { embed: { title: "t" } }, true],
    ["a long title", { embed: { title: "x".repeat(257) } }, false],
    ["a blank text", { kind: "text", content: " \n", embed: { title: "t" } }, false],
    ["a text", { kind: "text", content: "x".repeat(2000) }, true],
    ["a long text", { kind: "text", content: "x".repeat(2001) }, false],
    ["no quiet time", { embed: { title: "t" }, quiet: " " }, false],
    ["no message count", { embed: { title: "t" }, every: Number.NaN }, false],
    ["message count 0", { embed: { title: "t" }, every: 0 }, false],
    ["message count 101", { embed: { title: "t" }, every: 101 }, false],
  ])("checks %s", (_, over, want) => {
    expect(draftOk({ ...emptyDraft, ...over })).toBe(want);
  });

  it("names a channel, a deleted one too", () => {
    expect(channelName(post())).toBe("#rules");
    expect(channelName(post({ channel: "" }))).toBe("Deleted channel");
  });

  it("asks again sooner while the bot is at work", () => {
    expect(pollFor([post(), post({ state: "failed" })])).toBe(pollMs);
    expect(pollFor([post(), post({ state: "pending" })])).toBe(3000);
  });
});
