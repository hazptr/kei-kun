import { describe, expect, it } from "vitest";
import tagsGo from "../../../internal/tags/placeholders.go?raw";
import { fillText, patternGroups, responseFills, sentAsWritten, tagFills } from "./fill-ins";

const who = { id: "1", name: "Ann", avatar: "https://cdn.example/a.png", now: 1797156000500 };

describe("a tag's placeholders", () => {
  /** What the bot reads as one (internal/tags/placeholders.go). */
  const bots = new RegExp(
    `^${/placeholder = regexp\.MustCompile\(`(.*)`\)/.exec(tagsGo)?.[1] ?? "unread"}$`,
  );

  it("are those the bot fills, all of them", () => {
    expect(tagFills.map((f) => f.insert).filter((x) => !bots.test(x))).toEqual([]);
    const names = [...bots.source.matchAll(/\|?([a-z]{4,}|args)\b/g)].map((m) => m[1]);
    expect(names).toEqual(["user", "mention", "channel", "avatar", "date", "args", "random"]);
    for (const name of [...names, "args_url"]) {
      expect(tagFills.some((f) => f.insert.startsWith(`{${name}`))).toBe(true);
    }
  });

  it("each read what they put in, their part of it included", () => {
    for (const f of tagFills) {
      expect(sentAsWritten(f.insert, tagFills)).toEqual([]);
      expect(f.insert).toContain(f.theirs ?? "");
    }
    expect(tagFills.map((f) => fillText(f.insert, tagFills, who))).toEqual([
      "Ann",
      "<@1>",
      "{channel}",
      "https://cdn.example/a.png",
      "<t:1797156000:D>",
      "<t:1797156000:d>",
      "<t:1797156000:D>",
      "<t:1797156000:t>",
      "<t:1797156000:F>",
      "2026-12-13",
      "13 December 2026",
      "{args}",
      "text",
      "{args_url}",
      "text",
      "a",
    ]);
  });
});

describe("an auto response's placeholders", () => {
  const inserts = (pattern: string | null) => responseFills(pattern).map((f) => f.insert);

  it("hold a regex's groups by number, to 9, and by name", () => {
    expect(inserts(null)).toEqual(["{user}", "{mention}", "{channel}"]);
    expect(inserts("a(b)(?P<app>c)").slice(3)).toEqual(["{0}", "{1}", "{2}", "{app}"]);
    expect(inserts("(a)".repeat(12)).slice(3)).toHaveLength(10);
  });

  it.each([
    ["(?:a)(?i)(?i:b)", []],
    ["\\(a\\) [(] [^)(] []()] [\\](] [[:alpha:](]", []],
    ["\\Q(a)\\E(b)", [""]],
    ["((?<x>a)|(b))", ["", "x", ""]],
    ["(a", [""]],
  ])("reads the groups of %s", (pattern, want) => {
    expect(patternGroups(pattern)).toEqual(want);
  });
});

describe("what is sent as written", () => {
  it.each([
    ["{user} {usr} {usr}", ["{usr}"]],
    ["{if({args}==x):y}", ["{if({args}==x):y}"]],
    ["{random:a} {random:a|b} {date:x}", ["{random:a}", "{date:x}"]],
    ["{date:time} {date:HH:mm} {date:HH:mm:ss}", ["{date:HH:mm:ss}"]],
    ["{User} {1}", ["{User}", "{1}"]],
    ["https://example.com/{arg}", ["{arg}"]],
    ["{strictlyif(a much longer condition)}", ["{strictlyif(a much lon…}"]],
    // Text, not placeholders.
    ["{ } {} {usr {\n} { a } {:x} \\{", []],
    ["`{usr}` ```js\nif (x) {return}\n```", []],
  ])("in %j", (text, want) => {
    expect(sentAsWritten(text, tagFills)).toEqual(want);
  });
});
