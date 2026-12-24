import { Link } from "react-router";
import type { CaseRow, Cases } from "@/api/gen/mod";
import { ListState, When } from "@/app/list";
import { useList } from "@/app/list-data";
import { usePagePeople } from "@/app/people";
import type { MemberPanelProps } from "@/app/sections";
import { t } from "@/app/strings";
import { Button } from "@/components/ui/button";
import { ActionBadge, CaseLink } from "./cases";
import { caseList, casesPath, casesQuery, noFilters } from "./model";
import { ReasonText } from "./reason";

// The Moderation section's panel on the member page (ADR 0013 §8): the person's latest cases.

/** How many of the person's cases the panel shows. */
const panelCases = 10;

/** The person's latest cases, newest first, and All cases (the list filtered by them). */
export function MemberCases({ userId }: MemberPanelProps) {
  const path = `${casesQuery({ ...noFilters, members: [userId] })}&limit=${panelCases}`;
  const list = useList<CaseRow, Cases>(caseList(path));
  usePagePeople(list.pages);
  return (
    <div className="flex flex-col gap-3">
      <ListState list={list} latest>
        {(items) => (
          <ul className="divide-y rounded-lg border">
            {items.map((c) => (
              <li
                key={c.number}
                className="relative flex flex-col gap-1 px-4 py-2.5 hover:bg-muted/40"
              >
                <div className="flex items-center gap-2">
                  <CaseLink n={c.number} search="" card />
                  <ActionBadge action={c.action} />
                  <span className="ml-auto">
                    <When at={c.createdAt} />
                  </span>
                </div>
                <p className="truncate text-sm">
                  {c.reason === "" ? (
                    <span className="text-muted-foreground">{t("mod.noReason")}</span>
                  ) : (
                    <ReasonText text={c.reason} />
                  )}
                </p>
              </li>
            ))}
          </ul>
        )}
      </ListState>
      <Button variant="outline" size="sm" asChild className="self-start">
        <Link to={casesPath({ members: [userId] })}>{t("member.allCases")}</Link>
      </Button>
    </div>
  );
}
