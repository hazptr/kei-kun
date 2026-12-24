import { useQuery } from "@tanstack/react-query";
import { Search, XIcon } from "lucide-react";
import { useId, useMemo, useRef, useState } from "react";
import { Navigate, useLocation, useSearchParams } from "react-router";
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
import { useApi } from "@/app/api";
import { DayInput, dayLabel, Field, FilterBar, ListState } from "@/app/list";
import { useList } from "@/app/list-data";
import { MemberPicker, type People, useNames, usePagePeople } from "@/app/people";
import { pollEvery, pollMs, slowPollMs } from "@/app/query";
import { errorText, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { Alert, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { MessageLog } from "./log";
import {
  badRange,
  channelsKey,
  channelsPath,
  filterSearch,
  type Kind,
  type MessageFilters,
  messageFilters,
  messageList,
  messagesQuery,
  type Names,
  noFilters,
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

/** The logged channels, for the channel filter and to name channels in the log. */
export function useChannels() {
  const api = useApi();
  return useQuery({
    queryKey: channelsKey,
    queryFn: ({ signal }) => api.get<Channels>(channelsPath, signal),
    refetchInterval: pollEvery(slowPollMs),
  });
}

export function MessagesPage() {
  const [params, setParams] = useSearchParams();
  const filters = messageFilters(params);
  const path = messagesQuery(filters);
  const rangeBad = badRange(filters);
  const textTooLong = textRangeTooLong(filters);
  const list = useList<MessageEntry, Messages>({
    ...messageList(path),
    enabled: !rangeBad && !textTooLong,
    // A text search reads many rows.
    every: filters.q === "" ? pollMs : slowPollMs,
  });
  const channels = useChannels();
  const pages = list.pages;
  const pagePeople = usePagePeople(pages);
  // Chips the page doesn't name are looked up once it has answered.
  const chipNames = useNames(
    filters.authors,
    pagePeople,
    rangeBad || textTooLong || pages !== undefined,
  );
  const names = useMemo((): Names => {
    const threads: Record<string, string> = {};
    for (const p of pages ?? []) {
      Object.assign(threads, p.threads);
    }
    return {
      people: { ...chipNames, ...pagePeople },
      threads,
      channels: new Map((channels.data?.channels ?? []).map((c) => [c.id, c])),
    };
  }, [chipNames, pagePeople, pages, channels.data]);
  const apply = (next: MessageFilters, replace = false) =>
    setParams(filterSearch(next), { replace });
  const search = filterSearch(filters).toString();
  const days = rangeDays(pages?.[0]?.from);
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
      name: t("list.from"),
      value: dayLabel(filters.from),
      next: { ...filters, from: "" },
    });
  }
  if (filters.to !== "") {
    chips.push({
      key: "to",
      name: t("list.to"),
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
      people={names.people}
      channels={channels.data?.channels}
      channelsError={channels.error}
    />
  );
  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-4">
      <h1 className="font-semibold text-2xl">{t("messages.title")}</h1>
      <FilterBar
        chips={chips.map((c) => ({ ...c, onRemove: () => apply(c.next) }))}
        onClear={() => apply(noFilters)}
        clearable={anyFilter}
        form={form}
        lead={
          defaultRange && (
            <span className="inline-flex h-8 items-center rounded-md border border-dashed px-2.5 text-muted-foreground text-sm">
              {days > 1 ? t("messages.lastDays", { days }) : t("messages.lastDay")}
            </span>
          )
        }
      >
        <SearchField value={filters.q} onSearch={(q) => apply({ ...filters, q })} />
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
      </FilterBar>
      {rangeBad || textTooLong ? (
        <Alert>
          <AlertTitle>
            {rangeBad ? t("list.badRange") : t("messages.textRange", { days: MaxTextRangeDays })}
          </AlertTitle>
        </Alert>
      ) : (
        <ListState list={list} lines={[CodeRangeTooLong]}>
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
  const input = useRef<HTMLInputElement>(null);
  if (value !== seen) {
    // The URL's search changed elsewhere (Clear, the back button): show it.
    setSeen(value);
    setText(value);
  }
  return (
    <search className="w-full md:w-auto md:flex-1">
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
          ref={input}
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
            aria-label={t("list.clearSearch")}
            className="absolute top-1/2 right-2 -translate-y-1/2"
            onClick={() => {
              setText("");
              // The button goes once the text is empty: focus stays in the field.
              input.current?.focus();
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
  /** Names for the author chips. */
  readonly people: People;
  readonly channels: readonly Channel[] | undefined;
  readonly channelsError: unknown;
}

/** The filter fields: each change goes to the URL at once. */
function FilterForm({ filters, onChange, people, channels, channelsError }: FilterFormProps) {
  const id = useId();
  return (
    <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
      <div className="flex min-w-0 flex-col gap-1.5">
        <span id={`${id}-author-l`} className="font-medium text-sm">
          {t("messages.author")}
        </span>
        <MemberPicker
          id={`${id}-author`}
          labelId={`${id}-author-l`}
          value={filters.authors}
          people={people}
          max={MaxFilterIDs}
          onChange={(authors) => onChange({ ...filters, authors, message: "" })}
        />
      </div>
      <Field label={t("messages.channel")} htmlFor={`${id}-channel`}>
        <ChannelPicker
          id={`${id}-channel`}
          channels={channels}
          error={channelsError}
          selected={filters.channels}
          onChange={(c) => onChange({ ...filters, channels: c, message: "" })}
        />
      </Field>
      <Field label={t("list.from")} htmlFor={`${id}-from`}>
        <DayInput
          id={`${id}-from`}
          value={filters.from}
          max={filters.to}
          onCommit={(from) => onChange({ ...filters, from }, true)}
        />
      </Field>
      <Field label={t("list.to")} htmlFor={`${id}-to`}>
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
        <p className="text-muted-foreground text-sm">{t("list.noMatches")}</p>
      ) : (
        <ul className="flex max-h-60 flex-col overflow-y-auto rounded-md border p-1">
          {shown.map((c) => {
            const on = selected.includes(c.id);
            return (
              <li key={c.id}>
                <label className="flex pointer-coarse:min-h-11 items-center gap-2 rounded px-2 py-1.5 text-sm hover:bg-accent">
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
