import { queryOptions, useQuery } from "@tanstack/react-query";
import type { Labels } from "@/api/gen/github";
import type { Channels, Group, Index, Revision, Roles } from "@/api/gen/settingsapi";
import { type Api, useApi } from "@/app/api";
import { useInstall, useReread } from "@/app/form-base";
import { pollEvery, sessionPollMs, slowPollMs } from "@/app/query";
import {
  channelsKey,
  channelsPath,
  groupsKey,
  groupsPath,
  labelsKey,
  labelsPath,
  type Names,
  revisionPath,
  rolesKey,
  rolesPath,
  withGroup,
} from "./model";

/** The groups query (GET /api/m/settings/groups), for useQuery and fetchQuery alike. */
export function groupsQuery(api: Api) {
  return queryOptions({
    queryKey: groupsKey,
    queryFn: ({ signal }) => api.get<Index>(groupsPath, signal),
    refetchInterval: pollEvery(sessionPollMs),
  });
}

/** Every settings group. */
export function useGroups() {
  return useQuery(groupsQuery(useApi()));
}

/** A group's document at a revision, which never changes; null asks nothing. */
export function useRevision(name: string, revision: number | null) {
  const api = useApi();
  return useQuery({
    queryKey: ["settings", "revision", name, revision],
    queryFn: ({ signal }) => api.get<Revision>(revisionPath(name, revision ?? 0), signal),
    enabled: revision !== null,
    staleTime: Number.POSITIVE_INFINITY,
    refetchInterval: false,
  });
}

/** Puts a group, a save's or a refusal's answer, in the index, unless that holds a later revision
 * of it. */
export function useInstallGroup(): (group: Group) => Promise<void> {
  const install = useInstall();
  return (group) => install<Index>(groupsKey, (old) => withGroup(old, group));
}

/** Reads the groups again and answers the one named; undefined when that failed. */
export function useRereadGroup(name: string): () => Promise<Group | undefined> {
  return useReread<Index, Group>(groupsKey, (i) => i.groups.find((g) => g.name === name));
}

/** The pickers' channels, roles and issue labels, loaded only when a form has such a field. */
export function usePickers(needChannels: boolean, needRoles: boolean, needLabels = false) {
  const api = useApi();
  const channels = useQuery({
    queryKey: channelsKey,
    queryFn: ({ signal }) => api.get<Channels>(channelsPath, signal),
    enabled: needChannels,
    refetchInterval: pollEvery(slowPollMs),
  });
  const roles = useQuery({
    queryKey: rolesKey,
    queryFn: ({ signal }) => api.get<Roles>(rolesPath, signal),
    enabled: needRoles,
    refetchInterval: pollEvery(slowPollMs),
  });
  const labels = useQuery({
    queryKey: labelsKey,
    queryFn: ({ signal }) => api.get<Labels>(labelsPath, signal),
    enabled: needLabels,
    refetchInterval: pollEvery(slowPollMs),
  });
  const names: Names = {
    channels: channels.data?.channels ?? [],
    roles: roles.data?.roles ?? [],
  };
  return { names, channels, roles, labels };
}

export type Pickers = ReturnType<typeof usePickers>;
