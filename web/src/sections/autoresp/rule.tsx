import { useQuery } from "@tanstack/react-query";
import { type ReactNode, useId } from "react";
import { Link, Navigate, useParams } from "react-router";
import type { EditRule, Rule, RuleInput, TagRef } from "@/api/gen/autoresp";
import type { Person } from "@/api/gen/people";
import { useApi } from "@/app/api";
import { useReread } from "@/app/form-base";
import { When } from "@/app/list";
import { PersonName } from "@/app/people";
import {
  DeleteButton,
  type PageForm,
  RecordNotFound,
  RecordPage,
  RecordState,
  useDelete,
  usePageForm,
} from "@/app/record";
import { useSession } from "@/app/session";
import { t } from "@/app/strings";
import { ChangedBy, ConflictNotice, Problem } from "@/components/form";
import { Button } from "@/components/ui/button";
import { Back } from "./back";
import { RuleFields } from "./fields";
import {
  answerOf,
  capManage,
  emptyRule,
  inputOf,
  listPath,
  ruleId,
  ruleKey,
  ruleOk,
  rulePath,
  rules,
  rulesPath,
} from "./model";
import { TestBox } from "./test-box";

// A rule's page: the form for a new or stored rule, its Test box, history and Delete. A viewer
// without autoresp.manage sees the fields disabled and none of the rest.

/** Whether the viewer may change rules. */
function useCanManage(): boolean {
  return useSession().me.caps.includes(capManage);
}

const blank = () => emptyRule;
const updatedAt = (rule: Rule) => rule.updatedAt;

/** The rule as sent. */
function sentRule(rule: RuleInput): RuleInput {
  return { ...rule, ...answerOf(rule), name: rule.name.trim(), cooldown: rule.cooldown.trim() };
}

/** /m/autoresp/new. */
export function NewRulePage() {
  const api = useApi();
  const canManage = useCanManage();
  const form = usePageForm<Rule | null, RuleInput, Rule>({
    kind: rules,
    readOnly: !canManage,
    current: null,
    fields: blank,
    ok: ruleOk,
    save: (rule) => api.send<Rule>("POST", rulesPath(), sentRule(rule)),
    onSaved: (_, open) => open(listPath),
  });
  if (!canManage && !form.guard.leaving.held) {
    return <Navigate to={listPath} replace />;
  }
  return (
    <RecordPage back={<Back />} title={t("autoresp.new")} form={form}>
      <RuleForm form={form} tag={null} readsImages={false} submitLabel={t("autoresp.create")} />
    </RecordPage>
  );
}

/** /m/autoresp/<id>. */
export function RulePage() {
  const id = ruleId(useParams().id);
  return id === undefined ? <RecordNotFound back={<Back />} /> : <RuleView id={id} />;
}

function RuleView({ id }: { readonly id: number }) {
  const api = useApi();
  const query = useQuery({
    queryKey: ruleKey(id),
    queryFn: ({ signal }) => api.get<Rule>(rulePath(id), signal),
  });
  return (
    <RecordState query={query} back={<Back />}>
      {(rule, gone) => <RuleEditor key={id} rule={rule} gone={gone} />}
    </RecordState>
  );
}

/** A stored rule's form, history and Delete. A deleted rule stays while it has unsaved edits. */
function RuleEditor({ rule, gone }: { readonly rule: Rule; readonly gone: boolean }) {
  const api = useApi();
  const canManage = useCanManage();
  const form = usePageForm<Rule, RuleInput, Rule>({
    kind: rules,
    readOnly: !canManage,
    current: rule,
    version: updatedAt,
    gone,
    reread: useReread<Rule>(ruleKey(rule.id)),
    fields: inputOf,
    ok: ruleOk,
    save: (next, base) => {
      const body: EditRule = { rule: sentRule(next), baseUpdatedAt: base.updatedAt };
      return api.send<Rule>("PATCH", rulePath(rule.id), body);
    },
    onSaved: (_, open) => open(listPath),
  });
  const remove = useDelete(rules, rule, form);
  if (gone && !form.edited) {
    return <RecordNotFound back={<Back />} />;
  }
  return (
    <RecordPage back={<Back />} title={rule.name} form={form}>
      <RuleForm
        form={form}
        tag={rule.tag}
        readsImages={rule.readImages}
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
      {canManage && (
        <div className="flex flex-col gap-3">
          {remove.isError && <Problem error={remove.error} />}
          <DeleteButton
            remove={remove}
            label={t("autoresp.delete")}
            title={t("autoresp.deleteTitle", { name: rule.name })}
          />
        </div>
      )}
    </RecordPage>
  );
}

/** The fields whose refusal a change may end besides its own: the match type decides whether a
 * pattern is one, reading images and logs what both may be, and a tag that the response isn't used. */
function judgedWith(c: Partial<RuleInput>): (keyof RuleInput)[] {
  if ("readImages" in c || "readLogs" in c) {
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
  readsImages,
  submitLabel,
  notice,
}: {
  readonly form: PageForm<T, RuleInput>;
  /** The saved rule's tag; null for none. */
  readonly tag: TagRef | null;
  /** Whether the saved rule reads images. */
  readonly readsImages: boolean;
  readonly submitLabel: string;
  readonly notice?: ReactNode;
}) {
  const canManage = useCanManage();
  const id = useId();
  const { value, errors } = form;
  return (
    <>
      <form {...form.element} className="rounded-lg border p-4 md:p-6">
        <fieldset
          disabled={!canManage || form.saving}
          className="m-0 flex min-w-0 flex-col gap-4 border-0 p-0 disabled:opacity-70"
        >
          <RuleFields
            id={id}
            value={value}
            tag={tag}
            readsImages={readsImages}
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
              <Button type="submit" size="sm" disabled={!form.ready}>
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
