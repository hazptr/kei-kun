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

describe("the role trigger", () => {
  const at = (text: string) => opened(text, ["role"]);

  it.each([
    ["@m|", "@m"],
    ["hi @Mod t|", "@Mod t"],
    ["(@m|)", "@m"],
    ["<@&12>@m|", "@m"],
  ])("opens in %s", (text, want) => {
    expect(at(text)).toBe(want);
  });

  it.each([
    ["nothing after it", "@|"],
    ["an e-mail address", "ana@ex|"],
    ["one with a dot before the @", "a.@ex|"],
    ["a finished mention", "<@&1|2>"],
    ["one being typed", "<@1|"],
    ["a space at the end", "@mod |"],
    ["code", "`@m|`"],
    ["a link", "https://example.com/@m|"],
    ["a line before", "@m\n|"],
  ])("stays closed in %s", (_, text) => {
    expect(at(text)).toBeNull();
  });
});

describe("the channel trigger", () => {
  const at = (text: string) => opened(text, ["channel"]);

  it.each([
    ["#r|", "#r"],
    ["see #read-m|", "#read-m"],
    ["#3d-a|", "#3d-a"],
  ])("opens in %s", (text, want) => {
    expect(at(text)).toBe(want);
  });

  it.each([
    ["nothing after it", "#|"],
    ["an issue's number", "#123|"],
    ["another repository's issue", "example/app#1a|"],
    ["a word", "c#s|"],
    ["a heading", "## a|"],
    ["a finished mention", "<#1|2>"],
    ["code", "`#r|`"],
    ["a link's anchor", "https://example.com/#to|"],
  ])("stays closed in %s", (_, text) => {
    expect(at(text)).toBeNull();
  });
});

describe("the placeholder trigger", () => {
  const at = (text: string) => opened(text, ["fill"]);

  it("opens on the brace alone, within a word and a link", () => {
    expect(at("hi {|")).toBe("{");
    expect(at("a{us|er}")).toBe("{us");
    expect(at("https://example.com/?q={ar|")).toBe("{ar");
  });

  it("stays open while a date's format is typed", () => {
    expect(at("{date:|")).toBe("{date:");
    expect(at("{date:D MM|")).toBe("{date:D MM");
    expect(at("{date:short}|")).toBeNull();
  });

  it.each(["{user}|", "{args:|", "{a b|", "`{us|`", "```js\nx = {|\n```"])(
    "stays closed in %s",
    (text) => {
      expect(at(text)).toBeNull();
    },
  );
});

it("finds the nearest of several triggers", () => {
  const kinds = ["emoji", "role", "channel"] as const;
  expect(opened("@mod :sm|", kinds)).toBe(":sm");
  expect(opened("@mod #ru|", kinds)).toBe("#ru");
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
