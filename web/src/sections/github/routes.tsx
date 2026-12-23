import { GitPullRequest } from "lucide-react";
import { Navigate, NavLink, useLocation } from "react-router";
import type { Section, SectionNavProps } from "@/app/sections";
import { useSession } from "@/app/session";
import { t } from "@/app/strings";
import { SidebarMenuSub, SidebarMenuSubButton, SidebarMenuSubItem } from "@/components/ui/sidebar";
import { FilingPage } from "./filing";
import { capFiling } from "./filings-model";
import { FixesPage } from "./fixes";
import { IssuesPage } from "./issues";
import { MemberFilings } from "./member";
import { SetupPage } from "./setup";

const entries = [
  { to: "/m/github/issues", label: "github.issues", cap: capFiling },
  { to: "/m/github/setup", label: "github.setup", cap: "" },
  { to: "/m/github/fixes", label: "github.fixes", cap: "" },
] as const;

/** The GitHub section's entries under its own. */
function GitHubNav({ onNavigate }: SectionNavProps) {
  const { pathname } = useLocation();
  const { caps } = useSession().me;
  return (
    <SidebarMenuSub>
      {entries
        .filter((e) => e.cap === "" || caps.includes(e.cap))
        .map(({ to, label }) => (
          <SidebarMenuSubItem key={to}>
            <SidebarMenuSubButton
              asChild
              isActive={pathname === to || pathname.startsWith(`${to}/`)}
            >
              <NavLink to={to} onClick={onNavigate}>
                <span>{t(label)}</span>
              </NavLink>
            </SidebarMenuSubButton>
          </SidebarMenuSubItem>
        ))}
    </SidebarMenuSub>
  );
}

/** Opens on the issues, for whoever may see them. */
function GitHubIndex() {
  const { caps } = useSession().me;
  return <Navigate to={caps.includes(capFiling) ? "issues" : "setup"} replace />;
}

/** The GitHub section: what members filed; the account issues are filed as, its repositories and
 * their forms; and the closed issues channels asked about. */
export const section: Section = {
  name: "github",
  icon: GitPullRequest,
  nav: GitHubNav,
  memberPanels: [
    {
      id: "filings",
      title: "github.memberIssues",
      order: 40,
      cap: capFiling,
      component: MemberFilings,
    },
  ],
  routes: [
    { index: true, element: <GitHubIndex /> },
    { path: "issues", element: <IssuesPage /> },
    { path: "issues/:n", element: <FilingPage /> },
    { path: "setup", element: <SetupPage /> },
    { path: "fixes", element: <FixesPage /> },
  ],
};
