import { ChevronDown, Puzzle } from "lucide-react";
import { type ReactNode, useId } from "react";
import { Link } from "react-router";
import type {
  HealthFigure,
  HealthGroup,
  HealthQueue,
  HostStats,
  ModuleStatus,
} from "@/api/gen/dashboard";
import { Card } from "@/components/ui/card";
import { cn } from "@/lib/utils";
import { modeOff, modeOn, type useFeaturePages, useSettingsPage } from "./features";
import { moduleStateLabel } from "./format";
import { ModeBadge, modeLabel, StateBadge, silentLabels } from "./health";
import { useFeatureModule, Waiting, waits } from "./modes";
import { ProblemList, useSettings, Value } from "./problems";
import { ShadowLogLink } from "./shadow-log";
import { type MessageId, t } from "./strings";

/** The element ID of a module's details button. */
export const toggleId = (module: string) => `details-of-${module}`;

interface ModulesProps {
  readonly modules: readonly ModuleStatus[];
  /** The modules whose details are open. */
  readonly open: ReadonlySet<string>;
  readonly onToggle: (module: string) => void;
}

/** The feature modules, whatever their state, in the modules group's order. */
export function FeaturesCard({
  modules,
  pages,
  open,
  onToggle,
}: ModulesProps & { readonly pages: ReturnType<typeof useFeaturePages> }) {
  return (
    <Card className="gap-0 py-0">
      <h2 className="border-b px-4 py-3 font-medium text-base">{t("overview.features")}</h2>
      {modules.length === 0 ? (
        <p className="px-4 py-3 text-muted-foreground text-sm">{t("overview.noModules")}</p>
      ) : (
        <ul aria-label={t("overview.features")} className="divide-y">
          {modules.map((m) => {
            const page = pages.find((p) => p.feature.name === m.module);
            const Icon = page?.section.icon ?? Puzzle;
            return (
              <Row
                key={m.module}
                module={m}
                page={page === undefined ? undefined : `/m/${m.module}`}
                icon={<Icon aria-hidden className="size-4" />}
                open={open.has(m.module)}
                onToggle={() => onToggle(m.module)}
              />
            );
          })}
        </ul>
      )}
    </Card>
  );
}

interface ServicesProps extends ModulesProps {
  readonly shown: boolean;
  readonly onShown: (shown: boolean) => void;
}

/** The core services: one line until opened. */
export function ServicesCard({ modules, open, onToggle, shown, onShown }: ServicesProps) {
  const id = useId();
  const settings = useSettings();
  const groupPage = useSettingsPage();
  const ok = modules.filter((m) => m.state === "ok").length;
  return (
    <Card className="gap-0 py-0">
      <h2 className={cn(shown && "border-b")}>
        <button
          type="button"
          aria-expanded={shown}
          aria-controls={id}
          onClick={() => onShown(!shown)}
          className={cn(
            "flex w-full items-center gap-2 rounded-t-xl px-4 py-3 text-left font-medium text-base hover:bg-muted/50",
            focusRing,
          )}
        >
          <span className="flex-1">{t("overview.services")}</span>{" "}
          <span className="font-normal text-muted-foreground text-sm tabular-nums">
            {t("overview.servicesOk", { ok, total: modules.length })}
          </span>
          <Chevron open={shown} />
        </button>
      </h2>
      <ul id={id} hidden={!shown} aria-label={t("overview.services")} className="divide-y">
        {modules.map((m) => (
          <Row
            key={m.module}
            module={m}
            page={settings && m.group !== "" ? groupPage(m.group) : undefined}
            open={open.has(m.module)}
            onToggle={() => onToggle(m.module)}
          />
        ))}
      </ul>
    </Card>
  );
}

const focusRing =
  "outline-none focus-visible:ring-3 focus-visible:ring-ring/50 focus-visible:ring-inset";

function Chevron({ open }: { readonly open: boolean }) {
  return (
    <ChevronDown
      aria-hidden
      className={cn("size-4 shrink-0 text-muted-foreground", open && "rotate-180")}
    />
  );
}

interface RowProps {
  readonly module: ModuleStatus;
  /** Where the row leads; undefined: nowhere the viewer can go. */
  readonly page: string | undefined;
  /** A feature's; a service has none and is a line. */
  readonly icon?: ReactNode;
  readonly open: boolean;
  readonly onToggle: () => void;
}

/** A module: its name, mode, state when it isn't OK, silent switches and headline figures; the
 * whole row leads to its page, a button on the right opens the details. */
function Row({ module: m, page, icon, open, onToggle }: RowProps) {
  const nameId = useId();
  const labelId = useId();
  const panelId = useId();
  const off = m.mode === modeOff;
  const compact = icon === undefined;
  const figures = off ? [] : headlines(m);
  const details = hasDetails(m);
  const name = cn(
    "wrap-anywhere text-sm",
    compact ? "font-normal" : "font-medium",
    off && "text-muted-foreground",
  );
  const line = figures.length > 0 && (
    <span
      className={cn(
        "flex flex-wrap gap-x-3 text-muted-foreground text-xs",
        compact && "ml-auto justify-end",
      )}
    >
      {figures.map((f, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: labels can repeat; the list is the server's order
        <span key={i} className="wrap-anywhere">
          {f.label}{" "}
          <span className="font-medium text-foreground tabular-nums">
            {/* No link here: the row is one. */}
            <Value value={{ ...f.value, url: "" }} />
          </span>
        </span>
      ))}
    </span>
  );
  return (
    <li className="scroll-mt-4">
      <div className="flex items-stretch hover:bg-muted/30">
        <div
          className={cn(
            "group/row relative flex min-w-0 flex-1 items-center gap-3 pl-4",
            compact ? "min-h-11 flex-wrap gap-y-0 py-2" : "min-h-14 py-2.5",
          )}
        >
          {!compact && (
            <span
              className={cn(
                "flex size-8 shrink-0 items-center justify-center rounded-lg bg-muted",
                off ? "text-muted-foreground/60" : "text-muted-foreground",
              )}
            >
              {icon}
            </span>
          )}
          <div className={cn("flex min-w-0 flex-col gap-0.5", !compact && "flex-1")}>
            <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
              <h3 id={nameId} className={name}>
                {page === undefined ? (
                  m.label
                ) : (
                  <Link
                    to={page}
                    className="outline-none after:absolute after:inset-0 focus-visible:after:ring-3 focus-visible:after:ring-ring/50 focus-visible:after:ring-inset group-hover/row:underline group-hover/row:underline-offset-4"
                  >
                    {m.label}
                  </Link>
                )}
              </h3>
              <ModeBadge mode={m.mode} />
              {!compact && <AfterRestart module={m} />}
              <ShadowLogLink
                module={m.module}
                label={m.label}
                mode={m.mode}
                silent={m.silent}
                className="-my-2 relative z-10 py-2"
              />
              {!off &&
                (m.state === "ok" ? (
                  <span className="sr-only">{moduleStateLabel(m.state)}</span>
                ) : (
                  <StateBadge state={m.state} />
                ))}
            </div>
            {!off && m.silent.length > 0 && (
              <p className="text-amber-700 text-xs dark:text-amber-400">{silentLabels(m.silent)}</p>
            )}
            {!compact && line}
          </div>
          {compact && line}
        </div>
        {details ? (
          <button
            type="button"
            id={toggleId(m.module)}
            aria-expanded={open}
            aria-controls={panelId}
            aria-labelledby={`${labelId} ${nameId}`}
            onClick={onToggle}
            className={cn(
              "flex w-12 shrink-0 items-center justify-center hover:bg-muted",
              focusRing,
            )}
          >
            <span id={labelId} className="sr-only">
              {t("overview.details")}
            </span>
            <Chevron open={open} />
          </button>
        ) : (
          <span className="w-12 shrink-0" />
        )}
      </div>
      {details && open && (
        <div id={panelId} className="@container border-t bg-muted/30 px-4 py-4">
          <Details module={m} />
        </div>
      )}
    </li>
  );
}

/** The mode a restart brings the feature, beside the one it runs in. */
function AfterRestart({ module: m }: { readonly module: ModuleStatus }) {
  const saved = useFeatureModule(m.module);
  return saved === undefined || !waits(saved) ? null : (
    <>
      {m.mode === modeOn && (
        <span className="text-muted-foreground text-xs">{modeLabel(m.mode)}</span>
      )}
      <Waiting mode={saved.stored} />
    </>
  );
}

const number = (n: number): HealthFigure["value"] => ({ text: n.toLocaleString() });

const sum = (m: ModuleStatus, k: "dropped" | "failed") => m.queues.reduce((n, q) => n + q[k], 0);

/** What the row shows: the module's headline figures, then what its queues lost. */
function headlines(m: ModuleStatus): HealthFigure[] {
  const lost = [
    { label: t("counter.dropped"), n: sum(m, "dropped") },
    { label: t("counter.failed"), n: sum(m, "failed") },
  ].filter(({ n }) => n > 0);
  return [
    ...m.groups.flatMap((g) => g.figures.filter((f) => f.headline)),
    ...lost.map(({ label, n }) => ({ label, value: number(n), headline: true, technical: false })),
  ];
}

/** A group's lines: no headline the row already says in full, and no technical figure. */
function lines(g: HealthGroup): HealthFigure[] {
  return g.figures.filter(
    ({ headline, technical, value: v }) =>
      (!headline && !technical) || (v.url !== undefined && v.url !== "") || v.of !== undefined,
  );
}

const shownGroup = (g: HealthGroup) => g.state !== "ok" || lines(g).length > 0;

const hostCounters: readonly (readonly [keyof HostStats, MessageId])[] = [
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

/** What nobody can act on (ADR 0032 §4): the module's technical figures, then what the host
 * counted, above zero only. */
function technical({ groups, host }: ModuleStatus): HealthFigure[] {
  return [
    ...groups.flatMap((g) => g.figures.filter((f) => f.technical)),
    ...hostCounters
      .filter(([k]) => host[k] > 0)
      .map(([k, label]) => ({
        label: t(label),
        value: k === "queuedBytes" ? { text: sizeText(host[k]) } : number(host[k]),
        headline: false,
        technical: true,
      })),
  ];
}

/** Whether the details say more than the row; an Off module has none. */
function hasDetails(m: ModuleStatus): boolean {
  return (
    m.mode !== modeOff &&
    (m.problems.length > 0 ||
      m.queues.length > 0 ||
      m.groups.some(shownGroup) ||
      technical(m).length > 0)
  );
}

/** A module's problems, then its figures beside its queues: each keeps its column whatever comes and
 * goes in the other. What nobody can act on is folded away under them. */
function Details({ module: m }: { readonly module: ModuleStatus }) {
  const groups = m.groups.filter(shownGroup);
  const folded = technical(m);
  const figures = groups.length > 0 && (
    <div className="flex min-w-0 flex-col gap-4">
      {groups.map((g, i) => (
        <Block
          // biome-ignore lint/suspicious/noArrayIndexKey: titles can repeat; the list is the server's order
          key={i}
          title={g.title === null ? undefined : <Value value={g.title} />}
          badge={g.state !== "ok" && <StateBadge state={g.state} />}
        >
          <Lines figures={lines(g)} />
        </Block>
      ))}
    </div>
  );
  const activity = m.queues.length > 0 && (
    <div className="flex min-w-0 flex-col gap-4">
      <Block title={t(m.queues.length === 1 ? "overview.queue" : "overview.queues")}>
        {m.queues.map((q, i) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: labels can repeat; the list is the server's order
          <Queue key={i} queue={q} />
        ))}
      </Block>
    </div>
  );
  return (
    <div className="flex flex-col gap-4">
      {m.problems.length > 0 && <ProblemList problems={m.problems} />}
      {(figures !== false || activity !== false) && (
        <div
          className={cn(
            "grid gap-x-8 gap-y-4",
            figures !== false && activity !== false && "@md:grid-cols-2",
          )}
        >
          {figures}
          {activity}
        </div>
      )}
      {folded.length > 0 && (
        <details>
          <summary className="min-h-6 cursor-pointer pointer-coarse:py-3.5 text-muted-foreground text-xs">
            {t("overview.technical")}
          </summary>
          <div className="max-w-sm pt-1.5">
            <Lines figures={folded} />
          </div>
        </details>
      )}
    </div>
  );
}

interface BlockProps {
  readonly title?: ReactNode;
  readonly badge?: ReactNode;
  readonly children: ReactNode;
}

function Block({ title, badge, children }: BlockProps) {
  return (
    <section>
      {title !== undefined && (
        <h4 className="mb-1 flex min-h-6 items-center justify-between gap-2 border-b pb-1 font-medium text-xs">
          <span className="min-w-0 wrap-anywhere">{title}</span>
          {badge}
        </h4>
      )}
      {children}
    </section>
  );
}

function Lines({ figures }: { readonly figures: readonly HealthFigure[] }) {
  return (
    <dl className="text-sm">
      {figures.map((f, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: labels can repeat; the list is the server's order
        <Line key={i} label={f.label}>
          {f.value.n !== undefined && f.value.of !== undefined && (
            <Bar n={f.value.n} of={f.value.of} />
          )}
          <span className="min-w-0 wrap-anywhere">
            <Value value={f.value} />
          </span>
        </Line>
      ))}
    </dl>
  );
}

function Line({ label, children }: { readonly label: string; readonly children: ReactNode }) {
  return (
    <div className="flex items-start justify-between gap-4 py-0.5">
      <dt className="wrap-anywhere text-muted-foreground">{label}</dt>
      <dd className="flex min-w-0 items-center gap-2 text-right tabular-nums">{children}</dd>
    </div>
  );
}

interface BarProps {
  readonly n: number;
  readonly of: number;
  readonly className?: string;
}

/** How much of a whole, beside the numbers. */
function Bar({ n, of, className = "bg-foreground/60" }: BarProps) {
  const part = of > 0 ? Math.min(1, Math.max(0, n / of)) : 0;
  return (
    <span aria-hidden className="h-1.5 w-16 shrink-0 overflow-hidden rounded-full bg-foreground/10">
      <span
        className={cn("block h-full rounded-full", className)}
        style={{ width: `${100 * part}%` }}
      />
    </span>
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
  return (
    <dl className="text-sm">
      <Line label={q.label}>
        {q.waiting === 0 ? (
          <span className="text-muted-foreground">{t("queue.idle")}</span>
        ) : q.max === 0 ? (
          q.waiting.toLocaleString()
        ) : (
          <>
            <Bar n={q.waiting} of={q.max} className="bg-amber-500" />
            {t("queue.waiting", { count: q.waiting, max: q.max })}
          </>
        )}
      </Line>
      {q.oldestAt !== null && (
        <Line label={t("queue.oldest")}>
          <Value value={{ text: "", at: q.oldestAt }} />
        </Line>
      )}
      {q.bytes > 0 && <Line label={t("queue.size")}>{sizeText(q.bytes)}</Line>}
      {queueCounters.map(
        ([k, label]) =>
          q[k] > 0 && (
            <Line key={k} label={t(label)}>
              {q[k].toLocaleString()}
            </Line>
          ),
      )}
    </dl>
  );
}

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
