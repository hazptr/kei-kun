import { CircleAlert } from "lucide-react";
import { useId } from "react";
import { Link } from "react-router";
import type { FeatureModule, Modules, ServiceModule } from "@/api/gen/dashboard";
import { useNow } from "@/app/clock";
import { formatStarted } from "@/app/format";
import { ModeBadge, modeLabel, StateBadge, silentLabels } from "@/app/health";
import { groupPage, Problems } from "@/app/problems";
import { ShadowLogLink } from "@/app/shadow-log";
import { ErrorState } from "@/app/states";
import { list, relativeTime, t } from "@/app/strings";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";
import { HistoryLink } from "./history-link";
import {
  changedModules,
  ModeControl,
  ModeSaveBar,
  modeField,
  modulesGroupOf,
  RestartBanner,
  useCanRestart,
  useModeDraft,
  useModules,
} from "./modes";
import { useGroups } from "./queries";

/**
 * The Features page (ADR 0020 §5): each feature module with its mode, running and saved, since
 * when it runs so, its health and a mode control; the modules group's problems; the core services'
 * health. It replaces the modules group's generic settings page.
 */
export function ModulesPage() {
  const modules = useModules();
  const group = modulesGroupOf(useGroups().data);
  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-6 pb-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="font-semibold text-2xl">{t("modes.title")}</h1>
        {group !== undefined && <HistoryLink group={group} />}
      </div>
      {modules.data !== undefined ? (
        <ModulesView modules={modules.data} />
      ) : modules.isPending ? (
        <div role="status" className="flex flex-col gap-4">
          <span className="sr-only">{t("state.loading")}</span>
          <Skeleton className="h-64 rounded-xl" />
          <Skeleton className="h-40 rounded-xl" />
        </div>
      ) : (
        <ErrorState error={modules.error} onRetry={() => void modules.refetch()} />
      )}
    </div>
  );
}

function ModulesView({ modules }: { readonly modules: Modules }) {
  const groups = useGroups();
  const group = modulesGroupOf(groups.data);
  const draft = useModeDraft({ fixProblems: true });
  const canRestart = useCanRestart(modules);
  const changed = changedModules(modules);
  const editable = modules.features.some((f) => modeField(group, f.name)?.readOnly === false);
  return (
    <>
      {changed.length > 0 && <RestartBanner modules={modules} changed={changed} />}
      {modules.problems.length > 0 && (
        <Alert variant="destructive" className="border-destructive/40">
          <CircleAlert aria-hidden />
          <AlertTitle>{t("modes.problems", { count: modules.problems.length })}</AlertTitle>
          <AlertDescription>
            <ul className="list-disc pl-4">
              {modules.problems.map((p, i) => (
                // biome-ignore lint/suspicious/noArrayIndexKey: messages can repeat and never reorder
                <li key={i}>{p}</li>
              ))}
            </ul>
          </AlertDescription>
        </Alert>
      )}
      <Card>
        <CardHeader>
          <CardTitle>
            <h2>{t("modes.features")}</h2>
          </CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          {modules.features.length === 0 ? (
            <p className="text-muted-foreground text-sm">{t("modes.noFeatures")}</p>
          ) : (
            <ul aria-label={t("modes.features")} className="divide-y">
              {modules.features.map((f) => (
                <FeatureRow
                  key={f.name}
                  feature={f}
                  value={draft.shown(f)}
                  readOnly={modeField(group, f.name)?.readOnly !== false || draft.save.isPending}
                  onChange={(m) => draft.set(f, m)}
                />
              ))}
            </ul>
          )}
          {editable && (
            <ModeSaveBar
              count={draft.count}
              saving={draft.save.isPending}
              error={draft.error}
              saved={draft.save.isSuccess}
              conflict={draft.conflict}
              restartError={draft.restart.error}
              discardable={draft.discardable}
              canRestart={canRestart}
              onDiscard={draft.discard}
              onReload={draft.reload}
              onSave={draft.submit}
            />
          )}
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle>
            <h2>{t("modes.services")}</h2>
          </CardTitle>
        </CardHeader>
        <CardContent>
          <ul aria-label={t("modes.services")} className="divide-y">
            {modules.services.map((s, i) => (
              // biome-ignore lint/suspicious/noArrayIndexKey: names can repeat; the list is the server's order and never reorders
              <ServiceRow key={`${i}-${s.name}`} service={s} />
            ))}
          </ul>
        </CardContent>
      </Card>
    </>
  );
}

interface FeatureRowProps {
  readonly feature: FeatureModule;
  readonly value: string;
  readonly readOnly: boolean;
  readonly onChange: (mode: string) => void;
}

function FeatureRow({ feature: f, value, readOnly, onChange }: FeatureRowProps) {
  const now = useNow();
  const titleId = useId();
  const off = f.running === "off";
  return (
    <li className="flex flex-col gap-2 py-3 first:pt-0 last:pb-0 sm:flex-row sm:items-start sm:justify-between">
      <div className="flex min-w-0 flex-col gap-1">
        <div className="flex flex-wrap items-center gap-2">
          <h3 id={titleId} className={cn("font-medium", off && "text-muted-foreground")}>
            {f.label}
          </h3>
          <ModeBadge mode={f.running} />
          {!off && <StateBadge state={f.state} />}
          {f.group !== "" && (
            <Link
              to={groupPage(f.group)}
              className="text-primary text-xs underline-offset-4 hover:underline"
              aria-label={t("modes.settingsOf", { module: f.label })}
            >
              {t("modes.settings")}
            </Link>
          )}
          <ShadowLogLink module={f.name} label={f.label} mode={f.running} silent={f.silent} />
        </div>
        {f.stored !== f.running && (
          <p className="text-amber-700 text-xs dark:text-amber-400">
            {t("modes.atRestart", { mode: modeLabel(f.stored) })}
          </p>
        )}
        {!off && <Problems problems={f.problems} titleId={titleId} />}
        {!off && f.silent.length > 0 && (
          <p className="text-amber-700 text-xs dark:text-amber-400">{silentLabels(f.silent)}</p>
        )}
        {!off && f.posting !== null && (
          <p className="text-muted-foreground text-xs">
            {f.posting.length > 0
              ? t("modes.posting", { categories: list(f.posting) })
              : t("modes.postingOff")}
          </p>
        )}
        {f.since !== null && (
          <p className="text-muted-foreground text-xs" title={formatStarted(f.since)}>
            {t("modes.since", { when: relativeTime(f.since, now) })}
          </p>
        )}
      </div>
      <ModeControl
        module={f.name}
        label={f.label}
        modes={f.modes}
        value={value}
        readOnly={readOnly}
        onChange={onChange}
        offNote={f.offNote}
        onNote={f.onNote}
      />
    </li>
  );
}

function ServiceRow({ service: s }: { readonly service: ServiceModule }) {
  const titleId = useId();
  return (
    <li className="flex flex-col gap-1 py-3 first:pt-0 last:pb-0">
      <div className="flex items-center justify-between gap-3">
        <h3 id={titleId} className="font-medium text-sm">
          {s.label}
        </h3>
        <StateBadge state={s.state} />
      </div>
      <Problems problems={s.problems} titleId={titleId} />
    </li>
  );
}
