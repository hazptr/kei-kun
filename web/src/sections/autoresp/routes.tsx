import { MessageSquareReply } from "lucide-react";
import type { Section } from "@/app/sections";
import { RulesPage } from "./list";
import { NewRulePage, RulePage } from "./rule";

/** The Auto responses section: the rules and one rule, for all staff; changes need
 * autoresp.manage. */
export const section: Section = {
  name: "autoresp",
  icon: MessageSquareReply,
  routes: [
    { index: true, element: <RulesPage /> },
    { path: "new", element: <NewRulePage /> },
    { path: ":id", element: <RulePage /> },
  ],
};
