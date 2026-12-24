import { GitPullRequest } from "lucide-react";
import { Moved } from "@/app/moved";
import type { Section } from "@/app/sections";
import { FilingPage } from "./filing";
import { FilingTab } from "./filing-tab";
import { capFiling } from "./filings-model";
import { FixesPage } from "./fixes";
import { IssuesPage } from "./issues";
import { MemberFilings } from "./member";
import { filingGroup, filingPage } from "./model";

/** GitHub: what members filed; the account issues are filed as, its repositories, their forms and who
 * may file; and the closed issues channels asked about. */
export const section: Section = {
  name: "github",
  icon: GitPullRequest,
  tabs: [
    { path: "issues", label: "github.issues", cap: capFiling, page: IssuesPage },
    {
      path: "filing",
      label: "github.filing",
      page: FilingTab,
      alone: true,
      groups: [filingGroup],
    },
    { path: "fixes", label: "github.fixes", page: FixesPage },
  ],
  memberPanels: [
    {
      id: "filings",
      title: "github.memberIssues",
      order: 40,
      cap: capFiling,
      component: MemberFilings,
    },
  ],
  routes: [
    { path: "issues/:n", element: <FilingPage /> },
    // The page's address before it held the settings too.
    { path: "setup", element: <Moved to={filingPage} /> },
  ],
};
