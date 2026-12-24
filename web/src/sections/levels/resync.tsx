import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { CircleAlert, RefreshCw } from "lucide-react";
import { useState } from "react";
import {
  type Resynced,
  type ResyncPreview,
  type ResyncRequest,
  type Rewards,
  SyncsFeatureOff,
  SyncsOff,
} from "@/api/gen/levels";
import { useApi } from "@/app/api";
import { useInstall } from "@/app/form-base";
import { errorText } from "@/app/states";
import { type MessageId, t } from "@/app/strings";
import { Alert, AlertTitle } from "@/components/ui/alert";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { importKey, resyncKey, resyncPath, rewardsKey } from "./model";

// Resync (ADR 0015 §7): the Rewards page's for the whole server and the member page's for one
// member, each asking first with the count the server gives through the resync's own code.

/**
 * A resync button (levels.rewards; the caller checks): its confirmation, then the count queued
 * beside it, or the refusal under it. `member` resyncs that member alone.
 */
export function ResyncButton({
  label,
  member,
}: {
  readonly label: MessageId;
  readonly member?: string;
}) {
  const api = useApi();
  const install = useInstall();
  const queryClient = useQueryClient();
  const [confirming, setConfirming] = useState(false);
  const resync = useMutation({
    mutationFn: () =>
      api.send<Resynced>(
        "POST",
        resyncPath,
        (member === undefined ? {} : { member }) as ResyncRequest,
      ),
    onSuccess: async (done) => {
      await install<Rewards>(rewardsKey, (old) =>
        old === undefined ? old : { ...old, outbox: done.outbox },
      );
      // An import that still waited for this no longer does.
      void queryClient.invalidateQueries({ queryKey: importKey });
    },
  });
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={resync.isPending}
          onClick={() => setConfirming(true)}
        >
          <RefreshCw aria-hidden className={cn(resync.isPending && "animate-spin")} />
          {t(label)}
        </Button>
        {resync.isSuccess && (
          <span role="status" className="text-muted-foreground text-sm tabular-nums">
            {t("levels.resynced", { count: resync.data.queued })}
          </span>
        )}
      </div>
      {resync.isError && (
        <Alert variant="destructive">
          <CircleAlert aria-hidden />
          <AlertTitle className="whitespace-pre-wrap break-words">
            {errorText(resync.error)}
          </AlertTitle>
        </Alert>
      )}
      <AlertDialog open={confirming} onOpenChange={setConfirming}>
        {confirming && <ResyncConfirm member={member} onConfirm={() => resync.mutate()} />}
      </AlertDialog>
    </div>
  );
}

/** Resync's confirmation: the members it would queue, counted by the server when it opens; none to
 * confirm while reward roles are off, when the syncs would be dropped, or while Levels is Off. */
function ResyncConfirm({
  member,
  onConfirm,
}: {
  readonly member: string | undefined;
  readonly onConfirm: () => void;
}) {
  const api = useApi();
  const path =
    member === undefined ? resyncPath : `${resyncPath}?member=${encodeURIComponent(member)}`;
  const count = useQuery({
    queryKey: [...resyncKey, member ?? ""],
    queryFn: ({ signal }) => api.get<ResyncPreview>(path, signal),
    staleTime: 0,
    gcTime: 0,
    refetchInterval: false,
  });
  const off =
    count.data?.syncs === SyncsOff
      ? "levels.syncs.off"
      : count.data?.syncs === SyncsFeatureOff
        ? "levels.syncs.featureOff"
        : undefined;
  return (
    <AlertDialogContent>
      <AlertDialogTitle>{t("levels.resyncTitle")}</AlertDialogTitle>
      <AlertDialogDescription className="tabular-nums">
        {count.isSuccess
          ? t(off ?? "levels.resyncMembers", { count: count.data.members })
          : count.isError
            ? errorText(count.error)
            : t("levels.resyncCounting")}
      </AlertDialogDescription>
      <AlertDialogFooter>
        <AlertDialogCancel>{t("levels.cancel")}</AlertDialogCancel>
        <AlertDialogAction
          disabled={!count.isSuccess || off !== undefined || count.data.members === 0}
          onClick={onConfirm}
        >
          {t("levels.resyncConfirm")}
        </AlertDialogAction>
      </AlertDialogFooter>
    </AlertDialogContent>
  );
}
