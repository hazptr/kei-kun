import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  type Access,
  type Check,
  type Grant,
  type History,
  type Patch,
  PathAccess,
  PathCheck,
  PathHistory,
  type Revision,
  type Role,
} from "@/api/gen/accessapi";
import { ApiError, useApi } from "./api";
import {
  type Conflict,
  type FieldEdits,
  isConflict,
  latest,
  useFormBase,
  useInstall,
  useReread,
} from "./form-base";
import type { ListSource } from "./list-data";
import { pollEvery, pollMs, slowPollMs } from "./query";

// The Access page's data (ADR 0018 §8): GET and PATCH /api/access, the member check and the
// access group's history. The server decides every change; this only builds the requests.

export const accessKey = ["access"] as const;
export const accessHistoryKey = ["access", "history"] as const;
export const accessCheckKey = (user: string) => ["access", "check", user] as const;

/** The capability every dashboard page needs, the Access page's. */
export const CapUse = "dashboard.use";

/** The capability that changes groups and grants (locked: owner and Administrators). */
export const CapManage = "access.manage";

/** The built-in groups' IDs. */
export const GroupStaff = "staff";
export const GroupModerators = "moderators";

interface AccessOpts {
  readonly enabled?: boolean;
  /** How often to ask, for a page that only shows some of it. */
  readonly every?: number;
}

/** GET /api/access. */
export function useAccess({ enabled = true, every = pollMs }: AccessOpts = {}) {
  const api = useApi();
  return useQuery({
    queryKey: accessKey,
    queryFn: ({ signal }) => api.get<Access>(PathAccess, signal),
    enabled,
    refetchInterval: pollEvery(every),
  });
}

/** A change to the document: Patch without its base revision. */
export type AccessChange = Omit<Patch, "baseRevision">;

/** A change and the document it was made on. */
export interface AccessSave {
  readonly base: Access;
  readonly change: AccessChange;
}

const revision = (a: Access) => a.revision;

/**
 * PATCH /api/access against the document the change was made on. The answer (the page) replaces the
 * one shown; a 409 conflict's page replaces it too, and the error still goes to the caller.
 */
export function useSaveAccess() {
  const api = useApi();
  const queryClient = useQueryClient();
  const install = useInstall();
  return useMutation({
    mutationFn: async ({ base, change }: AccessSave) => {
      try {
        return await api.send<Access>("PATCH", PathAccess, {
          baseRevision: base.revision,
          ...change,
        });
      } catch (err) {
        if (isConflict(err) && isAccess(err.data)) {
          await install(accessKey, latest(err.data, revision));
          void queryClient.invalidateQueries({ queryKey: accessHistoryKey });
        }
        throw err;
      }
    },
    onSuccess: async (saved) => {
      await install(accessKey, latest(saved, revision));
      await queryClient.invalidateQueries({ queryKey: accessHistoryKey });
      await queryClient.invalidateQueries({ queryKey: ["access", "check"] });
    },
  });
}

/** One record of the document as its row edits it. */
export interface AccessRecord<V> {
  /** The record as the row shows it: the edit, else the stored one. */
  readonly value: V;
  readonly dirty: boolean;
  readonly change: (value: V) => void;
  /** The document a save of the row goes against. */
  readonly base: Access;
  readonly conflict: Conflict<Access> | null;
  readonly saving: boolean;
  readonly error: unknown;
  /** Saves a change of the row, unless the record changed elsewhere; what it saved is no edit
   * any more. */
  readonly save: (change: AccessChange) => void;
  readonly reload: () => Promise<unknown>;
  readonly discard: () => void;
}

/**
 * A row's record of the document (`of`; `stored` is the last one known) and its edit. Someone
 * else's save of another record moves the row's base along; one of this record is a conflict.
 */
export function useAccessRecord<V>(
  access: Access,
  of: (a: Access) => V | undefined,
  stored: V,
  same: (a: V, b: V) => boolean,
): AccessRecord<V> {
  const save = useSaveAccess();
  const form = useFormBase<Access, FieldEdits<Access, V>>({
    current: access,
    version: revision,
    same: (e, a) => {
      const v = of(a);
      return v !== undefined && same(of(e.base) ?? stored, v);
    },
    gone: of(access) === undefined,
    save,
    reread: useReread<Access>(accessKey),
  });
  return {
    value: form.edits?.value ?? stored,
    dirty: form.edits !== null,
    change: (value) =>
      form.edit((e, a) => {
        const base = e?.base ?? a;
        return same(value, of(base) ?? stored) ? null : { base, value };
      }),
    base: form.base,
    conflict: form.conflict,
    saving: save.isPending,
    error: form.conflict === null ? save.error : null,
    save: (change) => {
      if (form.conflict === null) {
        const sent = form.edits?.value;
        save.mutate(
          { base: form.base, change },
          {
            // Changes made while the save was in flight move onto what it saved.
            onSuccess: (saved) =>
              form.edit((e) =>
                e === null || e.value === sent || same(e.value, of(saved) ?? stored)
                  ? null
                  : { base: saved, value: e.value },
              ),
          },
        );
      }
    },
    reload: form.reload,
    discard: form.discard,
  };
}

function isAccess(v: unknown): v is Access {
  return typeof v === "object" && v !== null && "revision" in v && "declarers" in v;
}

/** GET /api/access/check/{user}; idle without a user. */
export function useAccessCheck(user: string) {
  const api = useApi();
  return useQuery({
    queryKey: accessCheckKey(user),
    queryFn: ({ signal }) =>
      api.get<Check>(PathCheck.replace("{user}", encodeURIComponent(user)), signal),
    enabled: user !== "",
    refetchInterval: pollEvery(slowPollMs),
  });
}

/** History page size. */
export const historyLimit = 20;

/** GET /api/access/history, newest first. */
export const accessHistory: ListSource<Revision, History> = {
  key: accessHistoryKey,
  path: `${PathHistory}?limit=${historyLimit}`,
  id: (r) => r.revision,
};

/** The field errors of a failed save at one record ("grants.mod.ban"), their messages. */
export function fieldMessages(err: unknown, field: string): string[] {
  if (!(err instanceof ApiError)) {
    return [];
  }
  return err.fields.filter((f) => f.field === field).map((f) => f.message);
}

/** Whether the failure is about the record at field, or not about any record. */
export function concerns(err: unknown, field: string): boolean {
  return (
    !(err instanceof ApiError) || err.fields.length === 0 || fieldMessages(err, field).length > 0
  );
}

/** The roles a picker offers: the server's, @everyone only when `everyone`. */
export function pickableRoles(access: Access, everyone: boolean): Role[] {
  return access.roles.filter((r) => everyone || r.id !== access.everyone);
}

/** Whether the Moderators group has no roles: its capabilities reach only the owner and
 * Administrators (ADR 0018 §13). */
export function moderatorsEmpty(access: Access): boolean {
  return access.groups.find((g) => g.id === GroupModerators)?.roles.length === 0;
}

/** A group's name by ID; the ID for one the document doesn't hold. */
export function groupName(access: Access, id: string): string {
  return access.groups.find((g) => g.id === id)?.name ?? id;
}

/** Whether a and b hold the same items, order aside. */
export function sameSet(a: readonly string[], b: readonly string[]): boolean {
  const x = new Set(a);
  const y = new Set(b);
  return x.size === y.size && [...x].every((v) => y.has(v));
}

export function sameGrant(a: Grant, b: Grant): boolean {
  return sameSet(a.groups, b.groups) && sameSet(a.roles, b.roles) && a.hand === b.hand;
}

/** Whether next reaches anyone grant doesn't: a group, a role or hand added. */
export function widens(grant: Grant, next: Grant): boolean {
  return (
    next.groups.some((g) => !grant.groups.includes(g)) ||
    next.roles.some((r) => !grant.roles.includes(r)) ||
    (next.hand && !grant.hand)
  );
}

/** A group ID as the document takes it: lower-case letters, digits and dashes. */
export const groupIdPattern = /^[a-z0-9-]+$/;
