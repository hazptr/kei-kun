import { PathLabels } from "@/api/gen/github";
import type {
  Channel,
  Field,
  Group,
  Index,
  Item,
  Revision,
  Role,
  When,
} from "@/api/gen/settingsapi";
import {
  PathChannels,
  PathGroup,
  PathGroups,
  PathHistory,
  PathRevision,
  PathRoles,
} from "@/api/gen/settingsapi";
import type { FieldError } from "@/api/gen/webapi";
import { list, type MessageId, relativeTime, t } from "@/app/strings";

/** The section's API base: its endpoints mount under /api/m/settings/. */
const base = "/api/m/settings";

export const groupsPath = `${base}${PathGroups}`;
export const channelsPath = `${base}${PathChannels}`;
export const rolesPath = `${base}${PathRoles}`;

/** PATCH's path for one group. */
export function groupPath(name: string): string {
  return `${base}${PathGroup.replace("{group}", encodeURIComponent(name))}`;
}

/** GET's path for the groups' revisions. */
export const historyPath = `${base}${PathHistory}`;

/** GET's path for one group's document at a revision. */
export function revisionPath(name: string, revision: number): string {
  return `${base}${PathRevision.replace("{group}", encodeURIComponent(name)).replace("{revision}", String(revision))}`;
}

/** The settings history's page, of one group. */
export function historyPage(name: string): string {
  return `/audit/settings?group=${encodeURIComponent(name)}`;
}

/** A form's page with a revision to fill in (useRestore). */
export function restorePage(page: string, revision: number): string {
  return `${page}?restore=${revision}`;
}

/** The settings group of the features' modes (ADR 0020 §3), which no form edits. */
export const modulesGroup = "modules";

export const groupsKey = ["settings", "groups"] as const;
export const channelsKey = ["settings", "channels"] as const;
export const rolesKey = ["settings", "roles"] as const;

export const labelsPath = `/api/m/github${PathLabels}`;
export const labelsKey = ["settings", "labels"] as const;

/** An item field's value as its input holds it: text for enums, durations and strings, an ID or null
 * for a channel, a list of IDs for roles. */
export type CellValue = string | null | readonly string[];

/** One item of a records value as the form holds it. */
export type RecordRow = Readonly<Record<string, CellValue>>;

/**
 * A field's value as its input holds it: a boolean, text (int, duration, string, enum; an int
 * stays text so the server judges what was typed), an ID or null, a list of IDs, or rows.
 */
export type FormValue = boolean | string | null | readonly string[] | readonly RecordRow[];

function str(v: unknown): string {
  return typeof v === "string" ? v : "";
}

function id(v: unknown): string | null {
  return typeof v === "string" && v !== "" ? v : null;
}

function idList(v: unknown): readonly string[] {
  return Array.isArray(v) ? v.filter((x): x is string => typeof x === "string") : [];
}

function cell(it: Item, v: unknown): CellValue {
  switch (it.kind) {
    case "channel":
      return id(v);
    case "roles":
      return idList(v);
    default:
      return str(v);
  }
}

/** A records item's form row from its JSON object. */
function recordRow(items: readonly Item[], v: unknown): RecordRow {
  const obj = typeof v === "object" && v !== null ? (v as Record<string, unknown>) : {};
  return Object.fromEntries(items.map((it) => [it.key, cell(it, obj[it.key])]));
}

/** A new records item: an enum's first choice, a zero duration, an empty string, no channel, no
 * roles. */
export function newRow(items: readonly Item[]): RecordRow {
  const first = (it: Item) =>
    it.kind === "enum" ? it.choices[0]?.value : it.kind === "duration" ? "0" : undefined;
  return Object.fromEntries(items.map((it) => [it.key, cell(it, first(it))]));
}

/** `value` (a field's JSON value: in use or default) as the field's input holds it. */
export function formValue(field: Field, value: unknown): FormValue {
  switch (field.kind) {
    case "bool":
      return value === true;
    case "int":
      return typeof value === "number" ? String(value) : str(value);
    case "duration":
    case "string":
    case "enum":
      return str(value);
    case "channel":
    case "role":
      return id(value);
    case "channels":
    case "roles":
      return idList(value);
    case "records":
      return Array.isArray(value) ? value.map((v) => recordRow(field.items, v)) : [];
  }
}

/** The records' texts Discord shows, by setting and item field: one line each, in a text area of their
 * own below the item's other fields. */
const itemTexts: ReadonlySet<string> = new Set(["saved_commands.reason", "saved_reasons.reason"]);

export function isItemText(key: string, it: Item): boolean {
  return itemTexts.has(`${key}.${it.key}`);
}

/** The records' texts that are names with "|" between them, by setting and item field, shown as a list:
 * issue labels, which the repository's own are offered for, or the headings of its issue form. */
const itemNames: ReadonlyMap<string, "labels" | "fields"> = new Map([
  ["repositories.form_fields", "fields"],
  ["repositories.language_fields", "fields"],
  ["repositories.skip_labels", "labels"],
  ["repositories.site_labels", "labels"],
]);

export function itemNamesOf(key: string, it: Item): "labels" | "fields" | undefined {
  return itemNames.get(`${key}.${it.key}`);
}

/** Whether an item field has the line below the item's others. */
export function isItemLine(key: string, it: Item): boolean {
  return isItemText(key, it) || itemNamesOf(key, it) !== undefined;
}

const intPattern = /^[+-]?\d+$/;

/** What wireValue needs of a field. */
export type WireField = Pick<Field, "key" | "kind" | "multiline" | "items">;

/**
 * The JSON a PATCH sends for a form value. An int that isn't a whole number in JavaScript's safe
 * range is sent as typed, so the server's problem names it; a duration and a multi-line string
 * are trimmed (a textarea's trailing newline isn't padding), and so is an item's text. The app never decides what is valid.
 */
export function wireValue(field: WireField, v: FormValue): unknown {
  const kind = field.kind;
  if (kind === "int" && typeof v === "string") {
    const s = v.trim();
    const n = Number(s);
    return intPattern.test(s) && Number.isSafeInteger(n) ? n : v;
  }
  if ((kind === "duration" || (kind === "string" && field.multiline)) && typeof v === "string") {
    return v.trim();
  }
  if (kind === "records" && Array.isArray(v)) {
    const texts = field.items.filter((it) => isItemText(field.key, it));
    return texts.length === 0 ? v : (v as readonly RecordRow[]).map((row) => trimmed(row, texts));
  }
  return v;
}

function trimmed(row: RecordRow, texts: readonly Item[]): RecordRow {
  return { ...row, ...Object.fromEntries(texts.map((it) => [it.key, str(row[it.key]).trim()])) };
}

/** Whether two form values of a field send the same JSON. */
export function sameValue(field: WireField, a: FormValue, b: FormValue): boolean {
  return JSON.stringify(wireValue(field, a)) === JSON.stringify(wireValue(field, b));
}

/** Names for IDs: the pickers' lists; an ID they lack shows bare. */
export interface Names {
  readonly channels: readonly Channel[];
  readonly roles: readonly Role[];
}

export function channelName(names: Names, channelId: string): string {
  const c = names.channels.find((x) => x.id === channelId);
  return c === undefined ? channelId : `#${c.name}`;
}

export function roleName(names: Names, roleId: string): string {
  const r = names.roles.find((x) => x.id === roleId);
  return r === undefined ? roleId : `@${r.name}`;
}

/** A value as one line of text: read-only fields and "Default: …". */
export function displayValue(field: Field, value: unknown, names: Names): string {
  const v = formValue(field, value);
  switch (field.kind) {
    case "bool":
      return t(v === true ? "settings.on" : "settings.off");
    case "enum": {
      const c = field.choices.find((x) => x.value === v);
      return c?.label ?? (v === "" ? t("settings.notSet") : String(v));
    }
    case "int":
    case "duration":
    case "string":
      return v === "" ? t("settings.notSet") : String(v);
    case "channel":
      if (typeof v !== "string") {
        return t(field.unsetOff ? "settings.off" : "settings.notSet");
      }
      return channelName(names, v);
    case "role":
      return typeof v === "string" ? roleName(names, v) : t("settings.notSet");
    case "channels":
    case "roles": {
      const ids = v as readonly string[];
      if (ids.length === 0) {
        return t("settings.notSet");
      }
      const name = field.kind === "roles" ? roleName : channelName;
      return list(ids.map((x) => name(names, x)));
    }
    case "records": {
      const rows = v as readonly RecordRow[];
      return rows.length === 0 ? t("settings.notSet") : t("settings.items", { count: rows.length });
    }
  }
}

const viaLabels: Readonly<Record<string, MessageId>> = {
  seed: "settings.via.seed",
  cli: "settings.via.cli",
  dashboard: "settings.via.dashboard",
  upgrade: "settings.via.upgrade",
};

/** How a revision was written, as shown: "First start", "Command line", "Dashboard"; "" for none, a new value
 * as it comes. */
export function viaLabel(via: string): string {
  const msg = Object.hasOwn(viaLabels, via) ? viaLabels[via] : undefined;
  return msg === undefined ? via : t(msg);
}

/** How and when the group's revision was written: "Command line · 2 minutes ago"; "" for a group never
 * saved. */
export function writtenLine(group: Group, now: number): string {
  const via = viaLabel(group.via);
  const when = group.updatedAt !== null ? relativeTime(group.updatedAt, now) : "";
  return via !== "" && when !== "" ? t("settings.viaWhen", { via, when }) : via !== "" ? via : when;
}

/**
 * Problems by where the form shows them: `at` by path (a key, `key.n` for a records item,
 * `key.n.field` for an item's field, n from 1), `general` for the group as a whole and paths the
 * group doesn't have.
 */
export interface Problems {
  readonly at: ReadonlyMap<string, readonly string[]>;
  readonly general: readonly string[];
  readonly count: number;
}

/** The setting a problem's path is in. */
export function settingOf(path: string): string {
  return path.split(".")[0] ?? "";
}

const itemNumber = /^[1-9]\d*$/;

/** Where a problem's field path points in the group's form; undefined for the group. */
export function problemPath(fields: ReadonlyMap<string, Field>, path: string): string | undefined {
  if (path === "") {
    return undefined;
  }
  const [key = "", n, sub, ...rest] = path.split(".");
  const field = fields.get(key);
  if (field === undefined || rest.length > 0) {
    return undefined;
  }
  if (n === undefined) {
    return key;
  }
  if (field.kind !== "records" || !itemNumber.test(n)) {
    return undefined;
  }
  if (sub === undefined || field.items.some((it) => it.key === sub)) {
    return path;
  }
  return undefined;
}

export function fieldsOf(group: Group): Map<string, Field> {
  return new Map(group.sections.flatMap((s) => s.fields).map((f) => [f.key, f] as const));
}

/** Whether `v`, the value of the setting (or item's field) `w` names, is a choice `w` asks for. */
function holds(w: When, v: FormValue): boolean {
  if (w.values.length > 0) {
    return typeof v === "string" && w.values.includes(v);
  }
  return typeof v === "string" ? v.trim() !== "" : Array.isArray(v) ? v.length > 0 : v === true;
}

/** Whether `f` has an effect with the values `value` gives: the setting it depends on holds its
 * choice and has an effect itself. */
export function counts(
  f: Pick<Field, "when">,
  fields: ReadonlyMap<string, Field>,
  value: (f: Field) => FormValue,
): boolean {
  if (f.when === null) {
    return true;
  }
  const on = fields.get(f.when.key);
  return on === undefined || (holds(f.when, value(on)) && counts(on, fields, value));
}

/** Whether item field `it` has an effect in `row`. */
export function cellCounts(it: Item, items: readonly Item[], row: RecordRow): boolean {
  const w = it.when;
  const on = items.find((x) => x.key === w?.key);
  return (
    w === null || on === undefined || (holds(w, row[w.key] ?? null) && cellCounts(on, items, row))
  );
}

/**
 * Whether `rows[i]` holds another value of item field `sub` than is stored: than the stored item of
 * its natural key, else than the one in its place whose key is gone (it was renamed), else than a
 * new item.
 */
export function cellChanged(
  field: Field,
  rows: readonly RecordRow[],
  i: number,
  sub: string,
): boolean {
  const name = field.items.find((it) => it.naturalKey)?.key ?? "";
  const stored = formValue(field, field.value) as readonly RecordRow[];
  const place = stored[i];
  const was =
    stored.find((r) => r[name] === rows[i]?.[name]) ??
    (place !== undefined && !rows.some((r) => r[name] === place[name]) ? place : undefined) ??
    newRow(field.items);
  return JSON.stringify(rows[i]?.[sub]) !== JSON.stringify(was[sub]);
}

/** Whether `a` and `b` hold the same values, those of the settings `except` aside. */
export function sameBut(a: Group, b: Group, except: readonly string[]): boolean {
  const held = (g: Group) =>
    [...fieldsOf(g)].filter(([k]) => !except.includes(k)).map(([k, f]) => [k, f.value, f.stored]);
  return JSON.stringify(held(a)) === JSON.stringify(held(b));
}

function problemsOf(
  at: ReadonlyMap<string, readonly string[]>,
  general: readonly string[],
): Problems {
  let count = general.length;
  for (const msgs of at.values()) {
    count += msgs.length;
  }
  return { at, general, count };
}

export function mapProblems(group: Group, errs: readonly FieldError[]): Problems {
  const fields = fieldsOf(group);
  const at = new Map<string, string[]>();
  const general: string[] = [];
  for (const e of errs) {
    const path = problemPath(fields, e.field);
    if (path === undefined) {
      general.push(e.message);
      continue;
    }
    const msgs = at.get(path) ?? [];
    msgs.push(e.message);
    at.set(path, msgs);
  }
  return problemsOf(at, general);
}

/** Problems without those at `key` and inside it (its items): the field was edited. */
export function withoutKey(p: Problems, key: string): Problems {
  const at = new Map([...p.at].filter(([path]) => path !== key && !path.startsWith(`${key}.`)));
  return at.size === p.at.size ? p : problemsOf(at, p.general);
}

/** Problems without those at `paths` exactly: an item's field was edited (and its item's own). */
export function withoutPaths(p: Problems, paths: readonly string[]): Problems {
  const at = new Map([...p.at].filter(([path]) => !paths.includes(path)));
  return at.size === p.at.size ? p : problemsOf(at, p.general);
}

/**
 * Problems of records field `key` moved with its items: `from[i]` is the item number (from 1) row
 * i+1 had before, null for a new row. A removed item's problems go; so do the field's own, which
 * a change of the list may have settled.
 */
export function remapItems(p: Problems, key: string, from: readonly (number | null)[]): Problems {
  const to = new Map<number, number>();
  from.forEach((old, i) => {
    if (old !== null) {
      to.set(old, i + 1);
    }
  });
  const at = new Map<string, readonly string[]>();
  for (const [path, msgs] of p.at) {
    if (path === key) {
      continue;
    }
    if (!path.startsWith(`${key}.`)) {
      at.set(path, msgs);
      continue;
    }
    const [, n, ...rest] = path.split(".");
    const moved = to.get(Number(n));
    if (moved !== undefined) {
      at.set([key, String(moved), ...rest].join("."), msgs);
    }
  }
  return problemsOf(at, p.general);
}

/** The group from a 409's data, when it is one. */
export function groupFromData(data: unknown): Group | undefined {
  if (
    typeof data === "object" &&
    data !== null &&
    "name" in data &&
    typeof data.name === "string" &&
    "version" in data &&
    typeof data.version === "number" &&
    "sections" in data &&
    Array.isArray(data.sections)
  ) {
    return data as Group;
  }
  return undefined;
}

/** The index with `group` in place of the one of its name, unless the index holds a later
 * revision of it already. */
export function withGroup(index: Index | undefined, group: Group): Index | undefined {
  if (index === undefined) {
    return undefined;
  }
  return {
    groups: index.groups.map((g) =>
      g.name === group.name && g.version <= group.version ? group : g,
    ),
  };
}

/** DOM IDs of a field's input and its parts; keys are [a-z0-9_]. */
export const ids = {
  input: (key: string) => `setting-${key}`,
  label: (key: string) => `setting-${key}-label`,
  help: (key: string) => `setting-${key}-help`,
  readOnly: (key: string) => `setting-${key}-readonly`,
  itemHelp: (key: string, sub: string) => `setting-${key}-items-${sub}-help`,
  error: (path: string) => `setting-${path.replaceAll(".", "-")}-error`,
  item: (key: string, n: number, sub: string) => `setting-${key}-${n}-${sub}`,
};

/**
 * Changes made in the form on `base`, the version they are saved against: values by key, keys to
 * reset, and the values another writer gave keys changed here (after a conflict's Reload).
 */
export interface Draft {
  readonly base: Group;
  readonly values: Readonly<Record<string, FormValue>>;
  readonly reset: readonly string[];
  readonly elsewhere: Readonly<Record<string, unknown>>;
}

export function draftSize(d: Draft | null): number {
  return d === null ? 0 : Object.keys(d.values).length + d.reset.length;
}

/**
 * The changes that bring `g` back to `r`: the old value of each setting that differs now, whether or
 * not it is still valid, and a reset for one that followed its default. `kept` are the labels of
 * the settings that stay as they are though the revision held something else: gone or of another
 * kind since (by key when gone), or read-only for this viewer.
 */
export function restoring(
  g: Group,
  r: Revision,
): { readonly draft: Draft | null; readonly kept: readonly string[] } {
  const fields = fieldsOf(g);
  const kept: string[] = [];
  const values: Record<string, FormValue> = {};
  const reset: string[] = [];
  for (const [k, f] of fields) {
    if (r.lost.includes(k)) {
      kept.push(f.label);
      continue;
    }
    const held = Object.hasOwn(r.values, k);
    const old = held ? formValue(f, r.values[k]) : null;
    if (held ? sameValue(f, old, formValue(f, f.value)) : !f.stored) {
      continue;
    }
    if (f.readOnly) {
      kept.push(f.label);
    } else if (held) {
      values[k] = old;
    } else {
      reset.push(k);
    }
  }
  kept.push(...r.lost.filter((k) => !fields.has(k)));
  const draft: Draft = { base: g, values, reset, elsewhere: {} };
  return { draft: draftSize(draft) === 0 ? null : draft, kept };
}

const keysOf = (d: Draft | null): string[] =>
  d === null ? [] : [...Object.keys(d.values), ...d.reset];

/** The settings `r` changes on `d`'s base that `d` doesn't: taken back by hand. */
export function takenBack(d: Draft, r: Revision): string[] {
  const held = keysOf(d);
  return keysOf(restoring(d.base, r).draft).filter((k) => !held.includes(k));
}

/**
 * `d`, changes that restore `r`, moved onto `g` (rebase, marking): with those `r` needs only since
 * `g`, but for the settings taken back by hand, now or before (`out`).
 */
export function restoreOnto(d: Draft, g: Group, r: Revision, out: readonly string[]): Draft | null {
  const { draft: all } = restoring(g, r);
  const skip = new Set([...keysOf(d), ...takenBack(d, r), ...out]);
  const added = Object.entries(all?.values ?? {}).filter(([k]) => !skip.has(k));
  const values = { ...d.values, ...Object.fromEntries(added) };
  const reset = [...d.reset, ...(all?.reset ?? []).filter((k) => !skip.has(k))];
  return rebase({ ...d, values, reset }, g, true);
}

/** `d` without what `sent` carried: the changes made while a save was in flight. */
export function unsent(d: Draft, sent: Draft): Draft {
  const fields = fieldsOf(d.base);
  const values: Record<string, FormValue> = {};
  for (const [k, v] of Object.entries(d.values)) {
    const f = fields.get(k);
    const was = sent.values[k];
    if (f === undefined || was === undefined || !sameValue(f, v, was)) {
      values[k] = v;
    }
  }
  return { ...d, values, reset: d.reset.filter((k) => !sent.reset.includes(k)) };
}

/**
 * What stays unsaved after `sent` saved as `g`, from `d`, the draft now (null when every change
 * was taken back): changes made meanwhile, and for a key `sent` carried that `d` no longer
 * changes (reverted while the save was in flight), a change back to its value before the save:
 * that value when it was stored, a reset when it wasn't.
 */
export function afterSave(d: Draft | null, sent: Draft, g: Group): Draft | null {
  const now: Draft = d ?? { ...sent, values: {}, reset: [], elsewhere: {} };
  const left = unsent(now, sent);
  const values = { ...left.values };
  const reset = [...left.reset];
  const before = fieldsOf(sent.base);
  for (const k of [...Object.keys(sent.values), ...sent.reset]) {
    const f = before.get(k);
    if (f === undefined || Object.hasOwn(now.values, k) || now.reset.includes(k)) {
      continue;
    }
    if (f.stored) {
      values[k] = formValue(f, f.value);
    } else {
      reset.push(k);
    }
  }
  return rebase({ ...left, values, reset }, g, false);
}

/**
 * `d` moved onto group `g`: a value `g` already uses and a reset of a key `g` doesn't store drop
 * out. With `mark`, each key kept that `g` holds differently from `d.base` (another writer
 * changed it) records `g`'s value in `elsewhere`. Null when nothing is left.
 */
export function rebase(d: Draft, g: Group, mark: boolean): Draft | null {
  const fields = fieldsOf(g);
  const before = fieldsOf(d.base);
  const values: Record<string, FormValue> = {};
  const elsewhere: Record<string, unknown> = {};
  const changed = (k: string, f: Field) => {
    const b = before.get(k);
    return (
      b === undefined ||
      JSON.stringify(b.value) !== JSON.stringify(f.value) ||
      b.stored !== f.stored
    );
  };
  for (const [k, v] of Object.entries(d.values)) {
    const f = fields.get(k);
    if (f === undefined || sameValue(f, v, formValue(f, f.value))) {
      continue;
    }
    values[k] = v;
    if (mark && changed(k, f)) {
      elsewhere[k] = f.value;
    }
  }
  const reset = d.reset.filter((k) => fields.get(k)?.stored === true);
  for (const k of reset) {
    const f = fields.get(k);
    if (mark && f !== undefined && changed(k, f)) {
      elsewhere[k] = f.value;
    }
  }
  const next: Draft = { base: g, values, reset, elsewhere };
  return draftSize(next) === 0 ? null : next;
}

/** `d` without key `k`: the field shows the base's value again ("Use theirs"). */
export function dropKey(d: Draft, k: string): Draft | null {
  const values = { ...d.values };
  delete values[k];
  const elsewhere = { ...d.elsewhere };
  delete elsewhere[k];
  const next: Draft = { ...d, values, reset: d.reset.filter((x) => x !== k), elsewhere };
  return draftSize(next) === 0 ? null : next;
}

/** How a records value changed: cells edited (their problem paths), or rows added, removed or
 * moved (`from[i]`: the item number row i+1 had, null for a new row). */
export type RowsChange =
  | { readonly kind: "cells"; readonly paths: readonly string[] }
  | { readonly kind: "rows"; readonly from: readonly (number | null)[] };
