import type {
  Channel,
  ChannelAction,
  ChannelActions,
  Lockdown,
  LockdownPreview,
  LockdownStatus,
  Purge,
  PurgePreview,
} from "@/api/gen/mod";

// The Channels page's test data: a category with two channels, one with threads, and a channel
// outside it.

export const general = "1200000000000000001";
export const media = "1200000000000000002";
export const rowan = "1100000000000000001";
export const ana = "1188000000000000472";

function channel(id: string, name: string, over: Partial<Channel> = {}): Channel {
  return {
    id,
    name,
    type: 0,
    parentId: null,
    delay: 0,
    actions: ["purge", "slowmode"],
    lock: null,
    ...over,
  };
}

export function channels(over: Partial<Channel> = {}): Channel[] {
  return [
    channel("1200000000000000009", "Lounge", { type: 4, actions: [] }),
    channel("1200000000000000003", "rules", { actions: [] }),
    channel(general, "general", { parentId: "1200000000000000009", delay: 5400, ...over }),
    channel(media, "media", { parentId: "1200000000000000009", actions: ["purge"] }),
    channel("1200000000000000005", "plans", { type: 11, parentId: general, actions: ["purge"] }),
    channel("1200000000000000006", "recipes", { type: 11, parentId: general }),
  ];
}

export function purgeOf(over: Partial<Purge> = {}): Purge {
  return {
    asked: 340,
    deleted: 340,
    from: "2026-12-12T10:00:00Z",
    to: "2026-12-12T12:00:00Z",
    member: null,
    only: "",
    contains: "",
    ...over,
  };
}

export function action(over: Partial<ChannelAction> = {}): ChannelAction {
  return {
    id: "7",
    channelId: general,
    channelName: "general",
    action: "purge",
    moderatorId: rowan,
    source: "dashboard",
    state: "done",
    cause: "",
    reason: "",
    endsAt: null,
    endChanged: false,
    kept: 0,
    unclear: false,
    createdAt: "2026-12-12T12:01:00Z",
    finishedAt: "2026-12-12T12:01:05Z",
    delay: null,
    purge: purgeOf(),
    lockdown: null,
    ...over,
  };
}

export function history(...items: ChannelAction[]): ChannelActions {
  return {
    items,
    next: "",
    people: {
      [rowan]: { id: rowan, name: "Rowan", avatar: "", left: false },
      [ana]: { id: ana, name: "ana", avatar: "", left: false },
    },
  };
}

export function preview(over: Partial<PurgePreview> = {}): PurgePreview {
  return {
    token: "tok-1",
    count: 340,
    from: "2026-12-12T10:00:00Z",
    to: "2026-12-12T12:00:00Z",
    kept: "",
    scanned: 340,
    ...over,
  };
}

/** GET /lockdown: none unless given one. */
export function lockdownStatus(
  lockdown: Partial<Lockdown> | null = null,
  unlocking = 0,
): LockdownStatus {
  return {
    lockdown: lockdown === null ? null : { ...noLockdown, ...lockdown },
    unlocking,
    people: history().people,
  };
}

const noLockdown: Lockdown = {
  id: "7",
  moderatorId: rowan,
  reason: "",
  startedAt: "2026-12-12T12:01:00Z",
  endsAt: null,
  channels: 80,
  locked: 80,
  locking: 0,
  failed: [],
  hiddenFailed: 0,
};

export function lockdownPreview(over: Partial<LockdownPreview> = {}): LockdownPreview {
  return { count: 80, held: 0, lacking: 0, silenced: false, version: "v1", ...over };
}
