import { ChevronRight, Lock, ShieldCheck } from "lucide-react";
import type { ReactNode } from "react";
import { Link, useLocation, useSearchParams } from "react-router";
import type { HealthProblem } from "@/api/gen/dashboard";
import type { Group } from "@/api/gen/settingsapi";
import { NeedList, problemNeeds } from "@/app/feature-page";
import {
  hasSection,
  heldByTabs,
  shadowLogTab,
  useFeaturePages,
  useSettingsPage,
} from "@/app/features";
import { linkClass } from "@/app/link";
import { RestartNotice, useFeatureModule, useModules, waits } from "@/app/modes";
import { useElsewhere } from "@/app/moved";
import type { FeatureTabProps } from "@/app/sections";
import { useSession } from "@/app/session";
import { ErrorState } from "@/app/states";
import { t } from "@/app/strings";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";
import { type CardAbout, GroupForm } from "./form";
import { HistoryLink } from "./history-link";
import { useReadOnly } from "./lists";
import { displayValue, fieldsOf } from "./model";
import { useGroups, usePickers, useRevision } from "./queries";

// The Settings tab of a feature's page and what the other pages with a settings form share
// (ADR 0032 §1).

/** The feature's settings, but for those another tab holds. */
export function SettingsTab({ feature }: FeatureTabProps) {
  const groups = useGroups();
  const { hash } = useLocation();
  const problems = useFeatureModule(feature.name)?.problems ?? [];
  const about = useAbout(feature.name, feature.group);
  const settings = useSettingsPage();
  const page = useFeaturePages().find((p) => p.feature.name === feature.name);
  const without = page === undefined ? [] : heldByTabs(page);
  // A link to a setting that is on another tab.
  useElsewhere(settings(feature.group, hash.slice(1)));
  if (groups.data === undefined) {
    return groups.isPending ? (
      <FormSkeleton />
    ) : (
      <ErrorState error={groups.error} onRetry={() => void groups.refetch()} />
    );
  }
  const group = groups.data.groups.find((g) => g.name === feature.group);
  if (group === undefined) {
    return null;
  }
  const here = [...fieldsOf(group).keys()].filter((k) => !without.includes(k));
  const others = problemNeeds(
    problems.filter((p) => !isAbout(p, group.name, here)),
    settings,
  );
  return (
    <div className="flex flex-col gap-4">
      <FormTools group={group} permissions={feature.name} />
      {others.length > 0 && <NeedList needs={others} />}
      <RestorableForm group={group} without={without} about={about} noticed />
    </div>
  );
}

/** Whether a problem belongs to a card with the settings `keys` of `group`: the part it is about,
 * else the setting that fixes it. */
function isAbout(p: HealthProblem, group: string, keys: readonly string[]): boolean {
  if (p.part !== "") {
    return keys.some((k) => p.part === `${group}.${k}`);
  }
  return p.fix !== null && p.fix.group === group && keys.includes(p.fix.key);
}

/** The settings whose cards use the extension list. */
const extensionUsers: ReadonlySet<string> = new Set([
  "github.hints",
  "github.fixed",
  "extannounce.channel",
  "extlookup.answers",
]);

/** What a feature's cards still need, that they only log, and where settings they use are. */
function useAbout(feature: string, group: string): (keys: readonly string[]) => CardAbout {
  const module = useFeatureModule(feature);
  const settings = useSettingsPage();
  const { me } = useSession();
  const log = hasSection(me, shadowLogTab) ? `/m/${feature}/${shadowLogTab}` : undefined;
  return (keys) => {
    const has = (key: string) => keys.some((k) => key === `${group}.${k}`);
    return {
      needs: [
        ...(module?.silent ?? [])
          .filter((s) => has(s.key))
          .map(() => ({ text: t("modes.shadow"), to: log })),
        ...problemNeeds(
          (module?.problems ?? [])
            .filter((p) => isAbout(p, group, keys))
            // The card is the part a problem names.
            .map((p) => (p.part === "" ? p : { ...p, subject: null })),
          settings,
        ),
      ],
      link: keys.some((k) => extensionUsers.has(`${group}.${k}`)) ? (
        <ExtensionList />
      ) : has("modlog.log_messages") ? (
        <ModLog />
      ) : undefined,
    };
  };
}

function Jump({ to, children }: { readonly to: string; readonly children: ReactNode }) {
  return (
    <Link
      to={to}
      className={cn(
        "flex w-fit items-center gap-1 text-sm",
        linkClass,
        "max-md:min-h-11 pointer-coarse:min-h-11",
      )}
    >
      {children}
      <ChevronRight aria-hidden className="size-4 text-muted-foreground" />
    </Link>
  );
}

/** How many extension repositories there are, leading to them. */
function ExtensionList() {
  const group = useGroups().data?.groups.find((g) => g.name === "extensions");
  const value = group && fieldsOf(group).get("repositories")?.value;
  if (group === undefined || !Array.isArray(value)) {
    return null;
  }
  return (
    <Jump to="/m/settings/extensions">
      {value.length === 0
        ? t("settings.listEmpty", { name: group.title })
        : t("settings.listed", { name: group.title, count: value.length })}
    </Jump>
  );
}

/** The mod log's channel, which Logging posts to besides its own, leading to it. */
function ModLog() {
  const group = useGroups().data?.groups.find((g) => g.name === "shared");
  const field = group && fieldsOf(group).get("log_mod");
  const { names } = usePickers(true, false);
  return field === undefined ? null : (
    <Jump to="/m/settings/shared#log_mod">
      {t("settings.named", { name: field.label, value: displayValue(field, field.value, names) })}
    </Jump>
  );
}

/** Over a form: that it can't be changed, once, and the links to who may and to what changed. */
export function FormTools({
  group,
  permissions,
}: {
  readonly group: Group;
  readonly permissions?: string | undefined;
}) {
  const readOnly = useReadOnly(group);
  return (
    <div className="flex flex-wrap items-center justify-between gap-2">
      {readOnly ? <ReadOnlyBadge /> : <span />}
      <span className="flex flex-wrap items-center gap-2">
        {permissions !== undefined && <PermissionsLink feature={permissions} />}
        {group.name !== "" && <HistoryLink group={group} />}
      </span>
    </div>
  );
}

export function ReadOnlyBadge() {
  return (
    <Badge variant="secondary" className="h-6">
      <Lock aria-hidden />
      {t("settings.readOnly")}
    </Badge>
  );
}

/** Who may do what in the feature: its part of the Access page. */
export function PermissionsLink({ feature }: { readonly feature: string }) {
  return (
    <Button asChild variant="outline" size="sm">
      <Link to={`/access#${feature}`}>
        <ShieldCheck aria-hidden />
        {t("settings.permissions")}
      </Link>
    </Button>
  );
}

/** A group's form; the address may name a revision to fill in (restorePage). A saved change that
 * waits for a restart says so over it; `noticed`: the page does, while a mode waits. */
export function RestorableForm({
  group,
  noticed = false,
  ...form
}: {
  readonly group: Group;
  readonly noticed?: boolean;
  readonly without?: readonly string[];
  readonly about?: (keys: readonly string[]) => CardAbout;
}) {
  const { me } = useSession();
  const [params, setParams] = useSearchParams();
  const wanted = Number(params.get("restore") ?? "");
  const may = me.caps.includes(`settings.${group.name}`);
  const revision = Number.isSafeInteger(wanted) && wanted > 0 && may ? wanted : null;
  const restore = useRevision(group.name, revision);
  const modes = useModules().data?.features.some(waits) === true;
  if (revision !== null && restore.data === undefined) {
    return restore.isPending ? (
      <FormSkeleton />
    ) : (
      <ErrorState error={restore.error} onRetry={() => void restore.refetch()} />
    );
  }
  return (
    <>
      {group.restart && !(noticed && modes) && <RestartNotice needed />}
      <GroupForm
        key={group.name}
        current={group}
        restore={restore.data}
        // Filled in: the address goes back to the group's, so a reload doesn't fill it in again.
        onRestored={() => setParams({}, { replace: true })}
        {...form}
      />
    </>
  );
}

export function FormSkeleton() {
  return (
    <div role="status" className="flex flex-col gap-6">
      <span className="sr-only">{t("state.loading")}</span>
      <Skeleton className="h-40 w-full" />
      <Skeleton className="h-64 w-full" />
    </div>
  );
}
