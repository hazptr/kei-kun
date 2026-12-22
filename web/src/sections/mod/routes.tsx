import { Gavel } from "lucide-react";
import { Navigate, NavLink, useLocation } from "react-router";
import type { Section, SectionNavProps } from "@/app/sections";
import { t } from "@/app/strings";
import { SidebarMenuSub, SidebarMenuSubButton, SidebarMenuSubItem } from "@/components/ui/sidebar";
import { MemberActions } from "./actions";
import { CasePage } from "./case";
import { CasesPage } from "./cases";
import { MemberCases } from "./member";
import { capWarn } from "./model";

/** The Moderation section's entries under its own: Cases (Active comes with its page). */
function ModNav({ onNavigate }: SectionNavProps) {
  const { pathname } = useLocation();
  const to = "/m/mod/cases";
  return (
    <SidebarMenuSub>
      <SidebarMenuSubItem>
        <SidebarMenuSubButton asChild isActive={pathname === to || pathname.startsWith(`${to}/`)}>
          <NavLink to={to} onClick={onNavigate}>
            <span>{t("mod.cases")}</span>
          </NavLink>
        </SidebarMenuSubButton>
      </SidebarMenuSubItem>
    </SidebarMenuSub>
  );
}

/** The Moderation section (ADR 0013 §2): the case list and a case, for all staff; the member page's Cases
 * and Actions. */
export const section: Section = {
  name: "mod",
  icon: Gavel,
  nav: ModNav,
  memberPanels: [
    {
      id: "actions",
      title: "mod.actions",
      place: "actions",
      cap: capWarn,
      component: MemberActions,
    },
    { id: "cases", title: "member.cases", place: "main", order: 10, component: MemberCases },
  ],
  routes: [
    { index: true, element: <Navigate to="cases" replace /> },
    { path: "cases", element: <CasesPage /> },
    { path: "cases/:n", element: <CasePage /> },
  ],
};
