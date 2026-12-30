import { Plus } from "lucide-react";
import { memo } from "react";
import { Link } from "react-router";
import {
  type Row,
  type State,
  StateDraft,
  StateEnded,
  StateUp,
  type Updates,
} from "@/api/gen/updates";
import { newer } from "@/app/form-base";
import { linkClass } from "@/app/link";
import { ListState, When } from "@/app/list";
import { useList } from "@/app/list-data";
import { t } from "@/app/strings";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { listKey, newPath, statePath, updatePage } from "./model";
import { Marks } from "./status";

// The updates of one state, the one changed last first.

/** /m/updates/up. */
export function UpPage() {
  return <UpdatesList state={StateUp} />;
}

/** /m/updates/drafts. */
export function DraftsPage() {
  return <UpdatesList state={StateDraft} />;
}

/** /m/updates/ended. */
export function EndedPage() {
  return <UpdatesList state={StateEnded} />;
}

function UpdatesList({ state }: { readonly state: State }) {
  const list = useList<Row, Updates>({
    key: [...listKey, state],
    path: statePath(state),
    id: (r) => r.id,
    newer: (a, b) => (a.updatedAt === b.updatedAt ? a.id > b.id : newer(a.updatedAt, b.updatedAt)),
  });
  return (
    <div className="flex flex-col gap-4">
      <Button asChild size="sm" className="self-end">
        <Link to={newPath}>
          <Plus aria-hidden />
          {t("updates.new")}
        </Link>
      </Button>
      <ListState list={list} empty={t("updates.empty")}>
        {(items) => (
          <ul className="divide-y rounded-lg border">
            {items.map((r) => (
              <UpdateItem key={r.id} r={r} />
            ))}
          </ul>
        )}
      </ListState>
    </div>
  );
}

/** An update in the list: its title (opening it), what is amiss with its post, when it last changed and what it is
 * about. */
const UpdateItem = memo(function UpdateItem({ r }: { readonly r: Row }) {
  return (
    <li className="flex flex-col gap-1 px-4 py-3 hover:bg-muted/40">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <Link
          to={updatePage(r.id)}
          className={cn("wrap-anywhere inline-flex min-h-8 items-center font-medium", linkClass)}
        >
          {r.title}
        </Link>
        <Marks update={r} listed />
        <span className="text-muted-foreground text-sm sm:ml-auto">
          <When at={r.updatedAt} />
        </span>
      </div>
      {r.names.length > 0 && (
        <p className="truncate text-muted-foreground text-sm">{r.names.join(", ")}</p>
      )}
    </li>
  );
});
