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
}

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

/** What an attachment shows: a preview, a link, or its name and Expired. */
export type FileView = "image" | "file" | "expired";

/**
 * The view of `f` at `now`: expired once its link's expiry has passed or its image failed to load
 * (Discord expired or removed it early); an image on the CDN previews (the CSP's one image host);
 * anything else links.
 */
export function fileView(f: FileInfo, now: number, failed: boolean): FileView {
  if (failed) {
    return "expired";
  }
  if (f.expiresAt !== null) {
    const at = Date.parse(f.expiresAt);
    if (!Number.isNaN(at) && at <= now) {
      return "expired";
    }
  }
  return f.contentType.startsWith("image/") && onCdn(f.url) ? "image" : "file";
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
