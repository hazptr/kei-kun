import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  type Access,
  type Check,
  type Grant,
  type History,
  type Patch,
  PathAccess,
  PathCheck,
  PathHistory,
  type Role,
} from "@/api/gen/accessapi";
import { CodeConflict } from "@/api/gen/webapi";
import { ApiError, useApi } from "./api";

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

/** GET /api/access. */
export function useAccess(enabled = true) {
  const api = useApi();
  return useQuery({
    queryKey: accessKey,
    queryFn: ({ signal }) => api.get<Access>(PathAccess, signal),
    enabled,
  });
}

/** A change to the document: Patch without its base revision, which the save fills in. */
export type AccessChange = Omit<Patch, "baseRevision">;

/**
 * PATCH /api/access against the revision on screen. The answer (the page) replaces it; a 409
 * conflict's page replaces it too, and the error still goes to the caller.
 */
export function useSaveAccess() {
  const api = useApi();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (change: AccessChange) => {
      const base = queryClient.getQueryData<Access>(accessKey);
      if (base === undefined) {
        throw new Error("access not loaded");
      }
      try {
        return await api.send<Access>("PATCH", PathAccess, {
          baseRevision: base.revision,
          ...change,
        });
      } catch (err) {
        if (err instanceof ApiError && err.code === CodeConflict && isAccess(err.data)) {
          queryClient.setQueryData(accessKey, err.data);
        }
        throw err;
      }
    },
    onSuccess: async (saved) => {
      queryClient.setQueryData(accessKey, saved);
      await queryClient.invalidateQueries({ queryKey: accessHistoryKey });
      await queryClient.invalidateQueries({ queryKey: ["access", "check"] });
    },
  });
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
  });
}

/** History page size. */
export const historyLimit = 20;

/** GET /api/access/history, newest first, paged by its cursor. */
export function useAccessHistory() {
  const api = useApi();
  return useInfiniteQuery({
    queryKey: accessHistoryKey,
    queryFn: ({ pageParam, signal }) => {
      const q = new URLSearchParams({ limit: String(historyLimit) });
      if (pageParam !== "") {
        q.set("before", pageParam);
      }
      return api.get<History>(`${PathHistory}?${q.toString()}`, signal);
    },
    initialPageParam: "",
    getNextPageParam: (last) => (last.next === "" ? undefined : last.next),
  });
}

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
