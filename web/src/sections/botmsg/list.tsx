import { Plus } from "lucide-react";
import { memo } from "react";
import { Link } from "react-router";
import type { Messages, Row } from "@/api/gen/botmsg";
import type { Person } from "@/api/gen/people";
import { newer } from "@/app/form-base";
import { linkClass } from "@/app/link";
import { ListState, When } from "@/app/list";
import { useList } from "@/app/list-data";
import { PersonName, usePagePeople } from "@/app/people";
import { t } from "@/app/strings";
import { colorHex } from "@/components/embed-model";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { channelName, listKey, messagePage, messagesPath, newPath } from "./model";

// The messages sent through the bot, newest first.

/** /m/botmsg/sent: New message and the sent ones. */
export function MessagesPage() {
  const list = useList<Row, Messages>({
    key: listKey,
    path: messagesPath,
    id: (r) => r.id,
    newer: (a, b) => (a.sentAt === b.sentAt ? a.id > b.id : newer(a.sentAt, b.sentAt)),
  });
  const people = usePagePeople(list.pages);
  return (
    <div className="flex flex-col gap-4">
      <Button asChild size="sm" className="self-end">
        <Link to={newPath}>
          <Plus aria-hidden />
          {t("botmsg.new")}
        </Link>
      </Button>
      <ListState list={list} empty={t("botmsg.empty")}>
        {(items) => (
          <ul className="divide-y rounded-lg border">
            {items.map((r) => (
              <MessageItem key={r.id} r={r} by={people[r.sentBy]} />
            ))}
          </ul>
        )}
      </ListState>
    </div>
  );
}

/** A message in the list: its channel (opening it), when and by whom it was sent, and the start of what
 * it says. */
const MessageItem = memo(function MessageItem({
  r,
  by,
}: {
  readonly r: Row;
  readonly by: Person | undefined;
}) {
  return (
    <li className="flex flex-col gap-1.5 px-4 py-3 hover:bg-muted/40">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <Link
          to={messagePage(r.id)}
          className={cn("inline-flex min-h-8 items-center break-all font-medium", linkClass)}
        >
          {channelName(r)}
        </Link>
        {!r.confirmed && <Badge variant="destructive">{t("botmsg.notConfirmed")}</Badge>}
        <span className="flex flex-wrap items-center gap-x-3 text-muted-foreground text-sm sm:ml-auto">
          <span className="inline-flex items-center gap-1.5">
            {t("botmsg.sent")}
            <When at={r.sentAt} />
          </span>
          <PersonName id={r.sentBy} person={by} />
        </span>
      </div>
      <div
        className="flex min-w-0 flex-col border-l-4 pl-3 text-sm"
        style={{ borderLeftColor: colorHex(r.color) || undefined }}
      >
        {r.title !== "" && <p className="truncate font-medium">{r.title}</p>}
        {r.preview !== "" && <p className="truncate text-muted-foreground">{r.preview}</p>}
      </div>
    </li>
  );
});
