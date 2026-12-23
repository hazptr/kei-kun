import type { Embed } from "@/api/gen/reply";

// The placeholders a preview fills (internal/tags/placeholders.go fills those of a message).

/** The viewer, as a tag they call shows them, and when. */
export interface Caller {
  readonly id: string;
  readonly name: string;
  readonly avatar: string;
  /** Now, in ms. */
  readonly now: number;
}

const placeholder =
  /\{(?:user|mention|channel|avatar|date|args(?:_url)?(?::[^{}\n]*)?|random:[^{}\n]*)\}/g;

/**
 * `s` as the tag shows it to `who` without arguments. What the preview can't know stays as written:
 * {channel}, {args} and {args_url} without a default. {random:…} is its first choice. `later`: the
 * placeholders a tag flagged for review sends as written are filled too.
 */
export function fillPlaceholders(s: string, who: Caller, later: boolean): string {
  return s.replace(placeholder, (token) => {
    switch (token) {
      case "{user}":
        return escapeMarkdown(who.name);
      case "{mention}":
        return `<@${who.id}>`;
      case "{avatar}":
        return who.avatar;
      case "{channel}":
      case "{args}":
      case "{args_url}":
        return token;
    }
    if (!later) {
      return token;
    }
    if (token === "{date}") {
      return `<t:${Math.floor(who.now / 1000)}:D>`;
    }
    const colon = token.indexOf(":");
    const value = token.slice(colon + 1, -1);
    if (token.startsWith("{random:")) {
      const choices = value.split("|");
      return choices.length < 2 ? token : (choices[0] ?? "").trim();
    }
    return token.startsWith("{args_url:") ? encodeArgs(value.trim()) : value.trim();
  });
}

/** `e` with the placeholders of its texts and links filled. */
export function fillEmbed(e: Embed, who: Caller, later: boolean): Embed {
  const fill = (s: string) => fillPlaceholders(s, who, later);
  const out: Embed = { ...e };
  if (e.title !== undefined) {
    out.title = fill(e.title);
  }
  if (e.description !== undefined) {
    out.description = fill(e.description);
  }
  if (e.url !== undefined) {
    out.url = fill(e.url);
  }
  if (e.fields !== undefined) {
    out.fields = e.fields.map((f) => ({ ...f, name: fill(f.name), value: fill(f.value) }));
  }
  if (e.author !== undefined) {
    out.author = { ...e.author, name: fill(e.author.name) };
    if (e.author.icon_url !== undefined) {
      out.author.icon_url = fill(e.author.icon_url);
    }
  }
  if (e.footer !== undefined) {
    out.footer = { ...e.footer, text: fill(e.footer.text) };
    if (e.footer.icon_url !== undefined) {
      out.footer.icon_url = fill(e.footer.icon_url);
    }
  }
  if (e.image !== undefined) {
    out.image = { url: fill(e.image.url) };
  }
  if (e.thumbnail !== undefined) {
    out.thumbnail = { url: fill(e.thumbnail.url) };
  }
  return out;
}

/** A name so that it shows as it is (internal/discordfmt.Escape). */
function escapeMarkdown(s: string): string {
  return s
    .replace(/[\\*_~`|>[\]]/g, "\\$&")
    .replace(/^([ \t]*)([#-])/gm, "$1\\$2")
    .replace(/^([ \t]*\d+)\./gm, "$1\\.");
}

/** At most this many encoded characters of {args_url} (maxArgsURL). */
const maxArgsUrl = 500;

/** `s` as {args_url} encodes it: all but ASCII letters, digits, "-" and ".". */
function encodeArgs(s: string): string {
  let out = "";
  for (const c of s) {
    let part = c;
    if (!/^[A-Za-z0-9.-]$/.test(c)) {
      part = "";
      for (const b of new TextEncoder().encode(c)) {
        part += `%${b.toString(16).toUpperCase().padStart(2, "0")}`;
      }
    }
    if (out.length + part.length > maxArgsUrl) {
      break;
    }
    out += part;
  }
  return out;
}
