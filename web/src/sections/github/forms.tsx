import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { RefreshCw } from "lucide-react";
import type { ReactNode } from "react";
import { type Account, type Forms, StateNone } from "@/api/gen/filing";
import type { Group, Patch } from "@/api/gen/settingsapi";
import { useApi } from "@/app/api";
import { useInstall } from "@/app/form-base";
import { When } from "@/app/list";
import { pollEvery } from "@/app/query";
import { useSession } from "@/app/session";
import { ErrorState, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { Problem } from "@/components/form";
import { ProblemText } from "@/components/problem-text";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Switch } from "@/components/ui/switch";
import { groupPath, groupsKey } from "@/sections/settings/model";
import { useGroups, useInstallGroup } from "@/sections/settings/queries";
import {
  capForms,
  filingGroup,
  formsKey,
  formsPath,
  missingForms,
  pollForms,
  readingForms,
  refreshPath,
  switchedOn,
  withForm,
} from "./model";
import { GitHubLink } from "./parts";

interface Item {
  readonly form: string;
  readonly target: string;
  readonly file: string;
  readonly name: string;
  readonly url: string;
  readonly problem: string;
}

/** The repositories' issue forms, each with its switch, saved as it is flipped, and why one can't be
 * offered. A form switched on that is gone stays listed, to be switched off. */
export function FormsCard({ account }: { readonly account: Account }) {
  const api = useApi();
  const queryClient = useQueryClient();
  const install = useInstall();
  const installGroup = useInstallGroup();
  const canEdit = useSession().me.caps.includes(capForms);
  const groups = useGroups();
  const query = useQuery({
    queryKey: formsKey,
    queryFn: ({ signal }) => api.get<Forms>(formsPath, signal),
    refetchInterval: pollEvery((f: Forms) => pollForms(account, f)),
  });
  const refresh = useMutation({
    mutationFn: () => api.send<Forms>("POST", refreshPath, {}),
    onSuccess: (f) => install<Forms>(formsKey, () => f),
  });
  const group = groups.data?.groups.find((g) => g.name === filingGroup);
  const on = switchedOn(group);
  const toggle = useMutation({
    mutationFn: ({ form, enable }: { readonly form: string; readonly enable: boolean }) => {
      const body: Patch = {
        baseVersion: group?.version ?? 0,
        values: withForm(on, form, enable),
        reset: [],
      };
      return api.send<Group>("PATCH", groupPath(filingGroup), body);
    },
    onSuccess: installGroup,
    // A conflict shows what is stored now; flipping the switch again saves on top of it.
    onError: () => queryClient.invalidateQueries({ queryKey: groupsKey }),
  });

  const failed = query.error ?? groups.error;
  const forms = query.data;
  if (forms === undefined || group === undefined) {
    return (
      <FormsFrame>
        {failed === null ? (
          <Loading />
        ) : (
          <ErrorState
            error={failed}
            onRetry={() => {
              void query.refetch();
              void groups.refetch();
            }}
          />
        )}
      </FormsFrame>
    );
  }
  const connected = account.state !== StateNone;
  const items: Item[] = [
    ...forms.items,
    ...missingForms(forms.items, on).map((form) => ({
      form,
      target: form.slice(0, form.lastIndexOf("/")),
      file: form.slice(form.lastIndexOf("/") + 1),
      name: "",
      url: "",
      // Before its repository was read nothing says that it is gone.
      problem: connected && forms.readAt === null ? "" : t("github.missing"),
    })),
  ];
  const reading = readingForms(account, forms);
  return (
    <FormsFrame
      action={
        connected &&
        canEdit && (
          <Button
            variant="outline"
            size="sm"
            disabled={refresh.isPending}
            onClick={() => refresh.mutate()}
          >
            <RefreshCw aria-hidden />
            {t("github.refresh")}
          </Button>
        )
      }
    >
      {group.problems.map((p) => (
        <ProblemText key={`${p.field} ${p.code}`} id={`filing-${p.field}`} messages={[p.message]} />
      ))}
      {refresh.isError && <Problem error={refresh.error} />}
      {toggle.isError && <Problem error={toggle.error} />}
      {forms.failed.map((f) => (
        <ProblemText
          key={f.target}
          id={`forms-${f.target}`}
          messages={[t("github.formsUnread", { target: f.target, problem: f.problem })]}
        />
      ))}
      {items.length === 0 ? (
        <p className="text-muted-foreground text-sm">
          {t(reading ? "github.readingForms" : "github.noForms")}
        </p>
      ) : (
        <ul className="divide-y rounded-lg border">
          {items.map((f) => {
            const flipping = toggle.isPending && toggle.variables.form === f.form;
            const enabled = flipping ? toggle.variables.enable : on.includes(f.form);
            return (
              <li key={f.form} className="flex items-center gap-3 px-3 py-2 text-sm">
                <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className="break-words font-medium">{f.name === "" ? f.file : f.name}</span>
                  {f.url === "" ? (
                    <span className="break-all text-muted-foreground">{f.form}</span>
                  ) : (
                    <GitHubLink href={f.url}>{`${f.target}/${f.file}`}</GitHubLink>
                  )}
                  <ProblemText
                    id={`form-${f.form}`}
                    messages={f.problem === "" ? undefined : [f.problem]}
                  />
                </div>
                <Switch
                  aria-label={t("github.offer", { form: f.name === "" ? f.form : f.name })}
                  checked={enabled}
                  // One that can't be offered can only be switched off.
                  disabled={!canEdit || toggle.isPending || (f.problem !== "" && !enabled)}
                  onCheckedChange={(enable) => toggle.mutate({ form: f.form, enable })}
                />
              </li>
            );
          })}
        </ul>
      )}
      {forms.readAt !== null && connected && (
        <p className="flex items-center gap-2 text-muted-foreground text-sm">
          {t("github.formsRead")}
          <When at={forms.readAt} />
        </p>
      )}
    </FormsFrame>
  );
}

function FormsFrame({
  action,
  children,
}: {
  readonly action?: ReactNode;
  readonly children: ReactNode;
}) {
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex min-h-8 flex-wrap items-center justify-between gap-3">
          <h2>{t("github.forms")}</h2>
          {action}
        </CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">{children}</CardContent>
    </Card>
  );
}
