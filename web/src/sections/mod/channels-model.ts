import {
  ActionLock,
  ActionLockdown,
  ActionLockdownEnd,
  ActionPurge,
  ActionSlowmode,
  ActionUnlock,
  type Channel,
  type ChannelAction,
  type ChannelLock,
  LockActive,
  LockApplying,
  type LockdownResult,
  LockLifting,
  MaxFilterIDs,
  OnlyAttachments,
  OnlyBots,
  OnlyLinks,
  PathActiveChannels,
  PathChannelAction,
  PathChannelActions,
  PathChannels,
  PathLock,
  PathLockdown,
  PathLockdownEnd,
  PathLockdownPreview,
  PathPurge,
  PathPurgePreview,
  PathSlowmode,
  PathUnlock,
  type Purge,
  StateDone,
  StateFailed,
  StateInterrupted,
  StatePartial,
  StateRunning,
} from "@/api/gen/mod";
import { fullTime, isId } from "@/app/list";
import { type MessageId, t } from "@/app/strings";
import type { Offers } from "@/components/post-text/post-text";
import { apiBase, labelOf, reasonOffers } from "./model";

// The Channels page (ADR 0025 §10): its requests, the filters in its URL, the channels as a tree and
// the words for what was done to them.

export const channelsPath = `${apiBase}${PathChannels}`;
export const channelsKey = ["mod", "channels"] as const;
/** What a case's reason may hold: the audit log shows one of the server's emoji as its text. */
export const caseReasonOffers: Offers = {
  ...reasonOffers,
  channels: { key: channelsKey, path: channelsPath },
};
export const activeChannelsPath = `${apiBase}${PathActiveChannels}`;
export const activeChannelsKey = ["mod", "active", "channels"] as const;
export const lockdownPath = `${apiBase}${PathLockdown}`;
export const lockdownPreviewPath = `${apiBase}${PathLockdownPreview}`;
export const lockdownEndPath = `${apiBase}${PathLockdownEnd}`;
export const lockdownKey = ["mod", "lockdown"] as const;
/** The history's keys, whatever its filters. */
export const historyKey = ["mod", "channel-actions"] as const;

const channelPath = (path: string) => (id: string) => `${apiBase}${path.replace("{channel}", id)}`;
export const previewPath = channelPath(PathPurgePreview);
export const purgePath = channelPath(PathPurge);
export const slowmodePath = channelPath(PathSlowmode);
export const lockPath = channelPath(PathLock);
export const unlockPath = channelPath(PathUnlock);

/** GET /channel-actions/{id}'s path. */
export function actionPath(id: string): string {
  return `${apiBase}${PathChannelAction.replace("{id}", id)}`;
}

/** The query key of one channel action. */
export function actionKey(id: string): readonly [string, string, string] {
  return ["mod", "channel-action", id];
}

/** The capability that opens the Messages section (modlog.CapMessages). */
export const capMessages = "modlog.messages";

/** The capability that starts and ends a lockdown (mod.CapLockdown). */
export const capLockdown = "mod.lockdown";

/** The channel actions, in the filter's order, with their labels. */
export const channelActionLabels: Readonly<Record<string, MessageId>> = {
  [ActionPurge]: "mod.purge",
  [ActionSlowmode]: "mod.slowmode",
  [ActionLock]: "mod.lock",
  [ActionUnlock]: "mod.unlock",
  [ActionLockdown]: "mod.lockdown",
  [ActionLockdownEnd]: "mod.lockdownEnd",
};

/** The kinds a purge can be limited to, with their labels. */
export const onlyLabels: Readonly<Record<string, MessageId>> = {
  [OnlyBots]: "mod.only.bots",
  [OnlyLinks]: "mod.only.links",
  [OnlyAttachments]: "mod.only.attachments",
};

/** The label of a purge's kind. */
export function labelOfOnly(only: string): string {
  return labelOf(onlyLabels, only);
}

/** An action's states, with their labels. */
const stateLabels: Readonly<Record<string, MessageId>> = {
  [StateRunning]: "mod.state.running",
  [StateDone]: "mod.state.done",
  [StatePartial]: "mod.state.partial",
  [StateFailed]: "mod.state.failed",
  [StateInterrupted]: "mod.state.interrupted",
};

/** Why an action stopped, with their labels; one without says no more than its state. */
const causeLabels: Readonly<Record<string, MessageId>> = {
  permissions: "mod.cause.permissions",
  rate_limited: "mod.cause.rate_limited",
  unknown_channel: "mod.cause.unknown_channel",
  archived: "mod.cause.archived",
  stopped: "mod.cause.stopped",
  busy: "mod.cause.busy",
  log_channel: "mod.cause.log_channel",
  pins: "mod.cause.pins",
  no_answer: "mod.cause.no_answer",
  already: "mod.cause.already",
  replaced: "mod.cause.replaced",
  open: "mod.cause.open",
};

/** Why the last attempt on a lock failed; one Discord didn't answer never reads as failed. */
export function causeText(cause: string): string {
  if (cause === "no_answer") {
    return t("mod.noAnswer");
  }
  const state = t("mod.state.failed");
  return Object.hasOwn(causeLabels, cause)
    ? t("mod.stateCause", { state, cause: labelOf(causeLabels, cause) })
    : state;
}

/** An action's state, and whether it needs a look. One Discord didn't answer never reads as failed. */
export function stateOf(a: ChannelAction): { readonly text: string; readonly bad: boolean } {
  if (a.unclear) {
    return { text: t("mod.noAnswer"), bad: true };
  }
  const state = labelOf(stateLabels, a.state);
  // A lock's or unlock's row that another took the place of, or with nothing to lock, needs none.
  const fine = ["already", "replaced"].includes(a.cause);
  const bad = a.state !== StateDone && a.state !== StateRunning && !fine;
  return Object.hasOwn(causeLabels, a.cause)
    ? { text: t("mod.stateCause", { state, cause: labelOf(causeLabels, a.cause) }), bad }
    : { text: state, bad };
}

const lockLabels: Readonly<Record<string, MessageId>> = {
  [LockApplying]: "mod.lock.applying",
  [LockActive]: "mod.lock.active",
  [LockLifting]: "mod.lock.lifting",
};

/** A lock's state; a lockdown's says so. */
export function lockState(l: ChannelLock): string {
  if (l.lockdown && l.state === LockActive) {
    return t("mod.lockdown");
  }
  return labelOf(lockLabels, l.state);
}

/** When a lock ends. */
export function untilText(endsAt: string | null): string {
  return endsAt === null ? t("mod.untilUnlocked") : t("mod.until", { time: fullTime(endsAt) });
}

/** The channel an action was about; a lockdown's is the whole server. */
export function whereOf(a: ChannelAction): string {
  return a.lockdown === null ? a.channelName : t("mod.server");
}

/** How far a lockdown, or its end, came; the channels it is about until all were tried. */
export function lockdownText(a: ChannelAction, l: LockdownResult): string {
  if (l.done === null) {
    return t("mod.lockdown.channels", { count: l.channels });
  }
  const args = { count: l.done, of: l.channels };
  return a.action === ActionLockdown
    ? t("mod.lockdown.lockedOf", args)
    : t("mod.lockdown.unlockedOf", args);
}

/** Whether locking the channel gives the lock it has another end. */
export function hasLock(c: Pick<Channel, "lock">): boolean {
  return c.lock !== null && c.lock.state !== LockLifting;
}

/** How long after its start an action may still end: two minutes in the queue and two at work. One
 * running past that lost its result, and only the bot's next start ends it. */
const runningMaxMs = 5 * 60_000;

/** Whether an action's result is still to come. */
export function unfinished(a: ChannelAction): boolean {
  return a.state === StateRunning && Date.now() - Date.parse(a.createdAt) < runningMaxMs;
}

/** How many of a purge's messages are gone: a running one's, or one the bot was stopped in, isn't
 * known. */
export function deletedText(a: ChannelAction, p: Purge): string {
  if (a.state === StateRunning || a.state === StateInterrupted) {
    return t("mod.messages", { count: p.asked });
  }
  return p.deleted === p.asked
    ? t("mod.deleted", { count: p.deleted })
    : t("mod.deletedOf", { count: p.deleted, asked: p.asked });
}

/** A slowmode as it is typed and as the commands say it, "1h30m"; "0" for none. */
export function delayText(seconds: number): string {
  const parts: [number, string][] = [
    [Math.floor(seconds / 3600), "h"],
    [Math.floor((seconds % 3600) / 60), "m"],
    [seconds % 60, "s"],
  ];
  const s = parts
    .filter(([n]) => n > 0)
    .map(([n, unit]) => `${n}${unit}`)
    .join("");
  return s === "" ? "0" : s;
}

/** Discord's channel type of a category. */
const categoryType = 4;
/** Discord's channel types of threads. */
const threadTypes: readonly number[] = [10, 11, 12];

export interface ChannelNode {
  readonly channel: Channel;
  readonly threads: readonly Channel[];
}

export interface ChannelGroup {
  /** Undefined for the channels outside a category. */
  readonly category: Channel | undefined;
  readonly channels: readonly ChannelNode[];
}

/**
 * The channels by category, in the server's order, those outside one first, each with its threads;
 * only what `q` finds: a category's name keeps its channels, a channel's its threads, and a
 * thread's name brings its channel.
 */
export function channelTree(all: readonly Channel[], q: string): ChannelGroup[] {
  const text = q.trim().toLowerCase();
  const found = (c: Channel) => c.name.toLowerCase().includes(text);
  const byParent = new Map<string, Channel[]>();
  const ids = new Set(all.map((c) => c.id));
  const top: Channel[] = [];
  for (const c of all) {
    if (c.parentId === null || !ids.has(c.parentId)) {
      top.push(c);
    } else {
      const siblings = byParent.get(c.parentId) ?? [];
      siblings.push(c);
      byParent.set(c.parentId, siblings);
    }
  }
  const nodes = (channels: readonly Channel[], keep: boolean) =>
    channels.flatMap((channel): ChannelNode[] => {
      const threads = (byParent.get(channel.id) ?? []).filter((c) => threadTypes.includes(c.type));
      if (keep || found(channel)) {
        return [{ channel, threads }];
      }
      const some = threads.filter(found);
      return some.length === 0 ? [] : [{ channel, threads: some }];
    });
  const isCategory = (c: Channel) => c.type === categoryType;
  return [
    {
      category: undefined,
      channels: nodes(
        top.filter((c) => !isCategory(c)),
        false,
      ),
    },
    ...top.filter(isCategory).map((category) => ({
      category,
      channels: nodes(byParent.get(category.id) ?? [], found(category)),
    })),
  ].filter((g) => g.channels.length > 0);
}

/** The page's search and the history's filters, as they are in the URL. */
export interface ChannelFilters {
  readonly q: string;
  readonly channels: readonly string[];
  readonly moderators: readonly string[];
  readonly actions: readonly string[];
}

/** The filters in `params`; values that aren't valid are left out. */
export function channelFilters(params: URLSearchParams): ChannelFilters {
  const ids = (name: string) =>
    [...new Set(params.getAll(name).filter(isId))].slice(0, MaxFilterIDs);
  return {
    q: (params.get("q") ?? "").trim(),
    channels: ids("channel"),
    moderators: ids("moderator"),
    actions: [
      ...new Set(params.getAll("action").filter((v) => Object.hasOwn(channelActionLabels, v))),
    ],
  };
}

/** The URL's search for the filters. */
export function channelSearch(f: ChannelFilters): URLSearchParams {
  const p = historyParams(f);
  if (f.q !== "") {
    p.set("q", f.q);
  }
  return p;
}

function historyParams(f: ChannelFilters): URLSearchParams {
  const p = new URLSearchParams();
  for (const [name, values] of [
    ["channel", f.channels],
    ["moderator", f.moderators],
    ["action", f.actions],
  ] as const) {
    for (const v of values) {
      p.append(name, v);
    }
  }
  return p;
}

/** GET /channel-actions's path and query for the filters. */
export function historyQuery(f: ChannelFilters): string {
  const s = historyParams(f).toString();
  return `${apiBase}${PathChannelActions}${s === "" ? "" : `?${s}`}`;
}

/** The local day of a time, YYYY-MM-DD. */
function dayOf(at: string): string {
  const d = new Date(at);
  const two = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())}`;
}

/** The Messages page for a purge: its channel, on the days it ran. */
export function purgedMessagesPath(a: ChannelAction): string | undefined {
  if (a.channelId === null || a.purge === null) {
    return undefined;
  }
  const p = new URLSearchParams({
    channel: a.channelId,
    from: dayOf(a.createdAt),
    to: dayOf(a.finishedAt ?? a.createdAt),
  });
  return `/m/modlog/messages?${p.toString()}`;
}
