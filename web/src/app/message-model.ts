// What a member's message shows (ADR 0013 §6, §14), wherever staff read one: the message log, a
// honeypot hit.

/** An attachment as the bot kept it. */
export interface FileInfo {
  readonly id: string;
  readonly filename: string;
  readonly url: string;
  readonly size: number;
  /** "" when not known. */
  readonly contentType: string;
  /** When its link runs out, a hint; null when not known. */
  readonly expiresAt: string | null;
  /** The bot's own copy; absent or null without one. */
  readonly copy?: CopyInfo | null;
}

/** What became of the bot's copy of an attachment. */
export interface CopyInfo {
  /** stored, too_large, removed, or another reason there is none. */
  readonly state: string;
  /** On this origin; "" unless stored. */
  readonly url: string;
  /** In bytes; -1 for not known. */
  readonly size: number;
  /** "image" or "video", by its bytes; anything else is only downloaded. */
  readonly kind: string;
}

/** A copied image over this many bytes waits for a tap. */
export const tapOver = 2_000_000;

const cdnHost = "cdn.discordapp.com";

/** Whether `url` is on Discord's CDN over https: the one image host the CSP allows. */
export function onCdn(url: string): boolean {
  try {
    const u = new URL(url);
    return u.protocol === "https:" && u.hostname === cdnHost && u.port === "";
  } catch {
    return false;
  }
}

/** What an attachment shows: a preview, a link, a download, or its name and why there is no more. */
export type FileView =
  "image" | "tap" | "video" | "file" | "download" | "expired" | "tooLarge" | "removed";

/** Where `f` is read from: the bot's copy when there is one, else Discord. */
export function fileUrl(f: FileInfo): string {
  return f.copy?.state === "stored" ? f.copy.url : f.url;
}

/**
 * The view of `f` at `now`. The bot's copy comes first: a removed file is only named, a stored one
 * shown as what its bytes are, or downloaded when the browser can't show it. Without one: expired once its link's expiry has passed or its image
 * failed to load (Discord expired or removed it early), named too large if that is why there is no
 * copy; an image on the CDN previews (the CSP's one image host outside); anything else links.
 */
export function fileView(f: FileInfo, now: number, failed: boolean): FileView {
  if (f.copy?.state === "removed") {
    return "removed";
  }
  if (f.copy?.state === "stored") {
    return failed ? "download" : copyView(f.copy);
  }
  const ended = f.copy?.state === "too_large" ? "tooLarge" : "expired";
  if (failed) {
    return ended;
  }
  if (f.expiresAt !== null) {
    const at = Date.parse(f.expiresAt);
    if (!Number.isNaN(at) && at <= now) {
      return ended;
    }
  }
  return f.contentType.startsWith("image/") && onCdn(f.url) ? "image" : "file";
}

function copyView(c: CopyInfo): FileView {
  switch (c.kind) {
    case "image":
      return c.size > tapOver ? "tap" : "image";
    case "video":
      return "video";
    default:
      return "download";
  }
}

const sizeUnits = ["byte", "kilobyte", "megabyte", "gigabyte"] as const;

/** A file size in the viewer's locale: "240 kB", "4.2 MB". */
export function fileSize(bytes: number): string {
  let v = Math.max(0, bytes);
  let i = 0;
  while (v >= 1000 && i < sizeUnits.length - 1) {
    v /= 1000;
    i++;
  }
  return new Intl.NumberFormat(undefined, {
    style: "unit",
    unit: sizeUnits[i],
    unitDisplay: "short",
    maximumFractionDigits: i === 0 ? 0 : 1,
  }).format(v);
}

/** Whether a text is long enough to start collapsed. */
export function longText(text: string): boolean {
  return text.length > 700 || text.split("\n").length > 12;
}

/** Whether `url` may be linked: https only. */
export function linkable(url: string): boolean {
  try {
    return new URL(url).protocol === "https:";
  } catch {
    return false;
  }
}
