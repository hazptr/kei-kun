import { useMutation, useQueryClient } from "@tanstack/react-query";
import { CircleAlert, History } from "lucide-react";
import { type ComponentType, Fragment, type ReactNode, useEffect, useRef, useState } from "react";
import { useBlocker } from "react-router";
import type { Members } from "@/api/gen/accessapi";
import type { Field, Group, Patch, Revision, ScopeList } from "@/api/gen/settingsapi";
import { CodeConflict, CodeValidation } from "@/api/gen/webapi";
import { Written as AccessWritten } from "@/app/access-grants";
import { ApiError, useApi } from "@/app/api";
import { useNow } from "@/app/clock";
import { type Need, NeedList } from "@/app/feature-page";
import { newer, useFormBase } from "@/app/form-base";
import { useLanding } from "@/app/landing";
import { modulesKey } from "@/app/modes";
import { brandKey, statusKey } from "@/app/query";
import { useSession } from "@/app/session";
import { ShowKeysSwitch, useShowKeys } from "@/app/show-keys";
import { ErrorState, errorText } from "@/app/states";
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
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { BotDescription } from "./bot-description";
import { FieldRow } from "./fields";
import { HoneypotCard } from "./honeypot-card";
import { ListRow, useLists, useReadOnly } from "./lists";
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
import { PrivacyAddress } from "./privacy-address";
import { useInstallGroup, usePickers, useRereadGroup } from "./queries";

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
  // Where the blocker last let go: a render from before that still has it blocked, and letting go
  // twice throws.
  const gone = useRef<unknown>(null);
  const blocker = useBlocker(
    ({ currentLocation, nextLocation }) =>
      dirty && currentLocation.pathname !== nextLocation.pathname,
  );
  // Also while a page asked for is on its way: until then nothing else may lead away.
  const held = dirty || blocker.state !== "unblocked";
  useEffect(() => {
    if (!held) {
      return;
    }
    const release = holdSignOut((go) => setSignOut(() => go));
    const onUnload = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener("beforeunload", onUnload);
    return () => {
      release();
      window.removeEventListener("beforeunload", onUnload);
    };
  }, [held, holdSignOut]);
  return {
    asked: blocker.state === "blocked" || signOut !== null,
    stay: () => {
      setSignOut(null);
      blocker.reset?.();
    },
    go: () => {
      setSignOut(null);
      signOut?.();
      if (blocker.state === "blocked" && gone.current !== blocker.location) {
        gone.current = blocker.location;
        blocker.proceed();
      }
    },
  };
}

/** What a preview gets: the form's value of one of the group's settings, unsaved changes included. */
export interface PreviewProps {
  readonly setting: (key: string) => FormValue;
}

/** Previews shown under a setting, by "<group>.<key>". */
const previews: Readonly<Record<string, ComponentType<PreviewProps>>> = {
  "antispam.honeypot_notice": HoneypotCard,
  "shared.bot_description": BotDescription,
  "shared.privacy_contact": PrivacyAddress,
};

/** What a card says besides its settings. */
export interface CardAbout {
  readonly needs: readonly Need[];
  /** Where settings it uses are. */
  readonly link?: ReactNode;
}

/** A save's outcome to report; `noChange`: no part of it changed anything. */
interface Saved {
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

/** How often a save is sent again after settings that aren't in the form were saved meanwhile. */
const saveTries = 3;

/** Whether the draft changes or resets `key`. */
const edits = (d: Draft, key: string) => Object.hasOwn(d.values, key) || d.reset.includes(key);

const empty = (base: Group): Draft => ({ base, values: {}, reset: [], elsewhere: {} });

function isCode(err: unknown, status: number, code: string): err is ApiError {
  return err instanceof ApiError && err.status === status && err.code === code;
}

/**
 * A group's form. Changes are kept against the revision they were made on (useFormBase); Save sends
 * them with that revision, and changes made while a save is in flight (taking one back included)
 * stay for the next one. A newer revision, found by a refetch or a refused save, offers Reload, which
 * moves the changes onto it and marks the keys the other writer changed too; a save is sent again on
 * its own only when what the other writer changed isn't in the form. Problems from a refused save show at
 * their fields (following records items as they move), the rest in a summary, and focus moves to
 * the first.
 *
 * A setting without effect, by its choice in the form of another one (Field.when), isn't shown
 * unless it holds a change or a problem; its value stays.
 *
 * The group's lists of members (useLists) are edited like its settings and saved by the same Save, as a
 * request of their own: what of the two is refused stays unsaved.
 *
 * `restore`, an earlier revision, is filled in as changes to save (restoring); onRestored then
 * drops it. Until a save or Discard, moving onto a newer revision adds what restoring takes since
 * (restoreOnto).
 *
 * `only` and `without` name the settings a tab shows and those another one edits; what the form
 * holds of the others (filled in from a revision, or refused) shows all the same, so nothing is
 * saved unseen. `about` says what a card still needs and what it leads to.
 */
export function GroupForm({
  current,
  restore,
  onRestored,
  only,
  without = [],
  about,
}: {
  readonly current: Group;
  readonly restore?: Revision | undefined;
  readonly onRestored?: () => void;
  readonly only?: readonly string[];
  readonly without?: readonly string[];
  readonly about?: (keys: readonly string[], setting: PreviewProps["setting"]) => CardAbout;
}) {
  const api = useApi();
  const queryClient = useQueryClient();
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
  const listConflictRef = useRef<HTMLDivElement>(null);
  const errorRef = useRef<HTMLDivElement>(null);
  const barRef = useRef<HTMLElement>(null);
  const using = useSteadyControl(formRef);

  const mine = (key: string) => (only === undefined ? !without.includes(key) : only.includes(key));
  /** Whether `now` still holds what `d` was made on: a change of settings that aren't in the form is
   * no conflict. */
  const unmoved = (d: Draft, now: Group) =>
    sameBut(
      d.base,
      now,
      [...fieldsOf(now).keys()].filter((k) => !mine(k) && !edits(d, k)),
    );
  const send = (sent: Draft) => {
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
  };

  const save = useMutation({
    mutationFn: async (draft: Draft): Promise<{ group: Group; sent: Draft }> => {
      for (let sent = draft, left = saveTries; ; left--) {
        try {
          return { group: await send(sent), sent };
        } catch (err) {
          const theirs = isCode(err, 409, CodeConflict) ? groupFromData(err.data) : undefined;
          if (
            left <= 1 ||
            theirs === undefined ||
            !newer(theirs.version, sent.base.version) ||
            !unmoved(sent, theirs)
          ) {
            throw err;
          }
          sent = { ...sent, base: theirs };
        }
      }
    },
    onSuccess: async ({ group: g, sent }) => {
      await install(g);
      // What the feature still needs may be this.
      void queryClient.invalidateQueries({ queryKey: modulesKey });
      void queryClient.invalidateQueries({ queryKey: statusKey });
      // A contact gives the bot its privacy page.
      void queryClient.invalidateQueries({ queryKey: brandKey });
      // What the feature's own pages show can follow its settings; their keys start with its name.
      void queryClient.invalidateQueries({ queryKey: [g.name] });
      // Changes made while the save was in flight move onto the saved revision.
      form.edit((d) => afterSave(d, sent, g));
      setProblems(null);
      setFromSave(false);
      setRestored(null);
      setHeld(none);
      setSaved((s) => ({ noChange: g.version === sent.base.version && s?.noChange !== false }));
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
    same: unmoved,
  });
  const { edits: draft, base: group, conflict } = form;
  const lists = useLists(group, () => {
    setHeld(none);
    setSaved({ noChange: false });
    void queryClient.invalidateQueries({ queryKey: modulesKey });
    void queryClient.invalidateQueries({ queryKey: statusKey });
  });
  // As last rendered, for the lists' turn in a save: they may have changed since it began.
  const listsRef = useRef(lists);
  listsRef.current = lists;
  const saving = save.isPending || lists.saving;
  const conflicted = conflict !== null || lists.conflict !== null;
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
  const problemCount = shown.count + lists.refusals;
  const refusedSave = fromSave || lists.refusals > 0;
  const changes = draftSize(draft) + lists.changes;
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
    const at = [
      conflictRef.current,
      listConflictRef.current,
      errorRef.current,
      wrong,
      summaryRef.current,
      barRef.current,
    ];
    at.find((el) => el != null)?.focus();
  };
  // Refused while leaving, the page stays; the focus moves once the dialog is gone.
  // biome-ignore lint/correctness/useExhaustiveDependencies: once per refusal
  useEffect(() => {
    if (save.error === null && lists.refusal === null) {
      return;
    }
    if (leaving.asked) {
      refused.current = true;
      leaving.stay();
    } else {
      showRefusal();
    }
  }, [save.error, lists.refusal]);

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

  const inEffect = (f: Pick<Field, "when">) => counts(f, byKey, fieldValue);
  const visible = (f: Field): boolean =>
    (mine(f.key) && (inEffect(f) || held.has(f.key))) ||
    (draft !== null && edits(draft, f.key)) ||
    [...shown.at.keys()].some((path) => settingOf(path) === f.key);
  const listVisible = (l: ScopeList): boolean =>
    only === undefined && (inEffect(l) || held.has(l.scope) || lists.edited(l.scope));
  const hold = (path: string) => setHeld((h) => (h.has(path) ? h : new Set(h).add(path)));
  const allLists = group.sections.flatMap((s) => s.scopes);
  /** The setting or list `key`, or, while that isn't shown, the choice that hides it. */
  const land = (key: string): string => {
    const l = allLists.find((x) => x.scope === key);
    const f = l ?? byKey.get(key);
    const shows = l !== undefined ? listVisible(l) : f === undefined || visible(f as Field);
    return f === undefined || f.when === null || shows ? key : land(f.when.key);
  };
  useLanding((key) => ids.label(land(key)));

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

  const editList = (l: ScopeList, v: Members) => {
    if (!inEffect(l)) {
      hold(l.scope);
    }
    lists.change(l.scope, v);
    setSaved(null);
  };

  const takeTheirs = (f: Field) => {
    form.edit((d) => (d === null ? null : dropKey(d, f.key)));
    setHeld((h) => new Set([...h].filter((path) => settingOf(path) !== f.key)));
    touch((p) => withoutKey(p, f.key));
  };

  const discard = () => {
    form.discard();
    lists.discard();
    setSaved(null);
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
    if (changes === 0 || saving || conflicted) {
      return;
    }
    setSaved(null);
    if (draft === null) {
      lists.save();
    } else {
      // The lists after the settings, whatever becomes of those.
      save.mutate({ ...draft, base: group }, { onSettled: () => listsRef.current.save() });
    }
  };

  const otherError =
    save.error !== null &&
    !(conflict !== null && isCode(save.error, 409, CodeConflict)) &&
    !isCode(save.error, 422, CodeValidation)
      ? save.error
      : lists.problem;

  const notRestored = restored === null ? [] : restoring(group, restored.from).kept;

  const conflictTitle =
    conflict === null
      ? lists.conflict === null
        ? undefined
        : t("settings.listConflict")
      : conflict.theirs === undefined
        ? t("settings.conflictUnknown")
        : t("settings.conflict", { revision: conflict.theirs.version });

  const sections = group.sections
    .map((s) => ({
      ...s,
      about: about?.(
        s.fields.map((f) => f.key),
        setting,
      ),
      // Each list after the setting it follows, else last.
      rows: [
        ...s.fields.flatMap((f): readonly (Field | ScopeList)[] => [
          ...(visible(f) ? [f] : []),
          ...s.scopes.filter((l) => l.after === f.key && listVisible(l)),
        ]),
        ...s.scopes.filter((l) => l.after === "" && listVisible(l)),
      ],
    }))
    .filter((s) => s.rows.length > 0);
  // Said once, over the form.
  const readOnly = useReadOnly(group);

  return (
    <form
      ref={formRef}
      noValidate
      aria-label={group.title}
      className="flex flex-col gap-6"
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
      <ConflictNotice
        ref={conflictRef}
        conflict={conflict}
        title={conflict === null ? "" : (conflictTitle ?? "")}
        detail={(g) => <Written group={g} />}
        action={t("settings.reload")}
        onReload={reload}
      />
      <ConflictNotice
        ref={listConflictRef}
        conflict={lists.conflict}
        title={t("settings.listConflict")}
        detail={(a) => a && <AccessWritten access={a} />}
        action={t("settings.reload")}
        onReload={lists.reload}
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

      {problemCount > 0 && (
        <Alert
          ref={summaryRef}
          tabIndex={-1}
          role={refusedSave ? "alert" : undefined}
          variant="destructive"
          className="border-destructive/40"
        >
          <CircleAlert aria-hidden />
          <AlertTitle>
            {refusedSave ? t("settings.problems", { count: problemCount }) : t("settings.invalid")}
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
            <Needed needs={s.about?.needs} />
            {s.rows.map((f) => {
              if ("scope" in f) {
                return (
                  <ListRow
                    key={f.scope}
                    list={f}
                    lists={lists}
                    showKeys={showKeys}
                    formReadOnly={readOnly}
                    onChange={(v) => editList(f, v)}
                  />
                );
              }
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
                    formReadOnly={readOnly}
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
            {s.about?.link}
          </CardContent>
        </Card>
      ))}

      <div className="flex justify-end">
        <ShowKeysSwitch show={showKeys} onChange={setShowKeys} />
      </div>

      <p role="status" className="sr-only">
        {saved === null || changes > 0
          ? ""
          : saved.noChange
            ? t("settings.noChanges")
            : t("settings.saved")}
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
                  : t("settings.saved")}
            </span>
            {refusedSave && problemCount > 0 && (
              <span className="text-destructive text-xs">
                {t("settings.problems", { count: problemCount })}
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
              <Button type="button" variant="ghost" size="sm" disabled={saving} onClick={discard}>
                {t("settings.discard")}
              </Button>
              <Button type="submit" size="sm" disabled={saving || conflicted}>
                {saving ? t("settings.saving") : t("settings.save")}
              </Button>
            </>
          )}
        </section>
      )}

      <LeaveDialog
        leaving={leaving}
        saving={saving}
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

/** Who saved a revision and when. */
function Written({ group }: { readonly group: Group }) {
  return <>{writtenLine(group, useNow())}</>;
}

function Needed({ needs = [] }: { readonly needs?: readonly Need[] | undefined }) {
  return needs.length === 0 ? null : (
    <NeedList
      needs={needs}
      className="-mt-1 rounded-lg bg-amber-500/10 px-3 py-2.5 max-md:has-[a]:py-0 pointer-coarse:has-[a]:py-0"
    />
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
