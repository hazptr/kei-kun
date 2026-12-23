import {
  type Embed,
  MaxEmbedAuthor,
  MaxEmbedColor,
  MaxEmbedDescription,
  MaxEmbedFieldName,
  MaxEmbedFields,
  MaxEmbedFieldValue,
  MaxEmbedFooter,
  MaxEmbedTitle,
  MaxEmbedTotal,
} from "@/api/gen/reply";

// An embed's limits, blank parts and color, for the sections whose messages hold one; the server
// is authoritative.

/** An empty embed: what an editor starts from. */
export function newEmbed(): Embed {
  return {};
}

/** The embed's texts that count to MaxEmbedTotal: title, description, field names and values,
 * footer, author. */
export function embedTotal(e: Embed): number {
  let n = (e.title ?? "").length + (e.description ?? "").length;
  for (const f of e.fields ?? []) {
    n += f.name.length + f.value.length;
  }
  return n + (e.footer?.text ?? "").length + (e.author?.name ?? "").length;
}

/** The embed's texts that hold Markdown: title, description, field names and values. */
export function embedTexts(e: Embed): string[] {
  return [
    e.title ?? "",
    e.description ?? "",
    ...(e.fields ?? []).flatMap((f) => [f.name, f.value]),
  ];
}

/** The optional parts, which the editor folds away while empty. */
export type EmbedPartName = "color" | "author" | "fields" | "images" | "footer";

/** The optional parts of `e` that hold something, in the editor's eyes: an added field counts. */
export function filledParts(e: Embed): ReadonlySet<EmbedPartName> {
  const out = new Set<EmbedPartName>();
  const has = (...texts: readonly (string | undefined)[]) =>
    texts.some((s) => s !== undefined && s !== "");
  if (e.color !== undefined && e.color !== 0) {
    out.add("color");
  }
  if (has(e.author?.name, e.author?.icon_url)) {
    out.add("author");
  }
  if ((e.fields ?? []).length > 0) {
    out.add("fields");
  }
  if (has(e.image?.url, e.thumbnail?.url)) {
    out.add("images");
  }
  if (has(e.footer?.text, e.footer?.icon_url)) {
    out.add("footer");
  }
  return out;
}

/** The blank texts of `e` without which something else typed would be dropped on save: the author's
 * name or the footer's text with only its icon set, the title when only a title link or a color is. */
export function missingTexts(e: Embed): ReadonlySet<"title" | "author" | "footer"> {
  const out = new Set<"title" | "author" | "footer">();
  const blank = (s: string | undefined) => (s ?? "").trim() === "";
  if (!blank(e.author?.icon_url) && blank(e.author?.name)) {
    out.add("author");
  }
  if (!blank(e.footer?.icon_url) && blank(e.footer?.text)) {
    out.add("footer");
  }
  const { url, color, ...shown } = e;
  if (out.size === 0 && (!blank(url) || (color ?? 0) !== 0) && trimEmbed(shown) === null) {
    out.add("title");
  }
  return out;
}

const within = (s: string | undefined, max: number) => (s ?? "").length <= max;

/** The optional parts of `e` that Discord's limits or the server's rules refuse: a text over its
 * limit, one that is missing (missingTexts), more than MaxEmbedFields fields or one with only a name
 * or only a value, a color that doesn't read or past MaxEmbedColor. */
export function wrongParts(e: Embed): ReadonlySet<EmbedPartName> {
  const out = new Set<EmbedPartName>();
  const fields = e.fields ?? [];
  const missing = missingTexts(e);
  if ((e.color ?? 0) < 0 || (e.color ?? 0) > MaxEmbedColor) {
    out.add("color");
  }
  if (!within(e.author?.name, MaxEmbedAuthor) || missing.has("author")) {
    out.add("author");
  }
  if (
    fields.length > MaxEmbedFields ||
    !fields.every(
      (f) =>
        within(f.name, MaxEmbedFieldName) &&
        within(f.value, MaxEmbedFieldValue) &&
        (f.name.trim() === "") === (f.value.trim() === ""),
    )
  ) {
    out.add("fields");
  }
  if (!within(e.footer?.text, MaxEmbedFooter) || missing.has("footer")) {
    out.add("footer");
  }
  return out;
}

/** Whether `e` may be sent as Discord's limits and the server's rules read it: no part wrong
 * (wrongParts), no title missing, the title, the description and the whole within their limits. Links are the
 * server's to check. */
export function embedOk(e: Embed): boolean {
  return (
    wrongParts(e).size === 0 &&
    !missingTexts(e).has("title") &&
    within(e.title, MaxEmbedTitle) &&
    within(e.description, MaxEmbedDescription) &&
    embedTotal(e) <= MaxEmbedTotal
  );
}

/** `e` as sent: its blank parts left out (a field without name and value, an author without a
 * name, a footer without a text, an image without a link); null when nothing shows. */
export function trimEmbed(e: Embed): Embed | null {
  const out: Embed = {};
  const set = (s: string | undefined) => (s !== undefined && s.trim() !== "" ? s : undefined);
  const title = set(e.title);
  const description = set(e.description);
  const url = set(e.url);
  if (title !== undefined) {
    out.title = title;
  }
  if (description !== undefined) {
    out.description = description;
  }
  if (url !== undefined) {
    out.url = url;
  }
  const fields = (e.fields ?? []).filter((f) => f.name.trim() !== "" || f.value.trim() !== "");
  if (fields.length > 0) {
    out.fields = fields;
  }
  if (set(e.author?.name) !== undefined && e.author !== undefined) {
    out.author = e.author;
  }
  if (set(e.footer?.text) !== undefined && e.footer !== undefined) {
    out.footer = e.footer;
  }
  if (set(e.image?.url) !== undefined && e.image !== undefined) {
    out.image = e.image;
  }
  if (set(e.thumbnail?.url) !== undefined && e.thumbnail !== undefined) {
    out.thumbnail = e.thumbnail;
  }
  if (Object.keys(out).length === 0) {
    return null;
  }
  if (e.color !== undefined && e.color !== 0) {
    out.color = e.color;
  }
  return out;
}

/** A color as "#rrggbb"; "" for none (0, Discord's default) and for badColor. */
export function colorHex(color: number | undefined): string {
  return color === undefined || color <= 0 ? "" : `#${color.toString(16).padStart(6, "0")}`;
}

/** The color of an embed whose typed one doesn't read: refused by embedOk, so a save can't drop it. */
export const badColor = -1;

/** A typed color ("#rgb", "#rrggbb", with or without "#") as a number; 0 for blank, undefined for
 * one that doesn't read. */
export function parseColor(s: string): number | undefined {
  const v = s.trim().replace(/^#/, "");
  if (v === "") {
    return 0;
  }
  if (/^[0-9a-f]{3}$/i.test(v)) {
    return Number.parseInt([...v].map((c) => c + c).join(""), 16);
  }
  return /^[0-9a-f]{6}$/i.test(v) ? Number.parseInt(v, 16) : undefined;
}
