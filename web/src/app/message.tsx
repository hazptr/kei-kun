import { File } from "lucide-react";
import { type ReactNode, useState } from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { useNow } from "./clock";
import { type FileInfo, fileSize, fileView, linkable, longText } from "./message-model";
import { t } from "./strings";

// The parts of a member's message wherever staff read one: its text, plain, and its attachments.

export const linkClass =
  "underline decoration-muted-foreground/50 underline-offset-4 hover:decoration-foreground";

/** Phones get tap targets of at least 32 px; wider screens keep the compact sizes. */
export const tapButton = "h-8 sm:h-6";

/** A small label beside a message or on a file. */
export function Tag({
  tone,
  children,
}: {
  readonly tone?: "bad" | "warn";
  readonly children: ReactNode;
}) {
  return (
    <span
      className={cn(
        "inline-flex h-5 items-center rounded px-1.5 font-medium text-xs",
        tone === "bad" && "bg-destructive/15 text-destructive",
        tone === "warn" && "bg-amber-500/15 text-amber-700 dark:text-amber-400",
        tone === undefined && "bg-muted text-muted-foreground",
      )}
    >
      {children}
    </span>
  );
}

/** A message's text as text, line breaks kept; a long one collapsed, with More and Less. */
export function MessageText({
  text,
  open,
  onOpenChange,
  children = text,
}: {
  readonly text: string;
  readonly open: boolean;
  readonly onOpenChange: (open: boolean) => void;
  /** The text marked up; default as it is. */
  readonly children?: ReactNode;
}) {
  if (text === "") {
    return null;
  }
  const long = longText(text);
  return (
    <div className="flex flex-col items-start gap-1">
      <p
        className={cn(
          "w-full whitespace-pre-wrap break-words text-sm leading-relaxed",
          long && !open && "line-clamp-8",
        )}
      >
        {children}
      </p>
      {long && (
        <Button
          variant="link"
          size="xs"
          className={cn("px-0", tapButton)}
          onClick={() => onOpenChange(!open)}
        >
          {open ? t("messages.less") : t("messages.more")}
        </Button>
      )}
    </div>
  );
}

/** A message's attachments. */
export function Files({
  files,
  removed,
}: {
  readonly files: readonly FileInfo[];
  readonly removed?: ReadonlySet<string>;
}) {
  if (files.length === 0) {
    return null;
  }
  return (
    <ul className="flex flex-col gap-2">
      {files.map((f) => (
        <li key={f.id}>
          <FileItem file={f} removed={removed?.has(f.id) === true} />
        </li>
      ))}
    </ul>
  );
}

/**
 * An attachment: an image previewed from the CDN, a file linked, or, once its link has expired or
 * the image failed to load, its name, size and Expired.
 */
function FileItem({ file: f, removed }: { readonly file: FileInfo; readonly removed: boolean }) {
  const [failed, setFailed] = useState(false);
  const view = fileView(f, useNow(), failed);
  const size = fileSize(f.size);
  if (view === "image") {
    return (
      <figure className="flex flex-col items-start gap-1">
        <a href={f.url} target="_blank" rel="noopener noreferrer" className="block">
          <img
            src={f.url}
            alt={f.filename}
            loading="lazy"
            referrerPolicy="no-referrer"
            onError={() => setFailed(true)}
            className={cn(
              "max-h-64 max-w-full rounded-md border object-contain sm:max-w-sm",
              removed && "border-destructive opacity-60",
            )}
          />
        </a>
        <figcaption className="flex gap-2 text-muted-foreground text-xs">
          <span className={cn("wrap-anywhere min-w-0", removed && "line-through")}>
            {f.filename}
          </span>
          <span className="shrink-0">{size}</span>
        </figcaption>
      </figure>
    );
  }
  const name = (
    <span className={cn("block truncate", removed && "line-through")}>{f.filename}</span>
  );
  return (
    <div
      className={cn(
        "flex max-w-md items-center gap-2 rounded-md border px-3 py-2 text-sm",
        removed && "border-destructive/50",
      )}
    >
      <File aria-hidden className="size-4 shrink-0 text-muted-foreground" />
      {view === "file" && linkable(f.url) ? (
        <a
          href={f.url}
          target="_blank"
          rel="noopener noreferrer"
          className={cn("min-w-0 flex-1", linkClass)}
        >
          {name} <span className="sr-only">{t("link.newTab")}</span>
        </a>
      ) : (
        <span className="flex min-w-0 flex-1">{name}</span>
      )}
      <span className="shrink-0 text-muted-foreground text-xs">{size}</span>
      {view === "expired" && <Tag>{t("messages.expired")}</Tag>}
    </div>
  );
}
