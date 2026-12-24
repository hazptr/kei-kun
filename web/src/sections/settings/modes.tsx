import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { RotateCw, TriangleAlert } from "lucide-react";
import { useEffect, useState } from "react";
import {
  CapSetup,
  type FeatureModule,
  type Modules,
  PathModules,
  PathRestart,
} from "@/api/gen/dashboard";
import type { Field, Group, Index, Patch } from "@/api/gen/settingsapi";
import { useApi } from "@/app/api";
import { useNow } from "@/app/clock";
import { type Conflict, type Edits, isConflict, useFormBase } from "@/app/form-base";
import { modeLabel } from "@/app/health";
import { statusKey } from "@/app/query";
import { useSession } from "@/app/session";
import { errorText } from "@/app/states";
import { list, t } from "@/app/strings";
import { ConflictNotice } from "@/components/form";
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/components/ui/alert";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { groupFromData, groupPath, groupsKey, writtenLine } from "./model";
import { useGroups, useInstallGroup, useRereadGroup } from "./queries";

/** The settings group holding each feature module's mode (ADR 0020 §3). */
export const modulesGroup = "modules";

export const modulesKey = ["modules"] as const;

/** GET /api/modules: the feature modules' modes, the core services, the restart's state. */
export function useModules(enabled = true) {
  const api = useApi();
  return useQuery({
    queryKey: modulesKey,
    queryFn: ({ signal }) => api.get<Modules>(PathModules, signal),
    enabled,
  });
}

/** The modules group in the index, if the viewer sees it. */
export function modulesGroupOf(index: Index | undefined): Group | undefined {
  return index?.groups.find((g) => g.name === modulesGroup);
}

/** The modules group's field for a feature module: its stored mode, choices and whether the
 * viewer may change it (settings.modules and settings.protected). */
export function modeField(group: Group | undefined, module: string): Field | undefined {
  return group?.sections.flatMap((s) => s.fields).find((f) => f.key === module);
}

/** Whether the viewer may restart the bot: dashboard.setup, under a restart policy that starts it
 * again. */
export function useCanRestart(modules: Modules | undefined): boolean {
  const { me } = useSession();
  return modules?.restart.available === true && me.caps.includes(CapSetup);
}

/** A feature module's stored mode: the group's, which a save's base is, so the control never shows
 * another version than the one saved against; /api/modules' while the group isn't there. */
export function storedMode(group: Group | undefined, f: FeatureModule): string {
  return groupMode(group, f.name) ?? f.stored;
}

/** The mode a module has in the group: Off when its value doesn't read. */
function groupMode(group: Group | undefined, module: string): string | undefined {
  if (group?.problems.some((p) => p.field === module) === true) {
    return modeOff;
  }
  const value = modeField(group, module)?.value;
  return typeof value === "string" ? value : undefined;
}

/** The labels of the feature modules whose stored mode a restart applies. */
export function changedModules(modules: Modules | undefined): string[] {
  return (modules?.features ?? []).filter((f) => f.stored !== f.running).map((f) => f.label);
}

/** The restart under way, shared by every restart control: the start (restart.startedAt) of the
 * process it replaces; null when none is. */
const restartingKey = ["restarting"] as const;

/** How often a restart under way asks whether the bot is back. */
export const restartPollMs = 2_000;

/** POST /api/restart; the bot answers 202 and goes down for a restart, which useRestarting then
 * follows. */
export function useRestart() {
  const api = useApi();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async () => {
      const before = await queryClient.ensureQueryData({
        queryKey: modulesKey,
        queryFn: ({ signal }) => api.get<Modules>(PathModules, signal),
      });
      await api.send<unknown>("POST", PathRestart, {});
      queryClient.setQueryData<string | null>(restartingKey, before.restart.startedAt);
    },
  });
}

/**
 * Whether a restart is under way: it polls GET /api/modules until another process answers (its
 * restart.startedAt changed; failures while the bot is down are expected), then reloads the
 * modules, the groups and the status.
 */
export function useRestarting(): boolean {
  const api = useApi();
  const queryClient = useQueryClient();
  const { data: before } = useQuery<string | null>({
    queryKey: restartingKey,
    queryFn: () => null,
    initialData: null,
    staleTime: Number.POSITIVE_INFINITY,
    enabled: false,
  });
  const poll = useQuery({
    queryKey: [...restartingKey, before],
    queryFn: ({ signal }) => api.get<Modules>(PathModules, signal),
    enabled: before !== null,
    refetchInterval: restartPollMs,
    retry: false,
    gcTime: 0,
  });
  const back = before !== null && poll.data !== undefined && poll.data.restart.startedAt !== before;
  useEffect(() => {
    if (back) {
      queryClient.setQueryData<string | null>(restartingKey, null);
      void queryClient.invalidateQueries({ queryKey: modulesKey });
      void queryClient.invalidateQueries({ queryKey: groupsKey });
      void queryClient.invalidateQueries({ queryKey: statusKey });
    }
  }, [back, queryClient]);
  return before !== null && !back;
}

/** A save's changes to the modules group: modes by module, keys reset. */
export interface ModesPatch {
  readonly values: Readonly<Record<string, string>>;
  readonly reset: readonly string[];
}

/**
 * The modules group's problem keys as a save corrects them: a feature module's value that doesn't
 * read to the mode it is shown in (Off), a key no module has reset. Every save of the group is
 * refused while one is stored.
 */
export function problemFixes(group: Group | undefined): ModesPatch {
  const values: Record<string, string> = {};
  const reset: string[] = [];
  for (const p of group?.problems ?? []) {
    if (p.field === "" || Object.hasOwn(values, p.field) || reset.includes(p.field)) {
      continue;
    }
    if (modeField(group, p.field) !== undefined) {
      values[p.field] = modeOff;
    } else {
      reset.push(p.field);
    }
  }
  return { values, reset };
}

/** The mode a feature module whose stored value doesn't read is in. */
const modeOff = "off";

/** Saves feature modules' modes against `base` (PATCH of the modules group, audited as any settings
 * change). A conflict's group replaces the one shown. */
function useSaveModes() {
  const api = useApi();
  const queryClient = useQueryClient();
  const install = useInstallGroup();
  return useMutation({
    mutationFn: async ({ base, values, reset }: ModesPatch & { readonly base: Group }) => {
      const body: Patch = { baseVersion: base.version, values: { ...values }, reset: [...reset] };
      let saved: Group;
      try {
        saved = await api.send<Group>("PATCH", groupPath(modulesGroup), body);
      } catch (err) {
        const theirs = isConflict(err) ? groupFromData(err.data) : undefined;
        if (theirs !== undefined) {
          await install(theirs);
        }
        throw err;
      }
      await install(saved);
      await queryClient.invalidateQueries({ queryKey: modulesKey });
      await queryClient.invalidateQueries({ queryKey: groupsKey });
    },
  });
}

interface ModeControlProps {
  readonly module: string;
  /** The label naming the control ("Anti-spam"). */
  readonly label: string;
  readonly modes: readonly string[];
  readonly value: string;
  readonly readOnly: boolean;
  readonly onChange: (mode: string) => void;
  /** What Off leaves behind, shown under the control while it shows Off; "" for nothing. */
  readonly offNote?: string;
  /** What the module does, shown while it shows On; "" for nothing. */
  readonly onNote?: string;
}

/** A feature module's mode: one toggle per mode it offers; read-only shows them disabled. Under
 * Off and On, the module's note for it. */
export function ModeControl(p: ModeControlProps) {
  const { module, label, modes, value, readOnly, onChange } = p;
  const note = (value === "off" ? p.offNote : value === "on" ? p.onNote : "") ?? "";
  const noteId = `mode-note-${module}`;
  const group = (
    <ToggleGroup
      type="single"
      variant="outline"
      size="sm"
      spacing={0}
      value={value}
      disabled={readOnly}
      aria-label={t("modes.modeOf", { module: label })}
      aria-describedby={note !== "" ? noteId : undefined}
      data-module={module}
      onValueChange={(v) => {
        if (v !== "") {
          onChange(v);
        }
      }}
    >
      {modes.map((m) => (
        <ToggleGroupItem key={m} value={m} className="px-3">
          {modeLabel(m)}
        </ToggleGroupItem>
      ))}
    </ToggleGroup>
  );
  // One tree with or without the note, so choosing a mode doesn't remount the group (and lose focus).
  return (
    <div className="flex flex-col items-start gap-1">
      {group}
      {note !== "" && (
        <p id={noteId} className="text-muted-foreground text-xs">
          {note}
        </p>
      )}
    </div>
  );
}

interface ConfirmProps {
  readonly open: boolean;
  readonly title: string;
  readonly action: string;
  readonly onOpenChange: (open: boolean) => void;
  readonly onConfirm: () => void;
}

/** The confirmation every restart goes through. */
export function ConfirmRestart({ open, title, action, onOpenChange, onConfirm }: ConfirmProps) {
  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent aria-describedby={undefined}>
        <AlertDialogTitle>{title}</AlertDialogTitle>
        <AlertDialogFooter>
          <AlertDialogCancel>{t("modes.cancel")}</AlertDialogCancel>
          <AlertDialogAction onClick={onConfirm}>{action}</AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

interface RestartBannerProps {
  readonly modules: Modules | undefined;
  /** Names the modules whose mode changes (the Features page, a feature module's page); a
   * settings fix alone gives the title without names. */
  readonly changed: readonly string[];
}

/**
 * Restart required: the modules a restart changes, and Restart behind a confirmation for a viewer
 * with dashboard.setup when the restart policy starts the bot again; otherwise a restart of the
 * container is asked for.
 */
export function RestartBanner({ modules, changed }: RestartBannerProps) {
  const canRestart = useCanRestart(modules);
  const restart = useRestart();
  const done = useRestarting();
  const [confirm, setConfirm] = useState(false);
  return (
    <Alert role="status" className="border-amber-500/40 bg-amber-500/10">
      <TriangleAlert aria-hidden className="text-amber-700 dark:text-amber-400" />
      <AlertTitle>
        {done
          ? t("modes.restarting")
          : changed.length > 0
            ? t("modes.restartRequiredFor", { modules: list(changed) })
            : t("modes.restartRequired")}
      </AlertTitle>
      {!done && (restart.isError || modules?.restart.available === false) && (
        <AlertDescription>
          {restart.isError
            ? `${t("modes.restartFailed")}: ${errorText(restart.error)}`
            : t("modes.restartManual")}
        </AlertDescription>
      )}
      {canRestart && !done && (
        <AlertAction>
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={restart.isPending}
            onClick={() => {
              restart.reset();
              setConfirm(true);
            }}
          >
            <RotateCw aria-hidden />
            {t("modes.restart")}
          </Button>
        </AlertAction>
      )}
      <ConfirmRestart
        open={confirm}
        title={t("modes.restartTitle")}
        action={t("modes.restart")}
        onOpenChange={setConfirm}
        onConfirm={() => restart.mutate()}
      />
    </Alert>
  );
}

/** How and when a newer revision was written: a conflict's detail. */
export function Written({ group }: { readonly group: Group }) {
  return <>{writtenLine(group, useNow())}</>;
}

interface SaveBarProps {
  readonly count: number;
  readonly saving: boolean;
  readonly error: unknown;
  readonly saved: boolean;
  /** A picked mode was changed elsewhere: Save is off until Reload. */
  readonly conflict: Conflict<Group | undefined> | null;
  /** The restart after a save, refused; null when none failed. */
  readonly restartError: unknown;
  /** Some of count are picks Discard drops (the rest correct stored problems). */
  readonly discardable: boolean;
  /** Offer Save and restart (settings.protected and dashboard.setup, a restart policy). */
  readonly canRestart: boolean;
  readonly onDiscard: () => void;
  readonly onReload: () => Promise<unknown>;
  readonly onSave: (restart: boolean) => void;
}

/** The pending mode changes: Discard, Save and, when allowed, Save and restart (confirmed); a
 * restart refused after the save shows under Saved. */
export function ModeSaveBar({
  count,
  saving,
  error,
  saved,
  conflict,
  restartError,
  discardable,
  canRestart,
  onDiscard,
  onReload,
  onSave,
}: SaveBarProps) {
  const [confirm, setConfirm] = useState(false);
  if (count === 0 && !saved && error === null) {
    return null;
  }
  return (
    <section
      aria-label={t("modes.mode")}
      className="flex flex-wrap items-center gap-2 rounded-lg border bg-popover py-2 pr-2 pl-4"
    >
      <ConflictNotice
        conflict={conflict}
        detail={(g) => g !== undefined && <Written group={g} />}
        onReload={onReload}
      />
      <div className="flex min-w-40 flex-1 flex-col text-sm" role="status">
        <span className="font-medium">
          {count > 0 ? t("modes.unsaved", { count }) : saved ? t("modes.saved") : ""}
        </span>
        {error !== null && (
          <span className="text-destructive text-xs">
            {`${t("modes.notSaved")}: ${errorText(error)}`}
          </span>
        )}
        {restartError !== null && (
          <span className="text-destructive text-xs">
            {`${t("modes.restartFailed")}: ${errorText(restartError)}`}
          </span>
        )}
      </div>
      {count > 0 && (
        <div className="flex flex-wrap items-center gap-2">
          {discardable && (
            <Button type="button" variant="ghost" size="sm" disabled={saving} onClick={onDiscard}>
              {t("modes.discard")}
            </Button>
          )}
          <Button
            type="button"
            size="sm"
            disabled={saving || conflict !== null}
            onClick={() => onSave(false)}
          >
            {saving ? t("modes.saving") : t("modes.save")}
          </Button>
          {canRestart && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={saving || conflict !== null}
              onClick={() => setConfirm(true)}
            >
              {t("modes.saveRestart")}
            </Button>
          )}
        </div>
      )}
      <ConfirmRestart
        open={confirm}
        title={t("modes.saveRestartTitle")}
        action={t("modes.saveRestart")}
        onOpenChange={setConfirm}
        onConfirm={() => onSave(true)}
      />
    </section>
  );
}

/** Modes picked, by module, on the modules group they were picked on. */
interface Picks extends Edits<Group | undefined> {
  readonly modes: Readonly<Record<string, string>>;
}

/**
 * Pending mode changes over the modules group, saved together: draft holds the modes picked that
 * differ from the stored ones. A change of other modules elsewhere moves their base along. With fixProblems (the Features page, which lists the problems) the
 * group's problem keys are pending too and every save corrects them (problemFixes). Save and
 * restart saves, then restarts: a refused restart leaves the save standing.
 */
export function useModeDraft({ fixProblems = false }: { fixProblems?: boolean } = {}) {
  const groups = useGroups();
  const save = useSaveModes();
  const restart = useRestart();
  const form = useFormBase<Group | undefined, Picks>({
    current: modulesGroupOf(groups.data),
    version: (g) => g?.version ?? 0,
    same: (e, now) => Object.keys(e.modes).every((m) => groupMode(e.base, m) === groupMode(now, m)),
    save,
    reread: useRereadGroup(modulesGroup),
  });
  const { base, conflict } = form;
  const draft = form.edits?.modes ?? {};
  const fixes = fixProblems ? problemFixes(base) : { values: {}, reset: [] };
  const values = { ...fixes.values, ...draft };
  const set = (f: FeatureModule, mode: string) => {
    if (conflict === null) {
      save.reset();
    }
    restart.reset();
    form.edit((e, now) => {
      const from = e?.base ?? now;
      const { [f.name]: _, ...modes } = e?.modes ?? {};
      const next = mode === storedMode(from, f) ? modes : { ...modes, [f.name]: mode };
      return Object.keys(next).length === 0 ? null : { base: from, modes: next };
    });
  };
  const submit = (andRestart: boolean) => {
    if (base === undefined || conflict !== null) {
      return;
    }
    restart.reset();
    save.mutate(
      { base, values, reset: fixes.reset },
      {
        onSuccess: () => {
          form.edit(() => null);
          if (andRestart) {
            restart.mutate();
          }
        },
      },
    );
  };
  const discard = () => {
    form.discard();
    restart.reset();
  };
  return {
    /** A feature module's mode as the control shows it: the pick, else the stored one. */
    shown: (f: FeatureModule) => draft[f.name] ?? storedMode(base, f),
    conflict,
    error: conflict === null ? save.error : null,
    reload: form.reload,
    set,
    submit,
    discard,
    save,
    restart,
    count: Object.keys(values).length + fixes.reset.length,
    discardable: Object.keys(draft).length > 0,
  };
}
