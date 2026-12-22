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

/** Whether `e` may be sent as Discord's limits and the server's rules read it: each text and the
 * whole within its limit, at most MaxEmbedFields fields each with both name and value (or
 * neither: dropped), a color within MaxEmbedColor. Links are the server's to check. */
export function embedOk(e: Embed): boolean {
  const within = (s: string | undefined, max: number) => (s ?? "").length <= max;
  const fields = e.fields ?? [];
  return (
    within(e.title, MaxEmbedTitle) &&
    within(e.description, MaxEmbedDescription) &&
    within(e.footer?.text, MaxEmbedFooter) &&
    within(e.author?.name, MaxEmbedAuthor) &&
    fields.length <= MaxEmbedFields &&
    fields.every(
      (f) =>
        within(f.name, MaxEmbedFieldName) &&
        within(f.value, MaxEmbedFieldValue) &&
        (f.name.trim() === "") === (f.value.trim() === ""),
    ) &&
    embedTotal(e) <= MaxEmbedTotal &&
    (e.color ?? 0) >= 0 &&
    (e.color ?? 0) <= MaxEmbedColor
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

/** A color as "#rrggbb"; "" for none (0, Discord's default). */
export function colorHex(color: number | undefined): string {
  return color === undefined || color === 0 ? "" : `#${color.toString(16).padStart(6, "0")}`;
}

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
