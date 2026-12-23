import { SlidersHorizontal } from "lucide-react";
import type { Section } from "@/app/sections";
import { SettingsHistory } from "./history";
import { GroupPage, SettingsIndex, SettingsNav } from "./page";

/** The settings section: a page per group under /m/settings/<group>, listed in the navigation. */
export const section: Section = {
  name: "settings",
  icon: SlidersHorizontal,
  nav: SettingsNav,
  auditTab: { title: "settings.historyTitle", component: SettingsHistory },
  routes: [
    { index: true, element: <SettingsIndex /> },
    { path: ":group", element: <GroupPage /> },
  ],
};
