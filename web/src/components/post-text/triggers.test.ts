import { describe, expect, it } from "vitest";
import { findFinished, findTrigger, opens, type TriggerKind } from "./triggers";

/** What opens a list in `text`, whose caret is the "|": the kind's character and what follows it. */
function opened(text: string, kinds: readonly TriggerKind[] = ["emoji"]): string | null {
  const caret = text.indexOf("|");
  const all = text.replace("|", "");
  const t = findTrigger(all, caret, kinds);
  return t !== null && opens(t) ? all.slice(t.from, t.to) : null;
}

describe("the emoji trigger", () => {
  it.each([
    [":sm|", ":sm"],
    ["hi :sm|", ":sm"],
    ["hi (:sm|)", ":sm"],
    ["one :sm| two", ":sm"],
    ["line\n:+1|", ":+1"],
    ["😀:sm|", ":sm"],
    ["<:wave:123>:sm|", ":sm"],
    ["`code` :sm|", ":sm"],
    ["```\ncode\n``` :sm|", ":sm"],
    ["https://example.com :sm|", ":sm"],
  ])("opens in %s", (text, want) => {
    expect(opened(text)).toBe(want);
  });

  it.each([
    ["one letter", ":s|"],
    ["nothing after it", "hi :|"],
    ["a word before it", "word:sm|"],
    ["a time", "at 12:30|"],
    ["a second colon", "std::sm|"],
    ["an escaped one", "\\:sm|"],
    ["a server emoji being typed", "<:wav|"],
    ["the name of a server emoji", "<:wa|ve:123>"],
    ["the ID of a server emoji", "<:wave:12|3>"],
    ["an animated one", "<a:wa|ve:123>"],
    ["a link", "https://example.com/:sm|"],
    ["a link's port", "http://localhost:80|80/"],
    ["a code span", "`a :sm| b`"],
    ["a code span still open", "`a :sm|"],
    ["a code block", "```\na\n:sm|\n```"],
    ["a code block still open", "```js\n:sm|"],
    ["a space after it", ":sm |"],
    ["a finished name", ":smile:|"],
  ])("stays closed in %s", (_, text) => {
    expect(opened(text)).toBeNull();
  });

  it("isn't looked for where it isn't offered", () => {
    expect(opened(":sm|", [])).toBeNull();
  });
});

describe("a finished name", () => {
  const finished = (text: string) => findFinished(text, text.length)?.name ?? null;

  it("is read right behind its second colon", () => {
    expect(finished("hi :smile:")).toBe("smile");
    expect(finished(":+1:")).toBe("+1");
    expect(finished(":x:")).toBe("x");
  });

  it.each([
    "a:smile:",
    "12:30:",
    "<:wave:",
    "`:smile:",
    "https://example.com/:smile:",
    "\\:smile:",
  ])("isn't one in %s", (text) => {
    expect(finished(text)).toBeNull();
  });
});
