import type { Section } from "@/api/gen/dashboard";
import type {
  BoardRow,
  Cards,
  ImportReport,
  ImportState,
  LastImport,
  Leaderboard,
  MemberLevels,
  Reward,
  RewardRole,
  Rewards,
  XPChangeRow,
} from "@/api/gen/levels";
import { person } from "@/test/app";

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

/** The cards' look; the defaults unless changed. */
export function cards(over: Partial<Cards> = {}): Cards {
  return {
    accent: "#6d7cff",
    background: "glow",
    version: 0,
    hasImage: false,
    imageRev: 0,
    ...over,
  };
}

/** Who made the changes. */
export const rowan = "1188000000000000500";

export function xpChange(over: Partial<XPChangeRow> = {}): XPChangeRow {
  return {
    id: 7,
    actor: rowan,
    via: "dashboard",
    oldXp: 1000,
    newXp: 1500,
    reason: "Event prize",
    at: "2026-12-20T10:00:00Z",
    ...over,
  };
}

/** A member at level 5, second in the server, with two changes. */
export function memberLevels(over: Partial<MemberLevels> = {}): MemberLevels {
  return {
    xp: 1500,
    level: 5,
    week: 240,
    into: 350,
    need: 475,
    rank: 2,
    messages: 1234,
    changes: [
      xpChange(),
      xpChange({ id: 3, actor: null, via: "import", oldXp: 0, newXp: 1000, reason: "" }),
    ],
    people: { [rowan]: person(rowan, "Rowan") },
    ...over,
  };
}

/** The place of member `n`. */
export function boardRow(n: number, over: Partial<BoardRow> = {}): BoardRow {
  return { rank: n, user: `12150000000000020${n}`, level: 5, xp: 1500, messages: 100, ...over };
}

/** A page of the leaderboard, its members named "Member <rank>". */
export function board(items: BoardRow[], next = ""): Leaderboard {
  const people = items.map(({ user, rank }) => [
    user,
    { id: user, name: `Member ${rank}`, avatar: "", left: false },
  ]);
  return { items, next, people: Object.fromEntries(people) };
}

export const levelsSection: Section = { name: "levels", title: "Levels", cap: "dashboard.use" };
export const settingsSection: Section = {
  name: "settings",
  title: "Settings",
  cap: "settings.view",
};

// The import tests' data: a synthetic export's report (no real server's members or roles).

export const importGuild = "1215000000000000001";

export function importReport(over: Partial<ImportReport> = {}): ImportReport {
  return {
    dryRun: true,
    written: false,
    map: "levels",
    file: {
      guild: importGuild,
      name: "Test server",
      takenAt: "2026-12-22T05:00:00.000Z",
      bound: importGuild,
      pages: {
        recorded: true,
        members: 1250,
        total: 1250,
        read: 25,
        available: 25,
        failed: 0,
        orderViolations: 0,
      },
    },
    refusals: [],
    warnings: [],
    rows: 1250,
    insert: 1100,
    change: 140,
    unchanged: 10,
    imported: 0,
    mismatches: [],
    mismatchCount: 0,
    levels: [
      { level: 0, amari: 1000, mapped: 1000, current: 1210 },
      { level: 5, amari: 200, mapped: 200, current: 40 },
      { level: 12, amari: 50, mapped: 50, current: 0 },
    ],
    top: [
      {
        user: "1215000000000000700",
        name: "Avery",
        exp: 9349,
        amariLevel: 22,
        oldXp: 120,
        newXp: 32384,
        level: 22,
      },
      {
        user: "1215000000000000701",
        name: "Blake",
        exp: 3326,
        amariLevel: 13,
        oldXp: 0,
        newXp: 9761,
        level: 13,
      },
    ],
    rewards: [
      { role: roleIds.newcomer, name: "Newcomer", color: 0x3498db, amari: 5, ours: 5 },
      { role: roleIds.regular, name: "Regular", color: 0x2ecc71, amari: 12, ours: 10 },
      { role: roleIds.free, name: "", color: 0, amari: 20, ours: 0 },
      { role: roleIds.high, name: "Admins", color: 0xe74c3c, amari: 0, ours: 30 },
    ],
    ...over,
  };
}

/** The import's state: none yet. */
export function importState(over: Partial<ImportState> = {}): ImportState {
  return { running: null, last: null, syncs: "on", ...over };
}

/** A written import, all done. */
export function lastImport(over: Partial<LastImport> = {}): LastImport {
  return {
    at: new Date(Date.now() - 2 * 3_600_000).toISOString(),
    insert: 1100,
    change: 140,
    marked: true,
    synced: true,
    ...over,
  };
}
