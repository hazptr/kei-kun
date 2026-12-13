import { Search, XIcon } from "lucide-react";
import { type FormEvent, memo, type ReactNode, useId, useMemo, useRef, useState } from "react";
import { Link, useSearchParams } from "react-router";
import { type CaseRow, type Cases, CodeQueryShort, MaxFilterIDs } from "@/api/gen/mod";
import type { Person } from "@/api/gen/people";
import {
  type Chip,
  DayInput,
  dayLabel,
  Field,
  FilterBar,
  ListState,
  useList,
  When,
} from "@/app/list";
import {
  MemberPicker,
  nameOf,
  type People,
  PersonName,
  useNames,
  usePeopleCache,
} from "@/app/people";
import { relativeTime, t } from "@/app/strings";
import { Alert, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { useIsMobile } from "@/hooks/use-mobile";
import { cn } from "@/lib/utils";
import {
  actionLabels,
  badRange,
  type CaseFilters,
  caseFilters,
  casesQuery,
  filterSearch,
  labelOf,
  maxQuery,
  noFilters,
  shortQuery,
  sourceLabels,
} from "./model";

// The Moderation section's case list (ADR 0013 §5, §14): search, filters in the URL, cards on
// phones and a table from md up, Load more.

/** What a case link carries, so the case page's back link returns to the filtered list. */
export interface CaseLinkState {
  readonly from: string;
}

/** /m/mod/cases: the search, the filters and their chips, and the cases. */
export function CasesPage() {
  const [params, setParams] = useSearchParams();
  const filters = useMemo(() => caseFilters(params), [params]);
  const isMobile = useIsMobile();
  const path = casesQuery(filters);
  const rangeBad = badRange(filters);
  const short = shortQuery(filters);
  const listed = !rangeBad && !short;
  const query = useList<CaseRow, Cases>(["mod", "cases", path], path, listed, false);
  const pages = query.data?.pages;
  // The first page naming a person wins, so Load more keeps the rows' Person objects.
  const pagePeople = useMemo<People>(() => {
    const out: Record<string, Person> = {};
    for (const p of pages ?? []) {
      for (const [id, person] of Object.entries(p.people)) {
        out[id] ??= person;
      }
    }
    return out;
  }, [pages]);
  usePeopleCache(pagePeople);
  // Chips the page doesn't name are looked up once it has answered.
  const names = useNames(
    [...filters.members, ...filters.moderators],
    pagePeople,
    !listed || query.isSuccess,
  );
  const people = useMemo<People>(() => ({ ...names, ...pagePeople }), [names, pagePeople]);
  const apply = (next: CaseFilters, replace = false) => setParams(filterSearch(next), { replace });
  const search = `?${filterSearch(filters).toString()}`;

  const chips: Chip[] = [];
  const setChips = (
    key: "members" | "moderators" | "actions" | "sources",
    name: string,
    label: (v: string) => string,
  ) => {
    for (const v of filters[key]) {
      chips.push({
        key: `${key}-${v}`,
        name,
        value: label(v),
        onRemove: () => apply({ ...filters, [key]: filters[key].filter((x) => x !== v) }),
      });
    }
  };
  setChips("members", t("mod.member"), (v) => nameOf(people, v));
  setChips("moderators", t("mod.moderator"), (v) => nameOf(people, v));
  setChips("actions", t("mod.action"), (v) => labelOf(actionLabels, v));
  setChips("sources", t("mod.source"), (v) => labelOf(sourceLabels, v));
  if (filters.active) {
    chips.push({
      key: "active",
      name: t("mod.action.timeout"),
      value: t("mod.active"),
      onRemove: () => apply({ ...filters, active: false }),
    });
  }
  for (const key of ["from", "to"] as const) {
    if (filters[key] !== "") {
      chips.push({
        key,
        name: t(key === "from" ? "list.from" : "list.to"),
        value: dayLabel(filters[key]),
        onRemove: () => apply({ ...filters, [key]: "" }),
      });
    }
  }

  let body: ReactNode;
  if (rangeBad) {
    body = <Notice text={t("list.badRange")} />;
  } else if (short) {
    body = <Notice text={t("mod.queryShort")} />;
  } else {
    body = (
      <ListState
        query={query}
        lines={[CodeQueryShort]}
        lineText={{ [CodeQueryShort]: t("mod.queryShort") }}
      >
        {(items) =>
          isMobile ? (
            <CaseCards items={items} people={people} filters={filters} search={search} />
          ) : (
            <CaseTable items={items} people={people} filters={filters} search={search} />
          )
        }
      </ListState>
    );
  }

  return (
    <div className="mx-auto flex max-w-6xl flex-col gap-6">
      <h1 className="font-semibold text-2xl">{t("mod.cases")}</h1>
      <div className="flex flex-col gap-4">
        <FilterBar
          chips={chips}
          onClear={() => apply({ ...noFilters, q: filters.q })}
          form={<FilterForm filters={filters} people={people} onChange={apply} />}
        >
          <SearchBox value={filters.q} onSearch={(q) => apply({ ...filters, q })} />
        </FilterBar>
        {body}
      </div>
    </div>
  );
}

function Notice({ text }: { readonly text: string }) {
  return (
    <Alert>
      <AlertTitle>{text}</AlertTitle>
    </Alert>
  );
}

/** The reason search: sent on Enter, cleared by its button. */
function SearchBox({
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
    // The URL changed elsewhere (back, a link): show it.
    setSeen(value);
    setText(value);
  }
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const q = text.trim();
    if (q !== value) {
      onSearch(q);
    }
  };
  return (
    <search className="relative w-full sm:w-72">
      <form onSubmit={submit}>
        <Search
          aria-hidden
          className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
        />
        <Input
          ref={input}
          type="search"
          aria-label={t("mod.search")}
          placeholder={t("mod.search")}
          autoComplete="off"
          maxLength={maxQuery}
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
            className="absolute top-1/2 right-1 size-8 -translate-y-1/2 sm:right-1.5 sm:size-6"
            onClick={() => {
              setText("");
              // The button goes once the text is empty: focus stays in the field.
              input.current?.focus();
              if (value !== "") {
                onSearch("");
              }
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
  readonly filters: CaseFilters;
  readonly people: People;
  /** `replace`: a date settled, replacing the history entry instead of adding one. */
  readonly onChange: (f: CaseFilters, replace?: boolean) => void;
}

/** The filter fields: each change goes to the URL at once. */
function FilterForm({ filters, people, onChange }: FilterFormProps) {
  const id = useId();
  return (
    <div className="grid grid-cols-1 gap-4 md:grid-cols-2 lg:grid-cols-4">
      <div className="flex flex-col gap-1.5 md:col-span-2">
        <span id={`${id}-member-l`} className="font-medium text-sm">
          {t("mod.member")}
        </span>
        <MemberPicker
          id={`${id}-member`}
          labelId={`${id}-member-l`}
          value={filters.members}
          people={people}
          max={MaxFilterIDs}
          onChange={(members) => onChange({ ...filters, members })}
        />
      </div>
      <div className="flex flex-col gap-1.5 md:col-span-2">
        <span id={`${id}-mod-l`} className="font-medium text-sm">
          {t("mod.moderator")}
        </span>
        <MemberPicker
          id={`${id}-mod`}
          labelId={`${id}-mod-l`}
          value={filters.moderators}
          people={people}
          max={MaxFilterIDs}
          onChange={(moderators) => onChange({ ...filters, moderators })}
        />
      </div>
      <div className="flex flex-col gap-1.5 md:col-span-2 lg:col-span-4">
        <span id={`${id}-action-l`} className="font-medium text-sm">
          {t("mod.action")}
        </span>
        <ToggleGroup
          type="multiple"
          variant="outline"
          size="sm"
          aria-labelledby={`${id}-action-l`}
          value={[...filters.actions]}
          onValueChange={(actions) => onChange({ ...filters, actions })}
          className="flex-wrap justify-start"
        >
          {Object.keys(actionLabels).map((a) => (
            <ToggleGroupItem key={a} value={a}>
              {labelOf(actionLabels, a)}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      </div>
      <div className="flex flex-col gap-1.5 md:col-span-2">
        <span id={`${id}-source-l`} className="font-medium text-sm">
          {t("mod.source")}
        </span>
        <ToggleGroup
          type="multiple"
          variant="outline"
          size="sm"
          aria-labelledby={`${id}-source-l`}
          value={[...filters.sources]}
          onValueChange={(sources) => onChange({ ...filters, sources })}
          className="flex-wrap justify-start"
        >
          {Object.keys(sourceLabels).map((s) => (
            <ToggleGroupItem key={s} value={s}>
              {labelOf(sourceLabels, s)}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      </div>
      <div className="flex items-end gap-3 pb-1.5 md:col-span-2">
        <Switch
          id={`${id}-active`}
          checked={filters.active}
          onCheckedChange={(active) => onChange({ ...filters, active })}
        />
        <label htmlFor={`${id}-active`} className="font-medium text-sm">
          {t("mod.active")}
        </label>
      </div>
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

interface RowsProps {
  readonly items: CaseRow[];
  readonly people: People;
  /** The list's filters, which the name links narrow. */
  readonly filters: CaseFilters;
  /** The list's search (its filters), carried to the case page. */
  readonly search: string;
}

/** The case number, linking to the case; `card` stretches the link over its card. */
function CaseLink({
  n,
  search,
  card,
}: {
  readonly n: number;
  readonly search: string;
  readonly card?: boolean;
}) {
  const state: CaseLinkState = { from: search };
  return (
    <Link
      to={`/m/mod/cases/${n}`}
      state={state}
      aria-label={t("mod.case", { number: n })}
      className={cn(
        "inline-flex min-h-8 items-center font-medium font-mono text-sm tabular-nums underline decoration-muted-foreground/50 underline-offset-4 hover:decoration-foreground",
        card === true && "after:absolute after:inset-0",
      )}
    >
      {t("mod.number", { number: n })}
    </Link>
  );
}

/** The action's label. */
export function ActionBadge({ action }: { readonly action: string }) {
  return (
    <Badge variant={action === "ban" || action === "tempban" ? "destructive" : "secondary"}>
      {labelOf(actionLabels, action)}
    </Badge>
  );
}

/** When an expiring case ends: "Ends in 3 days", or "Expired". */
function Expiry({ at }: { readonly at: string | null }) {
  if (at === null) {
    return null;
  }
  const ended = Date.parse(at) <= Date.now();
  return (
    <span className="whitespace-nowrap text-muted-foreground text-xs">
      {ended ? t("mod.expired") : t("mod.endsAt", { when: relativeTime(at, Date.now()) })}
    </span>
  );
}

/** A person in a row: a link filtering the list (`filters`) by them as member or moderator. */
function RowPerson({
  id,
  person,
  filters,
  as,
}: {
  readonly id: string;
  readonly person: Person | undefined;
  readonly filters: CaseFilters;
  readonly as: "members" | "moderators";
}) {
  const to = `?${filterSearch({ ...filters, [as]: [id] }).toString()}`;
  const name = person === undefined || person.name === "" ? id : person.name;
  return (
    <PersonName
      id={id}
      person={person}
      to={to}
      linkLabel={t(as === "members" ? "mod.filterMember" : "mod.filterModerator", { name })}
    />
  );
}

function Reason({ text, className }: { readonly text: string; readonly className?: string }) {
  return text === "" ? (
    <span className="text-muted-foreground">{t("mod.noReason")}</span>
  ) : (
    <span className={className}>{text}</span>
  );
}

interface RowProps {
  readonly c: CaseRow;
  readonly target: Person | undefined;
  readonly moderator: Person | undefined;
  readonly filters: CaseFilters;
  readonly search: string;
}

const TableRow = memo(function TableRow({ c, target, moderator, filters, search }: RowProps) {
  return (
    <tr className="border-b align-top last:border-b-0">
      <td className="px-4 py-2">
        <CaseLink n={c.number} search={search} />
      </td>
      <td className="px-4 py-3">
        <div className="flex flex-col items-start gap-1">
          <ActionBadge action={c.action} />
          <Expiry at={c.expiresAt} />
        </div>
      </td>
      <td className="px-4 py-2">
        <RowPerson id={c.targetId} person={target} filters={filters} as="members" />
      </td>
      <td className="px-4 py-2">
        <RowPerson id={c.moderatorId} person={moderator} filters={filters} as="moderators" />
      </td>
      <td className="px-4 py-3">
        <Reason text={c.reason} className="line-clamp-2 break-words" />
      </td>
      <td className="px-4 py-2">
        <When at={c.createdAt} />
      </td>
    </tr>
  );
});

function CaseTable({ items, people, filters, search }: RowsProps) {
  return (
    <div className="overflow-x-auto rounded-lg border">
      <table className="w-full table-fixed text-sm">
        <colgroup>
          <col className="w-20" />
          <col className="w-32" />
          <col className="w-48" />
          <col className="w-44" />
          <col />
          <col className="w-32" />
        </colgroup>
        <thead className="border-b text-left text-muted-foreground">
          <tr>
            <th className="px-4 py-3 font-medium">{t("mod.caseHeader")}</th>
            <th className="px-4 py-3 font-medium">{t("mod.action")}</th>
            <th className="px-4 py-3 font-medium">{t("mod.member")}</th>
            <th className="px-4 py-3 font-medium">{t("mod.moderator")}</th>
            <th className="px-4 py-3 font-medium">{t("mod.reason")}</th>
            <th className="px-4 py-3 font-medium">{t("mod.when")}</th>
          </tr>
        </thead>
        <tbody>
          {items.map((c) => (
            <TableRow
              key={c.number}
              c={c}
              target={people[c.targetId]}
              moderator={people[c.moderatorId]}
              filters={filters}
              search={search}
            />
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** A case on a phone: the whole card opens it; the member and the time keep their own taps. */
const CaseCard = memo(function CaseCard({ c, target, filters, search }: RowProps) {
  return (
    <li className="relative flex flex-col gap-1 px-4 py-3 hover:bg-muted/40">
      <div className="flex items-center gap-2">
        <CaseLink n={c.number} search={search} card />
        <ActionBadge action={c.action} />
        <span className="min-w-0 flex-1">
          <RowPerson id={c.targetId} person={target} filters={filters} as="members" />
        </span>
        <When at={c.createdAt} />
      </div>
      <div className="flex min-w-0 items-baseline gap-2 text-sm">
        <Reason text={c.reason} className="min-w-0 flex-1 truncate" />
        <Expiry at={c.expiresAt} />
      </div>
    </li>
  );
});

function CaseCards({ items, people, filters, search }: RowsProps) {
  return (
    <ul className="divide-y rounded-lg border">
      {items.map((c) => (
        <CaseCard
          key={c.number}
          c={c}
          target={people[c.targetId]}
          moderator={people[c.moderatorId]}
          filters={filters}
          search={search}
        />
      ))}
    </ul>
  );
}
