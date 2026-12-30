import { PathAccess } from "@/api/gen/accessapi";
import {
  CapFeatures,
  type Feature,
  type FeatureModule,
  type Me,
  type Modules,
  PathModules,
  PathRestart,
} from "@/api/gen/dashboard";
import type { Group, Patch } from "@/api/gen/settingsapi";
import { accessDoc } from "@/app/access-fixtures";
import type { ApiError } from "@/app/api";
import { sections } from "@/app/sections";
import { answering, apiError, bare, feature, me, renderApp } from "./app";
import { modulesFixture } from "./settings";

// The app with every section over a server whose features' modes, groups and answers a test sets.

/** What an admin holds. */
export const adminCaps: readonly string[] = [
  "antispam.hits",
  "autoresp.import",
  "dashboard.audit",
  "dashboard.health",
  "dashboard.use",
  CapFeatures,
  "github.filing",
  "levels.cards",
  "levels.import",
  "levels.rewards",
  "mod.cases.view",
  "modlog.messages",
  "settings.view",
  "shadowlog.view",
  "tags.import",
];

/** What a section needs, `dashboard.use` the others. */
const viewed: Readonly<Record<string, string>> = {
  mod: "mod.cases.view",
  modlog: "modlog.messages",
  settings: "settings.view",
  shadowlog: "shadowlog.view",
};

/** The features whose section is there while they are Off: Anti-spam's answers in every mode, the
 * others' content is prepared meanwhile. */
const whileOff: readonly string[] = [
  "antispam",
  "autoresp",
  "levels",
  "starboard",
  "sticky",
  "tags",
  "updates",
];

/** Who is signed in, with `features` and every section but those of the features that are Off or
 * `down`, as the server lists them. */
export function viewer(features: Feature[], caps = adminCaps, down: readonly string[] = []): Me {
  const off = new Set([
    ...down,
    ...features.filter((f) => f.mode === "off" && !whileOff.includes(f.name)).map((f) => f.name),
  ]);
  return me({
    caps: [...caps],
    features,
    sections: sections
      .filter(({ name }) => !off.has(name))
      .map(({ name }) => ({
        name,
        title: name === "shadowlog" ? "Shadow log" : name,
        cap: viewed[name] ?? "dashboard.use",
      })),
  });
}

/** The features' titles. */
const titles: Readonly<Record<string, string>> = {
  mod: "Moderation",
  modlog: "Logging",
  antispam: "Anti-spam",
  tags: "Tags",
  autoresp: "Auto responses",
  sticky: "Sticky messages",
  botmsg: "Bot messages",
  updates: "Status updates",
  welcome: "Welcome",
  levels: "Levels",
  github: "GitHub",
  extannounce: "Extension announcements",
  extlookup: "Extension lookup",
  emoji: "Emoji",
  reports: "Reports",
  quotes: "Quotes",
  starboard: "Starboard",
};

/** Every feature, On but for `modes`. */
export function features(modes: Readonly<Record<string, string>> = {}): Feature[] {
  return Object.entries(titles).map(([name, title]) =>
    feature({ name, title, mode: modes[name] ?? "on" }),
  );
}

export interface ServerOpts {
  readonly me?: Me;
  readonly modules?: Modules;
  readonly groups?: readonly Group[];
  /** Other answers, by path without its query. */
  readonly gets?: Readonly<Record<string, unknown>>;
  /** Answers a change; undefined leaves it to the server. */
  readonly sends?: (path: string, body: unknown) => Promise<unknown> | undefined;
  /** What POST /api/restart answers. */
  readonly restart?: ApiError;
  /** A new process is up at once after a restart, started then. */
  readonly restartsAt?: string;
}

/** The server: its state for a test to change, and what was sent to it. */
export function server(over: ServerOpts = {}) {
  const state = {
    me: over.me ?? viewer(features({ antispam: "shadow" })),
    modules: over.modules ?? modulesFixture(),
    groups: over.groups ?? [],
    /** What the next PATCH fails with. */
    refuse: undefined as ApiError | undefined,
  };
  /** Saves modes, as this viewer or another admin. */
  const save = (modes: Readonly<Record<string, unknown>>) => {
    const { modules } = state;
    state.modules = {
      ...modules,
      version: modules.version + 1,
      problems: [],
      features: modules.features.map(
        (f): FeatureModule => ({ ...f, stored: String(modes[f.name] ?? f.stored) }),
      ),
    };
  };
  const { api, sent } = answering(
    () => state.me,
    (asked) => {
      const known: Record<string, unknown> = {
        [PathModules]: state.modules,
        [PathAccess]: accessDoc(),
        "/api/m/settings/groups": { groups: state.groups },
        "/api/m/settings/guild/channels": { channels: [] },
        "/api/m/settings/guild/roles": { roles: [] },
        ...over.gets,
      };
      return known[bare(asked)] ?? apiError(404, "not_found");
    },
    ({ path, body }) => {
      const answer = over.sends?.(path, body);
      if (answer !== undefined) {
        return answer;
      }
      if (path === PathRestart) {
        if (over.restart !== undefined) {
          return over.restart;
        }
        if (over.restartsAt !== undefined) {
          const { modules } = state;
          state.modules = {
            ...modules,
            features: modules.features.map((f) => ({ ...f, running: f.stored })),
            restart: { ...modules.restart, startedAt: over.restartsAt },
          };
        }
        return {};
      }
      const refused = state.refuse;
      if (refused !== undefined) {
        state.refuse = undefined;
        return refused;
      }
      const patch = body as Patch;
      if (patch.baseVersion !== state.modules.version) {
        return apiError(409, "conflict");
      }
      save({ ...Object.fromEntries(patch.reset.map((k) => [k, "off"])), ...patch.values });
      return {};
    },
  );
  return { api, state, sent, save };
}

/** The app over `s` at `path`. */
export function open(path: string, s = server()) {
  return { ...renderApp(s.api, { path, sections }), ...s };
}
