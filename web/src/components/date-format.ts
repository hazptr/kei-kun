// The format of a tag's {date:…}, read as the bot does (internal/tags/tagdate): a name, which Discord shows
// in each reader's own time zone and language, or a pattern of parts, which is plain text in UTC.

/** At most this many characters. */
const maxFormat = 40;

/** A name's timestamp style, and in plain text its pattern and the zone after a time. */
const names = new Map([
  ["short", { style: "d", pattern: "DD/MM/YYYY", zone: "" }],
  ["long", { style: "D", pattern: "D MMMM YYYY", zone: "" }],
  ["time", { style: "t", pattern: "HH:mm", zone: " UTC" }],
  ["full", { style: "F", pattern: "dddd, D MMMM YYYY HH:mm", zone: " UTC" }],
]);

const english = (at: Date, part: Intl.DateTimeFormatOptions) =>
  at.toLocaleDateString("en-US", { ...part, timeZone: "UTC" });
const padded = (n: number) => String(n).padStart(2, "0");

const parts = new Map<string, (at: Date) => string>([
  ["YYYY", (at) => String(at.getUTCFullYear())],
  ["YY", (at) => padded(at.getUTCFullYear() % 100)],
  ["MMMM", (at) => english(at, { month: "long" })],
  ["MMM", (at) => english(at, { month: "short" })],
  ["MM", (at) => padded(at.getUTCMonth() + 1)],
  ["DD", (at) => padded(at.getUTCDate())],
  ["D", (at) => String(at.getUTCDate())],
  ["dddd", (at) => english(at, { weekday: "long" })],
  ["HH", (at) => padded(at.getUTCHours())],
  ["mm", (at) => padded(at.getUTCMinutes())],
]);

/** A letter of the parts, repeated, or a character no pattern holds. */
const run = /Y+|M+|D+|d+|H+|m+|[\p{L}{}\n]/gu;

function fillPattern(pattern: string, at: Date): string | undefined {
  const runs = pattern.match(run) ?? [];
  if (runs.length === 0 || [...pattern].length > maxFormat || !runs.every((r) => parts.has(r))) {
    return undefined;
  }
  return pattern.replace(run, (r) => parts.get(r)?.(at) ?? r);
}

/** `now` (ms) in `format`; undefined for one that is neither a name nor a pattern. `plain`: where it goes
 * shows no Markdown, so a name becomes plain text too. */
export function dateText(format: string, now: number, plain: boolean): string | undefined {
  const at = new Date(now);
  const name = names.get(format);
  if (name === undefined) {
    return fillPattern(format, at);
  }
  return plain
    ? `${fillPattern(name.pattern, at)}${name.zone}`
    : `<t:${Math.floor(now / 1000)}:${name.style}>`;
}

/** Whether `text` holds a {date:…} with a pattern, right or wrong, closed or still being typed. */
export function hasDatePattern(text: string): boolean {
  return [...text.matchAll(/\{date:([^{}\n]*)(\}?)/g)].some(([, format = "", end]) =>
    end === "}"
      ? !names.has(format)
      : format !== "" && ![...names.keys()].some((name) => name.startsWith(format)),
  );
}

/** A time that every part shows differently. */
const example = Date.UTC(2026, 2, 5, 9, 7);

/** The parts of a pattern, each on one line with what it gives for the time `at`. */
export function dateParts(): { readonly at: string; readonly parts: readonly string[] } {
  const give = (pattern: string) => fillPattern(pattern, new Date(example)) ?? "";
  return {
    at: give("D MMMM YYYY, HH:mm"),
    parts: [...parts.keys()].map((part) => `${part}\u00a0${give(part)}`),
  };
}
