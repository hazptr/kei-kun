import { Trophy } from "lucide-react";
import { Navigate, NavLink, useLocation } from "react-router";
import type { Section, SectionNavProps } from "@/app/sections";
import { useSession } from "@/app/session";
import { t } from "@/app/strings";
import { SidebarMenuSub, SidebarMenuSubButton, SidebarMenuSubItem } from "@/components/ui/sidebar";
import { CardsPage } from "./cards";
import { ImportPage } from "./import";
import { LeaderboardPage } from "./leaderboard";
import { MemberPanel } from "./member";
import { boardPage, capCards, capImport, cardsPage, importPage, rewardsPage } from "./model";
import { RewardsPage } from "./rewards";

/**
 * The Levels section's entries under its own: Leaderboard, Rewards, Cards for levels.cards, and
 * Import for levels.import.
 */
function LevelsNav({ onNavigate }: SectionNavProps) {
  const { pathname } = useLocation();
  const { me } = useSession();
  return (
    <SidebarMenuSub>
      <SidebarMenuSubItem>
        <SidebarMenuSubButton asChild isActive={pathname === boardPage}>
          <NavLink to={boardPage} onClick={onNavigate}>
            <span>{t("levels.board")}</span>
          </NavLink>
        </SidebarMenuSubButton>
      </SidebarMenuSubItem>
      <SidebarMenuSubItem>
        <SidebarMenuSubButton asChild isActive={pathname === rewardsPage}>
          <NavLink to={rewardsPage} onClick={onNavigate}>
            <span>{t("levels.rewards")}</span>
          </NavLink>
        </SidebarMenuSubButton>
      </SidebarMenuSubItem>
      {me.caps.includes(capCards) && (
        <SidebarMenuSubItem>
          <SidebarMenuSubButton asChild isActive={pathname === cardsPage}>
            <NavLink to={cardsPage} onClick={onNavigate}>
              <span>{t("levels.cards")}</span>
            </NavLink>
          </SidebarMenuSubButton>
        </SidebarMenuSubItem>
      )}
      {me.caps.includes(capImport) && (
        <SidebarMenuSubItem>
          <SidebarMenuSubButton asChild isActive={pathname === importPage}>
            <NavLink to={importPage} onClick={onNavigate}>
              <span>{t("levels.import")}</span>
            </NavLink>
          </SidebarMenuSubButton>
        </SidebarMenuSubItem>
      )}
    </SidebarMenuSub>
  );
}

/**
 * The Levels section (ADR 0015 §11): the leaderboard, for all staff; the role rewards, for all staff; changes for levels.rewards;
 * the cards' look for levels.cards; the Amari import for levels.import;
 * the member page's Levels panel, with Adjust XP for levels.xp and Resync roles for levels.rewards.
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
      component: MemberPanel,
    },
  ],
  routes: [
    { index: true, element: <Navigate to="leaderboard" replace /> },
    { path: "leaderboard", element: <LeaderboardPage /> },
    { path: "rewards", element: <RewardsPage /> },
    { path: "cards", element: <CardsPage /> },
    { path: "import", element: <ImportPage /> },
  ],
};
