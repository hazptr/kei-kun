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
import { answering, person, rowan, type Sent, sectionOf, staff } from "@/test/app";
import { capImport, capManage, emptyRule } from "./model";

// The auto responses tests' data and fake API.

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
    readImages: false,
    readLogs: false,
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
      [sora]: person(sora, "sora"),
      [rowan]: person(rowan, "Rowan"),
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
  update: "",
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
export function importApi() {
  const forms: Record<string, string>[] = [];
  const { api, sent } = answering(
    staff([sectionOf("autoresp", "Auto responses")], [capManage, capImport]),
    () => rules([]),
    ({ body }) => {
      const f = body as FormData;
      forms.push(
        Object.fromEntries([...f].map(([k, v]) => [k, typeof v === "string" ? v : v.name])),
      );
      return { ...report, dryRun: f.get("dryRun") === "true" };
    },
  );
  return { api, forms, sent };
}

export const tags: Tags = {
  state: "ready",
  tags: [
    { id: 7, name: "guide" },
    { id: 8, name: "rules" },
  ],
};

export const base = "/api/m/autoresp";

const pickers: Record<string, unknown> = {
  [`${base}/channels`]: channels,
  [`${base}/roles`]: roles,
  [`${base}/tags`]: tags,
  [`${base}/image-reader`]: { state: "running" } satisfies ImageReader,
};

/** The API of a viewer who may change rules (or not), what the pickers offer among its reads. */
export function rulesApi(
  gets: Record<string, unknown>,
  answer?: (s: Sent) => unknown,
  canManage = true,
) {
  return answering(
    staff([sectionOf("autoresp", "Auto responses")], canManage ? [capManage] : []),
    (path) => ({ ...pickers, ...gets })[path],
    answer,
  );
}
