import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Plus } from "lucide-react";
import { memo } from "react";
import { Link } from "react-router";
import type { Row, SetEnabled, Stickies, Sticky } from "@/api/gen/sticky";
import { useApi } from "@/app/api";
import { latest, useInstall } from "@/app/form-base";
import { When } from "@/app/list";
import { pollEvery } from "@/app/query";
import { useSession } from "@/app/session";
import { ErrorState, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { colorHex } from "@/components/embed-model";
import { Problem } from "@/components/form";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import {
  capManage,
  channelName,
  enabledPath,
  listKey,
  newPath,
  pollFor,
  stickiesPath,
  stickyKey,
  stickyPage,
} from "./model";
import { PostProblem, StateBadge } from "./state";

// The sticky list, by channel position: each with its channel, state, last post, preview and
// switch.

/** /m/sticky: New sticky and the stickies. */
export function StickiesPage() {
  const api = useApi();
  const canManage = useSession().me.caps.includes(capManage);
  const query = useQuery({
    queryKey: listKey,
    queryFn: ({ signal }) => api.get<Stickies>(stickiesPath, signal),
    refetchInterval: pollEvery((s: Stickies) => pollFor(s.items.map((r) => r.post))),
  });
  const toggle = useToggle();
  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="font-semibold text-2xl">{t("sticky.title")}</h1>
        {canManage && (
          <Button asChild size="sm">
            <Link to={newPath}>
              <Plus aria-hidden />
              {t("sticky.new")}
            </Link>
          </Button>
        )}
      </div>
      {toggle.isError && <Problem error={toggle.error} />}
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
              // The switch shows where it is going until the list says so.
              enabled={
                toggle.isPending && toggle.variables.post.channelId === r.post.channelId
                  ? !r.enabled
                  : r.enabled
              }
              busy={toggle.isPending}
              onToggle={canManage ? toggle.mutate : undefined}
            />
          ))}
        </ul>
      )}
    </div>
  );
}

/** Switches a sticky on or off; it settles once the list is read again, after a refusal too: a
 * sticky someone changed shows as it is now. */
function useToggle() {
  const api = useApi();
  const queryClient = useQueryClient();
  const install = useInstall();
  return useMutation({
    mutationFn: (r: Row) => {
      const body: SetEnabled = { enabled: !r.enabled, baseUpdatedAt: r.updatedAt };
      return api.send<Sticky>("PATCH", enabledPath(r.post.channelId), body);
    },
    onSuccess: (s) =>
      install(
        stickyKey(s.post.channelId),
        latest(s, (x) => x.updatedAt),
      ),
    onSettled: () => queryClient.invalidateQueries({ queryKey: listKey }),
  });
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
            className="inline-flex min-h-8 items-center break-all font-medium underline decoration-muted-foreground/50 underline-offset-4 hover:decoration-foreground"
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
