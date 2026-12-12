import { SlidersHorizontal } from "lucide-react";
import type { Section } from "@/app/sections";
import { GroupPage, SettingsIndex, SettingsNav } from "./page";

/** The settings section: a page per group under /m/settings/<group>, listed in the navigation. */
export const section: Section = {
  name: "settings",
  icon: SlidersHorizontal,
  nav: SettingsNav,
  routes: [
    { index: true, element: <SettingsIndex /> },
    { path: ":group", element: <GroupPage /> },
  ],
};
