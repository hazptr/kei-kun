import {
  type Capture,
  ImportDryRun,
  ImportFile,
  ImportReplace,
  type Match,
  MatchContains,
  MatchExact,
  MatchRegex,
  MatchStartsWith,
  MatchWord,
  MaxChannels,
  MaxName,
  MaxPattern,
  MaxResponse,
  MaxRoles,
  PathChannels,
  PathEnabled,
  PathImport,
  PathRoles,
  PathRule,
  PathRules,
  PathTest,
  type Rule,
  type RuleInput,
} from "@/api/gen/autoresp";
import { ApiError } from "@/app/api";
import { searchParams } from "@/app/search";
import type { MessageId } from "@/app/strings";

// The Auto responses section's requests and the client-side limits its form hints at; the server
// is authoritative on both. Nothing here matches a pattern: a browser's regexes aren't the bot's.

/** The capability every change and the test need. */
export const capManage = "autoresp.manage";

/** The capability the import needs (dangerous: Administrators unless granted). */
export const capImport = "autoresp.import";

const apiBase = "/api/m/autoresp";

/** The app's paths of the list and the new rule form. */
export const listPath = "/m/autoresp";
export const newPath = `${listPath}/new`;

/** The app's path of the import page. */
export const importPage = `${listPath}/import`;

/** Every query of the section. */
export const sectionKey = ["autoresp"] as const;
/** The query keys: every list (any search), the channels, the roles and one rule. */
export const listKey = ["autoresp", "list"] as const;
export const channelsKey = ["autoresp", "channels"] as const;
export const rolesKey = ["autoresp", "roles"] as const;
export function ruleKey(id: number): readonly [string, string, number] {
  return ["autoresp", "rule", id];
}

/** GET /rules's path and query for the search `q`; without one, POST /rules's path. */
export function rulesPath(q = ""): string {
  const s = searchParams(q).toString();
  return s === "" ? `${apiBase}${PathRules}` : `${apiBase}${PathRules}?${s}`;
}

export const channelsPath = `${apiBase}${PathChannels}`;
export const rolesPath = `${apiBase}${PathRoles}`;
export const testPath = `${apiBase}${PathTest}`;
export const importPath = `${apiBase}${PathImport}`;

/** POST /import's multipart body. */
export function importBody(file: File, dryRun: boolean, replace: boolean): FormData {
  const form = new FormData();
  form.set(ImportDryRun, String(dryRun));
  form.set(ImportReplace, String(replace));
  form.set(ImportFile, file);
  return form;
}

/** /rules/{id}'s path. */
export function rulePath(id: number): string {
  return `${apiBase}${PathRule.replace("{id}", String(id))}`;
}

/** PATCH /rules/{id}/enabled's path. */
export function enabledPath(id: number): string {
  return `${apiBase}${PathEnabled.replace("{id}", String(id))}`;
}

/** The app's path of a rule. */
export function rulePage(id: number): string {
  return `${listPath}/${id}`;
}

/** A rule ID from the URL: a positive safe integer, else undefined. */
export function ruleId(s: string | undefined): number | undefined {
  const n = s !== undefined && /^[1-9]\d{0,15}$/.test(s) ? Number(s) : Number.NaN;
  return Number.isSafeInteger(n) ? n : undefined;
}

/** The match types in the order rules are tried. */
export const matchTypes = [
  MatchExact,
  MatchStartsWith,
  MatchWord,
  MatchContains,
  MatchRegex,
] as const satisfies readonly Match[];

/** A match type's label. */
export function typeLabel(type: Match): MessageId {
  return `autoresp.type.${type}`;
}

/** A new rule's form. */
export const emptyRule: RuleInput = {
  name: "",
  matchType: MatchContains,
  pattern: "",
  ignoreCase: true,
  response: "",
  onlyIn: [],
  notIn: [],
  notForRoles: [],
  reply: true,
  deleteMessage: false,
  cooldown: "10s",
  enabled: true,
};

/** A stored rule's fields as the form edits them. */
export function inputOf(r: Rule): RuleInput {
  return {
    name: r.name,
    matchType: r.matchType,
    pattern: r.pattern,
    ignoreCase: r.ignoreCase,
    response: r.response,
    onlyIn: r.onlyIn,
    notIn: r.notIn,
    notForRoles: r.notForRoles,
    reply: r.reply,
    deleteMessage: r.deleteMessage,
    cooldown: r.cooldown,
    enabled: r.enabled,
  };
}

/** A text's length in characters (code points), as names, patterns and samples are counted. */
export function chars(s: string): number {
  return [...s].length;
}

/** Whether `r` may be sent: nothing blank or over its limit. */
export function ruleOk(r: RuleInput): boolean {
  return (
    r.name.trim() !== "" &&
    chars(r.name.trim()) <= MaxName &&
    r.pattern.trim() !== "" &&
    chars(r.pattern) <= MaxPattern &&
    r.response.trim() !== "" &&
    r.response.length <= MaxResponse &&
    r.onlyIn.length <= MaxChannels &&
    r.notIn.length <= MaxChannels &&
    r.notForRoles.length <= MaxRoles &&
    r.cooldown.trim() !== ""
  );
}

/** A refusal's messages by field, for the fields the page shows. */
export type FieldErrors = Readonly<Record<string, readonly string[]>>;

/** The messages `err` has for its fields; empty for a failure that names none. */
export function fieldErrors(err: unknown): FieldErrors {
  const out: Record<string, string[]> = {};
  if (err instanceof ApiError) {
    for (const f of err.fields.filter((f) => f.field !== "")) {
      out[f.field] = [...(out[f.field] ?? []), f.message];
    }
  }
  return out;
}

/** `errs` without those of `fields`, the ones just changed. */
export function withoutFields(errs: FieldErrors, fields: readonly string[]): FieldErrors {
  return Object.fromEntries(Object.entries(errs).filter(([k]) => !fields.includes(k)));
}

/** The placeholders a capture fills: "{1} {app}". */
export function captureKeys(c: Capture): string {
  return c.keys.map((k) => `{${k}}`).join(" ");
}
