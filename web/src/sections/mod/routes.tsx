import { Gavel } from "lucide-react";
import { Navigate, NavLink, useLocation } from "react-router";
import type { Section, SectionNavProps } from "@/app/sections";
import { t } from "@/app/strings";
import { SidebarMenuSub, SidebarMenuSubButton, SidebarMenuSubItem } from "@/components/ui/sidebar";
import { MemberActions } from "./actions";
import { ActivePage } from "./active";
import { MemberActive } from "./active-people";
import { CasePage } from "./case";
import { CasesPage } from "./cases";
import { ChannelsPage } from "./channels";
import { MemberCases } from "./member";

const entries = [
  { to: "/m/mod/cases", label: "mod.cases" },
  { to: "/m/mod/active", label: "mod.active" },
  { to: "/m/mod/channels", label: "mod.channels" },
] as const;

/** The Moderation section's entries under its own. */
function ModNav({ onNavigate }: SectionNavProps) {
  const { pathname } = useLocation();
  return (
    <SidebarMenuSub>
      {entries.map(({ to, label }) => (
        <SidebarMenuSubItem key={to}>
          <SidebarMenuSubButton asChild isActive={pathname === to || pathname.startsWith(`${to}/`)}>
            <NavLink to={to} onClick={onNavigate}>
              <span>{t(label)}</span>
            </NavLink>
          </SidebarMenuSubButton>
        </SidebarMenuSubItem>
      ))}
    </SidebarMenuSub>
  );
}

/** The Moderation section (ADR 0013 §2): the case list, a case, what is active and the channels, for
 * all staff; the member page's Active, Cases and Actions. */
export const section: Section = {
  name: "mod",
  icon: Gavel,
  nav: ModNav,
  memberPanels: [
    {
      id: "actions",
      title: "mod.actions",
      place: "actions",
      component: MemberActions,
    },
    { id: "active", title: "mod.active", place: "main", order: 5, component: MemberActive },
    { id: "cases", title: "member.cases", place: "main", order: 10, component: MemberCases },
  ],
  routes: [
    { index: true, element: <Navigate to="cases" replace /> },
    { path: "cases", element: <CasesPage /> },
    { path: "cases/:n", element: <CasePage /> },
    { path: "active", element: <ActivePage /> },
    { path: "channels", element: <ChannelsPage /> },
  ],
};
