import type { Section } from "@/app/sections";
import { GeneralPage } from "./general";
import { SettingsHistory } from "./history";
import { SettingsTab } from "./settings-tab";

/** The settings section: every feature's Settings tab, and General under /m/settings/<group>. */
export const section: Section = {
  name: "settings",
  featureTab: SettingsTab,
  auditTab: { title: "settings.historyTitle", component: SettingsHistory },
  routes: [
    { index: true, element: <GeneralPage /> },
    { path: ":group", element: <GeneralPage /> },
  ],
};
