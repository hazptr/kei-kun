import { useAccess } from "@/app/access-model";
import { sessionPollMs } from "@/app/query";
import { ErrorState, Loading } from "@/app/states";
import { Card, CardContent } from "@/components/ui/card";
import { ScopeRow } from "@/sections/settings/scope-row";
import { PermissionsLink } from "@/sections/settings/settings-tab";

const exempt = "autoresp.exempt";

/** /m/autoresp/settings: the feature's settings are its exceptions, which change on Access. */
export function SettingsTab() {
  const access = useAccess({ every: sessionPollMs });
  if (access.data === undefined) {
    return access.isPending ? (
      <Loading />
    ) : (
      <ErrorState error={access.error} onRetry={() => void access.refetch()} />
    );
  }
  const { declarers, groups } = access.data;
  const scope = declarers.flatMap((d) => d.scopes).find((s) => s.id === exempt);
  return (
    <div className="flex flex-col gap-4">
      <span className="flex justify-end">
        <PermissionsLink feature="autoresp" />
      </span>
      {scope !== undefined && (
        <Card>
          <CardContent>
            <ScopeRow
              line={{
                scope: scope.id,
                label: scope.label,
                groups: scope.groups.map((id) => groups.find((g) => g.id === id)?.name ?? id),
                isDefault: !scope.changed,
              }}
              showKeys={false}
            />
          </CardContent>
        </Card>
      )}
    </div>
  );
}
