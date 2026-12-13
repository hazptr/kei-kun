import { useQuery } from "@tanstack/react-query";
import { ListFilter, Search, XIcon } from "lucide-react";
import { type ReactNode, useEffect, useId, useMemo, useState } from "react";
import { Navigate, useLocation, useSearchParams } from "react-router";
import { type Members, PathMembers } from "@/api/gen/dashboard";
import {
  type Channel,
  type Channels,
  CodeRangeTooLong,
  KindDeleted,
  KindEdited,
  MaxFilterIDs,
  MaxTextRangeDays,
  type MessageEntry,
  type Messages,
} from "@/api/gen/modlog";
import type { Person } from "@/api/gen/people";
import { useApi } from "@/app/api";
import { DayInput, dayLabel, FilterChip, ListState, useList } from "@/app/list";
import { errorText, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { Alert, AlertTitle } from "@/components/ui/alert";
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Sheet, SheetContent, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { useIsMobile } from "@/hooks/use-mobile";
import { cn } from "@/lib/utils";
import { MessageLog } from "./log";
import {
  badRange,
  channelsKey,
  channelsPath,
  filterSearch,
  type Kind,
  type MessageFilters,
  messageFilters,
  messagesQuery,
  type Names,
  noFilters,
  personAvatar,
  rangeDays,
  textRangeTooLong,
} from "./model";

// The Messages page (ADR 0013 §6, §14): the recorded deletes and edits as a chat log, searched by
// text and filtered by author, channel, kind and dates, every filter in the URL.

/** /m/modlog: the section's one page, keeping the filters. */
export function MessagesIndex() {
  const { search } = useLocation();
  return <Navigate to={{ pathname: "messages", search }} replace />;
}

/** The logged channels, for the filter and the entries' channel names. */
function useChannels() {
  const api = useApi();
  return useQuery({
    queryKey: channelsKey,
    queryFn: ({ signal }) => api.get<Channels>(channelsPath, signal),
    staleTime: 5 * 60_000,
  });
}

export function MessagesPage() {
  const [params, setParams] = useSearchParams();
  const filters = messageFilters(params);
  const [open, setOpen] = useState(false);
  const isMobile = useIsMobile();
  // People picked in the author filter, to name their chips before a page names them.
  const [picked, setPicked] = useState<Readonly<Record<string, Person>>>({});
  const path = messagesQuery(filters);
  const rangeBad = badRange(filters);
  const textTooLong = textRangeTooLong(filters);
  const query = useList<MessageEntry, Messages>(
    ["modlog", "messages", path],
    path,
    !rangeBad && !textTooLong,
    false,
  );
  const channels = useChannels();
  const names = useMemo((): Names => {
    const people: Record<string, Person> = { ...picked };
    const threads: Record<string, string> = {};
    for (const p of query.data?.pages ?? []) {
      Object.assign(people, p.people);
      Object.assign(threads, p.threads);
    }
    return {
      people,
      threads,
      channels: new Map((channels.data?.channels ?? []).map((c) => [c.id, c])),
    };
  }, [picked, query.data, channels.data]);
  const apply = (next: MessageFilters, replace = false) =>
    setParams(filterSearch(next), { replace });
  const search = filterSearch(filters).toString();
  const days = rangeDays(query.data?.pages[0]?.from);
  const personName = (id: string) => {
    const n = names.people[id]?.name ?? "";
    return n === "" ? id : n;
  };
  const channelName = (id: string) => `#${names.channels.get(id)?.name ?? id}`;
  const chips: { key: string; name: string; value: string; next: MessageFilters }[] = [];
  for (const a of filters.authors) {
    chips.push({
      key: `author-${a}`,
      name: t("messages.author"),
      value: personName(a),
      next: { ...filters, authors: filters.authors.filter((x) => x !== a) },
    });
  }
  for (const c of filters.channels) {
    chips.push({
      key: `channel-${c}`,
      name: t("messages.channel"),
      value: channelName(c),
      next: { ...filters, channels: filters.channels.filter((x) => x !== c) },
    });
  }
  if (filters.from !== "") {
    chips.push({
      key: "from",
      name: t("messages.from"),
      value: dayLabel(filters.from),
      next: { ...filters, from: "" },
    });
  }
  if (filters.to !== "") {
    chips.push({
      key: "to",
      name: t("messages.to"),
      value: dayLabel(filters.to),
      next: { ...filters, to: "" },
    });
  }
  if (filters.message !== "") {
    chips.push({
      key: "message",
      name: t("messages.message"),
      value: filters.message,
      next: { ...filters, message: "" },
    });
  }
  const anyFilter = search !== "";
  // The range a list without dates covers: the default week, or the retention when shorter.
  const defaultRange = filters.from === "" && filters.to === "" && filters.message === "";
  const form = (
    <FilterForm
      filters={filters}
      onChange={apply}
      channels={channels.data?.channels}
      channelsError={channels.error}
      onPick={(p) => setPicked((prev) => ({ ...prev, [p.id]: p }))}
    />
  );
  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-4">
      <h1 className="font-semibold text-2xl">{t("messages.title")}</h1>
      <div className="flex flex-col gap-2 md:flex-row md:items-center">
        <SearchField value={filters.q} onSearch={(q) => apply({ ...filters, q })} />
        <div className="flex items-center gap-2">
          <ToggleGroup
            type="single"
            variant="outline"
            spacing={0}
            aria-label={t("messages.kind")}
            value={filters.kind === "" ? "both" : filters.kind}
            onValueChange={(v) => {
              const kind: Kind = v === KindDeleted || v === KindEdited ? v : "";
              if (v !== "") {
                apply({ ...filters, kind });
              }
            }}
          >
            <ToggleGroupItem value="both">{t("messages.both")}</ToggleGroupItem>
            <ToggleGroupItem value={KindDeleted}>{t("messages.deleted")}</ToggleGroupItem>
            <ToggleGroupItem value={KindEdited}>{t("messages.edited")}</ToggleGroupItem>
          </ToggleGroup>
          <Button
            variant="outline"
            aria-expanded={open}
            onClick={() => setOpen((o) => !o)}
            className={cn(open && !isMobile && "bg-muted")}
          >
            <ListFilter aria-hidden />
            {t("list.filters")}
          </Button>
        </div>
      </div>
      {(anyFilter || defaultRange) && (
        <div className="flex flex-wrap items-center gap-2">
          {defaultRange && (
            <span className="inline-flex h-8 items-center rounded-md border border-dashed px-2.5 text-muted-foreground text-sm">
              {days > 1 ? t("messages.lastDays", { days }) : t("messages.lastDay")}
            </span>
          )}
          {chips.map((c) => (
            <FilterChip key={c.key} name={c.name} value={c.value} onRemove={() => apply(c.next)} />
          ))}
          {anyFilter && (
            <Button variant="ghost" size="sm" onClick={() => apply(noFilters)}>
              {t("list.clear")}
            </Button>
          )}
        </div>
      )}
      {isMobile ? (
        <Sheet open={open} onOpenChange={setOpen}>
          <SheetContent side="bottom" className="max-h-[85svh] overflow-y-auto">
            <SheetHeader>
              <SheetTitle>{t("list.filters")}</SheetTitle>
            </SheetHeader>
            <div className="px-4 pb-6">{form}</div>
          </SheetContent>
        </Sheet>
      ) : (
        open && <div className="rounded-lg border p-4">{form}</div>
      )}
      {rangeBad || textTooLong ? (
        <Alert>
          <AlertTitle>
            {rangeBad
              ? t("messages.badRange")
              : t("messages.textRange", { days: MaxTextRangeDays })}
          </AlertTitle>
        </Alert>
      ) : (
        <ListState query={query} lines={[CodeRangeTooLong]}>
          {(items) => <MessageLog items={items} names={names} search={search} />}
        </ListState>
      )}
    </div>
  );
}

/** The text search: sent on Enter, cleared with its button. */
function SearchField({
  value,
  onSearch,
}: {
  readonly value: string;
  readonly onSearch: (q: string) => void;
}) {
  const [text, setText] = useState(value);
  const [seen, setSeen] = useState(value);
  if (value !== seen) {
    // The URL's search changed elsewhere (Clear, the back button): show it.
    setSeen(value);
    setText(value);
  }
  return (
    <search className="flex-1">
      <form
        className="relative"
        onSubmit={(e) => {
          e.preventDefault();
          onSearch(text.trim());
        }}
      >
        <Search
          aria-hidden
          className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
        />
        <Input
          type="search"
          enterKeyHint="search"
          maxLength={100}
          aria-label={t("messages.search")}
          placeholder={t("messages.search")}
          value={text}
          onChange={(e) => setText(e.target.value)}
          className="pr-9 pl-8 [&::-webkit-search-cancel-button]:hidden"
        />
        {text !== "" && (
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            aria-label={t("messages.clearSearch")}
            className="absolute top-1/2 right-2 -translate-y-1/2"
            onClick={() => {
              setText("");
              onSearch("");
            }}
          >
            <XIcon aria-hidden />
          </Button>
        )}
      </form>
    </search>
  );
}

interface FilterFormProps {
  readonly filters: MessageFilters;
  /** `replace`: a date settled, replacing the history entry instead of adding one. */
  readonly onChange: (f: MessageFilters, replace?: boolean) => void;
  readonly channels: readonly Channel[] | undefined;
  readonly channelsError: unknown;
  readonly onPick: (p: Person) => void;
}

/** The filter fields: each change goes to the URL at once. */
function FilterForm({ filters, onChange, channels, channelsError, onPick }: FilterFormProps) {
  const id = useId();
  return (
    <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
      <Field label={t("messages.author")} htmlFor={`${id}-author`}>
        <AuthorPicker
          id={`${id}-author`}
          selected={filters.authors}
          onAdd={(p) => {
            onPick(p);
            onChange({ ...filters, authors: [...filters.authors, p.id], message: "" });
          }}
        />
      </Field>
      <Field label={t("messages.channel")} htmlFor={`${id}-channel`}>
        <ChannelPicker
          id={`${id}-channel`}
          channels={channels}
          error={channelsError}
          selected={filters.channels}
          onChange={(c) => onChange({ ...filters, channels: c, message: "" })}
        />
      </Field>
      <Field label={t("messages.from")} htmlFor={`${id}-from`}>
        <DayInput
          id={`${id}-from`}
          value={filters.from}
          max={filters.to}
          onCommit={(from) => onChange({ ...filters, from }, true)}
        />
      </Field>
      <Field label={t("messages.to")} htmlFor={`${id}-to`}>
        <DayInput
          id={`${id}-to`}
          value={filters.to}
          min={filters.from}
          invalid={badRange(filters)}
          onCommit={(to) => onChange({ ...filters, to }, true)}
        />
      </Field>
    </div>
  );
}

function Field({
  label,
  htmlFor,
  children,
}: {
  readonly label: string;
  readonly htmlFor: string;
  readonly children: ReactNode;
}) {
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <label htmlFor={htmlFor} className="font-medium text-sm">
        {label}
      </label>
      {children}
    </div>
  );
}

/** `value` once it has stayed the same for `ms`. */
function useSettled(value: string, ms: number): string {
  const [settled, setSettled] = useState(value);
  useEffect(() => {
    const id = setTimeout(() => setSettled(value), ms);
    return () => clearTimeout(id);
  }, [value, ms]);
  return settled;
}

/** The author filter: the member search (in the server, left, or a pasted ID), picked to add. */
function AuthorPicker({
  id,
  selected,
  onAdd,
}: {
  readonly id: string;
  readonly selected: readonly string[];
  readonly onAdd: (p: Person) => void;
}) {
  const api = useApi();
  const [text, setText] = useState("");
  const q = useSettled(text.trim(), 300);
  const full = selected.length >= MaxFilterIDs;
  const found = useQuery({
    queryKey: ["members", q],
    queryFn: ({ signal }) => api.get<Members>(`${PathMembers}?q=${encodeURIComponent(q)}`, signal),
    enabled: q !== "" && !full,
    staleTime: 30_000,
  });
  return (
    <div className="flex flex-col gap-2">
      <div className="relative">
        <Search
          aria-hidden
          className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
        />
        <Input
          id={id}
          type="search"
          autoComplete="off"
          placeholder={t("messages.findMember")}
          maxLength={100}
          disabled={full}
          value={text}
          onChange={(e) => setText(e.target.value)}
          className="pl-8"
        />
      </div>
      {full && (
        <p className="text-muted-foreground text-xs">
          {t("messages.maxValues", { max: MaxFilterIDs })}
        </p>
      )}
      {q !== "" && !full && <MemberResults query={found} selected={selected} onAdd={onAdd} />}
    </div>
  );
}

function MemberResults({
  query,
  selected,
  onAdd,
}: {
  readonly query: ReturnType<typeof useQuery<Members>>;
  readonly selected: readonly string[];
  readonly onAdd: (p: Person) => void;
}) {
  if (query.isPending) {
    return <Loading className="flex justify-center p-2" />;
  }
  if (query.isError) {
    return <p className="text-destructive text-sm">{errorText(query.error)}</p>;
  }
  const items = query.data.items.filter((p) => !selected.includes(p.id));
  if (items.length === 0) {
    return <p className="text-muted-foreground text-sm">{t("messages.noMatches")}</p>;
  }
  return (
    <ul className="flex max-h-60 flex-col overflow-y-auto rounded-md border p-1">
      {items.map((p) => {
        const name = p.name === "" ? p.id : p.name;
        return (
          <li key={p.id}>
            <button
              type="button"
              aria-label={t(p.left ? "messages.addLeft" : "messages.add", { name })}
              onClick={() => onAdd(p)}
              className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-sm hover:bg-accent"
            >
              <Avatar className="size-6">
                <AvatarImage src={personAvatar(p, 32)} alt="" />
                <AvatarFallback className="text-xs">
                  {name.slice(0, 1).toUpperCase()}
                </AvatarFallback>
              </Avatar>
              <span className={cn("min-w-0 flex-1 truncate", p.name === "" && "font-mono")}>
                {name}
              </span>
              {p.left && (
                <span className="text-muted-foreground text-xs">{t("messages.left")}</span>
              )}
            </button>
          </li>
        );
      })}
    </ul>
  );
}

/** The channel filter: the logged channels, searchable, any number ticked (up to the limit). */
function ChannelPicker({
  id,
  channels,
  error,
  selected,
  onChange,
}: {
  readonly id: string;
  readonly channels: readonly Channel[] | undefined;
  readonly error: unknown;
  readonly selected: readonly string[];
  readonly onChange: (c: readonly string[]) => void;
}) {
  const [text, setText] = useState("");
  if (channels === undefined) {
    return error === null || error === undefined ? (
      <Loading className="flex justify-center p-2" />
    ) : (
      <p className="text-destructive text-sm">{errorText(error)}</p>
    );
  }
  const q = text.trim().toLowerCase();
  const shown = q === "" ? channels : channels.filter((c) => c.name.toLowerCase().includes(q));
  const full = selected.length >= MaxFilterIDs;
  return (
    <div className="flex flex-col gap-2">
      <div className="relative">
        <Search
          aria-hidden
          className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
        />
        <Input
          id={id}
          type="search"
          autoComplete="off"
          placeholder={t("messages.searchChannels")}
          value={text}
          onChange={(e) => setText(e.target.value)}
          className="pl-8"
        />
      </div>
      {shown.length === 0 ? (
        <p className="text-muted-foreground text-sm">{t("messages.noMatches")}</p>
      ) : (
        <ul className="flex max-h-60 flex-col overflow-y-auto rounded-md border p-1">
          {shown.map((c) => {
            const on = selected.includes(c.id);
            return (
              <li key={c.id}>
                <label className="flex items-center gap-2 rounded px-2 py-1.5 text-sm hover:bg-accent">
                  <input
                    type="checkbox"
                    className="size-4 accent-primary"
                    checked={on}
                    disabled={!on && full}
                    onChange={() =>
                      onChange(on ? selected.filter((x) => x !== c.id) : [...selected, c.id])
                    }
                  />
                  <span className="min-w-0 flex-1 truncate">#{c.name}</span>
                </label>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
