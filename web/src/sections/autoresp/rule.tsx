import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Trash2 } from "lucide-react";
import { type FormEvent, type ReactNode, useId, useState } from "react";
import { Link, Navigate, useNavigate, useParams } from "react-router";
import type { Deleted, EditRule, Rule, RuleInput, TagRef } from "@/api/gen/autoresp";
import type { Person } from "@/api/gen/people";
import { useApi } from "@/app/api";
import {
  isNotFound,
  latest,
  type RecordForm,
  useInstall,
  useRecordForm,
  useReread,
} from "@/app/form-base";
import { When } from "@/app/list";
import { PersonName } from "@/app/people";
import { useSession } from "@/app/session";
import { ErrorState, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { ChangedBy, ConflictNotice, Problem } from "@/components/form";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button, buttonVariants } from "@/components/ui/button";
import { BackLink } from "./back";
import { RuleFields } from "./fields";
import {
  answerOf,
  capManage,
  emptyRule,
  inputOf,
  listKey,
  listPath,
  ruleId,
  ruleKey,
  ruleOk,
  rulePath,
  rulesPath,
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
        <BackLink />
        <h1 className="break-all font-semibold text-2xl">{title}</h1>
      </div>
      {children}
    </div>
  );
}

const blank = () => emptyRule;
const updatedAt = (rule: Rule) => rule.updatedAt;

/** The rule as sent. */
function sentRule(rule: RuleInput): RuleInput {
  return { ...rule, ...answerOf(rule), name: rule.name.trim(), cooldown: rule.cooldown.trim() };
}

/** A saved rule goes in the cache and the list opens. */
function useSaved() {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const install = useInstall();
  return async (rule: Rule) => {
    await install(ruleKey(rule.id), latest(rule, updatedAt));
    await queryClient.invalidateQueries({ queryKey: listKey });
    await navigate(listPath);
  };
}

/** /m/autoresp/new. */
export function NewRulePage() {
  const api = useApi();
  const onSaved = useSaved();
  const canManage = useCanManage();
  const form = useRecordForm<Rule | null, RuleInput, Rule>({
    current: null,
    fields: blank,
    save: (rule) => api.send<Rule>("POST", rulesPath(), sentRule(rule)),
    onSaved,
  });
  if (!canManage) {
    return <Navigate to={listPath} replace />;
  }
  return (
    <Page title={t("autoresp.new")}>
      <RuleForm form={form} tag={null} submitLabel={t("autoresp.create")} />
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
  const query = useQuery({
    queryKey: ruleKey(id),
    queryFn: ({ signal }) => api.get<Rule>(rulePath(id), signal),
  });
  const gone = isNotFound(query.error);
  if (query.data !== undefined) {
    return <RuleEditor key={id} rule={query.data} gone={gone} />;
  }
  if (query.isPending) {
    return <Loading />;
  }
  return gone ? (
    <Page title={t("state.notFound")} />
  ) : (
    <ErrorState error={query.error} onRetry={() => void query.refetch()} />
  );
}

/** A stored rule's form, history and Delete. A deleted rule stays while it has unsaved edits. */
function RuleEditor({ rule, gone }: { readonly rule: Rule; readonly gone: boolean }) {
  const api = useApi();
  const canManage = useCanManage();
  const form = useRecordForm<Rule, RuleInput>({
    current: rule,
    version: updatedAt,
    gone,
    reread: useReread<Rule>(ruleKey(rule.id)),
    fields: inputOf,
    save: (next, base) => {
      const body: EditRule = { rule: sentRule(next), baseUpdatedAt: base.updatedAt };
      return api.send<Rule>("PATCH", rulePath(rule.id), body);
    },
    onSaved: useSaved(),
  });
  if (gone && !form.edited) {
    return <Page title={t("state.notFound")} />;
  }
  return (
    <Page title={rule.name}>
      <RuleForm
        form={form}
        tag={rule.tag}
        submitLabel={t("autoresp.save")}
        notice={
          <ConflictNotice
            conflict={form.conflict}
            detail={(r) => <ChangedBy by={r.updatedBy} people={r.people} at={r.updatedAt} />}
            onReload={form.reload}
          />
        }
      />
      <History rule={rule} />
      {canManage && <DeleteRule rule={rule} />}
    </Page>
  );
}

/** The fields whose refusal a change may end besides its own: the match type decides whether a
 * pattern is one, reading images what both may be, and a tag that the response isn't used. */
function judgedWith(c: Partial<RuleInput>): (keyof RuleInput)[] {
  if ("imagesIn" in c) {
    return ["matchType", "pattern"];
  }
  if ("tagId" in c) {
    return ["response"];
  }
  return "matchType" in c ? ["pattern"] : [];
}

/** The fields, their buttons and the Test box. A refusal shows at its fields, one naming none
 * above the buttons, as does `notice`. */
function RuleForm<T>({
  form,
  tag,
  submitLabel,
  notice,
}: {
  readonly form: RecordForm<T, RuleInput>;
  /** The saved rule's tag; null for none. */
  readonly tag: TagRef | null;
  readonly submitLabel: string;
  readonly notice?: ReactNode;
}) {
  const canManage = useCanManage();
  const id = useId();
  const { value, errors } = form;
  const ready = ruleOk(value) && form.ready;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (ready) {
      form.submit();
    }
  };
  return (
    <>
      <form onSubmit={submit} className="rounded-lg border p-4 md:p-6">
        <fieldset
          disabled={!canManage || form.saving}
          className="m-0 flex min-w-0 flex-col gap-4 border-0 p-0 disabled:opacity-70"
        >
          <RuleFields
            id={id}
            value={value}
            tag={tag}
            errors={errors}
            onChange={(c) => form.change(c, judgedWith(c))}
          />
          {notice}
          {form.problem !== null && <Problem error={form.problem} />}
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
        <TestBox rule={value} onRefused={(errs) => form.setErrors((e) => ({ ...e, ...errs }))} />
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
