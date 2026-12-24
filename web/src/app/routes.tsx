import { CircleAlert } from "lucide-react";
import { Component, type ReactNode } from "react";
import { Navigate, Outlet, type RouteObject, useRouteError } from "react-router";
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { AccessPage } from "./access";
import { CapUse } from "./access-model";
import { ApiError } from "./api";
import { AuditPage, BindingAudit, DashboardAudit } from "./audit";
import { MemberPage } from "./member";
import { OverviewPage } from "./overview";
import { opens, type Section, visibleSections } from "./sections";
import { AuthGate, useSession } from "./session";
import { t } from "./strings";

/**
 * Every route: the overview at /, the audit page at /audit, the member page at /members/<id>,
 * the Access page at /access, /modules (the Features page, in the settings section), each
 * bundled section under /m/<name>/ behind SectionGate (paths it doesn't define are Not found),
 * and an unavailable page for /m/<anything else>. AuthGate is the root, so no page renders signed
 * out.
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
            // The Features page (ADR 0020 §5) is the settings section's page of the modules group.
            { path: "modules", element: <Navigate to="/m/settings/modules" replace /> },
            ...sections.map(
              (s): RouteObject => ({
                path: `m/${s.name}`,
                element: <SectionGate section={s} />,
                children: sectionChildren(s.routes ?? []),
              }),
            ),
            { path: "m/:name/*", element: <SectionUnavailable /> },
            { path: "*", element: <NotFound /> },
          ],
        },
      ],
    },
  ];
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
  if (!visibleSections(me).some((s) => s.name === section.name) || !opens(me, section)) {
    return <SectionUnavailable />;
  }
  return <Outlet />;
}

function SectionUnavailable() {
  return <h1 className="font-semibold text-2xl">{t("state.sectionUnavailable")}</h1>;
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
