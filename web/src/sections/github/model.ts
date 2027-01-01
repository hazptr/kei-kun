import {
  type Account,
  type Checked,
  type Form,
  type Forms,
  PathAccount,
  PathCheck,
  PathDisconnect,
  PathDismiss,
  PathForms,
  PathRefresh,
  PathTargets,
  PathTest,
  RevocationStateLate,
  RevocationStateRunning,
  StateOK,
} from "@/api/gen/filing";
import type { Group } from "@/api/gen/settingsapi";
import { pollMs } from "@/app/query";
import type { FieldErrors } from "@/components/field-errors";

// The GitHub section's requests, its links to GitHub and what the Filing tab derives. The server
// is authoritative on every limit.

/** The capability connecting and testing needs, and the one the forms' switches need. */
export const capConnect = "github.connect";
export const capForms = "settings.filing";

export const base = "/api/m/github";
export const accountPath = `${base}${PathAccount}`;
export const checkPath = `${base}${PathCheck}`;
export const targetsPath = `${base}${PathTargets}`;
export const testPath = `${base}${PathTest}`;
export const disconnectPath = `${base}${PathDisconnect}`;
export const dismissPath = `${base}${PathDismiss}`;
export const formsPath = `${base}${PathForms}`;
export const refreshPath = `${base}${PathRefresh}`;

export const accountKey = ["github", "account"] as const;
export const formsKey = ["github", "forms"] as const;

/** The settings group the forms' switches are in, and its setting. */
export const filingGroup = "filing";

export const formsField = "forms";

/** Poll interval while GitHub's answer is on its way. */
const waitingPollMs = 5000;

/** How often to read the account again: sooner while a token is being revoked. */
export function pollAccount(a: Account): number {
  const state = a.revocation?.state;
  return state === RevocationStateRunning || state === RevocationStateLate ? waitingPollMs : pollMs;
}

/** Whether the bot is about to read a new repository's forms. Once a read failed there is nothing
 * to wait for but the next one, minutes later. */
export function readingForms(a: Account, f: Forms): boolean {
  const available = a.state === StateOK && a.targets.some((x) => !x.problem);
  return available && f.readAt === null && f.failed.length === 0;
}

/** How often to read the forms again: sooner while the bot is about to have them. */
export function pollForms(a: Account, f: Forms): number {
  return readingForms(a, f) ? waitingPollMs : pollMs;
}

/** What was typed as a repository: a pasted link is its owner/name. */
export function repository(typed: string): string {
  return typed
    .trim()
    .replace(/^https?:\/\/github\.com\//i, "")
    .replace(/(\.git)?\/*$/i, "");
}

const repoPattern = /^([a-z\d](?:[a-z\d-]*[a-z\d])?)\/[\w.-]+$/i;

/** Whether `name` reads as owner/name. */
export function isRepository(name: string): boolean {
  return repoPattern.test(name);
}

/** The owner of the first of `names` that reads as owner/name; "" none yet. */
export function ownerOf(names: readonly string[]): string {
  return names.map((n) => repoPattern.exec(n)?.[1]).find((o) => o !== undefined) ?? "";
}

const github = "https://github.com";

/** The account's page of its tokens. */
export const tokensUrl = `${github}/settings/personal-access-tokens`;

/** GitHub's form for a fine-grained token, filled in as far as its address can. */
export function newTokenUrl(owner: string): string {
  const q = new URLSearchParams({
    name: "Discord issues",
    ...(owner !== "" && { target_name: owner }),
    issues: "write",
    expires_in: "366",
  });
  return `${tokensUrl}/new?${q}`;
}

/** The organisation's page of members, of the invitation to it, and of tokens waiting for approval. */
export function peopleUrl(owner: string): string {
  return `${github}/orgs/${owner}/people`;
}
export function invitationUrl(owner: string): string {
  return `${github}/orgs/${owner}/invitation`;
}
export function requestsUrl(owner: string): string {
  return `${github}/organizations/${owner}/settings/personal-access-token-requests`;
}

/** A repository's page, and its page of who has access. */
export function repoUrl(name: string): string {
  return `${github}/${name}`;
}
export function accessUrl(name: string): string {
  return `${github}/${name}/settings/access`;
}

/** The repositories to send: the rows that aren't blank, and which row each is. */
export function given(rows: readonly string[]): { names: string[]; at: number[] } {
  const at = rows.flatMap((r, i) => (r.trim() === "" ? [] : [i]));
  return { names: at.map((i) => repository(rows[i] ?? "")), at };
}

/** Refusals by the row they are about: the server numbers what it was sent (`at`). */
export function byRow(errors: FieldErrors, at: readonly number[]): FieldErrors {
  return Object.fromEntries(
    Object.entries(errors).map(([k, v]) => {
      const n = /^targets\.(\d+)$/.exec(k)?.[1];
      return [n === undefined ? k : `targets.${at[Number(n)] ?? n}`, v];
    }),
  );
}

/** A check's problems as refusals of the rows they are about. */
export function problemsOf(c: Checked, at: readonly number[]): FieldErrors {
  return Object.fromEntries(
    c.targets.flatMap((x, i) => (x.problem === "" ? [] : [[`targets.${at[i]}`, [x.problem]]])),
  );
}

/** A form switched on: the stored record, whatever else it holds. */
export interface FormRecord {
  readonly form: string;
  readonly [key: string]: unknown;
}

/** The record's field for how far back closed issues are shown as possible duplicates. */
const closedField = "closed_within";

/** The record's field for whether an extension that isn't recognized is asked about. */
const searchField = "extension_search";

function isRecord(v: unknown): v is FormRecord {
  return typeof v === "object" && v !== null && "form" in v && typeof v.form === "string";
}

/** The forms switched on in the filing group, as stored. */
export function switchedOn(group: Group | undefined): readonly FormRecord[] {
  const value = group?.sections.flatMap((s) => s.fields).find((f) => f.key === formsField)?.value;
  return Array.isArray(value) ? value.filter(isRecord) : [];
}

/** How far back the form shows closed issues, as a duration; "0" none. */
export function closedWithin(f: FormRecord): string {
  const value = f[closedField];
  return typeof value === "string" ? value : "0";
}

/** Whether members are asked about an extension that isn't recognized. */
export function searchesExtension(f: FormRecord): boolean {
  return f[searchField] === true;
}

/** What was typed for closedWithin: a number alone is days, nothing is none. */
export function typedWithin(typed: string): string {
  const v = typed.trim();
  return v === "" ? "0" : /^[1-9]\d*$/.test(v) ? `${v}d` : v;
}

/** The records with `form` switched on or off, the others as they are. */
export function withForm(
  on: readonly FormRecord[],
  form: string,
  enable: boolean,
): readonly FormRecord[] {
  const rest = on.filter((f) => f.form !== form);
  return enable ? [...rest, { form }] : rest;
}

/** The records with `form`'s closedWithin changed, the others as they are. */
export function withClosed(
  on: readonly FormRecord[],
  form: string,
  within: string,
): readonly FormRecord[] {
  return on.map((f) => (f.form === form ? { ...f, [closedField]: within } : f));
}

/** The records with `form`'s extension search switched, the others as they are. */
export function withSearch(
  on: readonly FormRecord[],
  form: string,
  search: boolean,
): readonly FormRecord[] {
  return on.map((f) => (f.form === form ? { ...f, [searchField]: search } : f));
}

/** The forms switched on that no repository has. */
export function missingForms(items: readonly Form[], on: readonly FormRecord[]): readonly string[] {
  return on.map((f) => f.form).filter((f) => !items.some((i) => i.form === f));
}
