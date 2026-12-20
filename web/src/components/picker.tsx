import { Check, ChevronDown, LoaderCircle, Plus, Search, XIcon } from "lucide-react";
import { type KeyboardEvent, type ReactNode, useEffect, useId, useRef, useState } from "react";
import { t } from "@/app/strings";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { cn } from "@/lib/utils";

// The pickers the settings pages and the tag forms share: one ID or a list of IDs, chosen from
// grouped options in a searchable listbox; and a role picker's kind over a list of roles.

export function RoleDot({ color }: { readonly color: number | undefined }) {
  return (
    <span
      aria-hidden
      className={cn(
        "inline-block size-2.5 shrink-0 rounded-full",
        (color ?? 0) === 0 && "bg-muted-foreground",
      )}
      style={
        color !== undefined && color !== 0
          ? { backgroundColor: `#${color.toString(16).padStart(6, "0")}` }
          : undefined
      }
    />
  );
}

export interface PickerOption {
  readonly id: string;
  readonly name: string;
  readonly marker: ReactNode;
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

/** What a picker of one kind shows: its options and how a value is named and marked. */
export interface PickerKind {
  readonly groups: readonly OptionGroup[];
  readonly status: "pending" | "error" | "success";
  /** A value's name; an ID the list lacks shows bare once the list has loaded. */
  readonly nameOf: (id: string) => string;
  readonly markerOf: (id: string) => ReactNode;
  readonly addLabel: string;
  readonly searchLabel: string;
}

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
  readonly onChange: (v: string | null) => void;
}

interface ListProps extends PickerBase {
  readonly value: readonly string[];
  readonly onChange: (v: readonly string[]) => void;
}

/** A value's name, or "Loading" with a spinner while the list that names it loads. */
function ValueName({ kind, id }: { readonly kind: PickerKind; readonly id: string }) {
  if (kind.status === "pending") {
    return (
      <span className="inline-flex items-center gap-1.5 text-muted-foreground">
        <LoaderCircle aria-hidden className="size-3.5 animate-spin" />
        {t("state.loading")}
      </span>
    );
  }
  return <>{kind.nameOf(id)}</>;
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
                t(p.unsetOff ? "settings.off" : "settings.notSet")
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
        <span aria-hidden className="size-9 shrink-0" />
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
        const name = p.status === "pending" ? id : p.nameOf(id);
        return (
          <span
            key={id}
            className="inline-flex items-center gap-1.5 rounded-md bg-secondary py-0.5 pr-0.5 pl-2 font-medium text-xs"
          >
            {p.status !== "pending" && p.markerOf(id)}
            <ValueName kind={p} id={id} />
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={t("settings.remove", { name })}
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
 * the active option, Enter picks it (toggles it in a list), typing filters by name or category.
 */
function OptionList(p: OptionListProps) {
  const { listboxId, multiple, selected, onPick } = p;
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(() =>
    Math.max(
      0,
      p.groups.flatMap((g) => g.options).findIndex((o) => o.id === p.initial),
    ),
  );
  const base = useId();
  const shown = filterGroups(p.groups, query);
  const flat = shown.flatMap((g) => g.options);
  const current = Math.min(active, flat.length - 1);
  const optionId = (i: number) => `${base}-o${i}`;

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
          onPick(o.id);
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
      {p.status === "success" && flat.length === 0 && (
        <p className="px-2 py-1 text-muted-foreground text-sm">{t("settings.noMatches")}</p>
      )}
      <div
        id={listboxId}
        role="listbox"
        aria-label={p.label}
        aria-multiselectable={multiple === true || undefined}
        className="flex max-h-72 flex-col gap-0.5 overflow-y-auto"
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
                    onClick={() => onPick(o.id)}
                    className="flex cursor-pointer items-center gap-2 rounded-md px-2 py-1.5 text-sm data-active:bg-muted aria-selected:font-medium"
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
