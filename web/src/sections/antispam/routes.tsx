import { ShieldAlert } from "lucide-react";
import type { Section } from "@/app/sections";
import { HitsPage } from "./hits";
import { MemberHits } from "./member";
import { capHits } from "./model";

/** Anti-spam: who posted in the honeypot and what the bot did, for whoever may see it. */
export const section: Section = {
  name: "antispam",
  cap: capHits,
  icon: ShieldAlert,
  tabs: [{ path: "hits", label: "antispam.hits", page: HitsPage }],
  memberPanels: [
    { id: "hits", title: "antispam.memberHits", order: 30, cap: capHits, component: MemberHits },
  ],
};
