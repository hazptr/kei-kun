import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Ban } from "lucide-react";
import { useId, useState } from "react";
import { type Block, type Blocks, MaxBlockReason, type NewBlock } from "@/api/gen/filing";
import { useApi } from "@/app/api";
import { When } from "@/app/list";
import { type People, PersonName } from "@/app/people";
import { pollEvery, sessionPollMs } from "@/app/query";
import { ErrorState } from "@/app/states";
import { type MessageId, t } from "@/app/strings";
import { Labelled, Problem } from "@/components/form";
import { Button } from "@/components/ui/button";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { ActionDialog, fits, TextField, useDialog } from "./dialog";
import {
  blockOfKey,
  blockOfPath,
  blockPath,
  blocksKey,
  blocksPath,
  filingsKey,
} from "./filings-model";

// Blocking a member from filing, and lifting it (ADR 0026 §10).

/** How long a block lasts, by its days; 0 is for good. */
const terms: readonly { readonly days: number; readonly label: MessageId }[] = [
  { days: 7, label: "github.block.week" },
  { days: 30, label: "github.block.month" },
  { days: 0, label: "github.block.forGood" },
];

/** Reads again what a block changes: the blocks, and the filings it rejected. */
function useReloadBlocks() {
  const queryClient = useQueryClient();
  return () =>
    Promise.all(
      [blocksKey, filingsKey, ["github", "filing"]].map((queryKey) =>
        queryClient.invalidateQueries({ queryKey }),
      ),
    );
}

/** Whether the member may file: Block, or their block and Unblock. */
export function BlockControl({ userId }: { readonly userId: string }) {
  const api = useApi();
  const query = useQuery({
    queryKey: blockOfKey(userId),
    queryFn: ({ signal }) => api.get<Blocks>(blockOfPath(userId), signal),
    refetchInterval: pollEvery(sessionPollMs),
  });
  if (query.data === undefined) {
    return query.isPending ? null : (
      <ErrorState error={query.error} onRetry={() => void query.refetch()} />
    );
  }
  const block = query.data.items[0];
  return block === undefined ? (
    <BlockButton userId={userId} />
  ) : (
    <div className="flex min-w-0 flex-wrap items-center justify-between gap-3 rounded-lg border px-4 py-3 text-sm">
      <BlockText block={block} people={query.data.people} />
      <UnblockButton userId={userId} />
    </div>
  );
}

/** A block: how long, by whom, why. */
export function BlockText({ block, people }: { readonly block: Block; readonly people: People }) {
  return (
    <div className="flex min-w-0 flex-1 flex-col gap-1">
      <span className="flex flex-wrap items-center gap-x-2">
        <span className="font-medium">{t("github.block.blocked")}</span>
        {block.until === null ? (
          t("github.block.forGood")
        ) : (
          <>
            {t("github.block.until")}
            <When at={block.until} />
          </>
        )}
      </span>
      <span className="flex min-w-0 flex-wrap items-center gap-x-2 text-muted-foreground">
        {t("github.by")}
        <PersonName id={block.by} person={people[block.by]} />
        <When at={block.at} />
      </span>
      {block.reason !== "" && <p className="whitespace-pre-wrap break-words">{block.reason}</p>}
    </div>
  );
}

export function UnblockButton({
  userId,
  label,
  onDone,
}: {
  readonly userId: string;
  /** The accessible name, where several stand on one page. */
  readonly label?: string;
  readonly onDone?: () => void;
}) {
  const api = useApi();
  const reload = useReloadBlocks();
  const unblock = useMutation({
    mutationFn: () => api.send<unknown>("DELETE", blockPath(userId)),
    onSettled: reload,
    onSuccess: () => onDone?.(),
  });
  return (
    <div className="flex flex-col gap-2">
      <Button
        variant="outline"
        size="sm"
        className="self-start"
        aria-label={label}
        disabled={unblock.isPending}
        onClick={() => unblock.mutate()}
      >
        {t("github.unblock")}
      </Button>
      {unblock.isError && <Problem error={unblock.error} />}
    </div>
  );
}

function BlockButton({ userId }: { readonly userId: string }) {
  const { open, trigger, show, close } = useDialog();
  return (
    <>
      <Button ref={trigger} variant="outline" size="sm" className="self-start" onClick={show}>
        <Ban aria-hidden />
        {t("github.block")}
      </Button>
      {open && <BlockDialog userId={userId} trigger={trigger} onClose={close} />}
    </>
  );
}

function BlockDialog({
  userId,
  trigger,
  onClose,
}: {
  readonly userId: string;
  readonly trigger: ReturnType<typeof useDialog>["trigger"];
  readonly onClose: () => void;
}) {
  const api = useApi();
  const reload = useReloadBlocks();
  const id = useId();
  const [days, setDays] = useState(7);
  const [reason, setReason] = useState("");
  const block = useMutation({
    mutationFn: () => {
      const body: NewBlock = { userId, days, reason: reason.trim() };
      return api.send<Block>("POST", blocksPath, body);
    },
    // One without a clear answer may have been stored.
    onSettled: reload,
    onSuccess: onClose,
  });
  return (
    <ActionDialog
      title={t("github.block.title")}
      submit={t("github.block")}
      ready={fits(reason, MaxBlockReason)}
      pending={block.isPending}
      error={block.error}
      trigger={trigger}
      onSubmit={() => block.mutate()}
      onClose={onClose}
    >
      <Labelled id={id} label={t("github.block.length")} errors={undefined} group>
        <ToggleGroup
          type="single"
          variant="outline"
          aria-labelledby={`${id}-label`}
          className="flex-wrap"
          value={String(days)}
          onValueChange={(v) => v !== "" && setDays(Number(v))}
        >
          {terms.map((x) => (
            <ToggleGroupItem key={x.days} value={String(x.days)}>
              {t(x.label)}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      </Labelled>
      <TextField
        label={t("github.block.reason")}
        max={MaxBlockReason}
        value={reason}
        onChange={setReason}
      />
    </ActionDialog>
  );
}
