import { Search } from "lucide-react";
import { type KeyboardEvent, memo, useCallback, useEffect, useId, useRef, useState } from "react";
import { type MessageId, t } from "@/app/strings";
import { Input } from "@/components/ui/input";
import { inComposition } from "./composition";
import { type Emoji, emojiGroups, recentEmoji, searchEmoji, useEmoji } from "./emoji";
import { step } from "./grid";
import { EmojiMark } from "./suggestions";

// The emoji picker's inside: a search over a grid of the recent, the server's and
// the standard emoji. The search keeps the focus; the arrow keys move over the grid.

interface Shown {
  readonly id: string;
  readonly title: MessageId;
  readonly emoji: readonly Emoji[];
}

const none: readonly Emoji[] = [];

/** The groups to show for `query`: every one with something in it, or the search's one. */
function shownGroups(all: ReturnType<typeof useEmoji>, query: string): readonly Shown[] {
  const lists = [all.server, ...emojiGroups.map((g) => all.standard?.[g] ?? none)];
  if (query.trim() !== "") {
    const emoji = searchEmoji(lists, query, Number.POSITIVE_INFINITY).map((m) => m.item);
    return emoji.length === 0 ? [] : [{ id: "found", title: "post.found", emoji }];
  }
  const byText = new Map(lists.flat().map((e) => [e.text, e]));
  const recent = recentEmoji().flatMap((text) => byText.get(text) ?? []);
  return [
    { id: "recent", title: "post.recent" as const, emoji: recent },
    { id: "server", title: "post.server" as const, emoji: all.server },
    ...emojiGroups.map((g) => ({
      id: g,
      title: `post.group.${g}` as const,
      emoji: all.standard?.[g] ?? none,
    })),
  ].filter((g) => g.emoji.length > 0);
}

export function EmojiPicker({
  withServer,
  phone,
  onPick,
}: {
  readonly withServer: boolean;
  /** In the sheet: its search isn't focused by itself, as the keyboard would cover the grid. */
  readonly phone: boolean;
  readonly onPick: (text: string) => void;
}) {
  const all = useEmoji(true, withServer);
  const [query, setQuery] = useState("");
  // The one the keys are on, by group and text: the server's may come in above it.
  const [active, setActive] = useState("");
  const base = useId();
  const search = useRef<HTMLInputElement>(null);
  const grid = useRef<HTMLDivElement>(null);
  const groups = all.shown ? shownGroups(all, query) : [];
  const flat = groups.flatMap((g) => g.emoji);
  const keys = groups.flatMap((g) => g.emoji.map((e) => `${g.id} ${e.text}`));
  const current = Math.max(0, keys.indexOf(active));
  const on = flat[current];
  const optionId = (i: number) => `${base}-${i}`;
  // Named at once, so it stays when the server's come in above it.
  const top = keys[0] ?? "";
  useEffect(() => {
    if (active === "" && top !== "") {
      setActive(top);
    }
  }, [active, top]);

  useEffect(() => {
    if (!phone) {
      search.current?.focus();
    }
  }, [phone]);

  const pick = useCallback((i: number) => onPick(flatRef.current[i]?.text ?? ""), [onPick]);
  const activate = useCallback((i: number) => setActive(keysRef.current[i] ?? ""), []);
  const flatRef = useRef(flat);
  const keysRef = useRef(keys);
  flatRef.current = flat;
  keysRef.current = keys;

  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (inComposition(e) || on === undefined) {
      return;
    }
    if (e.key === "Enter") {
      e.preventDefault();
      pick(current);
      return;
    }
    const row = grid.current?.querySelector("[data-row]");
    const columns =
      row === null || row === undefined
        ? 1
        : window.getComputedStyle(row).gridTemplateColumns.split(" ").length;
    const next = step(
      e.key,
      current,
      groups.map((g) => g.emoji.length),
      columns,
    );
    if (next !== null) {
      e.preventDefault();
      activate(next);
      document.getElementById(optionId(next))?.scrollIntoView?.({ block: "nearest" });
    }
  };

  let first = 0;
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-2">
      <div className="relative">
        <Search
          aria-hidden
          className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
        />
        <Input
          ref={search}
          role="combobox"
          aria-label={t("post.searchEmoji")}
          aria-expanded
          aria-controls={`${base}-list`}
          aria-autocomplete="list"
          aria-activedescendant={on === undefined ? undefined : optionId(current)}
          placeholder={t("post.searchEmoji")}
          autoComplete="off"
          value={query}
          onChange={(e) => {
            setQuery(e.target.value);
            setActive("");
            grid.current?.scrollTo?.({ top: 0 });
          }}
          onKeyDown={onKeyDown}
          className="pl-8 max-md:h-11 pointer-coarse:h-11"
        />
      </div>
      {!all.shown && <p className="px-1 text-muted-foreground text-sm">{t("state.loading")}</p>}
      {all.serverFailed && (
        <p className="px-1 text-muted-foreground text-xs">{t("post.serverFailed")}</p>
      )}
      {all.standardFailed && (
        <p className="px-1 text-muted-foreground text-xs">{t("post.emojiFailed")}</p>
      )}
      {all.shown && !all.standardFailed && flat.length === 0 && (
        <p className="px-1 text-muted-foreground text-sm">{t("settings.noMatches")}</p>
      )}
      <div
        ref={grid}
        id={`${base}-list`}
        role="listbox"
        aria-label={t("post.emoji")}
        className="h-72 min-h-0 shrink overflow-y-auto overscroll-contain max-md:h-[50svh] pointer-coarse:h-[50svh]"
      >
        {groups.map((g) => {
          const from = first;
          first += g.emoji.length;
          return (
            // biome-ignore lint/a11y/useSemanticElements: a listbox's option group is role="group" (a fieldset isn't an allowed listbox child)
            <div key={g.id} role="group" aria-labelledby={`${base}-${g.id}`}>
              <div
                id={`${base}-${g.id}`}
                role="presentation"
                className="sticky top-0 bg-popover px-1 py-1 font-medium text-muted-foreground text-xs"
              >
                {t(g.title)}
              </div>
              <div
                data-row
                role="presentation"
                className="grid grid-cols-[repeat(auto-fill,minmax(2.25rem,1fr))] max-md:grid-cols-[repeat(auto-fill,minmax(2.75rem,1fr))] pointer-coarse:grid-cols-[repeat(auto-fill,minmax(2.75rem,1fr))]"
              >
                {g.emoji.map((e, i) => (
                  <Cell
                    key={e.text}
                    id={optionId(from + i)}
                    index={from + i}
                    emoji={e}
                    active={from + i === current}
                    onPick={pick}
                    onActive={activate}
                  />
                ))}
              </div>
            </div>
          );
        })}
      </div>
      <p aria-hidden className="h-5 truncate px-1 text-muted-foreground text-xs">
        {on !== undefined && `:${on.names[0] ?? ""}:`}
      </p>
    </div>
  );
}

/** One emoji of the grid. Drawn again only when it is reached or left: there are two thousand. */
const Cell = memo(function Cell({
  id,
  index,
  emoji,
  active,
  onPick,
  onActive,
}: {
  readonly id: string;
  readonly index: number;
  readonly emoji: Emoji;
  readonly active: boolean;
  readonly onPick: (i: number) => void;
  readonly onActive: (i: number) => void;
}) {
  return (
    // biome-ignore lint/a11y/useKeyWithClickEvents: the search handles the keys (aria-activedescendant)
    <div
      id={id}
      role="option"
      aria-selected={active}
      aria-label={`:${emoji.names[0] ?? ""}:`}
      tabIndex={-1}
      onMouseMove={() => onActive(index)}
      onClick={() => onPick(index)}
      className="flex h-9 cursor-pointer items-center justify-center rounded-md aria-selected:bg-muted max-md:h-11 pointer-coarse:h-11"
    >
      <EmojiMark emoji={emoji} className="size-6 text-2xl" />
    </div>
  );
});
