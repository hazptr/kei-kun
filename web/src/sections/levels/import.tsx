import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  CircleAlert,
  CircleCheck,
  FileUp,
  LoaderCircle,
  RefreshCw,
  TriangleAlert,
  Upload,
} from "lucide-react";
import { type ReactNode, useId, useState } from "react";
import { Link } from "react-router";
import {
  type ImportProblem,
  type ImportReport,
  type ImportState,
  MapLevels,
  MapRaw,
  ProblemCurve,
  ProblemGuild,
  ProblemImported,
  ProblemIncomplete,
  SyncsFeatureOff,
  SyncsOff,
} from "@/api/gen/levels";
import { useApi } from "@/app/api";
import { useNow } from "@/app/clock";
import { pollEvery, sessionPollMs } from "@/app/query";
import { useSession } from "@/app/session";
import { type MessageId, relativeTime, t } from "@/app/strings";
import { Problem } from "@/components/form";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { cn } from "@/lib/utils";
import {
  capRewards,
  compareReward,
  defaultChoices,
  type ImportChoices,
  importBody,
  importDryRunPath,
  importKey,
  importPath,
  importPollMs,
  maxImportMiB,
  type RewardCompare,
  rewardsDiffer,
  rewardsPage,
  roleColor,
  tooLarge,
} from "./model";
import { ResyncButton } from "./resync";

// The Import page (ADR 0015 §12): Amari's leaderboard export uploaded to the dry run, its report,
// then the import of the same file with the same choices, asked first. Changing the file or a
// choice drops the report, so the import always follows a dry run of what it sends. The last
// import and what is still to do after it are the server's to say (ADR 0032 §5), so they are there
// after leaving the page too. The cutover steps link the pages each needs.

const linkClass =
  "underline decoration-muted-foreground/50 underline-offset-4 hover:text-foreground hover:decoration-foreground";

/** /m/levels/import (levels.import). */
export function ImportPage() {
  return (
    <div className="flex flex-col gap-6">
      <ImportForm />
      <Cutover />
    </div>
  );
}

/** §12's cutover, in order, each step linking where it is done. */
function Cutover() {
  const id = useId();
  const steps: readonly { readonly text: MessageId; readonly links: ReactNode }[] = [
    {
      text: "levels.import.step.rewards",
      links: <StepLink to={rewardsPage} text="levels.rewards" />,
    },
    {
      text: "levels.import.step.on",
      links: <StepLink to={rewardsPage} text="levels.rewards" />,
    },
    { text: "levels.import.step.stop", links: null },
    { text: "levels.import.step.import", links: null },
    { text: "levels.import.step.reconcile", links: null },
    {
      text: "levels.import.step.resync",
      links: <StepLink to={rewardsPage} text="levels.rewards" />,
    },
  ];
  return (
    <section aria-labelledby={id} className="flex flex-col gap-3 rounded-lg border p-4">
      <h2 id={id} className="font-medium text-sm">
        {t("levels.import.cutover")}
      </h2>
      <ol className="flex list-decimal flex-col gap-1.5 pl-5 text-sm">
        {steps.map((s) => (
          <li key={s.text}>
            <span className="flex flex-wrap items-center gap-x-3">
              <span>{t(s.text)}</span>
              <span className="flex gap-x-3 text-muted-foreground">{s.links}</span>
            </span>
          </li>
        ))}
      </ol>
    </section>
  );
}

function StepLink({ to, text }: { readonly to: string; readonly text: MessageId }) {
  return (
    <Link to={to} className={linkClass}>
      {t(text)}
    </Link>
  );
}

/** The file and the choices, Dry run, then Import with its confirmation, and the report. */
function ImportForm() {
  const api = useApi();
  const client = useQueryClient();
  const id = useId();
  const [file, setFile] = useState<File | undefined>();
  const [choices, setChoices] = useState<ImportChoices>(defaultChoices);
  const [confirming, setConfirming] = useState(false);
  const dry = useMutation({
    mutationFn: (v: { file: File; choices: ImportChoices }) =>
      api.send<ImportReport>("POST", importDryRunPath, importBody(v.file, v.choices)),
  });
  const run = useMutation({
    mutationFn: (v: { file: File; choices: ImportChoices }) =>
      api.send<ImportReport>("POST", importPath, importBody(v.file, v.choices)),
    onSettled: () => client.invalidateQueries({ queryKey: importKey }),
  });
  const reset = () => {
    dry.reset();
    run.reset();
  };
  const choose = (c: Partial<ImportChoices>) => {
    setChoices((old) => ({ ...old, ...c }));
    reset();
  };
  const large = file !== undefined && tooLarge(file);
  const busy = dry.isPending || run.isPending;
  const ready = file !== undefined && !large && !busy;
  const canImport = ready && dry.isSuccess && dry.data.refusals.length === 0 && !run.isSuccess;
  const report = run.data ?? dry.data;
  return (
    <>
      <form
        aria-labelledby={`${id}-title`}
        className="flex flex-col gap-4 rounded-lg border p-4"
        onSubmit={(e) => {
          e.preventDefault();
          if (ready) {
            run.reset();
            dry.mutate({ file, choices });
          }
        }}
      >
        <h2 id={`${id}-title`} className="font-medium text-sm">
          {t("levels.import.form")}
        </h2>
        <div className="flex flex-wrap items-end gap-4">
          <div className="flex min-w-64 flex-1 flex-col gap-1.5">
            <label htmlFor={`${id}-file`} className="text-muted-foreground text-xs">
              {t("levels.import.file")}
            </label>
            <Input
              id={`${id}-file`}
              type="file"
              accept="application/json,.json"
              aria-invalid={large}
              aria-describedby={large ? `${id}-large` : undefined}
              onChange={(e) => {
                setFile(e.target.files?.[0]);
                reset();
              }}
            />
          </div>
          <div className="flex w-40 flex-col gap-1.5">
            <label htmlFor={`${id}-map`} className="text-muted-foreground text-xs">
              {t("levels.import.map")}
            </label>
            <NativeSelect
              id={`${id}-map`}
              className="w-full"
              value={choices.map}
              onChange={(e) => choose({ map: e.target.value })}
            >
              <NativeSelectOption value={MapLevels}>
                {t("levels.import.map.levels")}
              </NativeSelectOption>
              <NativeSelectOption value={MapRaw}>{t("levels.import.map.raw")}</NativeSelectOption>
            </NativeSelect>
          </div>
        </div>
        {large && (
          <p id={`${id}-large`} className="text-destructive text-xs">
            {t("levels.import.tooLarge", { max: maxImportMiB })}
          </p>
        )}
        <div className="flex flex-wrap gap-x-6 gap-y-2">
          <Flag
            id={`${id}-replace`}
            label="levels.import.replace"
            value={choices.replace}
            onChange={(v) => choose({ replace: v })}
          />
          <Flag
            id={`${id}-incomplete`}
            label="levels.import.allowIncomplete"
            value={choices.allowIncomplete}
            onChange={(v) => choose({ allowIncomplete: v })}
          />
        </div>
        <div className="flex flex-wrap gap-3">
          <Button type="submit" variant="outline" disabled={!ready}>
            <FileUp aria-hidden />
            {t("import.dryRun")}
          </Button>
          <Button type="button" disabled={!canImport} onClick={() => setConfirming(true)}>
            <Upload aria-hidden />
            {t("import.run")}
          </Button>
        </div>
        {dry.isError && <Problem error={dry.error} />}
        {run.isError && <Problem error={run.error} />}
      </form>
      <ImportStatus importing={run.isPending ? dry.data?.rows : undefined} />
      {report !== undefined && <ReportView report={report} />}
      <AlertDialog open={confirming} onOpenChange={setConfirming}>
        {dry.data !== undefined && (
          <AlertDialogContent>
            <AlertDialogTitle>
              {t("levels.import.confirmTitle", { rows: dry.data.rows })}
            </AlertDialogTitle>
            <AlertDialogDescription className="tabular-nums">
              {t("levels.import.confirmCounts", {
                insert: dry.data.insert,
                change: dry.data.change,
              })}
              {rewardsDiffer(dry.data.rewards) > 0 && (
                <span className="mt-1 block font-medium text-amber-700 dark:text-amber-400">
                  {t("levels.import.rewardsDiffer", { count: rewardsDiffer(dry.data.rewards) })}
                </span>
              )}
            </AlertDialogDescription>
            <AlertDialogFooter>
              <AlertDialogCancel>{t("levels.cancel")}</AlertDialogCancel>
              <AlertDialogAction
                onClick={() => file !== undefined && run.mutate({ file, choices })}
              >
                {t("import.run")}
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        )}
      </AlertDialog>
    </>
  );
}

function Flag({
  id,
  label,
  value,
  onChange,
}: {
  readonly id: string;
  readonly label: MessageId;
  readonly value: boolean;
  readonly onChange: (v: boolean) => void;
}) {
  return (
    <div className="flex items-center gap-2.5">
      <Checkbox id={id} checked={value} onCheckedChange={(v) => onChange(v === true)} />
      <label htmlFor={id} className="text-sm">
        {t(label)}
      </label>
    </div>
  );
}

/**
 * The import that runs, or the last one and what is still to do after it: marking the members who
 * left (the bot does it), then a sync of the reward roles. `importing` is this page's own, its
 * members, before the server says so. Both wait while Levels is Off.
 */
function ImportStatus({ importing }: { readonly importing: number | undefined }) {
  const api = useApi();
  const now = useNow();
  const canSync = useSession().me.caps.includes(capRewards);
  const { data, isError, error } = useQuery({
    queryKey: importKey,
    queryFn: ({ signal }) => api.get<ImportState>(importPath, signal),
    refetchInterval: pollEvery((s: ImportState) =>
      s.running !== null || (s.last?.marked === false && s.syncs !== SyncsFeatureOff)
        ? importPollMs
        : sessionPollMs,
    ),
  });
  const members = importing ?? data?.running?.members;
  if (members !== undefined) {
    return (
      <Alert role="status" className="border-blue-500/40 bg-blue-500/10">
        <LoaderCircle aria-hidden className="animate-spin" />
        <AlertTitle>{t("levels.import.running")}</AlertTitle>
        <AlertDescription>{t("levels.import.runningMembers", { count: members })}</AlertDescription>
      </Alert>
    );
  }
  if (data === undefined) {
    return isError ? <Problem error={error} /> : null;
  }
  if (data.last === null) {
    return null;
  }
  const { at, insert, change, marked, synced } = data.last;
  const off = data.syncs === SyncsOff;
  const waits = data.syncs === SyncsFeatureOff;
  return (
    <Alert role="status" className="border-emerald-500/40 bg-emerald-500/10">
      <CircleCheck aria-hidden className="text-emerald-600 dark:text-emerald-400" />
      <AlertTitle>{t("levels.import.last", { time: relativeTime(at, now) })}</AlertTitle>
      <AlertDescription className="flex flex-col gap-3">
        <span>{t("levels.import.lastCounts", { insert, change })}</span>
        {waits && !synced && (
          <span className="font-medium text-amber-700 dark:text-amber-400">
            {t("levels.import.featureOff")}
          </span>
        )}
        {!waits && !marked && (
          <span className="flex items-center gap-2 font-medium text-foreground">
            <LoaderCircle aria-hidden className="size-4 animate-spin" />
            {t("levels.import.marking")}
          </span>
        )}
        {!waits && marked && !synced && (
          <span className="font-medium text-amber-700 dark:text-amber-400">
            {t(off ? "levels.import.rewardsOff" : "levels.import.notSynced")}
          </span>
        )}
        {waits ? null : marked && !synced && off ? (
          <Button asChild size="sm" className="self-start">
            <Link to={rewardsPage} className="no-underline!">
              {t("levels.rewards")}
            </Link>
          </Button>
        ) : (
          canSync &&
          (marked ? (
            <ResyncButton label="levels.resync" />
          ) : (
            <Button type="button" variant="outline" size="sm" disabled className="self-start">
              <RefreshCw aria-hidden />
              {t("levels.resync")}
            </Button>
          ))
        )}
      </AlertDescription>
    </Alert>
  );
}

/** When the export was taken, in the viewer's clock; as written when it doesn't parse. */
function takenAt(iso: string): string {
  const v = Date.parse(iso);
  return Number.isNaN(v)
    ? iso
    : new Date(v).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
}

/** A problem's line. */
function problemText(p: ImportProblem, r: ImportReport): string {
  const pg = r.file.pages;
  switch (p) {
    case ProblemGuild:
      return t("levels.import.problem.guild", { file: r.file.guild, bound: r.file.bound });
    case ProblemIncomplete:
      if (!pg.recorded) return t("levels.import.problem.unrecorded");
      return t("levels.import.problem.incomplete", {
        read: pg.read,
        available: pg.available,
        members: pg.members,
        total: pg.total,
        failed: pg.failed,
        order: pg.orderViolations,
      });
    case ProblemCurve:
      return t("levels.import.problem.curve", { count: r.mismatchCount });
    case ProblemImported:
      return t("levels.import.problem.imported", { count: r.imported });
    default:
      return p;
  }
}

/** The report: its state, refusals and warnings, the file, the counts, the tables. */
function ReportView({ report: r }: { readonly report: ImportReport }) {
  const id = useId();
  const state: MessageId = r.written
    ? "levels.import.state.written"
    : r.dryRun
      ? "levels.import.state.dryRun"
      : "levels.import.state.refused";
  return (
    <section aria-labelledby={id} className="flex flex-col gap-5">
      <div className="flex flex-wrap items-center gap-3">
        <h2 id={id} className="font-semibold text-lg">
          {t("levels.import.report")}
        </h2>
        <Badge variant={r.written ? "default" : r.dryRun ? "secondary" : "destructive"}>
          {t(state)}
        </Badge>
      </div>
      {r.refusals.length > 0 && (
        <Alert variant="destructive">
          <CircleAlert aria-hidden />
          <AlertTitle>{t("levels.import.refused")}</AlertTitle>
          <AlertDescription>
            <ul className="list-disc pl-4">
              {r.refusals.map((p) => (
                <li key={p}>{problemText(p, r)}</li>
              ))}
            </ul>
          </AlertDescription>
        </Alert>
      )}
      {r.warnings.length > 0 && (
        <Alert>
          <TriangleAlert aria-hidden />
          <AlertTitle>{t("levels.import.warning")}</AlertTitle>
          <AlertDescription>
            <ul className="list-disc pl-4">
              {r.warnings.map((p) => (
                <li key={p}>{problemText(p, r)}</li>
              ))}
            </ul>
          </AlertDescription>
        </Alert>
      )}
      <dl className="grid grid-cols-2 gap-x-6 gap-y-3 rounded-lg border p-4 text-sm sm:grid-cols-4">
        <Stat label="levels.import.server" wide>
          {t("levels.import.serverValue", { name: r.file.name, id: r.file.guild })}
        </Stat>
        <Stat label="levels.import.exported">{takenAt(r.file.takenAt)}</Stat>
        <Stat label="levels.import.pages">
          {t("levels.import.pagesValue", {
            read: r.file.pages.read,
            available: r.file.pages.available,
          })}
        </Stat>
        <Stat label="levels.import.members">{r.rows.toLocaleString()}</Stat>
        <Stat label={r.written ? "levels.import.added" : "levels.import.insert"}>
          {r.insert.toLocaleString()}
        </Stat>
        <Stat label={r.written ? "levels.import.changed" : "levels.import.change"}>
          {r.change.toLocaleString()}
        </Stat>
        <Stat label="levels.import.unchanged">{r.unchanged.toLocaleString()}</Stat>
        <Stat label="levels.import.earlier">{r.imported.toLocaleString()}</Stat>
      </dl>
      {r.mismatchCount > 0 && <Mismatches report={r} />}
      <RewardsTable report={r} />
      <div className="grid gap-5 lg:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]">
        <LevelsTable report={r} />
        <TopTable report={r} />
      </div>
    </section>
  );
}

function Stat({
  label,
  wide = false,
  children,
}: {
  readonly label: MessageId;
  readonly wide?: boolean;
  readonly children: ReactNode;
}) {
  return (
    <div
      className={
        wide ? "col-span-2 flex min-w-0 flex-col gap-0.5" : "flex min-w-0 flex-col gap-0.5"
      }
    >
      <dt className="text-muted-foreground text-xs">{t(label)}</dt>
      <dd className="wrap-anywhere font-medium tabular-nums">{children}</dd>
    </div>
  );
}

/** The rewards' state: under the role's name on phones, in its own column from sm. */
const stateColumn: MessageId = "levels.import.col.state";
const wideOnly = "max-sm:hidden";

/** A table with a heading. */
function Table({
  title,
  heads,
  children,
  after,
}: {
  readonly title: MessageId;
  readonly heads: readonly MessageId[];
  readonly children: ReactNode;
  readonly after?: ReactNode;
}) {
  const id = useId();
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <h3 id={id} className="font-medium text-sm">
        {t(title)}
      </h3>
      <div className="overflow-x-auto rounded-lg border">
        <table aria-labelledby={id} className="w-full text-sm tabular-nums">
          <thead className="bg-muted/50 text-muted-foreground text-xs">
            <tr>
              {heads.map((h) => (
                <th
                  key={h}
                  scope="col"
                  className={cn("px-3 py-2 text-left font-medium", h === stateColumn && wideOnly)}
                >
                  {t(h)}
                </th>
              ))}
            </tr>
          </thead>
          <tbody className="divide-y">{children}</tbody>
        </table>
      </div>
      {after}
    </div>
  );
}

function Cell({
  children,
  className,
}: {
  readonly children: ReactNode;
  readonly className?: string;
}) {
  return <td className={cn("px-3 py-1.5", className)}>{children}</td>;
}

function LevelsTable({ report }: { readonly report: ImportReport }) {
  return (
    <Table
      title="levels.import.levels"
      heads={[
        "levels.import.col.level",
        "levels.import.col.amari",
        "levels.import.col.mapped",
        "levels.import.col.now",
      ]}
    >
      {report.levels.map((l) => (
        <tr key={l.level}>
          <Cell>{l.level.toLocaleString()}</Cell>
          <Cell>{l.amari.toLocaleString()}</Cell>
          <Cell>{l.mapped.toLocaleString()}</Cell>
          <Cell>{l.current.toLocaleString()}</Cell>
        </tr>
      ))}
    </Table>
  );
}

function TopTable({ report }: { readonly report: ImportReport }) {
  return (
    <Table
      title="levels.import.top"
      heads={[
        "levels.import.col.member",
        "levels.import.col.amariLevel",
        "levels.import.col.exp",
        "levels.import.col.oldXp",
        "levels.import.col.newXp",
        "levels.import.col.level",
      ]}
    >
      {report.top.map((m) => (
        <tr key={m.user}>
          <Cell className="max-w-48 truncate">
            <span title={m.user}>{m.name === "" ? m.user : m.name}</span>
          </Cell>
          <Cell>{m.amariLevel.toLocaleString()}</Cell>
          <Cell>{m.exp.toLocaleString()}</Cell>
          <Cell>{m.oldXp.toLocaleString()}</Cell>
          <Cell>{m.newXp.toLocaleString()}</Cell>
          <Cell>{m.level.toLocaleString()}</Cell>
        </tr>
      ))}
    </Table>
  );
}

function Mismatches({ report }: { readonly report: ImportReport }) {
  const more = report.mismatchCount - report.mismatches.length;
  return (
    <Table
      title="levels.import.mismatches"
      heads={[
        "levels.import.col.member",
        "levels.import.col.exp",
        "levels.import.col.amariLevel",
        "levels.import.col.curve",
      ]}
      after={
        more > 0 && (
          <p className="text-muted-foreground text-xs">
            {t("levels.import.more", { count: more })}
          </p>
        )
      }
    >
      {report.mismatches.map((m) => (
        <tr key={m.user}>
          <Cell className="max-w-48 truncate">
            <span title={m.user}>{m.name === "" ? m.user : m.name}</span>
          </Cell>
          <Cell>{m.exp.toLocaleString()}</Cell>
          <Cell>{m.level.toLocaleString()}</Cell>
          <Cell>{m.curve.toLocaleString()}</Cell>
        </tr>
      ))}
    </Table>
  );
}

const compareLabels: Readonly<Record<RewardCompare, MessageId>> = {
  match: "levels.import.reward.match",
  differs: "levels.import.reward.differs",
  missing: "levels.import.reward.missing",
  extra: "levels.import.reward.extra",
};

function RewardsTable({ report }: { readonly report: ImportReport }) {
  if (report.rewards.length === 0) {
    return null;
  }
  return (
    <Table
      title="levels.import.rewards"
      heads={[
        "levels.import.col.role",
        "levels.import.col.amari",
        "levels.import.col.here",
        "levels.import.col.state",
      ]}
      after={
        <Link
          to={rewardsPage}
          className={cn(linkClass, "self-start text-muted-foreground text-sm")}
        >
          {t("levels.rewards")}
        </Link>
      }
    >
      {report.rewards.map((r) => {
        const c = compareReward(r.amari, r.ours);
        const css = roleColor(r.color);
        const state = (className: string) => (
          <Badge variant={c === "match" ? "secondary" : "destructive"} className={className}>
            {t(compareLabels[c])}
          </Badge>
        );
        return (
          <tr key={r.role}>
            <Cell>
              <span className="flex min-w-0 items-center gap-2">
                <span
                  aria-hidden
                  className={cn(
                    "inline-block size-2.5 shrink-0 rounded-full",
                    css === undefined && "bg-muted-foreground",
                  )}
                  style={css === undefined ? undefined : { backgroundColor: css }}
                />
                <span className="flex min-w-0 flex-col items-start gap-1">
                  <span className="wrap-anywhere">
                    {r.name === "" ? t("levels.import.unknownRole", { id: r.role }) : r.name}
                  </span>
                  {state("sm:hidden")}
                </span>
              </span>
            </Cell>
            <Cell>{r.amari === 0 ? t("levels.import.none") : r.amari.toLocaleString()}</Cell>
            <Cell>{r.ours === 0 ? t("levels.import.none") : r.ours.toLocaleString()}</Cell>
            <Cell className={wideOnly}>{state("")}</Cell>
          </tr>
        );
      })}
    </Table>
  );
}
