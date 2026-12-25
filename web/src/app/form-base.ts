import { type QueryKey, useMutation, useQueryClient } from "@tanstack/react-query";
import { useCallback, useMemo, useState } from "react";
import { CodeConflict, CodeNotFound } from "@/api/gen/webapi";
import { type FieldErrors, fieldErrors, withoutFields } from "@/components/field-errors";
import { ApiError } from "./api";

// The base every edit form shares (ADR 0029 §3): a form edits the record it started from, fixed at
// the first edit; refetches never move it, and a save sends it. How to use it:
// docs/development.md#edit-forms.

/** A record's version: a revision number, or when it was last changed (RFC 3339, updatedAt). */
export type Version = number | string;

/** An RFC 3339 time's digits below a second: "5" and "51" compare as they should. */
function fraction(at: string): string {
  return /\.(\d+)/.exec(at)?.[1] ?? "";
}

/** Whether version `a` is newer than `b`. Times compare past the millisecond a Date holds. */
export function newer(a: Version, b: Version): boolean {
  if (typeof a === "number" || typeof b === "number") {
    return Number(a) > Number(b);
  }
  const ms = Date.parse(a) - Date.parse(b);
  return ms === 0 ? fraction(a) > fraction(b) : ms > 0;
}

/** Whether the server refused a stale base. */
export function isConflict(err: unknown): err is ApiError {
  return err instanceof ApiError && err.code === CodeConflict;
}

/** Whether the server says the record isn't there. */
export function isNotFound(err: unknown): err is ApiError {
  return err instanceof ApiError && err.code === CodeNotFound;
}

/**
 * Puts a change's answer in the cache: the key's running fetch is cancelled first, so a GET sent
 * before the change can't put the old data back. `next` gives the cached value from the one there;
 * latest() keeps a newer one.
 */
export function useInstall() {
  const queryClient = useQueryClient();
  return useCallback(
    async <C>(queryKey: QueryKey, next: (old: C | undefined) => C | undefined): Promise<void> => {
      await queryClient.cancelQueries({ queryKey, exact: true });
      queryClient.setQueryData<C>(queryKey, next);
    },
    [queryClient],
  );
}

/** useInstall's `next` for a versioned record: `record`, unless the cache holds a newer one. */
export function latest<T>(record: T, version: (t: T) => Version) {
  return (old: T | undefined): T =>
    old !== undefined && newer(version(old), version(record)) ? old : record;
}

/** Reads a query again and picks the record out of it; undefined when that failed or it's gone. */
export function useReread<C, T = C>(
  queryKey: QueryKey,
  pick: (data: C) => T | undefined = (data) => data as unknown as T,
): () => Promise<T | undefined> {
  const queryClient = useQueryClient();
  return async () => {
    try {
      await queryClient.refetchQueries({ queryKey, exact: true }, { throwOnError: true });
    } catch {
      return undefined;
    }
    const data = queryClient.getQueryData<C>(queryKey);
    return data === undefined ? undefined : pick(data);
  };
}

/** Edits and the record they were made on. */
export interface Edits<T> {
  readonly base: T;
}

/** Why a form's edits can't be saved as they are. */
export interface Conflict<T> {
  /** The newer record; undefined while only a refused save says there is one. */
  readonly theirs: T | undefined;
  /** The record was deleted. */
  readonly gone: boolean;
  /** A reload had to fetch the record and couldn't. */
  readonly failed: boolean;
}

interface BaseOptions<T, E extends Edits<T>> {
  /** The record as the query has it now. */
  readonly current: T;
  /** The record's version. Without one (Discord's own data) every difference `same` finds counts.
   * A new record (null) never moves. */
  readonly version?: (record: T) => Version;
  /** Whether `current` still holds what the edits were made on. A version that does moves the base
   * along: another record of the same document changed. */
  readonly same?: (edits: E, current: T) => boolean;
  /** The record was deleted (isNotFound of the query's error). */
  readonly gone?: boolean;
  /** The save's mutation. */
  readonly save: {
    readonly isPending: boolean;
    readonly error: unknown;
    readonly reset: () => void;
  };
  /** Reads the record again (useReread). */
  readonly reread: () => Promise<T | undefined>;
  /** The edits moved onto a newer record by Reload; dropped without it. */
  readonly onto?: (edits: E, theirs: T) => E | null;
}

export interface FormBase<T, E extends Edits<T>> {
  /** The edits; null without any, and the form then shows `base`, which follows the query. */
  readonly edits: E | null;
  /** Changes the edits. The first one is given the record on screen to start from. */
  readonly edit: (update: (edits: E | null, base: T) => E | null) => void;
  /** The record a save goes against. */
  readonly base: T;
  /** Set while the edits can't be saved: show it (ConflictNotice) and keep Save off. */
  readonly conflict: Conflict<T> | null;
  /** Takes the newer record, fetched when it isn't at hand, and answers it; undefined when that
   * failed. */
  readonly reload: () => Promise<T | undefined>;
  /** Drops the edits. */
  readonly discard: () => void;
}

/**
 * The base of a form that keeps its own kind of edits. A form of one record's fields uses
 * useRecordForm instead.
 */
export function useFormBase<T, E extends Edits<T>>(o: BaseOptions<T, E>): FormBase<T, E> {
  const { current, version, same, gone = false, save, reread, onto } = o;
  const [edits, setEdits] = useState<E | null>(null);
  const [failed, setFailed] = useState(false);

  let base = current;
  let kept = false;
  let conflict: Conflict<T> | null = null;
  if (edits !== null) {
    base = edits.base;
    const later =
      current !== base && (version === undefined || newer(version(current), version(base)));
    kept = later && same?.(edits, current) === true;
    if (kept) {
      base = current;
    }
    const moved = later && !kept;
    // The form's own save may show in a refetch before its answer.
    if (!save.isPending && (moved || (!later && isConflict(save.error)))) {
      conflict = { theirs: moved ? current : undefined, gone: false, failed: failed && !moved };
    }
  }
  if (gone && !save.isPending) {
    conflict = { theirs: undefined, gone: true, failed: false };
  }

  const reload = async () => {
    const theirs = conflict?.theirs ?? (await reread());
    setFailed(theirs === undefined);
    if (theirs !== undefined) {
      setEdits((e) => (e === null ? null : (onto?.(e, theirs) ?? null)));
      save.reset();
    }
    return theirs;
  };
  const discard = () => {
    setEdits(null);
    setFailed(false);
    save.reset();
  };
  const edit = (update: (e: E | null, base: T) => E | null) => {
    // What a save of the base alone was refused for says nothing about new edits.
    if (edits === null && save.error !== null) {
      save.reset();
    }
    // Edits whose base moved along go on from the record on screen.
    setEdits((e) => update(e !== null && kept ? { ...e, base } : e, current));
  };
  return { edits, edit, base, conflict, reload, discard };
}

/** Edits of a record's fields. */
export interface FieldEdits<T, D> extends Edits<T> {
  readonly value: D;
}

function sameJson(a: unknown, b: unknown): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

/** What of a form's fields holds something. A text typed and taken back stays "" where there was none; a list
 * of roles or channels has no order of its own. */
function filled(v: unknown): unknown {
  if (typeof v !== "object" || v === null) {
    return v || undefined;
  }
  const ids = Array.isArray(v) && v.every((x) => typeof x === "string");
  const parts = Object.entries(ids ? v.toSorted() : v)
    .map(([k, part]) => [k, filled(part)] as const)
    .filter(([, part]) => part !== undefined);
  return parts.length === 0 ? undefined : parts;
}

export interface RecordOptions<T, D, A extends T> {
  /** The record as the query has it now; null for a new one. */
  readonly current: T;
  readonly version?: (record: T) => Version;
  readonly same?: (base: T, current: T) => boolean;
  readonly gone?: boolean;
  readonly reread?: () => Promise<T | undefined>;
  /** The record's fields as the form edits them: a function that doesn't change. */
  readonly fields: (record: T) => D;
  /** Sends the fields against `base`: the request carries its version. */
  readonly save: (value: D, base: T) => Promise<A>;
  /** The save is done: put the answer in the cache (useInstall), then leave or close the form. */
  readonly onSaved: (saved: A) => Promise<void> | void;
}

export interface RecordForm<T, D> {
  /** The record behind the form: the newest without edits, else the one they were made on. */
  readonly base: T;
  readonly value: D;
  readonly edited: boolean;
  /** Whether leaving loses something: an edit taken back by hand is none. */
  readonly unsaved: boolean;
  /** Changes fields; their refusals go, and those of `also`, fields judged together with them. */
  readonly change: (fields: Partial<D>, also?: readonly string[]) => void;
  /** The refusals to show at the fields. */
  readonly errors: FieldErrors;
  readonly setErrors: (update: (errs: FieldErrors) => FieldErrors) => void;
  /** The save's failure when neither a field nor the conflict shows it; else null. */
  readonly problem: unknown;
  /** The failure of the last save, however it shows; null without one. */
  readonly refusal: unknown;
  readonly conflict: Conflict<T> | null;
  readonly saving: boolean;
  /** Whether a save may go: none under way, no conflict. The form adds its own checks. */
  readonly ready: boolean;
  readonly submit: () => void;
  readonly reload: () => Promise<void>;
  /** Drops the edits and what was refused in them. */
  readonly discard: () => void;
}

const nothing = () => Promise.resolve(undefined);

/** A form of one record's fields, with its save. */
export function useRecordForm<T, D extends object, A extends T = T>(
  o: RecordOptions<T, D, A>,
): RecordForm<T, D> {
  const { current, fields, same, reread = nothing } = o;
  const [errors, setErrors] = useState<FieldErrors>({});
  const saving = useMutation({
    mutationFn: (sent: FieldEdits<T, D>) => o.save(sent.value, sent.base),
    onSuccess: async (saved, sent) => {
      setErrors({});
      await o.onSaved(saved);
      // Changes made while the save was in flight move onto what it saved.
      form.edit((e) =>
        e === null || sameJson(e.value, sent.value) ? null : { base: saved, value: e.value },
      );
    },
    onError: (err) => {
      setErrors(fieldErrors(err));
      // The record isn't what the form thought: read it, for the notice.
      if (err instanceof ApiError && (err.status === 409 || err.status === 404)) {
        void reread();
      }
    },
  });
  const form = useFormBase<T, FieldEdits<T, D>>({
    current,
    ...(o.version !== undefined && { version: o.version }),
    ...(same !== undefined && { same: (e, now) => same(e.base, now) }),
    gone: o.gone ?? false,
    save: saving,
    reread,
  });
  const { base, conflict } = form;
  const stored = useMemo(() => fields(base), [fields, base]);
  const value = form.edits?.value ?? stored;
  const ready = !saving.isPending && conflict === null;
  return {
    base,
    value,
    edited: form.edits !== null,
    unsaved: form.edits !== null && !sameJson(filled(value), filled(stored)),
    change: (c, also = []) => {
      form.edit((e, now) => {
        const from = e?.base ?? now;
        const was = fields(from);
        const next = { ...(e?.value ?? was), ...c };
        return sameJson(next, was) ? null : { base: from, value: next };
      });
      setErrors((errs) => withoutFields(errs, [...Object.keys(c), ...also]));
    },
    errors,
    setErrors,
    problem:
      conflict === null && Object.keys(fieldErrors(saving.error)).length === 0
        ? saving.error
        : null,
    refusal: saving.error,
    conflict,
    saving: saving.isPending,
    ready,
    submit: () => {
      if (ready) {
        saving.mutate({ value, base });
      }
    },
    reload: async () => {
      setErrors({});
      await form.reload();
    },
    discard: () => {
      setErrors({});
      form.discard();
    },
  };
}
