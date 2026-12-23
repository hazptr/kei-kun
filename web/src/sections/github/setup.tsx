import { useQuery } from "@tanstack/react-query";
import type { Account } from "@/api/gen/filing";
import { useApi } from "@/app/api";
import { pollEvery } from "@/app/query";
import { ErrorState, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { GroupForm } from "@/sections/settings/page";
import { useGroups } from "@/sections/settings/queries";
import { AccountCard } from "./account";
import { FormsCard } from "./forms";
import { accountKey, accountPath, filingGroup, formsField, pollAccount } from "./model";

/** /m/github/setup: the connected account and its repositories, and the forms offered. */
export function SetupPage() {
  const api = useApi();
  const query = useQuery({
    queryKey: accountKey,
    queryFn: ({ signal }) => api.get<Account>(accountPath, signal),
    refetchInterval: pollEvery(pollAccount),
  });
  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-6">
      <h1 className="font-semibold text-2xl">{t("github.setup")}</h1>
      {query.data === undefined ? (
        query.isPending ? (
          <Loading />
        ) : (
          <ErrorState error={query.error} onRetry={() => void query.refetch()} />
        )
      ) : (
        <>
          <AccountCard account={query.data} />
          <FormsCard account={query.data} />
          <FilingSettings />
        </>
      )}
    </div>
  );
}

/** Who may file and the limits: the settings group's form, but for the forms' switches above. */
function FilingSettings() {
  const group = useGroups().data?.groups.find((g) => g.name === filingGroup);
  // The forms card shows the groups loading, and their error.
  return group === undefined ? null : <GroupForm current={group} without={[formsField]} />;
}
