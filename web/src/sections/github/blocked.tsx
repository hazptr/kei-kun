import { useState } from "react";
import type { Block, Blocks } from "@/api/gen/filing";
import { ListState } from "@/app/list";
import { useList } from "@/app/list-data";
import { memberPath, nameOf, type People, PersonName, usePagePeople } from "@/app/people";
import { t } from "@/app/strings";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { BlockText, UnblockButton } from "./block";
import { blocksKey, blocksPath } from "./filings-model";

/** Who may not file, the latest blocked first. */
export function BlockedCard() {
  const list = useList<Block, Blocks>({
    key: [...blocksKey, "list"],
    path: blocksPath,
    id: (b) => Number(b.userId),
    newer: (a, b) => Date.parse(a.at) > Date.parse(b.at),
  });
  const people = usePagePeople(list.pages);
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>{t("github.blocked")}</h2>
        </CardTitle>
      </CardHeader>
      <CardContent>
        <ListState list={list} empty={t("github.nobodyBlocked")}>
          {(items) => (
            <ul className="divide-y rounded-lg border">
              {items.map((b) => (
                <BlockedRow key={`${b.userId} ${b.at}`} block={b} people={people} />
              ))}
            </ul>
          )}
        </ListState>
      </CardContent>
    </Card>
  );
}

/** One of them; gone once unblocked, before the list is read again. */
function BlockedRow({ block: b, people }: { readonly block: Block; readonly people: People }) {
  const [done, setDone] = useState(false);
  if (done) {
    return null;
  }
  return (
    <li className="flex flex-wrap items-start gap-3 px-4 py-3 text-sm">
      <div className="flex min-w-0 flex-1 flex-col gap-1">
        <PersonName
          id={b.userId}
          person={people[b.userId]}
          to={memberPath(b.userId)}
          className="self-start"
        />
        <BlockText block={b} people={people} />
      </div>
      <UnblockButton
        userId={b.userId}
        label={t("github.unblockName", { name: nameOf(people, b.userId) })}
        onDone={() => setDone(true)}
      />
    </li>
  );
}
