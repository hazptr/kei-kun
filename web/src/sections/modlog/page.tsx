import { useQuery } from "@tanstack/react-query";
import { useMemo } from "react";
import {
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
import {
  type ApplyFilters,
  badRange,
  ChannelFilter,
  DayFilters,
  dayChips,
  MemberFilter,
  Notice,
  useListFilters,
} from "@/app/filters";
import { FilterBar, ListState } from "@/app/list";
import { useList } from "@/app/list-data";
import { nameOf, type People, useListPeople } from "@/app/people";
import { pollEvery, pollMs, slowPollMs } from "@/app/query";
import { SearchBox } from "@/app/search";
import { t } from "@/app/strings";
import { channelsKind, listStatus, type PickerKind } from "@/components/picker";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { MessageLog } from "./log";
import {
  channelsKey,
  channelsPath,
  type MessageFilters,
  messageFilters,
  messageList,
  messagesQuery,
  type Names,
  rangeDays,
  textRangeTooLong,
} from "./model";

// The Messages page (ADR 0013 §6, §14): the recorded deletes and edits as a chat log, searched by
// text and filtered by author, channel, kind and dates, every filter in the URL.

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
  const { filters, apply, chips } = useListFilters(messageFilters);
  const path = messagesQuery(filters);
  const rangeBad = badRange(filters);
  const textTooLong = textRangeTooLong(filters);
  const listed = !rangeBad && !textTooLong;
  const list = useList<MessageEntry, Messages>({
    ...messageList(path),
    enabled: listed,
    // A text search reads many rows.
    every: filters.q === "" ? pollMs : slowPollMs,
  });
  const channels = useChannels();
  const pages = list.pages;
  const people = useListPeople(pages, filters.author, listed);
  const names = useMemo((): Names => {
    const threads: Record<string, string> = {};
    for (const p of pages ?? []) {
      Object.assign(threads, p.threads);
    }
    return {
      people,
      threads,
      channels: new Map((channels.data?.channels ?? []).map((c) => [c.id, c])),
    };
  }, [people, pages, channels.data]);
  const search = messageFilters.search(filters).toString();
  const days = rangeDays(pages?.[0]?.from);
  // The range a list without dates covers: the default week, or the retention when shorter.
  const defaultRange = filters.from === "" && filters.to === "" && filters.message === "";
  return (
    <div className="flex flex-col gap-4">
      <FilterBar
        chips={chips({
          author: ["messages.author", (v) => nameOf(people, v)],
          channel: ["messages.channel", (v) => `#${names.channels.get(v)?.name ?? v}`],
          ...dayChips,
          message: ["messages.message"],
        })}
        onClear={() => apply(messageFilters.none)}
        clearable={search !== ""}
        form={
          <FilterForm
            filters={filters}
            onChange={apply}
            people={people}
            channels={channelsKind(channels.data?.channels ?? [], [], listStatus(channels))}
          />
        }
        lead={
          defaultRange && (
            <span className="inline-flex h-8 items-center rounded-md border border-dashed px-2.5 text-muted-foreground text-sm">
              {days > 1 ? t("messages.lastDays", { days }) : t("messages.lastDay")}
            </span>
          )
        }
      >
        <SearchBox
          label={t("messages.search")}
          value={filters.q}
          onSearch={(q) => apply({ q })}
          onEnter
          className="sm:w-full md:w-auto md:flex-1"
        />
        <ToggleGroup
          type="single"
          variant="outline"
          spacing={0}
          aria-label={t("messages.kind")}
          value={filters.kind === "" ? "both" : filters.kind}
          onValueChange={(v) => {
            const kind = v === KindDeleted || v === KindEdited ? v : "";
            if (v !== "") {
              apply({ kind });
            }
          }}
        >
          <ToggleGroupItem value="both">{t("messages.both")}</ToggleGroupItem>
          <ToggleGroupItem value={KindDeleted}>{t("messages.deleted")}</ToggleGroupItem>
          <ToggleGroupItem value={KindEdited}>{t("messages.edited")}</ToggleGroupItem>
        </ToggleGroup>
      </FilterBar>
      {rangeBad || textTooLong ? (
        <Notice
          text={rangeBad ? t("list.badRange") : t("messages.textRange", { days: MaxTextRangeDays })}
        />
      ) : (
        <ListState list={list} lines={[CodeRangeTooLong]}>
          {(items) => <MessageLog items={items} names={names} search={search} />}
        </ListState>
      )}
    </div>
  );
}

/** The filter fields: each change goes to the URL at once. */
function FilterForm({
  filters,
  onChange,
  people,
  channels,
}: {
  readonly filters: MessageFilters;
  readonly onChange: ApplyFilters<MessageFilters>;
  /** Names for the author chips. */
  readonly people: People;
  readonly channels: PickerKind;
}) {
  return (
    <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
      <MemberFilter
        label={t("messages.author")}
        value={filters.author}
        people={people}
        max={MaxFilterIDs}
        onChange={(author) => onChange({ author, message: "" })}
      />
      <ChannelFilter
        label={t("messages.channel")}
        kind={channels}
        value={filters.channel}
        max={MaxFilterIDs}
        onChange={(channel) => onChange({ channel, message: "" })}
      />
      <DayFilters filters={filters} onChange={onChange} />
    </div>
  );
}
