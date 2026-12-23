import { useMemo } from "react";
import { useSearchParams } from "react-router";
import type { BoardRow, Leaderboard } from "@/api/gen/levels";
import { ListState } from "@/app/list";
import { useSortedList } from "@/app/list-data";
import { memberPath, type People, PersonName, usePagePeople } from "@/app/people";
import { SearchBox, searchOf, searchParams } from "@/app/search";
import { t } from "@/app/strings";
import { boardKey, boardQuery } from "./model";

/** /m/levels/leaderboard: the members in the server by XP, the search (in the URL), Load more. */
export function LeaderboardPage() {
  const [params, setParams] = useSearchParams();
  const q = searchOf(params);
  const path = boardQuery(q);
  const list = useSortedList<BoardRow, Leaderboard>({ key: [...boardKey, path], path });
  const people = usePagePeople(list.pages);
  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-6">
      <h1 className="font-semibold text-2xl">{t("levels.board")}</h1>
      <div className="flex flex-col gap-4">
        <SearchBox
          label={t("levels.board.search")}
          value={q}
          onSearch={(next, replace) => setParams(searchParams(next), { replace })}
        />
        <ListState list={list}>{(items) => <BoardTable items={items} people={people} />}</ListState>
      </div>
    </div>
  );
}

function BoardTable({
  items,
  people,
}: {
  readonly items: readonly BoardRow[];
  readonly people: People;
}) {
  // Someone whose XP changed between two pages' reads may be in both.
  const rows = useMemo(() => [...new Map(items.map((r) => [r.user, r])).values()], [items]);
  return (
    <div className="overflow-hidden rounded-lg border">
      <table className="w-full whitespace-nowrap text-sm tabular-nums">
        <thead className="border-b text-left text-muted-foreground">
          <tr>
            <th scope="col" className="py-3 pr-2 pl-4 font-medium">
              {t("levels.rank")}
            </th>
            <th scope="col" className="w-full px-2 py-3 font-medium">
              {t("levels.board.member")}
            </th>
            <th scope="col" className="px-2 py-3 text-right font-medium">
              {t("levels.level")}
            </th>
            <th scope="col" className="py-3 pr-4 pl-2 text-right font-medium">
              {t("levels.xp")}
            </th>
            <th scope="col" className="hidden py-3 pr-4 pl-2 text-right font-medium sm:table-cell">
              {t("levels.messages")}
            </th>
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr key={r.user} className="border-b last:border-b-0 hover:bg-muted/40">
              <td className="py-1.5 pr-2 pl-4 text-muted-foreground">
                {t("levels.place", { rank: r.rank })}
              </td>
              {/* The other columns are as wide as their numbers; a name takes the rest. */}
              <td className="max-w-0 px-2 py-1.5">
                <PersonName id={r.user} person={people[r.user]} to={memberPath(r.user)} />
              </td>
              <td className="px-2 py-1.5 text-right font-medium">{r.level.toLocaleString()}</td>
              <td className="py-1.5 pr-4 pl-2 text-right">{r.xp.toLocaleString()}</td>
              <td className="hidden py-1.5 pr-4 pl-2 text-right text-muted-foreground sm:table-cell">
                {r.messages?.toLocaleString()}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
