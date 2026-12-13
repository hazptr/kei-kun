import { ListFilter } from "lucide-react";
import { type ReactNode, useId, useState } from "react";
import { Link, Navigate, NavLink, Outlet, useSearchParams } from "react-router";
import {
  type AuditEntry,
  BindingAdopted,
  BindingBound,
  type BindingEntry,
  BindingUnbound,
  PathAudit,
  PathBinding,
} from "@/api/gen/dashboard";
import { Alert, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Sheet, SheetContent, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { useIsMobile } from "@/hooks/use-mobile";
import { cn } from "@/lib/utils";
import { FilterChip, ListState, useList, When } from "./list";
import { useSession } from "./session";
import { type MessageId, t } from "./strings";

// The audit page (ADR 0013 §10): the dashboard's audit trail for staff, the binding log for
// Admins. Its filters live in the URL.

/** The page: title, the tabs (Binding for Admins only) and the open tab. */
export function AuditPage() {
  const { me } = useSession();
  return (
    <div className="mx-auto flex max-w-6xl flex-col gap-6">
      <h1 className="font-semibold text-2xl">{t("audit.title")}</h1>
      <nav
        aria-label={t("audit.tabs")}
        className={cn(
          "grid w-full rounded-lg bg-muted p-1 sm:w-fit",
          me.user.admin ? "grid-cols-2 sm:min-w-80" : "grid-cols-1 sm:min-w-40",
        )}
      >
        <Tab to="/audit" end>
          {t("audit.dashboard")}
        </Tab>
        {me.user.admin && <Tab to="/audit/binding">{t("audit.binding")}</Tab>}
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
          "rounded-md px-4 py-1.5 text-center font-medium text-sm transition-colors",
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

const datePattern = /^\d{4}-\d{2}-\d{2}$/;
const idPattern = /^\d{1,20}$/;

/** Whether `day` is a calendar day written YYYY-MM-DD: 2026-02-28, not 2026-02-30 or 2026-13-45. */
function validDay(day: string): boolean {
  if (!datePattern.test(day)) {
    return false;
  }
  const [y, m, d] = day.split("-").map(Number);
  const date = new Date(Date.UTC(y ?? 0, (m ?? 1) - 1, d ?? 1));
  return date.toISOString().startsWith(day);
}

/** The filters in `params`; values that aren't valid are left out. */
export function auditFilters(params: URLSearchParams): AuditFilters {
  const valid = (name: string, ok: (v: string) => boolean) => {
    const v = params.get(name) ?? "";
    return ok(v) ? v : "";
  };
  return {
    member: valid("member", (v) => idPattern.test(v)),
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

/** The local midnight starting `day` (YYYY-MM-DD), `days` later, as RFC 3339. */
function dayStart(day: string, days = 0): string {
  const [y, m, d] = day.split("-").map(Number);
  return new Date(y ?? 0, (m ?? 1) - 1, (d ?? 1) + days).toISOString();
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

/** A day in the viewer's locale: "Dec 11", with the year when it isn't this year's. */
export function dayLabel(day: string, now = new Date()): string {
  const date = new Date(dayStart(day));
  return date.toLocaleDateString(undefined, {
    month: "short",
    day: "numeric",
    year: date.getFullYear() === now.getFullYear() ? undefined : "numeric",
  });
}

/** The dashboard tab: filters, chips and the audit trail. */
export function DashboardAudit() {
  const [params, setParams] = useSearchParams();
  const filters = auditFilters(params);
  const [open, setOpen] = useState(false);
  const isMobile = useIsMobile();
  const path = auditQuery(filters);
  const rangeBad = badRange(filters);
  const query = useList<AuditEntry>(["audit", path], path, !rangeBad);
  const apply = (next: AuditFilters) => setParams(filterSearch(next));
  const chips: { name: string; value: string; key: keyof AuditFilters }[] = [];
  if (filters.member !== "") {
    chips.push({ name: t("audit.member"), value: filters.member, key: "member" });
  }
  if (filters.section !== "") {
    chips.push({ name: t("audit.section"), value: filters.section, key: "section" });
  }
  if (filters.failed) {
    chips.push({ name: t("audit.status"), value: t("audit.failed"), key: "failed" });
  }
  if (filters.from !== "") {
    chips.push({ name: t("audit.from"), value: dayLabel(filters.from), key: "from" });
  }
  if (filters.to !== "") {
    chips.push({ name: t("audit.to"), value: dayLabel(filters.to), key: "to" });
  }
  const form = <FilterForm key={filters.member} filters={filters} onChange={apply} />;
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-2">
        <Button
          variant="outline"
          aria-expanded={open}
          onClick={() => setOpen((o) => !o)}
          className={cn(open && !isMobile && "bg-muted")}
        >
          <ListFilter aria-hidden />
          {t("list.filters")}
        </Button>
        {chips.map((c) => (
          <FilterChip
            key={c.key}
            name={c.name}
            value={c.value}
            onRemove={() => apply({ ...filters, [c.key]: noFilters[c.key] })}
          />
        ))}
        {chips.length > 0 && (
          <Button variant="ghost" size="sm" onClick={() => apply(noFilters)}>
            {t("list.clear")}
          </Button>
        )}
      </div>
      {isMobile ? (
        <Sheet open={open} onOpenChange={setOpen}>
          <SheetContent side="bottom" className="max-h-[85svh] overflow-y-auto">
            <SheetHeader>
              <SheetTitle>{t("list.filters")}</SheetTitle>
            </SheetHeader>
            <div className="px-4 pb-6">{form}</div>
          </SheetContent>
        </Sheet>
      ) : (
        open && <div className="rounded-lg border p-4">{form}</div>
      )}
      {rangeBad ? (
        <Alert>
          <AlertTitle>{t("audit.badRange")}</AlertTitle>
        </Alert>
      ) : (
        <ListState query={query}>
          {(items) =>
            isMobile ? (
              <AuditCards items={items} filters={filters} />
            ) : (
              <AuditTable items={items} filters={filters} />
            )
          }
        </ListState>
      )}
    </div>
  );
}

interface FilterFormProps {
  readonly filters: AuditFilters;
  readonly onChange: (f: AuditFilters) => void;
}

/** The filter fields: each change goes to the URL at once (the member ID on Enter or blur). */
function FilterForm({ filters, onChange }: FilterFormProps) {
  const { me } = useSession();
  const id = useId();
  const [member, setMember] = useState(filters.member);
  const commitMember = () => {
    const v = member.trim();
    if (v === "" || idPattern.test(v)) {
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
          aria-invalid={member.trim() !== "" && !idPattern.test(member.trim())}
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
          {filters.section !== "" && !me.sections.some((s) => s.name === filters.section) && (
            <NativeSelectOption value={filters.section}>{filters.section}</NativeSelectOption>
          )}
          {me.sections.map((s) => (
            <NativeSelectOption key={s.name} value={s.name}>
              {s.title}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      </Field>
      <Field label={t("audit.from")} htmlFor={`${id}-from`}>
        <Input
          id={`${id}-from`}
          type="date"
          value={filters.from}
          max={filters.to === "" ? undefined : filters.to}
          onChange={(e) => onChange({ ...filters, from: e.target.value })}
        />
      </Field>
      <Field label={t("audit.to")} htmlFor={`${id}-to`}>
        <Input
          id={`${id}-to`}
          type="date"
          value={filters.to}
          min={filters.from === "" ? undefined : filters.from}
          aria-invalid={badRange(filters)}
          onChange={(e) => onChange({ ...filters, to: e.target.value })}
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

function Field({
  label,
  htmlFor,
  children,
}: {
  label: string;
  htmlFor: string;
  children: ReactNode;
}) {
  return (
    <div className="flex flex-col gap-1.5">
      <label htmlFor={htmlFor} className="font-medium text-sm">
        {label}
      </label>
      {children}
    </div>
  );
}

/** What a row changed: its summary, else the method and route. */
function change(e: AuditEntry): string {
  return e.summary !== ""
    ? e.summary
    : t("audit.methodRoute", { method: e.method, route: e.route });
}

/** The member's ID, linking to the list filtered by them. */
function MemberLink({ id, filters }: { id: string; filters: AuditFilters }) {
  return (
    <Link
      to={{ search: filterSearch({ ...filters, member: id }).toString() }}
      className="font-mono text-sm underline decoration-muted-foreground underline-offset-4 hover:decoration-foreground"
      aria-label={t("audit.filterMember", { id })}
    >
      {id}
    </Link>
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
  readonly items: AuditEntry[];
  readonly filters: AuditFilters;
}

function AuditTable({ items, filters }: RowsProps) {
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
                <MemberLink id={e.userId} filters={filters} />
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

function AuditCards({ items, filters }: RowsProps) {
  return (
    <ul className="divide-y rounded-lg border">
      {items.map((e) => (
        <li key={e.id} className="flex flex-col gap-2 p-4">
          <div className="flex items-center justify-between gap-2">
            <MemberLink id={e.userId} filters={filters} />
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

/** The binding tab, for Admins: every bind, adoption and unbind. */
export function BindingAudit() {
  const { me } = useSession();
  return me.user.admin ? <BindingList /> : <Navigate to="/audit" replace />;
}

function BindingList() {
  const isMobile = useIsMobile();
  const query = useList<BindingEntry>(["binding"], PathBinding);
  return (
    <ListState query={query}>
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
