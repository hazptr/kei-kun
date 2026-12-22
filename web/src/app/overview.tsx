import { useQuery } from "@tanstack/react-query";
import { Activity, CircleAlert, Clock, Eye, Server, Tag } from "lucide-react";
import { type ReactNode, useId } from "react";
import type {
  HealthGroup,
  HealthQueue,
  HealthValue,
  HostStats,
  ModuleStatus,
  Status,
} from "@/api/gen/dashboard";
import { Alert, AlertTitle } from "@/components/ui/alert";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";
import { ModeratorsNotice } from "./access";
import { CapUse, useAccess } from "./access-model";
import { useApi } from "./api";
import { useNow } from "./clock";
import { formatStarted, formatUptime, gatewayLabel, gatewayTone, moduleStateLabel } from "./format";
import { Dot, ModeBadge, StateBadge, silentLabels } from "./health";
import { Problems, Value, valueText } from "./problems";
import { statusKey } from "./query";
import { useSession } from "./session";
import { ErrorState } from "./states";
import { type MessageId, t } from "./strings";

/** The overview: GET /api/status, as /status shows it. */
export function OverviewPage() {
  const api = useApi();
  const status = useQuery({
    queryKey: statusKey,
    queryFn: ({ signal }) => api.status(signal),
  });
  const { me } = useSession();
  // The access document, for the empty Moderators notice; a failure shows nothing here.
  const access = useAccess(me.caps.includes(CapUse));
  return (
    <div className="mx-auto flex max-w-6xl flex-col gap-6">
      <h1 className="font-semibold text-2xl">{t("overview.title")}</h1>
      {access.data !== undefined && <ModeratorsNotice access={access.data} link />}
      {status.data !== undefined ? (
        <StatusView status={status.data} />
      ) : status.isPending ? (
        <StatusSkeleton />
      ) : (
        <ErrorState error={status.error} onRetry={() => void status.refetch()} />
      )}
      {status.data !== undefined && status.isError && <ErrorState error={status.error} />}
    </div>
  );
}

function StatusView({ status }: { readonly status: Status }) {
  const now = useNow();
  // An Off module runs nothing: it counts in no total and raises no banner.
  const running = status.modules.filter((m) => m.mode !== "off");
  const shadow = running.filter((m) => m.mode === "shadow");
  const silent = running.filter((m) => m.silent.length > 0);
  const down = running.filter((m) => m.state === "down");
  const degraded = running.filter((m) => m.state === "degraded");
  const failing = [...down, ...degraded];
  const ok = running.filter((m) => m.state === "ok").length;
  const { latencyMs, state } = status.gateway;
  return (
    <>
      {failing.map((m, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: names can repeat; the list is the server's order
        <ProblemBanner key={`problems-${i}-${m.module}`} module={m} />
      ))}
      {shadow.map((m, i) => (
        <Alert
          // biome-ignore lint/suspicious/noArrayIndexKey: names can repeat; the list is the server's order and never reorders
          key={`shadow-${i}-${m.module}`}
          role="status"
          className="border-amber-500/40 bg-amber-500/10"
        >
          <Eye aria-hidden className="text-amber-700 dark:text-amber-400" />
          <AlertTitle>{t("overview.shadowBanner", { module: m.label })}</AlertTitle>
        </Alert>
      ))}
      {silent.map((m, i) => (
        <Alert
          // biome-ignore lint/suspicious/noArrayIndexKey: names can repeat; the list is the server's order and never reorders
          key={`silent-${i}-${m.module}`}
          role="status"
          className="border-amber-500/40 bg-amber-500/10"
        >
          <Eye aria-hidden className="text-amber-700 dark:text-amber-400" />
          <AlertTitle>
            {t("overview.silentBanner", { module: m.label, labels: silentLabels(m.silent) })}
          </AlertTitle>
        </Alert>
      ))}
      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <StatCard
          icon={<Activity aria-hidden />}
          label={t("overview.gateway")}
          value={
            <span className="flex items-center gap-2">
              <Dot tone={gatewayTone(state)} />
              {gatewayLabel(state)}
            </span>
          }
          {...(latencyMs > 0 ? { sub: t("overview.heartbeat", { ms: latencyMs }) } : {})}
        />
        <StatCard
          icon={<Clock aria-hidden />}
          label={t("overview.uptime")}
          value={formatUptime(status.startedAt, now)}
          sub={t("overview.started", { when: formatStarted(status.startedAt) })}
        />
        <StatCard
          icon={<Server aria-hidden />}
          label={t("overview.modules")}
          value={t("overview.modulesOk", { ok, total: running.length })}
          {...(failing.length > 0
            ? {
                sub: t("overview.modulesNotOk", {
                  degraded: degraded.length,
                  down: down.length,
                }),
              }
            : {})}
        />
        <StatCard icon={<Tag aria-hidden />} label={t("overview.version")} value={status.version} />
      </div>
      <Card>
        <CardHeader>
          <CardTitle>
            <h2>{t("overview.modules")}</h2>
          </CardTitle>
        </CardHeader>
        <CardContent>
          {status.modules.length === 0 ? (
            <p className="text-muted-foreground text-sm">{t("overview.noModules")}</p>
          ) : (
            <ul aria-label={t("overview.modules")} className="divide-y">
              {status.modules.map((m, i) => (
                // biome-ignore lint/suspicious/noArrayIndexKey: names can repeat; the list is the server's order and never reorders
                <ModuleRow key={`${i}-${m.module}`} module={m} />
              ))}
            </ul>
          )}
        </CardContent>
      </Card>
    </>
  );
}

interface StatCardProps {
  readonly icon: ReactNode;
  readonly label: string;
  readonly value: ReactNode;
  readonly sub?: string;
}

function StatCard({ icon, label, value, sub }: StatCardProps) {
  return (
    <Card size="sm">
      <CardContent className="flex flex-col gap-1">
        <h2 className="flex items-center gap-2 text-muted-foreground text-sm [&_svg]:size-4">
          {icon}
          {label}
        </h2>
        <div className="font-semibold text-2xl">{value}</div>
        {sub !== undefined && <div className="text-muted-foreground text-xs">{sub}</div>}
      </CardContent>
    </Card>
  );
}

const counters: readonly (readonly [keyof HostStats, MessageId])[] = [
  ["handled", "counter.handled"],
  ["errors", "counter.errors"],
  ["panics", "counter.panics"],
  ["queued", "counter.queued"],
  ["queuedBytes", "counter.queuedBytes"],
  ["dropped", "counter.dropped"],
  ["droppedProtected", "counter.droppedProtected"],
  ["discarded", "counter.discarded"],
  ["jobRestarts", "counter.jobRestarts"],
];

/** An estimated size with one decimal, in KiB under 1 MiB so one small event doesn't read as
 * 0.0 MiB. */
function sizeText(bytes: number): string {
  const oneDecimal = (v: number) =>
    v.toLocaleString(undefined, { minimumFractionDigits: 1, maximumFractionDigits: 1 });
  const kib = bytes / 1024;
  if (kib < 1023.95) {
    return t("counter.kib", { value: oneDecimal(kib) });
  }
  return t("counter.mib", { value: oneDecimal(bytes / 1048576) });
}

/** A module's row: its state (or Off alone), its mode, silent switches, figures, queues and
 * counters; its problems are a banner above. */
function ModuleRow({ module: m }: { readonly module: ModuleStatus }) {
  const shown = counters.filter(([k]) => m.host[k] !== 0);
  const off = m.mode === "off";
  return (
    <li className="flex flex-col gap-1 py-3 first:pt-0 last:pb-0">
      <div className="flex items-center justify-between gap-3">
        <h3 className={cn("font-medium text-sm", off && "text-muted-foreground")}>{m.label}</h3>
        <span className="flex items-center gap-1.5">
          <ModeBadge mode={m.mode} />
          {!off && <StateBadge state={m.state} />}
        </span>
      </div>
      {!off && m.silent.length > 0 && (
        <p className="text-amber-700 text-xs dark:text-amber-400">{silentLabels(m.silent)}</p>
      )}
      {m.groups.map((g, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: titles can repeat; the list is the server's order
        <Figures key={`g-${i}`} group={g} />
      ))}
      {m.queues.map((q, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: labels can repeat; the list is the server's order
        <Queue key={`q-${i}`} queue={q} />
      ))}
      {shown.length > 0 && (
        <FigureLine>
          {shown.map(([k, label]) => (
            <Figure
              key={k}
              label={t(label)}
              value={{
                text: k === "queuedBytes" ? sizeText(m.host[k]) : m.host[k].toLocaleString(),
              }}
            />
          ))}
        </FigureLine>
      )}
    </li>
  );
}

function FigureLine({ children }: { readonly children: ReactNode }) {
  return (
    <p className="flex flex-wrap items-center gap-x-4 gap-y-1 text-muted-foreground text-xs">
      {children}
    </p>
  );
}

/** A labelled value. It wraps rather than overflow: a value may be long. */
function Figure({ label, value: v }: { readonly label: string; readonly value: HealthValue }) {
  const now = useNow();
  return (
    <span
      className="min-w-0 wrap-anywhere"
      {...(v.at !== undefined ? { title: formatStarted(v.at) } : {})}
    >
      {v.url !== undefined && v.url !== "" ? (
        <>
          {t("overview.label", { name: label })} <Value value={v} />
        </>
      ) : (
        t("overview.field", { name: label, value: valueText(v, now) })
      )}
    </span>
  );
}

/** A block of figures, after its title and a badge when it isn't OK. */
function Figures({ group: g }: { readonly group: HealthGroup }) {
  return (
    <FigureLine>
      {g.title !== null && (
        <span className="min-w-0 wrap-anywhere font-medium">
          <Value value={g.title} />
        </span>
      )}
      {g.state !== "ok" && <StateBadge state={g.state} />}
      {g.figures.map((f, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: labels can repeat; the list is the server's order
        <Figure key={i} label={f.label} value={f.value} />
      ))}
    </FigureLine>
  );
}

const queueCounters: readonly (readonly [
  "dropped" | "droppedProtected" | "failed" | "expired",
  MessageId,
])[] = [
  ["dropped", "counter.dropped"],
  ["droppedProtected", "counter.droppedProtected"],
  ["failed", "counter.failed"],
  ["expired", "counter.expired"],
];

/** A queue of side effects: what waits, or Idle, then its counters above zero. */
function Queue({ queue: q }: { readonly queue: HealthQueue }) {
  const waiting =
    q.waiting === 0
      ? t("queue.idle")
      : q.max === 0
        ? q.waiting.toLocaleString()
        : t("queue.waiting", { count: q.waiting, max: q.max });
  return (
    <FigureLine>
      <Figure label={q.label} value={{ text: waiting }} />
      {q.oldestAt !== null && (
        <Figure label={t("queue.oldest")} value={{ text: "", at: q.oldestAt }} />
      )}
      {q.bytes > 0 && (
        <Figure label={t("counter.queuedBytes")} value={{ text: sizeText(q.bytes) }} />
      )}
      {queueCounters.map(
        ([k, label]) =>
          q[k] > 0 && <Figure key={k} label={t(label)} value={{ text: q[k].toLocaleString() }} />,
      )}
    </FigureLine>
  );
}

/** A running module's problems and where to fix them. */
function ProblemBanner({ module: m }: { readonly module: ModuleStatus }) {
  const titleId = useId();
  const down = m.state === "down";
  return (
    <Alert
      role="status"
      variant={down ? "destructive" : "default"}
      className={down ? "border-destructive/40" : "border-amber-500/40 bg-amber-500/10"}
    >
      <CircleAlert aria-hidden className={down ? "" : "text-amber-700 dark:text-amber-400"} />
      <AlertTitle id={titleId}>
        {t("overview.problemBanner", { module: m.label, state: moduleStateLabel(m.state) })}
      </AlertTitle>
      <div className="col-start-2">
        <Problems problems={m.problems} titleId={titleId} />
      </div>
    </Alert>
  );
}

function StatusSkeleton() {
  return (
    <div role="status" className="flex flex-col gap-4">
      <span className="sr-only">{t("state.loading")}</span>
      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
        {["a", "b", "c", "d"].map((k) => (
          <Skeleton key={k} className="h-24 rounded-xl" />
        ))}
      </div>
      <Skeleton className="h-64 rounded-xl" />
    </div>
  );
}
