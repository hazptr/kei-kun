import { type ReactNode, type RefObject, useEffect, useRef } from "react";
import { t } from "@/app/strings";
import { Popover, PopoverAnchor, PopoverContent } from "@/components/ui/popover";
import { type Emoji, searchEmoji, type useEmoji } from "./emoji";
import type { Trigger } from "./triggers";

// The list at a field's caret, and what each trigger lists in it.

/** One line of the list. */
export interface Option {
  readonly key: string;
  /** What choosing it puts in the trigger's place. */
  readonly insert: string;
  readonly marker: ReactNode;
  readonly label: string;
}

export interface Suggestions {
  readonly label: string;
  readonly options: readonly Option[];
}

/** At most how many are listed. */
const maxOptions = 10;

/** What the list holds for `trigger`; null while nothing is to be shown. */
export function useSuggestions(
  trigger: Trigger | null,
  emoji: ReturnType<typeof useEmoji>,
): Suggestions | null {
  switch (trigger?.kind) {
    case "emoji": {
      if (!emoji.settled) {
        return null;
      }
      const lists = [emoji.server, ...Object.values(emoji.standard ?? {})];
      return {
        label: t("post.emoji"),
        options: searchEmoji(lists, trigger.query, maxOptions).map((m) => ({
          key: m.emoji.text,
          insert: m.emoji.text,
          marker: <EmojiMark emoji={m.emoji} className="size-5" />,
          label: `:${m.name}:`,
        })),
      };
    }
    default:
      return null;
  }
}

/** An emoji alone, named by what stands beside it. */
export function EmojiMark({
  emoji,
  className,
}: {
  readonly emoji: Emoji;
  readonly className: string;
}) {
  return emoji.picture === undefined ? (
    <span
      aria-hidden
      className={`${className} flex shrink-0 items-center justify-center text-lg leading-none`}
    >
      {emoji.text}
    </span>
  ) : (
    <img
      src={emoji.picture}
      alt=""
      loading="lazy"
      className={`${className} shrink-0 object-contain`}
    />
  );
}

/** The list, over everything else and out of the way of a phone's keyboard; its keys are the field's. */
export function SuggestionList({
  id,
  optionId,
  suggestions,
  active,
  inside,
  anchor,
  onActive,
  onChoose,
  onClose,
}: {
  readonly id: string;
  readonly optionId: (i: number) => string;
  readonly suggestions: Suggestions | null;
  readonly active: number;
  /** The field and its buttons: a press there closes nothing by itself. */
  readonly inside: RefObject<HTMLElement | null>;
  /** Where the trigger stands. */
  readonly anchor: () => DOMRect;
  readonly onActive: (i: number) => void;
  readonly onChoose: (i: number) => void;
  readonly onClose: () => void;
}) {
  const latest = useRef(anchor);
  latest.current = anchor;
  const at = useRef({ getBoundingClientRect: () => latest.current() });
  const activeId = suggestions === null ? "" : optionId(active);
  useEffect(() => {
    if (activeId !== "") {
      document.getElementById(activeId)?.scrollIntoView?.({ block: "nearest" });
    }
  }, [activeId]);
  return (
    <Popover open={suggestions !== null} onOpenChange={(o) => !o && onClose()}>
      <PopoverAnchor virtualRef={at} />
      {suggestions !== null && (
        <PopoverContent
          role="presentation"
          align="start"
          collisionPadding={8}
          className="max-h-(--radix-popover-content-available-height) w-80 max-w-[calc(100vw-1rem)] gap-0 overflow-y-auto p-1"
          onOpenAutoFocus={(e) => e.preventDefault()}
          onCloseAutoFocus={(e) => e.preventDefault()}
          onInteractOutside={(e) => {
            if (inside.current?.contains(e.target as Node) === true) {
              e.preventDefault();
            }
          }}
          // The focus stays in the field.
          onMouseDown={(e) => e.preventDefault()}
        >
          <div id={id} role="listbox" aria-label={suggestions.label}>
            {suggestions.options.map((o, i) => (
              // biome-ignore lint/a11y/useKeyWithClickEvents: the field handles the keys (aria-activedescendant)
              <div
                key={o.key}
                id={optionId(i)}
                role="option"
                aria-selected={i === active}
                tabIndex={-1}
                onMouseMove={() => onActive(i)}
                onClick={() => onChoose(i)}
                className="flex min-h-8 cursor-pointer items-center gap-2 rounded-md px-2 py-1 text-sm max-md:min-h-11 pointer-coarse:min-h-11 aria-selected:bg-muted"
              >
                {o.marker}
                <span className="min-w-0 flex-1 truncate">{o.label}</span>
              </div>
            ))}
          </div>
        </PopoverContent>
      )}
    </Popover>
  );
}
