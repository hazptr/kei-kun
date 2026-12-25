import { memo } from "react";
import { Link } from "react-router";
import type { Entry, Filings } from "@/api/gen/filing";
import type { Person } from "@/api/gen/people";
import {
  type ApplyFilters,
  MemberFilter,
  person,
  SelectFilter,
  useListFilters,
} from "@/app/filters";
import { linkClass } from "@/app/link";
import { FilterBar, ListState, When } from "@/app/list";
import { useList } from "@/app/list-data";
import { memberPath, nameOf, type People, PersonName, useListPeople } from "@/app/people";
import { t } from "@/app/strings";
import { Badge } from "@/components/ui/badge";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { useIsMobile } from "@/hooks/use-mobile";
import { cn } from "@/lib/utils";
import {
  type FilingFilters,
  filingFilters,
  filingList,
  issuesPath,
  stateLabels,
  states,
} from "./filings-model";
import { GitHubLink } from "./parts";

// What members filed (ADR 0026 §13): filters in the URL, a table from md up and cards on phones.

/** What a filing's link carries, so its page's back link returns to the filtered list. */
export interface FilingLinkState {
  readonly from: string;
}

/** /m/github/issues. */
export function IssuesPage() {
  const { filters, apply, chips } = useListFilters(filingFilters);
  const isMobile = useIsMobile();
  const list = useList<Entry, Filings>(filingList(filters));
  const people = useListPeople(list.pages, person.write(filters.member));
  const forms = list.pages?.[0]?.forms ?? [];
  const Rows = isMobile ? FilingCards : FilingTable;
  return (
    <div className="flex flex-col gap-4">
      <FilterBar
        chips={chips({
          member: ["github.member", (v) => nameOf(people, v)],
          form: ["github.form"],
        })}
        onClear={() => apply({ ...filingFilters.none, state: filters.state })}
        form={<Filters filters={filters} forms={forms} people={people} onChange={apply} />}
      >
        <ToggleGroup
          type="single"
          variant="outline"
          aria-label={t("github.fixState")}
          value={filters.state}
          onValueChange={(v) => apply({ state: states.find((s) => s === v) ?? "" })}
        >
          {states.map((s) => (
            <ToggleGroupItem key={s} value={s}>
              {t(stateLabels[s])}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      </FilterBar>
      <ListState list={list}>
        {(items) => (
          <Rows items={items} people={people} search={filingFilters.search(filters).toString()} />
        )}
      </ListState>
    </div>
  );
}

function Filters({
  filters,
  forms,
  people,
  onChange,
}: {
  readonly filters: FilingFilters;
  readonly forms: readonly string[];
  readonly people: People;
  readonly onChange: ApplyFilters<FilingFilters>;
}) {
  return (
    <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
      <MemberFilter
        label={t("github.member")}
        value={person.write(filters.member)}
        people={people}
        max={1}
        onChange={([member = ""]) => onChange({ member })}
      />
      <SelectFilter
        label={t("github.form")}
        all={t("github.allForms")}
        options={forms.map((f) => ({ value: f, label: f }))}
        value={filters.form}
        onChange={(form) => onChange({ form })}
      />
    </div>
  );
}

/** A filing's number, a link to its page; `card` stretches it over its card. */
export function FilingLink({
  n,
  search = "",
  card = false,
}: {
  readonly n: number;
  readonly search?: string;
  readonly card?: boolean;
}) {
  const state: FilingLinkState = { from: search };
  return (
    <Link
      to={`${issuesPath()}/${n}`}
      state={state}
      className={cn(
        "inline-flex min-h-8 items-center whitespace-nowrap font-medium font-mono text-sm tabular-nums",
        linkClass,
        card && "after:absolute after:inset-0",
      )}
    >
      {t("github.filingNumber", { number: String(n) })}
    </Link>
  );
}

/** Where a filing is, and what staff did to its issue. */
export function FilingBadges({ filing: f }: { readonly filing: Entry }) {
  return (
    <span className="inline-flex flex-wrap items-center gap-1">
      <Badge
        variant={
          f.state === "failed" ? "destructive" : f.state === "filed" ? "secondary" : "outline"
        }
      >
        {t(stateLabels[f.state])}
      </Badge>
      {f.removed ? (
        <Badge variant="outline">{t("github.textRemoved")}</Badge>
      ) : (
        f.closed && <Badge variant="outline">{t("github.closed")}</Badge>
      )}
    </span>
  );
}

/** A filing's issue on GitHub; its repository alone without one. */
export function IssueLink({ filing: f }: { readonly filing: Entry }) {
  return f.issue === null ? (
    <span className="break-all">{f.repo}</span>
  ) : (
    // Above the card's stretched link.
    <span className="relative">
      <GitHubLink href={f.url}>{`${f.repo}#${f.issue}`}</GitHubLink>
    </span>
  );
}

/** Whether the filing's member had their data deleted: the row is only the issue's by then. */
export function isDeleted(f: Pick<Entry, "userId">): boolean {
  return f.userId === "0";
}

/** The member who submitted a filing. */
export function Filer({
  filing: f,
  member,
  className = "",
}: {
  readonly filing: Pick<Entry, "userId">;
  readonly member: Person | undefined;
  readonly className?: string;
}) {
  return isDeleted(f) ? (
    <span className="inline-flex min-h-8 items-center text-muted-foreground">
      {t("github.deletedMember")}
    </span>
  ) : (
    <PersonName id={f.userId} person={member} to={memberPath(f.userId)} className={className} />
  );
}

interface RowsProps {
  readonly items: readonly Entry[];
  readonly people: People;
  /** The list's filters, carried to the filing's page. */
  readonly search: string;
}

interface RowProps {
  readonly filing: Entry;
  readonly member: Person | undefined;
  readonly search: string;
}

const TableRow = memo(function TableRow({ filing: f, member, search }: RowProps) {
  return (
    <tr className="border-b align-top last:border-b-0">
      <td className="px-4 py-2">
        <FilingLink n={f.number} search={search} />
      </td>
      <td className="px-4 py-3">
        <FilingBadges filing={f} />
      </td>
      <td className="px-4 py-2">
        <div className="flex min-w-0 flex-col">
          {f.title !== "" && (
            <span className="flex min-h-8 items-center break-words">{f.title}</span>
          )}
          <span className="text-muted-foreground text-xs">
            <IssueLink filing={f} />
          </span>
          {f.problem !== "" && <span className="break-words text-xs">{f.problem}</span>}
        </div>
      </td>
      <td className="px-4 py-3">
        <span className="break-words">{f.form}</span>
      </td>
      <td className="px-4 py-2">
        <Filer filing={f} member={member} />
      </td>
      <td className="px-4 py-2">
        <When at={f.submittedAt} />
      </td>
    </tr>
  );
});

function FilingTable({ items, people, search }: RowsProps) {
  return (
    <div className="overflow-x-auto rounded-lg border">
      <table className="w-full table-fixed text-sm">
        <colgroup>
          <col className="w-24" />
          <col className="w-32" />
          <col />
          <col className="w-36" />
          <col className="w-44" />
          <col className="w-32" />
        </colgroup>
        <thead className="border-b text-left text-muted-foreground">
          <tr>
            <th className="px-4 py-3 font-medium">{t("github.number")}</th>
            <th className="px-4 py-3 font-medium">{t("github.fixState")}</th>
            <th className="px-4 py-3 font-medium">{t("github.issue")}</th>
            <th className="px-4 py-3 font-medium">{t("github.form")}</th>
            <th className="px-4 py-3 font-medium">{t("github.member")}</th>
            <th className="px-4 py-3 font-medium">{t("github.submitted")}</th>
          </tr>
        </thead>
        <tbody>
          {items.map((f) => (
            <TableRow key={f.number} filing={f} member={people[f.userId]} search={search} />
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** A filing on a phone: the whole card opens it; the member, the issue and the time keep their own
 * taps. */
const FilingCard = memo(function FilingCard({ filing: f, member, search }: RowProps) {
  return (
    <li className="relative flex min-w-0 flex-col gap-1 px-4 py-3 text-sm hover:bg-muted/40">
      <div className="flex items-center gap-2">
        <FilingLink n={f.number} search={search} card />
        <FilingBadges filing={f} />
        <span className="ml-auto">
          <When at={f.submittedAt} />
        </span>
      </div>
      {f.title !== "" && <span className="break-words font-medium">{f.title}</span>}
      {f.problem !== "" && <span className="break-words text-xs">{f.problem}</span>}
      <Filer filing={f} member={member} className="self-start" />
      <span className="text-muted-foreground text-xs">
        <IssueLink filing={f} />
      </span>
    </li>
  );
});

function FilingCards({ items, people, search }: RowsProps) {
  return (
    <ul className="divide-y rounded-lg border">
      {items.map((f) => (
        <FilingCard key={f.number} filing={f} member={people[f.userId]} search={search} />
      ))}
    </ul>
  );
}
