import type { Access, Capability, Check, History } from "@/api/gen/accessapi";

// The Access page's test data: a server with Staff (21), Mods (22) and Helpers (23), a
// dangerous ban that Discord's picker hides, a sensitive read, an everyone-OK status, and a scope
// its editor (settings.test) changes.

export const everyone = "1215000000000000001";

function cap(over: Partial<Capability> & { id: string; label: string }): Capability {
  const staff = { groups: ["staff"], roles: [], hand: false };
  return {
    help: `${over.label} help`,
    default: staff,
    grant: staff,
    changed: false,
    stored: null,
    ignored: "",
    permission: "",
    required: false,
    dangerous: false,
    locked: false,
    sensitive: false,
    everyoneOk: false,
    picker: false,
    ...over,
  };
}

export function accessDoc(over: Partial<Access> = {}): Access {
  const mods = { groups: ["moderators"], roles: [], hand: true };
  return {
    revision: 3,
    updatedAt: "2026-12-20T10:00:00Z",
    updatedBy: "100",
    via: "dashboard",
    restart: false,
    problems: [],
    everyone,
    manage: true,
    roles: [
      { id: "21", name: "Staff", color: 0x3498db, position: 3, managed: false },
      { id: "22", name: "Mods", color: 0, position: 2, managed: false },
      { id: "23", name: "Helpers", color: 0, position: 1, managed: false },
      { id: everyone, name: "@everyone", color: 0, position: 0, managed: false },
    ],
    rolesKnown: true,
    groups: [
      { id: "staff", name: "Staff", builtin: true, roles: ["21"], usedBy: [] },
      { id: "moderators", name: "Moderators", builtin: true, roles: ["22"], usedBy: [] },
      { id: "helpers", name: "Helpers", builtin: false, roles: ["23"], usedBy: ["mod.read"] },
    ],
    declarers: [
      {
        name: "mod",
        title: "Moderation",
        caps: [
          cap({
            id: "mod.ban",
            label: "Ban",
            default: mods,
            grant: mods,
            permission: "Ban Members",
            required: true,
            dangerous: true,
            picker: true,
          }),
          cap({
            id: "mod.read",
            label: "Read",
            sensitive: true,
            changed: true,
            grant: { groups: ["helpers"], roles: [], hand: false },
          }),
          cap({ id: "status.view", label: "Status", everyoneOk: true }),
          cap({
            id: "access.manage",
            label: "Manage access",
            locked: true,
            dangerous: true,
            default: { groups: [], roles: [], hand: false },
            grant: { groups: [], roles: [], hand: false },
          }),
        ],
        scopes: [
          {
            id: "mod.exempt",
            label: "No logs for",
            help: "Exempt help",
            search: "",
            default: { groups: ["staff"], roles: [] },
            members: { groups: ["staff"], roles: [] },
            changed: false,
            ignored: "",
            editor: "settings.test",
            editable: true,
          },
        ],
      },
    ],
    skipped: [],
    limits: { customGroups: 20, groupRoles: 25, groupId: 32, groupName: 50 },
    ...over,
  };
}

export function checkOf(user: string): Check {
  return {
    person: { id: user, name: "ana", avatar: "", left: false },
    owner: false,
    admin: false,
    roles: ["23"],
    groups: ["helpers"],
    fallback: false,
    caps: [
      {
        id: "mod.ban",
        ok: false,
        missing: "Ban Members",
        owner: false,
        admin: false,
        groups: [],
        roles: [],
        everyone: false,
        hand: false,
      },
      {
        id: "mod.read",
        ok: true,
        missing: "",
        owner: false,
        admin: false,
        groups: ["helpers"],
        roles: [],
        everyone: false,
        hand: false,
      },
      {
        id: "status.view",
        ok: false,
        missing: "",
        owner: false,
        admin: false,
        groups: [],
        roles: [],
        everyone: false,
        hand: false,
      },
      {
        id: "access.manage",
        ok: false,
        missing: "",
        owner: false,
        admin: false,
        groups: [],
        roles: [],
        everyone: false,
        hand: false,
      },
    ],
    scopes: [{ id: "mod.exempt", in: false }],
  };
}

export const history: History = {
  items: [
    {
      revision: 3,
      at: "2026-12-20T10:00:00Z",
      by: "100",
      via: "dashboard",
      changes: ["Read: override, + Helpers"],
    },
    { revision: 1, at: "2026-12-01T10:00:00Z", by: "", via: "seed", changes: [] },
  ],
  next: "",
  people: { "100": { id: "100", name: "Rowan", avatar: "", left: false } },
};

/** A fake GET for the Access page's routes. */
export function accessGet(doc: () => Access) {
  return <T>(path: string): Promise<T> => {
    if (path === "/api/access") {
      return Promise.resolve(doc() as T);
    }
    if (path.startsWith("/api/access/history")) {
      return Promise.resolve(history as T);
    }
    const m = /^\/api\/access\/check\/(\d+)$/.exec(path);
    if (m?.[1] !== undefined) {
      return Promise.resolve(checkOf(m[1]) as T);
    }
    return Promise.reject(new Error(`unexpected get ${path}`));
  };
}
