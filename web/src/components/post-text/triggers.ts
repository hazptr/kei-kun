// What a text just typed asks the suggestion list for: the character that opens it, and what was
// typed after it. One table for every kind, so a field differs only in the kinds it offers.

export type TriggerKind = "emoji" | "role" | "channel" | "fill";

/** A trigger with the text after it, up to the caret. */
export interface Trigger {
  readonly kind: TriggerKind;
  /** Where its character stands. */
  readonly from: number;
  /** The caret, or where what is selected ends. */
  readonly to: number;
  readonly query: string;
}

interface Rule {
  /** The trigger at the end of the text before the caret; group 1 is what was typed after it. */
  readonly at: RegExp;
  /** The list opens with this many characters after it. */
  readonly least: number;
  /** In a link too: the bot fills those in. */
  readonly inLinks?: true;
}

const rules: Readonly<Record<TriggerKind, Rule>> = {
  // Not after a word (12:30), another colon, a "<" (<:name:id>) or a "\" (sent as written).
  emoji: { at: /(?<![\p{L}\p{N}_:<\\]):([\w+-]{0,32})$/u, least: 2 },
  // Not after a word or what an e-mail address may hold. A role's name may hold spaces, so the list
  // is back once more follows one.
  role: {
    at: /(?<![\p{L}\p{N}_.+<@\\/-])@((?:[\p{L}\p{N}](?:[^\n@#:`<>]{0,40}[^\s@#:`<>])?)?)$/u,
    least: 1,
  },
  // Not #123, an issue.
  channel: {
    at: /(?<![\p{L}\p{N}_#<&\\/])#((?!\d+$)[\p{L}\p{N}][\p{L}\p{N}\p{Pd}_]{0,40}|)$/u,
    least: 1,
  },
  // A date's format is part of it: the list has the names. What follows another colon is theirs to write.
  fill: { at: /\{(date:[^{}\n]{0,40}|[\p{L}\p{N}_]{0,32})$/u, least: 0, inLinks: true },
};

/** The text a trigger may stand in, before the caret: longer than any query. */
const reach = 80;

/**
 * Where nothing is suggested: code (a block, a span, or one still open on its line), links, and what
 * Discord writes in <…>, finished or not.
 */
const literal =
  /```[\s\S]*?(?:```|(?![\s\S]))|(`+)[\s\S]*?[^`]\1(?!`)|`[^\n]*|https?:\/\/[^\s<]+|<(?:a?:|@[!&]?|#|t:|\/)[^\s<>]*>?/gi;

/** Whether the character at `i` stands in one of those; `code`: only code counts. */
function inLiteral(text: string, i: number, code = false): boolean {
  for (const m of text.matchAll(literal)) {
    if (m.index > i) {
      return false;
    }
    if (i < m.index + m[0].length) {
      return !code || m[0].startsWith("`");
    }
  }
  return false;
}

/** The trigger of one of `kinds` the caret stands behind in `text`, the nearest one; null for none. */
export function findTrigger(
  text: string,
  caret: number,
  kinds: readonly TriggerKind[],
): Trigger | null {
  const start = Math.max(0, caret - reach);
  const before = text.slice(start, caret);
  let found: Trigger | null = null;
  for (const kind of kinds) {
    const m = rules[kind].at.exec(before);
    if (m === null) {
      continue;
    }
    const from = start + m.index;
    if (from >= (found?.from ?? 0) && !inLiteral(text, from, rules[kind].inLinks)) {
      found = { kind, from, to: caret, query: m[1] ?? "" };
    }
  }
  return found;
}

/** Whether enough was typed for the list. */
export function opens(t: Trigger): boolean {
  return t.query.length >= rules[t.kind].least;
}

/** An emoji's name between colons. */
export interface Finished {
  readonly from: number;
  readonly to: number;
  readonly name: string;
}

/** The `:name:` the caret stands right behind; null for none. */
export function findFinished(text: string, caret: number): Finished | null {
  const start = Math.max(0, caret - reach);
  const m = /(?<![\p{L}\p{N}_:<\\]):([\w+-]{1,32}):$/u.exec(text.slice(start, caret));
  if (m === null || inLiteral(text, start + m.index)) {
    return null;
  }
  return { from: start + m.index, to: caret, name: m[1] ?? "" };
}
