import { useQuery } from "@tanstack/react-query";
import {
  Activity,
  Check,
  CircleAlert,
  Clock,
  Copy,
  ExternalLink,
  Eye,
  RotateCw,
  Server,
  ShieldAlert,
  Tag,
} from "lucide-react";
import { type ReactNode, useEffect, useId, useState } from "react";
import type { HostStats, ModuleStatus, Status } from "@/api/gen/dashboard";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";
import { ModeratorsNotice } from "./access";
import { CapUse, useAccess } from "./access-model";
import { useApi } from "./api";
import { formatStarted, formatUptime, gatewayLabel, gatewayTone, moduleTone } from "./format";
import { Dot, ModeBadge, StateBadge, silentLabels, toneText } from "./health";
import { statusKey, statusRefetchMs } from "./query";
import { useSession } from "./session";
import { ErrorState } from "./states";
import { list, type MessageId, t } from "./strings";

/** The overview: GET /api/status, as /status shows it. */
export function OverviewPage() {
  const api = useApi();
  const status = useQuery({
    queryKey: statusKey,
    queryFn: ({ signal }) => api.status(signal),
    refetchInterval: statusRefetchMs,
  });
  const { me } = useSession();
  // The access document, for the empty Moderators notice; a failure shows nothing here.
  const access = useAccess(me.caps.includes(CapUse));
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
  const now = useNow(60_000);
  // An Off module runs nothing: it counts in no total and raises no banner.
  const running = status.modules.filter((m) => m.mode !== "off");
  const shadow = running.filter((m) => m.mode === "shadow");
  const silent = running.filter((m) => m.silent.length > 0);
  const down = running.filter((m) => m.state === "down");
  const ok = running.filter((m) => m.state === "ok").length;
  const degraded = running.filter((m) => m.state === "degraded").length;
  const { latencyMs, state } = status.gateway;
  const { missing, inviteUrl, inServer } = status.permissions;
  const commands = status.commands;
  return (
    <>
      {missing.length > 0 && (
        <InviteBanner
          title={t("overview.missing", { permissions: list(missing) })}
          inviteUrl={inviteUrl}
          action={t("overview.grant")}
        />
      )}
      {commands.pending && (
        <InviteBanner
          title={t("overview.commandsPending")}
          inviteUrl={commands.refused ? inviteUrl : ""}
          action={inServer ? t("overview.grant") : t("setup.add")}
        />
      )}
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
      {silent.map((m, i) => (
        <Alert
          // biome-ignore lint/suspicious/noArrayIndexKey: names can repeat; the list is the server's order and never reorders
          key={`silent-${i}-${m.module}`}
          role="status"
          className="border-amber-500/40 bg-amber-500/10"
        >
          <Eye aria-hidden className="text-amber-700 dark:text-amber-400" />
          <AlertTitle>
            {t("overview.silentBanner", { module: m.module, labels: silentLabels(m.silent) })}
          </AlertTitle>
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
          value={t("overview.modulesOk", { ok, total: running.length })}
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

/** A counter's value; the queue's estimated bytes with one decimal, in KiB under 1 MiB so one
 * small event doesn't read as 0.0 MiB. */
function counterValue(k: keyof HostStats, n: number): number | string {
  if (k !== "queuedBytes") {
    return n;
  }
  const oneDecimal = (v: number) =>
    v.toLocaleString(undefined, { minimumFractionDigits: 1, maximumFractionDigits: 1 });
  const kib = n / 1024;
  if (kib < 1023.95) {
    return t("counter.kib", { value: oneDecimal(kib) });
  }
  return t("counter.mib", { value: oneDecimal(n / 1048576) });
}

/** A module's row: its state (or Off alone), its mode, silent switches, fields and counters. */
function ModuleRow({ module: m }: { readonly module: ModuleStatus }) {
  const tone = moduleTone(m.state);
  const shown = counters.filter(([k]) => m.host[k] !== 0);
  const off = m.mode === "off";
  return (
    <li className="flex flex-col gap-1 py-3 first:pt-0 last:pb-0">
      <div className="flex items-center justify-between gap-3">
        <h3 className={cn("font-medium font-mono text-sm", off && "text-muted-foreground")}>
          {m.module}
        </h3>
        <span className="flex items-center gap-1.5">
          <ModeBadge mode={m.mode} />
          {!off && <StateBadge state={m.state} />}
        </span>
      </div>
      {!off && m.detail !== "" && <p className={cn("text-sm", toneText[tone])}>{m.detail}</p>}
      {!off && m.silent.length > 0 && (
        <p className="text-amber-700 text-xs dark:text-amber-400">{silentLabels(m.silent)}</p>
      )}
      {(m.fields.length > 0 || shown.length > 0) && (
        <p className="flex flex-wrap gap-x-4 gap-y-1 text-muted-foreground text-xs">
          {/* A value may be a long link (the honeypot notice's): it wraps rather than overflow. */}
          {m.fields.map((f, i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: names can repeat; the list is the server's order and never reorders
            <span key={`f-${i}-${f.name}`} className="min-w-0 wrap-anywhere">
              {t("overview.field", { name: f.name, value: f.value })}
            </span>
          ))}
          {shown.map(([k, label]) => (
            <span key={`c-${k}`}>
              {t("overview.field", { name: t(label), value: counterValue(k, m.host[k]) })}
            </span>
          ))}
        </p>
      )}
    </li>
  );
}

interface InviteBannerProps {
  readonly title: string;
  /** The invite link; "" for none (the title alone). */
  readonly inviteUrl: string;
  /** The link's label. */
  readonly action: string;
}

/**
 * A problem the invite link fixes: the action opens it in a new tab, the icon button copies it.
 * Both are named with the banner's title too, so two banners' controls stay apart.
 */
function InviteBanner({ title, inviteUrl, action }: InviteBannerProps) {
  const titleId = useId();
  const linkId = useId();
  return (
    <Alert role="status" className="border-amber-500/40 bg-amber-500/10">
      <ShieldAlert aria-hidden className="text-amber-700 dark:text-amber-400" />
      <AlertTitle id={titleId}>{title}</AlertTitle>
      {inviteUrl !== "" && (
        <div className="col-start-2 mt-2 flex items-center gap-2">
          <Button asChild size="sm">
            <a
              id={linkId}
              href={inviteUrl}
              target="_blank"
              rel="noopener noreferrer"
              aria-labelledby={`${linkId} ${titleId}`}
            >
              {action}
              <ExternalLink aria-hidden data-icon="inline-end" />{" "}
              <span className="sr-only">{t("link.newTab")}</span>
            </a>
          </Button>
          <CopyLinkButton url={inviteUrl} titleId={titleId} />
        </div>
      )}
    </Alert>
  );
}

type CopyState = "idle" | "copied" | "failed";

const copiedShownMs = 2_000;

interface CopyLinkButtonProps {
  readonly url: string;
  /** The banner title's element, part of the button's name. */
  readonly titleId: string;
}

/**
 * Copies url; "Copied" (or "Copy failed") shows next to it for two seconds, in a live region
 * that is the only place the result is said. Absent where the browser has no clipboard (plain
 * http off localhost).
 */
function CopyLinkButton({ url, titleId }: CopyLinkButtonProps) {
  const labelId = useId();
  const [copy, setCopy] = useState<CopyState>("idle");
  useEffect(() => {
    if (copy === "idle") {
      return;
    }
    const id = window.setTimeout(() => setCopy("idle"), copiedShownMs);
    return () => window.clearTimeout(id);
  }, [copy]);
  const clip = navigator.clipboard as Clipboard | undefined;
  if (clip === undefined) {
    return null;
  }
  const onClick = () => {
    clip.writeText(url).then(
      () => setCopy("copied"),
      () => setCopy("failed"),
    );
  };
  return (
    <>
      <Button
        variant="outline"
        size="icon-sm"
        aria-labelledby={`${labelId} ${titleId}`}
        onClick={onClick}
      >
        {copy === "copied" ? <Check aria-hidden /> : <Copy aria-hidden />}
        <span id={labelId} className="sr-only">
          {t("overview.copyLink")}
        </span>
      </Button>
      <span aria-live="polite" className="text-muted-foreground text-xs">
        {copy === "copied"
          ? t("overview.copied")
          : copy === "failed"
            ? t("overview.copyFailed")
            : ""}
      </span>
    </>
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
