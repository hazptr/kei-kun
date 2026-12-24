import { Trophy } from "lucide-react";
import type { Section } from "@/app/sections";
import { CardsPage } from "./cards";
import { ImportPage } from "./import";
import { LeaderboardPage } from "./leaderboard";
import { MemberPanel } from "./member";
import { capCards, capImport, rewardSettings } from "./model";
import { RewardsPage } from "./rewards";

/**
 * Levels (ADR 0015 §11): the leaderboard and the role rewards, for all staff, changes for
 * levels.rewards; the cards' look for levels.cards; the Amari import for levels.import; the member
 * page's Levels panel, with Adjust XP for levels.xp and Resync roles for levels.rewards.
 */
export const section: Section = {
  name: "levels",
  icon: Trophy,
  tabs: [
    { path: "leaderboard", label: "levels.board", page: LeaderboardPage },
    {
      path: "rewards",
      label: "levels.rewards",
      search: "search.words.rewards",
      page: RewardsPage,
      settings: rewardSettings,
    },
    {
      path: "cards",
      label: "levels.cards",
      search: "search.words.cards",
      cap: capCards,
      page: CardsPage,
    },
    {
      path: "import",
      label: "levels.import",
      search: "search.words.levelsImport",
      cap: capImport,
      page: ImportPage,
    },
  ],
  memberPanels: [
    {
      id: "levels",
      title: "levels.member",
      place: "side",
      order: 50,
      running: true,
      component: MemberPanel,
    },
  ],
};
