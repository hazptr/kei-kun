import { ExternalLink, File, History, MessagesSquare } from "lucide-react";
import {
  createContext,
  memo,
  type ReactNode,
  useCallback,
  useContext,
  useMemo,
  useState,
} from "react";
import { Link } from "react-router";
import { KindEdited, type MessageEntry, type MessageFile } from "@/api/gen/modlog";
import type { Person } from "@/api/gen/people";
import { dayLabel, fullTime } from "@/app/list";
import { t } from "@/app/strings";
import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { cn } from "@/lib/utils";
import { type DiffPart, diffWords } from "./diff";
import {
  displayText,
  fileSize,
  fileView,
  filterSearch,
  type Group,
  groupEntries,
  hasMatch,
  linkable,
  localDay,
  longText,
  type MessageFilters,
  markMatches,
  messageFilters,
  type Names,
  noFilters,
  personAvatar,
} from "./model";

// The message log as a chat (ADR 0013 §14): day dividers, one header per run of an author's
// entries, each entry with its kind, channel, time, text (an edit as a word diff with Before and
// After), files and links.

/**
 * Per-entry view state (Diff, Before or After; a long text expanded), kept by entry ID while the
 * log is shown, so it survives a group or day being rebuilt around the entry (a row prepended, a
 * page loaded).
 */
const EntryStore = createContext<Map<string, unknown>>(new Map());

function useEntryState<T>(key: string, initial: T): [T, (v: T) => void] {
  const store = useContext(EntryStore);
  const [value, setValue] = useState<T>(() => (store.has(key) ? (store.get(key) as T) : initial));
  const set = useCallback(
    (v: T) => {
      store.set(key, v);
      setValue(v);
    },
    [store, key],
  );
  return [value, set];
}

interface LogProps {
  readonly items: readonly MessageEntry[];
  readonly names: Names;
  /** The page's filters as the URL's search: links keep them. */
  readonly search: string;
}

/** The entries of every page loaded so far, newest first. */
export function MessageLog({ items, names, search }: LogProps) {
  const [store] = useState(() => new Map<string, unknown>());
  const days = useMemo(() => groupEntries(items), [items]);
  const now = new Date();
  const today = localDay(now.toISOString());
  const yesterday = localDay(
    new Date(now.getFullYear(), now.getMonth(), now.getDate() - 1).toISOString(),
  );
  const label = (day: string) => {
    if (day === today) {
      return t("messages.today");
    }
    return day === yesterday ? t("messages.yesterday") : dayLabel(day, now);
  };
  return (
    <EntryStore.Provider value={store}>
      <div className="flex flex-col rounded-lg border pb-2">
        {days.map((d) => (
          // Keyed by the first entry: a day can come twice when recorded times run out of step
          // with the order (a bulk delete across midnight).
          <section key={d.groups[0]?.entries[0]?.id} aria-label={label(d.day)}>
            <h2 className="flex items-center gap-3 px-3 pt-3 pb-1 font-medium text-muted-foreground text-xs before:h-px before:flex-1 before:bg-border after:h-px after:flex-1 after:bg-border">
              {label(d.day)}
            </h2>
            <ol>
              {d.groups.map((g) => (
                <li key={g.entries[0]?.id}>
                  <GroupView group={g} names={names} search={search} />
                </li>
              ))}
            </ol>
          </section>
        ))}
      </div>
    </EntryStore.Provider>
  );
}

const linkClass =
  "underline decoration-muted-foreground/50 underline-offset-4 hover:decoration-foreground";

/** A person's avatar, loaded lazily, their initial if it fails. */
function PersonAvatar({ id, person }: { readonly id: string; readonly person?: Person }) {
  const [failed, setFailed] = useState(false);
  const name = person?.name ?? "";
  if (failed) {
    return (
      <span className="mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground text-sm sm:size-10">
        {(name === "" ? id : name).slice(0, 1).toUpperCase()}
      </span>
    );
  }
  return (
    <img
      src={personAvatar(person ?? { id, avatar: "" })}
      alt=""
      loading="lazy"
      referrerPolicy="no-referrer"
      onError={() => setFailed(true)}
      className="mt-0.5 size-8 shrink-0 rounded-full bg-muted object-cover sm:size-10"
    />
  );
}

interface GroupProps {
  readonly group: Group;
  readonly names: Names;
  readonly search: string;
}

const GroupView = memo(function GroupView({ group, names, search }: GroupProps) {
  const id = group.authorId;
  const person: Person | undefined = id === null ? undefined : names.people[id];
  const name = person === undefined || person.name === "" ? (id ?? "") : person.name;
  const filters = messageFilters(new URLSearchParams(search));
  return (
    <div className="flex gap-3 px-3 py-2 sm:px-4">
      {id === null ? (
        <span className="mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-full bg-muted text-muted-foreground text-sm sm:size-10">
          ?
        </span>
      ) : (
        <PersonAvatar id={id} {...(person === undefined ? {} : { person })} />
      )}
      <div className="flex min-w-0 flex-1 flex-col gap-3">
        <div className="flex min-w-0 items-center gap-2">
          {id === null ? (
            <span className="font-semibold text-muted-foreground text-sm">
              {t("messages.notCached")}
            </span>
          ) : (
            <Link
              to={{ search: filterSearch({ ...filters, authors: [id], message: "" }).toString() }}
              aria-label={t("messages.filterBy", { name })}
              className={cn(
                "truncate font-semibold text-sm",
                linkClass,
                person?.name === "" && "font-mono",
              )}
            >
              {name}
            </Link>
          )}
          {person?.left === true && (
            <span className="text-muted-foreground text-xs">{t("messages.left")}</span>
          )}
        </div>
        {group.entries.map((e) => (
          <EntryView key={e.id} entry={e} names={names} search={search} />
        ))}
      </div>
    </div>
  );
});

function Tag({ tone, children }: { readonly tone?: "bad" | "warn"; readonly children: ReactNode }) {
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

// Phones get tap targets of at least 32 px; wider screens keep the compact sizes.
const tapButton = "h-8 sm:h-6";

interface EntryProps {
  readonly entry: MessageEntry;
  readonly names: Names;
  readonly search: string;
}

const EntryView = memo(function EntryView({ entry: e, names, search }: EntryProps) {
  const filters = messageFilters(new URLSearchParams(search));
  const edited = e.kind === KindEdited;
  const actions = (
    <>
      <Button variant="outline" size="xs" className={tapButton} asChild>
        <a href={e.jump} target="_blank" rel="noopener noreferrer">
          <ExternalLink aria-hidden />
          {edited ? t("messages.jump") : t("messages.openChannel")}{" "}
          <span className="sr-only">{t("link.newTab")}</span>
        </a>
      </Button>
      {filters.message === "" && (
        <Button variant="outline" size="xs" className={tapButton} asChild>
          <Link to={{ search: filterSearch({ ...noFilters, message: e.messageId }).toString() }}>
            <History aria-hidden />
            {t("messages.history")}
          </Link>
        </Button>
      )}
    </>
  );
  return (
    <article className="flex min-w-0 flex-col gap-2">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <Tag tone={edited ? "warn" : "bad"}>
          {edited ? t("messages.edited") : t("messages.deleted")}
        </Tag>
        {e.bulk && <Tag>{t("messages.bulk")}</Tag>}
        {/* An entry without an author says Not cached in its header already. */}
        {!e.cached && e.authorId !== null && <Tag>{t("messages.notCached")}</Tag>}
        <ChannelChip entry={e} names={names} filters={filters} />
        <EntryTime entry={e} />
      </div>
      {edited ? (
        <EditBody entry={e} names={names} q={filters.q} actions={actions} />
      ) : (
        <>
          <Text id={`${e.id}`} text={displayText(e.content, names)} q={filters.q} />
          <Files files={e.attachments} />
          <div className="flex flex-wrap items-center gap-1.5">{actions}</div>
        </>
      )}
    </article>
  );
});

function ChannelChip({
  entry: e,
  names,
  filters,
}: {
  readonly entry: MessageEntry;
  readonly names: Names;
  readonly filters: MessageFilters;
}) {
  const id = e.parentId ?? e.channelId;
  const channel = names.channels.get(id);
  const name = `#${channel?.name ?? id}`;
  const thread = e.parentId === null ? undefined : (names.threads[e.channelId] ?? "");
  return (
    <Link
      to={{ search: filterSearch({ ...filters, channels: [id], message: "" }).toString() }}
      aria-label={t("messages.filterBy", { name })}
      className="inline-flex h-8 max-w-64 items-center gap-1 rounded bg-muted px-2 text-xs hover:bg-accent sm:h-5 sm:px-1.5"
    >
      <span className={cn("truncate", channel === undefined && "font-mono")}>{name}</span>
      {thread !== undefined && (
        <>
          <MessagesSquare aria-hidden className="size-3 shrink-0 text-muted-foreground" />
          {thread === "" ? (
            <span className="sr-only">{t("messages.thread")}</span>
          ) : (
            <span className="truncate text-muted-foreground">{thread}</span>
          )}
        </>
      )}
    </Link>
  );
}

/** The time of the delete or edit; on hover and tap, when the message was sent and when it went. */
function EntryTime({ entry: e }: { readonly entry: MessageEntry }) {
  const at = Date.parse(e.at);
  const short = Number.isNaN(at)
    ? e.at
    : new Date(at).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
  const when = t(e.kind === KindEdited ? "messages.editedAt" : "messages.deletedAt", {
    time: fullTime(e.at),
  });
  return (
    <Popover>
      <PopoverTrigger asChild>
        <button
          type="button"
          className="h-8 cursor-default px-1 text-muted-foreground text-xs sm:h-5 sm:px-0"
          title={when}
        >
          <time dateTime={e.at}>{short}</time>
        </button>
      </PopoverTrigger>
      <PopoverContent className="flex w-auto flex-col gap-1 px-3 py-2 text-sm">
        <span>{t("messages.sent", { time: fullTime(e.sentAt) })}</span>
        <span>{when}</span>
      </PopoverContent>
    </Popover>
  );
}

/** `text` with the search's matches marked. */
function Matches({ text, q }: { readonly text: string; readonly q: string }) {
  return (
    <>
      {markMatches(text, q).map((m, i) =>
        m.match ? (
          // biome-ignore lint/suspicious/noArrayIndexKey: runs of one text, never reordered
          <mark key={i} className="rounded-sm bg-yellow-300/70 text-inherit dark:bg-yellow-500/40">
            {m.text}
          </mark>
        ) : (
          // biome-ignore lint/suspicious/noArrayIndexKey: runs of one text, never reordered
          <span key={i}>{m.text}</span>
        ),
      )}
    </>
  );
}

/**
 * Text that starts collapsed when it is long, with More and Less; it starts open when the search
 * matches it, so the match shows. `id` keeps its state per entry and text.
 */
function Text({
  id,
  text,
  q,
  children,
}: {
  readonly id: string;
  readonly text: string;
  readonly q: string;
  readonly children?: ReactNode;
}) {
  const long = longText(text);
  const [open, setOpen] = useEntryState(`${id}:open`, long && hasMatch(text, q));
  if (text === "") {
    return null;
  }
  return (
    <div className="flex flex-col items-start gap-1">
      <p
        className={cn(
          "w-full whitespace-pre-wrap break-words text-sm leading-relaxed",
          long && !open && "line-clamp-8",
        )}
      >
        {children ?? <Matches text={text} q={q} />}
      </p>
      {long && (
        <Button
          variant="link"
          size="xs"
          className={cn("px-0", tapButton)}
          onClick={() => setOpen(!open)}
        >
          {open ? t("messages.less") : t("messages.more")}
        </Button>
      )}
    </div>
  );
}

type View = "diff" | "before" | "after";

function EditBody({
  entry: e,
  names,
  q,
  actions,
}: {
  readonly entry: MessageEntry;
  readonly names: Names;
  readonly q: string;
  readonly actions: ReactNode;
}) {
  const before = displayText(e.content, names);
  const after = displayText(e.after ?? "", names);
  const parts = useMemo(
    () => (e.cached ? diffWords(before, after) : null),
    [e.cached, before, after],
  );
  const [picked, setView] = useEntryState<View>(`${e.id}:view`, "diff");
  // Without a diff (over the cap) Diff isn't offered; the text after shows instead.
  const view: View = parts === null && picked === "diff" ? "after" : picked;
  const afterFiles = e.afterAttachments ?? [];
  if (!e.cached) {
    // The text before is unknown: only the text after.
    return (
      <>
        <Text id={`${e.id}:after`} text={after} q={q} />
        <Files files={afterFiles} />
        <div className="flex flex-wrap items-center gap-1.5">{actions}</div>
      </>
    );
  }
  const kept = new Set(afterFiles.map((f) => f.id));
  const dropped = e.attachments.filter((f) => !kept.has(f.id));
  return (
    <>
      {view === "diff" && parts !== null && (
        <Text id={`${e.id}:diff`} text={after.length > before.length ? after : before} q={q}>
          <DiffText parts={parts} q={q} />
        </Text>
      )}
      {view === "before" && <Text id={`${e.id}:before`} text={before} q={q} />}
      {view === "after" && <Text id={`${e.id}:after`} text={after} q={q} />}
      {view === "diff" && (
        <Files files={[...afterFiles, ...dropped]} removed={new Set(dropped.map((f) => f.id))} />
      )}
      {view === "before" && <Files files={e.attachments} />}
      {view === "after" && <Files files={afterFiles} />}
      <div className="flex flex-wrap items-center gap-1.5">
        <ToggleGroup
          type="single"
          variant="outline"
          size="sm"
          spacing={0}
          aria-label={t("messages.view")}
          value={view}
          onValueChange={(v) => {
            if (v === "diff" || v === "before" || v === "after") {
              setView(v);
            }
          }}
        >
          {parts !== null && (
            <ToggleGroupItem value="diff" className="h-8 text-xs sm:h-6">
              {t("messages.diff")}
            </ToggleGroupItem>
          )}
          <ToggleGroupItem value="before" className="h-8 text-xs sm:h-6">
            {t("messages.before")}
          </ToggleGroupItem>
          <ToggleGroupItem value="after" className="h-8 text-xs sm:h-6">
            {t("messages.after")}
          </ToggleGroupItem>
        </ToggleGroup>
        {actions}
      </div>
    </>
  );
}

/**
 * A change made only of whitespace, made visible: ↵ for a line break (an added one breaks the
 * line too), · for a space, → for a tab.
 */
function visibleSpace(text: string, added: boolean): string {
  return text.replace(/\r?\n|\t| /g, (c) => {
    if (c === " ") {
      return "·";
    }
    if (c === "\t") {
      return "→";
    }
    return added ? `↵${c}` : "↵";
  });
}

/**
 * A word diff: removed words struck through in red, added ones underlined in green, each
 * announced as removed or added; the search's matches marked inside.
 */
export function DiffText({
  parts,
  q,
}: {
  readonly parts: readonly DiffPart[];
  readonly q: string;
}) {
  return (
    <>
      {parts.map((p, i) => {
        const key = `${i}-${p.op}`;
        const blank = p.text.trim() === "";
        if (p.op === "del") {
          return (
            <del
              key={key}
              className="mx-px rounded-sm bg-red-500/15 px-0.5 text-red-700 line-through decoration-red-700/70 dark:text-red-400 dark:decoration-red-400/70"
            >
              <span className="sr-only">{t("messages.removed")} </span>
              {blank ? visibleSpace(p.text, false) : <Matches text={p.text} q={q} />}
            </del>
          );
        }
        if (p.op === "add") {
          return (
            <ins
              key={key}
              className="mx-px rounded-sm bg-emerald-500/15 px-0.5 text-emerald-800 underline decoration-emerald-600/60 underline-offset-2 dark:text-emerald-400 dark:decoration-emerald-400/60"
            >
              <span className="sr-only">{t("messages.added")} </span>
              {blank ? visibleSpace(p.text, true) : <Matches text={p.text} q={q} />}
            </ins>
          );
        }
        return <Matches key={key} text={p.text} q={q} />;
      })}
    </>
  );
}

function Files({
  files,
  removed,
}: {
  readonly files: readonly MessageFile[];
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
export function FileItem({
  file: f,
  removed,
}: {
  readonly file: MessageFile;
  readonly removed: boolean;
}) {
  const [failed, setFailed] = useState(false);
  const view = fileView(f, Date.now(), failed);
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
          <span className={cn(removed && "line-through")}>{f.filename}</span>
          <span>{size}</span>
        </figcaption>
      </figure>
    );
  }
  const name = <span className={cn("truncate", removed && "line-through")}>{f.filename}</span>;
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
