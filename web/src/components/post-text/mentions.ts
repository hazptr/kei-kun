import { type QueryKey, useQuery } from "@tanstack/react-query";
import { useApi } from "@/app/api";
import { slowPollMs } from "@/app/query";
import type { RoleOption } from "@/components/picker";

// The roles and channels a text field offers: the lists the pages read anyway, by their own keys, so one
// that is already here isn't asked for again.

/** Where one of the lists is read, and the key its page keeps it under. */
export interface ListSource {
  readonly key: QueryKey;
  readonly path: string;
}

/** The lists a text may mention from; without one that kind isn't offered. */
export interface MentionLists {
  readonly roles?: ListSource | undefined;
  readonly channels?: ListSource | undefined;
}

/** What the list shows of a channel. */
export interface ChannelName {
  readonly id: string;
  readonly name: string;
  readonly type: number;
}

/** A list, once `needed`: it isn't polled for the field's sake. */
function useNamed<T>(source: ListSource | undefined, needed: boolean): T | undefined {
  const api = useApi();
  return useQuery({
    queryKey: source?.key ?? ["none"],
    queryFn: ({ signal }) => api.get<T>(source?.path ?? "", signal),
    enabled: needed && source !== undefined,
    staleTime: slowPollMs,
    refetchInterval: false,
  }).data;
}

/** The roles, highest first, @everyone (which a server lists as a role) left out. */
export function useRoleNames(
  source: ListSource | undefined,
  needed: boolean,
): readonly RoleOption[] | undefined {
  return useNamed<{ readonly roles: readonly RoleOption[] }>(source, needed)?.roles.filter(
    (r) => r.name !== "@everyone",
  );
}

/** Discord's number of a category: nothing to mention. */
const category = 4;

/** The channels by position, without the categories. */
export function useChannelNames(
  source: ListSource | undefined,
  needed: boolean,
): readonly ChannelName[] | undefined {
  return useNamed<{ readonly channels: readonly ChannelName[] }>(source, needed)?.channels.filter(
    (c) => c.type !== category,
  );
}
