// Discord's Markdown as a tree, for the previews (discord-markdown.tsx). It reads what Discord's
// client reads: the marks, and at a line's start headings, subtext, quotes and lists. Every node
// holds plain text or nodes, never HTML, and a link only an http(s) address.

export type Mark = "bold" | "italic" | "underline" | "strike" | "spoiler";

export type TimeStyle = "t" | "T" | "d" | "D" | "f" | "F" | "R";

export type MdNode =
  | { readonly type: "text"; readonly text: string }
  | { readonly type: Mark; readonly children: readonly MdNode[] }
  | { readonly type: "code"; readonly text: string }
  | { readonly type: "block"; readonly text: string }
  | {
      readonly type: "link";
      readonly href: string;
      /** The text isn't the address. */
      readonly masked: boolean;
      readonly children: readonly MdNode[];
    }
  | { readonly type: "time"; readonly seconds: number; readonly style: TimeStyle }
  | { readonly type: "user" | "role" | "channel"; readonly id: string }
  | { readonly type: "tagged"; readonly text: string }
  | { readonly type: "emoji"; readonly id: string; readonly name: string; readonly moves: boolean }
  | {
      readonly type: "heading";
      readonly level: 1 | 2 | 3;
      readonly children: readonly MdNode[];
    }
  | { readonly type: "subtext"; readonly children: readonly MdNode[] }
  | { readonly type: "quote"; readonly children: readonly MdNode[] }
  | MdList;

export interface MdList {
  readonly type: "list";
  /** The first number; null for a bulleted list. */
  readonly start: number | null;
  readonly items: readonly (readonly MdNode[])[];
}

/** What a text may hold: an embed's title and field names take less (titleRules). */
export interface MdRules {
  /** Headings, subtext, quotes and lists, where the text is at a line's start. */
  readonly lines: boolean;
  readonly codeBlocks: boolean;
  /** User, role and channel mentions, or the channels' alone. */
  readonly mentions: boolean | "channels";
  readonly links: boolean;
}

export const fullRules: MdRules = {
  lines: true,
  codeBlocks: true,
  mentions: true,
  links: true,
};
export const titleRules: MdRules = {
  lines: false,
  codeBlocks: false,
  mentions: "channels",
  links: true,
};

/** How deep marks, quotes and lists nest; deeper ones stay text, so a crafted text stays cheap. */
const maxDepth = 8;

/** A match at a position: its node (or text), and where it ends. */
interface Found {
  readonly node: MdNode;
  readonly end: number;
}

// Every pattern is sticky: it matches at lastIndex only.
const escaped = /\\([^0-9A-Za-z\s])/y;
const codeBlock = /```(?:[\w+\-.#]*\n)?\n*([^\n][\s\S]*?)\n*```/y;
const inlineCode = /(`+)([\s\S]*?[^`])\1(?!`)/y;
const marks: readonly (readonly [Mark, RegExp])[] = [
  ["bold", /\*\*((?:\\[\s\S]|[^\\])+?)\*\*(?!\*)/y],
  ["underline", /__((?:\\[\s\S]|[^\\])+?)__(?!_)/y],
  ["italic", /_((?:__|\\[\s\S]|[^\\_])+?)_\b/y],
  ["italic", /\*(?=\S)((?:\*\*|\\[\s\S]|\s+(?:\\[\s\S]|[^\s*\\]|\*\*)|[^\s*\\])+?)\*(?!\*)/y],
  ["strike", /~~([\s\S]+?)~~(?!_)/y],
  ["spoiler", /\|\|([\s\S]+?)\|\|/y],
];
const mention = /<(@[!&]?|#)(\d{1,20})>/y;
const time = /<t:(-?\d{1,17})(?::([tTdDfFR]))?>/y;
const emoji = /<(a?):(\w{2,32}):(\d{1,20})>/y;
const command = /<(\/[-_\p{L}\p{N}]{1,32}(?: [-_\p{L}\p{N}]{1,32}){0,2}):\d{1,20}>/uy;
const everyone = /@(?:everyone|here)/y;
const wrappedURL = /<(https?:\/\/[^\s<>]+)>/iy;
const bareURL = /https?:\/\/[^\s<]+/iy;
const heading = / *(#{1,3})[^\S\n]+(\S[^\n]*)(?:\n|$)/y;
const subtext = / *-#[^\S\n]+(\S[^\n]*)(?:\n|$)/y;
const restQuote = / *>>> ([\s\S]+)/y;
const quote = /(?: *> [^\n]*(?:\n|$))+/y;
const listItem = /( *)([-*]|\d{1,9}\.) +(\S[^\n]*)(?:\n|$)/y;
const listMore = / +(\S[^\n]*)(?:\n|$)/y;

function at(re: RegExp, s: string, i: number): RegExpExecArray | null {
  re.lastIndex = i;
  return re.exec(s);
}

/** `s` as a tree, by `rules`. */
export function parseMarkdown(s: string, rules: MdRules = fullRules): readonly MdNode[] {
  return parse(s, rules, 0);
}

function parse(s: string, rules: MdRules, depth: number): readonly MdNode[] {
  if (depth >= maxDepth) {
    return s === "" ? [] : [{ type: "text", text: s }];
  }
  const out: MdNode[] = [];
  let text = "";
  const push = (node: MdNode) => {
    if (text !== "") {
      out.push({ type: "text", text });
      text = "";
    }
    out.push(node);
  };
  let i = 0;
  while (i < s.length) {
    const lineStart = i === 0 || s[i - 1] === "\n";
    const found =
      (rules.lines && lineStart ? block(s, i, rules, depth) : null) ?? inline(s, i, rules, depth);
    if (found !== null) {
      push(found.node);
      i = found.end;
      continue;
    }
    const esc = at(escaped, s, i);
    text += esc?.[1] ?? s[i];
    i += esc === null ? 1 : 2;
  }
  if (text !== "") {
    out.push({ type: "text", text });
  }
  return out;
}

/** What starts a line at `i`: a heading, subtext, a quote or a list. */
function block(s: string, i: number, rules: MdRules, depth: number): Found | null {
  const inner = { ...rules, lines: false };
  const h = at(heading, s, i);
  if (h !== null) {
    const level = h[1]?.length === 1 ? 1 : h[1]?.length === 2 ? 2 : 3;
    const children = parse(h[2] ?? "", inner, depth + 1);
    return { node: { type: "heading", level, children }, end: i + h[0].length };
  }
  const sub = at(subtext, s, i);
  if (sub !== null) {
    const children = parse(sub[1] ?? "", inner, depth + 1);
    return { node: { type: "subtext", children }, end: i + sub[0].length };
  }
  // A quote holds no quote: its lines' further ">" are text.
  if (depth === 0) {
    const rest = at(restQuote, s, i);
    if (rest !== null) {
      return { node: { type: "quote", children: parse(rest[1] ?? "", rules, 1) }, end: s.length };
    }
    const q = at(quote, s, i);
    if (q !== null) {
      const body = q[0].replace(/^ *> /gm, "").replace(/\n$/, "");
      return { node: { type: "quote", children: parse(body, rules, 1) }, end: i + q[0].length };
    }
  }
  return list(s, i, rules, depth);
}

interface Item {
  readonly indent: number;
  /** null: a bullet. */
  readonly number: number | null;
  text: string;
}

/** The list starting at `i`: its items, an indented line without a mark going on with the item above. */
function list(s: string, i: number, rules: MdRules, depth: number): Found | null {
  const items: Item[] = [];
  let end = i;
  while (end < s.length) {
    const m = at(listItem, s, end);
    const last = items.at(-1);
    if (m !== null) {
      const n = Number.parseInt(m[2] ?? "", 10);
      const item = {
        indent: m[1]?.length ?? 0,
        number: Number.isNaN(n) ? null : n,
        text: m[3] ?? "",
      };
      const first = items[0];
      if (
        first !== undefined &&
        item.indent <= first.indent &&
        (item.number === null) !== (first.number === null)
      ) {
        break; // another list
      }
      items.push(item);
      end += m[0].length;
      continue;
    }
    const more = last === undefined ? null : at(listMore, s, end);
    if (more === null || last === undefined) {
      break;
    }
    last.text += `\n${more[1] ?? ""}`;
    end += more[0].length;
  }
  const [node] = nest(items, rules, depth);
  return node === undefined ? null : { node, end };
}

/** `items` as lists, the deeper ones after an item as that item's own; bullets after numbers, or the
 * other way round, start another. */
function nest(items: readonly Item[], rules: MdRules, depth: number): MdList[] {
  const inner = { ...rules, lines: false };
  const out: MdList[] = [];
  const base = items[0]?.indent ?? 0;
  let own: (readonly MdNode[])[] = [];
  let bullets: boolean | null = null;
  for (let i = 0; i < items.length; ) {
    let next = i + 1;
    while (depth + 1 < maxDepth && next < items.length && (items[next]?.indent ?? 0) > base) {
      next++;
    }
    const number = items[i]?.number ?? null;
    if (bullets !== (number === null)) {
      bullets = number === null;
      own = [];
      out.push({ type: "list", start: number, items: own });
    }
    const text = parse(items[i]?.text ?? "", inner, depth + 1);
    own.push([...text, ...nest(items.slice(i + 1, next), rules, depth + 1)]);
    i = next;
  }
  return out;
}

/** What starts at `i` within a line. */
function inline(s: string, i: number, rules: MdRules, depth: number): Found | null {
  switch (s[i]) {
    case "`":
      return code(s, i, rules);
    case "*":
    case "_":
    case "~":
    case "|":
      return mark(s, i, rules, depth);
    case "<":
      return angle(s, i, rules);
    case "[":
      return rules.links ? maskedLink(s, i, rules, depth) : null;
    case "h":
    case "H":
      return rules.links ? bareLink(s, i) : null;
    case "@": {
      const m = rules.mentions === true ? at(everyone, s, i) : null;
      return m === null ? null : { node: { type: "tagged", text: m[0] }, end: i + m[0].length };
    }
    default:
      return null;
  }
}

function code(s: string, i: number, rules: MdRules): Found | null {
  const b = rules.codeBlocks ? at(codeBlock, s, i) : null;
  if (b !== null) {
    // The line break after the block is its own.
    const end = i + b[0].length;
    return { node: { type: "block", text: b[1] ?? "" }, end: s[end] === "\n" ? end + 1 : end };
  }
  const m = at(inlineCode, s, i);
  return m === null
    ? null
    : { node: { type: "code", text: (m[2] ?? "").trim() }, end: i + m[0].length };
}

function mark(s: string, i: number, rules: MdRules, depth: number): Found | null {
  for (const [type, re] of marks) {
    const m = at(re, s, i);
    if (m !== null) {
      const children = parse(m[1] ?? "", { ...rules, lines: false }, depth + 1);
      return { node: { type, children }, end: i + m[0].length };
    }
  }
  return null;
}

/** What Discord writes in <…>: a mention, a time, an emoji, a command, a link without a preview. */
function angle(s: string, i: number, rules: MdRules): Found | null {
  const node = angleNode(s, i, rules);
  return node === null ? null : { node, end: s.indexOf(">", i) + 1 };
}

function angleNode(s: string, i: number, rules: MdRules): MdNode | null {
  const m = rules.mentions === false ? null : at(mention, s, i);
  if (m !== null && (rules.mentions === true || m[1] === "#")) {
    const type = m[1] === "#" ? "channel" : m[1] === "@&" ? "role" : "user";
    return { type, id: m[2] ?? "" };
  }
  const tm = at(time, s, i);
  if (tm !== null) {
    const seconds = Number(tm[1]);
    // Past what a date holds, Discord shows the text.
    return Math.abs(seconds) > 8.64e12
      ? null
      : { type: "time", seconds, style: (tm[2] ?? "f") as TimeStyle };
  }
  const e = at(emoji, s, i);
  if (e !== null) {
    return { type: "emoji", moves: e[1] === "a", name: e[2] ?? "", id: e[3] ?? "" };
  }
  const c = rules.mentions === true ? at(command, s, i) : null;
  if (c !== null) {
    return { type: "tagged", text: c[1] ?? "" };
  }
  const u = rules.links ? at(wrappedURL, s, i) : null;
  return u === null ? null : address(u[1] ?? "");
}

/** The link `url` shown as itself. */
function address(url: string): MdNode {
  return { type: "link", href: url, masked: false, children: [{ type: "text", text: url }] };
}

/** An address in the text: closing punctuation and brackets it doesn't open aren't part of it. */
function bareLink(s: string, i: number): Found | null {
  let url = at(bareURL, s, i)?.[0];
  if (url === undefined) {
    return null;
  }
  let open = url.split("(").length - url.split(")").length;
  for (;;) {
    const last = url.at(-1) ?? "";
    if (last === ")" && open < 0) {
      open++;
    } else if (!".,:;\"']".includes(last)) {
      break;
    }
    url = url.slice(0, -1);
  }
  return /^https?:\/\/./i.test(url) ? { node: address(url), end: i + url.length } : null;
}

/** The end of the bracketed text opening at `i`, the index of its closing bracket; -1 without one. */
function closing(s: string, i: number, open: string, close: string): number {
  let depth = 0;
  for (let j = i; j < s.length; j++) {
    if (s[j] === "\\") {
      j++;
    } else if (s[j] === open) {
      depth++;
    } else if (s[j] === close && --depth === 0) {
      return j;
    }
  }
  return -1;
}

/** [text](address), the address perhaps in <…> and followed by a "title". Discord shows one whose
 * text is an address itself as written. */
function maskedLink(s: string, i: number, rules: MdRules, depth: number): Found | null {
  const textEnd = closing(s, i, "[", "]");
  if (textEnd < 0 || s[textEnd + 1] !== "(") {
    return null;
  }
  const end = closing(s, textEnd + 1, "(", ")");
  const label = s.slice(i + 1, textEnd);
  if (end < 0 || label.trim() === "" || /https?:\/\//i.test(label)) {
    return null;
  }
  const target = s.slice(textEnd + 2, end).trim();
  const m = /^(?:<(https?:\/\/[^\s<>]+)>|(https?:\/\/[^\s<>]+))(?:\s+(?:"[^"]*"|'[^']*'))?$/i.exec(
    target,
  );
  const href = m?.[1] ?? m?.[2];
  if (href === undefined) {
    return null;
  }
  const children = parse(label, { ...rules, lines: false, links: false }, depth + 1);
  return { node: { type: "link", href, masked: true, children }, end: end + 1 };
}

/** The text of `nodes` alone. */
export function plainText(nodes: readonly MdNode[]): string {
  return nodes
    .map((n) => {
      if ("text" in n) {
        return n.text;
      }
      if ("children" in n) {
        return plainText(n.children);
      }
      return n.type === "list" ? n.items.map(plainText).join("\n") : "";
    })
    .join("");
}

/** The IDs `texts` mention, each once. */
export function mentionedIds(texts: readonly string[]): {
  readonly users: readonly string[];
  readonly roles: readonly string[];
  readonly channels: readonly string[];
} {
  const ids = { users: new Set<string>(), roles: new Set<string>(), channels: new Set<string>() };
  for (const s of texts) {
    for (const [, kind, id] of s.matchAll(/<(@[!&]?|#)(\d{1,20})>/g)) {
      (kind === "#" ? ids.channels : kind === "@&" ? ids.roles : ids.users).add(id ?? "");
    }
  }
  return { users: [...ids.users], roles: [...ids.roles], channels: [...ids.channels] };
}
