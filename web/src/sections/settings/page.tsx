import { useMutation, useQueryClient } from "@tanstack/react-query";
import { CircleAlert, RotateCw, TriangleAlert } from "lucide-react";
import { type ComponentType, Fragment, useEffect, useId, useRef, useState } from "react";
import { Navigate, NavLink, useBlocker, useLocation, useParams } from "react-router";
import type { FeatureModule, Modules } from "@/api/gen/dashboard";
import type { Field, Group, Index, Patch } from "@/api/gen/settingsapi";
import { CodeConflict, CodeValidation } from "@/api/gen/webapi";
import { ApiError, useApi } from "@/app/api";
import { formatStarted } from "@/app/format";
import { modeLabel } from "@/app/health";
import type { SectionNavProps } from "@/app/sections";
import { ErrorState, errorText, Loading } from "@/app/states";
import { relativeTime, t } from "@/app/strings";
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/components/ui/alert";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { SidebarMenuSub, SidebarMenuSubButton, SidebarMenuSubItem } from "@/components/ui/sidebar";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { FieldRow } from "./fields";
import { HoneypotCard } from "./honeypot-card";
import {
  afterSave,
  type Draft,
  draftSize,
  dropKey,
  type FormValue,
  fieldsOf,
  formValue,
  groupFromData,
  groupPath,
  groupsKey,
  mapProblems,
  type Problems,
  type RowsChange,
  rebase,
  remapItems,
  sameValue,
  viaLabel,
  wireValue,
  withGroup,
  withoutKey,
  withoutPaths,
} from "./model";
import {
  ModeControl,
  ModeSaveBar,
  modeField,
  modulesGroup,
  modulesGroupOf,
  RestartBanner,
  shownMode,
  useCanRestart,
  useModeDraft,
  useModules,
} from "./modes";
import { ModulesPage } from "./modules-page";
import { groupsQuery, useGroups, usePickers } from "./queries";
import { ScopeRow } from "./scope-row";

/** The section's entries in the navigation: one per group, from the API. */
export function SettingsNav({ onNavigate }: SectionNavProps) {
  const groups = useGroups();
  const { pathname } = useLocation();
  if (groups.data === undefined || groups.data.groups.length === 0) {
    return null;
  }
  return (
    <SidebarMenuSub>
      {groups.data.groups.map((g) => {
        const to = `/m/settings/${g.name}`;
        return (
          <SidebarMenuSubItem key={g.name}>
            <SidebarMenuSubButton asChild isActive={pathname === to}>
              <NavLink to={to} onClick={onNavigate}>
                <span>{g.title}</span>
              </NavLink>
            </SidebarMenuSubButton>
          </SidebarMenuSubItem>
        );
      })}
    </SidebarMenuSub>
  );
}

/** /m/settings: the first group. */
export function SettingsIndex() {
  const groups = useGroups();
  if (groups.data !== undefined) {
    const first = groups.data.groups[0];
    return first === undefined ? (
      <h1 className="font-semibold text-2xl">{t("settings.noGroups")}</h1>
    ) : (
      <Navigate to={first.name} replace />
    );
  }
  return groups.isPending ? (
    <Loading />
  ) : (
    <ErrorState error={groups.error} onRetry={() => void groups.refetch()} />
  );
}

/** /m/settings/:group: one group's form. */
export function GroupPage() {
  const { group: name } = useParams();
  const groups = useGroups();
  if (groups.data === undefined) {
    return groups.isPending ? (
      <FormSkeleton />
    ) : (
      <ErrorState error={groups.error} onRetry={() => void groups.refetch()} />
    );
  }
  if (name === modulesGroup) {
    return <ModulesPage />;
  }
  const group = groups.data.groups.find((g) => g.name === name);
  if (group === undefined) {
    return <h1 className="font-semibold text-2xl">{t("state.notFound")}</h1>;
  }
  return <GroupForm key={group.name} current={group} />;
}

function FormSkeleton() {
  return (
    <div role="status" className="mx-auto flex max-w-5xl flex-col gap-6">
      <span className="sr-only">{t("state.loading")}</span>
      <Skeleton className="h-8 w-48" />
      <Skeleton className="h-40 w-full" />
      <Skeleton className="h-64 w-full" />
    </div>
  );
}

const showKeysStorage = "kei-kun.settings.showKeys";

/** Show keys, kept in the browser when it allows storage. */
function useShowKeys(): [boolean, (v: boolean) => void] {
  const [show, setShow] = useState(() => {
    try {
      return window.localStorage.getItem(showKeysStorage) === "1";
    } catch {
      return false;
    }
  });
  return [
    show,
    (v) => {
      setShow(v);
      try {
        window.localStorage.setItem(showKeysStorage, v ? "1" : "0");
      } catch {
        // Storage refused (private mode, quota): the choice lasts for this page.
      }
    },
  ];
}

/** Confirms leaving with unsaved changes: in-app navigation by dialog, closing the tab by the
 * browser's own prompt. */
function useLeaveGuard(dirty: boolean) {
  const blocker = useBlocker(
    ({ currentLocation, nextLocation }) =>
      dirty && currentLocation.pathname !== nextLocation.pathname,
  );
  useEffect(() => {
    if (!dirty) {
      return;
    }
    const onUnload = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener("beforeunload", onUnload);
    return () => window.removeEventListener("beforeunload", onUnload);
  }, [dirty]);
  return blocker;
}

/** What a preview gets: the form's value of one of the group's settings, unsaved changes included. */
export interface PreviewProps {
  readonly setting: (key: string) => FormValue;
}

/** Previews shown under a setting, by "<group>.<key>". */
const previews: Readonly<Record<string, ComponentType<PreviewProps>>> = {
  "antispam.honeypot_notice": HoneypotCard,
};

/** A save's outcome to report: a new revision, or none when nothing changed. */
interface Saved {
  readonly version: number;
  readonly noChange: boolean;
}

/** A refused save: the group now stored, when the server sent it, and whether a Reload that
 * had to fetch it failed. */
interface Conflict {
  readonly group: Group | undefined;
  readonly reloadFailed: boolean;
}

const empty = (base: Group): Draft => ({ base, values: {}, reset: [], elsewhere: {} });

function isCode(err: unknown, status: number, code: string): err is ApiError {
  return err instanceof ApiError && err.status === status && err.code === code;
}

/**
 * A group's form. Changes are kept against the revision they were made on; Save sends them with
 * that revision, and changes made while a save is in flight (taking one back included) stay for
 * the next one. A conflict offers Reload, which moves the changes onto the stored revision and
 * marks the keys the other
 * writer changed too; nothing is sent again on its own. Problems from a refused save show at
 * their fields (following records items as they move), the rest in a summary, and focus moves to
 * the first.
 */
function GroupForm({ current }: { readonly current: Group }) {
  const api = useApi();
  const queryClient = useQueryClient();
  const [draft, setDraft] = useState<Draft | null>(null);
  const [problems, setProblems] = useState<Problems | null>(null);
  const [fromSave, setFromSave] = useState(false);
  const [conflict, setConflict] = useState<Conflict | null>(null);
  const [saved, setSaved] = useState<Saved | null>(null);
  const [showKeys, setShowKeys] = useShowKeys();
  const [focusError, setFocusError] = useState(0);
  const formRef = useRef<HTMLFormElement>(null);
  const summaryRef = useRef<HTMLDivElement>(null);
  const showKeysId = useId();
  // The draft as last rendered, for a save's answer arriving after the changes were taken back.
  const draftRef = useRef(draft);
  draftRef.current = draft;

  const group = draft?.base ?? current;
  const fields = group.sections.flatMap((s) => s.fields);
  const kinds = new Set(fields.flatMap((f) => [f.kind, ...f.items.map((i) => i.kind)]));
  const pickers = usePickers(
    kinds.has("channel") || kinds.has("channels"),
    kinds.has("role") || kinds.has("roles"),
  );
  // Until a save or an edit, the stored document's own problems show.
  const stored = mapProblems(group, group.problems);
  const shown = problems ?? stored;
  const changes = draftSize(draft);
  const blocker = useLeaveGuard(changes > 0);

  // With every change taken back, the stored document's problems show again.
  useEffect(() => {
    if (draft === null) {
      setProblems(null);
      setFromSave(false);
    }
  }, [draft]);

  /** Puts `g` in the cache unless it holds a later revision; returns the group cached now. */
  const install = async (g: Group): Promise<Group> => {
    await queryClient.cancelQueries({ queryKey: groupsKey });
    const index = queryClient.setQueryData<Index>(groupsKey, (old) => withGroup(old, g));
    return index?.groups.find((x) => x.name === g.name) ?? g;
  };

  const save = useMutation({
    mutationFn: (sent: Draft) => {
      const byKey = fieldsOf(sent.base);
      const values: Record<string, unknown> = {};
      for (const [k, v] of Object.entries(sent.values)) {
        const f = byKey.get(k);
        if (f !== undefined) {
          values[k] = wireValue(f, v);
        }
      }
      const body: Patch = { baseVersion: sent.base.version, values, reset: [...sent.reset] };
      return api.send<Group>("PATCH", groupPath(sent.base.name), body);
    },
    onSuccess: async (g, sent) => {
      await install(g);
      // Changes made while the save was in flight move onto the saved revision.
      setDraft((d) => afterSave(d, sent, g));
      setProblems(null);
      setFromSave(false);
      setSaved({ version: g.version, noChange: g.version === sent.base.version });
    },
    onError: (err, sent) => {
      if (isCode(err, 409, CodeConflict)) {
        setConflict({ group: groupFromData(err.data), reloadFailed: false });
      } else if (isCode(err, 422, CodeValidation) && draftRef.current !== null) {
        const fieldErrors =
          err.fields.length > 0
            ? err.fields
            : [
                {
                  field: "",
                  code: err.code,
                  message: err.message !== "" ? err.message : t("error.generic"),
                },
              ];
        setProblems(mapProblems(sent.base, fieldErrors));
        setFromSave(true);
        setFocusError((n) => n + 1);
      }
    },
  });

  useEffect(() => {
    if (focusError === 0) {
      return;
    }
    const first = formRef.current?.querySelector<HTMLElement>(
      '[aria-invalid="true"]:not(:disabled)',
    );
    (first ?? summaryRef.current)?.focus();
  }, [focusError]);

  const fieldValue = (f: Field): FormValue => {
    if (draft !== null && Object.hasOwn(draft.values, f.key)) {
      return draft.values[f.key] ?? null;
    }
    return formValue(f, draft?.reset.includes(f.key) === true ? f.default : f.value);
  };

  const setting = (key: string): FormValue => {
    const f = fields.find((x) => x.key === key);
    return f === undefined ? null : fieldValue(f);
  };

  const touch = (update: (p: Problems) => Problems) => {
    setSaved(null);
    setProblems((p) => update(p ?? stored));
  };

  const edit = (f: Field, v: FormValue, change?: RowsChange) => {
    setDraft((d) => {
      const base = d ?? empty(current);
      const values = { ...base.values };
      if (sameValue(f, v, formValue(f, f.value))) {
        delete values[f.key];
      } else {
        values[f.key] = v;
      }
      const next = { ...base, values, reset: base.reset.filter((k) => k !== f.key) };
      return draftSize(next) === 0 ? null : next;
    });
    touch((p) =>
      change === undefined
        ? withoutKey(p, f.key)
        : change.kind === "rows"
          ? remapItems(p, f.key, change.from)
          : withoutPaths(p, change.paths),
    );
  };

  const reset = (f: Field) => {
    setDraft((d) => {
      const base = d ?? empty(current);
      const values = { ...base.values };
      delete values[f.key];
      return { ...base, values, reset: [...base.reset.filter((k) => k !== f.key), f.key] };
    });
    touch((p) => withoutKey(p, f.key));
  };

  const takeTheirs = (f: Field) => {
    setDraft((d) => (d === null ? null : dropKey(d, f.key)));
    touch((p) => withoutKey(p, f.key));
  };

  const discard = () => {
    setDraft(null);
    setProblems(null);
    setFromSave(false);
    setConflict(null);
    save.reset();
  };

  const reload = async () => {
    let theirs = conflict?.group;
    if (theirs !== undefined) {
      theirs = await install(theirs);
    } else {
      try {
        await queryClient.cancelQueries({ queryKey: groupsKey });
        const index = await queryClient.fetchQuery({ ...groupsQuery(api), staleTime: 0 });
        theirs = index.groups.find((g) => g.name === group.name);
      } catch {
        setConflict({ group: undefined, reloadFailed: true });
        return;
      }
    }
    if (theirs === undefined) {
      setConflict({ group: undefined, reloadFailed: true });
      return;
    }
    const next = theirs;
    setDraft((d) => (d === null ? null : rebase(d, next, true)));
    setProblems(null);
    setFromSave(false);
    setConflict(null);
    save.reset();
  };

  const submit = () => {
    if (draft === null || save.isPending || conflict !== null) {
      return;
    }
    setSaved(null);
    save.mutate(draft);
  };

  const otherError =
    save.error !== null &&
    !isCode(save.error, 409, CodeConflict) &&
    !isCode(save.error, 422, CodeValidation)
      ? save.error
      : null;

  return (
    <form
      ref={formRef}
      noValidate
      aria-labelledby="settings-title"
      className="mx-auto flex max-w-5xl flex-col gap-6 pb-4"
      onSubmit={(e) => {
        e.preventDefault();
        submit();
      }}
    >
      <div className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h1 id="settings-title" className="font-semibold text-2xl">
            {group.title}
          </h1>
          <div className="flex items-center gap-2">
            <Switch id={showKeysId} checked={showKeys} onCheckedChange={setShowKeys} />
            <label htmlFor={showKeysId} className="text-muted-foreground text-sm">
              {t("settings.showKeys")}
            </label>
          </div>
        </div>
        <RevisionLine group={group} showKeys={showKeys} />
      </div>

      <GroupMode group={group} />

      {conflict !== null && (
        <Alert role="alert" className="border-amber-500/40 bg-amber-500/10">
          <TriangleAlert aria-hidden className="text-amber-700 dark:text-amber-400" />
          <AlertTitle>
            {conflict.group === undefined
              ? t("settings.conflictUnknown")
              : t("settings.conflict", { revision: conflict.group.version })}
          </AlertTitle>
          {(conflict.reloadFailed || conflict.group !== undefined) && (
            <AlertDescription>
              {conflict.reloadFailed
                ? t("settings.reloadFailed")
                : conflict.group !== undefined && writtenLine(conflict.group)}
            </AlertDescription>
          )}
          <AlertAction>
            <Button type="button" variant="outline" size="sm" onClick={() => void reload()}>
              <RotateCw aria-hidden />
              {conflict.reloadFailed ? t("state.retry") : t("settings.reload")}
            </Button>
          </AlertAction>
        </Alert>
      )}

      {shown.count > 0 && (
        <Alert
          ref={summaryRef}
          tabIndex={-1}
          role={fromSave ? "alert" : undefined}
          variant="destructive"
          className="border-destructive/40"
        >
          <CircleAlert aria-hidden />
          <AlertTitle>
            {fromSave ? t("settings.problems", { count: shown.count }) : t("settings.invalid")}
          </AlertTitle>
          {shown.general.length > 0 && (
            <AlertDescription>
              <ul className="list-disc pl-4">
                {shown.general.map((m, i) => (
                  // biome-ignore lint/suspicious/noArrayIndexKey: messages can repeat and never reorder
                  <li key={i}>{m}</li>
                ))}
              </ul>
            </AlertDescription>
          )}
        </Alert>
      )}

      {otherError !== null && <ErrorState title={t("settings.notSaved")} error={otherError} />}

      {group.sections.map((s) => (
        <Card key={s.title}>
          <CardHeader>
            <CardTitle>
              <h2>{s.title}</h2>
            </CardTitle>
          </CardHeader>
          <CardContent className="gap-6">
            {s.fields.map((f) => {
              const Preview = previews[`${group.name}.${f.key}`];
              return (
                <Fragment key={f.key}>
                  <FieldRow
                    field={f}
                    value={fieldValue(f)}
                    edited={draft !== null && Object.hasOwn(draft.values, f.key)}
                    resetQueued={draft?.reset.includes(f.key) === true}
                    elsewhere={
                      draft !== null && Object.hasOwn(draft.elsewhere, f.key)
                        ? { value: draft.elsewhere[f.key] }
                        : undefined
                    }
                    problems={shown}
                    saving={save.isPending}
                    showKeys={showKeys}
                    pickers={pickers}
                    onChange={(v, change) => edit(f, v, change)}
                    onReset={() => reset(f)}
                    onUseTheirs={() => takeTheirs(f)}
                  />
                  {Preview !== undefined && <Preview setting={setting} />}
                </Fragment>
              );
            })}
            {s.scopes.map((l) => (
              <ScopeRow key={l.scope} line={l} showKeys={showKeys} />
            ))}
          </CardContent>
        </Card>
      ))}

      <p role="status" className="sr-only">
        {saved === null
          ? ""
          : saved.noChange
            ? t("settings.noChanges")
            : t("settings.saved", { revision: saved.version })}
      </p>

      {(changes > 0 || saved !== null) && (
        <section
          aria-label={t("settings.saveBar")}
          className="sticky bottom-4 z-10 mx-auto flex w-full max-w-lg items-center gap-2 rounded-xl border bg-popover py-2 pr-2 pl-4 shadow-lg"
        >
          <span
            aria-hidden
            className={changes > 0 ? "size-2 shrink-0 rounded-full bg-blue-500" : "hidden"}
          />
          <div className="flex min-w-0 flex-1 flex-col text-sm">
            <span className="font-medium">
              {changes > 0
                ? t("settings.unsaved", { count: changes })
                : saved?.noChange === true
                  ? t("settings.noChanges")
                  : t("settings.saved", { revision: saved?.version ?? group.version })}
            </span>
            {fromSave && shown.count > 0 && (
              <span className="text-destructive text-xs">
                {t("settings.problems", { count: shown.count })}
              </span>
            )}
            {otherError !== null && (
              <span className="truncate text-destructive text-xs">{errorText(otherError)}</span>
            )}
          </div>
          {changes > 0 && (
            <>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                disabled={save.isPending}
                onClick={discard}
              >
                {t("settings.discard")}
              </Button>
              <Button type="submit" size="sm" disabled={save.isPending || conflict !== null}>
                {save.isPending ? t("settings.saving") : t("settings.save")}
              </Button>
            </>
          )}
        </section>
      )}

      <AlertDialog
        open={blocker.state === "blocked"}
        onOpenChange={(open) => {
          if (!open && blocker.state === "blocked") {
            blocker.reset();
          }
        }}
      >
        <AlertDialogContent aria-describedby={undefined}>
          <AlertDialogTitle>{t("settings.leaveTitle")}</AlertDialogTitle>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("settings.stay")}</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => {
                if (blocker.state === "blocked") {
                  blocker.proceed();
                }
              }}
            >
              {t("settings.leave")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </form>
  );
}

/**
 * A group's mode and restart: for a feature module's own group, its mode control (read-only without
 * settings.modules and settings.protected) and what a restart changes; for any group whose saved
 * change waits for a restart, the restart banner.
 */
function GroupMode({ group }: { readonly group: Group }) {
  const groups = useGroups();
  const field = modeField(modulesGroupOf(groups.data), group.module);
  const modules = useModules(field !== undefined || group.restart);
  const feature = modules.data?.features.find((f) => f.name === group.module);
  if (field === undefined || feature === undefined) {
    return group.restart ? (
      <RestartBanner modules={modules.data} changed={changedFor(modules.data, group.module)} />
    ) : null;
  }
  return <ModeCard feature={feature} readOnly={field.readOnly} modules={modules.data} />;
}

/** The label of `module` when a restart changes its mode; none otherwise. */
function changedFor(modules: Modules | undefined, module: string): string[] {
  const f = modules?.features.find((x) => x.name === module);
  return f !== undefined && f.stored !== f.running ? [f.label] : [];
}

interface ModeCardProps {
  readonly feature: FeatureModule;
  readonly readOnly: boolean;
  readonly modules: Modules | undefined;
}

function ModeCard({ feature, readOnly, modules }: ModeCardProps) {
  const draft = useModeDraft();
  const canRestart = useCanRestart(modules);
  const changed = feature.stored !== feature.running;
  return (
    <>
      {changed && <RestartBanner modules={modules} changed={[feature.label]} />}
      <Card>
        <CardHeader>
          <CardTitle>
            <h2>{t("modes.mode")}</h2>
          </CardTitle>
        </CardHeader>
        <CardContent className="flex flex-col gap-3">
          <div className="flex flex-wrap items-center gap-3">
            <ModeControl
              module={feature.name}
              label={feature.label}
              modes={feature.modes}
              value={shownMode(draft.draft, feature)}
              readOnly={readOnly || draft.save.isPending}
              onChange={(m) => draft.set(feature, m)}
              offNote={feature.offNote}
            />
            {readOnly && <Badge variant="secondary">{t("modes.readOnly")}</Badge>}
            {changed && (
              <span className="text-amber-700 text-xs dark:text-amber-400">
                {t("modes.atRestart", { mode: modeLabel(feature.stored) })}
              </span>
            )}
          </div>
          {!readOnly && (
            <ModeSaveBar
              count={draft.count}
              saving={draft.save.isPending}
              error={draft.save.error}
              saved={draft.save.isSuccess}
              restartError={draft.restart.error}
              discardable={draft.discardable}
              canRestart={canRestart}
              onDiscard={draft.discard}
              onSave={draft.submit}
            />
          )}
        </CardContent>
      </Card>
    </>
  );
}

/** How and when the group's revision was written: "cli · 2 minutes ago"; "" for a group never
 * saved. */
function writtenLine(group: Group): string {
  const via = viaLabel(group.via);
  const when = group.updatedAt !== null ? relativeTime(group.updatedAt, Date.now()) : "";
  return via !== "" && when !== "" ? t("settings.viaWhen", { via, when }) : via !== "" ? via : when;
}

function RevisionLine({ group, showKeys }: { readonly group: Group; readonly showKeys: boolean }) {
  const line = writtenLine(group);
  return (
    <div className="flex flex-wrap items-center gap-2 text-muted-foreground text-xs">
      <Badge variant="secondary">{t("settings.revision", { revision: group.version })}</Badge>
      {line !== "" && (
        <span title={group.updatedAt !== null ? formatStarted(group.updatedAt) : undefined}>
          {line}
        </span>
      )}
      {showKeys && <code>{group.name}</code>}
    </div>
  );
}
