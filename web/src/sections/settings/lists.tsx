import { Check, Lock, RotateCcw, TriangleAlert } from "lucide-react";
import { useState } from "react";
import type { Access, Members, Scope } from "@/api/gen/accessapi";
import type { Group, ScopeList } from "@/api/gen/settingsapi";
import {
  MemberChips,
  memberIds,
  memberNames,
  membersKind,
  membersOf,
  sameMembers,
} from "@/app/access-members";
import { type AccessChange, accessKey, useAccess, useSaveAccess } from "@/app/access-model";
import { type Conflict, type Edits, isConflict, useFormBase, useReread } from "@/app/form-base";
import { landingFrame } from "@/app/landing";
import { sessionPollMs } from "@/app/query";
import { ErrorState } from "@/app/states";
import { t } from "@/app/strings";
import { type FieldErrors, fieldErrors, withoutFields } from "@/components/field-errors";
import { ListPicker } from "@/components/picker";
import { ProblemText } from "@/components/problem-text";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { fieldsOf, ids } from "./model";

// The lists of members on a settings form (ADR 0032 §5): who is in them is the access document's, which
// the form's Save changes along with the settings.

/** Lists changed in the form, by scope, on the document they are saved against. */
interface ListEdits extends Edits<Access | undefined> {
  readonly values: Readonly<Record<string, Members>>;
  /** What another writer gave a list changed here, after a conflict's Reload. */
  readonly elsewhere: Readonly<Record<string, Members>>;
}

const scopeIn = (a: Access | undefined, id: string): Scope | undefined =>
  a?.declarers.flatMap((d) => d.scopes).find((s) => s.id === id);

const nobody: Members = { groups: [], roles: [] };

const membersIn = (a: Access | undefined, id: string) => scopeIn(a, id)?.members ?? nobody;

/** Whether the list `id` is the same in both documents, also in being the default's. */
function unmoved(a: Access | undefined, b: Access | undefined, id: string): boolean {
  const x = scopeIn(a, id);
  const y = scopeIn(b, id);
  return (
    sameMembers(membersIn(a, id), membersIn(b, id)) &&
    x?.changed === y?.changed &&
    (x?.ignored ?? "") === (y?.ignored ?? "")
  );
}

/** `e` with `values`; null without any. */
function withValues(e: ListEdits, values: ListEdits["values"]): ListEdits | null {
  const keys = Object.keys(values);
  const elsewhere = Object.fromEntries(
    Object.entries(e.elsewhere).filter(([id]) => keys.includes(id)),
  );
  return keys.length === 0 ? null : { base: e.base, values, elsewhere };
}

/** The lists of `values` that aren't as `base` has them. */
const unsaved = (values: ListEdits["values"], base: Access | undefined) =>
  Object.fromEntries(
    Object.entries(values).filter(([id, v]) => !sameMembers(v, membersIn(base, id))),
  );

/** What stays unsaved after `sent` saved as `now`, from `e`, the edits by then: what was changed meanwhile, and for a
 * list taken back meanwhile a change back to who was in it before the save. */
function afterSave(e: ListEdits | null, sent: ListEdits, now: Access): ListEdits | null {
  const before = Object.fromEntries(
    Object.keys(sent.values).map((id) => [id, membersIn(sent.base, id)]),
  );
  const values = unsaved({ ...before, ...e?.values }, now);
  return withValues({ base: now, values, elsewhere: e?.elsewhere ?? {} }, values);
}

/** The change that saves `e`: a list that is its default loses its record, so it follows the default. */
function changeOf(e: ListEdits): AccessChange {
  const reset: string[] = [];
  const scopes: { scope: string; groups: string[]; roles: string[] }[] = [];
  for (const [id, v] of Object.entries(e.values)) {
    const s = scopeIn(e.base, id);
    if (s !== undefined && sameMembers(v, s.default) && (s.changed || s.ignored !== "")) {
      reset.push(id);
    } else {
      scopes.push({ scope: id, groups: [...v.groups], roles: [...v.roles] });
    }
  }
  return {
    ...(scopes.length > 0 && { scopes }),
    ...(reset.length > 0 && { resetScopes: reset }),
  };
}

const field = (id: string) => `scopes.${id}`;

export interface Lists {
  /** The document on screen; undefined until it is read. */
  readonly access: Access | undefined;
  /** Why it couldn't be read. */
  readonly error: unknown;
  readonly retry: () => void;
  readonly value: (id: string) => Members;
  readonly edited: (id: string) => boolean;
  readonly elsewhere: (id: string) => Members | undefined;
  readonly change: (id: string, v: Members) => void;
  /** How many lists are changed. */
  readonly changes: number;
  readonly save: () => void;
  readonly saving: boolean;
  /** Why a save failed when neither a list nor the conflict shows it; else null. */
  readonly problem: unknown;
  /** The last save's failure, whatever shows it. */
  readonly refusal: unknown;
  /** Why a list was refused. */
  readonly refused: (id: string) => readonly string[] | undefined;
  /** How many reasons `refused` gives. */
  readonly refusals: number;
  readonly conflict: Conflict<Access | undefined> | null;
  readonly reload: () => Promise<unknown>;
  readonly discard: () => void;
}

const listsOf = (group: Group) => group.sections.flatMap((s) => s.scopes);

/** The access document while `group` has lists. */
function useListAccess(group: Group) {
  return useAccess({ enabled: listsOf(group).length > 0, every: sessionPollMs });
}

/** The lists of a group's form and their changes; `onSaved` after each save. */
export function useLists(group: Group, onSaved: () => void): Lists {
  const query = useListAccess(group);
  const save = useSaveAccess();
  const [refused, setRefused] = useState<FieldErrors>({});
  const form = useFormBase<Access | undefined, ListEdits>({
    current: query.data,
    version: (a) => a?.revision ?? 0,
    same: (e, now) => Object.keys(e.values).every((id) => unmoved(e.base, now, id)),
    save,
    reread: useReread<Access>(accessKey),
    onto: (e, theirs) => {
      const elsewhere = Object.fromEntries(
        Object.keys(e.values)
          .filter((id) => !unmoved(e.base, theirs, id))
          .map((id) => [id, membersIn(theirs, id)]),
      );
      return withValues(
        { ...e, base: theirs, elsewhere: { ...e.elsewhere, ...elsewhere } },
        unsaved(e.values, theirs),
      );
    },
  });
  const { edits, base, conflict } = form;
  const sentLists = Object.keys(edits?.values ?? {});
  const named = fieldErrors(save.error);
  const atList = sentLists.some((id) => named[field(id)] !== undefined);
  return {
    access: base,
    error: query.error,
    retry: () => void query.refetch(),
    value: (id) => edits?.values[id] ?? membersIn(base, id),
    edited: (id) => edits !== null && Object.hasOwn(edits.values, id),
    elsewhere: (id) => edits?.elsewhere[id],
    change: (id, v) => {
      form.edit((e, now) => {
        const from = e ?? { base: now, values: {}, elsewhere: {} };
        return withValues(from, unsaved({ ...from.values, [id]: v }, from.base));
      });
      setRefused((errs) => withoutFields(errs, [field(id)]));
    },
    changes: sentLists.length,
    save: () => {
      if (edits === null || base === undefined || conflict !== null || save.isPending) {
        return;
      }
      const sent: ListEdits = { ...edits, base };
      save.mutate(
        {
          base,
          change: changeOf(sent),
          same: (now) => Object.keys(sent.values).every((id) => unmoved(base, now, id)),
        },
        {
          onSuccess: (saved) => {
            form.edit((e) => afterSave(e, sent, saved));
            setRefused({});
            onSaved();
          },
          onError: (err) => setRefused(fieldErrors(err)),
        },
      );
    },
    saving: save.isPending,
    problem:
      save.error !== null && !atList && !(conflict !== null && isConflict(save.error))
        ? save.error
        : null,
    refusal: save.error,
    refused: (id) => refused[field(id)],
    refusals: sentLists.reduce((n, id) => n + (refused[field(id)]?.length ?? 0), 0),
    conflict,
    reload: () => {
      setRefused({});
      return form.reload();
    },
    discard: () => {
      setRefused({});
      form.discard();
    },
  };
}

/** Whether the viewer may change the list `id`. Not while the stored document isn't in use: nothing of
 * it is taken then. */
const mayEdit = (a: Access | undefined, id: string) =>
  a?.problems.length === 0 && scopeIn(a, id)?.editable === true;

/** Whether nothing of the group can be changed by the viewer: said once, over the form. */
export function useReadOnly(group: Group): boolean {
  const { data } = useListAccess(group);
  const fields = [...fieldsOf(group).values()];
  const lists = listsOf(group);
  return (
    fields.length + lists.length > 0 &&
    fields.every((f) => f.readOnly) &&
    (lists.length === 0 || (data !== undefined && lists.every((l) => !mayEdit(data, l.scope))))
  );
}

interface ListRowProps {
  readonly list: ScopeList;
  readonly lists: Lists;
  readonly showKeys: boolean;
  /** The whole form is read-only, which is said over it. */
  readonly formReadOnly: boolean;
  readonly onChange: (v: Members) => void;
}

/** One list of members: its name on the left; groups and roles, and their state, on the right. */
export function ListRow({ list, lists, showKeys, formReadOnly, onChange }: ListRowProps) {
  const { scope: id, label } = list;
  const { access } = lists;
  const scope = scopeIn(access, id);
  const problems = lists.refused(id);
  const invalid = problems !== undefined;
  return (
    <div
      data-setting={id}
      className={cn(
        landingFrame,
        "-mx-6 grid gap-3 border-l-2 border-transparent px-6 py-1 md:grid-cols-2 md:gap-8",
        lists.edited(id) && "border-l-blue-500",
        lists.elsewhere(id) !== undefined && "border-l-amber-500",
        invalid && "border-l-destructive",
      )}
    >
      <div className="flex min-w-0 flex-col gap-1">
        <span id={ids.label(id)} data-setting-name className="font-medium text-sm outline-none">
          {label}
        </span>
        {showKeys && <code className="text-muted-foreground text-xs">{id}</code>}
      </div>
      <div className="flex min-w-0 flex-col gap-1.5">
        {access === undefined || scope === undefined ? (
          lists.error !== null && access === undefined ? (
            <ErrorState error={lists.error} onRetry={lists.retry} />
          ) : (
            <span className="flex min-h-11 items-center text-muted-foreground text-sm">
              {t("state.loading")}
            </span>
          )
        ) : (
          <>
            {mayEdit(access, id) ? (
              <ListPicker
                {...membersKind(access)}
                id={ids.input(id)}
                labelId={ids.label(id)}
                label={label}
                invalid={invalid}
                describedBy={invalid ? ids.error(id) : undefined}
                value={memberIds(lists.value(id))}
                onChange={(v) => onChange(membersOf(v))}
              />
            ) : (
              <ReadOnlyList id={id} access={access} said={formReadOnly} />
            )}
            <ProblemText id={ids.error(id)} messages={problems} />
            {scope.ignored !== "" && (
              <p className="flex items-center gap-1 text-destructive text-xs">
                <TriangleAlert aria-hidden className="size-3" />
                {t("access.ignored", { reason: scope.ignored })}
              </p>
            )}
            <ListState
              access={access}
              scope={scope}
              label={label}
              value={lists.value(id)}
              edited={lists.edited(id)}
              elsewhere={lists.elsewhere(id)}
              onChange={onChange}
            />
          </>
        )}
      </div>
    </div>
  );
}

function ReadOnlyList({
  id,
  access,
  said,
}: {
  readonly id: string;
  readonly access: Access;
  readonly said: boolean;
}) {
  return (
    <>
      <fieldset
        aria-labelledby={ids.label(id)}
        aria-describedby={said ? undefined : ids.readOnly(id)}
        className="m-0 flex min-h-9 min-w-0 items-center gap-2 rounded-md border border-dashed px-2.5 py-1.5"
      >
        <span className="min-w-0 flex-1">
          <MemberChips access={access} members={membersIn(access, id)} />
        </span>
        <Lock aria-hidden className="size-4 shrink-0 text-muted-foreground" />
      </fieldset>
      {!said && (
        <p id={ids.readOnly(id)} className="text-muted-foreground text-xs">
          {t("settings.readOnly")}
        </p>
      )}
    </>
  );
}

/** Whether the list is changed, its default with Reset, and another writer's value. */
function ListState({
  access,
  scope,
  label,
  value,
  edited,
  elsewhere,
  onChange,
}: {
  readonly access: Access;
  readonly scope: Scope;
  readonly label: string;
  readonly value: Members;
  readonly edited: boolean;
  readonly elsewhere: Members | undefined;
  readonly onChange: (v: Members) => void;
}) {
  const isDefault = sameMembers(value, scope.default);
  return (
    <>
      {elsewhere !== undefined && (
        <div className="flex flex-wrap items-center gap-2 text-amber-700 text-xs dark:text-amber-400">
          <span className="font-medium">
            {t("settings.changedElsewhere", { value: memberNames(access, elsewhere) })}
          </span>
          <Button
            type="button"
            variant="outline"
            size="xs"
            aria-label={t("settings.useTheirsField", { label })}
            onClick={() => onChange(elsewhere)}
          >
            {t("settings.useTheirs")}
          </Button>
        </div>
      )}
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground text-xs">
        {edited && (
          <span className="font-medium text-blue-600 dark:text-blue-400">
            {t("settings.changed", { value: memberNames(access, scope.members) })}
          </span>
        )}
        <span className="inline-flex items-center gap-1">
          {isDefault && !edited && <Check aria-hidden className="size-3" />}
          {t("settings.default", { value: memberNames(access, scope.default) })}
        </span>
        {!isDefault && mayEdit(access, scope.id) && (
          <Button
            type="button"
            variant="outline"
            size="xs"
            aria-label={t("settings.resetField", { label })}
            onClick={() => onChange(scope.default)}
          >
            <RotateCcw aria-hidden />
            {t("settings.reset")}
          </Button>
        )}
      </div>
    </>
  );
}
