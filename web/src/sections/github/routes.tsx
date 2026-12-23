import { GitPullRequest } from "lucide-react";
import { Navigate, NavLink, useLocation } from "react-router";
import type { Section, SectionNavProps } from "@/app/sections";
import { t } from "@/app/strings";
import { SidebarMenuSub, SidebarMenuSubButton, SidebarMenuSubItem } from "@/components/ui/sidebar";
import { FixesPage } from "./fixes";
import { SetupPage } from "./setup";

const entries = [
  { to: "/m/github/setup", label: "github.setup" },
  { to: "/m/github/fixes", label: "github.fixes" },
] as const;

/** The GitHub section's entries under its own. */
function GitHubNav({ onNavigate }: SectionNavProps) {
  const { pathname } = useLocation();
  return (
    <SidebarMenuSub>
      {entries.map(({ to, label }) => (
        <SidebarMenuSubItem key={to}>
          <SidebarMenuSubButton asChild isActive={pathname === to}>
            <NavLink to={to} onClick={onNavigate}>
              <span>{t(label)}</span>
            </NavLink>
          </SidebarMenuSubButton>
        </SidebarMenuSubItem>
      ))}
    </SidebarMenuSub>
  );
}

/** The GitHub section: the account issues are filed as, its repositories and their forms; and the
 * closed issues channels asked about. */
export const section: Section = {
  name: "github",
  icon: GitPullRequest,
  nav: GitHubNav,
  routes: [
    { index: true, element: <Navigate to="setup" replace /> },
    { path: "setup", element: <SetupPage /> },
    { path: "fixes", element: <FixesPage /> },
  ],
};
