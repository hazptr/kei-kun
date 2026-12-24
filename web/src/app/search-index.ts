import type { Access } from "@/api/gen/accessapi";
import { CapAudit, CapSetup, type Feature, type Me } from "@/api/gen/dashboard";
import type { Field, Group, Index, ScopeList } from "@/api/gen/settingsapi";
import { filingGroup, formsField } from "@/sections/github/model";
import { counts, fieldsOf, formValue, modulesGroup } from "@/sections/settings/model";
import { CapUse } from "./access-model";
import {
  type FeaturePage,
  featurePages,
  generalTab,
  hasSection,
  placeOf,
  settingsPage,
  settingsTab,
  shadowLogTab,
} from "./features";
import { type Section, visibleSections } from "./sections";
import { type MessageId, t } from "./strings";

// What the dashboard's search finds and how (ADR 0032 §10): pages, settings, lists of members, groups
// and permissions, from what the pages show anyway. Members are the server's to find.

export type Kind = "pages" | "settings" | "access";

/** The kinds in the order they are shown. */
const kinds: readonly Kind[] = ["pages", "settings", "access"];

export interface Entry {
  readonly kind: Kind;
  readonly label: string;
  /** Where it is: the pages and the tab on the way, and the choice that hides a setting. */
  readonly where: readonly string[];
  readonly to: string;
  /** The feature it belongs to: its mode is shown. */
  readonly feature: Feature | undefined;
  /** What it is found by, the best place first, as `plain` has it. */
  readonly own: readonly string[];
  /** Its place, which counts only beside a word of its own. */
  readonly around: string;
}

/** Lower case, no accents, a space for whatever is between words. */
function plain(s: string): string {
  return s
    .normalize("NFD")
    .replace(/\p{M}/gu, "")
    .toLowerCase()
    .replace(/[’']/g, "")
    .replace(/[^\p{L}\p{N}#]+/gu, " ")
    .trim();
}

function entry(
  e: Omit<Entry, "own" | "around" | "feature"> & { readonly feature?: Feature },
  ...own: readonly string[]
): Entry {
  return {
    ...e,
    feature: e.feature,
    own: [e.label, ...own].map(plain),
    around: plain(e.where.join(" ")),
  };
}

/** What `/api/me`, the settings index and `/api/access` say; the last two undefined where they aren't
 * read. */
export interface Known {
  readonly me: Me;
  readonly sections: readonly Section[];
  readonly settings: Index | undefined;
  readonly access: Access | undefined;
}

/** Everything the viewer can open, in the menu's order. */
export function entriesOf({ me, sections, settings, access }: Known): Entry[] {
  const pages = featurePages(me, sections);
  const shown = hasSection(me, settingsTab) ? settings : undefined;
  const groups = (shown?.groups ?? []).filter((g) => g.name !== modulesGroup);
  return [
    ...pageEntries(me, sections, pages, groups),
    ...(shown === undefined ? [] : settingEntries(pages, groups, access)),
    ...(me.caps.includes(CapUse) && access !== undefined ? accessEntries(access) : []),
  ];
}

function pageEntries(
  me: Me,
  sections: readonly Section[],
  pages: readonly FeaturePage[],
  groups: readonly Group[],
): Entry[] {
  const own = (label: MessageId, to: string, words: MessageId) =>
    entry({ kind: "pages", label: t(label), where: [], to }, t(words));
  const audits =
    [CapAudit, CapSetup].some((cap) => me.caps.includes(cap)) ||
    visibleSections(me).some(
      (s) => sections.find((x) => x.name === s.name)?.auditTab !== undefined,
    );
  return [
    own("shell.overview", "/", "search.words.overview"),
    ...pages.flatMap(featureEntries),
    ...groups
      .filter((g) => placeOf(pages, g.name) === undefined)
      .map((g) =>
        entry(
          {
            kind: "pages",
            label: generalTab(g),
            where: [t("shell.general")],
            to: settingsPage(pages, g.name),
          },
          g.title,
        ),
      ),
    ...(me.caps.includes(CapUse) ? [own("access.title", "/access", "search.words.access")] : []),
    ...(hasSection(me, shadowLogTab)
      ? [own("shadowlog.title", "/m/shadowlog", "search.words.shadowLog")]
      : []),
    ...(audits ? [own("audit.title", "/audit", "search.words.audit")] : []),
  ];
}

/** A feature's page and its tabs. */
function featureEntries({ feature, tabs }: FeaturePage): Entry[] {
  const to = `/m/${feature.name}`;
  return [
    entry(
      { kind: "pages", label: feature.title, where: [], to, feature },
      feature.search,
      t("search.words.mode"),
    ),
    ...(tabs.length > 1 ? tabs : [])
      // The one named as the feature is its page.
      .filter((tab) => t(tab.label) !== feature.title)
      .map((tab) =>
        entry(
          {
            kind: "pages",
            label: t(tab.label),
            where: [feature.title],
            to: `${to}/${tab.path}`,
            feature,
          },
          tab.search === undefined ? "" : t(tab.search),
        ),
      ),
  ];
}

/** The settings and the lists of members, each group's settings first. */
function settingEntries(
  pages: readonly FeaturePage[],
  groups: readonly Group[],
  access: Access | undefined,
): Entry[] {
  const found: { readonly at: number; readonly entry: Entry }[] = [];
  const add = (
    g: Pick<Group, "name" | "title">,
    key: string,
    label: string,
    hiddenBy: readonly string[],
    words: readonly string[],
  ) => {
    const place = placeOf(pages, g.name, key);
    const page = place?.page;
    const tab = page?.tabs.find((x) => x.path === place?.tab);
    const where =
      page === undefined
        ? [t("shell.general"), generalTab(g)]
        : [
            page.feature.title,
            ...(page.tabs.length > 1 && tab !== undefined ? [t(tab.label)] : []),
          ];
    found.push({
      at: page === undefined ? pages.length : pages.indexOf(page),
      entry: entry(
        {
          kind: "settings",
          label,
          where: [...where, ...hiddenBy],
          to: settingsPage(pages, g.name, key),
          ...(page !== undefined && { feature: page.feature }),
        },
        ...words,
      ),
    });
  };
  for (const g of groups) {
    for (const f of fieldsOf(g).values()) {
      // The forms are switched on cards of their own, in no form of settings.
      if (g.name !== filingGroup || f.key !== formsField) {
        add(g, f.key, f.label, hiddenBy(g, f), [f.search, choicesOf(f), f.help]);
      }
    }
  }
  const lists = groups.flatMap((g) =>
    g.sections.flatMap((s) => s.scopes.map((list) => ({ g, list }))),
  );
  for (const d of access?.declarers ?? []) {
    for (const s of d.scopes) {
      const at = lists.find((x) => x.list.scope === s.id);
      const g = at?.g ?? { name: d.name, title: d.title };
      add(g, s.id, s.label, at === undefined ? [] : hiddenBy(at.g, at.list), [
        s.search,
        bare(s.id),
      ]);
    }
  }
  return found.sort((a, b) => a.at - b.at).map((x) => x.entry);
}

/** The labels of a setting's choices and its records' columns, and its key. */
function choicesOf(f: Field): string {
  return [...f.choices.map((c) => c.label), ...f.items.map((it) => it.label), f.key].join(", ");
}

/** The choice shown in place of a setting or list that has no effect now: a link lands there. */
function hiddenBy(g: Group, f: Pick<Field, "when"> | ScopeList): string[] {
  const fields = fieldsOf(g);
  const shown = (x: Pick<Field, "when">) => counts(x, fields, (y) => formValue(y, y.value));
  if (shown(f)) {
    return [];
  }
  let on = fields.get(f.when?.key ?? "");
  while (on !== undefined && !shown(on)) {
    on = fields.get(on.when?.key ?? "");
  }
  return on === undefined ? [] : [on.label];
}

/** An ID without its feature, which is in the place already. */
const bare = (id: string): string => id.slice(id.indexOf(".") + 1);

function accessEntries(access: Access): Entry[] {
  return [
    ...access.groups.map((g) =>
      entry(
        {
          kind: "access",
          label: g.name,
          where: [t("access.title"), t("access.groups")],
          to: `/access#group.${g.id}`,
        },
        t("search.words.group"),
      ),
    ),
    ...access.declarers.flatMap((d) =>
      d.caps.map((c) =>
        entry(
          {
            kind: "access",
            label: c.label,
            where: [t("access.title"), d.title],
            to: `/access#${c.id}`,
          },
          t("search.words.permission"),
          `${bare(c.id)}, ${c.permission}`,
          c.help,
        ),
      ),
    ),
  ];
}

const wordsOf = (text: string): string[] => text.split(" ").filter((w) => w !== "");

/** Whether a word of `text` starts with `start`. */
const has = (text: string, start: string): boolean => ` ${text}`.includes(` ${start}`);

/** The entries `q` finds, kind by kind, the best match first and ties in the entries' order. When
 * there are none, a plural finds what its singular does. */
export function find(entries: readonly Entry[], q: string): Entry[] {
  const typed = wordsOf(plain(q));
  const found = matches(entries, typed);
  return found.length > 0
    ? found
    : matches(
        entries,
        typed.map((w) => w.replace(/(..)s$/, "$1")),
      );
}

/** The entries with every word of `typed` at the start of one of theirs, a word of its own among them. */
function matches(entries: readonly Entry[], typed: readonly string[]): Entry[] {
  const small = new Set(wordsOf(plain(t("search.words.small"))));
  const large = (words: readonly string[]) => words.filter((w) => !small.has(w));
  const ws = large(typed).length > 0 ? large(typed) : typed;
  const phrase = ws.join(" ");
  const rank = (e: Entry): number | undefined => {
    const places = ws.map((w) => {
      const at = e.own.findIndex((text) => has(text, w));
      return at < 0 && has(e.around, w) ? "around" : at;
    });
    if (ws.length === 0 || places.includes(-1) || places.every((p) => p === "around")) {
      return undefined;
    }
    const [label = "", words = ""] = e.own.map((text) => large(wordsOf(text)).join(" "));
    // What was typed is the label, in it, in the other words, or only all there.
    const match = [label === phrase, has(label, phrase), has(words, phrase), true].indexOf(true);
    // The places of its own texts, an entry's place counted as its other words.
    const sum = places.reduce<number>((n, p) => n + (p === "around" ? 1 : p), 0);
    return match * 100 + sum / ws.length;
  };
  return entries
    .flatMap((e) => {
      const r = rank(e);
      return r === undefined ? [] : [{ e, r }];
    })
    .sort((a, b) => kinds.indexOf(a.e.kind) - kinds.indexOf(b.e.kind) || a.r - b.r)
    .map((x) => x.e);
}
