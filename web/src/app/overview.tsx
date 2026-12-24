import { useQuery } from "@tanstack/react-query";
import { CircleAlert, CircleCheck, RotateCw, TriangleAlert } from "lucide-react";
import { type ReactNode, type RefObject, useEffect, useId, useRef, useState } from "react";
import { Link } from "react-router";
import { CapHealth, type ModuleStatus, type Status } from "@/api/gen/dashboard";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { useIsMobile } from "@/hooks/use-mobile";
import { cn } from "@/lib/utils";
import { CapUse, moderatorsEmpty, useAccess } from "./access-model";
import { ApiError, CodeNetwork, useApi } from "./api";
import { useNow } from "./clock";
import { formatStarted, formatUptime, gatewayLabel, gatewayTone, moduleTone } from "./format";
import { Dot, StateBadge } from "./health";
import { FeaturesCard, ServicesCard, toggleId } from "./overview-modules";
import { Fixes, ProblemList } from "./problems";
import { pollMs, statusKey } from "./query";
import { useSession } from "./session";
import { ErrorState, errorText } from "./states";
import { Steady } from "./steady";
import { relativeTime, t } from "./strings";

/** How long GET /api/status may take before it counts as failed: just over the server's own limit,
 * so that a slow answer still arrives. */
export const statusTimeoutMs = 16_000;

/** The overview (ADR 0006): whether anything needs someone, then every module of GET /api/status. */
export function OverviewPage() {
  const { me } = useSession();
  // The access document, for the empty Moderators group; a failure shows nothing here.
  const access = useAccess(me.caps.includes(CapUse));
  const noModerators = access.data !== undefined && moderatorsEmpty(access.data);
  if (!me.caps.includes(CapHealth)) {
    return (
      <div className="mx-auto flex max-w-6xl flex-col gap-4 md:gap-6">
        <h1 className="font-semibold text-2xl">{t("overview.title")}</h1>
        {noModerators && <Verdict rows={[moderatorsRow()]} />}
        <p className="text-muted-foreground text-sm">{t("overview.noHealth")}</p>
      </div>
    );
  }
  return <Health noModerators={noModerators} />;
}

function Health({ noModerators }: { readonly noModerators: boolean }) {
  const api = useApi();
  const now = useNow();
  const status = useQuery({
    queryKey: statusKey,
    queryFn: async ({ signal }) => {
      const timeout = AbortSignal.timeout(statusTimeoutMs);
      try {
        return await api.status(AbortSignal.any([signal, timeout]));
      } catch (err) {
        throw timeout.aborted
          ? new ApiError(0, { code: CodeNetwork, message: "", fields: [] })
          : err;
      }
    },
  });
  if (status.data === undefined) {
    return (
      <div className="mx-auto flex max-w-6xl flex-col gap-4 md:gap-6">
        <h1 className="font-semibold text-2xl">{t("overview.title")}</h1>
        {status.isPending && status.fetchStatus !== "paused" ? (
          <StatusSkeleton />
        ) : (
          <ErrorState
            error={status.error ?? undefined}
            onRetry={() => void status.refetch({ cancelRefetch: true })}
          />
        )}
      </div>
    );
  }
  // An old answer says nothing about now, whether the next one is on its way or not: the browser is
  // offline, the tab was hidden or no longer polls (a new version of the app), or the bot hangs.
  const stopped = status.fetchStatus === "paused" || now - status.dataUpdatedAt > 3 * pollMs;
  const lost: Lost | undefined =
    status.isError || stopped
      ? {
          text: status.isError ? errorText(status.error, false) : t("overview.notUpdating"),
          requestId: status.error instanceof ApiError ? status.error.requestId : undefined,
          at: status.dataUpdatedAt,
          retry: () => void status.refetch(),
        }
      : undefined;
  return <StatusView status={status.data} lost={lost} noModerators={noModerators} />;
}

/** Why the page no longer follows the bot, and when it last did. */
interface Lost {
  readonly text: string;
  /** Of the failed request; new with each poll, so it stays out of the announced text. */
  readonly requestId: string | undefined;
  readonly at: number;
  readonly retry: () => void;
}

interface StatusViewProps {
  readonly status: Status;
  readonly lost: Lost | undefined;
  readonly noModerators: boolean;
}

function StatusView({ status, lost, noModerators }: StatusViewProps) {
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set());
  const [servicesOpen, setServicesOpen] = useState(!useIsMobile());
  // The module whose details a problem's button asked for, until they are in view.
  const [target, setTarget] = useState<string | null>(null);
  const verdict = useRef<HTMLHeadingElement>(null);
  const now = useNow();

  useEffect(() => {
    if (target !== null) {
      const toggle = document.getElementById(toggleId(target));
      toggle?.focus({ preventScroll: true });
      toggle?.closest("li")?.scrollIntoView?.({ block: "start" });
      setTarget(null);
    }
  }, [target]);

  const toggle = (module: string) =>
    setOpen((was) => {
      const next = new Set(was);
      if (!next.delete(module)) {
        next.add(module);
      }
      return next;
    });
  const details = (m: ModuleStatus) => {
    setOpen((was) => new Set(was).add(m.module));
    if (m.mode === "") {
      setServicesOpen(true);
    }
    setTarget(m.module);
  };

  const features = status.modules.filter((m) => m.mode !== "");
  const services = status.modules.filter((m) => m.mode === "");
  const { state, latencyMs } = status.gateway;
  const dim = lost !== undefined && "opacity-60";
  return (
    <Steady home={verdict} className="mx-auto flex max-w-6xl flex-col gap-4 md:gap-6">
      <div className="flex flex-col gap-1 md:flex-row md:items-baseline md:justify-between">
        <h1 className="font-semibold text-2xl">{t("overview.title")}</h1>
        <div
          className={cn(
            "flex flex-wrap items-center gap-x-4 text-muted-foreground text-sm tabular-nums",
            dim,
          )}
        >
          <span className="flex items-center gap-1.5">
            <Dot tone={gatewayTone(state)} />
            <Fact
              label={t("overview.gateway")}
              value={
                state === "Ready" && latencyMs > 0
                  ? t("overview.latency", { ms: latencyMs })
                  : gatewayLabel(state)
              }
            />
          </span>
          <span title={formatStarted(status.startedAt)}>
            <Fact
              label={t("overview.up")}
              value={formatUptime(status.startedAt, lost?.at ?? now)}
            />
          </span>
          <Fact label={t("overview.version")} value={status.version} />
        </div>
      </div>
      <Verdict rows={verdictRows(status, noModerators, details)} lost={lost} headRef={verdict} />
      <div
        className={cn(
          "grid items-start gap-4 md:gap-6 lg:grid-cols-[minmax(0,5fr)_minmax(0,3fr)]",
          dim,
        )}
      >
        <FeaturesCard modules={features} open={open} onToggle={toggle} />
        {services.length > 0 && (
          <ServicesCard
            modules={services}
            open={open}
            onToggle={toggle}
            shown={servicesOpen}
            onShown={setServicesOpen}
          />
        )}
      </div>
    </Steady>
  );
}

function Fact({ label, value }: { readonly label: string; readonly value: string }) {
  return (
    <span className="wrap-anywhere">
      {label} <span className="font-medium text-foreground">{value}</span>
    </span>
  );
}

/** What needs someone: a module that isn't OK, or the page's own. */
interface VerdictRow {
  readonly key: string;
  readonly label: string;
  /** "degraded" or "down"; "" for what no health covers: no badge. */
  readonly state: string;
  readonly problems: ModuleStatus["problems"];
  /** Shown where the viewer has no fix. */
  readonly otherwise?: ReactNode;
}

const said = (state: string, text: string): ModuleStatus["problems"] => [
  { state, subject: null, text, retry: null, fix: null, part: "" },
];

/** The notice for a Moderators group without roles (ADR 0018 §13). */
const moderatorsRow = (): VerdictRow => ({
  key: " moderators",
  label: t("access.title"),
  state: "",
  problems: said("degraded", t("access.moderatorsEmpty")),
  otherwise: (
    <Button asChild variant="outline" size="sm">
      <Link to="/access">{t("access.openAccess")}</Link>
    </Button>
  ),
});

/** Down first, then what an invite link fixes, then the rest, each in the report's order. */
function rank(row: VerdictRow): number {
  if (row.state === "down") {
    return 0;
  }
  return row.problems.some((p) => p.fix !== null && p.fix.invite !== "") ? 1 : 2;
}

/** The rows of what needs someone; a module that is Off runs nothing and has none. */
function verdictRows(
  { gateway, modules }: Status,
  noModerators: boolean,
  onDetails: (m: ModuleStatus) => void,
): VerdictRow[] {
  const rows: VerdictRow[] = [];
  if (gateway.state !== "Ready") {
    const state = gatewayTone(gateway.state) === "bad" ? "down" : "degraded";
    rows.push({
      key: " gateway",
      label: t("overview.gateway"),
      state,
      problems: said(state, gatewayLabel(gateway.state)),
    });
  }
  for (const m of modules) {
    if (m.mode !== "off" && m.state !== "ok") {
      rows.push({
        key: m.module,
        label: m.label,
        state: m.state,
        problems: m.problems,
        otherwise: (
          <Button variant="outline" size="sm" onClick={() => onDetails(m)}>
            {t("overview.details")} <span className="sr-only">{m.label}</span>
          </Button>
        ),
      });
    }
  }
  if (noModerators) {
    rows.push(moderatorsRow());
  }
  return rows.sort((a, b) => rank(a) - rank(b));
}

interface VerdictProps {
  readonly rows: readonly VerdictRow[];
  readonly lost?: Lost | undefined;
  readonly headRef?: RefObject<HTMLHeadingElement | null>;
}

const cardTone = {
  ok: "",
  warn: "ring-amber-500/40",
  bad: "ring-red-500/40",
} as const;
const headTone = {
  ok: "",
  warn: "bg-amber-500/10",
  bad: "bg-red-500/10",
} as const;

/** The page's answer, of the same height whatever it is: why the page no longer knows, All OK, or
 * what is wrong and where to fix it. */
function Verdict({ rows, lost, headRef }: VerdictProps) {
  const now = useNow();
  const down = lost !== undefined || rows.some((r) => r.state === "down");
  const tone = down ? "bad" : rows.length > 0 ? "warn" : "ok";
  const count = rows.reduce((n, r) => n + r.problems.length, 0);
  const text =
    lost?.text ??
    (count === 0
      ? t("overview.allOk")
      : count === 1
        ? t("overview.problem")
        : t("overview.problems", { count }));
  return (
    <Card className={cn("gap-0 py-0", cardTone[tone])}>
      <div
        className={cn(
          "flex min-h-14 items-center gap-3 px-4 py-1.5",
          headTone[tone],
          rows.length > 0 && "border-b",
        )}
      >
        {lost !== undefined ? (
          <CircleAlert aria-hidden className="size-5 shrink-0 text-red-600 dark:text-red-400" />
        ) : (
          count === 0 && (
            <CircleCheck
              aria-hidden
              className="size-5 shrink-0 text-emerald-600 dark:text-emerald-400"
            />
          )
        )}
        <div className="flex min-w-0 flex-1 flex-col">
          <h2
            ref={headRef}
            tabIndex={-1}
            className="wrap-anywhere font-medium text-base leading-6 outline-none"
          >
            <span role="status">{text}</span>
          </h2>
          {lost !== undefined && (
            <p
              className="text-muted-foreground text-xs"
              title={formatStarted(new Date(lost.at).toISOString())}
            >
              {t("overview.lastUpdate", {
                when: relativeTime(new Date(lost.at).toISOString(), now),
              })}
              {lost.requestId !== undefined && (
                <> · {t("overview.requestId", { id: lost.requestId })}</>
              )}
            </p>
          )}
        </div>
        {lost !== undefined && (
          <Button variant="outline" size="sm" onClick={lost.retry}>
            <RotateCw aria-hidden />
            {t("state.retry")}
          </Button>
        )}
      </div>
      {rows.length > 0 && (
        <ul
          aria-label={t("overview.problemList")}
          className={cn("divide-y", lost !== undefined && "opacity-60")}
        >
          {rows.map((r) => (
            <ProblemRow key={r.key} row={r} />
          ))}
        </ul>
      )}
    </Card>
  );
}

function ProblemRow({ row: r }: { readonly row: VerdictRow }) {
  const titleId = useId();
  const down = moduleTone(r.state) === "bad" && r.state !== "";
  const Icon = down ? CircleAlert : TriangleAlert;
  return (
    <li className="flex gap-3 px-4 py-3">
      <Icon
        aria-hidden
        className={cn(
          "mt-0.5 size-5 shrink-0",
          down ? "text-red-600 dark:text-red-400" : "text-amber-600 dark:text-amber-400",
        )}
      />
      <div className="flex min-w-0 flex-1 flex-col gap-2 md:flex-row md:items-center md:justify-between">
        <div className="flex min-w-0 flex-col gap-0.5">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
            <h3 id={titleId} className="font-medium text-sm">
              {r.label}
            </h3>
            {r.state !== "" && <StateBadge state={r.state} />}
          </div>
          <ProblemList problems={r.problems} />
        </div>
        <div className="shrink-0 empty:hidden">
          <Fixes problems={r.problems} titleId={titleId} otherwise={r.otherwise} />
        </div>
      </div>
    </li>
  );
}

function StatusSkeleton() {
  return (
    <div role="status" className="flex flex-col gap-4 md:gap-6">
      <span className="sr-only">{t("state.loading")}</span>
      <Skeleton className="h-14 rounded-xl" />
      <div className="grid items-start gap-4 md:gap-6 lg:grid-cols-[minmax(0,5fr)_minmax(0,3fr)]">
        <Skeleton className="h-96 rounded-xl" />
        <Skeleton className="h-14 rounded-xl lg:h-96" />
      </div>
    </div>
  );
}
