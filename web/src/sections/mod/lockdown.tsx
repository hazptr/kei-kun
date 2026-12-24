import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { type RefObject, useId, useRef, useState } from "react";
import type {
  ChannelAction,
  EndLockdown,
  Lockdown,
  LockdownPreview,
  LockdownStatus,
  NoOptions,
  StartLockdown,
} from "@/api/gen/mod";
import type { Person } from "@/api/gen/people";
import { CodeConflict } from "@/api/gen/webapi";
import { ApiError, useApi } from "@/app/api";
import { When } from "@/app/list";
import { memberPath, PersonName } from "@/app/people";
import { pollEvery, pollMs } from "@/app/query";
import { useSession } from "@/app/session";
import { ErrorState, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { Problem } from "@/components/form";
import { ChannelIcon } from "@/components/picker";
import { Button } from "@/components/ui/button";
import { Cancel, Dialog, LockFields, noTerms, termsFit, termsOf } from "./channel-dialogs";
import {
  activeChannelsKey,
  capLockdown,
  causeText,
  channelsKey,
  historyKey,
  lockdownEndPath,
  lockdownKey,
  lockdownPath,
  lockdownPreviewPath,
  untilText,
} from "./channels-model";

// The lockdown (ADR 0025 §10): its button and dialog on the Channels page, and what lasts, there and
// on the Active page.

const none: NoOptions = {};

/** How often a lockdown is read while its channels are being locked or unlocked. */
export const lockdownPollMs = 5_000;

function useLockdown() {
  const api = useApi();
  return useQuery({
    queryKey: lockdownKey,
    queryFn: ({ signal }) => api.get<LockdownStatus>(lockdownPath, signal),
    refetchInterval: pollEvery((s: LockdownStatus) =>
      s.unlocking > 0 || (s.lockdown?.locking ?? 0) > 0 ? lockdownPollMs : pollMs,
    ),
  });
}

/** Reads everything a lockdown changes again. */
function useReload(): () => void {
  const queryClient = useQueryClient();
  return () => {
    for (const queryKey of [lockdownKey, channelsKey, activeChannelsKey, historyKey]) {
      void queryClient.invalidateQueries({ queryKey });
    }
  };
}

/** Ends a lockdown; without its ID only hurries an ended one's channels still being unlocked. */
function useEnd() {
  const api = useApi();
  return useMutation({
    mutationFn: (body: EndLockdown) => api.send<ChannelAction>("POST", lockdownEndPath, body),
    onSettled: useReload(),
  });
}

const isConflict = (error: unknown) => error instanceof ApiError && error.code === CodeConflict;

/** Starts a lockdown, for who may while there is none. */
export function LockdownButton() {
  const may = useSession().me.caps.includes(capLockdown);
  const { data } = useLockdown();
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  if (!may) {
    return null;
  }
  return (
    <>
      {data?.lockdown === null && (
        <Button ref={trigger} type="button" variant="destructive" onClick={() => setOpen(true)}>
          {t("mod.lockdown")}
        </Button>
      )}
      {open && <LockdownDialog trigger={trigger} onClose={() => setOpen(false)} />}
    </>
  );
}

/** What a lockdown would lock, for how long and why, and its Lock. */
function LockdownDialog({
  trigger,
  onClose,
}: {
  readonly trigger: RefObject<HTMLButtonElement | null>;
  readonly onClose: () => void;
}) {
  const api = useApi();
  const reload = useReload();
  const [fields, setFields] = useState(noTerms);
  const preview = useQuery({
    queryKey: [...lockdownKey, "preview"],
    queryFn: ({ signal }) => api.send<LockdownPreview>("POST", lockdownPreviewPath, none, signal),
    gcTime: 0,
    staleTime: 0,
  });
  const start = useMutation({
    mutationFn: (version: string) => {
      const body: StartLockdown = { ...termsOf(fields), version };
      return api.send<ChannelAction>("POST", lockdownPath, body);
    },
    // After a failure too: the preview may be out of date, or the answer lost.
    onSettled: reload,
    onSuccess: onClose,
  });
  const { data } = preview;
  const changed = isConflict(start.error);
  const ready =
    data !== undefined && termsFit(fields) && !start.isPending && !(changed && preview.isFetching);
  return (
    <Dialog
      title={t("mod.lockdown")}
      pending={start.isPending}
      trigger={trigger}
      onClose={onClose}
      onSubmit={() => ready && start.mutate(data.version)}
      footer={
        <>
          <Cancel pending={start.isPending} />
          <Button type="submit" variant="destructive" disabled={!ready}>
            {t("mod.lock")}
          </Button>
        </>
      }
    >
      {data !== undefined ? (
        <div role="status" className="flex flex-col gap-1 text-sm">
          <span className="font-medium text-base">
            {t("mod.lockdown.channels", { count: data.count })}
          </span>
          {data.held > 0 && (
            <span className="text-muted-foreground">
              {t("mod.lockdown.held", { count: data.held })}
            </span>
          )}
          {data.lacking > 0 && (
            <span className="text-destructive">
              {t("mod.lockdown.lacking", { count: data.lacking })}
            </span>
          )}
          {data.silenced && <span className="text-destructive">{t("mod.lockdown.silenced")}</span>}
        </div>
      ) : preview.isPending ? (
        <Loading />
      ) : (
        <Problem error={preview.error} />
      )}
      <LockFields
        fields={fields}
        forever={t("mod.lockdown.untilEnded")}
        disabled={start.isPending}
        onChange={(c) => setFields((f) => ({ ...f, ...c }))}
      />
      {changed ? (
        <p role="alert" className="text-sm">
          {t("mod.lockdown.changed")}
        </p>
      ) : (
        start.isError && <Problem error={start.error} />
      )}
    </Dialog>
  );
}

/** The lockdown that lasts, or the end of one still unlocking; nothing without either. */
export function LockdownCard() {
  const query = useLockdown();
  const { data } = query;
  if (data === undefined) {
    return query.isError ? (
      <ErrorState error={query.error} onRetry={() => void query.refetch()} />
    ) : null;
  }
  return (
    <>
      {data.lockdown !== null && (
        <Running lockdown={data.lockdown} moderator={data.people[data.lockdown.moderatorId]} />
      )}
      {data.unlocking > 0 && <Unlocking count={data.unlocking} alone={data.lockdown === null} />}
    </>
  );
}

/** What an ended lockdown is still unlocking, and a Retry now unless another lockdown runs. */
function Unlocking({ count, alone }: { readonly count: number; readonly alone: boolean }) {
  const may = useSession().me.caps.includes(capLockdown);
  const retry = useEnd();
  return (
    <div className="flex flex-col gap-3 rounded-lg border px-4 py-3 text-sm">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <span role="status">{t("mod.lockdown.unlocking", { count })}</span>
        {may && alone && (
          <Button
            type="button"
            variant="outline"
            disabled={retry.isPending}
            onClick={() => retry.mutate({})}
          >
            {t("state.retry")}
          </Button>
        )}
      </div>
      {retry.isError && <Problem error={retry.error} />}
    </div>
  );
}

/** A lockdown: how far it is, its end, who asked for it, when and why, what it couldn't lock, and
 * its End. */
function Running({
  lockdown: l,
  moderator,
}: {
  readonly lockdown: Lockdown;
  readonly moderator: Person | undefined;
}) {
  const id = useId();
  const may = useSession().me.caps.includes(capLockdown);
  const end = useEnd();
  const failed = l.failed.length + l.hiddenFailed;
  return (
    <section
      aria-labelledby={id}
      className="flex flex-col gap-3 rounded-lg border border-destructive/40 bg-destructive/5 px-4 py-3 text-sm"
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex min-w-0 flex-col gap-1">
          <h2 id={id} className="font-semibold text-base">
            {t("mod.lockdown")}
          </h2>
          <span role="status">
            {t("mod.lockdown.lockedOf", { count: l.locked, of: l.channels })}
          </span>
          {l.endsAt !== null && <span>{untilText(l.endsAt)}</span>}
          <span className="flex min-w-0 flex-wrap items-center gap-x-3">
            <PersonName id={l.moderatorId} person={moderator} to={memberPath(l.moderatorId)} />
            <When at={l.startedAt} />
          </span>
          {l.reason !== "" && <span className="break-words">{l.reason}</span>}
        </div>
        {may && (
          <Button type="button" disabled={end.isPending} onClick={() => end.mutate({ id: l.id })}>
            {t("mod.lockdown.end")}
          </Button>
        )}
      </div>
      {failed > 0 && (
        <details>
          <summary className="w-fit cursor-pointer pointer-coarse:py-3 text-destructive">
            {t("mod.lockdown.failed", { count: failed })}
          </summary>
          <ul className="mt-2 flex flex-col gap-1">
            {l.failed.map((c) => (
              <li key={c.channelId} className="flex min-w-0 flex-wrap items-center gap-x-2">
                <span className="flex min-w-0 max-w-full items-center gap-2">
                  <ChannelIcon type={c.type} />
                  <span className="truncate" title={c.channelName}>
                    {c.channelName}
                  </span>
                </span>
                <span className="text-muted-foreground">{causeText(c.cause)}</span>
              </li>
            ))}
            {l.hiddenFailed > 0 && (
              <li className="text-muted-foreground">
                {t("mod.lockdown.hidden", { count: l.hiddenFailed })}
              </li>
            )}
          </ul>
        </details>
      )}
      {isConflict(end.error) ? (
        <p role="alert">{t("mod.lockdown.another")}</p>
      ) : (
        end.isError && <Problem error={end.error} />
      )}
    </section>
  );
}
