import { MessageSquareReply } from "lucide-react";
import type { Section } from "@/app/sections";
import { ImportPage } from "./import";
import { RulesPage } from "./list";
import { capImport } from "./model";
import { NewRulePage, RulePage } from "./rule";
import { SettingsTab } from "./settings-tab";

/** Auto responses: the rules, one rule and the import, for all staff; changes need autoresp.manage,
 * the import autoresp.import. The feature has no settings of its own. */
export const section: Section = {
  name: "autoresp",
  icon: MessageSquareReply,
  tabs: [
    { path: "rules", label: "autoresp.rules", page: RulesPage },
    {
      path: "settings",
      label: "settings.tab",
      cap: "settings.view",
      page: SettingsTab,
      alone: true,
    },
    { path: "import", label: "autoresp.import", cap: capImport, page: ImportPage },
  ],
  routes: [
    { path: "new", element: <NewRulePage /> },
    { path: ":id", element: <RulePage /> },
  ],
};
