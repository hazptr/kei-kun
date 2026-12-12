import { useQuery } from "@tanstack/react-query";
import { Activity, CircleAlert, Clock, Eye, RotateCw, Server, Tag } from "lucide-react";
import { type ReactNode, useEffect, useState } from "react";
import type { HostStats, ModuleStatus, Status } from "@/api/gen/dashboard";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";
import { useApi } from "./api";
import {
  formatStarted,
  formatUptime,
  gatewayLabel,
  gatewayTone,
  moduleStateLabel,
  moduleTone,
  type Tone,
} from "./format";
import { statusKey, statusRefetchMs } from "./query";
import { ErrorState } from "./states";
import { type MessageId, t } from "./strings";

/** The overview: GET /api/status, as /status shows it. */
export function OverviewPage() {
  const api = useApi();
  const status = useQuery({
    queryKey: statusKey,
    queryFn: ({ signal }) => api.status(signal),
    refetchInterval: statusRefetchMs,
  });
  return (
    <div className="mx-auto flex max-w-6xl flex-col gap-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="font-semibold text-2xl">{t("overview.title")}</h1>
        <Button
          variant="outline"
          size="sm"
          disabled={status.isFetching}
          onClick={() => void status.refetch()}
        >
          <RotateCw aria-hidden className={cn(status.isFetching && "animate-spin")} />
          {t("overview.refresh")}
        </Button>
      </div>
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
  const now = useNow(60_000);
  const shadow = status.modules.filter((m) => m.shadow);
  const down = status.modules.filter((m) => m.state === "down");
  const ok = status.modules.filter((m) => m.state === "ok").length;
  const degraded = status.modules.filter((m) => m.state === "degraded").length;
  const { latencyMs, state } = status.gateway;
  return (
    <>
      {shadow.map((m, i) => (
        <Alert
          // biome-ignore lint/suspicious/noArrayIndexKey: names can repeat; the list is the server's order and never reorders
          key={`shadow-${i}-${m.module}`}
          role="status"
          className="border-amber-500/40 bg-amber-500/10"
        >
          <Eye aria-hidden className="text-amber-700 dark:text-amber-400" />
          <AlertTitle>{t("overview.shadowBanner", { module: m.module })}</AlertTitle>
        </Alert>
      ))}
      {down.map((m, i) => (
        <Alert
          // biome-ignore lint/suspicious/noArrayIndexKey: names can repeat; the list is the server's order and never reorders
          key={`down-${i}-${m.module}`}
          role="status"
          variant="destructive"
          className="border-destructive/40"
        >
          <CircleAlert aria-hidden />
          <AlertTitle>{t("overview.downBanner", { module: m.module })}</AlertTitle>
          {m.detail !== "" && <AlertDescription>{m.detail}</AlertDescription>}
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
          value={t("overview.modulesOk", { ok, total: status.modules.length })}
          {...(degraded + down.length > 0
            ? { sub: t("overview.modulesNotOk", { degraded, down: down.length }) }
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

const toneDot: Record<Tone, string> = {
  ok: "bg-emerald-500",
  warn: "bg-amber-500",
  bad: "bg-red-500",
};

// Text -700 on light, -400 on dark; badge tints /10 on light, /15 on dark. Every pair is at
// least 4.5:1 (lowest: amber badge on light, 4.67:1).
const toneBadge: Record<Tone, string> = {
  ok: "bg-emerald-500/10 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-400",
  warn: "bg-amber-500/10 text-amber-700 dark:bg-amber-500/15 dark:text-amber-400",
  bad: "bg-red-500/10 text-red-700 dark:bg-red-500/15 dark:text-red-400",
};

const toneText: Record<Tone, string> = {
  ok: "text-muted-foreground",
  warn: "text-amber-700 dark:text-amber-400",
  bad: "text-red-700 dark:text-red-400",
};

function Dot({ tone }: { readonly tone: Tone }) {
  return <span aria-hidden className={cn("inline-block size-2 rounded-full", toneDot[tone])} />;
}

const counters: readonly (readonly [keyof HostStats, MessageId])[] = [
  ["handled", "counter.handled"],
  ["errors", "counter.errors"],
  ["panics", "counter.panics"],
  ["queued", "counter.queued"],
  ["dropped", "counter.dropped"],
  ["discarded", "counter.discarded"],
  ["jobRestarts", "counter.jobRestarts"],
];

function ModuleRow({ module: m }: { readonly module: ModuleStatus }) {
  const tone = moduleTone(m.state);
  const shown = counters.filter(([k]) => m.host[k] !== 0);
  return (
    <li className="flex flex-col gap-1 py-3 first:pt-0 last:pb-0">
      <div className="flex items-center justify-between gap-3">
        <h3 className="font-medium font-mono text-sm">{m.module}</h3>
        <Badge className={cn("gap-1.5", toneBadge[tone])}>
          <Dot tone={tone} />
          {moduleStateLabel(m.state)}
        </Badge>
      </div>
      {m.detail !== "" && <p className={cn("text-sm", toneText[tone])}>{m.detail}</p>}
      {(m.fields.length > 0 || shown.length > 0) && (
        <p className="flex flex-wrap gap-x-4 gap-y-1 text-muted-foreground text-xs">
          {m.fields.map((f, i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: names can repeat; the list is the server's order and never reorders
            <span key={`f-${i}-${f.name}`}>
              {t("overview.field", { name: f.name, value: f.value })}
            </span>
          ))}
          {shown.map(([k, label]) => (
            <span key={`c-${k}`}>{t("overview.field", { name: t(label), value: m.host[k] })}</span>
          ))}
        </p>
      )}
    </li>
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

/** The current time, updated every `ms`. */
function useNow(ms: number): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), ms);
    return () => window.clearInterval(id);
  }, [ms]);
  return now;
}
