import { File } from "lucide-react";
import { type ReactNode, useState } from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { useNow } from "./clock";
import {
  type FileInfo,
  type FileView,
  fileSize,
  fileUrl,
  fileView,
  linkable,
  longText,
} from "./message-model";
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
        "inline-flex h-5 shrink-0 items-center rounded px-1.5 font-medium text-xs",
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

interface FilesProps {
  readonly files: readonly FileInfo[];
  /** The files an edit took away. */
  readonly removed?: ReadonlySet<string>;
  /** What the viewer may do with a file, beside it. */
  readonly action?: (f: FileInfo) => ReactNode;
}

/** A message's attachments. */
export function Files({ files, removed, action }: FilesProps) {
  if (files.length === 0) {
    return null;
  }
  return (
    <ul className="flex flex-col gap-2">
      {files.map((f) => (
        <li key={f.id}>
          <FileItem file={f} removed={removed?.has(f.id) === true} action={action?.(f)} />
        </li>
      ))}
    </ul>
  );
}

interface FileProps {
  readonly file: FileInfo;
  readonly removed: boolean;
  readonly action: ReactNode;
}

/**
 * An attachment: an image or a video shown, from the bot's copy or Discord's CDN; a file linked; or,
 * once there is nothing to show, its name, size and why.
 */
function FileItem({ file: f, removed, action }: FileProps) {
  // By address: a copy that went leaves Discord's link, which may still work.
  const [failed, setFailed] = useState("");
  const [tapped, setTapped] = useState(false);
  const url = fileUrl(f);
  const view = fileView(f, useNow(), failed === url);
  if (view === "image" || view === "video" || (view === "tap" && tapped)) {
    const look = cn(
      "max-h-64 max-w-full rounded-md border object-contain sm:max-w-sm",
      removed && "border-destructive opacity-60",
    );
    return (
      <figure className="flex flex-col items-start gap-1">
        {view === "video" ? (
          // biome-ignore lint/a11y/useMediaCaption: a member's upload has no captions
          <video
            src={url}
            controls
            preload="none"
            playsInline
            aria-label={f.filename}
            onError={() => setFailed(url)}
            className={cn(look, "aspect-video w-full bg-muted")}
          />
        ) : (
          <a href={url} target="_blank" rel="noopener noreferrer" className="block">
            <img
              src={url}
              alt={f.filename}
              loading="lazy"
              referrerPolicy="no-referrer"
              onError={() => setFailed(url)}
              className={look}
            />
          </a>
        )}
        <figcaption className="flex max-w-full items-center gap-2 text-muted-foreground text-xs">
          <span className={cn("wrap-anywhere min-w-0", removed && "line-through")}>
            {f.filename}
          </span>
          <span className="shrink-0">{fileSize(f.size)}</span>
          {removed && <Tag tone="bad">{t("messages.takenOff")}</Tag>}
          {action}
        </figcaption>
      </figure>
    );
  }
  return (
    <div
      className={cn(
        "flex max-w-md items-center gap-2 rounded-md border px-3 py-2 text-sm",
        removed && "border-destructive/50",
      )}
    >
      <File aria-hidden className="size-4 shrink-0 text-muted-foreground" />
      <FileName file={f} view={view} removed={removed} />
      <span className="shrink-0 text-muted-foreground text-xs">{fileSize(f.size)}</span>
      {view === "tap" && (
        <Button variant="outline" size="xs" className={tapButton} onClick={() => setTapped(true)}>
          {t("messages.tapToLoad")}
        </Button>
      )}
      {removed && <Tag tone="bad">{t("messages.takenOff")}</Tag>}
      {view === "expired" && <Tag>{t("messages.expired")}</Tag>}
      {view === "tooLarge" && <Tag>{t("messages.tooLarge")}</Tag>}
      {view === "removed" && <Tag>{t("messages.fileRemoved")}</Tag>}
      {action}
    </div>
  );
}

/** A file's name: a link to Discord, a download of the copy, or text once there is neither. */
function FileName({
  file: f,
  view,
  removed,
}: {
  readonly file: FileInfo;
  readonly view: FileView;
  readonly removed: boolean;
}) {
  const name = (
    <span className={cn("block truncate", removed && "line-through")}>{f.filename}</span>
  );
  if (view === "download") {
    return (
      <a href={fileUrl(f)} download={f.filename} className={cn("min-w-0 flex-1", linkClass)}>
        {name}
      </a>
    );
  }
  if (view === "file" && linkable(f.url)) {
    return (
      <a
        href={f.url}
        target="_blank"
        rel="noopener noreferrer"
        className={cn("min-w-0 flex-1", linkClass)}
      >
        {name} <span className="sr-only">{t("link.newTab")}</span>
      </a>
    );
  }
  return <span className="flex min-w-0 flex-1">{name}</span>;
}
