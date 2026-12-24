import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { CircleAlert, RotateCw, TriangleAlert } from "lucide-react";
import { useEffect, useState } from "react";
import {
  CapFeatures,
  type FeatureModule,
  type Modules,
  PathModules,
  PathRestart,
} from "@/api/gen/dashboard";
import { type Patch, PathGroup } from "@/api/gen/settingsapi";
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
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { cn } from "@/lib/utils";
import { type Api, useApi } from "./api";
import { hasSection, modeOff, modeOn, modeShadow, settingsTab } from "./features";
import { isConflict } from "./form-base";
import { modeLabel } from "./health";
import { pollEvery, sessionPollMs } from "./query";
import { useSession } from "./session";
import { errorText } from "./states";
import { t } from "./strings";

// The features' modes (ADR 0032 §1): what each runs in, what a restart brings, the switch and the
// restart. A pick is saved at once and changes nothing until the restart, which always asks first.

export const modulesKey = ["modules"] as const;

function modulesQuery(api: Api) {
  return {
    queryKey: modulesKey,
    queryFn: ({ signal }: { signal: AbortSignal }) => api.get<Modules>(PathModules, signal),
  };
}

/** GET /api/modules, for who sees the settings: the modes, what each feature needs, the restart. */
export function useModules() {
  const { me } = useSession();
  return useQuery({
    ...modulesQuery(useApi()),
    enabled: hasSection(me, settingsTab),
    refetchInterval: pollEvery(sessionPollMs),
  });
}

/** A feature's row of GET /api/modules; undefined until it is there. */
export function useFeatureModule(name: string): FeatureModule | undefined {
  return useModules().data?.features.find((f) => f.name === name);
}

/** Whether the viewer may restart the bot: dashboard.features, under a restart policy that starts it
 * again. */
function useCanRestart(modules: Modules | undefined): boolean {
  const { me } = useSession();
  return modules?.restart.available === true && me.caps.includes(CapFeatures);
}

/** The restart under way, shared by every restart control: the start (restart.startedAt) of the
 * process it replaces; null when none is. */
const restartingKey = ["restarting"] as const;

/** How often a restart under way asks whether the bot is back. */
export const restartPollMs = 2_000;

/** POST /api/restart; the bot answers 202 and goes down for a restart, which useRestarting then
 * follows. */
function useRestart() {
  const api = useApi();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async () => {
      const before = await queryClient.ensureQueryData(modulesQuery(api));
      await api.send<unknown>("POST", PathRestart, {});
      queryClient.setQueryData<string | null>(restartingKey, before.restart.startedAt);
    },
  });
}

/**
 * Whether a restart is under way: it polls GET /api/modules until another process answers (its
 * restart.startedAt changed; failures while the bot is down are expected), then reloads what is
 * shown: any of it may be another mode's.
 */
function useRestarting(): boolean {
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
    ...modulesQuery(api),
    queryKey: [...restartingKey, before],
    enabled: before !== null,
    refetchInterval: restartPollMs,
    retry: false,
    gcTime: 0,
  });
  const back = before !== null && poll.data !== undefined && poll.data.restart.startedAt !== before;
  useEffect(() => {
    if (back) {
      queryClient.setQueryData<string | null>(restartingKey, null);
      void queryClient.invalidateQueries();
    }
  }, [back, queryClient]);
  return before !== null && !back;
}

/** The confirmation every restart goes through. */
function ConfirmRestart({
  open,
  onOpenChange,
  onConfirm,
}: {
  readonly open: boolean;
  readonly onOpenChange: (open: boolean) => void;
  readonly onConfirm: () => void;
}) {
  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent aria-describedby={undefined}>
        <AlertDialogTitle>{t("modes.restartTitle")}</AlertDialogTitle>
        <AlertDialogFooter>
          <AlertDialogCancel>{t("modes.cancel")}</AlertDialogCancel>
          <AlertDialogAction onClick={onConfirm}>{t("modes.restart")}</AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

/** A feature whose saved mode isn't the one it runs in. */
export const waits = (f: FeatureModule): boolean => f.stored !== f.running;

/** What a mode brings with it: what Off leaves behind, what On does. */
function noteOf(f: FeatureModule): string {
  return f.stored === modeOff ? f.offNote : f.stored === modeOn ? f.onNote : "";
}

/**
 * Restart required: every feature saved in another mode than it runs in, and Restart for whoever
 * may; under another restart policy a restart of the container is asked for. `needed`: something
 * else saved waits for one too.
 */
export function RestartNotice({ needed = false }: { readonly needed?: boolean }) {
  const modules = useModules().data;
  const canRestart = useCanRestart(modules);
  const restart = useRestart();
  const restarting = useRestarting();
  const [confirm, setConfirm] = useState(false);
  const changed = modules?.features.filter(waits) ?? [];
  if (changed.length === 0 && !restarting && !needed) {
    return null;
  }
  const button = canRestart && !restarting;
  return (
    <Alert role="status" className={cn("border-amber-500/40 bg-amber-500/10", button && "pr-32!")}>
      <TriangleAlert aria-hidden className="text-amber-700 dark:text-amber-400" />
      <AlertTitle>{t(restarting ? "modes.restarting" : "modes.restartRequired")}</AlertTitle>
      <AlertDescription>
        {changed.length > 0 && (
          <ul>
            {changed.map((f) => {
              const note = noteOf(f);
              return (
                <li key={f.name}>
                  {t("modes.change", {
                    module: f.label,
                    from: modeLabel(f.running),
                    to: modeLabel(f.stored),
                  })}
                  {note !== "" && <span className="block text-xs">{note}</span>}
                </li>
              );
            })}
          </ul>
        )}
        {!restarting && restart.isError && (
          <p role="alert" className="text-destructive">
            {`${t("modes.restartFailed")}: ${errorText(restart.error)}`}
          </p>
        )}
        {!restarting && modules?.restart.available === false && <p>{t("modes.restartManual")}</p>}
      </AlertDescription>
      {button && (
        <AlertAction className="top-1/2 -translate-y-1/2">
          <Button
            type="button"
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
      <ConfirmRestart open={confirm} onOpenChange={setConfirm} onConfirm={() => restart.mutate()} />
    </Alert>
  );
}

/** A feature's mode beside its name in a list, said unless it is On, and the one that waits: the same in
 * the navigation and the search. */
export function ModeMark({
  mode,
  next = mode,
}: {
  readonly mode: string;
  /** The mode saved for it, once known. */
  readonly next?: string | undefined;
}) {
  return mode === modeOn && next === mode ? null : (
    <span className="ml-auto flex shrink-0 items-center gap-1.5 text-xs">
      <span
        className={
          mode === modeShadow ? "text-amber-700 dark:text-amber-400" : "text-muted-foreground"
        }
      >
        {modeLabel(mode)}
      </span>
      {next !== mode && <Waiting mode={next} />}
    </span>
  );
}

/** The mode a restart brings: the same mark in the navigation, on the switch and on the Overview. */
export function Waiting({ mode }: { readonly mode: string }) {
  return (
    <span className="inline-flex h-5 shrink-0 items-center gap-1 rounded-full border border-amber-600 border-dashed px-1.5 font-medium text-amber-700 text-xs dark:border-amber-400 dark:text-amber-400">
      <RotateCw aria-hidden className="size-3" />
      <AfterRestart mode={mode} />
    </span>
  );
}

function AfterRestart({ mode }: { readonly mode: string }) {
  return (
    <>
      <span aria-hidden>{modeLabel(mode)}</span>
      <span className="sr-only">{t("modes.atRestart", { mode: modeLabel(mode) })}</span>
    </>
  );
}

const badges: Readonly<Record<string, string>> = {
  [modeOn]: "bg-emerald-500/15 text-emerald-700 dark:text-emerald-400",
  [modeShadow]: "bg-amber-500/15 text-amber-700 dark:text-amber-400",
};

/** The modes problems a save of the group has to correct: it is refused while one is stored. The
 * features they are about are Off, which a reset makes their saved mode. */
function corrections(modules: Modules): string[] {
  return [...new Set(unreadable(modules).map((p) => p.key))];
}

const modesPath = `/api/m/settings${PathGroup.replace("{group}", "modules")}`;

/** How often a pick is sent again after another feature's mode was saved meanwhile. */
const pickTries = 3;

/**
 * Saves a mode picked for `f`. Another feature's mode saved meanwhile only moves the base along;
 * this one's is a conflict, and the switch then shows theirs.
 */
function useSaveMode(f: FeatureModule) {
  const api = useApi();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (mode: string) => {
      let modules = await queryClient.ensureQueryData(modulesQuery(api));
      for (let left = pickTries; ; left--) {
        const body: Patch = {
          baseVersion: modules.version,
          values: { [f.name]: mode },
          reset: corrections(modules).filter((k) => k !== f.name),
        };
        try {
          await api.send<unknown>("PATCH", modesPath, body);
          return;
        } catch (err) {
          if (!isConflict(err) || left <= 1) {
            throw err;
          }
          modules = await queryClient.fetchQuery({ ...modulesQuery(api), staleTime: 0 });
          if (modules.features.find((x) => x.name === f.name)?.stored !== f.stored) {
            throw err;
          }
        }
      }
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: modulesKey }),
  });
}

const picked: Readonly<Record<string, string>> = {
  [modeOn]: "data-[state=on]:bg-emerald-700 data-[state=on]:text-white",
  [modeShadow]: "data-[state=on]:bg-amber-500 data-[state=on]:text-black",
};

/**
 * Off, Shadow, On: filled is what runs now. A pick is saved at once and outlined until the restart;
 * picking what runs takes it back. Without dashboard.features only what runs and what waits show.
 */
export function ModeSwitch({ feature: f }: { readonly feature: FeatureModule }) {
  const { me } = useSession();
  const save = useSaveMode(f);
  const stored = save.isPending ? save.variables : f.stored;
  const waiting = stored !== f.running;
  if (!me.caps.includes(CapFeatures)) {
    return <ModeState mode={f.running} next={f.stored} />;
  }
  const pick = (mode: string) => {
    if (mode !== stored && !save.isPending) {
      save.mutate(mode);
    }
  };
  return (
    <div className="flex flex-col items-end gap-1.5">
      <ToggleGroup
        type="single"
        variant="outline"
        spacing={0}
        aria-label={t("modes.modeOf", { module: f.label })}
        aria-busy={save.isPending}
        value={f.running}
        // "" is the running one picked again.
        onValueChange={(v) => pick(v === "" ? f.running : v)}
      >
        {f.modes.map((m) => {
          const next = waiting && m === stored;
          return (
            <ToggleGroupItem
              key={m}
              value={m}
              className={cn(
                "min-w-14 px-3!",
                picked[m],
                next &&
                  "z-1 border-amber-600! border-l! border-dashed! text-amber-700 dark:border-amber-400! dark:text-amber-400",
              )}
            >
              {next ? (
                <>
                  <RotateCw aria-hidden className="size-3.5!" />
                  <AfterRestart mode={m} />
                </>
              ) : (
                modeLabel(m)
              )}
            </ToggleGroupItem>
          );
        })}
      </ToggleGroup>
      {save.isError && (
        <p role="alert" className="text-destructive text-xs">
          {`${t("modes.notSaved")}: ${isConflict(save.error) ? t("form.changedElsewhere") : errorText(save.error)}`}
        </p>
      )}
    </div>
  );
}

/** The mode a feature runs in and the one that waits, to read. */
export function ModeState({
  mode,
  next = mode,
}: {
  readonly mode: string;
  readonly next?: string | undefined;
}) {
  return (
    <span className="flex items-center gap-1.5">
      <Badge className={cn("h-6 px-2.5", badges[mode] ?? "bg-muted text-muted-foreground")}>
        {modeLabel(mode)}
      </Badge>
      {next !== mode && <Waiting mode={next} />}
    </span>
  );
}

/** The saved modes that don't read: a key no module has (a rollback leaves it) is ignored, and
 * nobody has to do anything about it. */
export function unreadable(modules: Modules): Modules["problems"] {
  return modules.problems.filter((p) => p.key !== "");
}

/** The saved modes that don't read, and for whoever may the button that saves Off for them; what is
 * ignored under it. */
export function ModeProblems() {
  const { me } = useSession();
  const api = useApi();
  const queryClient = useQueryClient();
  const modules = useModules().data;
  const reset = useMutation({
    mutationFn: ({ version, keys }: { version: number; keys: string[] }) =>
      api.send<unknown>("PATCH", modesPath, {
        baseVersion: version,
        values: {},
        reset: keys,
      } satisfies Patch),
    onSettled: () => queryClient.invalidateQueries({ queryKey: modulesKey }),
  });
  if (modules === undefined || modules.problems.length === 0) {
    return null;
  }
  const keys = corrections(modules);
  const problems = unreadable(modules);
  const ignored = modules.problems.filter((p) => p.key === "");
  if (problems.length === 0) {
    return <Ignored problems={ignored} />;
  }
  return (
    <>
      <Alert variant="destructive" className="border-destructive/40">
        <CircleAlert aria-hidden />
        <AlertTitle>{t("modes.problems", { count: problems.length })}</AlertTitle>
        <AlertDescription>
          <ul>
            {problems.map((p, i) => (
              // biome-ignore lint/suspicious/noArrayIndexKey: messages can repeat and never reorder
              <li key={i}>{p.text}</li>
            ))}
          </ul>
          {reset.isError && <p role="alert">{errorText(reset.error)}</p>}
          {keys.length > 0 && me.caps.includes(CapFeatures) && (
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="mt-2 text-foreground"
              disabled={reset.isPending}
              onClick={() => reset.mutate({ version: modules.version, keys })}
            >
              {t("modes.reset")}
            </Button>
          )}
        </AlertDescription>
      </Alert>
      <Ignored problems={ignored} />
    </>
  );
}

function Ignored({ problems }: { readonly problems: Modules["problems"] }) {
  return problems.length === 0 ? null : (
    <ul className="text-muted-foreground text-sm">
      {problems.map((p) => (
        <li key={p.text}>{p.text}</li>
      ))}
    </ul>
  );
}
