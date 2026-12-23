import { useQuery } from "@tanstack/react-query";
import { LockOpen } from "lucide-react";
import { useId, useRef, useState } from "react";
import type { ActiveChannel, ActiveChannels } from "@/api/gen/mod";
import type { Person } from "@/api/gen/people";
import { useApi } from "@/app/api";
import { When } from "@/app/list";
import { memberPath, PersonName } from "@/app/people";
import { ErrorState, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { ChannelIcon } from "@/components/picker";
import { Button } from "@/components/ui/button";
import { Tempbans, Timeouts } from "./active-people";
import { UnlockDialog } from "./channel-dialogs";
import { LockBadge } from "./channels";
import { activeChannelsKey, activeChannelsPath, causeText } from "./channels-model";
import { LockdownCard } from "./lockdown";

/** /m/mod/active (ADR 0025 §10): what ends by itself, the timeouts, the temporary bans and the locked
 * channels. */
export function ActivePage() {
  return (
    <div className="mx-auto flex max-w-6xl flex-col gap-8">
      <h1 className="font-semibold text-2xl">{t("mod.active")}</h1>
      <LockdownCard />
      <Timeouts />
      <Tempbans />
      <LockedChannels />
    </div>
  );
}

function LockedChannels() {
  const api = useApi();
  const id = useId();
  const query = useQuery({
    queryKey: activeChannelsKey,
    queryFn: ({ signal }) => api.get<ActiveChannels>(activeChannelsPath, signal),
  });
  const [open, setOpen] = useState<ActiveChannel | undefined>();
  const trigger = useRef<HTMLButtonElement>(null);
  const { data } = query;
  return (
    <section aria-labelledby={id} className="flex flex-col gap-4">
      <h2 id={id} className="font-semibold text-lg">
        {t("mod.channels")}
      </h2>
      {data === undefined ? (
        query.isPending ? (
          <Loading />
        ) : (
          <ErrorState error={query.error} onRetry={() => void query.refetch()} />
        )
      ) : data.items.length === 0 ? (
        <p className="py-8 text-center text-muted-foreground text-sm">{t("mod.noLocks")}</p>
      ) : (
        <ul className="divide-y rounded-lg border">
          {data.items.map((c) => (
            <LockedChannel
              key={c.channelId}
              item={c}
              moderator={data.people[c.moderatorId]}
              onUnlock={(button) => {
                trigger.current = button;
                setOpen(c);
              }}
            />
          ))}
        </ul>
      )}
      {open !== undefined && (
        <UnlockDialog
          channel={{ id: open.channelId, name: open.channelName, type: open.type }}
          trigger={trigger}
          onClose={() => setOpen(undefined)}
        />
      )}
    </section>
  );
}

/** A locked channel: its state and end, who asked for it, when and why. */
function LockedChannel({
  item: c,
  moderator,
  onUnlock,
}: {
  readonly item: ActiveChannel;
  readonly moderator: Person | undefined;
  readonly onUnlock: (button: HTMLButtonElement) => void;
}) {
  return (
    <li className="flex items-center gap-2 px-4 py-3 text-sm">
      <div className="flex min-w-0 flex-1 flex-col gap-1">
        <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
          <span className="flex min-w-0 max-w-full items-center gap-2">
            <ChannelIcon type={c.type} />
            <span className="truncate" title={c.channelName}>
              {c.channelName}
            </span>
          </span>
          <LockBadge lock={c.lock} />
          {c.cause !== "" && <span className="text-destructive">{causeText(c.cause)}</span>}
        </span>
        <span className="flex min-w-0 flex-wrap items-center gap-x-3">
          <PersonName id={c.moderatorId} person={moderator} to={memberPath(c.moderatorId)} />
          <When at={c.lockedAt} />
        </span>
        {c.reason !== "" && <span className="break-words text-muted-foreground">{c.reason}</span>}
      </div>
      {c.canUnlock && (
        <Button
          type="button"
          variant="outline"
          size="sm"
          aria-label={t("mod.unlockOf", { name: c.channelName })}
          className="max-sm:size-9 max-sm:px-0"
          onClick={(e) => onUnlock(e.currentTarget)}
        >
          <LockOpen aria-hidden />
          <span className="max-sm:hidden">{t("mod.unlock")}</span>
        </Button>
      )}
    </li>
  );
}
