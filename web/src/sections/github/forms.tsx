import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { RefreshCw } from "lucide-react";
import { type ReactNode, useId, useState } from "react";
import { type Account, type Forms, StateNone } from "@/api/gen/filing";
import type { Group, Index, Patch } from "@/api/gen/settingsapi";
import { ApiError, useApi } from "@/app/api";
import { useInstall } from "@/app/form-base";
import { When } from "@/app/list";
import { pollEvery } from "@/app/query";
import { useSession } from "@/app/session";
import { ErrorState, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { DurationInput } from "@/components/duration-input";
import { fieldErrors } from "@/components/field-errors";
import { Problem } from "@/components/form";
import { ProblemText } from "@/components/problem-text";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Switch } from "@/components/ui/switch";
import { groupPath, groupsKey } from "@/sections/settings/model";
import { useGroups, useInstallGroup } from "@/sections/settings/queries";
import {
  capForms,
  closedWithin,
  type FormRecord,
  filingGroup,
  formsField,
  formsKey,
  formsPath,
  missingForms,
  pollForms,
  readingForms,
  refreshPath,
  searchesExtension,
  switchedOn,
  typedWithin,
  withClosed,
  withForm,
  withSearch,
} from "./model";
import { GitHubLink } from "./parts";

interface Item {
  readonly form: string;
  readonly target: string;
  readonly file: string;
  readonly name: string;
  readonly url: string;
  readonly problem: string;
  readonly extension: boolean;
}

/** Saves a change of the forms switched on, at once. Changes made while one is saved wait for it, and
 * each is made to what is stored by then. */
function useSaveForms<T>(change: (on: readonly FormRecord[], v: T) => readonly FormRecord[]) {
  const api = useApi();
  const queryClient = useQueryClient();
  return useMutation({
    scope: { id: formsField },
    mutationFn: (v: T) => {
      const group = queryClient
        .getQueryData<Index>(groupsKey)
        ?.groups.find((g) => g.name === filingGroup);
      const body: Patch = {
        baseVersion: group?.version ?? 0,
        values: { [formsField]: change(switchedOn(group), v) },
        reset: [],
      };
      return api.send<Group>("PATCH", groupPath(filingGroup), body);
    },
    onSuccess: useInstallGroup(),
    // A conflict shows what is stored now; making the change again saves on top of it.
    onError: () => queryClient.invalidateQueries({ queryKey: groupsKey }),
  });
}

/** The repositories' issue forms, each with its switch, saved as it is flipped, and why one can't be
 * offered. A form switched on that is gone stays listed, to be switched off. */
export function FormsCard({ account }: { readonly account: Account }) {
  const api = useApi();
  const queryClient = useQueryClient();
  const install = useInstall();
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
  const toggle = useSaveForms(
    (stored, { form, enable }: { readonly form: string; readonly enable: boolean }) =>
      withForm(stored, form, enable),
  );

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
      extension: false,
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
            const record = on.find((r) => r.form === f.form);
            const enabled = flipping ? toggle.variables.enable : record !== undefined;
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
                  {enabled && record !== undefined && (
                    <ClosedDuplicates
                      record={record}
                      name={f.name === "" ? f.form : f.name}
                      disabled={!canEdit}
                    />
                  )}
                  {enabled && record !== undefined && f.extension && (
                    <ExtensionSearch
                      record={record}
                      name={f.name === "" ? f.form : f.name}
                      disabled={!canEdit}
                    />
                  )}
                </div>
                <Switch
                  aria-label={t("github.offer", { form: f.name === "" ? f.form : f.name })}
                  checked={enabled}
                  // One that can't be offered can only be switched off.
                  disabled={!canEdit || toggle.isPending || (f.problem !== "" && !enabled)}
                  onCheckedChange={(enable) =>
                    toggle.mutate(
                      { form: f.form, enable },
                      // Whether it can have the extension search is known for one that is on.
                      {
                        onSuccess: () => void queryClient.invalidateQueries({ queryKey: formsKey }),
                      },
                    )
                  }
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

/** How far back a form's possible duplicates include closed issues, saved on Enter or on leaving the
 * field. A refused value stays with the reason and isn't sent again before it is edited; after a
 * conflict the field has what is stored now. Only Enter tries a failed save again. */
function ClosedDuplicates({
  record,
  name,
  disabled,
}: {
  readonly record: FormRecord;
  readonly name: string;
  readonly disabled: boolean;
}) {
  const id = useId();
  const stored = closedWithin(record);
  const [typed, setTyped] = useState<string | null>(null);
  const save = useSaveForms((on, within: string) => withClosed(on, record.form, within));
  const refused = Object.values(fieldErrors(save.error)).flat();
  const commit = (enter: boolean) => {
    if (typed === null) {
      return;
    }
    const sent = save.variables === typedWithin(typed);
    if (sent && (save.isPending || (save.isError && (!enter || refused.length > 0)))) {
      return;
    }
    if (typedWithin(typed) === stored) {
      setTyped(null);
      save.reset();
      return;
    }
    save.mutate(typedWithin(typed), {
      onSuccess: () => setTyped((now) => (now === typed ? null : now)),
      // Runs once what is stored now was read.
      onError: (err) => {
        if (err instanceof ApiError && err.status === 409) {
          setTyped(null);
        }
      },
    });
  };
  const edit = (v: string) => {
    if (save.isError) {
      save.reset();
    }
    setTyped(v);
  };
  const problems = refused.length > 0 ? refused : undefined;
  return (
    <div className="mt-1 flex flex-col gap-1">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <label htmlFor={id} className="text-muted-foreground">
          {t("github.closedDuplicates")}
        </label>
        {/* biome-ignore lint/a11y/noStaticElementInteractions: hears the field's Enter and blur */}
        <div
          className="w-36"
          onBlur={() => commit(false)}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              commit(true);
            }
          }}
        >
          <DurationInput
            id={id}
            label={t("github.closedDuplicatesOf", { form: name })}
            value={typed ?? stored}
            onChange={edit}
            disabled={disabled}
            invalid={problems !== undefined}
            describedBy={problems && `${id}-problem`}
          />
        </div>
      </div>
      <ProblemText id={`${id}-problem`} messages={problems} />
      {save.isError && problems === undefined && <Problem error={save.error} />}
    </div>
  );
}

/** Whether members are asked which extension they mean when theirs isn't recognized, saved as it is flipped. */
function ExtensionSearch({
  record,
  name,
  disabled,
}: {
  readonly record: FormRecord;
  readonly name: string;
  readonly disabled: boolean;
}) {
  const id = useId();
  const save = useSaveForms((on, search: boolean) => withSearch(on, record.form, search));
  return (
    <div className="mt-1 flex flex-col gap-1">
      <div className="flex items-center gap-2">
        <label htmlFor={id} className="text-muted-foreground">
          {t("github.extensionSearch")}
        </label>
        <Switch
          id={id}
          size="sm"
          aria-label={t("github.extensionSearchOf", { form: name })}
          checked={save.isPending ? save.variables : searchesExtension(record)}
          disabled={disabled || save.isPending}
          onCheckedChange={(search) => save.mutate(search)}
        />
      </div>
      {save.isError && <Problem error={save.error} />}
    </div>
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
