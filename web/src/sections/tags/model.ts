import type { Embed } from "@/api/gen/reply";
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
  type Tag,
} from "@/api/gen/tags";
import type { RecordKind } from "@/app/record";
import { searchParams } from "@/app/search";
import { embedOk, trimEmbed } from "@/components/embed-model";

// The tags section's requests and the client-side limits its forms hint at; the server is
// authoritative on both.

/** Where the section's API is mounted. */
export const apiBase = "/api/m/tags";

/** The app's path of the tag list. */
export const listPath = "/m/tags/list";

/** The app's path of the new tag form. */
export const newPath = `/m/tags/new`;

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

/** Where tags are, for the parts the record pages share. */
export const tags: RecordKind<Tag> = {
  listPath,
  listKey,
  key: (tag) => tagKey(tag.id),
  path: (tag) => tagPath(tag.id),
};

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
  return `/m/tags/${id}`;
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

/** What the new and the edit form both change, by the server's field names. */
export interface Draft {
  readonly content: string;
  readonly embed: Embed | null;
  readonly allowedRoles: readonly string[];
  readonly deleteCall: boolean;
}

/** A stored tag as its form starts. */
export function draftOf({ content, embed, allowedRoles, deleteCall }: Tag): Draft {
  return { content, embed, allowedRoles, deleteCall };
}

/** Whether a draft may be sent. */
export function draftOk(d: Draft): boolean {
  return bodyOk(d.content, d.embed) && rolesOk(d.allowedRoles);
}

/** A draft as sent: no embed that shows nothing. */
export function sentDraft({ content, embed, allowedRoles, deleteCall }: Draft) {
  const sent = embed === null ? null : trimEmbed(embed);
  return {
    content,
    allowedRoles: [...allowedRoles],
    deleteCall,
    ...(sent !== null && { embed: sent }),
  };
}

/** Whether `roles` may be sent as a tag's allowed roles: at most MaxAllowedRoles. */
export function rolesOk(roles: readonly string[]): boolean {
  return roles.length <= MaxAllowedRoles;
}
