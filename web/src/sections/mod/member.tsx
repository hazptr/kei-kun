import { useQuery } from "@tanstack/react-query";
import { Link } from "react-router";
import type { Cases } from "@/api/gen/mod";
import { useApi } from "@/app/api";
import { ListError, When } from "@/app/list";
import { usePeopleCache } from "@/app/people";
import type { MemberPanelProps } from "@/app/sections";
import { Loading } from "@/app/states";
import { t } from "@/app/strings";
import { Button } from "@/components/ui/button";
import { ActionBadge, CaseLink } from "./cases";
import { casesPath, casesQuery, noFilters } from "./model";

// The Moderation section's panel on the member page (ADR 0013 §8): the person's latest cases.

/** How many of the person's cases the panel shows. */
const panelCases = 10;

/** The person's latest cases, newest first, and All cases (the list filtered by them). */
export function MemberCases({ userId }: MemberPanelProps) {
  const api = useApi();
  const path = `${casesQuery({ ...noFilters, members: [userId] })}&limit=${panelCases}`;
  const query = useQuery({
    queryKey: ["mod", "cases", path],
    queryFn: ({ signal }) => api.get<Cases>(path, signal),
  });
  usePeopleCache(query.data?.people ?? noPeople);
  const data = query.data;
  if (data === undefined) {
    return query.isError ? (
      <ListError error={query.error} onRetry={() => void query.refetch()} />
    ) : (
      <Loading />
    );
  }
  return (
    <div className="flex flex-col gap-3">
      {data.items.length === 0 ? (
        <p className="py-4 text-center text-muted-foreground text-sm">{t("list.noResults")}</p>
      ) : (
        <ul className="divide-y rounded-lg border">
          {data.items.map((c) => (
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
                  c.reason
                )}
              </p>
            </li>
          ))}
        </ul>
      )}
      <Button variant="outline" size="sm" asChild className="self-start">
        <Link to={casesPath({ members: [userId] })}>{t("member.allCases")}</Link>
      </Button>
    </div>
  );
}

const noPeople = {};
