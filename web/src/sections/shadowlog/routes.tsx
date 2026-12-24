import { Ghost } from "lucide-react";
import type { Section } from "@/app/sections";
import { EntriesPage, FeatureEntries } from "./entries";

/** The Shadow log section: what features would have done, for whoever may see it; of one feature on
 * its page. */
export const section: Section = {
  name: "shadowlog",
  icon: Ghost,
  featureTab: FeatureEntries,
  routes: [{ index: true, element: <EntriesPage /> }],
};
