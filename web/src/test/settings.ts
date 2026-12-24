import { type Modules, PathModules } from "@/api/gen/dashboard";
import type { Channel, Field, Group, Item, Role } from "@/api/gen/settingsapi";

/** A field of `kind` with every member a test doesn't name at its empty value. */
export function field(over: Partial<Field> & Pick<Field, "key" | "kind" | "label">): Field {
  return {
    help: "",
    value: null,
    default: null,
    stored: true,
    isDefault: true,
    optional: false,
    maxLen: 0,
    multiline: false,
    placeholder: "",
    search: "",
    choices: [],
    channelTypes: [],
    unsetOff: false,
    protected: false,
    readOnly: false,
    items: [],
    maxItems: 0,
    when: null,
    ...over,
  };
}

export function item(over: Partial<Item> & Pick<Item, "key" | "kind" | "label">): Item {
  return {
    help: "",
    choices: [],
    optional: false,
    maxLen: 0,
    channelTypes: [],
    naturalKey: false,
    when: null,
    ...over,
  };
}

export function group(over: Partial<Group> = {}): Group {
  return {
    name: "antispam",
    module: "antispam",
    title: "Anti-spam",
    version: 6,
    updatedAt: "2026-12-10T09:00:00Z",
    updatedBy: "",
    via: "cli",
    restart: false,
    problems: [],
    sections: [],
    ...over,
  };
}

/** A group with one field of every kind but records, in two sections. */
export function kindsGroup(over: Partial<Group> = {}): Group {
  return group({
    sections: [
      {
        title: "Mode",
        scopes: [],
        fields: [
          field({
            key: "shadow",
            kind: "bool",
            label: "Shadow mode",
            help: "Actions logged, not applied.",
            value: true,
            default: true,
          }),
        ],
      },
      {
        title: "Honeypot",
        scopes: [],
        fields: [
          field({
            key: "honeypot_channel",
            kind: "channel",
            label: "Channel",
            help: "Any post here triggers the action.",
            value: "201",
            isDefault: false,
            optional: true,
            channelTypes: [0, 15],
          }),
          field({
            key: "honeypot_action",
            kind: "enum",
            label: "Action",
            value: "ban",
            default: "ban",
            choices: [
              { value: "ban", label: "Ban" },
              { value: "softban", label: "Softban" },
            ],
          }),
          field({
            key: "honeypot_delete_messages",
            kind: "duration",
            label: "Delete messages",
            value: "1h",
            default: "1h",
          }),
          field({ key: "dup_channels", kind: "int", label: "Channels", value: 3, default: 3 }),
          field({
            key: "note",
            kind: "string",
            label: "Note",
            value: "",
            default: "",
            optional: true,
            maxLen: 100,
          }),
          field({
            key: "alert_role",
            kind: "role",
            label: "Alert role",
            value: "301",
            isDefault: false,
            optional: true,
          }),
          field({
            key: "ping_roles",
            kind: "roles",
            label: "Ping roles",
            value: ["302"],
            default: [],
            isDefault: false,
          }),
          field({
            key: "ignored_channels",
            kind: "channels",
            label: "Ignored channels",
            value: ["202", "999"],
            default: [],
            isDefault: false,
          }),
        ],
      },
    ],
    ...over,
  });
}

/** A group with a records field of every item kind. */
export function recordsGroup(over: Partial<Field> = {}): Group {
  return group({
    name: "extensions",
    module: "extensions",
    title: "Extension list",
    version: 2,
    via: "dashboard",
    sections: [
      {
        title: "Sources",
        scopes: [],
        fields: [
          field({
            key: "sources",
            kind: "records",
            label: "Sources",
            help: "Checked hourly.",
            value: [
              { url: "https://a.example/index.json", channel: "201", action: "post", every: "1h" },
              { url: "https://b.example/index.json", channel: null, action: "silent", every: "1d" },
            ],
            default: [],
            isDefault: false,
            maxItems: 3,
            items: [
              item({ key: "url", kind: "string", label: "URL", naturalKey: true, maxLen: 200 }),
              item({ key: "channel", kind: "channel", label: "Channel", channelTypes: [0, 5] }),
              item({
                key: "action",
                kind: "enum",
                label: "Action",
                choices: [
                  { value: "post", label: "Post" },
                  { value: "silent", label: "Silent" },
                ],
              }),
              item({ key: "every", kind: "duration", label: "Interval" }),
            ],
            ...over,
          }),
        ],
      },
    ],
  });
}

/** The mod group's saved commands: a records field with roles, a length for one command and a text. */
export function savedCommandsGroup(over: Partial<Field> = {}): Group {
  return group({
    name: "mod",
    module: "mod",
    title: "Moderation",
    version: 4,
    via: "dashboard",
    sections: [
      {
        title: "Saved commands",
        scopes: [],
        fields: [
          field({
            key: "saved_commands",
            kind: "records",
            label: "Saved commands",
            value: [
              {
                name: "calm",
                command: "timeout",
                duration: "1h",
                roles: ["303", "302"],
                reason: "See <#202>",
              },
            ],
            default: [],
            isDefault: false,
            protected: true,
            maxItems: 25,
            items: [
              item({ key: "name", kind: "string", label: "Name", naturalKey: true, maxLen: 32 }),
              item({
                key: "command",
                kind: "enum",
                label: "Command",
                choices: [
                  { value: "warn", label: "Warn" },
                  { value: "timeout", label: "Timeout" },
                  { value: "kick", label: "Kick" },
                ],
              }),
              item({
                key: "duration",
                kind: "duration",
                label: "Length",
                when: { key: "command", values: ["timeout"] },
              }),
              item({ key: "roles", kind: "roles", label: "Roles", optional: true }),
              item({
                key: "reason",
                kind: "string",
                label: "Reason",
                help: "Required to warn.",
                optional: true,
                maxLen: 512,
              }),
            ],
            ...over,
          }),
        ],
      },
    ],
  });
}

/** The shared group's bot profile, as the server sends it; `over` by key. */
export function profileGroup(over: Readonly<Record<string, Field["value"]>> = {}): Group {
  const f = (d: Parameters<typeof field>[0]) =>
    field({ ...d, protected: true, value: Object.hasOwn(over, d.key) ? over[d.key] : d.default });
  return group({
    name: "shared",
    module: "core",
    title: "General",
    sections: [
      {
        title: "Bot profile",
        scopes: [],
        fields: [
          f({
            key: "bot_status_type",
            kind: "enum",
            label: "Status",
            help: "Seen by everyone.",
            default: "none",
            choices: [
              { value: "none", label: "None" },
              { value: "custom", label: "Custom" },
              { value: "playing", label: "Playing" },
              { value: "watching", label: "Watching" },
              { value: "listening", label: "Listening to" },
              { value: "competing", label: "Competing in" },
            ],
          }),
          f({
            key: "bot_status_text",
            kind: "string",
            label: "Status text",
            help: "Emoji: standard only.",
            default: "",
            optional: true,
            maxLen: 128,
            when: {
              key: "bot_status_type",
              values: ["custom", "playing", "watching", "listening", "competing"],
            },
          }),
          f({
            key: "bot_presence",
            kind: "enum",
            label: "Online status",
            help: "The dot on the bot's avatar.",
            default: "online",
            choices: [
              { value: "online", label: "Online" },
              { value: "idle", label: "Idle" },
              { value: "dnd", label: "Do not disturb" },
            ],
          }),
          f({
            key: "bot_description",
            kind: "string",
            label: "Description",
            help: "About Me, seen by everyone. Empty: the text in Discord stays.",
            default: "",
            optional: true,
            maxLen: 400,
            multiline: true,
          }),
        ],
      },
    ],
  });
}

/** The shared group with the privacy page's settings only. */
export function privacyGroup(): Group {
  const f = (key: string, label: string) =>
    field({ key, label, kind: "string", default: "", value: "", optional: true, protected: true });
  return group({
    name: "shared",
    module: "core",
    title: "General",
    sections: [
      {
        title: "Privacy page",
        scopes: [],
        fields: [f("privacy_operator", "Run by"), f("privacy_contact", "Contact")],
      },
    ],
  });
}

export const channels: Channel[] = [
  { id: "100", name: "Moderation", type: 4, position: 1, parentId: null },
  { id: "201", name: "honeypot", type: 0, position: 2, parentId: "100" },
  { id: "202", name: "general", type: 0, position: 0, parentId: null },
  { id: "203", name: "voice", type: 2, position: 3, parentId: null },
  { id: "204", name: "help-forum", type: 15, position: 4, parentId: "100" },
];

export const roles: Role[] = [
  { id: "301", name: "Moderator", color: 0x3b82f6, position: 3, managed: false },
  { id: "302", name: "Trusted", color: 0xa855f7, position: 2, managed: false },
  { id: "303", name: "Helper", color: 0, position: 1, managed: false },
];

/** Anti-spam as the server sends it: Exemptions holds only its scope line, with no role list. */
export function scopesGroup(): Group {
  return group({
    sections: [
      {
        title: "Mode",
        fields: [
          field({ key: "shadow", kind: "bool", label: "Shadow mode", value: true, default: true }),
        ],
        scopes: [],
      },
      {
        title: "Exceptions",
        fields: [],
        scopes: [
          {
            scope: "antispam.exempt",
            label: "No anti-spam for",
            after: "",
            when: null,
          },
        ],
      },
    ],
  });
}

/** The modules group (ADR 0020 §3): antispam with Shadow and stored on, tags off; read-only
 * for a viewer without settings.modules and settings.protected. */
export function modulesGroupFixture(readOnly = false, over: Partial<Group> = {}): Group {
  const choices = (...modes: string[]) =>
    modes.map((m) => ({ value: m, label: m.charAt(0).toUpperCase() + m.slice(1) }));
  return group({
    name: "modules",
    module: "core",
    title: "Features",
    version: 3,
    sections: [
      {
        title: "Features",
        scopes: [],
        fields: [
          field({
            key: "antispam",
            kind: "enum",
            label: "Anti-spam",
            value: "on",
            default: "off",
            protected: true,
            readOnly,
            choices: choices("off", "shadow", "on"),
          }),
          field({
            key: "tags",
            kind: "enum",
            label: "Tags",
            value: "off",
            default: "off",
            protected: true,
            readOnly,
            choices: choices("off", "on"),
          }),
        ],
      },
    ],
    ...over,
  });
}

/** GET /api/modules: antispam running in Shadow and stored On, tags On and stored Off with a problem
 * and a part in Shadow, modlog On. */
export function modulesFixture(available = true): Modules {
  return {
    version: 3,
    features: [
      {
        name: "antispam",
        label: "Anti-spam",
        modes: ["off", "shadow", "on"],
        running: "shadow",
        stored: "on",
        problems: [],
        silent: [],
        offNote: "Off leaves the honeypot notice posted.",
        onNote: "",
      },
      {
        name: "tags",
        label: "Tags",
        modes: ["off", "on"],
        running: "on",
        stored: "off",
        problems: [
          {
            state: "degraded",
            subject: null,
            text: "slow",
            retry: null,
            fix: { invite: "", join: false, group: "tags", key: "shadow", title: "Tags" },
            part: "",
          },
        ],
        silent: [{ key: "github.hints", name: "Issue hints", label: "Issue hints: Shadow" }],
        offNote: "",
        onNote: "Answers prefix commands and /tag.",
      },
      {
        name: "modlog",
        label: "Logging",
        modes: ["off", "on"],
        running: "on",
        stored: "on",
        problems: [],
        silent: [],
        offNote: "",
        onNote: "",
      },
    ],
    problems: [],
    restart: { available, startedAt: "2026-12-18T10:00:00Z" },
  };
}

/** What the frame of every page asks of the settings (the modes, the groups) when nothing waits. */
export const quiet: Readonly<Record<string, unknown>> = {
  [PathModules]: {
    version: 1,
    features: [],
    problems: [],
    restart: { available: true, startedAt: "2026-12-18T10:00:00Z" },
  } satisfies Modules,
  "/api/m/settings/groups": { groups: [] },
};
