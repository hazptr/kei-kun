import { memo, type ReactNode, useId } from "react";
import { Link } from "react-router";
import { type CaseRow, type Cases, CodeQueryShort, MaxFilterIDs } from "@/api/gen/mod";
import type { Person } from "@/api/gen/people";
import { useNow } from "@/app/clock";
import {
  type ApplyFilters,
  badRange,
  DayFilters,
  dayChips,
  MemberFilter,
  Notice,
  ToggleFilter,
  useListFilters,
} from "@/app/filters";
import { linkClass } from "@/app/link";
import { FilterBar, ListState, When } from "@/app/list";
import { useList } from "@/app/list-data";
import { memberPath, nameOf, type People, PersonName, useListPeople } from "@/app/people";
import { SearchBox } from "@/app/search";
import { relativeTime, t } from "@/app/strings";
import { Badge } from "@/components/ui/badge";
import { Switch } from "@/components/ui/switch";
import { useIsMobile } from "@/hooks/use-mobile";
import { cn } from "@/lib/utils";
import {
  actionLabels,
  type CaseFilters,
  caseFilters,
  caseList,
  casesQuery,
  endLabels,
  labelOf,
  shortQuery,
  sourceLabels,
} from "./model";
import { ReasonText } from "./reason";

// The Moderation section's case list (ADR 0013 §5, §14): search, filters in the URL, cards on
// phones and a table from md up, Load more. Names open the member page.

/** What a case link carries, so the case page's back link returns to the filtered list. */
export interface CaseLinkState {
  readonly from: string;
}

/** /m/mod/cases: the search, the filters and their chips, and the cases. */
export function CasesPage() {
  const { filters, apply, chips } = useListFilters(caseFilters);
  const isMobile = useIsMobile();
  const rangeBad = badRange(filters);
  const short = shortQuery(filters);
  const listed = !rangeBad && !short;
  const list = useList<CaseRow, Cases>({ ...caseList(casesQuery(filters)), enabled: listed });
  const people = useListPeople(list.pages, [...filters.member, ...filters.moderator], listed);
  const search = `?${caseFilters.search(filters).toString()}`;

  let body: ReactNode;
  if (rangeBad) {
    body = <Notice text={t("list.badRange")} />;
  } else if (short) {
    body = <Notice text={t("mod.queryShort")} />;
  } else {
    body = (
      <ListState
        list={list}
        lines={[CodeQueryShort]}
        lineText={{ [CodeQueryShort]: t("mod.queryShort") }}
      >
        {(items) =>
          isMobile ? (
            <CaseCards items={items} people={people} search={search} />
          ) : (
            <CaseTable items={items} people={people} search={search} />
          )
        }
      </ListState>
    );
  }

  return (
    <div className="flex flex-col gap-6">
      <div className="flex flex-col gap-4">
        <FilterBar
          chips={chips({
            member: ["mod.member", (v) => nameOf(people, v)],
            moderator: ["mod.moderator", (v) => nameOf(people, v)],
            action: ["mod.action", (v) => labelOf(actionLabels, v)],
            source: ["mod.source", (v) => labelOf(sourceLabels, v)],
            active: ["mod.action.timeout", () => t("mod.active")],
            ...dayChips,
          })}
          onClear={() => apply({ ...caseFilters.none, q: filters.q })}
          form={<FilterForm filters={filters} people={people} onChange={apply} />}
        >
          <SearchBox
            label={t("mod.search")}
            value={filters.q}
            onSearch={(q) => apply({ q })}
            onEnter
          />
        </FilterBar>
        {body}
      </div>
    </div>
  );
}

interface FilterFormProps {
  readonly filters: CaseFilters;
  readonly people: People;
  readonly onChange: ApplyFilters<CaseFilters>;
}

/** The filter fields: each change goes to the URL at once. */
function FilterForm({ filters, people, onChange }: FilterFormProps) {
  const id = useId();
  return (
    <div className="grid grid-cols-1 gap-4 md:grid-cols-2 lg:grid-cols-4">
      <MemberFilter
        label={t("mod.member")}
        value={filters.member}
        people={people}
        max={MaxFilterIDs}
        onChange={(member) => onChange({ member })}
        className="md:col-span-2"
      />
      <MemberFilter
        label={t("mod.moderator")}
        value={filters.moderator}
        people={people}
        max={MaxFilterIDs}
        onChange={(moderator) => onChange({ moderator })}
        className="md:col-span-2"
      />
      <ToggleFilter
        label={t("mod.action")}
        labels={actionLabels}
        value={filters.action}
        onChange={(action) => onChange({ action })}
        className="md:col-span-2 lg:col-span-4"
      />
      <ToggleFilter
        label={t("mod.source")}
        labels={sourceLabels}
        value={filters.source}
        onChange={(source) => onChange({ source })}
        className="md:col-span-2"
      />
      <div className="flex items-end gap-3 pb-1.5 md:col-span-2">
        <Switch
          id={`${id}-active`}
          checked={filters.active}
          onCheckedChange={(active) => onChange({ active })}
        />
        <label htmlFor={`${id}-active`} className="font-medium text-sm">
          {t("mod.active")}
        </label>
      </div>
      <DayFilters filters={filters} onChange={onChange} />
    </div>
  );
}

interface RowsProps {
  readonly items: readonly CaseRow[];
  readonly people: People;
  /** The list's search (its filters), carried to the case page. */
  readonly search: string;
}

/** The case number, linking to the case; `card` stretches the link over its card. */
export function CaseLink({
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
        "inline-flex min-h-8 items-center font-medium font-mono text-sm tabular-nums",
        linkClass,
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

/** When an expiring case ends: "Ends in 3 days", or "Expired"; how a temporary ban ended, or that
 * the bot is still to lift it. */
function Expiry({ c }: { readonly c: CaseRow }) {
  const now = useNow();
  if (c.expiresAt === null) {
    return null;
  }
  const over = c.action === "tempban" ? t("mod.ending") : t("mod.expired");
  const text =
    Date.parse(c.expiresAt) <= now
      ? over
      : t("mod.endsAt", { when: relativeTime(c.expiresAt, now) });
  return (
    <span className="whitespace-nowrap text-muted-foreground text-xs">
      {c.ended === null ? text : labelOf(endLabels, c.ended.how)}
    </span>
  );
}

/** A person in a row: a link to their member page. */
function RowPerson({ id, person }: { readonly id: string; readonly person: Person | undefined }) {
  return <PersonName id={id} person={person} to={memberPath(id)} />;
}

/** The moderator of a case; an audit log entry may name nobody. */
export function Moderator({
  id,
  person,
}: {
  readonly id: string | null;
  readonly person: Person | undefined;
}) {
  return id === null ? (
    <span className="inline-flex min-h-8 items-center text-muted-foreground">
      {t("mod.unknown")}
    </span>
  ) : (
    <RowPerson id={id} person={person} />
  );
}

function Reason({ text, className }: { readonly text: string; readonly className?: string }) {
  return text === "" ? (
    <span className="text-muted-foreground">{t("mod.noReason")}</span>
  ) : (
    <span className={className}>
      <ReasonText text={text} />
    </span>
  );
}

interface RowProps {
  readonly c: CaseRow;
  readonly target: Person | undefined;
  readonly moderator: Person | undefined;
  readonly search: string;
}

const TableRow = memo(function TableRow({ c, target, moderator, search }: RowProps) {
  return (
    <tr className="border-b align-top last:border-b-0">
      <td className="px-4 py-2">
        <CaseLink n={c.number} search={search} />
      </td>
      <td className="px-4 py-3">
        <div className="flex flex-col items-start gap-1">
          <ActionBadge action={c.action} />
          <Expiry c={c} />
        </div>
      </td>
      <td className="px-4 py-2">
        <RowPerson id={c.targetId} person={target} />
      </td>
      <td className="px-4 py-2">
        <Moderator id={c.moderatorId} person={moderator} />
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

function CaseTable({ items, people, search }: RowsProps) {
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
              moderator={people[c.moderatorId ?? ""]}
              search={search}
            />
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** A case on a phone: the whole card opens it; the member and the time keep their own taps. */
const CaseCard = memo(function CaseCard({ c, target, search }: RowProps) {
  return (
    <li className="relative flex flex-col gap-1 px-4 py-3 hover:bg-muted/40">
      <div className="flex items-center gap-2">
        <CaseLink n={c.number} search={search} card />
        <ActionBadge action={c.action} />
        <span className="min-w-0 flex-1">
          <RowPerson id={c.targetId} person={target} />
        </span>
        <When at={c.createdAt} />
      </div>
      <div className="flex min-w-0 items-baseline gap-2 text-sm">
        <Reason text={c.reason} className="min-w-0 flex-1 truncate" />
        <Expiry c={c} />
      </div>
    </li>
  );
});

function CaseCards({ items, people, search }: RowsProps) {
  return (
    <ul className="divide-y rounded-lg border">
      {items.map((c) => (
        <CaseCard
          key={c.number}
          c={c}
          target={people[c.targetId]}
          moderator={people[c.moderatorId ?? ""]}
          search={search}
        />
      ))}
    </ul>
  );
}
