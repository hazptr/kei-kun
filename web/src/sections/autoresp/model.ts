import {
  type Capture,
  ImageTestFile,
  ImageTestRule,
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
  PathImageReader,
  PathImport,
  PathRoles,
  PathRule,
  PathRules,
  PathTags,
  PathTest,
  PathTestImage,
  type ReaderState,
  type Rule,
  type RuleInput,
  type TagRef,
  TagStateReady,
  type Test,
} from "@/api/gen/autoresp";
import type { RecordKind } from "@/app/record";
import { searchParams } from "@/app/search";
import { type MessageId, t } from "@/app/strings";

// The Auto responses section's requests and the client-side limits its form hints at; the server
// is authoritative on both. Nothing here matches a pattern: a browser's regexes aren't the bot's.

/** The capability every change and the test need. */
export const capManage = "autoresp.manage";

/** The capability the import needs (dangerous: Administrators unless granted). */
export const capImport = "autoresp.import";

const apiBase = "/api/m/autoresp";

/** The app's paths of the list and the new rule form. */
export const listPath = "/m/autoresp/rules";
export const newPath = `/m/autoresp/new`;

/** Every query of the section. */
export const sectionKey = ["autoresp"] as const;
/** The query keys: every list (any search), the channels, the roles, the tags, the image reader and
 * one rule. */
export const listKey = ["autoresp", "list"] as const;
export const channelsKey = ["autoresp", "channels"] as const;
export const rolesKey = ["autoresp", "roles"] as const;
export const tagsKey = ["autoresp", "tags"] as const;
export const readerKey = ["autoresp", "image-reader"] as const;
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
export const tagsPath = `${apiBase}${PathTags}`;
export const readerPath = `${apiBase}${PathImageReader}`;
export const testPath = `${apiBase}${PathTest}`;
export const testImagePath = `${apiBase}${PathTestImage}`;
export const importPath = `${apiBase}${PathImport}`;

/** POST /import's multipart body. */
export function importBody(file: File, dryRun: boolean, replace: boolean): FormData {
  const form = new FormData();
  form.set(ImportDryRun, String(dryRun));
  form.set(ImportReplace, String(replace));
  form.set(ImportFile, file);
  return form;
}

/** POST /test-image's multipart body. */
export function testImageBody(rule: Test, file: File): FormData {
  const form = new FormData();
  form.set(ImageTestRule, JSON.stringify(rule));
  form.set(ImageTestFile, file);
  return form;
}

/** What the image reader's state shows as. */
export function readerLabel(state: ReaderState): MessageId {
  return `autoresp.reader.${state}`;
}

/** /rules/{id}'s path. */
export function rulePath(id: number): string {
  return `${apiBase}${PathRule.replace("{id}", String(id))}`;
}

/** Where rules are, for the parts the record pages share. */
export const rules: RecordKind<Rule> = {
  listPath,
  listKey,
  key: (rule) => ruleKey(rule.id),
  path: (rule) => rulePath(rule.id),
};

/** PATCH /rules/{id}/enabled's path. */
export function enabledPath(id: number): string {
  return `${apiBase}${PathEnabled.replace("{id}", String(id))}`;
}

/** The app's path of a rule. */
export function rulePage(id: number): string {
  return `/m/autoresp/${id}`;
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
  tagId: null,
  onlyIn: [],
  notIn: [],
  notForRoles: [],
  reply: true,
  deleteMessage: false,
  cooldown: "10s",
  enabled: true,
  readImages: false,
  readLogs: false,
  showExtension: false,
};

/** A stored rule's fields as the form edits them. */
export function inputOf(r: Rule): RuleInput {
  return {
    name: r.name,
    matchType: r.matchType,
    pattern: r.pattern,
    ignoreCase: r.ignoreCase,
    response: r.response,
    tagId: r.tagId,
    onlyIn: r.onlyIn,
    notIn: r.notIn,
    notForRoles: r.notForRoles,
    reply: r.reply,
    deleteMessage: r.deleteMessage,
    cooldown: r.cooldown,
    enabled: r.enabled,
    readImages: r.readImages,
    readLogs: r.readLogs,
    showExtension: r.showExtension,
  };
}

/** A text's length in characters (code points), as names, patterns and samples are counted. */
export function chars(s: string): number {
  return [...s].length;
}

/** The tagId of a form set to answer with a tag that has none yet. */
export const noTag = 0;

/** A rule's answer as sent: a form keeps the text typed before it was set to a tag. */
export function answerOf(
  r: Pick<RuleInput, "response" | "tagId">,
): Pick<RuleInput, "response" | "tagId"> {
  return { response: r.tagId === null ? r.response : "", tagId: r.tagId };
}

/** A tag's name, or why it has none to show. */
export function tagLabel(tag: Pick<TagRef, "name" | "state">): string {
  return tag.state === TagStateReady ? tag.name : t(`autoresp.tag.${tag.state}`);
}

/** Whether `r` has an answer: a tag, or a text within its limit. */
function answerOk(r: RuleInput): boolean {
  return r.tagId === null
    ? r.response.trim() !== "" && r.response.length <= MaxResponse
    : r.tagId !== noTag;
}

/** Whether `r` may be sent: nothing blank or over its limit. */
export function ruleOk(r: RuleInput): boolean {
  return (
    r.name.trim() !== "" &&
    chars(r.name.trim()) <= MaxName &&
    r.pattern.trim() !== "" &&
    chars(r.pattern) <= MaxPattern &&
    answerOk(r) &&
    r.onlyIn.length <= MaxChannels &&
    r.notIn.length <= MaxChannels &&
    r.notForRoles.length <= MaxRoles &&
    r.cooldown.trim() !== ""
  );
}

/** The placeholders a capture fills: "{1} {app}". */
export function captureKeys(c: Capture): string {
  return c.keys.map((k) => `{${k}}`).join(" ");
}
