import {
  type AddEmoji,
  MaxImage,
  MaxName,
  MinName,
  PathEmoji,
  PathResolve,
  PathSearch,
  PathUpload,
} from "@/api/gen/emoji";

// The emoji section's requests and the client-side checks its forms hint at; the server is
// authoritative on both.

/** Where the section's API is mounted. */
export const apiBase = "/api/m/emoji";

/** The capability that adds emoji (emoji.add; Create Expressions required). */
export const capAdd = "emoji.add";

/** The query key of the server's emoji. */
export const listKey = ["emoji", "list"] as const;

/** GET /emoji (the list) and POST /emoji (an add)'s path. */
export const emojiPath = `${apiBase}${PathEmoji}`;

/** POST /emoji/resolve's path. */
export const resolvePath = `${apiBase}${PathResolve}`;

/** POST /emoji/upload's path. */
export const uploadPath = `${apiBase}${PathUpload}`;

/** GET /emoji/search's path for a query and a page. */
export function searchPath(query: string, page: number): string {
  const params = new URLSearchParams({ q: query, page: String(page) });
  return `${apiBase}${PathSearch}?${params.toString()}`;
}

/** The query key of a 7TV search page. */
export function searchKey(query: string, page: number) {
  return ["emoji", "search", query, page] as const;
}

/** Bytes in KiB, rounded up, as the bot counts them. */
export function kib(bytes: number): number {
  return Math.ceil(bytes / 1024);
}

/** The image types the file picker offers; the server decides by the bytes. */
export const imageTypes = "image/png,image/jpeg,image/gif,image/webp,image/avif";

const namePattern = new RegExp(`^[A-Za-z0-9_]{${MinName},${MaxName}}$`);

/** Whether a name is one Discord takes: 2–32 letters, digits or _. */
export function validName(name: string): boolean {
  return namePattern.test(name);
}

/** The name a file suggests: its name without the extension, other characters dropped. */
export function fileName(file: string): string {
  const dot = file.lastIndexOf(".");
  const stem = dot > 0 ? file.slice(0, dot) : file;
  return stem.replace(/[^A-Za-z0-9_]/g, "").slice(0, MaxName);
}

/** Whether a file is past the size Discord takes. */
export function tooLarge(size: number): boolean {
  return size > MaxImage;
}

/** The limit in KiB, for the refusal. */
export const maxImageKiB = MaxImage / 1024;

/** A server emoji's image on Discord's CDN, animated when it is. */
export function emojiImage(id: string, animated: boolean): string {
  const base = `https://cdn.discordapp.com/emojis/${encodeURIComponent(id)}.webp?size=64`;
  return animated ? `${base}&animated=true` : base;
}

/** POST /emoji's body for a candidate (a source and its ref) under a name. */
export function addBody(source: string, ref: string, name: string): AddEmoji {
  return { source, ref, name };
}

/** POST /emoji/upload's multipart body. */
export function uploadBody(name: string, file: File): FormData {
  const form = new FormData();
  form.set("name", name);
  form.set("file", file);
  return form;
}

/** A pause's end as the viewer's clock shows it: "14:05:09"; "" when it doesn't parse. */
export function pauseTime(iso: string): string {
  const v = Date.parse(iso);
  if (Number.isNaN(v)) {
    return "";
  }
  return new Date(v).toLocaleTimeString(undefined, {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}
