import { useQuery } from "@tanstack/react-query";
import { LoaderCircle, Search, XIcon } from "lucide-react";
import { Dialog } from "radix-ui";
import {
  type CSSProperties,
  createContext,
  type KeyboardEvent,
  type ReactNode,
  use,
  useContext,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from "react";
import { useLocation, useNavigate } from "react-router";
import type { Person } from "@/api/gen/people";
import { Button } from "@/components/ui/button";
import { useSidebar } from "@/components/ui/sidebar";
import { cn } from "@/lib/utils";
import { groupsQuery } from "@/sections/settings/queries";
import { accessQuery, CapUse } from "./access-model";
import { useApi } from "./api";
import { hasSection, settingsTab } from "./features";
import { ModeMark, useModules } from "./modes";
import { memberPath, PersonAvatar, useMemberSearch } from "./people";
import { type Entry, entriesOf, find } from "./search-index";
import { SectionsContext } from "./sections";
import { useSession } from "./session";
import { type MessageId, t } from "./strings";

// The dashboard's one search (ADR 0032 §10): the box in the menu, the icon in the top bar, "/" and Ctrl or
// Cmd+K open the same dialog.

const OpenContext = createContext<() => void>(() => undefined);

/** Whether a key press belongs to a field (typing there), not to the page. */
function typing(target: EventTarget | null): boolean {
  return (
    target instanceof HTMLElement &&
    (target.isContentEditable || ["INPUT", "TEXTAREA", "SELECT"].includes(target.tagName))
  );
}

export function SearchProvider({ children }: { readonly children: ReactNode }) {
  const [open, setOpen] = useState(false);
  useEffect(() => {
    const onKey = (e: globalThis.KeyboardEvent) => {
      const slash = e.key === "/" && !e.ctrlKey && !e.metaKey && !e.altKey && !typing(e.target);
      const k = e.key.toLowerCase() === "k" && (e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey;
      if (!slash && !k) {
        return;
      }
      e.preventDefault();
      if (document.querySelector("[role=dialog],[role=alertdialog]") === null) {
        setOpen(true);
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  return (
    <OpenContext value={() => setOpen(true)}>
      {children}
      <SearchDialog open={open} onOpenChange={setOpen} />
    </OpenContext>
  );
}

/** The box in the menu, which opens the search; `before` closes the menu of a phone. */
export function SearchBox({ before }: { readonly before: () => void }) {
  const open = use(OpenContext);
  return (
    <Button
      variant="outline"
      className="w-full justify-start gap-2 bg-background px-2.5 font-normal text-muted-foreground max-md:h-11"
      aria-keyshortcuts="/ Control+K Meta+K"
      onClick={() => {
        before();
        open();
      }}
    >
      <Search aria-hidden />
      {t("search.title")}
      <kbd aria-hidden className="ml-auto rounded border px-1.5 font-mono text-xs max-md:hidden">
        {t("search.shortcut")}
      </kbd>
    </Button>
  );
}

/** In the top bar while the menu with its box isn't there. */
export function SearchIcon() {
  const open = use(OpenContext);
  const { isMobile, state } = useSidebar();
  return isMobile || state === "collapsed" ? (
    <Button
      variant="ghost"
      size="icon"
      className="max-md:size-11"
      aria-label={t("search.title")}
      onClick={open}
    >
      <Search aria-hidden />
    </Button>
  ) : null;
}

function SearchDialog({
  open,
  onOpenChange,
}: {
  readonly open: boolean;
  readonly onOpenChange: (open: boolean) => void;
}) {
  const navigate = useNavigate();
  const { pathname, hash } = useLocation();
  const here = pathname + hash;
  const from = useRef<Element | null>(null);
  const picked = useRef<string | undefined>(undefined);
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-50 bg-black/50" />
        <Dialog.Content
          data-slot="search"
          aria-describedby={undefined}
          onOpenAutoFocus={() => {
            from.current = document.activeElement;
          }}
          onCloseAutoFocus={(e) => {
            e.preventDefault();
            // What opened it may be gone with the phone's menu; with "/" it may be nothing.
            const back =
              from.current?.isConnected === true
                ? from.current
                : document.querySelector("[data-sidebar=trigger]");
            if (back !== document.body) {
              (back as HTMLElement | null)?.focus();
            }
            // Then the page: what the link is about takes the focus there.
            const to = picked.current;
            picked.current = undefined;
            if (to !== undefined) {
              void navigate(to, { replace: to === here });
            }
          }}
          className="fixed top-0 left-1/2 z-50 flex w-full max-w-xl -translate-x-1/2 flex-col overflow-hidden bg-popover text-popover-foreground text-sm shadow-lg outline-none ring-1 ring-foreground/10 max-md:rounded-b-xl md:top-[12vh] md:rounded-xl"
        >
          <Dialog.Title className="sr-only">{t("search.title")}</Dialog.Title>
          <Panel
            onPick={(to) => {
              picked.current = to;
              onOpenChange(false);
            }}
          />
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

/** The height the on-screen keyboard leaves. */
function useRoom(): number {
  const [height, setHeight] = useState(() => window.visualViewport?.height ?? window.innerHeight);
  useEffect(() => {
    const view = window.visualViewport;
    const read = () => setHeight(view?.height ?? window.innerHeight);
    view?.addEventListener("resize", read);
    return () => view?.removeEventListener("resize", read);
  }, []);
  return height;
}

/** Everything the viewer can open, read when the search opens if a page hasn't. */
function useEntries(): {
  readonly entries: readonly Entry[];
  readonly ready: boolean;
  readonly failed: boolean;
} {
  const { me } = useSession();
  const api = useApi();
  const sections = useContext(SectionsContext);
  const once = { staleTime: 30_000, refetchInterval: false } as const;
  const [maySettings, mayAccess] = [hasSection(me, settingsTab), me.caps.includes(CapUse)];
  const settings = useQuery({ ...groupsQuery(api), ...once, enabled: maySettings });
  const access = useQuery({ ...accessQuery(api), ...once, enabled: mayAccess });
  const entries = useMemo(
    () => entriesOf({ me, sections, settings: settings.data, access: access.data }),
    [me, sections, settings.data, access.data],
  );
  const failed = [settings, access].some((q) => q.data === undefined && q.isError);
  const loading =
    (maySettings && settings.data === undefined && !settings.isError) ||
    (mayAccess && access.data === undefined && !access.isError);
  return { entries, ready: !loading, failed };
}

/** A result: an entry, or a member. */
interface Row {
  readonly key: string;
  readonly kind: MessageId;
  readonly label: string;
  readonly where: readonly string[];
  readonly to: string;
  readonly mode: string | undefined;
  readonly next: string | undefined;
  readonly person: Person | undefined;
}

const kindLabels = {
  pages: "search.pages",
  settings: "search.settings",
  access: "search.access",
} as const;

const placeText = (where: readonly string[]): string =>
  where.reduce((place, part) => (place === "" ? part : t("search.in", { place, part })), "");

function memberRow(p: Person): Row {
  return {
    key: p.id,
    kind: "search.members",
    label: p.name === "" ? p.id : p.name,
    where: p.left ? [t("people.left")] : [],
    to: memberPath(p.id),
    mode: undefined,
    next: undefined,
    person: p,
  };
}

function Panel({ onPick }: { readonly onPick: (to: string) => void }) {
  const { me } = useSession();
  const { entries, ready, failed } = useEntries();
  const modules = useModules().data?.features;
  const room = useRoom();
  const base = useId();
  const box = useRef<HTMLDivElement>(null);
  const [text, setText] = useState("");
  const [active, setActive] = useState(0);
  const q = text.trim();
  const mayMembers = me.caps.includes(CapUse);
  const members = useMemberSearch(text, mayMembers);
  const found = useMemo(() => (ready ? find(entries, q) : []), [ready, entries, q]);
  const rows: Row[] = [
    ...found.map((e) => ({
      key: `${e.to} ${e.label}`,
      kind: kindLabels[e.kind],
      label: e.label,
      where: e.where,
      to: e.to,
      mode: e.feature?.mode,
      next: modules?.find((m) => m.name === e.feature?.name)?.stored,
      person: undefined,
    })),
    // Last, so their later answer moves nothing.
    ...(ready && q !== "" && members.q === q ? (members.found.data?.items ?? []) : []).map(
      memberRow,
    ),
  ];
  const settled = ready && members.settled;
  const current = Math.min(active, rows.length - 1);
  const problem = failed || (members.q === q && members.found.isError);
  const status =
    q === ""
      ? undefined
      : problem
        ? t("search.failed")
        : settled && rows.length === 0
          ? t("search.nothing")
          : undefined;
  const option = (i: number) => `${base}-o${i}`;
  const move = (i: number) => {
    setActive(i);
    document.getElementById(option(i))?.scrollIntoView?.({ block: "nearest" });
  };
  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    // Safari sends the Enter confirming a composition with isComposing false and keyCode 229.
    if (e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229 || rows.length === 0) {
      return;
    }
    const last = rows.length - 1;
    const keys: Record<string, () => void> = {
      ArrowDown: () => move(current >= last ? 0 : current + 1),
      ArrowUp: () => move(current <= 0 ? last : current - 1),
      Enter: () => onPick(rows[current]?.to ?? "/"),
    };
    const action = keys[e.key];
    if (action !== undefined) {
      e.preventDefault();
      action();
    }
  };
  const kinds = [...new Set(rows.map((r) => r.kind))];
  return (
    <div
      className="flex max-h-(--room) min-h-0 flex-col md:max-h-[min(35rem,calc(var(--room)*0.76))]"
      style={{ "--room": `${room}px` } as CSSProperties}
    >
      <div className="flex shrink-0 items-center gap-2 px-3 py-2">
        {q !== "" && !settled ? (
          <LoaderCircle
            aria-hidden
            className="size-5 shrink-0 animate-spin text-muted-foreground"
          />
        ) : (
          <Search aria-hidden className="size-5 shrink-0 text-muted-foreground" />
        )}
        <input
          role="combobox"
          aria-label={t("search.title")}
          aria-expanded={rows.length > 0}
          aria-controls={`${base}-list`}
          aria-autocomplete="list"
          aria-activedescendant={rows.length > 0 ? option(current) : undefined}
          placeholder={t("search.title")}
          type="text"
          enterKeyHint="go"
          autoComplete="off"
          autoCorrect="off"
          autoCapitalize="none"
          spellCheck={false}
          maxLength={100}
          value={text}
          onChange={(e) => {
            setText(e.target.value);
            setActive(0);
            box.current?.scrollTo?.(0, 0);
          }}
          onKeyDown={onKeyDown}
          // 16 px: iOS zooms into a smaller field.
          className="h-11 min-w-0 flex-1 bg-transparent text-base outline-none placeholder:text-muted-foreground"
        />
        <Dialog.Close asChild>
          <Button
            variant="ghost"
            size="icon-sm"
            className="max-md:size-11"
            aria-label={t("shell.close")}
          >
            <XIcon aria-hidden />
          </Button>
        </Dialog.Close>
      </div>
      <p
        role="status"
        className={cn(
          status === undefined ? "sr-only" : "border-t px-4 py-4",
          problem ? "text-destructive" : "text-muted-foreground",
        )}
      >
        {status ??
          (q !== "" && settled && rows.length > 0 && t("search.count", { count: rows.length }))}
      </p>
      <div
        ref={box}
        id={`${base}-list`}
        role="listbox"
        aria-label={t("search.title")}
        data-slot="search-list"
        className={cn(
          "scroll-shadow min-h-0 overflow-y-auto overscroll-contain",
          rows.length > 0 && "border-t p-1.5",
        )}
      >
        {kinds.map((kind) => (
          // biome-ignore lint/a11y/useSemanticElements: a group of a listbox's options, no fieldset
          <div key={kind} role="group" aria-labelledby={`${base}-${kind}`}>
            <div
              id={`${base}-${kind}`}
              className="px-2.5 pt-2 pb-1 font-medium text-muted-foreground text-xs"
            >
              {t(kind)}
            </div>
            {rows.map(
              (r, i) =>
                r.kind === kind && (
                  <Result
                    key={r.key}
                    id={option(i)}
                    row={r}
                    active={i === current}
                    onActive={() => setActive(i)}
                    onPick={() => onPick(r.to)}
                  />
                ),
            )}
          </div>
        ))}
      </div>
    </div>
  );
}

function Result({
  id,
  row: { label, where, mode, next, person },
  active,
  onActive,
  onPick,
}: {
  readonly id: string;
  readonly row: Row;
  readonly active: boolean;
  readonly onActive: () => void;
  readonly onPick: () => void;
}) {
  return (
    // biome-ignore lint/a11y/useKeyWithClickEvents: the combobox's input handles the keys (aria-activedescendant)
    <div
      id={id}
      role="option"
      aria-selected={active}
      tabIndex={-1}
      data-active={active || undefined}
      onMouseMove={onActive}
      // Focus stays in the combobox.
      onMouseDown={(e) => e.preventDefault()}
      onClick={onPick}
      className="flex min-h-11 cursor-pointer scroll-my-8 items-center gap-2.5 rounded-md px-2.5 py-1.5 data-active:bg-accent"
    >
      {person !== undefined && <PersonAvatar id={person.id} person={person} className="size-6" />}
      <span className="flex min-w-0 flex-1 flex-col">
        <span className="truncate font-medium">{label}</span>{" "}
        {where.length > 0 && (
          <span className="wrap-anywhere text-muted-foreground text-xs">{placeText(where)}</span>
        )}
      </span>{" "}
      {mode !== undefined && <ModeMark mode={mode} next={next} />}
    </div>
  );
}
