import { useQuery } from "@tanstack/react-query";
import type { Account } from "@/api/gen/filing";
import { useApi } from "@/app/api";
import { pollEvery } from "@/app/query";
import { useSession } from "@/app/session";
import { ErrorState, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { HistoryLink } from "@/sections/settings/history-link";
import { GroupForm } from "@/sections/settings/page";
import { useGroups } from "@/sections/settings/queries";
import { AccountCard } from "./account";
import { BlockedCard } from "./blocked";
import { ButtonCard } from "./button";
import { capFiling } from "./filings-model";
import { FormsCard } from "./forms";
import { accountKey, accountPath, capForms, filingGroup, formsField, pollAccount } from "./model";

/** /m/github/setup: the connected account and its repositories, the forms offered, who may
 * file and who may not. */
export function SetupPage() {
  const api = useApi();
  const { caps } = useSession().me;
  const query = useQuery({
    queryKey: accountKey,
    queryFn: ({ signal }) => api.get<Account>(accountPath, signal),
    refetchInterval: pollEvery(pollAccount),
  });
  const group = useGroups().data?.groups.find((g) => g.name === filingGroup);
  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="font-semibold text-2xl">{t("github.setup")}</h1>
        {group !== undefined && <HistoryLink group={group} />}
      </div>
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
          {caps.includes(capForms) && <ButtonCard />}
        </>
      )}
      {caps.includes(capFiling) && <BlockedCard />}
    </div>
  );
}

/** Who may file and the limits: the settings group's form, but for the forms' switches above. */
function FilingSettings() {
  const group = useGroups().data?.groups.find((g) => g.name === filingGroup);
  // The forms card shows the groups loading, and their error.
  return group === undefined ? null : <GroupForm current={group} without={[formsField]} />;
}
