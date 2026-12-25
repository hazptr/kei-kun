import { ExternalLink } from "lucide-react";
import { memo, type ReactNode, useId, useMemo, useState } from "react";
import { Link, useSearchParams } from "react-router";
import type { Detail, Entries, Feature, Row } from "@/api/gen/shadowlog";
import { useFeaturePages } from "@/app/features";
import { linkClass } from "@/app/link";
import { type Chip, DayInput, dayLabel, Field, FilterBar, ListState, When } from "@/app/list";
import { useList } from "@/app/list-data";
import { MessageText, Tag } from "@/app/message";
import { linkable } from "@/app/message-model";
import {
  MemberPicker,
  memberPath,
  nameOf,
  type People,
  PersonName,
  useNames,
  usePagePeople,
} from "@/app/people";
import type { FeatureTabProps } from "@/app/sections";
import { type MessageId, t } from "@/app/strings";
import { Alert, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { useIsMobile } from "@/hooks/use-mobile";
import { cn } from "@/lib/utils";
import {
  badRange,
  type EntryFilters,
  entryList,
  filterSearch,
  filtersOf,
  noFilters,
} from "./model";

// What features would have done while in Shadow (ADR 0031): filters in the URL, a table from md up
// and cards on phones. What members wrote is shown as text.

/** What the rows' IDs are called. */
interface Names {
  readonly people: People;
  readonly channels: Readonly<Record<string, string>>;
  readonly roles: Readonly<Record<string, string>>;
  readonly features: ReadonlyMap<string, Feature>;
}

/** The names every loaded page gives. */
function useEntryNames(pages: readonly Entries[] | undefined, people: People): Names {
  return useMemo(() => {
    const channels: Record<string, string> = {};
    const roles: Record<string, string> = {};
    const features = new Map<string, Feature>();
    for (const p of pages ?? []) {
      Object.assign(channels, p.channels);
      Object.assign(roles, p.roles);
      for (const f of p.features) {
        features.set(f.name, f);
      }
    }
    return { people, channels, roles, features };
  }, [pages, people]);
}

/** /m/shadowlog. */
export function EntriesPage() {
  return (
    <div className="mx-auto flex max-w-6xl flex-col gap-4">
      <h1 className="font-semibold text-2xl">{t("shadowlog.title")}</h1>
      <EntryList />
    </div>
  );
}

/** /m/<feature>/shadowlog: the feature's own entries. */
export function FeatureEntries({ feature }: FeatureTabProps) {
  return (
    <div className="flex flex-col gap-4">
      <EntryList of={feature.name} />
    </div>
  );
}

/** The entries the address asks for; `of` keeps them to one feature. */
function EntryList({ of }: { readonly of?: string }) {
  const [params, setParams] = useSearchParams();
  const isMobile = useIsMobile();
  const filters = useMemo(() => {
    const asked = filtersOf(params);
    return of === undefined ? asked : { ...asked, module: of };
  }, [params, of]);
  const listed = !badRange(filters);
  const list = useList<Row, Entries>({ ...entryList(filters), enabled: listed });
  const pagePeople = usePagePeople(list.pages);
  const members = filters.member === "" ? [] : [filters.member];
  const chipNames = useNames(members, pagePeople, !listed || list.pages !== undefined);
  const people = useMemo<People>(() => ({ ...chipNames, ...pagePeople }), [chipNames, pagePeople]);
  const names = useEntryNames(list.pages, people);
  const apply = (next: Partial<EntryFilters>, replace = false) =>
    setParams(filterSearch({ ...filters, ...next, ...(of !== undefined && { module: "" }) }), {
      replace,
    });

  const chips: Chip[] = [];
  const chip = (key: keyof EntryFilters, name: MessageId, value: (v: string) => string) => {
    if (filters[key] !== "") {
      chips.push({
        key,
        name: t(name),
        value: value(filters[key]),
        onRemove: () => apply({ [key]: "" }),
      });
    }
  };
  if (of === undefined) {
    chip("module", "shadowlog.feature", (v) => names.features.get(v)?.label ?? v);
  }
  chip("member", "shadowlog.member", (v) => nameOf(people, v));
  chip("from", "list.from", (v) => dayLabel(v));
  chip("to", "list.to", (v) => dayLabel(v));

  const Rows = isMobile ? EntryCards : EntryTable;
  return (
    <>
      <FilterBar
        chips={chips}
        onClear={() => apply(noFilters)}
        form={<Filters filters={filters} names={names} one={of !== undefined} onChange={apply} />}
      />
      {listed ? (
        <ListState list={list}>{(items) => <Rows items={items} names={names} />}</ListState>
      ) : (
        <Alert>
          <AlertTitle>{t("list.badRange")}</AlertTitle>
        </Alert>
      )}
    </>
  );
}

interface FiltersProps {
  readonly filters: EntryFilters;
  readonly names: Names;
  /** The page is one feature's: there is none to pick. */
  readonly one: boolean;
  /** `replace`: a date settled, replacing the history entry instead of adding one. */
  readonly onChange: (f: Partial<EntryFilters>, replace?: boolean) => void;
}

function Filters({ filters, names, one, onChange }: FiltersProps) {
  const id = useId();
  const { module } = filters;
  return (
    <div className={cn("grid grid-cols-1 gap-4", one ? "md:grid-cols-3" : "md:grid-cols-4")}>
      {!one && (
        <Field label={t("shadowlog.feature")} htmlFor={`${id}-module`}>
          <NativeSelect
            id={`${id}-module`}
            className="w-full"
            value={module}
            onChange={(e) => onChange({ module: e.target.value })}
          >
            <NativeSelectOption value="">{t("shadowlog.all")}</NativeSelectOption>
            {module !== "" && !names.features.has(module) && (
              <NativeSelectOption value={module}>{module}</NativeSelectOption>
            )}
            {[...names.features.values()].map((f) => (
              <NativeSelectOption key={f.name} value={f.name}>
                {f.label}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </Field>
      )}
      <div className="flex min-w-0 flex-col gap-1.5">
        <span id={`${id}-member-l`} className="font-medium text-sm">
          {t("shadowlog.member")}
        </span>
        <MemberPicker
          id={`${id}-member`}
          labelId={`${id}-member-l`}
          value={filters.member === "" ? [] : [filters.member]}
          people={names.people}
          max={1}
          onChange={([member = ""]) => onChange({ member })}
        />
      </div>
      <Field label={t("list.from")} htmlFor={`${id}-from`}>
        <DayInput
          id={`${id}-from`}
          value={filters.from}
          max={filters.to}
          onCommit={(from) => onChange({ from }, true)}
        />
      </Field>
      <Field label={t("list.to")} htmlFor={`${id}-to`}>
        <DayInput
          id={`${id}-to`}
          value={filters.to}
          min={filters.from}
          invalid={badRange(filters)}
          onCommit={(to) => onChange({ to }, true)}
        />
      </Field>
    </div>
  );
}

/** The feature, leading to its page for whoever has it. */
function FeatureName({ row, names }: RowProps) {
  const page = useFeaturePages().some((p) => p.feature.name === row.module);
  const f = names.features.get(row.module);
  const look = "inline-flex min-h-8 items-center font-medium text-sm";
  if (f === undefined || !page) {
    return <span className={look}>{f?.label ?? row.module}</span>;
  }
  return (
    <Link to={`/m/${f.name}`} className={cn(look, linkClass)}>
      {f.label}
    </Link>
  );
}

/** Where it would have happened: the message in Discord, or the channel. */
function Place({ row, names }: RowProps) {
  if (row.channelId === null) {
    return null;
  }
  const name = names.channels[row.channelId];
  return (
    <a
      href={row.url}
      target="_blank"
      rel="noopener noreferrer"
      className={cn(
        "inline-flex min-h-8 min-w-0 max-w-full items-center gap-1 text-muted-foreground text-xs sm:min-h-6",
        linkClass,
      )}
    >
      <span className="truncate">#{name ?? row.channelId}</span>
      <ExternalLink aria-hidden className="size-3 shrink-0" />
      <span className="sr-only">{t("link.newTab")}</span>
    </a>
  );
}

/** Whose message it was, or whom it is about, each with the level reached. */
function Members({ row, names }: RowProps) {
  const levels = row.detail.levels ?? [];
  return (
    <div className="flex min-w-0 flex-col items-start">
      {row.users.map((id, i) => (
        <span key={id} className="flex min-w-0 max-w-full items-center gap-1.5">
          <PersonName id={id} person={names.people[id]} to={memberPath(id)} />
          {levels[i] !== undefined && <Tag>{t("shadowlog.level", { level: levels[i] })}</Tag>}
        </span>
      ))}
    </div>
  );
}

/** What the member wrote. */
function Message({ row }: { readonly row: Row }) {
  const [open, setOpen] = useState(false);
  if (row.detail.deleted === true) {
    return (
      <div>
        <Tag>{t("shadowlog.deleted")}</Tag>
      </div>
    );
  }
  return <MessageText text={row.content} open={open} onOpenChange={setOpen} />;
}

/** What else applies, a word or two each. */
function tagsOf(kind: string, d: Detail): string[] {
  const out: string[] = [];
  if (d.duration !== undefined) {
    out.push(d.duration);
  }
  if (d.messages !== undefined && kind !== "delete") {
    out.push(t("shadowlog.deletes", { count: d.messages }));
  } else if (d.deletes === true) {
    out.push(t("shadowlog.delete"));
  }
  if (d.image === true) {
    out.push(t("shadowlog.image"));
  }
  if (d.private === true) {
    out.push(t("shadowlog.private"));
  }
  return out;
}

/** What the feature would have sent or done. */
function Would({ row, names }: RowProps) {
  const [open, setOpen] = useState(false);
  const d = row.detail;
  const role = (id: string) => names.roles[id] ?? id;
  return (
    <div className="flex min-w-0 flex-col items-start gap-1.5">
      <div className="flex max-w-full flex-wrap items-center gap-1.5">
        <Badge variant="outline">{row.label}</Badge>
        {d.name !== undefined && (
          <span className="wrap-anywhere font-medium text-sm">{d.name}</span>
        )}
        {tagsOf(row.kind, d).map((s) => (
          <Tag key={s}>{s}</Tag>
        ))}
      </div>
      {d.text !== undefined && (
        <div className="w-full min-w-0 border-l-2 pl-3">
          <MessageText text={d.text} open={open} onOpenChange={setOpen} />
        </div>
      )}
      {d.links !== undefined && (
        <Inline>
          {d.links.map((l) => (
            <li key={l.text} className="wrap-anywhere">
              {linkable(l.url) ? (
                <a href={l.url} target="_blank" rel="noopener noreferrer" className={linkClass}>
                  {l.text} <span className="sr-only">{t("link.newTab")}</span>
                </a>
              ) : (
                l.text
              )}
            </li>
          ))}
        </Inline>
      )}
      {(d.add !== undefined || d.remove !== undefined) && (
        <Inline>
          {d.add?.map((id) => (
            <li key={`add-${id}`}>{t("shadowlog.add", { role: role(id) })}</li>
          ))}
          {d.remove?.map((id) => (
            <li key={`remove-${id}`} className="text-muted-foreground">
              {t("shadowlog.remove", { role: role(id) })}
            </li>
          ))}
        </Inline>
      )}
    </div>
  );
}

function Inline({ children }: { readonly children: ReactNode }) {
  return <ul className="flex min-w-0 flex-wrap gap-x-3 gap-y-1 text-sm">{children}</ul>;
}

interface RowsProps {
  readonly items: readonly Row[];
  readonly names: Names;
}

interface RowProps {
  readonly row: Row;
  readonly names: Names;
}

const TableRow = memo(function TableRow({ row, names }: RowProps) {
  return (
    <tr className="border-b align-top last:border-b-0">
      <td className="px-4 py-2">
        <When at={row.at} />
      </td>
      <td className="px-4 py-2">
        <div className="flex min-w-0 flex-col items-start">
          <FeatureName row={row} names={names} />
          <Place row={row} names={names} />
        </div>
      </td>
      <td className="px-4 py-2">
        <Members row={row} names={names} />
      </td>
      <td className="px-4 py-3">
        <Message row={row} />
      </td>
      <td className="px-4 py-3">
        <Would row={row} names={names} />
      </td>
    </tr>
  );
});

function EntryTable({ items, names }: RowsProps) {
  return (
    <div className="overflow-x-auto rounded-lg border">
      <table className="w-full table-fixed text-sm">
        <colgroup>
          <col className="w-36" />
          <col className="w-44" />
          <col className="w-44" />
          <col />
          <col />
        </colgroup>
        <thead className="border-b text-left text-muted-foreground">
          <tr>
            <th className="px-4 py-3 font-medium">{t("shadowlog.when")}</th>
            <th className="px-4 py-3 font-medium">{t("shadowlog.feature")}</th>
            <th className="px-4 py-3 font-medium">{t("shadowlog.member")}</th>
            <th className="px-4 py-3 font-medium">{t("shadowlog.message")}</th>
            <th className="px-4 py-3 font-medium">{t("shadowlog.would")}</th>
          </tr>
        </thead>
        <tbody>
          {items.map((r) => (
            <TableRow key={r.id} row={r} names={names} />
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** An entry on a phone. */
const EntryCard = memo(function EntryCard({ row, names }: RowProps) {
  return (
    <li className="flex min-w-0 flex-col gap-2 px-4 py-3">
      <div className="flex min-w-0 items-center gap-3">
        <FeatureName row={row} names={names} />
        <Place row={row} names={names} />
        <span className="ml-auto shrink-0">
          <When at={row.at} />
        </span>
      </div>
      {row.users.length > 0 && <Members row={row} names={names} />}
      <Message row={row} />
      <Would row={row} names={names} />
    </li>
  );
});

function EntryCards({ items, names }: RowsProps) {
  return (
    <ul className="divide-y rounded-lg border">
      {items.map((r) => (
        <EntryCard key={r.id} row={r} names={names} />
      ))}
    </ul>
  );
}
