import { memo, useId, useMemo, useState } from "react";
import { Link, useSearchParams } from "react-router";
import type { Hit, Hits } from "@/api/gen/antispam";
import type { Person } from "@/api/gen/people";
import { type Chip, DayInput, dayLabel, Field, FilterBar, ListState, When } from "@/app/list";
import { useList } from "@/app/list-data";
import { Files, linkClass, MessageText } from "@/app/message";
import {
  MemberPicker,
  memberPath,
  nameOf,
  type People,
  PersonName,
  useNames,
  usePagePeople,
} from "@/app/people";
import { useSession } from "@/app/session";
import { type MessageId, t } from "@/app/strings";
import { Alert, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { useIsMobile } from "@/hooks/use-mobile";
import { cn } from "@/lib/utils";
import { badRange, filterSearch, filtersOf, type HitFilters, hitList, noFilters } from "./model";

// Who posted in the honeypot and what the bot did (ADR 0013 §12): filters in the URL, a table from
// md up and cards on phones. What members wrote is shown as text.

/** /m/antispam/hits. */
export function HitsPage() {
  const [params, setParams] = useSearchParams();
  const isMobile = useIsMobile();
  const { me } = useSession();
  const filters = useMemo(() => filtersOf(params), [params]);
  const listed = !badRange(filters);
  const list = useList<Hit, Hits>({ ...hitList(filters), enabled: listed });
  const pagePeople = usePagePeople(list.pages);
  const members = filters.member === "" ? [] : [filters.member];
  const names = useNames(members, pagePeople, !listed || list.pages !== undefined);
  const people = useMemo<People>(() => ({ ...names, ...pagePeople }), [names, pagePeople]);
  const apply = (next: Partial<HitFilters>, replace = false) =>
    setParams(filterSearch({ ...filters, ...next }), { replace });

  const chips: Chip[] = [];
  const chip = (key: keyof HitFilters, name: MessageId, value: (v: string) => string) => {
    if (filters[key] !== "") {
      chips.push({
        key,
        name: t(name),
        value: value(filters[key]),
        onRemove: () => apply({ [key]: "" }),
      });
    }
  };
  chip("member", "antispam.member", (v) => nameOf(people, v));
  chip("case", "antispam.case", (v) => t("mod.number", { number: v }));
  chip("from", "list.from", (v) => dayLabel(v));
  chip("to", "list.to", (v) => dayLabel(v));

  const linked = me.sections.some((s) => s.name === "mod" && me.caps.includes(s.cap));
  const Rows = isMobile ? HitCards : HitTable;
  return (
    <div className="mx-auto flex max-w-6xl flex-col gap-4">
      <h1 className="font-semibold text-2xl">{t("antispam.memberHits")}</h1>
      <FilterBar
        chips={chips}
        onClear={() => apply(noFilters)}
        form={<Filters filters={filters} people={people} onChange={apply} />}
      />
      {listed ? (
        <ListState list={list}>
          {(items) => <Rows items={items} people={people} linked={linked} />}
        </ListState>
      ) : (
        <Alert>
          <AlertTitle>{t("list.badRange")}</AlertTitle>
        </Alert>
      )}
    </div>
  );
}

function Filters({
  filters,
  people,
  onChange,
}: {
  readonly filters: HitFilters;
  readonly people: People;
  /** `replace`: a date settled, replacing the history entry instead of adding one. */
  readonly onChange: (f: Partial<HitFilters>, replace?: boolean) => void;
}) {
  const id = useId();
  return (
    <div className="grid grid-cols-1 gap-4 md:grid-cols-4">
      <div className="flex min-w-0 flex-col gap-1.5 md:col-span-2">
        <span id={`${id}-member-l`} className="font-medium text-sm">
          {t("antispam.member")}
        </span>
        <MemberPicker
          id={`${id}-member`}
          labelId={`${id}-member-l`}
          value={filters.member === "" ? [] : [filters.member]}
          people={people}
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

/** What was done, in red only when it was; whether it was a trial, and whether it failed. */
export function HitBadges({ hit: h }: { readonly hit: Hit }) {
  const done = !h.shadow && !h.failed;
  return (
    <span className="inline-flex flex-wrap items-center gap-1">
      <Badge variant={done ? "destructive" : "outline"}>
        {t(h.action === "softban" ? "antispam.softban" : "antispam.ban")}
      </Badge>
      {h.shadow && <Badge variant="secondary">{t("antispam.shadow")}</Badge>}
      {h.failed && <Badge variant="destructive">{t("antispam.failed")}</Badge>}
    </span>
  );
}

/** What went wrong, as Discord said it. */
export function HitError({ hit: h }: { readonly hit: Hit }) {
  return h.error === "" ? null : (
    <p
      title={h.error}
      className="wrap-anywhere line-clamp-6 whitespace-pre-line text-destructive text-xs"
    >
      {h.error}
    </p>
  );
}

/** The app that posted the message for the member. */
export function HitApp({ hit: h, app }: { readonly hit: Hit; readonly app: Person | undefined }) {
  return h.appId === null ? null : (
    <span className="wrap-anywhere text-muted-foreground text-xs">
      {t("antispam.viaApp", { app: app === undefined || app.name === "" ? h.appId : app.name })}
    </span>
  );
}

/** The case the hit opened: a link with `linked`, the viewer having the Moderation section. */
export function HitCase({ hit: h, linked }: { readonly hit: Hit; readonly linked: boolean }) {
  if (h.case === null) {
    return null;
  }
  const label = t("mod.number", { number: h.case });
  const look = "inline-flex min-h-8 items-center font-medium font-mono text-sm tabular-nums";
  return linked ? (
    <Link
      to={`/m/mod/cases/${h.case}`}
      aria-label={t("mod.case", { number: h.case })}
      className={cn(look, linkClass)}
    >
      {label}
    </Link>
  ) : (
    <span className={look}>{label}</span>
  );
}

/** What the member posted: the text as text, and the files. */
export function HitMessage({ hit: h }: { readonly hit: Hit }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <MessageText text={h.content} open={open} onOpenChange={setOpen} />
      <Files files={h.files} />
      {h.content === "" && h.files.length === 0 && (
        <span className="text-muted-foreground text-sm">{t("antispam.noText")}</span>
      )}
    </div>
  );
}

interface RowsProps {
  readonly items: readonly Hit[];
  readonly people: People;
  /** Case numbers link to their case. */
  readonly linked: boolean;
}

interface RowProps {
  readonly hit: Hit;
  readonly member: Person | undefined;
  readonly app: Person | undefined;
  readonly linked: boolean;
}

const TableRow = memo(function TableRow({ hit: h, member, app, linked }: RowProps) {
  return (
    <tr className="border-b align-top last:border-b-0">
      <td className="px-4 py-2">
        <When at={h.at} />
      </td>
      <td className="px-4 py-2">
        <PersonName id={h.userId} person={member} to={memberPath(h.userId)} />
      </td>
      <td className="px-4 py-3">
        <HitMessage hit={h} />
      </td>
      <td className="px-4 py-3">
        <div className="flex min-w-0 flex-col items-start gap-1">
          <HitBadges hit={h} />
          <HitApp hit={h} app={app} />
          <HitError hit={h} />
        </div>
      </td>
      <td className="px-4 py-2">
        <HitCase hit={h} linked={linked} />
      </td>
    </tr>
  );
});

function HitTable({ items, people, linked }: RowsProps) {
  return (
    <div className="overflow-x-auto rounded-lg border">
      <table className="w-full table-fixed text-sm">
        <colgroup>
          <col className="w-36" />
          <col className="w-44" />
          <col />
          <col className="w-48" />
          <col className="w-24" />
        </colgroup>
        <thead className="border-b text-left text-muted-foreground">
          <tr>
            <th className="px-4 py-3 font-medium">{t("antispam.when")}</th>
            <th className="px-4 py-3 font-medium">{t("antispam.member")}</th>
            <th className="px-4 py-3 font-medium">{t("antispam.message")}</th>
            <th className="px-4 py-3 font-medium">{t("antispam.action")}</th>
            <th className="px-4 py-3 font-medium">{t("antispam.case")}</th>
          </tr>
        </thead>
        <tbody>
          {items.map((h) => (
            <TableRow
              key={h.id}
              hit={h}
              member={people[h.userId]}
              app={people[h.appId ?? ""]}
              linked={linked}
            />
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** A hit on a phone. */
const HitCard = memo(function HitCard({ hit: h, member, app, linked }: RowProps) {
  return (
    <li className="flex min-w-0 flex-col gap-1 px-4 py-3">
      <div className="flex min-w-0 items-center gap-2">
        <PersonName id={h.userId} person={member} to={memberPath(h.userId)} />
        <span className="ml-auto">
          <When at={h.at} />
        </span>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <HitBadges hit={h} />
        <HitCase hit={h} linked={linked} />
        <HitApp hit={h} app={app} />
      </div>
      <HitError hit={h} />
      <HitMessage hit={h} />
    </li>
  );
});

function HitCards({ items, people, linked }: RowsProps) {
  return (
    <ul className="divide-y rounded-lg border">
      {items.map((h) => (
        <HitCard
          key={h.id}
          hit={h}
          member={people[h.userId]}
          app={people[h.appId ?? ""]}
          linked={linked}
        />
      ))}
    </ul>
  );
}
