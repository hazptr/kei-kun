import { CircleAlert } from "lucide-react";
import { Component, type ReactNode, useState } from "react";
import { Outlet, type RouteObject, useRouteError } from "react-router";
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { AccessPage } from "./access";
import { CapUse } from "./access-model";
import { ApiError } from "./api";
import { AuditPage, BindingAudit, DashboardAudit } from "./audit";
import { FeatureIndex, FeaturePage } from "./feature-page";
import { hasSection, settingsTab, useFeaturePages } from "./features";
import { MemberPage } from "./member";
import { Moved } from "./moved";
import { OverviewPage } from "./overview";
import { type FeatureTab, opens, type Section } from "./sections";
import { AuthGate, useSession, useUnsaved } from "./session";
import { SectionUnavailable } from "./states";
import { t } from "./strings";

/**
 * Every route: the overview at /, the audit page at /audit, the member page at /members/<id>,
 * the Access page at /access, each bundled section under /m/<name>/ (paths it doesn't define are
 * Not found), a feature's with its tabs in its page (featureRoute), and an unavailable page for
 * /m/<anything else>. AuthGate is the root, so no page renders signed out.
 */
export function appRoutes(sections: readonly Section[]): RouteObject[] {
  return [
    {
      path: "/",
      element: <AuthGate />,
      errorElement: <RouteError />,
      children: [
        {
          errorElement: <RouteError />,
          children: [
            { index: true, element: <OverviewPage /> },
            {
              path: "audit",
              element: <AuditPage />,
              children: [
                { index: true, element: <DashboardAudit /> },
                { path: "binding", element: <BindingAudit /> },
                ...sections.flatMap((s): RouteObject[] =>
                  s.auditTab === undefined
                    ? []
                    : [
                        {
                          path: s.name,
                          element: <SectionGate section={s} />,
                          children: [{ index: true, element: <s.auditTab.component /> }],
                        },
                      ],
                ),
                { path: "*", element: <NotFound /> },
              ],
            },
            { path: "members/:id", element: <MemberPage /> },
            { path: "access", element: <CapGate cap={CapUse} page={<AccessPage />} /> },
            // Once the Features page: each mode is on its feature's page now.
            { path: "modules", element: <Moved to="/" /> },
            ...sections.map((s) =>
              s.tabs === undefined ? sectionRoute(s) : featureRoute(s, s.tabs, sections),
            ),
            { path: "m/:name/*", element: <SectionUnavailable /> },
            { path: "*", element: <NotFound /> },
          ],
        },
      ],
    },
  ];
}

function sectionRoute(section: Section): RouteObject {
  return {
    path: `m/${section.name}`,
    element: <SectionGate section={section} />,
    children: sectionChildren(section.routes ?? []),
  };
}

/** A feature's routes: its tabs and the other sections' for every feature in its page, and what the
 * tabs lead to (a tag, a case) without it. */
function featureRoute(
  section: Section,
  tabs: readonly FeatureTab[],
  sections: readonly Section[],
): RouteObject {
  const own = tabs.map((tab) => ({
    path: tab.path,
    element: <TabGate key={tab.path} section={section} tab={tab} />,
  }));
  const old = tabs.flatMap((tab) =>
    (tab.was ?? []).map((path) => ({
      path,
      element: <Moved to={`/m/${section.name}/${tab.path}`} />,
    })),
  );
  const shared = sections.flatMap((s) =>
    s.featureTab === undefined || own.some((tab) => tab.path === s.name)
      ? []
      : [{ path: s.name, element: <SharedTab section={section} of={s} tab={s.featureTab} /> }],
  );
  return {
    path: `m/${section.name}`,
    children: [
      {
        element: <FeaturePage section={section} />,
        children: [{ index: true, element: <FeatureIndex section={section} /> }, ...own, ...shared],
      },
      ...old,
      {
        element: <SectionGate section={section} />,
        children: [...(section.routes ?? []), { path: "*", element: <NotFound /> }],
      },
    ],
  };
}

/** The feature page the viewer has for a section. */
function usePage(section: Section) {
  return useFeaturePages().find((p) => p.section.name === section.name);
}

/** Whether a gated page shows: while the viewer may see it (`there`), and one that goes while it is open (a
 * restart turned the feature Off) until its unsaved changes are saved or discarded. */
function useStays(there: boolean): boolean {
  const [opened, setOpened] = useState(there);
  if (there && !opened) {
    setOpened(true);
  }
  const unsaved = useUnsaved(!there);
  return there || (opened && unsaved);
}

/** A feature's own tab, for whoever has it. */
function TabGate({ section, tab }: { readonly section: Section; readonly tab: FeatureTab }) {
  const page = usePage(section);
  const there = page?.tabs.some((x) => x.path === tab.path) === true;
  return useStays(there) ? <tab.page /> : <Unavailable section={section} heading="h2" />;
}

/** In place of a feature's page the viewer can't open: while the feature is Off or down, what is
 * there of it, its settings (FeatureIndex); else that it is unavailable. */
function Unavailable({
  section,
  heading = "h1",
}: {
  readonly section: Section;
  readonly heading?: "h1" | "h2";
}) {
  const { me } = useSession();
  const page = usePage(section);
  return page !== undefined && !hasSection(me, section.name) ? (
    <Moved to={`/m/${section.name}`} />
  ) : (
    <SectionUnavailable heading={heading} />
  );
}

/** The tab another section gives every feature: the settings, the shadow log. */
function SharedTab({
  section,
  of,
  tab: Tab,
}: {
  readonly section: Section;
  readonly of: Section;
  readonly tab: NonNullable<Section["featureTab"]>;
}) {
  const { me } = useSession();
  const page = usePage(section);
  if (
    page === undefined ||
    !hasSection(me, of.name) ||
    (of.name === settingsTab && page.feature.group === "")
  ) {
    return <SectionUnavailable heading="h2" />;
  }
  return <Tab feature={page.feature} section={section} />;
}

/** A section's routes, with Not found for its paths it doesn't define (its index included). */
function sectionChildren(routes: RouteObject[]): RouteObject[] {
  const notFound = { element: <NotFound /> };
  const index: RouteObject[] = routes.some((r) => r.index === true)
    ? []
    : [{ index: true, ...notFound }];
  return [...routes, ...index, { path: "*", ...notFound }];
}

/** A page of the dashboard's own that needs a capability: Section unavailable without it. */
function CapGate({ cap, page }: { readonly cap: string; readonly page: ReactNode }) {
  const { me } = useSession();
  return me.caps.includes(cap) ? page : <SectionUnavailable />;
}

/** A bundled section opens only when /api/me lists it for this viewer, who holds what its pages need. */
function SectionGate({ section }: { readonly section: Section }) {
  const { me } = useSession();
  const stays = useStays(hasSection(me, section.name) && opens(me, section));
  return stays ? <Outlet /> : <Unavailable section={section} />;
}

function NotFound() {
  return <h1 className="font-semibold text-2xl">{t("state.notFound")}</h1>;
}

/** "Error." with the request ID when the failure has one; an exception's own text never shows. */
function genericError(err: unknown): string {
  return err instanceof ApiError && err.requestId !== undefined
    ? t("error.genericWithId", { requestId: err.requestId })
    : t("error.generic");
}

function ErrorPanel({ error }: { readonly error: unknown }) {
  return (
    <div className="mx-auto max-w-xl p-4">
      <Alert variant="destructive">
        <CircleAlert aria-hidden />
        <AlertTitle>{t("state.error")}</AlertTitle>
        <AlertDescription>{genericError(error)}</AlertDescription>
        <AlertAction>
          <Button variant="outline" size="sm" onClick={() => window.location.reload()}>
            {t("state.reload")}
          </Button>
        </AlertAction>
      </Alert>
    </div>
  );
}

/** The router's error boundary: a page (or the shell) threw while rendering. */
function RouteError() {
  return <ErrorPanel error={useRouteError()} />;
}

interface BoundaryState {
  readonly error: unknown;
  readonly failed: boolean;
}

/** The outermost error boundary, above the providers and the router. */
export class AppErrorBoundary extends Component<{ readonly children: ReactNode }, BoundaryState> {
  override state: BoundaryState = { error: undefined, failed: false };

  static getDerivedStateFromError(error: unknown): BoundaryState {
    return { error, failed: true };
  }

  override render() {
    return this.state.failed ? <ErrorPanel error={this.state.error} /> : this.props.children;
  }
}
