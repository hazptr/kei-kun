import { Link } from "react-router";
import type { Entry, Filings } from "@/api/gen/filing";
import { ListState, When } from "@/app/list";
import { useList } from "@/app/list-data";
import { sessionPollMs } from "@/app/query";
import type { MemberPanelProps } from "@/app/sections";
import { t } from "@/app/strings";
import { Button } from "@/components/ui/button";
import { BlockControl } from "./block";
import { filingList, issuesPath, noFilters } from "./filings-model";
import { FilingBadges, FilingLink } from "./issues";

/** How many of the member's filings the panel shows. */
const panelFilings = 10;

/** The member page's GitHub issues: the member's latest filings, and whether they may file. */
export function MemberFilings({ userId }: MemberPanelProps) {
  const list = useList<Entry, Filings>({
    ...filingList({ ...noFilters, member: userId }, panelFilings),
    every: sessionPollMs,
  });
  return (
    <div className="flex min-w-0 flex-col gap-3">
      <BlockControl userId={userId} />
      <ListState list={list} latest>
        {(items) => (
          <ul className="divide-y rounded-lg border">
            {items.map((f) => (
              <li
                key={f.number}
                className="relative flex min-w-0 flex-col gap-1 px-4 py-2.5 hover:bg-muted/40"
              >
                <div className="flex items-center gap-2">
                  <FilingLink n={f.number} card />
                  <FilingBadges filing={f} />
                  <span className="ml-auto">
                    <When at={f.submittedAt} />
                  </span>
                </div>
                <p className="truncate text-sm">{f.title}</p>
              </li>
            ))}
          </ul>
        )}
      </ListState>
      <Button variant="outline" size="sm" asChild className="self-start">
        <Link to={issuesPath({ member: userId })}>{t("github.allIssues")}</Link>
      </Button>
    </div>
  );
}
