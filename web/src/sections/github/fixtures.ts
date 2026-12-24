import { type Access, PathAccess } from "@/api/gen/accessapi";
import type {
  Account,
  Block,
  Blocks,
  Checked,
  CheckedTarget,
  Entry,
  Filing,
  Filings,
  Form,
  Forms,
  Target,
} from "@/api/gen/filing";
import type { Fix } from "@/api/gen/github";
import type { Group } from "@/api/gen/settingsapi";
import { accessDoc } from "@/app/access-fixtures";
import type { Api } from "@/app/api";
import { fakeApi, me } from "@/test/app";
import { channels, field, group, item } from "@/test/settings";
import { capFiling } from "./filings-model";
import { capConnect, capForms, type FormRecord } from "./model";

// The GitHub setup tests' data and fake API.

export const base = "/api/m/github";
export const settingsGroups = "/api/m/settings/groups";
export const rowan = "1100000000000000001";
export const token = "github_pat_example";
export const connectedAt = "2026-12-20T10:00:00Z";
export const checkedAt = "2026-12-22T11:20:00Z";
export const expiresAt = "2027-12-20T10:00:00Z";

export const bot = { id: 9001, login: "project-bot", avatar: "data:image/png;base64,AAAA" };

export function target(over: Partial<Target> = {}): Target {
  return {
    id: 11,
    name: "example/app",
    role: "triage",
    problem: "",
    writes: false,
    labels: true,
    unsearched: "",
    ...over,
  };
}

export const none: Account = {
  state: "none",
  identity: null,
  expiresAt: null,
  connectedAt: null,
  connectedBy: null,
  checkedAt: null,
  targets: [],
  revocation: null,
  people: {},
};

export function account(over: Partial<Account> = {}): Account {
  return {
    ...none,
    state: "ok",
    identity: bot,
    expiresAt,
    connectedAt,
    connectedBy: rowan,
    checkedAt,
    targets: [target()],
    people: { [rowan]: { id: rowan, name: "Rowan", avatar: "", left: false } },
    ...over,
  };
}

export function checked(over: Partial<Checked> = {}, ...targets: CheckedTarget[]): Checked {
  return {
    identity: bot,
    expiresAt,
    previous: null,
    targets: targets.length === 0 ? [{ ...target(), opens: "yes" }] : targets,
    ok: targets.every((x) => x.problem === ""),
    ...over,
  };
}

export function form(over: Partial<Form> = {}): Form {
  const file = over.file ?? "bug.yml";
  return {
    form: `example/app/${file}`,
    target: "example/app",
    file,
    name: "Bug report",
    url: `https://github.com/example/app/blob/HEAD/.github/ISSUE_TEMPLATE/${file}`,
    problem: "",
    ...over,
  };
}

export function forms(...items: Form[]): Forms {
  return { items, readAt: checkedAt, failed: [] };
}

export function filingGroup(
  on: readonly (string | FormRecord)[] = [],
  over: Partial<Group> = {},
): Group {
  return group({
    name: "filing",
    module: "github",
    title: "Issue filing",
    version: 4,
    sections: [
      {
        title: "Issue filing",
        scopes: [
          {
            scope: "github.filing_trusted",
            label: "No filing limits for",
            after: "",
            when: null,
          },
        ],
        fields: [
          field({
            key: "mode",
            kind: "string",
            label: "Who can file",
            value: "off",
            default: "off",
            choices: [{ value: "off", label: "Off" }],
          }),
          field({
            key: "show_reporter",
            kind: "bool",
            label: "Show the reporter",
            value: false,
            default: false,
          }),
        ],
      },
      {
        title: "Limits",
        scopes: [],
        fields: [
          field({
            key: "member_daily",
            kind: "int",
            label: "Daily limit per member",
            value: 5,
            default: 5,
          }),
        ],
      },
      {
        title: "Forms",
        scopes: [],
        fields: [
          field({
            key: "forms",
            kind: "records",
            label: "Forms",
            value: on.map((f) => (typeof f === "string" ? { form: f, closed_within: "0" } : f)),
            default: [],
            items: [
              item({ key: "form", kind: "string", label: "Form", naturalKey: true }),
              item({ key: "closed_within", kind: "duration", label: "Closed duplicates" }),
            ],
          }),
        ],
      },
    ],
    ...over,
  });
}

export interface Sent {
  readonly method: string;
  readonly path: string;
  readonly body: unknown;
}

export const ana = "1188000000000000472";
export const submittedAt = "2026-12-22T09:00:00Z";
export const finishedAt = "2026-12-22T09:01:00Z";
export const until = "2026-12-29T09:30:00Z";
export const blockedAt = "2026-12-22T09:30:00Z";
const people = {
  [ana]: { id: ana, name: "ana", avatar: "", left: false },
  [rowan]: { id: rowan, name: "Rowan", avatar: "", left: false },
};

/** A filed one in the list. */
export function filingRow(over: Partial<Entry> = {}): Entry {
  return {
    number: 1042,
    userId: ana,
    repo: "example/app",
    form: "Bug report",
    title: "Reader shows no pages",
    state: "filed",
    problem: "",
    issue: 57,
    url: "https://github.com/example/app/issues/57",
    submittedAt,
    closed: false,
    removed: false,
    ...over,
  };
}

export function filings(...items: Entry[]): Filings {
  return { items, next: "", forms: ["Bug report", "Feature request"], people };
}

export function filing(over: Partial<Filing> = {}): Filing {
  return {
    ...filingRow(),
    text: "### Steps\n\nOpen <b>any</b> chapter.",
    labels: ["bug"],
    unlabelled: [],
    finishedAt,
    retriedAt: null,
    retriedBy: null,
    closedAt: null,
    closedBy: null,
    comment: "",
    removedAt: null,
    removedBy: null,
    actions: ["close", "remove"],
    people,
    ...over,
  };
}

export function block(over: Partial<Block> = {}): Block {
  return { userId: ana, until, reason: "Spam", by: rowan, at: blockedAt, ...over };
}

export function blocks(...items: Block[]): Blocks {
  return { items, next: "", people };
}

export const filingsUrl = `${base}/filings`;
export const blocksUrl = `${base}/blocks`;
export const blockOfUrl = `${blocksUrl}?user=${ana}`;

export const allCaps = ["settings.view", capForms, capConnect, capFiling];

/** The access document with the list the filing settings show. */
function access(): Access {
  const doc = accessDoc();
  const [first] = doc.declarers;
  const [scope] = first?.scopes ?? [];
  return first === undefined || scope === undefined
    ? doc
    : {
        ...doc,
        declarers: [
          {
            ...first,
            scopes: [{ ...scope, id: "github.filing_trusted", label: "No filing limits for" }],
          },
        ],
      };
}

/** A fake API: GETs answered from `gets` by path (nothing connected, no forms, the filing group
 * unless it says otherwise), any other call by `answer`; both recorded. */
export function githubApi(
  gets: Record<string, unknown> = {},
  answer: (s: Sent) => unknown = () => new Error("unexpected send"),
  caps: readonly string[] = allCaps,
): { api: Api; calls: string[]; sent: Sent[] } {
  const calls: string[] = [];
  const sent: Sent[] = [];
  const settle = <T>(v: unknown, what: string) => {
    if (v instanceof Error) {
      return Promise.reject(v);
    }
    return v === undefined
      ? Promise.reject(new Error(`unexpected ${what}`))
      : Promise.resolve(v as T);
  };
  const viewer = me({
    sections: [
      { name: "github", title: "GitHub", cap: "dashboard.use" },
      { name: "settings", title: "Settings", cap: "settings.view" },
    ],
  });
  const answers: Record<string, unknown> = {
    [`${base}/account`]: none,
    [`${base}/forms`]: { items: [], readAt: null, failed: [] },
    [settingsGroups]: { groups: [filingGroup()] },
    "/api/m/settings/guild/channels": { channels },
    [PathAccess]: access(),
    [filingsUrl]: filings(),
    [blocksUrl]: blocks(),
    [blockOfUrl]: blocks(),
    ...gets,
  };
  const api = fakeApi({
    me: () => Promise.resolve({ ...viewer, caps: [...viewer.caps, ...caps] }),
    get: <T>(path: string) => {
      calls.push(path);
      return settle<T>(answers[path], path);
    },
    send: <T>(method: string, path: string, body?: unknown) => {
      const s = { method, path, body };
      sent.push(s);
      return settle<T>(answer(s), `${method} ${path}`);
    },
  });
  return { api, calls, sent };
}

export const closedAt = "2026-12-22T10:00:00Z";
export const publishedAt = "2026-12-22T10:20:00Z";

/** A fix that is out and told in one channel. */
export function fix(over: Partial<Fix> = {}): Fix {
  return {
    id: 1,
    repo: "example/app",
    number: 12,
    title: "Reader shows no pages",
    url: "https://github.com/example/app/issues/12",
    status: "out",
    extensions: [{ name: "Example Scans", version: "1.6.9" }],
    closedAt,
    publishedAt,
    channels: [
      {
        id: "1100000000000000021",
        name: "support",
        jump: "https://discord.com/channels/1/1100000000000000021/5",
        result: "sent",
      },
    ],
    total: 1,
    ...over,
  };
}
