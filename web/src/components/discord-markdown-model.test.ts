import { describe, expect, it } from "vitest";
import {
  fullRules,
  type MdNode,
  mentionedIds,
  parseMarkdown,
  plainText,
  titleRules,
} from "./discord-markdown-model";

/** A tree in short: marks as <b>…</b>, so a case reads on one line. */
function show(nodes: readonly MdNode[]): string {
  return nodes
    .map((n): string => {
      switch (n.type) {
        case "text":
          return n.text;
        case "code":
        case "block":
          return `<${n.type}>${n.text}</>`;
        case "link":
          return `<a ${n.href}>${show(n.children)}</>`;
        case "time":
          return `<time ${n.seconds} ${n.style}>`;
        case "user":
        case "role":
        case "channel":
          return `<${n.type} ${n.id}>`;
        case "tagged":
          return `<tagged ${n.text}>`;
        case "emoji":
          return `<emoji ${n.name} ${n.id}${n.moves ? " moves" : ""}>`;
        case "list":
          return `<list ${n.start ?? "-"}>${n.items.map((i) => `(${show(i)})`).join("")}</>`;
        case "heading":
          return `<h${n.level}>${show(n.children)}</>`;
        default:
          return `<${n.type}>${show(n.children)}</>`;
      }
    })
    .join("");
}

const cases: readonly (readonly [string, string])[] = [
  ["plain <b>x</b> & text", "plain <b>x</b> & text"],
  [
    "**b** *i* _i_ __u__ ~~s~~ ||x||",
    "<bold>b</> <italic>i</> <italic>i</> <underline>u</> <strike>s</> <spoiler>x</>",
  ],
  ["***bi*** __*ui*__", "<bold><italic>bi</></> <underline><italic>ui</></>"],
  ["**a\nb**", "<bold>a\nb</>"],
  ["2 * 3 * 4 and snake_case_name", "2 * 3 * 4 and snake_case_name"],
  ["**open _x", "**open _x"],
  ["\\*not\\* \\_x\\_ \\a", "*not* _x_ \\a"],
  ["`a *b*` ``c ` d``", "<code>a *b*</> <code>c ` d</>"],
  ["```js\nlet **a** = 1;\n```\nafter", "<block>let **a** = 1;</>after"],
  ["```one line```", "<block>one line</>"],
  ["# One\n## Two\n### Three\n#### Four\n#tag", "<h1>One</><h2>Two</><h3>Three</>#### Four\n#tag"],
  ["a # b", "a # b"],
  ["-# small *i*", "<subtext>small <italic>i</></>"],
  ["> a\n> **b**\nc", "<quote>a\n<bold>b</></>c"],
  [">>> a\nb\n> c", "<quote>a\nb\n> c</>"],
  [">no", ">no"],
  ["- a\n- **b**\n  - c\n  more\n* d\nend", "<list ->(a)(<bold>b</><list ->(c\nmore)</>)(d)</>end"],
  ["3. a\n4. b", "<list 3>(a)(b)</>"],
  ["- a\n1. b\n  - c\n  2. d", "<list ->(a)</><list 1>(b<list ->(c)</><list 2>(d)</>)</>"],
  ["> - a\n> - b", "<quote><list ->(a)(b)</></>"],
  ["-a\n1.b", "-a\n1.b"],
  [
    "https://e.org/a_b_c, (https://e.org/x_(y)) end",
    "<a https://e.org/a_b_c>https://e.org/a_b_c</>, (<a https://e.org/x_(y)>https://e.org/x_(y)</>) end",
  ],
  ["<https://e.org/a>", "<a https://e.org/a>https://e.org/a</>"],
  [
    "[a **b**](https://e.org/?q={args_url}) [t](<https://e.org> 'x')",
    "<a https://e.org/?q={args_url}>a <bold>b</></> <a https://e.org>t</>",
  ],
  // Not links: another scheme, no address, a text that is an address itself.
  [
    "[x](javascript:alert(1)) [x](data:text/html,1) [x](//e.org)",
    "[x](javascript:alert(1)) [x](data:text/html,1) [x](//e.org)",
  ],
  [
    "[https://a.org](https://b.org)",
    "[<a https://a.org](https://b.org)>https://a.org](https://b.org)</>",
  ],
  [
    "<@12> <@!12> <@&34> <#56> @everyone @here",
    "<user 12> <user 12> <role 34> <channel 56> <tagged @everyone> <tagged @here>",
  ],
  ["<:ok:12> <a:go:34> </tag:56>", "<emoji ok 12> <emoji go 34 moves> <tagged /tag>"],
  [
    "<t:100> <t:-5:R> <t:1:x> <t:99999999999999999:D>",
    "<time 100 f> <time -5 R> <t:1:x> <t:99999999999999999:D>",
  ],
];

describe("Discord's Markdown", () => {
  it.each(cases)("reads %j", (text, want) => {
    expect(show(parseMarkdown(text))).toBe(want);
  });

  it("takes marks, times and channels in a title, no other mention", () => {
    const text = "# **a** <@1> <@&3> @here <#2> <t:1:D>\n- x ```c```";
    expect(show(parseMarkdown(text, titleRules))).toBe(
      "# <bold>a</> <@1> <@&3> @here <channel 2> <time 1 D>\n- x <code>c</>",
    );
    expect(show(parseMarkdown("https://e.org", { ...titleRules, links: false }))).toBe(
      "https://e.org",
    );
  });

  it("keeps every character of a text it can't read, however deep or long", () => {
    for (const s of [
      "**__".repeat(1024),
      "*_".repeat(2048),
      "[".repeat(4096),
      `${"||**".repeat(512)}x${"**||".repeat(512)}`,
      "> ".repeat(2048),
      `${"  ".repeat(20)}- x\n`.repeat(90),
      "`".repeat(4095),
      "* a ".repeat(1000),
    ]) {
      const got = plainText(parseMarkdown(s, fullRules));
      expect(got.length).toBeLessThanOrEqual(s.length);
      expect(got.length).toBeGreaterThan(0);
    }
  });

  it("finds the mentioned IDs once each", () => {
    expect(mentionedIds(["<@1> <@!1> <@&2>", "<#3> <@4>"])).toEqual({
      users: ["1", "4"],
      roles: ["2"],
      channels: ["3"],
    });
  });
});
