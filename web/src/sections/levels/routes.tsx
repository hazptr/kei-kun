import { Trophy } from "lucide-react";
import { Navigate, NavLink, useLocation } from "react-router";
import type { Section, SectionNavProps } from "@/app/sections";
import { t } from "@/app/strings";
import { SidebarMenuSub, SidebarMenuSubButton, SidebarMenuSubItem } from "@/components/ui/sidebar";
import { capRewards, rewardsPage } from "./model";
import { MemberLevels } from "./resync";
import { RewardsPage } from "./rewards";

/** The Levels section's entries under its own: Rewards (Leaderboard comes with its page). */
function LevelsNav({ onNavigate }: SectionNavProps) {
  const { pathname } = useLocation();
  return (
    <SidebarMenuSub>
      <SidebarMenuSubItem>
        <SidebarMenuSubButton asChild isActive={pathname === rewardsPage}>
          <NavLink to={rewardsPage} onClick={onNavigate}>
            <span>{t("levels.rewards")}</span>
          </NavLink>
        </SidebarMenuSubButton>
      </SidebarMenuSubItem>
    </SidebarMenuSub>
  );
}

/**
 * The Levels section (ADR 0015 §11): the role rewards, for all staff; changes for levels.rewards;
 * the member page's Levels panel (Resync roles) for levels.rewards.
 */
export const section: Section = {
  name: "levels",
  icon: Trophy,
  nav: LevelsNav,
  memberPanels: [
    {
      id: "levels",
      title: "levels.member",
      place: "side",
      order: 50,
      cap: capRewards,
      component: MemberLevels,
    },
  ],
  routes: [
    { index: true, element: <Navigate to="rewards" replace /> },
    { path: "rewards", element: <RewardsPage /> },
  ],
};
