import { useQuery } from "@tanstack/react-query";
import { Fragment, type ReactNode } from "react";
import { CountMark, type Notice, PathNotice, PathNoticePicture } from "@/api/gen/antispam";
import { useApi } from "@/app/api";
import { ErrorState } from "@/app/states";
import { t } from "@/app/strings";
import { Skeleton } from "@/components/ui/skeleton";
import type { PreviewProps } from "./page";

// The honeypot notice as Discord shows it (ADR 0021), from the form as it stands: the texts left
// empty are the server's defaults for the action chosen, the counter the bans now plus the
// starting count.

const base = "/api/m/antispam";
export const noticePath = `${base}${PathNotice}`;
export const picturePath = `${base}${PathNoticePicture}`;

/**
 * The markdown the preview shows, as Discord reads it: bold, underline, strikethrough, italic and
 * code, not nested. A link and a character after a backslash are text; `_` is italic around whole
 * words only, `*` not next to a space, so names and lists stay as written.
 */
const markup = new RegExp(
  [
    /(https?:\/\/[^\s<]+)/,
    /\\([^0-9A-Za-z\s])/,
    /`(.+?)`/,
    /\*\*((?:\\.|[^\\])+?)\*\*(?!\*)/,
    /__((?:\\.|[^\\])+?)__(?!_)/,
    /~~((?:\\.|[^\\])+?)~~/,
    /\*(?!\s)((?:\\.|\s+(?=[^\s*])|[^\s*\\])+?)\*(?!\*)/,
    /\b_((?:\\.|[^\\_])+?)_\b/,
  ]
    .map((r) => r.source)
    .join("|"),
  "gs",
);

/** `text` without the backslashes that escape a character. */
const unescaped = (text: string) => text.replace(/\\([^0-9A-Za-z\s])/g, "$1");

/** `text` with Discord's inline markdown applied. */
export function inline(text: string): ReactNode[] {
  const out: ReactNode[] = [];
  let from = 0;
  for (const m of text.matchAll(markup)) {
    const [all, link, char, code, bold, under, strike, star, line] = m;
    out.push(text.slice(from, m.index));
    from = m.index + all.length;
    const plain = link ?? char;
    if (plain !== undefined) {
      out.push(plain);
      continue;
    }
    out.push(
      <Fragment key={m.index}>
        {bold !== undefined ? (
          <strong className="font-semibold text-foreground">{unescaped(bold)}</strong>
        ) : under !== undefined ? (
          <u>{unescaped(under)}</u>
        ) : strike !== undefined ? (
          <s>{unescaped(strike)}</s>
        ) : code !== undefined ? (
          <code>{code}</code>
        ) : (
          <em>{unescaped(star ?? line ?? "")}</em>
        )}
      </Fragment>,
    );
  }
  out.push(text.slice(from));
  return out;
}

const text = (v: unknown) => (typeof v === "string" ? v.trim() : "");

/** The counter's number: the starting count as typed (0 until it reads) plus the bans. */
function total(start: unknown, bans: number): string {
  const s = text(start);
  return String((/^\d+$/.test(s) ? Number(s) : 0) + bans);
}

export function HoneypotCard({ setting }: PreviewProps) {
  const api = useApi();
  const shown = setting("honeypot_notice") === true;
  const notice = useQuery({
    queryKey: ["antispam", "notice"],
    queryFn: ({ signal }) => api.get<Notice>(noticePath, signal),
    enabled: shown,
  });
  if (!shown) {
    return null;
  }
  if (notice.data === undefined) {
    return notice.isPending ? (
      <Skeleton className="h-40 w-full max-w-xl" />
    ) : (
      <ErrorState error={notice.error} onRetry={() => void notice.refetch()} />
    );
  }
  const d = notice.data;
  const softban = setting("honeypot_action") === "softban";
  const color = text(setting("honeypot_notice_color"));
  const image = text(setting("honeypot_notice_image"));
  const accent = /^#[0-9a-f]{6}$/i.test(color) ? color : undefined;
  return (
    <figure
      aria-label={t("settings.preview")}
      className="flex w-full max-w-xl flex-col gap-3 rounded-lg border bg-muted/50 p-4"
      style={accent === undefined ? undefined : { borderLeftColor: accent, borderLeftWidth: "4px" }}
    >
      <div className="flex items-start gap-4">
        <div className="flex min-w-0 flex-1 flex-col gap-1.5">
          <div className="break-words font-bold text-xl leading-6">
            {inline(text(setting("honeypot_notice_heading")) || d.heading)}
          </div>
          <div className="whitespace-pre-wrap break-words text-muted-foreground">
            {inline(text(setting("honeypot_notice_text")) || (softban ? d.textSoftban : d.textBan))}
          </div>
        </div>
        <Picture url={image} alt={d.alt} />
      </div>
      {setting("honeypot_notice_counter") === true && (
        <div className="inline-flex h-8 items-center gap-2 self-start rounded-lg border bg-muted px-3 font-medium text-sm">
          <span aria-hidden>🍯</span>
          {d.counter.replace(CountMark, total(setting("honeypot_notice_count_start"), d.bans))}
        </div>
      )}
    </figure>
  );
}

/** The card's picture: the bot's own, a link on Discord's CDN (the page's policy allows no other
 * site), else the link in a box. */
function Picture({ url, alt }: { readonly url: string; readonly alt: string }) {
  if (url === "" || url.startsWith("https://cdn.discordapp.com/")) {
    return (
      <img
        src={url === "" ? picturePath : url}
        alt={alt}
        className="size-20 shrink-0 rounded-lg object-cover"
      />
    );
  }
  return (
    <span className="flex size-20 shrink-0 items-center justify-center overflow-hidden break-all rounded-lg border p-1 text-center text-muted-foreground text-xs">
      {url}
    </span>
  );
}
