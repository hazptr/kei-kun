import { Navigate, useLocation, useParams } from "react-router";
import type { Group } from "@/api/gen/settingsapi";
import { TabBar } from "@/app/feature-page";
import { settingsPage, useFeaturePages, useSettingsPage } from "@/app/features";
import { Moved, useElsewhere } from "@/app/moved";
import { ErrorState } from "@/app/states";
import { t } from "@/app/strings";
import { useGroups } from "./queries";
import { FormSkeleton, FormTools, RestorableForm } from "./settings-tab";

// General (ADR 0032 §1): the settings that belong to no feature, a tab per group.

/** The groups no other page edits. */
function useGeneralGroups(): {
  readonly groups: readonly Group[];
  readonly all: ReturnType<typeof useGroups>;
} {
  const all = useGroups();
  const pages = useFeaturePages();
  const groups = (all.data?.groups ?? []).filter(
    (g) => settingsPage(pages, g.name) === `/m/settings/${g.name}`,
  );
  return { groups, all };
}

/** /m/settings/:group, and /m/settings for the first one. The address of a group with another page,
 * where every group's form once was, leads to it. */
export function GeneralPage() {
  const { group: name } = useParams();
  const { hash } = useLocation();
  const pageOf = useSettingsPage();
  const { groups, all } = useGeneralGroups();
  const page = pageOf(name ?? "", hash.slice(1));
  // A link to a setting that moved out of the group.
  const kept = pageOf(name ?? "") === `/m/settings/${name}`;
  useElsewhere(kept ? page : undefined);
  if (name !== undefined && !kept) {
    return <Moved to={page} />;
  }
  if (all.data === undefined) {
    return all.isPending ? (
      <FormSkeleton />
    ) : (
      <ErrorState error={all.error} onRetry={() => void all.refetch()} />
    );
  }
  const group = name === undefined ? groups[0] : groups.find((g) => g.name === name);
  if (group === undefined) {
    return (
      <h1 className="font-semibold text-2xl">
        {t(name === undefined ? "settings.noGroups" : "state.notFound")}
      </h1>
    );
  }
  if (name === undefined) {
    return <Navigate to={`/m/settings/${group.name}`} replace />;
  }
  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-5">
      <h1 className="font-semibold text-2xl">{t("shell.general")}</h1>
      <TabBar
        label={t("shell.general")}
        links={groups.map((g) => ({
          to: `/m/settings/${g.name}`,
          label: g.name === "shared" ? t("settings.sharedTab") : g.title,
        }))}
      />
      <div className="flex flex-col gap-4">
        <FormTools group={group} />
        <RestorableForm group={group} />
      </div>
    </div>
  );
}
