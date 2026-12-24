import { type ReactNode, useContext, useId, useState } from "react";
import { Navigate, NavLink, Outlet, useSearchParams } from "react-router";
import {
  type Audit,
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
import { Alert, AlertTitle } from "@/components/ui/alert";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Switch } from "@/components/ui/switch";
import { useIsMobile } from "@/hooks/use-mobile";
import { cn } from "@/lib/utils";
import {
  DayInput,
  dayLabel,
  dayStart,
  Field,
  FilterBar,
  isId,
  ListState,
  validDay,
  When,
} from "./list";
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

/** The dashboard tab's filters as they are in the page's URL. */
export interface AuditFilters {
  readonly member: string; // a user ID
  readonly section: string;
  readonly failed: boolean;
  readonly from: string; // YYYY-MM-DD, a local day
  readonly to: string; // YYYY-MM-DD, through the end of that day
}

/** The filters in `params`; values that aren't valid are left out. */
export function auditFilters(params: URLSearchParams): AuditFilters {
  const valid = (name: string, ok: (v: string) => boolean) => {
    const v = params.get(name) ?? "";
    return ok(v) ? v : "";
  };
  return {
    member: valid("member", isId),
    section: valid("section", (v) => /^[a-z0-9-]{1,64}$/.test(v)),
    failed: params.get("failed") === "true",
    from: valid("from", validDay),
    to: valid("to", validDay),
  };
}

/** Whether From is after To: no day is in the range. */
export function badRange(f: AuditFilters): boolean {
  return f.from !== "" && f.to !== "" && f.from > f.to;
}

/** GET /api/audit's query for the filters: "To" includes its whole day. */
export function auditQuery(f: AuditFilters): string {
  const q = new URLSearchParams();
  if (f.member !== "") {
    q.set("user", f.member);
  }
  if (f.section !== "") {
    q.set("section", f.section);
  }
  if (f.failed) {
    q.set("failed", "true");
  }
  if (f.from !== "") {
    q.set("from", dayStart(f.from));
  }
  if (f.to !== "") {
    q.set("to", dayStart(f.to, 1));
  }
  const s = q.toString();
  return s === "" ? PathAudit : `${PathAudit}?${s}`;
}

/** The URL's search for the filters. */
function filterSearch(f: AuditFilters): URLSearchParams {
  const q = new URLSearchParams();
  if (f.member !== "") {
    q.set("member", f.member);
  }
  if (f.section !== "") {
    q.set("section", f.section);
  }
  if (f.failed) {
    q.set("failed", "true");
  }
  if (f.from !== "") {
    q.set("from", f.from);
  }
  if (f.to !== "") {
    q.set("to", f.to);
  }
  return q;
}

const noFilters: AuditFilters = { member: "", section: "", failed: false, from: "", to: "" };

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
  const [params, setParams] = useSearchParams();
  const filters = auditFilters(params);
  const isMobile = useIsMobile();
  const path = auditQuery(filters);
  const rangeBad = badRange(filters);
  const list = useList<AuditEntry, Audit>({
    key: ["audit", path],
    path,
    id: (e) => e.id,
    enabled: !rangeBad,
  });
  const people = usePagePeople(list.pages);
  const apply = (next: AuditFilters, replace = false) => setParams(filterSearch(next), { replace });
  const chips: { name: string; value: string; key: keyof AuditFilters }[] = [];
  if (filters.member !== "") {
    chips.push({ name: t("audit.member"), value: nameOf(people, filters.member), key: "member" });
  }
  if (filters.section !== "") {
    chips.push({ name: t("audit.section"), value: filters.section, key: "section" });
  }
  if (filters.failed) {
    chips.push({ name: t("audit.status"), value: t("audit.failed"), key: "failed" });
  }
  if (filters.from !== "") {
    chips.push({ name: t("list.from"), value: dayLabel(filters.from), key: "from" });
  }
  if (filters.to !== "") {
    chips.push({ name: t("list.to"), value: dayLabel(filters.to), key: "to" });
  }
  const form = <FilterForm key={filters.member} filters={filters} onChange={apply} />;
  return (
    <div className="flex flex-col gap-4">
      <FilterBar
        chips={chips.map((c) => ({
          ...c,
          onRemove: () => apply({ ...filters, [c.key]: noFilters[c.key] }),
        }))}
        onClear={() => apply(noFilters)}
        form={form}
      />
      {rangeBad ? (
        <Alert>
          <AlertTitle>{t("list.badRange")}</AlertTitle>
        </Alert>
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
  /** `replace`: a date settled, replacing the history entry instead of adding one. */
  readonly onChange: (f: AuditFilters, replace?: boolean) => void;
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
      onChange({ ...filters, member: v });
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
      <Field label={t("audit.section")} htmlFor={`${id}-section`}>
        <NativeSelect
          id={`${id}-section`}
          className="w-full"
          value={filters.section}
          onChange={(e) => onChange({ ...filters, section: e.target.value })}
        >
          <NativeSelectOption value="">{t("audit.allSections")}</NativeSelectOption>
          {filters.section !== "" && !listed.some((s) => s.name === filters.section) && (
            <NativeSelectOption value={filters.section}>{filters.section}</NativeSelectOption>
          )}
          {listed.map((s) => (
            <NativeSelectOption key={s.name} value={s.name}>
              {s.title}
            </NativeSelectOption>
          ))}
        </NativeSelect>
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
      <div className="flex h-9 items-center gap-3">
        <Switch
          id={`${id}-failed`}
          checked={filters.failed}
          onCheckedChange={(failed) => onChange({ ...filters, failed })}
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

/** The member, linking to their member page. */
function MemberLink({ id, people }: { readonly id: string; readonly people: People }) {
  return <PersonName id={id} person={people[id]} to={memberPath(id)} />;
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
                <MemberLink id={e.userId} people={people} />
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
            <MemberLink id={e.userId} people={people} />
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
