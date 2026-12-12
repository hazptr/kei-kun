import { queryOptions, useQuery } from "@tanstack/react-query";
import type { Channels, Index, Roles } from "@/api/gen/settingsapi";
import { type Api, useApi } from "@/app/api";
import {
  channelsKey,
  channelsPath,
  groupsKey,
  groupsPath,
  type Names,
  rolesKey,
  rolesPath,
} from "./model";

/** The groups query (GET /api/m/settings/groups), for useQuery and fetchQuery alike. */
export function groupsQuery(api: Api) {
  return queryOptions({
    queryKey: groupsKey,
    queryFn: ({ signal }) => api.get<Index>(groupsPath, signal),
  });
}

/** Every settings group. */
export function useGroups() {
  return useQuery(groupsQuery(useApi()));
}

/** The pickers' channels and roles, loaded only when a form has such a field. */
export function usePickers(needChannels: boolean, needRoles: boolean) {
  const api = useApi();
  const channels = useQuery({
    queryKey: channelsKey,
    queryFn: ({ signal }) => api.get<Channels>(channelsPath, signal),
    enabled: needChannels,
  });
  const roles = useQuery({
    queryKey: rolesKey,
    queryFn: ({ signal }) => api.get<Roles>(rolesPath, signal),
    enabled: needRoles,
  });
  const names: Names = {
    channels: channels.data?.channels ?? [],
    roles: roles.data?.roles ?? [],
  };
  return { names, channels, roles };
}

export type Pickers = ReturnType<typeof usePickers>;
