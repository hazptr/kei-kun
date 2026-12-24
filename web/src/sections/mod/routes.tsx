import { Gavel } from "lucide-react";
import type { Section } from "@/app/sections";
import { MemberActions } from "./actions";
import { ActivePage } from "./active";
import { MemberActive } from "./active-people";
import { CasePage } from "./case";
import { CasesPage } from "./cases";
import { ChannelsPage } from "./channels";
import { MemberCases } from "./member";

/** Moderation (ADR 0013 §2): the case list, a case, what is active and the channels, for
 * all staff; the member page's Active, Cases and Actions. */
export const section: Section = {
  name: "mod",
  icon: Gavel,
  tabs: [
    { path: "cases", label: "mod.cases", search: "search.words.cases", page: CasesPage },
    { path: "active", label: "mod.active", page: ActivePage },
    { path: "channels", label: "mod.channels", page: ChannelsPage },
  ],
  memberPanels: [
    {
      id: "actions",
      title: "mod.actions",
      place: "actions",
      component: MemberActions,
    },
    { id: "active", title: "mod.active", place: "main", order: 5, component: MemberActive },
    { id: "cases", title: "member.cases", place: "main", order: 10, component: MemberCases },
  ],
  routes: [{ path: "cases/:n", element: <CasePage /> }],
};
