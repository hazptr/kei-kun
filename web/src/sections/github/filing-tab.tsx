import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { type Account, StateNone } from "@/api/gen/filing";
import { useApi } from "@/app/api";
import { hasSection } from "@/app/features";
import { pollEvery } from "@/app/query";
import { useSession } from "@/app/session";
import { ErrorState, Loading } from "@/app/states";
import { GroupForm } from "@/sections/settings/form";
import { useGroups } from "@/sections/settings/queries";
import { FormTools } from "@/sections/settings/settings-tab";
import { AccountCard } from "./account";
import { BlockedCard } from "./blocked";
import { ButtonCard } from "./button";
import { capFiling } from "./filings-model";
import { FormsCard } from "./forms";
import { accountKey, accountPath, capForms, filingGroup, formsField, pollAccount } from "./model";

/** /m/github/filing: who may file, the connected account and its repositories, the forms offered and
 * who may not. Until an account is connected, that comes first. While GitHub is Off or down only the
 * settings are there, which don't need it; their form stays in place from one to the other. */
export function FilingTab() {
  const api = useApi();
  const { me } = useSession();
  const running = hasSection(me, "github");
  const query = useQuery({
    queryKey: accountKey,
    queryFn: ({ signal }) => api.get<Account>(accountPath, signal),
    refetchInterval: pollEvery(pollAccount),
    enabled: running,
  });
  const account = running ? query.data : undefined;
  const loading = running && query.isPending;
  // The account says where the settings go, so they wait for it; once there, they stay.
  const [shown, setShown] = useState(!loading);
  if (!shown && !loading) {
    setShown(true);
  }
  const connected = account !== undefined && account.state !== StateNone;
  const settings = shown && <FilingSettings key="settings" />;
  return (
    <div className="flex flex-col gap-6">
      <FilingTools />
      {connected && settings}
      {loading && <Loading />}
      {running && !loading && account === undefined && (
        <ErrorState error={query.error} onRetry={() => void query.refetch()} />
      )}
      {account !== undefined && <AccountCard account={account} />}
      {account !== undefined && <FormsCard account={account} />}
      {!connected && settings}
      {account !== undefined && me.caps.includes(capForms) && <ButtonCard />}
      {running && me.caps.includes(capFiling) && <BlockedCard />}
    </div>
  );
}

function FilingTools() {
  const group = useGroups().data?.groups.find((g) => g.name === filingGroup);
  return group === undefined ? null : <FormTools group={group} />;
}

/** Who may file and the limits: the settings group's form, but for the forms' switches above. */
function FilingSettings() {
  const group = useGroups().data?.groups.find((g) => g.name === filingGroup);
  // The forms card shows the groups loading, and their error.
  return group === undefined ? null : <GroupForm current={group} without={[formsField]} />;
}
