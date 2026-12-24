import { ChevronLeft, ChevronRight, TriangleAlert } from "lucide-react";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { Link, Navigate, NavLink, Outlet, useLocation } from "react-router";
import type { Feature, HealthProblem } from "@/api/gen/dashboard";
import { cn } from "@/lib/utils";
import {
  hasSection,
  modeOff,
  modeShadow,
  type FeaturePage as Page,
  settingsTab,
  shadowLogTab,
  useFeaturePages,
  useSettingsPage,
} from "./features";
import { ModeState, ModeSwitch, RestartNotice, useFeatureModule } from "./modes";
import type { Section } from "./sections";
import { useSession } from "./session";
import { SectionUnavailable } from "./states";
import { t } from "./strings";

// A feature's page (ADR 0032 §1): its name and mode, what waits for a restart, what it still needs
// and its tabs, over the open one.

/** The path of a feature's tab. */
const tabPath = (feature: Feature, tab: string) => `/m/${feature.name}/${tab}`;

/** The page of the feature `section` is for; unavailable for who can open nothing of it. */
export function FeaturePage({ section }: { readonly section: Section }) {
  const page = useFeaturePages().find((p) => p.section.name === section.name);
  return page === undefined ? <SectionUnavailable /> : <PageOf page={page} />;
}

function PageOf({ page: { feature, section, tabs } }: { readonly page: Page }) {
  const { me } = useSession();
  const { pathname } = useLocation();
  const module = useFeatureModule(feature.name);
  const mode = module?.running ?? feature.mode;
  const Icon = section.icon;
  const shadowLog = tabPath(feature, shadowLogTab);
  const links = tabs.map((x) => ({ to: tabPath(feature, x.path), label: t(x.label) }));
  const logged = mode === modeShadow || (module?.silent.length ?? 0) > 0;
  // It stays while it is open: switching the feature On from it must not take the page away.
  if ((logged || pathname === shadowLog) && hasSection(me, shadowLogTab)) {
    links.splice(Math.min(2, links.length), 0, { to: shadowLog, label: t("shadowlog.title") });
  }
  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-5">
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-3">
        <h1 className="flex items-center gap-2.5 font-semibold text-2xl">
          {Icon !== undefined && (
            <Icon aria-hidden className="size-5 shrink-0 text-muted-foreground" />
          )}
          {feature.title}
        </h1>
        {module === undefined ? <ModeState mode={mode} /> : <ModeSwitch feature={module} />}
      </div>
      <RestartNotice />
      <Needs feature={feature} />
      {links.length > 1 && <TabBar label={feature.title} links={links} />}
      <div>
        <Outlet />
      </div>
    </div>
  );
}

/** The address of a feature without a tab: the first one the viewer has, its settings while it is
 * Off. The query stays: the old lists' links have one. */
export function FeatureIndex({ section }: { readonly section: Section }) {
  const { search, hash } = useLocation();
  const page = useFeaturePages().find((p) => p.section.name === section.name);
  const settings = page?.tabs.find((x) => x.path === settingsTab);
  const tab = (page?.feature.mode === modeOff ? settings : undefined) ?? page?.tabs[0];
  return tab === undefined ? null : <Navigate to={{ pathname: tab.path, search, hash }} replace />;
}

/** What a feature still needs, or that it only logs: each a line leading to where it changes. On its
 * settings the cards say what is missing themselves. */
function Needs({ feature }: { readonly feature: Feature }) {
  const { me } = useSession();
  const { pathname } = useLocation();
  const module = useFeatureModule(feature.name);
  const settings = useSettingsPage();
  const shadowLog = hasSection(me, shadowLogTab) ? tabPath(feature, shadowLogTab) : undefined;
  const needs: Need[] = [];
  if ((module?.running ?? feature.mode) === modeShadow) {
    needs.push({ text: t("modes.shadow"), to: shadowLog });
  }
  if (pathname !== tabPath(feature, settingsTab)) {
    needs.push(...problemNeeds(module?.problems ?? [], settings));
  }
  for (const s of module?.silent ?? []) {
    const [group = "", key = ""] = s.key.split(".");
    needs.push({ text: s.label, to: settings(group, key) });
  }
  return needs.length === 0 ? null : (
    <NeedList needs={needs} className="-my-1 max-md:-my-3 pointer-coarse:-my-3" />
  );
}

/** Something missing, and where it changes. */
export interface Need {
  readonly text: string;
  /** A page, or an address outside; undefined: nothing to open. */
  readonly to: string | undefined;
}

/** Health problems as needs, each once. */
export function problemNeeds(
  problems: readonly HealthProblem[],
  settings: (group: string, key: string) => string,
): Need[] {
  const needs = problems.map((p) => ({
    text: p.subject === null ? p.text : t("modes.about", { subject: p.subject.text, text: p.text }),
    to:
      p.fix === null
        ? undefined
        : p.fix.invite !== ""
          ? p.fix.invite
          : settings(p.fix.group, p.fix.key),
  }));
  return needs.filter((n, i) => needs.findIndex((x) => x.text === n.text && x.to === n.to) === i);
}

const needLink =
  "wrap-anywhere underline underline-offset-4 max-md:flex max-md:min-h-11 max-md:items-center pointer-coarse:flex pointer-coarse:min-h-11 pointer-coarse:items-center";

export function NeedList({
  needs,
  className,
}: {
  readonly needs: readonly Need[];
  readonly className?: string;
}) {
  return (
    <ul
      className={cn(
        "flex flex-col gap-1.5 text-sm max-md:has-[a]:gap-0 pointer-coarse:has-[a]:gap-0",
        className,
      )}
    >
      {needs.map((n) => (
        <li key={`${n.text} ${n.to}`} className="flex min-w-0 items-center gap-2">
          <TriangleAlert
            aria-hidden
            className="size-4 shrink-0 text-amber-700 dark:text-amber-400"
          />
          <NeedText need={n} />
        </li>
      ))}
    </ul>
  );
}

function NeedText({ need: { text, to } }: { readonly need: Need }): ReactNode {
  if (to === undefined) {
    return <span className="wrap-anywhere">{text}</span>;
  }
  return to.startsWith("/") ? (
    <Link to={to} className={needLink}>
      {text}
    </Link>
  ) : (
    <a href={to} target="_blank" rel="noopener noreferrer" className={needLink}>
      {text} <span className="sr-only">{t("link.newTab")}</span>
    </a>
  );
}

interface TabBarProps {
  readonly label: string;
  readonly links: readonly {
    readonly to: string;
    readonly label: string;
  }[];
}

/** The width of the arrow over a cut edge. */
const edge = 44;

/** Brings the open tab whole into the bar, clear of the arrows at its edges. */
function intoView(tab: HTMLElement | null) {
  const bar = tab?.parentElement;
  if (tab && bar) {
    const start = tab.offsetLeft - bar.scrollLeft;
    if (start < edge || start + tab.offsetWidth > bar.clientWidth - edge) {
      bar.scrollLeft = tab.offsetLeft - edge;
    }
  }
}

/** Tabs in a row, each a page of its own; where the row is cut, a fade and an arrow that moves it
 * on. */
export function TabBar({ label, links }: TabBarProps) {
  const { pathname } = useLocation();
  const bar = useRef<HTMLElement>(null);
  const [cut, setCut] = useState({ left: false, right: false });
  // biome-ignore lint/correctness/useExhaustiveDependencies: other tabs are another width
  useEffect(() => {
    const el = bar.current;
    if (el === null) {
      return;
    }
    const look = () => {
      const left = el.scrollLeft > 4;
      const right = el.scrollLeft + el.clientWidth < el.scrollWidth - 4;
      setCut((was) => (was.left === left && was.right === right ? was : { left, right }));
    };
    look();
    const size = new ResizeObserver(look);
    size.observe(el);
    el.addEventListener("scroll", look, { passive: true });
    return () => {
      size.disconnect();
      el.removeEventListener("scroll", look);
    };
  }, [links.length]);
  // Only when another tab opens or the tabs change: the bar is the viewer's to move in between.
  // biome-ignore lint/correctness/useExhaustiveDependencies: what brings it back into view
  useEffect(() => {
    intoView(bar.current?.querySelector<HTMLElement>('[aria-current="page"]') ?? null);
  }, [pathname, links.length]);
  const move = (by: number) => bar.current?.scrollBy({ left: by, behavior: "smooth" });
  return (
    <div className="relative -mx-4 md:mx-0">
      <nav
        ref={bar}
        aria-label={label}
        className="no-scrollbar flex gap-1 overflow-x-auto border-b px-4 md:px-0"
      >
        {links.map((x) => (
          <NavLink
            key={x.to}
            to={x.to}
            className={cn(
              "-mb-px flex min-h-10 shrink-0 items-center whitespace-nowrap border-b-2 px-2.5 font-medium text-sm outline-none focus-visible:ring-3 focus-visible:ring-ring/50 focus-visible:ring-inset max-md:min-h-12 md:px-3 pointer-coarse:min-h-12",
              pathname === x.to
                ? "border-foreground text-foreground"
                : "border-transparent text-muted-foreground hover:text-foreground",
            )}
          >
            {x.label}
          </NavLink>
        ))}
      </nav>
      {cut.left && (
        <Edge className="left-0 justify-start bg-linear-to-r pl-1" onClick={() => move(-160)}>
          <ChevronLeft className="size-5" />
        </Edge>
      )}
      {cut.right && (
        <Edge className="right-0 justify-end bg-linear-to-l pr-1" onClick={() => move(160)}>
          <ChevronRight className="size-5" />
        </Edge>
      )}
    </div>
  );
}

/** The arrow at a cut edge: for a finger or the mouse; the keyboard moves the bar with the focus. */
function Edge({
  className,
  onClick,
  children,
}: {
  readonly className: string;
  readonly onClick: () => void;
  readonly children: ReactNode;
}) {
  return (
    <button
      type="button"
      tabIndex={-1}
      aria-hidden
      onClick={onClick}
      className={cn(
        "absolute inset-y-0 flex w-11 items-center from-50% from-background to-transparent text-muted-foreground",
        className,
      )}
    >
      {children}
    </button>
  );
}
