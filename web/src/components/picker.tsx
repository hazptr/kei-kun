import {
  Check,
  ChevronDown,
  Folder,
  Hash,
  Image,
  LoaderCircle,
  type LucideIcon,
  Megaphone,
  MessageSquareText,
  MessagesSquare,
  Plus,
  Radio,
  Search,
  Volume2,
  XIcon,
} from "lucide-react";
import { type KeyboardEvent, type ReactNode, useEffect, useId, useRef, useState } from "react";
import { t } from "@/app/strings";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { cn } from "@/lib/utils";
import { colorHex } from "./embed-model";

// The pickers the settings pages and the sections' forms share: one ID or a list of IDs, chosen
// from grouped options in a searchable listbox; and a role and a channel picker's kinds over a
// list of roles or channels.

/** A role's color; grey for none. */
export function RoleDot({ color }: { readonly color: number | undefined }) {
  const css = colorHex(color);
  return (
    <span
      aria-hidden
      className={cn(
        "inline-block size-2.5 shrink-0 rounded-full",
        css === "" && "bg-muted-foreground",
      )}
      style={css === "" ? undefined : { backgroundColor: css }}
    />
  );
}

export interface PickerOption {
  readonly id: string;
  readonly name: string;
  readonly marker: ReactNode;
  /** What tells it from an option of the same name, after the name. */
  readonly note?: string;
}

export interface OptionGroup {
  /** A category's ID; "" for the options outside any. */
  readonly id: string;
  readonly heading?: string;
  readonly options: readonly PickerOption[];
}

/** What a role picker reads of a role: its color is RGB, 0 for none. */
export interface RoleOption {
  readonly id: string;
  readonly name: string;
  readonly color: number;
}

/** The roles a picker offers, highest first as the server lists them. */
export function roleGroups(roles: readonly RoleOption[]): OptionGroup[] {
  return [
    {
      id: "",
      options: roles.map((r) => ({ id: r.id, name: r.name, marker: <RoleDot color={r.color} /> })),
    },
  ];
}

/** The groups whose heading or option names hold `query` (case-insensitive); a matching
 * category keeps all of its options. */
export function filterGroups(groups: readonly OptionGroup[], query: string): OptionGroup[] {
  const q = query.trim().toLowerCase();
  if (q === "") {
    return [...groups];
  }
  return groups
    .map((g) =>
      g.heading?.toLowerCase().includes(q) === true
        ? g
        : { ...g, options: g.options.filter((o) => o.name.toLowerCase().includes(q)) },
    )
    .filter((g) => g.options.length > 0);
}

/** The state of the query behind a picker's list: one that has its list keeps it when a later read
 * fails. */
export function listStatus(q: {
  readonly data: unknown;
  readonly status: PickerKind["status"];
}): PickerKind["status"] {
  return q.data === undefined ? q.status : "success";
}

/** What a picker of one kind shows: its options and how a value is named and marked. */
export interface PickerKind {
  readonly groups: readonly OptionGroup[];
  readonly status: "pending" | "error" | "success";
  /** A value's name; an ID the list lacks shows bare once the list has loaded. */
  readonly nameOf: (id: string) => string;
  readonly markerOf: (id: string) => ReactNode;
  /** A value's PickerOption.note. */
  readonly noteOf?: (id: string) => string | undefined;
  readonly addLabel: string;
  readonly searchLabel: string;
  /** For values that are text of their own, which the options only suggest: what the search box's text
   * adds; undefined for what can't be added. */
  readonly typed?: (text: string) => PickerOption | undefined;
  /** For a list too long to have whole: gets the search box's text, "" on opening, and the options are then
   * what it finds. nameOf knows every value. A function that doesn't change. */
  readonly onSearch?: (text: string) => void;
}

/** Whether a value's name waits for the list. */
const unnamed = (kind: PickerKind) =>
  kind.status === "pending" && kind.typed === undefined && kind.onSearch === undefined;

interface PickerBase extends PickerKind {
  /** The focusable control's ID: the trigger (single) or the add button (list). */
  readonly id: string;
  readonly labelId: string;
  readonly label: string;
  readonly invalid: boolean;
  readonly describedBy: string | undefined;
}

interface SingleProps extends PickerBase {
  readonly value: string | null;
  /** Unset turns the feature off (Field.unsetOff): the trigger reads Off, not Not set. */
  readonly unsetOff?: boolean;
  /** What the trigger reads without a value; else Not set. */
  readonly unset?: string;
  readonly onChange: (v: string | null) => void;
}

interface ListProps extends PickerBase {
  readonly value: readonly string[];
  readonly onChange: (v: readonly string[]) => void;
}

/** A value's name, or "Loading" with a spinner while the list that names it loads. */
function ValueName({ kind, id }: { readonly kind: PickerKind; readonly id: string }) {
  if (unnamed(kind)) {
    return (
      <span className="inline-flex items-center gap-1.5 text-muted-foreground">
        <LoaderCircle aria-hidden className="size-3.5 animate-spin" />
        {t("state.loading")}
      </span>
    );
  }
  return <>{kind.nameOf(id)}</>;
}

function Note({ text }: { readonly text: string | undefined }) {
  return text === undefined ? null : (
    <>
      {" "}
      <span className="font-normal text-muted-foreground text-xs">{text}</span>
    </>
  );
}

/** One ID or none: a trigger showing the value, a clear button, and a listbox in a popover. */
export function SinglePicker(p: SingleProps) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const listboxId = useId();
  return (
    <div className="flex min-w-0 items-center gap-1">
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger asChild>
          <Button
            ref={trigger}
            id={p.id}
            type="button"
            variant="outline"
            className="min-w-0 flex-1 justify-start font-normal"
            aria-haspopup="listbox"
            aria-expanded={open}
            aria-controls={open ? listboxId : undefined}
            aria-labelledby={`${p.labelId} ${p.id}-value`}
            aria-invalid={p.invalid || undefined}
            aria-describedby={p.describedBy}
            onKeyDown={(e) => {
              if (e.key === "ArrowDown" || e.key === "ArrowUp") {
                e.preventDefault();
                setOpen(true);
              }
            }}
          >
            {p.value !== null && p.status !== "pending" && p.markerOf(p.value)}
            <span
              id={`${p.id}-value`}
              className={cn(
                "flex-1 truncate text-left",
                p.value === null && "text-muted-foreground",
              )}
            >
              {p.value === null ? (
                (p.unset ?? t(p.unsetOff ? "settings.off" : "settings.notSet"))
              ) : (
                <ValueName kind={p} id={p.value} />
              )}
            </span>
            <ChevronDown aria-hidden className="text-muted-foreground" />
          </Button>
        </PopoverTrigger>
        <PopoverContent align="start" className="w-(--radix-popover-trigger-width) min-w-64 p-2">
          <OptionList
            {...p}
            listboxId={listboxId}
            initial={p.value}
            selected={(id) => id === p.value}
            onPick={(id) => {
              p.onChange(id);
              setOpen(false);
            }}
          />
        </PopoverContent>
      </Popover>
      {p.value !== null ? (
        <Button
          type="button"
          variant="ghost"
          size="icon"
          aria-label={t("settings.clear", { label: p.label })}
          onClick={() => {
            p.onChange(null);
            trigger.current?.focus();
          }}
        >
          <XIcon aria-hidden />
        </Button>
      ) : (
        // Keeps the trigger's width whether or not there is a value to clear.
        <span aria-hidden className="size-9 pointer-coarse:size-11 shrink-0" />
      )}
    </div>
  );
}

/** A list of IDs: chips with remove buttons, and an add button opening a multi-select listbox. */
export function ListPicker(p: ListProps) {
  const [open, setOpen] = useState(false);
  const add = useRef<HTMLButtonElement>(null);
  const listboxId = useId();
  return (
    <fieldset
      aria-labelledby={p.labelId}
      className="m-0 flex min-w-0 flex-wrap items-center gap-1.5 rounded-md border border-input p-1.5 dark:bg-input/30"
    >
      {p.value.map((id) => {
        const name = unnamed(p) ? id : p.nameOf(id);
        const note = p.noteOf?.(id);
        return (
          <span
            key={id}
            className="inline-flex items-center gap-1.5 rounded-md bg-secondary py-0.5 pr-0.5 pl-2 font-medium text-xs"
          >
            {!unnamed(p) && p.markerOf(id)}
            <ValueName kind={p} id={id} />
            <Note text={note} />
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={t("settings.remove", {
                name: note === undefined ? name : t("settings.noted", { name, note }),
              })}
              onClick={() => {
                p.onChange(p.value.filter((v) => v !== id));
                add.current?.focus();
              }}
            >
              <XIcon aria-hidden />
            </Button>
          </span>
        );
      })}
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger asChild>
          <Button
            ref={add}
            id={p.id}
            type="button"
            variant="ghost"
            size="sm"
            className="text-muted-foreground"
            aria-haspopup="listbox"
            aria-expanded={open}
            aria-controls={open ? listboxId : undefined}
            aria-invalid={p.invalid || undefined}
            aria-describedby={p.describedBy}
          >
            <Plus aria-hidden />
            {p.addLabel}
          </Button>
        </PopoverTrigger>
        <PopoverContent align="start" className="w-72 p-2">
          <OptionList
            {...p}
            multiple
            listboxId={listboxId}
            selected={(id) => p.value.includes(id)}
            onPick={(id) =>
              p.onChange(p.value.includes(id) ? p.value.filter((v) => v !== id) : [...p.value, id])
            }
          />
        </PopoverContent>
      </Popover>
    </fieldset>
  );
}

interface OptionListProps extends PickerKind {
  readonly listboxId: string;
  /** The option active on opening; the first when it isn't offered. */
  readonly initial?: string | null;
  readonly label: string;
  readonly multiple?: boolean;
  readonly selected: (id: string) => boolean;
  readonly onPick: (id: string) => void;
}

/**
 * The popover's search box, a combobox over a listbox of options: Arrow keys, Home and End move
 * the active option, Enter picks it (toggles it in a list), typing filters by name or category. What
 * the text itself adds (PickerKind.typed) comes last.
 */
function OptionList(p: OptionListProps) {
  const { listboxId, multiple, selected, onPick, onSearch } = p;
  const [query, setQuery] = useState("");
  useEffect(() => onSearch?.(query), [onSearch, query]);
  const [active, setActive] = useState(() =>
    Math.max(
      0,
      p.groups.flatMap((g) => g.options).findIndex((o) => o.id === p.initial),
    ),
  );
  const base = useId();
  const text = query.trim();
  const typed = text === "" ? undefined : p.typed?.(text);
  const shown = [
    ...(onSearch === undefined ? filterGroups(p.groups, query) : p.groups),
    ...(typed === undefined ? [] : [{ id: "typed", options: [typed] }]),
  ];
  const flat = shown.flatMap((g) => g.options);
  const current = Math.min(active, flat.length - 1);
  const optionId = (i: number) => `${base}-o${i}`;

  const pick = (o: PickerOption) => {
    onPick(o.id);
    if (o === typed) {
      setQuery("");
      setActive(0);
    }
  };
  const move = (i: number) => {
    setActive(i);
    document.getElementById(optionId(i))?.scrollIntoView?.({ block: "nearest" });
  };
  // On opening, the active option (the selected one) is in view.
  // biome-ignore lint/correctness/useExhaustiveDependencies: once, when the list opens
  useEffect(() => {
    document.getElementById(optionId(current))?.scrollIntoView?.({ block: "nearest" });
  }, []);
  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    const last = flat.length - 1;
    if (last < 0) {
      return;
    }
    const keys: Record<string, () => void> = {
      ArrowDown: () => move(current >= last ? 0 : current + 1),
      ArrowUp: () => move(current <= 0 ? last : current - 1),
      Home: () => move(0),
      End: () => move(last),
      Enter: () => {
        const o = flat[current];
        if (o !== undefined) {
          pick(o);
        }
      },
    };
    const action = keys[e.key];
    if (action !== undefined) {
      e.preventDefault();
      action();
    }
  };

  let index = 0;
  return (
    <div className="flex flex-col gap-2">
      <div className="relative">
        <Search
          aria-hidden
          className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
        />
        <Input
          role="combobox"
          aria-label={p.searchLabel}
          aria-expanded
          aria-controls={listboxId}
          aria-autocomplete="list"
          aria-activedescendant={flat.length > 0 ? optionId(current) : undefined}
          placeholder={p.searchLabel}
          value={query}
          onChange={(e) => {
            setQuery(e.target.value);
            setActive(0);
          }}
          onKeyDown={onKeyDown}
          className="h-8 pl-8"
        />
      </div>
      {p.status === "pending" && (
        <p className="px-2 py-1 text-muted-foreground text-sm">{t("state.loading")}</p>
      )}
      {p.status === "error" && (
        <p className="px-2 py-1 text-destructive text-sm">{t("settings.pickerFailed")}</p>
      )}
      {p.status === "success" && flat.length === 0 && (p.typed === undefined || text !== "") && (
        <p className="px-2 py-1 text-muted-foreground text-sm">{t("settings.noMatches")}</p>
      )}
      <div
        id={listboxId}
        role="listbox"
        aria-label={p.label}
        aria-multiselectable={multiple === true || undefined}
        className="scroll-shadow flex max-h-72 pointer-coarse:max-h-[min(22rem,calc(var(--radix-popover-content-available-height)-5rem))] flex-col gap-0.5 overflow-y-auto"
      >
        {shown.map((g) => {
          const headingId = `${base}-g${g.id}`;
          return (
            // biome-ignore lint/a11y/useSemanticElements: a listbox's option group is role="group" (a fieldset isn't an allowed listbox child)
            <div
              key={g.id}
              role="group"
              aria-labelledby={g.heading !== undefined ? headingId : undefined}
            >
              {g.heading !== undefined && (
                <div
                  id={headingId}
                  role="presentation"
                  className="px-2 pt-2 pb-1 font-medium text-muted-foreground text-xs uppercase"
                >
                  {g.heading}
                </div>
              )}
              {g.options.map((o) => {
                const i = index++;
                const isSelected = selected(o.id);
                return (
                  // biome-ignore lint/a11y/useKeyWithClickEvents: the combobox's input handles the keys (aria-activedescendant)
                  <div
                    key={o.id}
                    id={optionId(i)}
                    role="option"
                    aria-selected={isSelected}
                    tabIndex={-1}
                    data-active={i === current || undefined}
                    onMouseMove={() => setActive(i)}
                    onClick={() => pick(o)}
                    className="flex cursor-pointer items-center gap-2 rounded-md px-2 py-1.5 pointer-coarse:min-h-11 text-sm data-active:bg-muted aria-selected:font-medium"
                  >
                    {multiple === true && (
                      <span
                        aria-hidden
                        className={cn(
                          "flex size-4 shrink-0 items-center justify-center rounded-[4px] border border-input",
                          isSelected && "border-primary bg-primary text-primary-foreground",
                        )}
                      >
                        {isSelected && <Check className="size-3.5" />}
                      </span>
                    )}
                    {o.marker}
                    <span className="flex-1 truncate">{o.name}</span>
                    <Note text={o.note} />
                    {multiple !== true && isSelected && <Check aria-hidden className="size-4" />}
                  </div>
                );
              })}
            </div>
          );
        })}
      </div>
    </div>
  );
}

/** A role's name: Deleted role for one the server lacks, its ID until `roles` are read. */
export function roleName(
  roles: readonly { readonly id: string; readonly name: string }[] | undefined,
  id: string,
): string {
  return roles === undefined ? id : (roles.find((r) => r.id === id)?.name ?? t("form.deletedRole"));
}

/** A role picker over `roles`, loaded as `status` says: an ID the list lacks shows bare. */
export function rolesKind(roles: readonly RoleOption[], status: PickerKind["status"]): PickerKind {
  return {
    groups: roleGroups(roles),
    status,
    nameOf: (id: string) => roles.find((r) => r.id === id)?.name ?? id,
    markerOf: (id: string) => <RoleDot color={roles.find((r) => r.id === id)?.color} />,
    addLabel: t("settings.addRole"),
    searchLabel: t("settings.searchRoles"),
  };
}

/** What a channel picker reads of a channel; categories are listed for the headings. */
export interface ChannelOption {
  readonly id: string;
  readonly name: string;
  /** Discord's channel type number. */
  readonly type: number;
  readonly position: number;
  readonly parentId: string | null;
}

/** Discord's channel type numbers drawn with an icon of their own. */
const channelIcons: Readonly<Record<number, LucideIcon>> = {
  2: Volume2,
  4: Folder,
  5: Megaphone,
  10: MessageSquareText,
  11: MessageSquareText,
  12: MessageSquareText,
  13: Radio,
  15: MessagesSquare,
  16: Image,
};
const categoryType = 4;

/** A channel's icon by its type; # for a text channel. */
export function ChannelIcon({ type }: { readonly type: number | undefined }) {
  const Icon = (type !== undefined ? channelIcons[type] : undefined) ?? Hash;
  return <Icon aria-hidden className="size-4 shrink-0 text-muted-foreground" />;
}

/**
 * The channels a picker offers, grouped by category in the server's order: channels outside a
 * category first. `types` (Discord's numbers) limits them; categories are offered only when it
 * names them.
 */
export function channelGroups(
  channels: readonly ChannelOption[],
  types: readonly number[],
): OptionGroup[] {
  const offered = (c: ChannelOption) =>
    types.length === 0 ? c.type !== categoryType : types.includes(c.type);
  const option = (c: ChannelOption): PickerOption => ({
    id: c.id,
    name: c.name,
    marker: <ChannelIcon type={c.type} />,
  });
  const byPos = [...channels].sort((a, b) => a.position - b.position);
  const categories = byPos.filter((c) => c.type === categoryType);
  const known = new Set(categories.map((c) => c.id));
  const top = byPos.filter(
    (c) => offered(c) && (c.type === categoryType || c.parentId === null || !known.has(c.parentId)),
  );
  const out: OptionGroup[] = [];
  if (top.length > 0) {
    out.push({ id: "", options: top.map(option) });
  }
  for (const cat of categories) {
    const children = byPos.filter(
      (c) => c.parentId === cat.id && c.type !== categoryType && offered(c),
    );
    if (children.length > 0) {
      out.push({ id: cat.id, heading: cat.name, options: children.map(option) });
    }
  }
  return out;
}

/** A channel picker over `channels`, loaded as `status` says, offering `types` (channelGroups): an
 * ID the list lacks shows bare. */
export function channelsKind(
  channels: readonly ChannelOption[],
  types: readonly number[],
  status: PickerKind["status"],
): PickerKind {
  return {
    groups: channelGroups(channels, types),
    status,
    nameOf: (id: string) => channels.find((c) => c.id === id)?.name ?? id,
    markerOf: (id: string) => <ChannelIcon type={channels.find((c) => c.id === id)?.type} />,
    addLabel: t("settings.addChannel"),
    searchLabel: t("settings.searchChannels"),
  };
}
