import { describe, expect, it } from "vitest";
import { type DiffPart, diffWords, maxDiffChars, tokenize } from "./diff";

/** The before text the parts give back (same and del), and the after text (same and add). */
function sides(parts: readonly DiffPart[]): [string, string] {
  const before = parts
    .filter((p) => p.op !== "add")
    .map((p) => p.text)
    .join("");
  const after = parts
    .filter((p) => p.op !== "del")
    .map((p) => p.text)
    .join("");
  return [before, after];
}

describe("tokenize", () => {
  it("splits words, whitespace and punctuation", () => {
    expect(tokenize("Meet at 8, ok?\n")).toEqual([
      "Meet",
      " ",
      "at",
      " ",
      "8",
      ",",
      " ",
      "ok",
      "?",
      "\n",
    ]);
  });

  it("keeps emoji whole: ZWJ sequences, skin tones, flags", () => {
    expect(tokenize("👨‍👩‍👧 🇩🇪👍🏽!")).toEqual(["👨‍👩‍👧", " ", "🇩🇪", "👍🏽", "!"]);
  });

  it("keeps accented and non-Latin words whole", () => {
    expect(tokenize("café 東京 naïve")).toEqual(["café", " ", "東京", " ", "naïve"]);
  });
});

describe("diffWords", () => {
  it("marks a changed word as removed and added", () => {
    expect(diffWords("Meet at 8 tonight", "Meet at 9 tonight")).toEqual([
      { op: "same", text: "Meet at " },
      { op: "del", text: "8" },
      { op: "add", text: "9" },
      { op: "same", text: " tonight" },
    ]);
  });

  it("marks inserted and deleted words", () => {
    expect(diffWords("the crash happens", "the crash only happens")).toEqual([
      { op: "same", text: "the crash " },
      { op: "add", text: "only " },
      { op: "same", text: "happens" },
    ]);
    expect(diffWords("a b c", "a c")).toEqual([
      { op: "same", text: "a " },
      { op: "del", text: "b " },
      { op: "same", text: "c" },
    ]);
  });

  it("treats punctuation apart from its word", () => {
    expect(diffWords("finals, bring", "finals! bring")).toEqual([
      { op: "same", text: "finals" },
      { op: "del", text: "," },
      { op: "add", text: "!" },
      { op: "same", text: " bring" },
    ]);
  });

  it("changes an emoji whole", () => {
    expect(diffWords("family 👨‍👩‍👧", "family 👨‍👩‍👦")).toEqual([
      { op: "same", text: "family " },
      { op: "del", text: "👨‍👩‍👧" },
      { op: "add", text: "👨‍👩‍👦" },
    ]);
    expect(diffWords("🇩🇪", "🇩🇰")).toEqual([
      { op: "del", text: "🇩🇪" },
      { op: "add", text: "🇩🇰" },
    ]);
    expect(diffWords("ok 👍🏽", "ok 👍🏿")).toEqual([
      { op: "same", text: "ok " },
      { op: "del", text: "👍🏽" },
      { op: "add", text: "👍🏿" },
    ]);
  });

  it("diffs Japanese by word", () => {
    expect(diffWords("今日は雨です", "今日は晴れです")).toEqual([
      { op: "same", text: "今日は" },
      { op: "del", text: "雨" },
      { op: "add", text: "晴れ" },
      { op: "same", text: "です" },
    ]);
  });

  it("handles empty sides", () => {
    expect(diffWords("", "new text")).toEqual([{ op: "add", text: "new text" }]);
    expect(diffWords("old text", "")).toEqual([{ op: "del", text: "old text" }]);
    expect(diffWords("", "")).toEqual([]);
  });

  it("gives back both texts exactly", () => {
    const pairs: [string, string][] = [
      [
        "Meet at 8 tonight for the tournament, bring your own controller",
        "Meet at 9 tonight for the finals, bring your own controller and snacks",
      ],
      ["one two three four five", "five four three two one"],
      ["line one\nline two\n\nline three", "line one\nline 2\nline three\n"],
      ["x".repeat(50), "y".repeat(50)],
    ];
    for (const [a, b] of pairs) {
      const parts = diffWords(a, b);
      expect(parts).not.toBeNull();
      expect(sides(parts ?? [])).toEqual([a, b]);
    }
  });

  it("finds a shortest script", () => {
    const parts = diffWords("a b c d e", "a x c d y") ?? [];
    expect(parts.filter((p) => p.op !== "same").map((p) => `${p.op}:${p.text}`)).toEqual([
      "del:b",
      "add:x",
      "del:e",
      "add:y",
    ]);
  });

  it("shows a text changed past the edit bound as removed and added whole", () => {
    const a = Array.from({ length: 600 }, (_, i) => `a${i}`).join(" ");
    const b = Array.from({ length: 600 }, (_, i) => `b${i}`).join(" ");
    const parts = diffWords(`start ${a} end`, `start ${b} end`) ?? [];
    expect(parts.map((p) => p.op)).toEqual(["same", "del", "add", "same"]);
    expect(sides(parts)).toEqual([`start ${a} end`, `start ${b} end`]);
  });

  it("refuses a side over the cap", () => {
    const long = "w ".repeat(maxDiffChars / 2 + 1);
    expect(diffWords(long, "short")).toBeNull();
    expect(diffWords("short", long)).toBeNull();
    expect(diffWords("w".repeat(maxDiffChars), "w")).not.toBeNull();
  });
});
