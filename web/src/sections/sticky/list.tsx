import { useQuery } from "@tanstack/react-query";
import { Plus } from "lucide-react";
import { memo } from "react";
import { Link } from "react-router";
import type { Row, Stickies } from "@/api/gen/sticky";
import { useApi } from "@/app/api";
import { linkClass } from "@/app/link";
import { When } from "@/app/list";
import { pollEvery } from "@/app/query";
import { useSwitches } from "@/app/record";
import { useSession } from "@/app/session";
import { ErrorState, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { colorHex } from "@/components/embed-model";
import { Problem } from "@/components/form";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { cn } from "@/lib/utils";
import {
  capManage,
  channelName,
  enabledPath,
  listKey,
  newPath,
  pollFor,
  stickies,
  stickiesPath,
  stickyPage,
} from "./model";
import { PostProblem, StateBadge } from "./state";

// The sticky list, by channel position: each with its channel, state, last post, preview and
// switch.

/** /m/sticky/list: New sticky and the stickies. */
export function StickiesPage() {
  const api = useApi();
  const canManage = useSession().me.caps.includes(capManage);
  const query = useQuery({
    queryKey: listKey,
    queryFn: ({ signal }) => api.get<Stickies>(stickiesPath, signal),
    refetchInterval: pollEvery((s: Stickies) => pollFor(s.items.map((r) => r.post))),
  });
  const switches = useSwitches(stickies, (r: Row) => enabledPath(r.post.channelId));
  return (
    <div className="flex flex-col gap-4">
      {canManage && (
        <Button asChild size="sm" className="self-end">
          <Link to={newPath}>
            <Plus aria-hidden />
            {t("sticky.new")}
          </Link>
        </Button>
      )}
      {switches.error !== null && <Problem error={switches.error} />}
      {query.data === undefined ? (
        query.isPending ? (
          <Loading />
        ) : (
          <ErrorState error={query.error} onRetry={() => void query.refetch()} />
        )
      ) : query.data.items.length === 0 ? (
        <p className="rounded-lg border p-6 text-center text-muted-foreground text-sm">
          {t("sticky.empty")}
        </p>
      ) : (
        <ul className="divide-y rounded-lg border">
          {query.data.items.map((r) => (
            <StickyItem
              key={r.post.channelId}
              r={r}
              enabled={switches.isOn(r)}
              busy={switches.busy}
              onToggle={canManage ? switches.toggle : undefined}
            />
          ))}
        </ul>
      )}
    </div>
  );
}

/** A sticky in the list: its channel (opening it), state, last post and switch, why it isn't
 * posted, and the start of what it says. */
const StickyItem = memo(function StickyItem({
  r,
  enabled,
  busy,
  onToggle,
}: {
  readonly r: Row;
  readonly enabled: boolean;
  readonly busy: boolean;
  readonly onToggle: ((r: Row) => void) | undefined;
}) {
  const name = channelName(r.post);
  return (
    <li className="flex flex-col gap-1.5 px-4 py-3 hover:bg-muted/40">
      <div className="flex items-center gap-3">
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1">
          <Link
            to={stickyPage(r.post.channelId)}
            className={cn("inline-flex min-h-8 items-center break-all font-medium", linkClass)}
          >
            {name}
          </Link>
          <StateBadge state={r.post.state} />
          {r.post.postedAt !== null && (
            <span className="inline-flex items-center gap-1.5 text-muted-foreground text-sm sm:ml-auto">
              {t("sticky.lastPost")}
              <When at={r.post.postedAt} />
            </span>
          )}
        </div>
        {onToggle !== undefined && (
          <Switch
            aria-label={t("sticky.enable", { name })}
            checked={enabled}
            disabled={busy}
            onCheckedChange={() => onToggle(r)}
          />
        )}
      </div>
      <PostProblem post={r.post} />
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
