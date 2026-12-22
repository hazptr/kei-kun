import { MessageSquareReply } from "lucide-react";
import type { Section } from "@/app/sections";
import { ImportPage } from "./import";
import { RulesPage } from "./list";
import { NewRulePage, RulePage } from "./rule";

/** The Auto responses section: the rules, one rule and the import, for all staff; changes need
 * autoresp.manage, the import autoresp.import. */
export const section: Section = {
  name: "autoresp",
  icon: MessageSquareReply,
  routes: [
    { index: true, element: <RulesPage /> },
    { path: "new", element: <NewRulePage /> },
    { path: "import", element: <ImportPage /> },
    { path: ":id", element: <RulePage /> },
  ],
};
