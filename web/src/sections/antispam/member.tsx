import { Link } from "react-router";
import type { Hit, Hits } from "@/api/gen/antispam";
import { ListState, When } from "@/app/list";
import { useList } from "@/app/list-data";
import { usePagePeople } from "@/app/people";
import { sessionPollMs } from "@/app/query";
import type { MemberPanelProps } from "@/app/sections";
import { t } from "@/app/strings";
import { Button } from "@/components/ui/button";
import { HitApp, HitBadges, HitCase, HitError, HitMessage } from "./hits";
import { hitList, hitsPath, noFilters } from "./model";

/** How many of the member's hits the panel shows. */
const panelHits = 5;

/** The member page's honeypot hits: the member's latest, whole. */
export function MemberHits({ userId, hasSection }: MemberPanelProps) {
  const list = useList<Hit, Hits>({
    ...hitList({ ...noFilters, member: userId }, panelHits),
    every: sessionPollMs,
  });
  const people = usePagePeople(list.pages);
  return (
    <div className="flex min-w-0 flex-col gap-3">
      <ListState list={list} latest>
        {(items) => (
          <ul className="divide-y rounded-lg border">
            {items.map((h) => (
              <li key={h.id} className="flex min-w-0 flex-col gap-1 px-4 py-2.5">
                <div className="flex flex-wrap items-center gap-2">
                  <HitBadges hit={h} />
                  <HitCase hit={h} linked={hasSection("mod")} />
                  <span className="ml-auto">
                    <When at={h.at} />
                  </span>
                </div>
                <HitApp hit={h} app={people[h.appId ?? ""]} />
                <HitError hit={h} />
                <HitMessage hit={h} />
              </li>
            ))}
          </ul>
        )}
      </ListState>
      <Button variant="outline" size="sm" asChild className="self-start">
        <Link to={hitsPath({ member: userId })}>{t("antispam.allHits")}</Link>
      </Button>
    </div>
  );
}
