import { Braces, Smile } from "lucide-react";
import {
  type ChangeEvent,
  type CompositionEvent,
  type KeyboardEvent,
  type Ref,
  type SyntheticEvent,
  useEffect,
  useId,
  useImperativeHandle,
  useRef,
  useState,
} from "react";
import { t } from "@/app/strings";
import { dateParts, hasDatePattern } from "@/components/date-format";
import { type FillIn, sentAsWritten, shownAsCode } from "@/components/fill-ins";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import { charRect, isPasting, replaceText } from "./caret";
import { inComposition } from "./composition";
import { emojiNamed, rememberEmoji, useEmoji } from "./emoji";
import { EmojiButton } from "./emoji-button";
import { type MentionLists, useChannelNames, useRoleNames } from "./mentions";
import { type Option, SuggestionList, suggestions as suggestionsFor } from "./suggestions";
import {
  type Finished,
  findFinished,
  findTrigger,
  opens,
  type Trigger,
  type TriggerKind,
} from "./triggers";

// The text field of everything the bot posts: a text area or an input with an emoji button, and one
// list at the caret for whatever a typed character asks for. The focus stays in the field, and every
// insertion goes through the browser's undo.

/** What a field's text may hold, so what is offered for it. */
export interface Offers extends MentionLists {
  /** "all": the server's emoji too; "standard" where Discord shows those as text. */
  readonly emoji?: "all" | "standard";
  /** The placeholders the bot fills in it, [] none; undefined where a text in braces means nothing. */
  readonly fills?: readonly FillIn[];
}

type FieldElement = HTMLTextAreaElement & HTMLInputElement;

export interface PostTextProps {
  readonly id: string;
  readonly value: string;
  readonly onChange: (v: string) => void;
  readonly offers: Offers;
  readonly multiline?: boolean;
  /** A text area for a text of one line: Enter and a pasted line break are a space. */
  readonly oneLine?: boolean;
  readonly ref?: Ref<HTMLElement>;
  readonly className?: string;
  /** Its name, where no label is its. */
  readonly "aria-label"?: string;
  readonly "aria-invalid"?: boolean;
  readonly "aria-describedby"?: string | undefined;
}

const bare =
  "border-0 bg-transparent shadow-none focus-visible:ring-0 aria-invalid:ring-0 dark:bg-transparent dark:aria-invalid:ring-0";

export function PostText({
  id,
  value,
  onChange,
  offers,
  multiline = true,
  oneLine = false,
  ref,
  className,
  "aria-describedby": describedBy,
  ...rest
}: PostTextProps) {
  const field = useRef<FieldElement>(null);
  const shell = useRef<HTMLDivElement>(null);
  const listId = useId();
  const kinds: TriggerKind[] = [
    ...(offers.emoji === undefined ? [] : (["emoji"] as const)),
    ...(offers.roles === undefined ? [] : (["role"] as const)),
    ...(offers.channels === undefined ? [] : (["channel"] as const)),
    ...(offers.fills === undefined ? [] : (["fill"] as const)),
  ];
  // The trigger the caret stands behind while its list may show, and the option the keys are on.
  const [trigger, setTrigger] = useState<Trigger | null>(null);
  const [active, setActive] = useState("");
  const [finished, setFinished] = useState<Finished | null>(null);
  // What was asked for once stays read, so a list opens at once the next time.
  const [needed, setNeeded] = useState<ReadonlySet<TriggerKind>>(new Set());
  // A list closed by hand stays closed for its trigger.
  const closedAt = useRef<number | null>(null);
  // Between a composition's start and end nothing opens and nothing is chosen (see typing).
  const composing = useRef(false);
  const virtualKeyboard = useRef(false);
  // The typed texts that gave way to something: an undo brings them back selected.
  const replaced = useRef(new Set<string>());
  // Before its first focus a browser puts the caret of a field anywhere; the end is meant then.
  const touched = useRef(false);

  useImperativeHandle(ref, () => field.current as HTMLElement, []);

  const emoji = useEmoji(needed.has("emoji"), offers.emoji === "all");
  const roles = useRoleNames(offers.roles, needed.has("role"));
  const channels = useChannelNames(offers.channels, needed.has("channel"));
  const suggestions = suggestionsFor(trigger, {
    emoji,
    roles,
    channels,
    fills: offers.fills ?? [],
  });
  const notes = fillNotes(value, offers.fills ?? null);
  const options = suggestions?.options ?? [];
  const open = options.length > 0;
  const current = Math.max(
    0,
    options.findIndex((o) => o.key === active),
  );
  const activate = (i: number) => setActive(options[i]?.key ?? "");
  const optionId = (i: number) => `${listId}-${i}`;
  // The first is marked by its key, so Enter still takes it when the server's emoji come in above it.
  const first = options[0]?.key ?? "";
  useEffect(() => {
    if (active === "" && first !== "") {
      setActive(first);
    }
  }, [active, first]);

  const need = (kind: TriggerKind) => {
    if (!needed.has(kind)) {
      setNeeded(new Set([...needed, kind]));
    }
  };
  const show = (next: Trigger | null) => {
    if (next?.from !== trigger?.from || next?.query !== trigger?.query) {
      setActive("");
    }
    setTrigger(next);
  };
  const close = () => {
    closedAt.current = trigger?.from ?? null;
    show(null);
  };

  /** Reads what the caret stands behind after something was typed. */
  const typing = (el: HTMLTextAreaElement | HTMLInputElement, inputType: string) => {
    const caret = el.selectionStart ?? 0;
    if (inputType.startsWith("history")) {
      // Typing on after an undo goes behind the text that is back, not over it.
      window.setTimeout(() => {
        const end = el.selectionEnd ?? 0;
        if (replaced.current.has(el.value.slice(el.selectionStart ?? end, end))) {
          el.setSelectionRange(end, end);
        }
      });
    }
    // Only what is typed opens the list or is filled in: not what an undo or a paste brings. Deleting
    // keeps an open list.
    const typed =
      !isPasting() && (inputType === "insertText" || inputType === "insertCompositionText");
    const deleted = inputType.startsWith("delete") && trigger !== null;
    if (composing.current || caret !== el.selectionEnd || !(typed || deleted)) {
      show(null);
      return;
    }
    const next = findTrigger(el.value, caret, kinds);
    if (next?.from !== closedAt.current) {
      closedAt.current = null;
    }
    if (next !== null) {
      need(next.kind);
    }
    show(next !== null && opens(next) && closedAt.current === null ? next : null);
    if (offers.emoji !== undefined && typed) {
      const done = findFinished(el.value, caret);
      if (done !== null) {
        need("emoji");
        setFinished(done);
      }
    }
  };

  // A finished :name: becomes its emoji, once the names are in. As a task of its own: React puts a
  // field's old text back when it changes within an effect.
  useEffect(() => {
    if (finished === null || !emoji.settled) {
      return;
    }
    const task = window.setTimeout(() => {
      setFinished(null);
      const el = field.current;
      const found = emojiNamed(
        [emoji.server, ...Object.values(emoji.standard ?? {})],
        finished.name,
      );
      if (
        el === null ||
        found === undefined ||
        document.activeElement !== el ||
        el.value.slice(finished.from, finished.to) !== `:${finished.name}:`
      ) {
        return;
      }
      const caret = el.selectionStart ?? finished.to;
      replaced.current.add(`:${finished.name}:`);
      if (replaceText(el, finished.from, finished.to, found.text)) {
        const moved = caret - (finished.to - finished.from) + found.text.length;
        el.setSelectionRange(moved, moved); // where they typed on, meanwhile
        rememberEmoji(found.text);
      }
    });
    return () => window.clearTimeout(task);
  }, [finished, emoji]);

  const choose = (option: Option | undefined) => {
    const el = field.current;
    if (el === null || trigger === null || option === undefined) {
      return;
    }
    show(null);
    // Behind a brace of its own, the rest of its word and the closing one go too.
    const own = trigger.kind === "fill" && el.value.slice(trigger.from, trigger.to).startsWith("{");
    const to = own ? placeholderEnd(el.value, trigger.from, trigger.to) : trigger.to;
    replaced.current.add(el.value.slice(trigger.from, to));
    if (!replaceText(el, trigger.from, to, option.insert)) {
      return;
    }
    if (option.select !== undefined) {
      const from = trigger.from + option.insert.indexOf(option.select);
      el.setSelectionRange(from, from + option.select.length);
    }
    if (trigger.kind === "emoji") {
      rememberEmoji(option.insert);
    }
  };

  /** Where a button puts something in: over what is selected, or at the caret. */
  const selection = (el: FieldElement): readonly [number, number] => {
    const end = el.value.length;
    return touched.current ? [el.selectionStart ?? end, el.selectionEnd ?? end] : [end, end];
  };

  /** Puts the emoji `text` there. */
  const insert = (text: string) => {
    const el = field.current;
    if (el !== null && replaceText(el, ...selection(el), text)) {
      rememberEmoji(text);
    }
  };

  /** Opens the list of every placeholder there, or closes it. */
  const showFills = () => {
    const el = field.current;
    if (el === null) {
      return;
    }
    if (open && trigger?.kind === "fill") {
      show(null);
      return;
    }
    let [from, to] = selection(el);
    // What is selected between two braces goes with them.
    if (from < to && el.value[from - 1] === "{" && el.value[to] === "}") {
      from--;
      to++;
    }
    el.focus();
    el.setSelectionRange(from, to);
    // Behind a brace typed before, the list is that one's.
    const typed = from === to ? findTrigger(el.value, to, ["fill"]) : null;
    show(typed ?? { kind: "fill", from, to, query: "" });
  };

  const onKeyDown = (e: KeyboardEvent<HTMLElement>) => {
    virtualKeyboard.current = e.key === "Unidentified";
    if (!open || inComposition(e) || e.ctrlKey || e.metaKey || e.altKey || e.shiftKey) {
      return;
    }
    const last = options.length - 1;
    const keys: Record<string, () => void> = {
      ArrowDown: () => activate(current >= last ? 0 : current + 1),
      ArrowUp: () => activate(current <= 0 ? last : current - 1),
      Enter: () => choose(options[current]),
      Tab: () => choose(options[current]),
    };
    const action = keys[e.key];
    if (action !== undefined) {
      e.preventDefault();
      action();
    }
  };

  const control = {
    ...rest,
    id,
    ref: field,
    value,
    className: cn(bare, multiline ? "min-h-16" : "h-9 max-md:h-11", className),
    "aria-describedby":
      [describedBy, ...notes.map((_, i) => `${listId}-note-${i}`)].filter(Boolean).join(" ") ||
      undefined,
    "aria-autocomplete": "list",
    ...(open && {
      // Only while the list is there. A text area may have no other role than its own.
      ...(!multiline && { role: "combobox", "aria-expanded": true }),
      "aria-controls": listId,
      "aria-activedescendant": optionId(current),
    }),
    onChange: (e: ChangeEvent<HTMLTextAreaElement | HTMLInputElement>) => {
      if (oneLine) {
        spaceBreaks(e.currentTarget);
      }
      onChange(e.currentTarget.value);
      typing(e.currentTarget, (e.nativeEvent as InputEvent).inputType ?? "");
    },
    onCompositionStart: () => {
      // Android's keyboards compose every word, and their keys have no name: there it is just typing.
      composing.current = !virtualKeyboard.current;
      if (composing.current) {
        show(null);
      }
    },
    onCompositionEnd: (e: CompositionEvent<HTMLTextAreaElement | HTMLInputElement>) => {
      if (composing.current) {
        composing.current = false;
        typing(e.currentTarget, "insertCompositionText");
      }
    },
    onKeyDown,
    onFocus: () => {
      touched.current = true;
    },
    onBlur: () => show(null),
    // The caret moved: away from the trigger, the list goes.
    onSelect: (e: SyntheticEvent<HTMLTextAreaElement | HTMLInputElement>) => {
      const el = e.currentTarget;
      if (
        trigger !== null &&
        (el.selectionEnd !== trigger.to ||
          (el.selectionStart !== trigger.to && el.selectionStart !== trigger.from))
      ) {
        show(null);
      }
    },
  } as const;

  const hasFills = offers.fills?.some((f) => f.unlisted !== true) === true;
  return (
    <>
      <div
        ref={shell}
        data-slot="post-text"
        className={cn(
          "flex min-w-0 rounded-md border border-input shadow-xs transition-[color,box-shadow] dark:bg-input/30",
          "has-[:focus-visible]:border-ring has-[[data-slot]:focus-visible]:ring-3 has-[[data-slot]:focus-visible]:ring-ring/50",
          "has-[[aria-invalid=true]]:border-destructive has-[[aria-invalid=true]]:ring-3 has-[[aria-invalid=true]]:ring-destructive/20 dark:has-[[aria-invalid=true]]:border-destructive/50 dark:has-[[aria-invalid=true]]:ring-destructive/40",
          multiline ? "flex-col" : "items-center",
        )}
      >
        {multiline ? <Textarea {...control} /> : <Input {...control} autoComplete="off" />}
        {(offers.emoji !== undefined || hasFills) && (
          <div className="flex shrink-0 justify-end gap-0.5 p-0.5">
            {hasFills && (
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                className={fieldButton}
                aria-label={t("post.fills")}
                aria-haspopup="listbox"
                aria-expanded={open && trigger?.kind === "fill"}
                onMouseDown={(e) => e.preventDefault()} // the focus stays in the text
                onClick={showFills}
              >
                <Braces aria-hidden />
              </Button>
            )}
            {offers.emoji !== undefined && (
              <EmojiButton withServer={offers.emoji === "all"} onPick={insert}>
                <Button type="button" variant="ghost" size="icon-sm" className={fieldButton}>
                  <Smile aria-hidden />
                </Button>
              </EmojiButton>
            )}
          </div>
        )}
        <SuggestionList
          id={listId}
          optionId={optionId}
          suggestions={open ? suggestions : null}
          active={current}
          inside={shell}
          anchor={() =>
            field.current === null || trigger === null
              ? new DOMRect()
              : charRect(field.current, trigger.from)
          }
          onActive={activate}
          onChoose={(i) => choose(options[i])}
          onClose={close}
        />
      </div>
      {notes.map((note, i) => (
        <p
          key={note}
          id={`${listId}-note-${i}`}
          className="break-words text-muted-foreground text-xs"
        >
          {note}
        </p>
      ))}
    </>
  );
}

/** Makes the line breaks in `el` spaces. The caret stays where it was. */
function spaceBreaks(el: HTMLTextAreaElement | HTMLInputElement) {
  if (el.value.includes("\n")) {
    const { selectionStart, selectionEnd } = el;
    el.value = el.value.replaceAll("\n", " ");
    el.setSelectionRange(selectionStart, selectionEnd);
  }
}

/** What a field says of the placeholders in `text`; null where a text in braces means nothing. */
function fillNotes(text: string, fills: readonly FillIn[] | null): readonly string[] {
  if (fills === null) {
    return [];
  }
  const written = sentAsWritten(text, fills);
  const code = shownAsCode(text, fills);
  const notes: string[] = [];
  if (written.length > 0) {
    notes.push(t("post.asWritten", { list: named(written) }));
  }
  if (code.length > 0) {
    notes.push(t("post.asCode", { list: named(code) }));
  }
  if (fills.some((f) => f.insert === "{date}") && hasDatePattern(text)) {
    const { at, parts } = dateParts();
    notes.push(t("fill.dateParts", { example: at, list: parts.join(" · ") }));
  }
  return notes;
}

/** Where the placeholder from `from` ends for a caret at `caret`: behind its brace, with a date's format. */
function placeholderEnd(text: string, from: number, caret: number): number {
  const date = /^\{date:[^{}\n]*\}/.exec(text.slice(from));
  if (date !== null && from + date[0].length >= caret) {
    return from + date[0].length;
  }
  return caret + (/^[\p{L}\p{N}_]*\}/u.exec(text.slice(caret))?.[0].length ?? 0);
}

/** The first five of `texts`. */
function named(texts: readonly string[]): string {
  return [...texts.slice(0, 5), ...(texts.length > 5 ? ["…"] : [])].join(" ");
}

const fieldButton = "text-muted-foreground max-md:size-11 pointer-coarse:size-11";
