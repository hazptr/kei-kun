import type {
  ImageReader,
  ImportReport,
  Roles,
  Rule,
  RuleInput,
  RuleRow,
  Rules,
  Tags,
  Test,
  Tested,
} from "@/api/gen/autoresp";
import type { Channels } from "@/api/gen/pickers";
import type { FieldError } from "@/api/gen/webapi";
import { type Api, ApiError } from "@/app/api";
import { fakeApi, me } from "@/test/app";
import { capImport, capManage, emptyRule } from "./model";

// The auto responses tests' data and fake API.

export const rowan = "1100000000000000001";
export const sora = "1188000000000000101";
export const support = "1188000000000000201";
export const general = "1188000000000000202";
export const helpers = "1188000000000000301";
export const deletedRole = "1188000000000000399";
export const updated = "2026-12-11T21:15:00.123456Z";

export function row(over: Partial<RuleRow> = {}): RuleRow {
  return {
    id: 5,
    name: "install",
    matchType: "regex",
    pattern: "install (?P<app>\\w+)",
    preview: "See the guide",
    tag: null,
    notForRoles: [],
    readsImages: false,
    uses: 1234,
    enabled: true,
    updatedAt: updated,
    ...over,
  };
}

export function rules(items: RuleRow[], next = ""): Rules {
  return { items, next };
}

export function input(over: Partial<RuleInput> = {}): RuleInput {
  return {
    ...emptyRule,
    name: "install",
    matchType: "regex",
    pattern: "install (?P<app>\\w+)",
    response: "See the guide",
    onlyIn: [support],
    cooldown: "30s",
    ...over,
  };
}

export function rule(over: Partial<Rule> = {}): Rule {
  return {
    id: 5,
    ...input(),
    tag: null,
    uses: 1234,
    createdAt: "2026-12-01T10:00:00Z",
    updatedAt: updated,
    createdBy: sora,
    updatedBy: rowan,
    people: {
      [sora]: { id: sora, name: "sora", avatar: "", left: false },
      [rowan]: { id: rowan, name: "Rowan", avatar: "", left: false },
    },
    ...over,
  };
}

export const channels: Channels = {
  channels: [
    { id: "1188000000000000200", name: "Questions", type: 4, position: 0, parentId: null },
    { id: support, name: "support", type: 0, position: 1, parentId: "1188000000000000200" },
    { id: general, name: "general", type: 0, position: 0, parentId: null },
  ],
};

export const roles: Roles = {
  roles: [
    { id: "1188000000000000300", name: "Moderators", color: 0x3498db, position: 2 },
    { id: helpers, name: "Volunteers", color: 0, position: 1 },
  ],
};

export const test: Test = {
  matchType: "regex",
  pattern: "install (?P<app>\\w+)",
  ignoreCase: true,
  response: "See the guide",
  tagId: null,
  showExtension: false,
  message: "install kei",
};

export const tested: Tested = {
  matches: true,
  captures: [
    { keys: ["0"], value: "install kei", took: true },
    { keys: ["1", "app"], value: "kei", took: true },
    { keys: ["2"], value: "", took: false },
  ],
  response: "See the guide for kei",
  embed: null,
  extension: "",
  lines: [],
};

/** An import's report: a rule, one switched off, a conflict and a skip. */
export const report: ImportReport = {
  dryRun: true,
  lines: [
    {
      action: "created",
      name: "guide",
      detail: "",
      translated: ["{blacklist}: Not for roles"],
      off: [],
    },
    {
      action: "created",
      name: "helpers only",
      detail: "",
      translated: [],
      off: ["{require}: no equivalent: Volunteers"],
    },
    {
      action: "conflict",
      name: "faq",
      detail: "differs: response",
      translated: [],
      off: [],
    },
    { action: "skipped", name: "card", detail: "embed", translated: [], off: [] },
  ],
  warnings: ["entry 5: no trigger text, skipped"],
  created: 2,
  replaced: 0,
  unchanged: 0,
  conflicts: 1,
  skipped: 1,
  off: 1,
};

/** An API whose viewer may import: every send answers `report`, a dry run or not as asked. */
export function importApi(): { api: Api; forms: Record<string, string>[]; paths: string[] } {
  const forms: Record<string, string>[] = [];
  const paths: string[] = [];
  const viewer = me({
    caps: ["dashboard.use", capManage, capImport],
    sections: [{ name: "autoresp", title: "Auto responses", cap: "dashboard.use" }],
  });
  const api = fakeApi({
    me: () => Promise.resolve(viewer),
    get: <T>() => Promise.resolve(rules([]) as T),
    send: <T>(method: string, path: string, body?: unknown) => {
      paths.push(`${method} ${path}`);
      const f = body as FormData;
      forms.push(
        Object.fromEntries([...f].map(([k, v]) => [k, typeof v === "string" ? v : v.name])),
      );
      return Promise.resolve({ ...report, dryRun: f.get("dryRun") === "true" } as T);
    },
  });
  return { api, forms, paths };
}

export const tags: Tags = {
  state: "ready",
  tags: [
    { id: 7, name: "guide" },
    { id: 8, name: "rules" },
  ],
};

/** A 422 with `fields`, as the server sends one. */
export function refusal(...fields: [string, string][]): ApiError {
  const list: FieldError[] = fields.map(([field, message]) => ({ field, code: "x", message }));
  return new ApiError(422, {
    code: "validation",
    message: fields[0]?.[1] ?? "",
    fields: list,
  });
}

export const base = "/api/m/autoresp";

const pickers: Record<string, unknown> = {
  [`${base}/channels`]: channels,
  [`${base}/roles`]: roles,
  [`${base}/tags`]: tags,
  [`${base}/image-reader`]: { state: "running" } satisfies ImageReader,
};

export interface Sent {
  readonly method: string;
  readonly path: string;
  readonly body: unknown;
}

/** A fake API for a viewer who may change rules (or not): GETs answered from `gets` by path, the
 * channels and roles unless it says otherwise, any
 * other call by `answer`; both recorded. */
export function rulesApi(
  gets: Record<string, unknown>,
  answer: (s: Sent) => unknown = () => new Error("unexpected send"),
  canManage = true,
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
    sections: [{ name: "autoresp", title: "Auto responses", cap: "dashboard.use" }],
  });
  const api = fakeApi({
    me: () =>
      Promise.resolve(canManage ? { ...viewer, caps: [...viewer.caps, capManage] } : viewer),
    get: <T>(path: string) => {
      calls.push(path);
      return settle<T>({ ...pickers, ...gets }[path], path);
    },
    send: <T>(method: string, path: string, body?: unknown) => {
      const s = { method, path, body };
      sent.push(s);
      return settle<T>(answer(s), `${method} ${path}`);
    },
  });
  return { api, calls, sent };
}
