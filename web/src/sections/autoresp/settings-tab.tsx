import type { Group } from "@/api/gen/settingsapi";
import { useAccess } from "@/app/access-model";
import { sessionPollMs } from "@/app/query";
import { ErrorState, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { GroupForm } from "@/sections/settings/form";
import { FormTools } from "@/sections/settings/settings-tab";

const exempt = "autoresp.exempt";

/** /m/autoresp/settings: the feature has no settings group, only its list of members. */
export function SettingsTab() {
  const access = useAccess({ every: sessionPollMs });
  if (access.data === undefined) {
    return access.isPending ? (
      <Loading />
    ) : (
      <ErrorState error={access.error} onRetry={() => void access.refetch()} />
    );
  }
  const declarer = access.data.declarers.find((d) => d.name === "autoresp");
  const scope = declarer?.scopes.find((s) => s.id === exempt);
  if (declarer === undefined || scope === undefined) {
    return null;
  }
  const group: Group = {
    name: "",
    module: declarer.name,
    title: declarer.title,
    version: 0,
    updatedAt: null,
    updatedBy: "",
    via: "",
    restart: false,
    problems: [],
    sections: [
      {
        title: t("access.scopes"),
        fields: [],
        scopes: [{ scope: exempt, label: scope.label, after: "", when: null }],
      },
    ],
  };
  return (
    <div className="flex flex-col gap-4">
      <FormTools group={group} permissions={declarer.name} />
      <GroupForm current={group} />
    </div>
  );
}
