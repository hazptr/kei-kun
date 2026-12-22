import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ChevronLeft, RotateCw, Trash2 } from "lucide-react";
import { type FormEvent, type ReactNode, useId, useState } from "react";
import { Link, Navigate, useNavigate, useParams } from "react-router";
import type { Deleted, EditRule, Rule, RuleInput } from "@/api/gen/autoresp";
import type { Person } from "@/api/gen/people";
import { CodeConflict, CodeNotFound } from "@/api/gen/webapi";
import { ApiError, useApi } from "@/app/api";
import { When } from "@/app/list";
import { PersonName } from "@/app/people";
import { useSession } from "@/app/session";
import { ErrorState, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { Problem } from "@/components/form";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button, buttonVariants } from "@/components/ui/button";
import { RuleFields } from "./fields";
import {
  capManage,
  emptyRule,
  type FieldErrors,
  fieldErrors,
  inputOf,
  listKey,
  listPath,
  ruleId,
  ruleKey,
  ruleOk,
  rulePath,
  rulesPath,
  withoutFields,
} from "./model";
import { TestBox } from "./test-box";

// A rule's page: the form for a new or stored rule, its Test box, history and Delete. A viewer
// without autoresp.manage sees the fields disabled and none of the rest.

/** Whether the viewer may change rules. */
function useCanManage(): boolean {
  return useSession().me.caps.includes(capManage);
}

function Page({ title, children }: { readonly title: string; readonly children?: ReactNode }) {
  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-6">
      <div className="flex flex-col gap-3">
        <Link
          to={listPath}
          className="inline-flex min-h-8 w-fit items-center gap-1 text-muted-foreground text-sm hover:text-foreground"
        >
          <ChevronLeft aria-hidden className="size-4" />
          {t("autoresp.title")}
        </Link>
        <h1 className="break-all font-semibold text-2xl">{title}</h1>
      </div>
      {children}
    </div>
  );
}

/** /m/autoresp/new. */
export function NewRulePage() {
  const api = useApi();
  if (!useCanManage()) {
    return <Navigate to={listPath} replace />;
  }
  return (
    <Page title={t("autoresp.new")}>
      <RuleForm
        initial={emptyRule}
        submitLabel={t("autoresp.create")}
        save={(rule) => api.send<Rule>("POST", rulesPath(), rule)}
      />
    </Page>
  );
}

/** /m/autoresp/<id>. */
export function RulePage() {
  const id = ruleId(useParams().id);
  return id === undefined ? <Page title={t("state.notFound")} /> : <RuleView id={id} />;
}

function RuleView({ id }: { readonly id: number }) {
  const api = useApi();
  const canManage = useCanManage();
  const query = useQuery({
    queryKey: ruleKey(id),
    queryFn: ({ signal }) => api.get<Rule>(rulePath(id), signal),
    // A rule someone else changes meanwhile must not replace what is being typed: saving says so.
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  if (query.isPending) {
    return <Loading />;
  }
  // Also when the rule shown before is still at hand: Reload found it deleted.
  if (query.error instanceof ApiError && query.error.code === CodeNotFound) {
    return <Page title={t("state.notFound")} />;
  }
  const rule = query.data;
  if (rule === undefined) {
    return <ErrorState error={query.error} onRetry={() => void query.refetch()} />;
  }
  return (
    <Page title={rule.name}>
      <RuleForm
        // Another version starts the form over.
        key={rule.updatedAt}
        initial={inputOf(rule)}
        submitLabel={t("autoresp.save")}
        save={(next) => {
          const body: EditRule = { rule: next, baseUpdatedAt: rule.updatedAt };
          return api.send<Rule>("PATCH", rulePath(id), body);
        }}
        onReload={() => void query.refetch()}
      />
      <History rule={rule} />
      {canManage && <DeleteRule rule={rule} />}
    </Page>
  );
}

/** The fields prefilled with `initial`, their buttons and the Test box. A saved rule goes in the
 * cache and the list opens; a refusal shows at its fields, one naming none above the buttons,
 * a conflict with Reload (`onReload`). */
function RuleForm({
  initial,
  submitLabel,
  save,
  onReload,
}: {
  readonly initial: RuleInput;
  readonly submitLabel: string;
  readonly save: (rule: RuleInput) => Promise<Rule>;
  readonly onReload?: () => void;
}) {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const canManage = useCanManage();
  const id = useId();
  const [value, setValue] = useState(initial);
  const [errors, setErrors] = useState<FieldErrors>({});
  const saving = useMutation({
    mutationFn: save,
    onSuccess: async (rule) => {
      queryClient.setQueryData(ruleKey(rule.id), rule);
      await queryClient.invalidateQueries({ queryKey: listKey });
      await navigate(listPath);
    },
    onError: (err) => setErrors(fieldErrors(err)),
  });
  const ready = ruleOk(value) && !saving.isPending;
  const change = (c: Partial<RuleInput>) => {
    setValue((v) => ({ ...v, ...c }));
    // The match type decides whether a pattern is one.
    setErrors((e) =>
      withoutFields(e, [...Object.keys(c), ...("matchType" in c ? ["pattern"] : [])]),
    );
  };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (ready) {
      saving.mutate({ ...value, name: value.name.trim(), cooldown: value.cooldown.trim() });
    }
  };
  const conflict = saving.error instanceof ApiError && saving.error.code === CodeConflict;
  const general = saving.isError && Object.keys(fieldErrors(saving.error)).length === 0;
  return (
    <>
      <form onSubmit={submit} className="rounded-lg border p-4 md:p-6">
        <fieldset
          disabled={!canManage}
          className="m-0 flex min-w-0 flex-col gap-4 border-0 p-0 disabled:opacity-70"
        >
          <RuleFields id={id} value={value} errors={errors} onChange={change} />
          {general && (
            <Problem
              error={saving.error}
              action={
                conflict && onReload !== undefined ? (
                  <Button type="button" variant="outline" size="sm" onClick={onReload}>
                    <RotateCw aria-hidden />
                    {t("autoresp.reload")}
                  </Button>
                ) : undefined
              }
            />
          )}
          {canManage && (
            <div className="flex justify-end gap-2">
              <Button asChild variant="outline" size="sm">
                <Link to={listPath}>{t("autoresp.cancel")}</Link>
              </Button>
              <Button type="submit" size="sm" disabled={!ready}>
                {submitLabel}
              </Button>
            </div>
          )}
        </fieldset>
      </form>
      {canManage && (
        <TestBox rule={value} onRefused={(errs) => setErrors((e) => ({ ...e, ...errs }))} />
      )}
    </>
  );
}

/** A rule's uses and who made and last changed it. */
function History({ rule }: { readonly rule: Rule }) {
  const by = (id: string | null): ReactNode =>
    id !== null && <PersonName id={id} person={rule.people[id] as Person | undefined} />;
  return (
    <dl className="grid grid-cols-[auto_1fr] items-center gap-x-6 gap-y-2 rounded-lg border p-4 text-sm md:p-6">
      <dt className="font-medium text-muted-foreground">{t("autoresp.uses")}</dt>
      <dd className="tabular-nums">{rule.uses.toLocaleString()}</dd>
      <dt className="font-medium text-muted-foreground">{t("autoresp.created")}</dt>
      <dd className="flex flex-wrap items-center gap-x-3">
        <When at={rule.createdAt} />
        {by(rule.createdBy)}
      </dd>
      <dt className="font-medium text-muted-foreground">{t("autoresp.updated")}</dt>
      <dd className="flex flex-wrap items-center gap-x-3">
        <When at={rule.updatedAt} />
        {by(rule.updatedBy)}
      </dd>
    </dl>
  );
}

/** Delete, confirmed in a dialog; the list opens after it. */
function DeleteRule({ rule }: { readonly rule: Rule }) {
  const api = useApi();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const [confirming, setConfirming] = useState(false);
  const remove = useMutation({
    mutationFn: () => api.send<Deleted>("DELETE", rulePath(rule.id)),
    onSuccess: async () => {
      queryClient.removeQueries({ queryKey: ruleKey(rule.id) });
      await queryClient.invalidateQueries({ queryKey: listKey });
      await navigate(listPath, { replace: true });
    },
  });
  return (
    <div className="flex flex-col gap-3">
      {remove.isError && <Problem error={remove.error} />}
      <Button
        variant="outline"
        size="sm"
        className="w-fit"
        disabled={remove.isPending}
        onClick={() => setConfirming(true)}
      >
        <Trash2 aria-hidden />
        {t("autoresp.delete")}
      </Button>
      <AlertDialog open={confirming} onOpenChange={setConfirming}>
        <AlertDialogContent aria-describedby={undefined}>
          <AlertDialogTitle className="break-all">
            {t("autoresp.deleteTitle", { name: rule.name })}
          </AlertDialogTitle>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("autoresp.cancel")}</AlertDialogCancel>
            <AlertDialogAction
              className={buttonVariants({ variant: "destructive" })}
              onClick={() => remove.mutate()}
            >
              {t("autoresp.delete")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
