import { useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, LoaderCircle, Plus, Search, XIcon } from "lucide-react";
import { type KeyboardEvent, useEffect, useId, useMemo, useRef, useState } from "react";
import { Link } from "react-router";
import { type Members, PathMembers } from "@/api/gen/dashboard";
import type { Person } from "@/api/gen/people";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { cn } from "@/lib/utils";
import { useApi } from "./api";
import { personAvatarUrl } from "./avatar";
import { linkClass } from "./link";
import { isId } from "./list";
import { t } from "./strings";

// How the dashboard shows people (ADR 0013 §3): names and avatars from a list's `people`, chips
// named through the member search, and the member picker every people filter uses.
/** The people a response names, keyed by ID. */
export type People = Readonly<Record<string, Person>>;

/** The member page's path for a person (ADR 0013 §8). */
export function memberPath(id: string): string {
  return `/members/${id}`;
}

/** The query key of one person, as the member search named them. */
export function personKey(id: string): readonly [string, string] {
  return ["person", id];
}

/** Whether the member search treats `v` as an ID (one of 17 digits or more): only those can be looked up. */
function lookupable(v: string): boolean {
  return v.length >= 17 && isId(v);
}

/** At most how many chips the member search is asked to name. */
const maxLookups = 5;

/**
 * Names `ids` for filter chips: from `known` (a page's people), else from the people cache
 * (usePeopleCache, a member picker), else, once `lookUp`, from the member search with the ID as q,
 * for the first maxLookups IDs neither names. Repeats are named once.
 */
export function useNames(given: readonly string[], known: People, lookUp: boolean): People {
  const api = useApi();
  const queryClient = useQueryClient();
  const ids = [...new Set(given)];
  // The IDs this hook has asked about keep their slot once answered, so the answers don't free
  // slots for further lookups.
  const asked = useRef(new Set<string>()).current;
  const lookups = new Set(
    ids
      .filter(
        (id) =>
          known[id] === undefined &&
          lookupable(id) &&
          (asked.has(id) || queryClient.getQueryData(personKey(id)) === undefined),
      )
      .slice(0, maxLookups),
  );
  if (lookUp) {
    for (const id of lookups) {
      asked.add(id);
    }
  }
  const found = useQueries({
    queries: ids.map((id) => ({
      queryKey: personKey(id),
      queryFn: async ({ signal }: { signal: AbortSignal }): Promise<Person | null> => {
        const m = await api.get<Members>(`${PathMembers}?q=${id}`, signal);
        return m.items.find((p) => p.id === id) ?? null;
      },
      enabled: lookUp && lookups.has(id),
      staleTime: Number.POSITIVE_INFINITY,
      refetchInterval: false,
    })),
    combine: foundData,
  });
  const key = ids.join(",");
  return useMemo(() => {
    const out: Record<string, Person> = {};
    for (const [i, id] of key.split(",").entries()) {
      const p = known[id] ?? found[i] ?? undefined;
      if (p !== undefined && p !== null) {
        out[id] = p;
      }
    }
    return out;
  }, [key, known, found]);
}

// The lookups' answers; a stable function, so useQueries keeps the same array while they hold.
function foundData(results: readonly { data?: Person | null | undefined }[]) {
  return results.map((r) => r.data);
}

/** Keeps each person `people` names in the people cache, so a chip is named while a list loads. */
export function usePeopleCache(people: People): void {
  const queryClient = useQueryClient();
  useEffect(() => {
    for (const p of Object.values(people)) {
      queryClient.setQueryData(personKey(p.id), p);
    }
  }, [people, queryClient]);
}

/** The people a list's pages name, the first page naming one first; kept in the people cache. */
export function usePagePeople(pages: readonly { readonly people: People }[] | undefined): People {
  const people = useMemo<People>(
    () => Object.assign({}, ...(pages ?? []).map((p) => p.people).reverse()),
    [pages],
  );
  usePeopleCache(people);
  return people;
}

/**
 * The people a list's pages name, and those of `chips`, its people filters. The chips the pages don't
 * name are looked up once the list has answered, or when it isn't `listed`.
 */
export function useListPeople(
  pages: readonly { readonly people: People }[] | undefined,
  chips: readonly string[],
  listed = true,
): People {
  const known = usePagePeople(pages);
  const names = useNames(chips, known, !listed || pages !== undefined);
  return useMemo(() => ({ ...names, ...known }), [names, known]);
}

/** A person's name, else their ID. */
export function nameOf(people: People, id: string): string {
  const name = people[id]?.name ?? "";
  return name === "" ? id : name;
}

/** A person's avatar: theirs, else Discord's default; their initial if it fails to load. */
export function PersonAvatar({
  id,
  person,
  className,
}: {
  readonly id: string;
  readonly person: Person | undefined;
  readonly className?: string;
}) {
  const src = personAvatarUrl(person ?? { id, avatar: "" }, 64);
  // The URL that failed: another person's avatar gets its own try.
  const [failed, setFailed] = useState("");
  const base = cn("size-5 shrink-0 rounded-full bg-muted", className);
  if (failed === src) {
    const name = person?.name ?? "";
    return (
      <span
        aria-hidden
        className={cn(base, "flex items-center justify-center text-[0.6em] text-muted-foreground")}
      >
        {(name === "" ? id : name).slice(0, 1).toUpperCase()}
      </span>
    );
  }
  return (
    <img
      src={src}
      alt=""
      loading="lazy"
      referrerPolicy="no-referrer"
      onError={() => setFailed(src)}
      className={cn(base, "object-cover")}
    />
  );
}

interface PersonProps {
  readonly id: string;
  /** Who `id` is, when known. */
  readonly person: Person | undefined;
  /** Where the name links; plain text without. */
  readonly to?: string;
  /** The link's accessible name, when it says more than the name. */
  readonly linkLabel?: string;
  readonly className?: string;
}

/** A person: avatar and name (the ID when unknown, in mono), a link when `to` is given. */
export function PersonName({ id, person, to, linkLabel, className }: PersonProps) {
  const named = person !== undefined && person.name !== "";
  const label = (
    <span className={cn("truncate", !named && "font-mono text-xs", person?.left && "opacity-70")}>
      {named ? person.name : id}
    </span>
  );
  const inner = (
    <>
      <PersonAvatar id={id} person={person} />
      {label}
    </>
  );
  const base = cn(
    "relative inline-flex min-h-8 min-w-0 max-w-full items-center gap-1.5 text-sm",
    className,
  );
  if (to === undefined) {
    return (
      <span className={base} title={person?.left ? t("people.left") : undefined}>
        {inner}
      </span>
    );
  }
  return (
    <Link
      to={to}
      aria-label={linkLabel}
      title={person?.left ? t("people.left") : undefined}
      className={cn(base, linkClass)}
    >
      {inner}
    </Link>
  );
}

// How long typing pauses before the member search is asked.
const searchDelay = 250;

interface MemberPickerProps {
  /** The add button's ID, for the field's label. */
  readonly id: string;
  readonly labelId: string;
  readonly value: readonly string[];
  /** Names for the chosen IDs. */
  readonly people: People;
  readonly onChange: (ids: readonly string[]) => void;
  /** At most how many people the set holds; the search is off once it is full. */
  readonly max: number;
}

/**
 * A set of people: chips with remove buttons, and Add opening the member search (GET
 * /api/members: names in the server, people who left, a pasted ID); picking toggles a person.
 */
export function MemberPicker({ id, labelId, value, people, onChange, max }: MemberPickerProps) {
  const [open, setOpen] = useState(false);
  const add = useRef<HTMLButtonElement>(null);
  const queryClient = useQueryClient();
  const listboxId = useId();
  const full = value.length >= max;
  const pick = (p: Person) => {
    queryClient.setQueryData(personKey(p.id), p);
    if (value.includes(p.id)) {
      onChange(value.filter((v) => v !== p.id));
    } else if (!full) {
      onChange([...value, p.id]);
    }
  };
  return (
    <fieldset
      aria-labelledby={labelId}
      className="m-0 flex min-w-0 flex-wrap items-center gap-1.5 rounded-md border border-input p-1.5 dark:bg-input/30"
    >
      {value.map((v) => {
        const name = nameOf(people, v);
        return (
          <span
            key={v}
            className="inline-flex min-w-0 items-center gap-1.5 rounded-md bg-secondary py-0.5 pr-0.5 pl-1 font-medium text-xs"
          >
            <PersonAvatar id={v} person={people[v]} className="size-4" />
            <span className="max-w-32 truncate">{name}</span>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              className="size-8 sm:size-6"
              aria-label={t("people.remove", { name })}
              onClick={() => {
                onChange(value.filter((x) => x !== v));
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
            id={id}
            type="button"
            variant="ghost"
            size="sm"
            className="text-muted-foreground"
            aria-haspopup="listbox"
            aria-expanded={open}
            aria-controls={open ? listboxId : undefined}
            aria-labelledby={`${labelId} ${id}`}
          >
            <Plus aria-hidden />
            {t("people.add")}
          </Button>
        </PopoverTrigger>
        <PopoverContent align="start" className="w-72 p-2">
          <MemberSearch
            listboxId={listboxId}
            selected={value}
            full={full}
            max={max}
            onPick={pick}
          />
        </PopoverContent>
      </Popover>
    </fieldset>
  );
}

/** The members `text` finds, asked once typing pauses; `settled`: they are the answer to what is typed
 * now, or that failed. */
export function useMemberSearch(text: string, enabled = true) {
  const api = useApi();
  const [q, setQ] = useState("");
  useEffect(() => {
    const id = setTimeout(() => setQ(text.trim()), searchDelay);
    return () => clearTimeout(id);
  }, [text]);
  const found = useQuery({
    queryKey: ["members", q],
    queryFn: ({ signal }) => api.get<Members>(`${PathMembers}?q=${encodeURIComponent(q)}`, signal),
    enabled: enabled && q !== "",
    staleTime: 30_000,
    refetchInterval: false,
  });
  // Offline it waits, pending but not loading.
  const asked = !found.isLoading && found.fetchStatus !== "paused";
  return { q, found, settled: text.trim() === q && asked };
}

interface MemberSearchProps {
  readonly listboxId: string;
  readonly selected: readonly string[];
  /** The set is full: the search is off. */
  readonly full: boolean;
  readonly max: number;
  readonly onPick: (p: Person) => void;
  /** Picking toggles a person in a set (the default); false: picking opens one. */
  readonly multi?: boolean;
}

/**
 * The search box, a combobox over the member search's results: Arrow keys, Home and End move the
 * active option, Enter picks it.
 */
export function MemberSearch({
  listboxId,
  selected,
  full,
  max,
  onPick,
  multi = true,
}: MemberSearchProps) {
  const [text, setText] = useState("");
  const [active, setActive] = useState(0);
  const base = useId();
  const { q, found } = useMemberSearch(text, !full);
  const items = q === "" || full ? [] : (found.data?.items ?? []);
  const current = Math.min(active, items.length - 1);
  const optionId = (i: number) => `${base}-o${i}`;
  const move = (i: number) => {
    setActive(i);
    document.getElementById(optionId(i))?.scrollIntoView?.({ block: "nearest" });
  };
  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    // Safari sends the Enter confirming a composition with isComposing false and keyCode 229.
    if (e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229) {
      return;
    }
    const last = items.length - 1;
    if (last < 0) {
      return;
    }
    const keys: Record<string, () => void> = {
      ArrowDown: () => move(current >= last ? 0 : current + 1),
      ArrowUp: () => move(current <= 0 ? last : current - 1),
      Home: () => move(0),
      End: () => move(last),
      Enter: () => {
        // The results are for an earlier text until the search settles.
        if (text.trim() !== q) {
          return;
        }
        const p = items[current];
        if (p !== undefined) {
          onPick(p);
        }
      },
    };
    const action = keys[e.key];
    if (action !== undefined) {
      e.preventDefault();
      action();
    }
  };
  let status = "";
  if (full) {
    status = t("people.max", { max });
  } else if (q !== "" && found.isError) {
    status = t("people.searchFailed");
  } else if (found.isSuccess && items.length === 0) {
    status = t("list.noMatches");
  }
  return (
    <div className="flex flex-col gap-2">
      <div className="relative">
        <Search
          aria-hidden
          className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
        />
        <Input
          role="combobox"
          aria-label={t("people.findMember")}
          aria-expanded
          aria-controls={listboxId}
          aria-autocomplete="list"
          aria-activedescendant={items.length > 0 ? optionId(current) : undefined}
          placeholder={t("people.findMember")}
          autoComplete="off"
          maxLength={100}
          disabled={full}
          value={text}
          onChange={(e) => {
            setText(e.target.value);
            setActive(0);
          }}
          onKeyDown={onKeyDown}
          className="h-8 pl-8"
        />
        {found.isFetching && (
          <LoaderCircle
            aria-hidden
            className="absolute top-1/2 right-2.5 size-4 -translate-y-1/2 animate-spin text-muted-foreground"
          />
        )}
      </div>
      {status !== "" && (
        <p
          className={cn(
            "px-2 py-1 text-sm",
            !full && found.isError ? "text-destructive" : "text-muted-foreground",
          )}
        >
          {status}
        </p>
      )}
      <div
        id={listboxId}
        role="listbox"
        aria-label={t("people.findMember")}
        aria-multiselectable={multi}
        className="scroll-shadow flex max-h-72 pointer-coarse:max-h-[min(22rem,calc(var(--radix-popover-content-available-height)-5rem))] flex-col gap-0.5 overflow-y-auto"
      >
        {items.map((p, i) => {
          const isSelected = selected.includes(p.id);
          return (
            // biome-ignore lint/a11y/useKeyWithClickEvents: the combobox's input handles the keys (aria-activedescendant)
            <div
              key={p.id}
              id={optionId(i)}
              role="option"
              aria-selected={multi ? isSelected : i === current}
              tabIndex={-1}
              data-active={i === current || undefined}
              onMouseMove={() => setActive(i)}
              // Focus stays in the combobox.
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => onPick(p)}
              className="flex cursor-pointer items-center gap-2 rounded-md px-2 py-1.5 pointer-coarse:min-h-11 text-sm data-active:bg-muted aria-selected:font-medium"
            >
              <PersonAvatar id={p.id} person={p} />
              <span className="flex min-w-0 flex-1 flex-col">
                <span className={cn("truncate", p.name === "" && "font-mono text-xs")}>
                  {p.name === "" ? p.id : p.name}
                </span>{" "}
                {p.left && (
                  <span className="text-muted-foreground text-xs">{t("people.left")}</span>
                )}
              </span>
              {isSelected && <Check aria-hidden className="size-4" />}
            </div>
          );
        })}
      </div>
    </div>
  );
}
