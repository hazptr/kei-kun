import type { Section } from "@/api/gen/dashboard";
import type { Reward, RewardRole, Rewards } from "@/api/gen/levels";

// The levels tests' data: a server with rewards in every state and roles the viewer can and
// can't add.

export const roleIds = {
  high: "1215000000000000305",
  bot: "1215000000000000300",
  seniors: "1215000000000000312",
  free: "1215000000000000310",
  managed: "1215000000000000306",
  regular: "1215000000000000303",
  newcomer: "1215000000000000301",
  gone: "1215000000000000307",
} as const;

export function reward(over: Partial<Reward> = {}): Reward {
  return {
    role: roleIds.newcomer,
    level: 5,
    name: "Newcomer",
    color: 0x3498db,
    state: "ok",
    ...over,
  };
}

export function role(over: Partial<RewardRole> = {}): RewardRole {
  return { id: roleIds.free, name: "Free", color: 0, refusal: "", level: 0, ...over };
}

export function rewards(over: Partial<Rewards> = {}): Rewards {
  return {
    rewards: [
      reward(),
      reward({ role: roleIds.regular, level: 10, name: "Regular", color: 0x2ecc71 }),
      reward({ role: roleIds.gone, level: 15, name: "", color: 0, state: "deleted" }),
      reward({
        role: roleIds.high,
        level: 30,
        name: "Admins",
        color: 0xe74c3c,
        state: "above_bot",
      }),
      reward({
        role: roleIds.managed,
        level: 40,
        name: "Booster",
        color: 0xf47fff,
        state: "managed",
      }),
    ],
    roles: [
      role({ id: roleIds.high, name: "Admins", refusal: "above_bot", level: 30 }),
      role({ id: roleIds.bot, name: "Helper", refusal: "above_bot" }),
      role({ id: roleIds.seniors, name: "Seniors", refusal: "above_you" }),
      role({ id: roleIds.free, name: "Free" }),
      role({ id: roleIds.managed, name: "Booster", refusal: "managed", level: 40 }),
      role({ id: roleIds.regular, name: "Regular", refusal: "rewarded", level: 10 }),
      role({ id: roleIds.newcomer, name: "Newcomer", refusal: "rewarded", level: 5 }),
    ],
    mode: "stack",
    syncs: "on",
    outbox: { due: 0, retrying: 0 },
    ...over,
  };
}

export const levelsSection: Section = { name: "levels", title: "Levels", cap: "dashboard.use" };
export const settingsSection: Section = {
  name: "settings",
  title: "Settings",
  cap: "settings.view",
};
