import { Ghost } from "lucide-react";
import type { Section } from "@/app/sections";
import { EntriesPage } from "./entries";

/** The Shadow log section: what features would have done, for whoever may see it. */
export const section: Section = {
  name: "shadowlog",
  icon: Ghost,
  routes: [{ index: true, element: <EntriesPage /> }],
};
