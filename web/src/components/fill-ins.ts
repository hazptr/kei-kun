import { avatarUrl, defaultAvatarUrl } from "@/app/avatar";
import { useNow } from "@/app/clock";
import { useSession } from "@/app/session";
import { t } from "@/app/strings";
import { dateText } from "./date-format";

// The {…} a posted text may hold: each one's description, what a preview shows for it and what a field
// puts in for it. A section's set is a list of these; what the bot fills is in internal/tags/placeholders.go
// and internal/autoresp/render.go. A new one, or another form of one, is one entry here.

/** The member who calls, as a preview takes the viewer for them, and when. */
export interface Caller {
  readonly id: string;
  readonly name: string;
  readonly avatar: string;
  /** Now, in ms. */
  readonly now: number;
}

export interface FillIn {
  /** What choosing it puts in. */
  readonly insert: string;
  /** The part of `insert` that is theirs to write: selected once it is in. */
  readonly theirs?: string;
  /** What it becomes, in a few words. */
  readonly about: () => string;
  /** The texts it fills, whole; `insert` alone without one. */
  readonly token?: Pick<RegExp, "test">;
  /** What a preview shows for `token`; without one, or undefined, it can't know. */
  readonly value?: (token: string, who: Caller) => string | undefined;
  /** `about` in an embed, if another. */
  readonly aboutEmbed?: () => string;
  /** It becomes a mention of one, whose code shows where Discord shows none. */
  readonly mentions?: "member" | "channel";
  /** What changes where no Markdown shows. */
  readonly plain?: Pick<FillIn, "value" | "about">;
  /** Read, but not listed: another says the same, or what it becomes doesn't show there. */
  readonly unlisted?: true;
  /** What it becomes shows as code there. */
  readonly code?: true;
  /** A tag flagged for review sends it as written. */
  readonly later?: true;
}

/** What follows the first colon of `token`. */
const inner = (token: string) => token.slice(token.indexOf(":") + 1, -1);

const user: FillIn = {
  insert: "{user}",
  about: () => t("fill.user"),
  value: (_, who) => escapeMarkdown(who.name),
  plain: { about: () => t("fill.user"), value: (_, who) => who.name },
};
const mention: FillIn = {
  insert: "{mention}",
  about: () => t("fill.mention"),
  // Only a message's own text pings.
  aboutEmbed: () => t("fill.mentionEmbed"),
  mentions: "member",
  value: (_, who) => `<@${who.id}>`,
};
const channel: FillIn = {
  insert: "{channel}",
  about: () => t("fill.channel"),
  mentions: "channel",
};

/** {date} in a format, or alone. */
function date(
  format: string | null,
  about: () => string,
  aboutPlain: () => string = about,
): FillIn {
  const text = (token: string, now: number, plain: boolean) =>
    dateText(token.includes(":") ? inner(token) : "long", now, plain);
  return {
    insert: format === null ? "{date}" : `{date:${format}}`,
    about,
    value: (token, who) => text(token, who.now, false),
    plain: { about: aboutPlain, value: (token, who) => text(token, who.now, true) },
    later: true,
  };
}

/** A pattern as an example of all of them: it reads any. */
function datePattern(format: string): FillIn {
  return {
    ...date(format, () => t("fill.datePattern")),
    theirs: format,
    token: {
      test: (token) =>
        /^\{date:[^{}\n]*\}$/.test(token) && dateText(inner(token), 0, false) !== undefined,
    },
  };
}

/** What a tag fills, in its body and its embed. */
export const tagFills: readonly FillIn[] = [
  user,
  mention,
  channel,
  {
    insert: "{avatar}",
    about: () => t("fill.avatar"),
    value: (_, who) => who.avatar,
  },
  date(
    null,
    () => t("fill.date"),
    () => t("fill.dateUTC"),
  ),
  date(
    "short",
    () => t("fill.dateShort"),
    () => t("fill.dateShortUTC"),
  ),
  { ...date("long", () => t("fill.date")), unlisted: true }, // {date} is the same
  date(
    "time",
    () => t("fill.dateTime"),
    () => t("fill.dateTimeUTC"),
  ),
  date(
    "full",
    () => t("fill.dateFull"),
    () => t("fill.dateFullUTC"),
  ),
  datePattern("YYYY-MM-DD"),
  datePattern("D MMMM YYYY"),
  { insert: "{args}", about: () => t("fill.args") },
  {
    insert: "{args:text}",
    theirs: "text",
    about: () => t("fill.argsOr"),
    token: /^\{args:[^{}\n]*\}$/,
    value: (token) => inner(token).trim(),
    later: true,
  },
  { insert: "{args_url}", about: () => t("fill.argsUrl"), later: true },
  {
    insert: "{args_url:text}",
    theirs: "text",
    about: () => t("fill.argsUrlOr"),
    token: /^\{args_url:[^{}\n]*\}$/,
    value: (token) => encodeArgs(inner(token).trim()),
    later: true,
  },
  {
    insert: "{random:a|b|c}",
    theirs: "a|b|c",
    about: () => t("fill.random"),
    token: /^\{random:[^{}\n]*\|[^{}\n]*\}$/,
    value: (token) => inner(token).split("|")[0]?.trim(),
    later: true,
  },
];

/** `fills` in an embed's description and field values. */
export function embedFills(fills: readonly FillIn[]): readonly FillIn[] {
  return fills.map((f) => ({ ...f, about: f.aboutEmbed ?? f.about }));
}

/** `fills` in an embed's title and field names, which show a channel's mention but no member's. */
export function titleFills(fills: readonly FillIn[]): readonly FillIn[] {
  return unlist(fills, (f) => f.mentions === "member");
}

/** `fills` in an embed's author and footer, where Discord shows no Markdown. */
export function plainFills(fills: readonly FillIn[]): readonly FillIn[] {
  return unlist(fills, (f) => f.mentions !== undefined).map((f) => ({
    ...f,
    ...f.plain,
  }));
}

/** `fills` in a link: of the dates only a pattern is listed, and none with a space, which no link holds. */
export function linkFills(fills: readonly FillIn[]): readonly FillIn[] {
  const stamp = (f: FillIn) => f.value?.(f.insert, noOne)?.startsWith("<t:") === true;
  return unlist(fills, (f) => f.mentions !== undefined || /\s/.test(f.insert)).map((f) =>
    stamp(f) ? { ...f, unlisted: true, code: true } : f,
  );
}

function unlist(fills: readonly FillIn[], which: (f: FillIn) => boolean): readonly FillIn[] {
  return fills.map((f) => (which(f) ? { ...f, unlisted: true } : f));
}

const noOne: Caller = { id: "", name: "", avatar: "", now: 0 };

/** What an auto response fills; `pattern` is its regex, null for another match type. */
export function responseFills(pattern: string | null): readonly FillIn[] {
  const named: FillIn[] = [user, mention, channel];
  if (pattern === null) {
    return named;
  }
  const groups = patternGroups(pattern);
  const group = (key: string, about: () => string): FillIn => ({ insert: `{${key}}`, about });
  return [
    ...named,
    group("0", () => t("fill.match")),
    ...groups.slice(0, 9).map((_, i) => group(`${i + 1}`, () => t("fill.group", { n: i + 1 }))),
    ...groups.flatMap((name, i) =>
      name === "" ? [] : group(name, () => t("fill.group", { n: i + 1 })),
    ),
  ];
}

/** The capturing groups of the regex `pattern` in order, each its name ("" without one). */
export function patternGroups(pattern: string): readonly string[] {
  const groups: string[] = [];
  // Escapes, quoted text and character classes hold no groups.
  const part =
    /\\Q[\s\S]*?(?:\\E|$)|\\[\s\S]|\[\^?\]?(?:\[:\^?\w+:\]|\\[\s\S]|[^\]\\])*\]|\((?:\?P?<(\w+)>|(?!\?))/g;
  for (const m of pattern.matchAll(part)) {
    if (m[0].startsWith("(")) {
      groups.push(m[1] ?? "");
    }
  }
  return groups;
}

const matches = (f: FillIn, token: string) => f.token?.test(token) ?? f.insert === token;

/**
 * `s` with what `fills` knows filled as a preview shows it to `who`; the rest stays as written. `later`:
 * those a tag flagged for review sends as written are filled too.
 */
export function fillText(s: string, fills: readonly FillIn[], who: Caller, later = true): string {
  return s.replace(/\{[^{}\n]*\}/g, (token) => {
    const f = fills.find((x) => matches(x, token));
    return (f?.later === true && !later ? undefined : f?.value?.(token, who)) ?? token;
  });
}

/** The placeholders in `s` whose code shows there, each once. */
export function shownAsCode(s: string, fills: readonly FillIn[]): readonly string[] {
  const tokens = s.match(/\{[^{}\n]*\}/g) ?? [];
  return [...new Set(tokens.filter((x) => fills.some((f) => f.code === true && matches(f, x))))];
}

/** At most how much of a text in braces is shown. */
const maxShown = 24;

/** The texts in braces that read like a placeholder but none of `fills` knows, each once and long ones
 * cut: `{usr}`, `{if(…}`. Those in code are meant as they are. */
export function sentAsWritten(s: string, fills: readonly FillIn[]): readonly string[] {
  const text = s.replace(/```[\s\S]*?```|`[^`\n]+`/g, (code) => " ".repeat(code.length));
  const found = new Set<string>();
  for (const m of text.matchAll(/\{[\p{L}\p{N}_][^{}\s:(]*/gu)) {
    const token = braces(text, m.index);
    if (token !== null && !fills.some((f) => matches(f, token))) {
      const chars = [...token];
      found.add(chars.length > maxShown ? `${chars.slice(0, maxShown - 2).join("")}…}` : token);
    }
  }
  return [...found];
}

/** The text from the brace at `from` to the one closing it, on one line; null when none does. */
function braces(s: string, from: number): string | null {
  let open = 0;
  for (let i = from; i < s.length && s[i] !== "\n"; i++) {
    if (s[i] === "{") {
      open++;
    } else if (s[i] === "}" && --open === 0) {
      return s.slice(from, i + 1);
    }
  }
  return null;
}

/** The viewer as a preview's placeholders show them. */
export function useCaller(): Caller {
  const { user: me } = useSession().me;
  const avatar = avatarUrl(me) || defaultAvatarUrl(me.id, "0");
  return { id: me.id, name: me.name, avatar, now: useNow() };
}

/** A name so that it shows as it is (internal/discordfmt.Escape). */
function escapeMarkdown(s: string): string {
  return s
    .replace(/[\\*_~`|>[\]]/g, "\\$&")
    .replace(/^([ \t]*)([#-])/gm, "$1\\$2")
    .replace(/^([ \t]*\d+)\./gm, "$1\\.");
}

/** At most this many encoded characters of {args_url} (maxArgsURL). */
const maxArgsUrl = 500;

/** `s` as {args_url} encodes it: all but ASCII letters, digits, "-" and ".". */
function encodeArgs(s: string): string {
  let out = "";
  for (const c of s) {
    let part = c;
    if (!/^[A-Za-z0-9.-]$/.test(c)) {
      part = "";
      for (const b of new TextEncoder().encode(c)) {
        part += `%${b.toString(16).toUpperCase().padStart(2, "0")}`;
      }
    }
    if (out.length + part.length > maxArgsUrl) {
      break;
    }
    out += part;
  }
  return out;
}
