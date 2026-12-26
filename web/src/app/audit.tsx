import { type ReactNode, useContext, useId, useState } from "react";
import { Navigate, NavLink, Outlet } from "react-router";
import {
  type Audit,
  AuditCLI,
  type AuditEntry,
  BindingAdopted,
  BindingBound,
  type BindingEntry,
  BindingUnbound,
  CapAudit,
  CapSetup,
  PathAudit,
  PathBinding,
} from "@/api/gen/dashboard";
import type { Page } from "@/api/gen/webapi";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { useIsMobile } from "@/hooks/use-mobile";
import { cn } from "@/lib/utils";
import {
  type ApplyFilters,
  badRange,
  DayFilters,
  dayChips,
  days,
  type FiltersOf,
  flag,
  listFilters,
  Notice,
  one,
  person,
  SelectFilter,
  useListFilters,
} from "./filters";
import { Field, FilterBar, isId, ListState, When } from "./list";
import { useList } from "./list-data";
import { memberPath, nameOf, type People, PersonName, usePagePeople } from "./people";
import { SectionsContext, visibleSections } from "./sections";
import { useSession } from "./session";
import { type MessageId, t } from "./strings";

// The audit page (ADR 0013 §10): the dashboard's audit trail for staff, the sections' own tabs
// (the settings history), the binding log for holders of dashboard.setup. Its filters live in the URL.

/** The tabs of the sections the viewer has: their name and title. */
function useSectionTabs(): { readonly name: string; readonly title: MessageId }[] {
  const { me } = useSession();
  const bundled = useContext(SectionsContext);
  return visibleSections(me).flatMap((s) => {
    const tab = bundled.find((b) => b.name === s.name)?.auditTab;
    return tab === undefined ? [] : [{ name: s.name, title: tab.title }];
  });
}

/** The page: title, the tabs the viewer may open and the open one. */
export function AuditPage() {
  const { me } = useSession();
  const tabs = useSectionTabs();
  return (
    <div className="mx-auto flex max-w-6xl flex-col gap-6">
      <h1 className="font-semibold text-2xl">{t("audit.title")}</h1>
      <nav
        aria-label={t("audit.tabs")}
        className="grid w-full auto-cols-fr grid-flow-col rounded-lg bg-muted p-1 sm:w-fit sm:auto-cols-[10rem]"
      >
        {me.caps.includes(CapAudit) && (
          <Tab to="/audit" end>
            {t("audit.dashboard")}
          </Tab>
        )}
        {tabs.map((s) => (
          <Tab key={s.name} to={`/audit/${s.name}`}>
            {t(s.title)}
          </Tab>
        ))}
        {me.caps.includes(CapSetup) && <Tab to="/audit/binding">{t("audit.binding")}</Tab>}
      </nav>
      <Outlet />
    </div>
  );
}

function Tab({ to, end, children }: { to: string; end?: boolean; children: ReactNode }) {
  return (
    <NavLink
      to={to}
      end={end === true}
      className={({ isActive }) =>
        cn(
          "pointer-coarse:inline-flex pointer-coarse:min-h-11 items-center justify-center rounded-md px-4 py-1.5 text-center font-medium text-sm transition-colors",
          isActive ? "bg-background shadow-sm" : "text-muted-foreground hover:text-foreground",
        )
      }
    >
      {children}
    </NavLink>
  );
}

/** The dashboard tab's filters. */
export const auditFilters = listFilters(
  { member: person, section: one((v) => /^[a-z0-9-]{1,64}$/.test(v)), failed: flag, ...days },
  { member: "user" },
);
type AuditFilters = FiltersOf<typeof auditFilters>;

/** The dashboard tab; without dashboard.audit, the first tab the viewer has. */
export function DashboardAudit() {
  const { me } = useSession();
  const [first] = useSectionTabs();
  return me.caps.includes(CapAudit) || first === undefined ? (
    <AuditTrail />
  ) : (
    <Navigate to={`/audit/${first.name}`} replace />
  );
}

/** The audit trail: filters, chips and rows. */
function AuditTrail() {
  const { filters, apply, chips } = useListFilters(auditFilters);
  const isMobile = useIsMobile();
  const path = auditFilters.request(PathAudit, filters);
  const rangeBad = badRange(filters);
  const list = useList<AuditEntry, Audit>({
    key: ["audit", path],
    path,
    id: (e) => e.id,
    enabled: !rangeBad,
  });
  const people = usePagePeople(list.pages);
  return (
    <div className="flex flex-col gap-4">
      <FilterBar
        chips={chips({
          member: ["audit.member", (v) => nameOf(people, v)],
          section: ["audit.section"],
          failed: ["audit.status", () => t("audit.failed")],
          ...dayChips,
        })}
        onClear={() => apply(auditFilters.none)}
        form={<FilterForm key={filters.member} filters={filters} onChange={apply} />}
      />
      {rangeBad ? (
        <Notice text={t("list.badRange")} />
      ) : (
        <ListState list={list}>
          {(items) =>
            isMobile ? (
              <AuditCards items={items} people={people} />
            ) : (
              <AuditTable items={items} people={people} />
            )
          }
        </ListState>
      )}
    </div>
  );
}

interface FilterFormProps {
  readonly filters: AuditFilters;
  readonly onChange: ApplyFilters<AuditFilters>;
}

/** The filter fields: each change goes to the URL at once (the member ID on Enter or blur). */
function FilterForm({ filters, onChange }: FilterFormProps) {
  const { me } = useSession();
  const bundled = useContext(SectionsContext);
  // As in the navigation: a section without pages here makes no changes to filter by.
  const listed = me.sections.filter((s) => bundled.some((b) => b.name === s.name));
  const id = useId();
  const [member, setMember] = useState(filters.member);
  const commitMember = () => {
    const v = member.trim();
    if (v === "" || isId(v)) {
      onChange({ member: v });
    }
  };
  return (
    <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-5 lg:items-end">
      <Field label={t("audit.member")} htmlFor={`${id}-member`}>
        <Input
          id={`${id}-member`}
          inputMode="numeric"
          autoComplete="off"
          value={member}
          aria-invalid={member.trim() !== "" && !isId(member.trim())}
          onChange={(e) => setMember(e.target.value)}
          onBlur={commitMember}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              commitMember();
            }
          }}
        />
      </Field>
      <SelectFilter
        label={t("audit.section")}
        all={t("audit.allSections")}
        options={listed.map((s) => ({ value: s.name, label: s.title }))}
        value={filters.section}
        onChange={(section) => onChange({ section })}
      />
      <DayFilters filters={filters} onChange={onChange} />
      <div className="flex h-9 items-center gap-3">
        <Switch
          id={`${id}-failed`}
          checked={filters.failed}
          onCheckedChange={(failed) => onChange({ failed })}
        />
        <label htmlFor={`${id}-failed`} className="font-medium text-sm">
          {t("audit.failed")}
        </label>
      </div>
    </div>
  );
}

/** What a row changed: its summary, else the method and route. */
function change(e: AuditEntry): string {
  return e.summary !== ""
    ? e.summary
    : t("audit.methodRoute", { method: e.method, route: e.route });
}

/** Who made the change: the member, linking to their member page, and CLI for one made there. */
function Actor({ entry, people }: { readonly entry: AuditEntry; readonly people: People }) {
  return (
    <span className="flex min-w-0 items-center gap-2">
      <PersonName id={entry.userId} person={people[entry.userId]} to={memberPath(entry.userId)} />
      {entry.via === AuditCLI && (
        <span className="inline-flex h-6 items-center rounded bg-muted px-2 font-medium text-muted-foreground text-xs">
          {t("audit.cli")}
        </span>
      )}
    </span>
  );
}

function StatusBadge({ status }: { status: number }) {
  return (
    <span
      className={cn(
        "inline-flex h-6 items-center rounded px-2 font-mono text-xs",
        status >= 400
          ? "bg-destructive/15 text-destructive"
          : "bg-emerald-500/15 text-emerald-700 dark:text-emerald-400",
      )}
    >
      {status}
    </span>
  );
}

interface RowsProps {
  readonly items: readonly AuditEntry[];
  readonly people: People;
}

function AuditTable({ items, people }: RowsProps) {
  return (
    <div className="overflow-x-auto rounded-lg border">
      <table className="w-full text-sm">
        <thead className="border-b text-left text-muted-foreground">
          <tr>
            <th className="px-4 py-3 font-medium">{t("audit.member")}</th>
            <th className="px-4 py-3 font-medium">{t("audit.change")}</th>
            <th className="px-4 py-3 font-medium">{t("audit.section")}</th>
            <th className="px-4 py-3 font-medium">{t("audit.status")}</th>
            <th className="px-4 py-3 font-medium">{t("audit.when")}</th>
          </tr>
        </thead>
        <tbody>
          {items.map((e) => (
            <tr key={e.id} className="border-b last:border-b-0">
              <td className="px-4 py-3">
                <Actor entry={e} people={people} />
              </td>
              <td className="px-4 py-3 break-words">{change(e)}</td>
              <td className="px-4 py-3 text-muted-foreground">
                {e.section === "" ? t("audit.none") : e.section}
              </td>
              <td className="px-4 py-3">
                <StatusBadge status={e.status} />
              </td>
              <td className="px-4 py-3">
                <When at={e.at} />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function AuditCards({ items, people }: RowsProps) {
  return (
    <ul className="divide-y rounded-lg border">
      {items.map((e) => (
        <li key={e.id} className="flex flex-col gap-2 p-4">
          <div className="flex items-center justify-between gap-2">
            <Actor entry={e} people={people} />
            <When at={e.at} />
          </div>
          <p className="break-words text-sm">{change(e)}</p>
          <div className="flex items-center gap-2">
            <StatusBadge status={e.status} />
            {e.section !== "" && <span className="text-muted-foreground text-sm">{e.section}</span>}
          </div>
        </li>
      ))}
    </ul>
  );
}

const bindingActions: Readonly<Record<string, MessageId>> = {
  [BindingBound]: "audit.bound",
  [BindingAdopted]: "audit.adopted",
  [BindingUnbound]: "audit.unbound",
};

function actionLabel(action: string): string {
  const id = Object.hasOwn(bindingActions, action) ? bindingActions[action] : undefined;
  return id === undefined ? action : t(id);
}

/** The binding tab, with dashboard.setup: every bind, adoption and unbind. */
export function BindingAudit() {
  const { me } = useSession();
  return me.caps.includes(CapSetup) ? <BindingList /> : <Navigate to="/audit" replace />;
}

function BindingList() {
  const isMobile = useIsMobile();
  const list = useList<BindingEntry, Page<BindingEntry>>({
    key: ["binding"],
    path: PathBinding,
    id: (e) => e.id,
  });
  return (
    <ListState list={list}>
      {(items) =>
        isMobile ? (
          <ul className="divide-y rounded-lg border">
            {items.map((e) => (
              <li key={e.id} className="flex flex-col gap-2 p-4">
                <div className="flex items-center justify-between gap-2">
                  <span className="font-medium text-sm">{actionLabel(e.action)}</span>
                  <When at={e.at} />
                </div>
                <span className="font-mono text-muted-foreground text-sm">{e.guildId}</span>
              </li>
            ))}
          </ul>
        ) : (
          <div className="overflow-x-auto rounded-lg border">
            <table className="w-full text-sm">
              <thead className="border-b text-left text-muted-foreground">
                <tr>
                  <th className="px-4 py-3 font-medium">{t("audit.action")}</th>
                  <th className="px-4 py-3 font-medium">{t("audit.server")}</th>
                  <th className="px-4 py-3 font-medium">{t("audit.when")}</th>
                </tr>
              </thead>
              <tbody>
                {items.map((e) => (
                  <tr key={e.id} className="border-b last:border-b-0">
                    <td className="px-4 py-3 font-medium">{actionLabel(e.action)}</td>
                    <td className="px-4 py-3 font-mono">{e.guildId}</td>
                    <td className="px-4 py-3">
                      <When at={e.at} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )
      }
    </ListState>
  );
}
