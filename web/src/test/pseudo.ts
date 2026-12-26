import { expect } from "vitest";
import type * as Strings from "@/app/strings";
import type { MessageArgs } from "@/app/strings";

// The pseudo-locale en-XA (ADR 0007 §10) for the dashboard until i18n-web's catalogs: the Go
// printer's transform and its leftover check (internal/i18n/pseudo.go), ported. pseudo.test.ts
// pins the tables to pseudo.go and runs Go's cases (internal/i18n/testdata/leftover.json).

/** The accented forms of a–z and A–Z, in order, as in pseudo.go. */
export const accentedLower = "åƀçðéƒĝĥîĵķļɱñöþǫŕŝţûṽŵẋýž";
export const accentedUpper = "ÅƁÇÐÉƑĜĤÎĴĶĻṀÑÖÞǪŔŜŢÛṼŴẊÝŽ";
export const argStart = "";
export const argEnd = "";
export const nestedStart = "";
export const nestedEnd = "";
const msgOpen = "⟦";
const msgClose = "⟧";
const argMark = argStart + argEnd;

const mark = "\\u{E000}\\u{E001}";
const snowflk = `(?:[0-9]+|${mark})`;
const cmdName = `(?:[\\-_\\p{Ll}\\p{Lo}\\p{N}]{1,32}|${mark})`;
const noMsg = "\\u{27E6}\\u{27E7}";
const markupRE =
  `<@[!&]?${snowflk}>|<#${snowflk}>` +
  `|<t:(?:-?[0-9]+|${mark})(?::[tTdDfFR])?>` +
  `|<a?:(?:[A-Za-z0-9_~]{2,32}|${mark}):${snowflk}>` +
  `|</${cmdName}(?: ${cmdName}){0,2}:${snowflk}>` +
  "|@everyone|@here" +
  // RE2's \s is ASCII white space; \p{Z} adds the Unicode spaces, as in pseudo.go.
  `|https?://[^\\t\\n\\f\\r \\p{Z}<>)*${noMsg}]+`;
const codeRE = `\`\`\`[^\`${noMsg}]*\`\`\`|\`[^\`\\n${noMsg}]+\``;
const identRE = "\\b[A-Za-z0-9]+(?:_[A-Za-z0-9]+)+\\b";
const valueRE = "\\b[0-9][A-Za-z0-9]*\\b";
const discordMarkup = new RegExp(markupRE, "gu");
const stayEnglish = new RegExp(`${markupRE}|${codeRE}|${identRE}|${valueRE}`, "gu");

/** The [start, end) offsets of re's matches in text. */
function spans(re: RegExp, text: string): (i: number) => boolean {
  const found = [...text.matchAll(re)].map((m) => [m.index, m.index + m[0].length] as const);
  return (i) => found.some(([s, e]) => s <= i && i < e);
}

/** Pattern text accented outside stayEnglish, as pseudo.go's accentRun: texts joined by argMark. */
function accentRun(texts: readonly string[]): string[] {
  const keep = spans(stayEnglish, texts.join(argMark));
  const lower = [...accentedLower];
  const upper = [...accentedUpper];
  let at = 0;
  return texts.map((t) => {
    let out = "";
    for (let j = 0; j < t.length; j++) {
      const c = t[j] ?? "";
      const code = c.charCodeAt(0);
      if (keep(at + j)) {
        out += c;
      } else if (code >= 97 && code <= 122) {
        out += lower[code - 97];
      } else if (code >= 65 && code <= 90) {
        out += upper[code - 65];
      } else {
        out += c;
      }
    }
    at += t.length + argMark.length;
    return out;
  });
}

/**
 * The message `pattern` as en-XA renders it: accented, in ⟦…⟧, each argument between argStart
 * and argEnd, numbers formatted as t() formats them.
 */
export function pseudo(pattern: string, args: MessageArgs = {}): string {
  const texts = pattern.split(/\{\w+\}/);
  const names = [...pattern.matchAll(/\{(\w+)\}/g)].map((m) => m[1] ?? "");
  const accented = accentRun(texts);
  let out = accented[0] ?? "";
  names.forEach((name, i) => {
    const v = args[name];
    const shown = v === undefined ? `{${name}}` : typeof v === "number" ? v.toLocaleString() : v;
    out += `${argStart}${shown}${argEnd}${accented[i + 1] ?? ""}`;
  });
  return `${msgOpen}${out}${msgClose}`;
}

/** strings.ts with t() rendering en-XA, as every *.pseudo.test.tsx has it (pseudo-setup.ts). */
export async function pseudoStrings(importOriginal: () => Promise<typeof Strings>) {
  const orig = await importOriginal();
  return {
    ...orig,
    // t with no arguments is the English pattern, every placeholder left in place.
    t: (id: Strings.MessageId, args?: MessageArgs) => pseudo(orig.t(id), args),
  };
}

/**
 * The text in en-XA output that didn't come from strings.ts, in order: pseudo.go's Leftover.
 * Outside ⟦…⟧ (and inside a nested message's marks) every run of characters other than white
 * space and Discord markup; inside ⟦…⟧ every run of three or more ASCII letters outside
 * stayEnglish. Argument spans are skipped.
 */
export function leftover(output: string): string[] {
  const found: { at: number; text: string }[] = [];
  const chars = [...output];
  let i = 0;
  const skipArg = () => {
    let depth = 1;
    while (i < chars.length && depth > 0) {
      const c = chars[i++];
      if (c === argStart) depth++;
      else if (c === argEnd) depth--;
    }
  };
  const check = (text: string, at: number[], inside: boolean) => {
    const keep = spans(inside ? stayEnglish : discordMarkup, text);
    let start = -1;
    const flush = (end: number) => {
      if (start >= 0 && (!inside || end - start >= 3)) {
        found.push({ at: at[start] ?? 0, text: text.slice(start, end) });
      }
      start = -1;
    };
    for (let k = 0; k < text.length; ) {
      const c = String.fromCodePoint(text.codePointAt(k) ?? 0);
      const counts = inside
        ? /^[A-Za-z]$/.test(c)
        : !/^\s$/u.test(c) && c !== argStart && c !== argEnd;
      if (keep(k) || !counts) {
        flush(k);
      } else if (start < 0) {
        start = k;
      }
      k += c.length;
    }
    flush(text.length);
  };
  const level = (inside: boolean, closer: string | undefined) => {
    let text = "";
    const at: number[] = [];
    const write = (s: string, from: number) => {
      text += s;
      for (let k = 0; k < s.length; k++) at.push(from);
    };
    while (i < chars.length) {
      const start = i;
      const c = chars[i++] ?? "";
      if (c === closer) {
        check(text, at, inside);
        return;
      }
      if (c === argStart) {
        skipArg();
        write(argMark, start);
      } else if (c === msgOpen) {
        level(true, msgClose);
        write(argMark, start);
      } else if (c === nestedStart) {
        level(false, nestedEnd);
        write(argMark, start);
      } else if (c === argEnd) {
        write("�", start); // a stray end, not a mark
      } else {
        write(c, start);
      }
    }
    check(text, at, inside);
  };
  level(false, undefined);
  return found.sort((a, b) => a.at - b.at).map((f) => f.text);
}

/**
 * Fails on leftovers (leftover) in each text. `values` are data shown as they come (the bot's
 * name), not messages: each occurrence counts as an argument.
 */
export function expectNoEnglish(texts: readonly string[], values: readonly string[] = []) {
  for (const text of texts) {
    let marked = text;
    for (const v of values) {
      if (v !== "") marked = marked.split(v).join(argMark);
    }
    expect(
      leftover(marked),
      `not from strings.ts in en-XA output: ${JSON.stringify(text)}`,
    ).toEqual([]);
  }
}

/**
 * A copy of the page without the initials drawn in place of pictures: a picture that loads in time
 * leaves none.
 */
export function pageBody(): HTMLElement {
  const body = document.body.cloneNode(true) as HTMLElement;
  for (const initial of body.querySelectorAll('[data-slot="avatar-fallback"]')) {
    initial.remove();
  }
  return body;
}

/** The page's visible and announced text: the body, labels, titles, alt text and the tab title. */
export function renderedTexts(): string[] {
  const texts = [document.title, pageBody().textContent ?? ""];
  for (const el of document.body.querySelectorAll("[aria-label], [title], [alt], [placeholder]")) {
    for (const a of ["aria-label", "title", "alt", "placeholder"]) {
      const v = el.getAttribute(a);
      if (v !== null) {
        texts.push(v);
      }
    }
  }
  return texts;
}
