import { ShieldAlert } from "lucide-react";
import { Navigate, NavLink, useLocation } from "react-router";
import type { Section, SectionNavProps } from "@/app/sections";
import { t } from "@/app/strings";
import { SidebarMenuSub, SidebarMenuSubButton, SidebarMenuSubItem } from "@/components/ui/sidebar";
import { HitsPage } from "./hits";
import { MemberHits } from "./member";
import { capHits, hitsPath } from "./model";

/** The Anti-spam section's entry under its own. */
function AntispamNav({ onNavigate }: SectionNavProps) {
  const { pathname } = useLocation();
  return (
    <SidebarMenuSub>
      <SidebarMenuSubItem>
        <SidebarMenuSubButton asChild isActive={pathname === hitsPath()}>
          <NavLink to={hitsPath()} onClick={onNavigate}>
            <span>{t("antispam.hits")}</span>
          </NavLink>
        </SidebarMenuSubButton>
      </SidebarMenuSubItem>
    </SidebarMenuSub>
  );
}

/** The Anti-spam section: who posted in the honeypot and what the bot did, for whoever may see it. */
export const section: Section = {
  name: "antispam",
  cap: capHits,
  icon: ShieldAlert,
  nav: AntispamNav,
  memberPanels: [
    { id: "hits", title: "antispam.memberHits", order: 30, cap: capHits, component: MemberHits },
  ],
  routes: [
    { index: true, element: <Navigate to="hits" replace /> },
    { path: "hits", element: <HitsPage /> },
  ],
};
