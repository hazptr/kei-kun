import {
  MaxAllowedRoles,
  MaxContent,
  MaxName,
  PathAlias,
  PathAliases,
  PathRoles,
  PathTag,
  PathTags,
} from "@/api/gen/tags";

// The tags section's requests and the client-side limits its forms hint at; the server is
// authoritative on both.

/** Where the section's API is mounted. */
export const apiBase = "/api/m/tags";

/** The app's path of the tag list. */
export const listPath = "/m/tags";

/** The app's path of the new tag form. */
export const newPath = `${listPath}/new`;

/** At most how many characters the search may have (webapi.MaxText). */
export const maxQuery = 100;

/** How long typing in the search pauses before the list is asked. */
export const searchDelayMs = 300;

/** The query keys: every list (any search), the roles and one tag. */
export const listKey = ["tags", "list"] as const;
export const rolesKey = ["tags", "roles"] as const;
export function tagKey(id: number): readonly [string, string, number] {
  return ["tags", "tag", id];
}

/** The search in the page's URL: trimmed, "" when longer than maxQuery. */
export function searchOf(params: URLSearchParams): string {
  const q = (params.get("q") ?? "").trim();
  return [...q].length <= maxQuery ? q : "";
}

/** The URL's search for `q`. */
export function searchParams(q: string): URLSearchParams {
  const p = new URLSearchParams();
  if (q !== "") {
    p.set("q", q);
  }
  return p;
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
