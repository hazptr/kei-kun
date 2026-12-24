import type { Embed } from "@/api/gen/reply";
import { type Caller, fillText, plainFills, tagFills } from "@/components/fill-ins";

/** `s` as the tag shows it to `who` without arguments (fillText). */
export function fillPlaceholders(s: string, who: Caller, later: boolean): string {
  return fillText(s, tagFills, who, later);
}

/** `e` with the placeholders of its texts and links filled. */
export function fillEmbed(e: Embed, who: Caller, later: boolean): Embed {
  const fill = (s: string) => fillPlaceholders(s, who, later);
  const plain = (s: string) => fillText(s, plainFills(tagFills), who, later);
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
    out.author = { ...e.author, name: plain(e.author.name) };
    if (e.author.icon_url !== undefined) {
      out.author.icon_url = fill(e.author.icon_url);
    }
  }
  if (e.footer !== undefined) {
    out.footer = { ...e.footer, text: plain(e.footer.text) };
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
