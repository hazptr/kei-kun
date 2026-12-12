import type { LucideIcon } from "lucide-react";
import { type ComponentType, createContext } from "react";
import type { RouteObject } from "react-router";
import type { Section as DashboardSection, Me } from "@/api/gen/dashboard";

/**
 * A dashboard section: one provider's pages under /m/<name>/ (ADR 0006 §2). Each section is a
 * folder src/sections/<name>/ whose routes.ts (or routes.tsx) exports `section`; the shell finds
 * them by glob, so adding a section edits no shell file.
 */
export interface Section {
  /** The provider's Name(): [a-z0-9-], equal to the folder name. */
  readonly name: string;
  /** The section's pages, relative to /m/<name>/. */
  readonly routes?: RouteObject[];
  /** The navigation entry's icon. */
  readonly icon?: LucideIcon;
  /** Entries under the section's own (its pages from the API), rendered in its menu item. */
  readonly nav?: ComponentType<SectionNavProps>;
}

/** What the shell gives a section's nav entries. */
export interface SectionNavProps {
  /** Called when an entry is followed: closes the phone's navigation sheet. */
  readonly onNavigate: () => void;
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

/** The sections the viewer may open, in the server's order: admin-only ones only for an Admin. */
export function visibleSections(me: Me): DashboardSection[] {
  return me.sections.filter((s) => !s.adminOnly || me.user.admin);
}
