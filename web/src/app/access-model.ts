import { queryOptions, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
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
import { type Api, ApiError, useApi } from "./api";
import {
  type Conflict,
  type FieldEdits,
  isConflict,
  latest,
  newer,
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

/** The query of GET /api/access. */
export function accessQuery(api: Api) {
  return queryOptions({
    queryKey: accessKey,
    queryFn: ({ signal }) => api.get<Access>(PathAccess, signal),
  });
}

/** GET /api/access. */
export function useAccess({ enabled = true, every = pollMs }: AccessOpts = {}) {
  return useQuery({
    ...accessQuery(useApi()),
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
  /** Whether a newer document still holds what the change was made on: it then goes against that one. */
  readonly same?: (now: Access) => boolean;
}

/** How often a save is sent again after other records were saved meanwhile. */
const saveTries = 3;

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
    mutationFn: async ({ base, change, same }: AccessSave) => {
      for (let at = base, left = saveTries; ; left--) {
        try {
          return await api.send<Access>("PATCH", PathAccess, {
            baseRevision: at.revision,
            ...change,
          });
        } catch (err) {
          const theirs = isConflict(err) && isAccess(err.data) ? err.data : undefined;
          if (theirs !== undefined) {
            await install(accessKey, latest(theirs, revision));
            void queryClient.invalidateQueries({ queryKey: accessHistoryKey });
          }
          if (
            left <= 1 ||
            theirs === undefined ||
            !newer(theirs.revision, at.revision) ||
            same?.(theirs) !== true
          ) {
            throw err;
          }
          at = theirs;
        }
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

/** The ID of a new group, made from its name: lower-case letters, digits and dashes, unlike the others'. */
export function newGroupId(access: Access, name: string): string {
  const max = access.limits.groupId;
  const plain = name
    .normalize("NFKD")
    .toLowerCase()
    .replace(/\p{M}/gu, "")
    .replace(/[^a-z0-9]+/g, "-")
    .slice(0, max)
    .replace(/^-|-$/g, "");
  const base = plain === "" ? "group" : plain;
  for (let n = 1; ; n++) {
    const end = n === 1 ? "" : `-${n}`;
    const id = base.slice(0, max - end.length) + end;
    if (!access.groups.some((g) => g.id === id)) {
      return id;
    }
  }
}

/** Whether the members of `group` have what `g` gives. Moderators are Staff, whose own roles don't name
 * theirs. */
export const inGrant = (g: Pick<Grant, "groups">, group: string): boolean =>
  g.groups.includes(group) || (group === GroupModerators && g.groups.includes(GroupStaff));

/** The roles with the permission `id` that can't open the dashboard, and the grant that lets them;
 * undefined when every one can. */
export function withoutDashboard(
  access: Access,
  id: string,
): { readonly roles: readonly string[]; readonly grant: Grant } | undefined {
  const grantOf = (cap: string) =>
    access.declarers.flatMap((d) => d.caps).find((c) => c.id === cap)?.grant;
  const rolesOf = (g: Grant) => [
    ...g.roles,
    ...access.groups.filter((x) => inGrant(g, x.id)).flatMap((x) => x.roles),
  ];
  const use = grantOf(CapUse);
  const grant = grantOf(id);
  if (use === undefined || grant === undefined) {
    return undefined;
  }
  const open = new Set(rolesOf(use));
  if (open.has(access.everyone)) {
    return undefined;
  }
  const roles = [...new Set(rolesOf(grant))].filter((r) => !open.has(r) && r !== access.everyone);
  return roles.length === 0
    ? undefined
    : { roles, grant: { ...use, roles: [...use.roles, ...roles] } };
}
