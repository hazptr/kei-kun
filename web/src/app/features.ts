import { useContext } from "react";
import type { Feature, Me } from "@/api/gen/dashboard";
import { type FeatureTab, opens, type Section, SectionsContext, visibleSections } from "./sections";
import { useSession } from "./session";
import { type MessageId, t } from "./strings";

// The features' pages (ADR 0032 §1, §2): which tabs a viewer has, and which page edits a setting.

/** The modes a feature module runs in. */
export const modeOff = "off";
export const modeShadow = "shadow";
export const modeOn = "on";

/** The tabs every feature's page can have, named as the sections that give them. */
export const settingsTab = "settings";
export const shadowLogTab = "shadowlog";

/** A feature the viewer has a page for. */
export interface FeaturePage {
  readonly feature: Feature;
  readonly section: Section;
  /** The tabs the viewer has, the shadow log's left out: it comes and goes (feature-page.tsx). */
  readonly tabs: readonly TabLink[];
}

export interface TabLink {
  readonly path: string;
  readonly label: MessageId;
  /** Other words for it (FeatureTab). */
  readonly search?: MessageId | undefined;
}

/** Whether the viewer may open the section `name`. */
export function hasSection(me: Me, name: string): boolean {
  return visibleSections(me).some((s) => s.name === name);
}

/** The tabs of `section` the viewer has. A feature that is down has no section, nor has one that is
 * Off, unless its content can be prepared meanwhile (ADR 0032 §7). */
function tabsOf(me: Me, feature: Feature, section: Section): TabLink[] {
  const settings = hasSection(me, settingsTab);
  const open = hasSection(me, section.name) && opens(me, section);
  const own: (TabLink & { readonly shown: boolean })[] = (section.tabs ?? []).map((tab) => ({
    path: tab.path,
    label: tab.label,
    search: tab.search,
    shown:
      tab.alone === true && !open
        ? settings
        : open && (tab.cap === undefined || me.caps.includes(tab.cap)),
  }));
  if (feature.group !== "") {
    own.splice(1, 0, { path: settingsTab, label: "settings.tab", shown: settings });
  }
  return own.filter((tab) => tab.shown).map(({ shown: _, ...tab }) => tab);
}

/** The features the viewer has something to open of, in the server's order; who sees the settings has
 * a page for every one, as its mode is there. */
export function featurePages(me: Me, sections: readonly Section[]): FeaturePage[] {
  return me.features.flatMap((feature) => {
    const section = sections.find((s) => s.name === feature.name && s.tabs !== undefined);
    if (section === undefined) {
      return [];
    }
    const tabs = tabsOf(me, feature, section);
    return tabs.length === 0 && !hasSection(me, settingsTab) ? [] : [{ feature, section, tabs }];
  });
}

/** featurePages for the viewer. */
export function useFeaturePages(): FeaturePage[] {
  const { me } = useSession();
  return featurePages(me, useContext(SectionsContext));
}

/** The feature's tabs as its section gives them, of those the viewer has. */
function openTabs({ section, tabs }: FeaturePage): readonly FeatureTab[] {
  return section.tabs?.filter((tab) => tabs.some((x) => x.path === tab.path)) ?? [];
}

/** The settings of the feature's own group that another tab the viewer has holds. */
export function heldByTabs(page: FeaturePage): string[] {
  return openTabs(page).flatMap((tab) => tab.settings ?? []);
}

/** The settings that moved to another group (ADR 0032 §5), by their old place. */
const moved: Readonly<Record<string, string>> = {
  "shared.log_messages": "modlog",
  "shared.log_members": "modlog",
  "shared.log_member_updates": "modlog",
};

/** The feature's tab that edits a settings group, at `key` when one is given; undefined for a group of
 * no feature's. A feature without a group goes by its name. */
export function placeOf(
  pages: readonly FeaturePage[],
  group: string,
  key = "",
): { readonly page: FeaturePage; readonly tab: string } | undefined {
  for (const page of pages) {
    const { feature } = page;
    const tab = openTabs(page).find(
      (x) =>
        x.groups?.includes(group) === true ||
        (feature.group === group && x.settings?.includes(key) === true),
    );
    if (tab !== undefined || (feature.group === "" ? feature.name : feature.group) === group) {
      return { page, tab: tab?.path ?? settingsTab };
    }
  }
  return undefined;
}

/** The page that edits a settings group, at `key` when one is given: a setting or a list of members. */
export function settingsPage(pages: readonly FeaturePage[], group: string, key = ""): string {
  const at = key === "" ? "" : `#${key}`;
  if (group === "access") {
    return "/access";
  }
  if (group === "modules") {
    return "/";
  }
  const name = moved[`${group}.${key}`] ?? group;
  const place = placeOf(pages, name, key);
  return place === undefined
    ? `/m/settings/${name}${at}`
    : `/m/${place.page.feature.name}/${place.tab}${at}`;
}

/** settingsPage for the viewer. */
export function useSettingsPage(): (group: string, key?: string) => string {
  const pages = useFeaturePages();
  return (group, key) => settingsPage(pages, group, key);
}

/** What the tab of General with the settings group `g` is called. */
export function generalTab(g: { readonly name: string; readonly title: string }): string {
  return g.name === "shared" ? t("settings.sharedTab") : g.title;
}
