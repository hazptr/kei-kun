import { ArrowRight } from "lucide-react";
import { useEffect, useState } from "react";
import { Link } from "react-router";
import type {
  Group,
  History,
  HistoryEntry,
  SettingChange,
  SettingValue,
} from "@/api/gen/settingsapi";
import { settingsTab, useSettingsPage } from "@/app/features";
import {
  type ApplyFilters,
  badRange,
  DayFilters,
  dayChips,
  days,
  type FiltersOf,
  listFilters,
  MemberFilter,
  Notice,
  one,
  person,
  SelectFilter,
  useListFilters,
} from "@/app/filters";
import { newer } from "@/app/form-base";
import { linkClass } from "@/app/link";
import { FilterBar, ListState, When } from "@/app/list";
import { useList } from "@/app/list-data";
import { memberPath, nameOf, type People, PersonName, useListPeople } from "@/app/people";
import { useSession } from "@/app/session";
import { t } from "@/app/strings";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { fieldsOf, historyPath, modulesGroup, restorePage, viaLabel } from "./model";
import { useGroups } from "./queries";

// The audit page's Settings tab (ADR 0013 §10): every group's revisions with what each changed.

const historyFilters = listFilters(
  { group: one((v) => /^[a-z0-9-]{1,64}$/.test(v)), member: person, ...days },
  { member: "user" },
);
type Filters = FiltersOf<typeof historyFilters>;

const idOf = (e: HistoryEntry) => `${e.group} ${e.revision}`;

/** The server's order: by time, then group, then revision. */
function before(a: HistoryEntry, b: HistoryEntry): boolean {
  if (newer(a.at, b.at) || newer(b.at, a.at)) {
    return newer(a.at, b.at);
  }
  return a.group === b.group ? a.revision > b.revision : a.group > b.group;
}

const noGroups: readonly Group[] = [];

/** The tab: filters, chips and the revisions. */
export function SettingsHistory() {
  const { filters, apply, chips } = useListFilters(historyFilters);
  const { data: index, refetch } = useGroups();
  const groups = index?.groups ?? noGroups;
  const path = historyFilters.request(historyPath, filters);
  const rangeBad = badRange(filters);
  const list = useList<HistoryEntry, History>({
    key: ["settings", "history", path],
    path,
    id: idOf,
    newer: before,
    enabled: !rangeBad,
  });
  // The groups are asked for less often than the list: Restore depends on the revision in use.
  const ahead = list.items
    .filter((e) => groups.some((g) => g.name === e.group && e.revision > g.version))
    .map(idOf)
    .join();
  useEffect(() => {
    if (ahead !== "") {
      void refetch();
    }
  }, [ahead, refetch]);
  const people = useListPeople(list.pages, person.write(filters.member));
  const titleOf = (name: string) => groups.find((g) => g.name === name)?.title ?? name;
  return (
    <div className="flex flex-col gap-4">
      <FilterBar
        chips={chips({
          group: ["settings.group", titleOf],
          member: ["settings.member", (v) => nameOf(people, v)],
          ...dayChips,
        })}
        onClear={() => apply(historyFilters.none)}
        form={<FilterForm filters={filters} groups={groups} people={people} onChange={apply} />}
      />
      {rangeBad ? (
        <Notice text={t("list.badRange")} />
      ) : (
        <ListState list={list}>
          {(items) => (
            <ul className="divide-y rounded-lg border">
              {items.map((e) => (
                <Entry
                  key={idOf(e)}
                  entry={e}
                  people={people}
                  current={groups.find((g) => g.name === e.group)}
                />
              ))}
            </ul>
          )}
        </ListState>
      )}
    </div>
  );
}

interface FilterFormProps {
  readonly filters: Filters;
  readonly groups: readonly Group[];
  readonly people: People;
  readonly onChange: ApplyFilters<Filters>;
}

function FilterForm({ filters, groups, people, onChange }: FilterFormProps) {
  return (
    <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4 lg:items-start">
      <SelectFilter
        label={t("settings.group")}
        all={t("settings.allGroups")}
        options={groups.map((g) => ({ value: g.name, label: g.title }))}
        value={filters.group}
        onChange={(group) => onChange({ group })}
      />
      <MemberFilter
        label={t("settings.member")}
        value={person.write(filters.member)}
        people={people}
        max={1}
        onChange={([member = ""]) => onChange({ member })}
      />
      <DayFilters filters={filters} onChange={onChange} />
    </div>
  );
}

interface EntryProps {
  readonly entry: HistoryEntry;
  readonly people: People;
  /** The group as it is now; undefined for one the bot no longer has. */
  readonly current: Group | undefined;
}

/** A revision: its group, who saved it, from where and when, and what it changed. */
function Entry({ entry: e, people, current }: EntryProps) {
  const page = useSettingsPage();
  const restorable = useRestorable(current) && !e.unreadable;
  // No form has the modes.
  const linked = current?.name === modulesGroup ? undefined : current && fieldsOf(current);
  return (
    <li className="flex flex-col gap-3 p-4">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <span className="font-medium text-sm">{e.title}</span>
        <Badge variant="secondary">{t("settings.revision", { revision: e.revision })}</Badge>
        {e.by !== "" && <PersonName id={e.by} person={people[e.by]} to={memberPath(e.by)} />}
        <span className="text-muted-foreground text-sm">{viaLabel(e.via)}</span>
        <When at={e.at} />
        {restorable && current !== undefined && e.revision < current.version && (
          <Button asChild variant="outline" size="sm" className="ml-auto">
            <Link
              to={restorePage(page(e.group), e.revision)}
              aria-label={t("settings.restoreOf", { group: e.title, revision: e.revision })}
            >
              {t("settings.restore")}
            </Link>
          </Button>
        )}
      </div>
      {e.changes.length === 0 ? (
        <p className="text-muted-foreground text-sm">
          {t(e.unreadable ? "settings.unreadable" : "settings.noChanges")}
        </p>
      ) : (
        <dl className="flex flex-col gap-2 text-sm">
          {e.changes.map((c) => (
            <div key={c.key} className="grid gap-x-4 gap-y-0.5 sm:grid-cols-[14rem_1fr]">
              <dt className="min-w-0 break-words text-muted-foreground" title={c.key}>
                {linked?.has(c.key) === true ? (
                  <Link
                    to={page(e.group, c.key)}
                    className={cn(
                      "pointer-coarse:inline-flex pointer-coarse:min-h-11 items-center",
                      linkClass,
                      "hover:text-foreground",
                    )}
                  >
                    {c.label}
                  </Link>
                ) : (
                  c.label
                )}
              </dt>
              <dd className="m-0 min-w-0">
                <Change change={c} />
              </dd>
            </div>
          ))}
        </dl>
      )}
    </li>
  );
}

/** Whether the viewer may restore the group: they may save it, and the generated form edits all of it (the
 * modes and a feature's own tab have others). */
function useRestorable(group: Group | undefined): boolean {
  const { me } = useSession();
  const page = useSettingsPage()(group?.name ?? "");
  return (
    group !== undefined &&
    group.name !== modulesGroup &&
    (page.endsWith(`/${settingsTab}`) || page.startsWith("/m/settings/")) &&
    me.caps.includes(`settings.${group.name}`)
  );
}

/** Whether a change's text starts collapsed. */
function isLong(c: SettingChange): boolean {
  const lines = [...c.before.text, ...c.after.text].flatMap((s) => s.split("\n"));
  return lines.length > 8 || lines.join("").length > 500;
}

/** A setting's old and new value; a long one starts collapsed. */
function Change({ change: c }: { readonly change: SettingChange }) {
  const [open, setOpen] = useState(false);
  const long = isLong(c);
  return (
    <div className="flex flex-col items-start gap-1">
      <div className={cn("w-full", long && !open && "max-h-36 overflow-hidden")}>
        {c.entries ? (
          <>
            <Entries text={c.before.text} came={false} />
            <Entries text={c.after.text} came />
            {c.after.default && <DefaultMark />}
          </>
        ) : (
          <div className="flex flex-wrap items-start gap-x-2 gap-y-1">
            <del className="min-w-0 text-muted-foreground no-underline">
              <Value value={c.before} />
            </del>
            <ArrowRight aria-hidden className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
            <ins className="min-w-0 no-underline">
              <Value value={c.after} />
            </ins>
          </div>
        )}
      </div>
      {long && (
        <Button
          variant="link"
          size="xs"
          className="px-0"
          aria-expanded={open}
          onClick={() => setOpen(!open)}
        >
          {t(open ? "settings.less" : "settings.more")}
        </Button>
      )}
    </div>
  );
}

const textClass = "whitespace-pre-wrap [overflow-wrap:anywhere]";

function Value({ value }: { readonly value: SettingValue }) {
  return (
    <span className={textClass}>
      {value.text.length === 0 ? t("settings.notSet") : value.text.join("\n")}
      {value.default && (
        <>
          {" "}
          <DefaultMark />
        </>
      )}
    </span>
  );
}

function DefaultMark() {
  return <Badge variant="outline">{t("access.default")}</Badge>;
}

/** A list's entries that went, or came. */
function Entries({ text, came }: { readonly text: readonly string[]; readonly came: boolean }) {
  const Tag = came ? "ins" : "del";
  return text.map((s, i) => (
    <Tag
      // biome-ignore lint/suspicious/noArrayIndexKey: entries can repeat, and a revision's never change
      key={i}
      className={cn("flex gap-2 no-underline", !came && "text-muted-foreground")}
    >
      <span aria-hidden>{came ? "+" : "−"}</span>
      <span className={cn("min-w-0", textClass)}>{s}</span>
    </Tag>
  ));
}
