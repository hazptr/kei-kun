import type { LucideIcon } from "lucide-react";
import { type ComponentType, createContext } from "react";
import type { RouteObject } from "react-router";
import type { Section as DashboardSection, Feature, Me } from "@/api/gen/dashboard";
import type { MessageId } from "./strings";

/**
 * A dashboard section: one provider's pages under /m/<name>/ (ADR 0006 §2). Each section is a
 * folder src/sections/<name>/ whose routes.ts (or routes.tsx) exports `section`; the shell finds
 * them by glob, so adding a section edits no shell file.
 */
export interface Section {
  /** The provider's Name(): [a-z0-9-], equal to the folder name. */
  readonly name: string;
  /** The section's pages, relative to /m/<name>/; a feature's are what its tabs lead to. */
  readonly routes?: RouteObject[];
  /** A feature module's tabs, in order (ADR 0032 §1): its page then has the header with the mode, and
   * the Settings tab second. A feature of settings alone has none of its own. */
  readonly tabs?: readonly FeatureTab[];
  /** The section's own tab on every feature's page, at /m/<feature>/<name>. */
  readonly featureTab?: ComponentType<FeatureTabProps>;
  /** The capability the pages need besides the section's own; without it the section isn't there. */
  readonly cap?: string;
  /** The navigation entry's icon. */
  readonly icon?: LucideIcon;
  /** The section's panels on the member page (/members/<id>, ADR 0013 §8). */
  readonly memberPanels?: readonly MemberPanel[];
  /** The section's tab on the audit page, at /audit/<name>. */
  readonly auditTab?: AuditTab;
}

/** A tab of a feature's page. */
export interface FeatureTab {
  /** Its path under /m/<feature>/. */
  readonly path: string;
  readonly label: MessageId;
  /** Other words people use for it, for the search. */
  readonly search?: MessageId;
  /** Paths it had before, which lead to it. */
  readonly was?: readonly string[];
  /** The capability it needs besides the section's own. */
  readonly cap?: string;
  readonly page: ComponentType;
  /** Settings groups besides the feature's own that are edited here. */
  readonly groups?: readonly string[];
  /** Settings of the feature's own group that are edited here instead of on the Settings tab, for
   * who has this tab: without it (the feature is down) they are on the Settings tab. */
  readonly settings?: readonly string[];
  /** It is there without the feature's section (of one that is Off or down) too, for who sees the
   * settings: its page then shows those alone. */
  readonly alone?: boolean;
}

/** What a tab on every feature's page is given. */
export interface FeatureTabProps {
  readonly feature: Feature;
  /** The feature's own section. */
  readonly section: Section;
}

/** A tab of the audit page, for the viewers of its section. */
export interface AuditTab {
  readonly title: MessageId;
  readonly component: ComponentType;
}

/**
 * One panel of the member page, from a section: a component given the person's ID that calls its
 * own section's endpoints. The page shows the panels of the sections /api/me lists for the viewer,
 * each loading and failing on its own, so a section adds a panel by listing it here and the page
 * doesn't change.
 */
export interface MemberPanel {
  /** Unique across sections: the panel's key and its tab's. */
  readonly id: string;
  /** The panel's heading, and its tab on phones; the header's accessible name. */
  readonly title: MessageId;
  /**
   * Where it sits. "header": on top (the person). "side": under the header on desktop, beside
   * the main panels. "actions": controls beside the person. "main" (the default): the right-hand column on desktop. Phones show the
   * header, then a tab per side and main panel, side ones first.
   */
  readonly place?: MemberPanelPlace;
  /** The order within its place, lower first; ties by section name. Default 100. */
  readonly order?: number;
  /** Left out while the section's feature is Off, for a section that is there then. */
  readonly running?: boolean;
  /** The capability the viewer needs for the panel to show; every viewer of the section when unset. */
  readonly cap?: string;
  readonly component: ComponentType<MemberPanelProps>;
}

export type MemberPanelPlace = "header" | "actions" | "side" | "main";

/** What the member page gives a panel. */
export interface MemberPanelProps {
  /** The person's user ID. */
  readonly userId: string;
  /** Whether the viewer has the named section: a panel links into another section only then. */
  readonly hasSection: (name: string) => boolean;
  /** Whether the viewer holds the capability. */
  readonly can: (cap: string) => boolean;
}

const pathPattern = /^\.\.\/sections\/([^/]+)\/routes\.tsx?$/;

/**
 * Checks the modules import.meta.glob found and returns their sections, sorted by name. A module
 * without a `section` export, or whose name differs from its folder, is an error: a section the
 * server names would otherwise go missing silently.
 */
export function discoverSections(modules: Record<string, unknown>): Section[] {
  const found: Section[] = [];
  for (const [path, mod] of Object.entries(modules)) {
    const folder = pathPattern.exec(path)?.[1];
    if (folder === undefined) {
      throw new Error(`Unexpected section module path: ${path}`);
    }
    const section = sectionOf(mod);
    const name = section?.name;
    if (section === undefined || name !== folder) {
      throw new Error(`sections/${folder}/routes: name ${JSON.stringify(name)}, want "${folder}"`);
    }
    if (found.some((s) => s.name === name)) {
      throw new Error(`sections/${folder}: both routes.ts and routes.tsx`);
    }
    if (section.routes !== undefined && !Array.isArray(section.routes)) {
      throw new Error(`sections/${folder}/routes: routes is not an array`);
    }
    if (section.memberPanels !== undefined && !Array.isArray(section.memberPanels)) {
      throw new Error(`sections/${folder}/routes: memberPanels is not an array`);
    }
    found.push(section);
  }
  return found.sort((a, b) => a.name.localeCompare(b.name));
}

function sectionOf(mod: unknown): Section | undefined {
  if (typeof mod !== "object" || mod === null || !("section" in mod)) {
    return undefined;
  }
  const { section } = mod;
  if (typeof section !== "object" || section === null || !("name" in section)) {
    return undefined;
  }
  return typeof section.name === "string" ? (section as Section) : undefined;
}

/** The sections built into this bundle. */
export const sections: readonly Section[] = discoverSections(
  import.meta.glob("../sections/*/routes.{ts,tsx}", { eager: true }),
);

/** The bundle's sections, given to the shell (a test passes its own). */
export const SectionsContext = createContext<readonly Section[]>([]);

/** The sections the viewer may open, in the server's order: those whose capability they hold. */
export function visibleSections(me: Me): DashboardSection[] {
  return me.sections.filter((s) => me.caps.includes(s.cap));
}

/** Whether the viewer may open the pages of `section`, one of their visible ones. */
export function opens(me: Me, section: Section): boolean {
  return section.cap === undefined || me.caps.includes(section.cap);
}
