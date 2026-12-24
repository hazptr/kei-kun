import { useMutation } from "@tanstack/react-query";
import { CircleAlert, History } from "lucide-react";
import { type ComponentType, Fragment, useEffect, useId, useRef, useState } from "react";
import {
  Navigate,
  NavLink,
  useBlocker,
  useLocation,
  useParams,
  useSearchParams,
} from "react-router";
import type { FeatureModule, Modules } from "@/api/gen/dashboard";
import type { Field, Group, Patch, Revision } from "@/api/gen/settingsapi";
import { CodeConflict, CodeValidation } from "@/api/gen/webapi";
import { ApiError, useApi } from "@/app/api";
import { useNow } from "@/app/clock";
import { newer, useFormBase } from "@/app/form-base";
import { formatStarted } from "@/app/format";
import { modeLabel } from "@/app/health";
import type { SectionNavProps } from "@/app/sections";
import { useSession } from "@/app/session";
import { ErrorState, errorText, Loading } from "@/app/states";
import { useSteadyControl } from "@/app/steady";
import { list, t } from "@/app/strings";
import { ConflictNotice } from "@/components/form";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { SidebarMenuSub, SidebarMenuSubButton, SidebarMenuSubItem } from "@/components/ui/sidebar";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { cn } from "@/lib/utils";
import { BotDescription } from "./bot-description";
import { FieldRow } from "./fields";
import { HistoryLink } from "./history-link";
import { HoneypotCard } from "./honeypot-card";
import {
  afterSave,
  cellCounts,
  counts,
  type Draft,
  draftSize,
  dropKey,
  type FormValue,
  fieldsOf,
  formValue,
  groupFromData,
  groupPath,
  ids,
  mapProblems,
  type Problems,
  type RecordRow,
  type RowsChange,
  rebase,
  remapItems,
  restoreOnto,
  restoring,
  sameBut,
  sameValue,
  settingOf,
  takenBack,
  wireValue,
  withoutKey,
  withoutPaths,
  writtenLine,
} from "./model";
import {
  ModeControl,
  ModeSaveBar,
  modeField,
  modulesGroup,
  modulesGroupOf,
  RestartBanner,
  useCanRestart,
  useModeDraft,
  useModules,
  Written,
} from "./modes";
import { ModulesPage } from "./modules-page";
import { useGroups, useInstallGroup, usePickers, useRereadGroup, useRevision } from "./queries";
import { ScopeRow } from "./scope-row";

/** The groups a section's own page edits, when the viewer has the section: its path. */
const ownPages: Readonly<Record<string, { readonly section: string; readonly path: string }>> = {
  filing: { section: "github", path: "/m/github/setup" },
};

/** A group's page: its section's own, else the generated form. */
export function useGroupPath(): (name: string) => string {
  const { me } = useSession();
  return (name) => {
    const own = Object.hasOwn(ownPages, name) ? ownPages[name] : undefined;
    return own !== undefined &&
      me.sections.some((s) => s.name === own.section && me.caps.includes(s.cap))
      ? own.path
      : `/m/settings/${name}`;
  };
}

/** The section's entries in the navigation: one per group, from the API. */
export function SettingsNav({ onNavigate }: SectionNavProps) {
  const groups = useGroups();
  const pathOf = useGroupPath();
  const { pathname } = useLocation();
  if (groups.data === undefined || groups.data.groups.length === 0) {
    return null;
  }
  return (
    <SidebarMenuSub>
      {groups.data.groups.map((g) => {
        const to = pathOf(g.name);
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
  const { group: name = "" } = useParams();
  const groups = useGroups();
  const { me } = useSession();
  const path = useGroupPath()(name);
  const { hash } = useLocation();
  const [params, setParams] = useSearchParams();
  const wanted = Number(params.get("restore") ?? "");
  const revision =
    Number.isSafeInteger(wanted) &&
    wanted > 0 &&
    path === `/m/settings/${name}` &&
    name !== modulesGroup &&
    me.caps.includes(`settings.${name}`)
      ? wanted
      : null;
  const restore = useRevision(name, revision);
  if (path !== `/m/settings/${name}`) {
    return <Navigate to={{ pathname: path, hash }} replace />;
  }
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
  if (revision !== null && restore.data === undefined) {
    return restore.isPending ? (
      <FormSkeleton />
    ) : (
      <ErrorState error={restore.error} onRetry={() => void restore.refetch()} />
    );
  }
  return (
    <GroupForm
      key={group.name}
      current={group}
      restore={restore.data}
      // Filled in: the address goes back to the group's, so a reload doesn't fill it in again.
      onRestored={() => setParams({}, { replace: true })}
    />
  );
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

/** What was asked for while there are unsaved changes: another page, or signing out. */
interface Leaving {
  readonly asked: boolean;
  readonly stay: () => void;
  readonly go: () => void;
}

/** Confirms leaving with unsaved changes: in-app navigation and signing out by dialog, closing the
 * tab by the browser's own prompt. */
function useLeaveGuard(dirty: boolean): Leaving {
  const { holdSignOut } = useSession();
  const [signOut, setSignOut] = useState<(() => void) | null>(null);
  const blocker = useBlocker(
    ({ currentLocation, nextLocation }) =>
      dirty && currentLocation.pathname !== nextLocation.pathname,
  );
  useEffect(() => {
    if (!dirty) {
      return;
    }
    const release = holdSignOut((go) => setSignOut(() => go));
    const onUnload = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener("beforeunload", onUnload);
    return () => {
      release();
      window.removeEventListener("beforeunload", onUnload);
    };
  }, [dirty, holdSignOut]);
  return {
    asked: blocker.state === "blocked" || signOut !== null,
    stay: () => {
      setSignOut(null);
      blocker.reset?.();
    },
    go: () => {
      setSignOut(null);
      signOut?.();
      blocker.proceed?.();
    },
  };
}

/** Brings the setting the address names (/m/settings/levels#announce_channel) into view and gives its
 * name the focus, and with that its frame, once per visit: focus in its field would open a phone's
 * keyboard. `land` gives the setting to go to instead of one that isn't shown. Until the reader
 * does something, it stays in view as cards over it come in. */
function useLinkedSetting(land: (key: string) => string) {
  const { hash, key: visit } = useLocation();
  // biome-ignore lint/correctness/useExhaustiveDependencies: following the same link again is a new visit, a change of the form isn't
  useEffect(() => {
    const label = document.getElementById(ids.label(land(hash.slice(1))));
    if (label === null) {
      return;
    }
    const show = () => label.scrollIntoView?.({ block: "center" });
    label.tabIndex = -1;
    label.focus({ preventScroll: true });
    show();
    const page = new ResizeObserver(show);
    page.observe(document.body);
    const done = new AbortController();
    const stop = () => {
      page.disconnect();
      done.abort();
    };
    for (const act of ["wheel", "touchstart", "pointerdown", "keydown"]) {
      window.addEventListener(act, stop, { passive: true, signal: done.signal });
    }
    label.addEventListener(
      "blur",
      () => {
        label.removeAttribute("tabindex");
        stop();
      },
      { once: true },
    );
    return stop;
  }, [hash, visit]);
}

/** What a preview gets: the form's value of one of the group's settings, unsaved changes included. */
export interface PreviewProps {
  readonly setting: (key: string) => FormValue;
}

/** Previews shown under a setting, by "<group>.<key>". */
const previews: Readonly<Record<string, ComponentType<PreviewProps>>> = {
  "antispam.honeypot_notice": HoneypotCard,
  "shared.bot_description": BotDescription,
};

/** A save's outcome to report: a new revision, or none when nothing changed. */
interface Saved {
  readonly version: number;
  readonly noChange: boolean;
}

/** An earlier revision filled in. */
interface Restored {
  readonly from: Revision;
  /** The group it was last filled in on. */
  readonly base: Group;
  /** Its settings taken back by hand before a Reload. */
  readonly out: readonly string[];
}

const none: ReadonlySet<string> = new Set();

const empty = (base: Group): Draft => ({ base, values: {}, reset: [], elsewhere: {} });

function isCode(err: unknown, status: number, code: string): err is ApiError {
  return err instanceof ApiError && err.status === status && err.code === code;
}

/**
 * A group's form. Changes are kept against the revision they were made on (useFormBase); Save sends
 * them with that revision, and changes made while a save is in flight (taking one back included)
 * stay for the next one. A newer revision, found by a refetch or a refused save, offers Reload, which
 * moves the changes onto it and marks the keys the other writer changed too; nothing is sent again
 * on its own. Problems from a refused save show at
 * their fields (following records items as they move), the rest in a summary, and focus moves to
 * the first.
 *
 * A setting without effect, by its choice in the form of another one (Field.when), isn't shown
 * unless it holds a change or a problem; its value stays.
 *
 * `restore`, an earlier revision, is filled in as changes to save (restoring); onRestored then
 * drops it. Until a save or Discard, moving onto a newer revision adds what restoring takes since
 * (restoreOnto).
 *
 * On a section's own page `without` names the settings that page edits itself; the form is then a
 * part of it, without a heading.
 */
export function GroupForm({
  current,
  restore,
  onRestored,
  without,
}: {
  readonly current: Group;
  readonly restore?: Revision | undefined;
  readonly onRestored?: () => void;
  readonly without?: readonly string[];
}) {
  const api = useApi();
  const install = useInstallGroup();
  const reread = useRereadGroup(current.name);
  const [problems, setProblems] = useState<Problems | null>(null);
  const [fromSave, setFromSave] = useState(false);
  const [saved, setSaved] = useState<Saved | null>(null);
  const [restored, setRestored] = useState<Restored | null>(null);
  const [showKeys, setShowKeys] = useShowKeys();
  // Settings (and item fields, by problem path) without effect that are edited here: in view until a
  // save or Discard, also once their value is back, so none goes while someone types in it.
  const [held, setHeld] = useState(none);
  // The setting that has the focus.
  const focused = useRef<string | null>(null);
  const formRef = useRef<HTMLFormElement>(null);
  const summaryRef = useRef<HTMLDivElement>(null);
  const conflictRef = useRef<HTMLDivElement>(null);
  const errorRef = useRef<HTMLDivElement>(null);
  const barRef = useRef<HTMLElement>(null);
  const showKeysId = useId();
  const using = useSteadyControl(formRef);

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
      form.edit((d) => afterSave(d, sent, g));
      setProblems(null);
      setFromSave(false);
      setRestored(null);
      setHeld(none);
      setSaved({ version: g.version, noChange: g.version === sent.base.version });
    },
    onError: async (err, sent) => {
      if (isCode(err, 409, CodeConflict)) {
        const theirs = groupFromData(err.data);
        if (theirs !== undefined) {
          await install(theirs);
        }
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
      }
    },
  });
  const form = useFormBase<Group, Draft>({
    current,
    version: (g) => g.version,
    save,
    reread,
    onto: (d, theirs) =>
      restored === null
        ? rebase(d, theirs, true)
        : restoreOnto(d, theirs, restored.from, restored.out),
    // What the page changed of its own settings is no conflict.
    ...(without !== undefined && { same: (d, now) => sameBut(d.base, now, without) }),
  });
  const { edits: draft, base: group, conflict } = form;
  // The draft as last rendered, for a save's answer arriving after the changes were taken back.
  const draftRef = useRef(draft);
  draftRef.current = draft;

  const byKey = fieldsOf(group);
  const fields = [...byKey.values()];
  const kinds = new Set(fields.flatMap((f) => [f.kind, ...f.items.map((i) => i.kind)]));
  const pickers = usePickers(
    kinds.has("channel") || kinds.has("channels"),
    kinds.has("role") || kinds.has("roles"),
  );
  // Until a save or an edit, the stored document's own problems show.
  const stored = mapProblems(group, group.problems);
  const shown = problems ?? stored;
  const changes = draftSize(draft);
  const leaving = useLeaveGuard(changes > 0);
  // A save asked for while leaving was refused.
  const refused = useRef(false);

  // With every change taken back, the stored document's problems show again.
  useEffect(() => {
    if (draft === null) {
      setProblems(null);
      setFromSave(false);
    }
  }, [draft]);

  /** Goes to what a save was refused for: the notice of a newer revision, the first problem, their
   * summary, else the error. */
  const showRefusal = () => {
    const wrong = formRef.current?.querySelector<HTMLElement>(
      '[aria-invalid="true"]:not(:disabled)',
    );
    const at = [conflictRef.current, errorRef.current, wrong, summaryRef.current, barRef.current];
    at.find((el) => el != null)?.focus();
  };
  // Refused while leaving, the page stays; the focus moves once the dialog is gone.
  // biome-ignore lint/correctness/useExhaustiveDependencies: once per refusal
  useEffect(() => {
    if (save.error === null) {
      return;
    }
    if (leaving.asked) {
      refused.current = true;
      leaving.stay();
    } else {
      showRefusal();
    }
  }, [save.error]);

  // Once: onRestored takes the revision away.
  // biome-ignore lint/correctness/useExhaustiveDependencies: runs for a revision, not for what the form does since
  useEffect(() => {
    if (restore === undefined) {
      return;
    }
    form.edit(() => restoring(current, restore).draft);
    setProblems(null);
    setFromSave(false);
    setSaved(null);
    setRestored({ from: restore, base: current, out: [] });
    onRestored?.();
  }, [restore]);

  // The revision was what the group held, so there are no changes for a Reload to move: a newer
  // group is filled in at once.
  // biome-ignore lint/correctness/useExhaustiveDependencies: form.edit is new with each render
  useEffect(() => {
    if (restored === null || draft !== null || save.isPending || current === restored.base) {
      return;
    }
    const { from, base, out } = restored;
    const none = empty(base);
    if (
      newer(current.version, base.version) &&
      takenBack(none, from).every((k) => out.includes(k))
    ) {
      form.edit(() => restoreOnto(none, current, from, out));
      setRestored({ from, base: current, out });
    }
  }, [restored, draft, save.isPending, current]);

  const fieldValue = (f: Field): FormValue => {
    if (draft !== null && Object.hasOwn(draft.values, f.key)) {
      return draft.values[f.key] ?? null;
    }
    return formValue(f, draft?.reset.includes(f.key) === true ? f.default : f.value);
  };

  const setting = (key: string): FormValue => {
    const f = byKey.get(key);
    return f === undefined ? null : fieldValue(f);
  };

  const inEffect = (f: Field) => counts(f, byKey, fieldValue);
  const visible = (f: Field): boolean =>
    inEffect(f) ||
    held.has(f.key) ||
    (draft !== null && (Object.hasOwn(draft.values, f.key) || draft.reset.includes(f.key))) ||
    [...shown.at.keys()].some((path) => settingOf(path) === f.key);
  const hold = (path: string) => setHeld((h) => (h.has(path) ? h : new Set(h).add(path)));
  /** The setting `key`, or, while that isn't shown, the choice that hides it. */
  const land = (key: string): string => {
    const f = byKey.get(key);
    return f === undefined || f.when === null || visible(f) ? key : land(f.when.key);
  };
  useLinkedSetting(land);

  // A setting that goes with the focus in it (a save by Enter, a change made elsewhere) hands it to
  // the choice that hides it.
  useEffect(() => {
    const key = focused.current;
    if (
      key !== null &&
      document.activeElement === document.body &&
      document.getElementById(ids.label(key)) === null
    ) {
      focused.current = null;
      document.getElementById(ids.input(land(key)))?.focus({ preventScroll: true });
    }
  });

  const touch = (update: (p: Problems) => Problems) => {
    setSaved(null);
    setProblems((p) => update(p ?? stored));
  };

  const edit = (f: Field, v: FormValue, change?: RowsChange) => {
    if (change === undefined) {
      if (!inEffect(f)) {
        hold(f.key);
      }
    } else if (change.kind === "rows") {
      setHeld((h) => new Set([...h].filter((path) => !path.startsWith(`${f.key}.`))));
    } else {
      const [path = ""] = change.paths;
      const [, n, sub] = path.split(".");
      const row = (v as readonly RecordRow[])[Number(n) - 1];
      const it = f.items.find((x) => x.key === sub);
      if (row !== undefined && it !== undefined && !cellCounts(it, f.items, row)) {
        hold(path);
      }
    }
    form.edit((d, now) => {
      const base = d ?? empty(now);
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
    form.edit((d, now) => {
      const base = d ?? empty(now);
      const values = { ...base.values };
      delete values[f.key];
      return { ...base, values, reset: [...base.reset.filter((k) => k !== f.key), f.key] };
    });
    touch((p) => withoutKey(p, f.key));
  };

  const takeTheirs = (f: Field) => {
    form.edit((d) => (d === null ? null : dropKey(d, f.key)));
    setHeld((h) => new Set([...h].filter((path) => settingOf(path) !== f.key)));
    touch((p) => withoutKey(p, f.key));
  };

  const discard = () => {
    form.discard();
    setHeld(none);
    setRestored(null);
    setProblems(null);
    setFromSave(false);
  };

  const reload = async () => {
    const back = restored !== null && draft !== null ? takenBack(draft, restored.from) : [];
    const theirs = await form.reload();
    if (theirs !== undefined) {
      setRestored((r) => r && { ...r, base: theirs, out: [...r.out, ...back] });
    }
    setHeld(none);
    setProblems(null);
    setFromSave(false);
  };

  const submit = () => {
    if (draft === null || save.isPending || conflict !== null) {
      return;
    }
    setSaved(null);
    save.mutate({ ...draft, base: group });
  };

  const otherError =
    save.error !== null &&
    !isCode(save.error, 409, CodeConflict) &&
    !isCode(save.error, 422, CodeValidation)
      ? save.error
      : null;

  const notRestored = restored === null ? [] : restoring(group, restored.from).kept;

  const conflictTitle =
    conflict === null
      ? undefined
      : conflict.theirs === undefined
        ? t("settings.conflictUnknown")
        : t("settings.conflict", { revision: conflict.theirs.version });

  const embedded = without !== undefined;
  const sections = group.sections
    .map((s) => ({
      ...s,
      fields: s.fields.filter((f) => without?.includes(f.key) !== true && visible(f)),
    }))
    .filter((s) => s.fields.length > 0 || s.scopes.length > 0);

  return (
    <form
      ref={formRef}
      noValidate
      aria-label={embedded ? group.title : undefined}
      aria-labelledby={embedded ? undefined : "settings-title"}
      className={cn("flex flex-col gap-6", !embedded && "mx-auto max-w-5xl pb-4")}
      onClickCapture={using}
      onChangeCapture={using}
      onFocus={(e) => {
        focused.current = e.target.closest<HTMLElement>("[data-setting]")?.dataset.setting ?? null;
      }}
      onSubmit={(e) => {
        e.preventDefault();
        submit();
      }}
    >
      {!embedded && (
        <>
          <div className="flex flex-col gap-2">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <h1 id="settings-title" className="font-semibold text-2xl">
                {group.title}
              </h1>
              <div className="flex items-center gap-2">
                <HistoryLink group={group} />
                <Switch id={showKeysId} checked={showKeys} onCheckedChange={setShowKeys} />
                <label htmlFor={showKeysId} className="text-muted-foreground text-sm">
                  {t("settings.showKeys")}
                </label>
              </div>
            </div>
            <RevisionLine group={group} showKeys={showKeys} />
          </div>

          <GroupMode group={group} />
        </>
      )}

      <ConflictNotice
        ref={conflictRef}
        conflict={conflict}
        title={conflictTitle ?? ""}
        detail={(g) => <Written group={g} />}
        action={t("settings.reload")}
        onReload={reload}
      />

      {restored !== null && (
        <Alert role="status">
          <History aria-hidden />
          <AlertTitle>
            {t(draft === null ? "settings.restoredSame" : "settings.restored", {
              revision: restored.from.revision,
            })}
          </AlertTitle>
          {notRestored.length > 0 && (
            <AlertDescription>
              {t("settings.notRestored", { settings: list(notRestored) })}
            </AlertDescription>
          )}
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

      {otherError !== null && (
        <div ref={errorRef} tabIndex={-1} className="outline-none">
          <ErrorState title={t("settings.notSaved")} error={otherError} />
        </div>
      )}

      {sections.map((s) => (
        <Card key={s.title}>
          <CardHeader>
            <CardTitle>
              <h2>{s.title}</h2>
            </CardTitle>
          </CardHeader>
          <CardContent className="gap-6">
            {s.fields.map((f) => {
              const Preview = inEffect(f) ? previews[`${group.name}.${f.key}`] : undefined;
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
                    held={held}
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
          ref={barRef}
          tabIndex={-1}
          aria-label={t("settings.saveBar")}
          className="outline-none sticky bottom-4 z-10 mx-auto mt-auto flex w-full max-w-lg items-center gap-2 rounded-xl border bg-popover py-2 pr-2 pl-4 shadow-lg"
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
            {conflictTitle !== undefined && (
              <span className="text-amber-700 text-xs dark:text-amber-400">{conflictTitle}</span>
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

      <LeaveDialog
        leaving={leaving}
        saving={save.isPending}
        // A newer revision has to be taken first.
        conflict={conflictTitle}
        unsaved={changes > 0}
        onSave={submit}
        onDiscard={discard}
        onStayed={(was) => {
          if (refused.current) {
            refused.current = false;
            showRefusal();
          } else {
            (was?.isConnected === true ? was : barRef.current)?.focus();
          }
        }}
      />
    </form>
  );
}

interface LeaveDialogProps {
  readonly leaving: Leaving;
  readonly saving: boolean;
  /** Why it can't be saved. */
  readonly conflict: string | undefined;
  readonly unsaved: boolean;
  readonly onSave: () => void;
  readonly onDiscard: () => void;
  /** The dialog is gone; `was` had the focus before it. */
  readonly onStayed: (was: HTMLElement | null) => void;
}

/** Leaving with unsaved changes: the page is left once there are none, saved or discarded. */
function LeaveDialog(p: LeaveDialogProps) {
  const { leaving, saving, conflict, unsaved } = p;
  const was = useRef<HTMLElement | null>(null);
  useEffect(() => {
    if (leaving.asked && !unsaved) {
      leaving.go();
    }
  }, [leaving, unsaved]);
  return (
    <AlertDialog
      open={leaving.asked}
      onOpenChange={(open) => {
        if (!open) {
          leaving.stay();
        }
      }}
    >
      <AlertDialogContent
        {...(conflict === undefined && { "aria-describedby": undefined })}
        onOpenAutoFocus={() => {
          const at = document.activeElement;
          was.current = at instanceof HTMLElement && at !== document.body ? at : null;
        }}
        onCloseAutoFocus={(e) => {
          e.preventDefault();
          p.onStayed(was.current);
        }}
      >
        <AlertDialogTitle>{t("settings.leaveTitle")}</AlertDialogTitle>
        {conflict !== undefined && <AlertDialogDescription>{conflict}</AlertDialogDescription>}
        <AlertDialogFooter>
          <AlertDialogCancel>{t("settings.stay")}</AlertDialogCancel>
          <Button type="button" variant="outline" disabled={saving} onClick={p.onDiscard}>
            {t("settings.discard")}
          </Button>
          <Button type="button" disabled={saving || conflict !== undefined} onClick={p.onSave}>
            {t(saving ? "settings.saving" : "settings.save")}
          </Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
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
              value={draft.shown(feature)}
              readOnly={readOnly || draft.save.isPending}
              onChange={(m) => draft.set(feature, m)}
              offNote={feature.offNote}
              onNote={feature.onNote}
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
              error={draft.error}
              saved={draft.save.isSuccess}
              conflict={draft.conflict}
              restartError={draft.restart.error}
              discardable={draft.discardable}
              canRestart={canRestart}
              onDiscard={draft.discard}
              onReload={draft.reload}
              onSave={draft.submit}
            />
          )}
        </CardContent>
      </Card>
    </>
  );
}

function RevisionLine({ group, showKeys }: { readonly group: Group; readonly showKeys: boolean }) {
  const line = writtenLine(group, useNow());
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
