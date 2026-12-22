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
import {
  FormatAuto,
  FormatCarl,
  FormatKei,
  ImportDryRun,
  ImportFile,
  ImportFormat,
  ImportReplace,
  MaxAllowedRoles,
  MaxContent,
  MaxName,
  PathAlias,
  PathAliases,
  PathExport,
  PathImport,
  PathRoles,
  PathTag,
  PathTags,
} from "@/api/gen/tags";
import { searchParams } from "@/app/search";

// The tags section's requests and the client-side limits its forms hint at; the server is
// authoritative on both.

/** Where the section's API is mounted. */
export const apiBase = "/api/m/tags";

/** The app's path of the tag list. */
export const listPath = "/m/tags";

/** The app's path of the new tag form. */
export const newPath = `${listPath}/new`;

/** The app's path of the import page. */
export const importPage = `${listPath}/import`;

/** The capability the import needs (ADR 0018: dangerous, Admins unless granted). */
export const capImport = "tags.import";

/** The query keys: every list (any search), the roles and one tag. */
export const listKey = ["tags", "list"] as const;
export const rolesKey = ["tags", "roles"] as const;
export function tagKey(id: number): readonly [string, string, number] {
  return ["tags", "tag", id];
}

/** GET /tags's path and query for the search `q`. */
export function tagsQuery(q: string): string {
  const s = searchParams(q).toString();
  return s === "" ? `${apiBase}${PathTags}` : `${apiBase}${PathTags}?${s}`;
}

/** POST /tags's path. */
export const createPath = `${apiBase}${PathTags}`;

/** /tags/{id}'s path. */
export function tagPath(id: number): string {
  return `${apiBase}${PathTag.replace("{id}", String(id))}`;
}

/** POST /tags/{id}/aliases's path. */
export function aliasesPath(id: number): string {
  return `${apiBase}${PathAliases.replace("{id}", String(id))}`;
}

/** DELETE /tags/{id}/aliases/{name}'s path, the name encoded as one segment. */
export function aliasPath(id: number, name: string): string {
  return `${apiBase}${PathAlias.replace("{id}", String(id)).replace("{name}", encodeURIComponent(name))}`;
}

/** POST /tags/import's path. */
export const importPath = `${apiBase}${PathImport}`;

/** GET /tags/export's path: a download. */
export const exportPath = `${apiBase}${PathExport}`;

/** The formats an import reads, detection first (the default). */
export const importFormats = [FormatAuto, FormatCarl, FormatKei] as const;
export type ImportFormatName = (typeof importFormats)[number];

/** POST /tags/import's multipart body. */
export function importBody(
  file: File,
  format: ImportFormatName,
  dryRun: boolean,
  replace: boolean,
): FormData {
  const form = new FormData();
  form.set(ImportFormat, format);
  form.set(ImportDryRun, String(dryRun));
  form.set(ImportReplace, String(replace));
  form.set(ImportFile, file);
  return form;
}

/** GET /roles's path: the roles allowed roles may name. */
export const rolesPath = `${apiBase}${PathRoles}`;

/** The app's path of a tag. */
export function tagPage(id: number): string {
  return `${listPath}/${id}`;
}

/** A tag ID from the URL: a positive safe integer, else undefined. */
export function tagId(s: string | undefined): number | undefined {
  if (s === undefined || !/^[1-9]\d{0,15}$/.test(s)) {
    return undefined;
  }
  const n = Number(s);
  return Number.isSafeInteger(n) ? n : undefined;
}

/** A name's length as MaxName counts it: characters (code points). */
export function nameLength(name: string): number {
  return [...name].length;
}

/** A body's length as MaxContent counts it: UTF-16 code units. */
export function contentLength(content: string): number {
  return content.length;
}

/** Whether `name` may be sent: not blank, at most MaxName characters once trimmed. */
export function nameOk(name: string): boolean {
  const n = nameLength(name.trim());
  return n > 0 && n <= MaxName;
}

/** Whether `content` may be sent: not blank, at most MaxContent UTF-16 code units. */
export function contentOk(content: string): boolean {
  return content.trim() !== "" && contentLength(content) <= MaxContent;
}

/** Whether a body may be sent: content as contentOk, or blank content with an embed that shows
 * something; the embed, when there is one, within embedOk. */
export function bodyOk(content: string, embed: Embed | null): boolean {
  if (embed !== null && !embedOk(embed)) {
    return false;
  }
  if (content.trim() === "") {
    return embed !== null && trimEmbed(embed) !== null;
  }
  return contentOk(content);
}

/** An empty embed: what Add embed starts from. */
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

/** Whether `roles` may be sent as a tag's allowed roles: at most MaxAllowedRoles. */
export function rolesOk(roles: readonly string[]): boolean {
  return roles.length <= MaxAllowedRoles;
}

/** A role's name from `roles` (the GET /roles list), or undefined for one it lacks (deleted). */
export function roleNameOf(
  roles: readonly { readonly id: string; readonly name: string }[],
  id: string,
): string | undefined {
  return roles.find((r) => r.id === id)?.name;
}
