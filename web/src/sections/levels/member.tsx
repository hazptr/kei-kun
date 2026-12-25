import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Sparkles } from "lucide-react";
import { type FormEvent, type ReactNode, type RefObject, useId, useRef, useState } from "react";
import {
  MaxXPReason,
  type MemberLevels,
  type XPChange,
  type XPChanged,
  type XPChangeRow,
  type XPOp,
  XPSet,
} from "@/api/gen/levels";
import type { Person } from "@/api/gen/people";
import { useApi } from "@/app/api";
import { type Edits, isConflict, useFormBase, useReread } from "@/app/form-base";
import { When } from "@/app/list";
import { onceId } from "@/app/once";
import { PersonName, useNames } from "@/app/people";
import type { MemberPanelProps } from "@/app/sections";
import { ErrorState, Loading } from "@/app/states";
import { type MessageId, t } from "@/app/strings";
import { fieldErrors } from "@/components/field-errors";
import { ChangedBy, ConflictNotice, Counter, Labelled, Problem } from "@/components/form";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import {
  amountOf,
  capRewards,
  capXP,
  memberKey,
  memberLevelsPath,
  memberXPPath,
  xpOps,
} from "./model";
import { ResyncButton } from "./resync";

// The member page's Levels panel (ADR 0015 §11): their level, XP and rank for all staff, the last XP
// changes and Adjust XP for levels.xp, Resync roles for levels.rewards.

export function MemberPanel({ userId, can }: MemberPanelProps) {
  const api = useApi();
  const levels = useQuery({
    queryKey: memberKey(userId),
    queryFn: ({ signal }) => api.get<MemberLevels>(memberLevelsPath(userId), signal),
  });
  return (
    <div className="flex flex-col gap-4">
      {levels.data !== undefined ? (
        <>
          <Standing levels={levels.data} />
          {can(capXP) && <AdjustXP userId={userId} levels={levels.data} />}
        </>
      ) : levels.isError ? (
        <ErrorState error={levels.error} onRetry={() => void levels.refetch()} />
      ) : (
        <Loading />
      )}
      {can(capRewards) && <ResyncButton label="levels.resyncRoles" member={userId} />}
      {levels.data?.changes !== undefined && levels.data.changes.length > 0 && (
        <Changes changes={levels.data.changes} people={levels.data.people} />
      )}
    </div>
  );
}

/** Level, rank, XP in all and this week, and messages, and how far the next level is. */
function Standing({ levels: l }: { readonly levels: MemberLevels }) {
  return (
    <div className="flex flex-col gap-3">
      <dl className="grid grid-cols-2 gap-x-6 gap-y-3 text-sm">
        <Stat label="levels.level">{l.level.toLocaleString()}</Stat>
        <Stat label="levels.rank">
          {l.rank === 0 ? t("levels.unranked") : t("levels.place", { rank: l.rank })}
        </Stat>
        <Stat label="levels.xp">{l.xp.toLocaleString()}</Stat>
        <Stat label="levels.week">{l.week.toLocaleString()}</Stat>
        {l.messages !== null && <Stat label="levels.messages">{l.messages.toLocaleString()}</Stat>}
      </dl>
      <div className="flex items-center gap-3">
        <div aria-hidden className="h-1.5 min-w-0 flex-1 overflow-hidden rounded-full bg-muted">
          <div
            className="h-full rounded-full bg-primary"
            style={{ width: `${Math.min(100, (100 * l.into) / l.need)}%` }}
          />
        </div>
        <span className="text-muted-foreground text-xs tabular-nums">
          {t("levels.progress", { into: l.into, need: l.need })}
        </span>
      </div>
    </div>
  );
}

function Stat({ label, children }: { readonly label: MessageId; readonly children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      <dt className="text-muted-foreground">{t(label)}</dt>
      <dd className="font-medium tabular-nums">{children}</dd>
    </div>
  );
}

const viaLabels: Readonly<Record<string, MessageId>> = {
  command: "levels.via.command",
  cli: "levels.via.cli",
  dashboard: "levels.via.dashboard",
  import: "levels.via.import",
};

/** The last XP changes by staff or an import: from what to what, why, who, how and when. */
function Changes({
  changes,
  people,
}: {
  readonly changes: readonly XPChangeRow[];
  readonly people: Readonly<Record<string, Person>>;
}) {
  const id = useId();
  return (
    <div className="flex flex-col gap-2">
      <h3 id={id} className="font-medium text-sm">
        {t("levels.changes")}
      </h3>
      <ul aria-labelledby={id} className="flex flex-col divide-y border-t">
        {changes.map((c) => {
          const via = viaLabels[c.via];
          return (
            <li key={c.id} className="flex flex-col gap-1 py-2 text-sm">
              <div className="flex flex-wrap items-baseline justify-between gap-x-3">
                <span className="font-medium tabular-nums">
                  {t("levels.changed", { old: c.oldXp, new: c.newXp })}
                </span>
                <When at={c.at} />
              </div>
              {c.reason !== "" && <p className="break-words">{c.reason}</p>}
              <div className="flex flex-wrap items-center gap-x-3 text-muted-foreground">
                {c.actor !== null && <PersonName id={c.actor} person={people[c.actor]} />}
                <span>{via === undefined ? c.via : t(via)}</span>
              </div>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

function AdjustXP({ userId, levels }: { readonly userId: string; readonly levels: MemberLevels }) {
  const [open, setOpen] = useState(false);
  const [done, setDone] = useState<XPChanged>();
  const trigger = useRef<HTMLButtonElement>(null);
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
      <Button
        ref={trigger}
        type="button"
        variant="outline"
        size="sm"
        onClick={() => {
          setDone(undefined);
          setOpen(true);
        }}
      >
        <Sparkles aria-hidden />
        {t("levels.adjust")}
      </Button>
      {done !== undefined && (
        <span role="status" className="text-muted-foreground text-sm tabular-nums">
          {t("levels.adjusted", { old: done.oldXp, new: done.newXp })}
        </span>
      )}
      {open && (
        <AdjustDialog
          userId={userId}
          levels={levels}
          trigger={trigger}
          onDone={(r) => {
            setDone(r);
            setOpen(false);
          }}
          onClose={() => setOpen(false)}
        />
      )}
    </div>
  );
}

interface Draft extends Edits<MemberLevels> {
  readonly op: XPOp;
  readonly amount: string;
  readonly reason: string;
}

/** The member's newest XP change: what a set is made on. */
const newest = (l: MemberLevels) => l.changes?.[0]?.id ?? 0;

function AdjustDialog({
  userId,
  levels,
  trigger,
  onDone,
  onClose,
}: {
  readonly userId: string;
  readonly levels: MemberLevels;
  readonly trigger: RefObject<HTMLButtonElement | null>;
  readonly onDone: (done: XPChanged) => void;
  readonly onClose: () => void;
}) {
  const api = useApi();
  const queryClient = useQueryClient();
  const id = useId();
  const [once] = useState(onceId);
  const named = useNames([userId], {}, true);
  const save = useMutation({
    mutationFn: (body: XPChange) => api.send<XPChanged>("POST", memberXPPath(userId), body),
    onSuccess: onDone,
    // After a failure too: one without a clear answer may have been made.
    onSettled: () => queryClient.invalidateQueries({ queryKey: ["levels"] }),
  });
  const form = useFormBase<MemberLevels, Draft>({
    current: levels,
    version: newest,
    // Adding and removing go by whatever XP there is; only a set replaces what someone else made.
    same: (d) => d.op !== XPSet,
    save,
    reread: useReread<MemberLevels>(memberKey(userId)),
    onto: (d, theirs) => ({ ...d, base: theirs }),
  });
  const first = xpOps[0] ?? XPSet;
  const { op, amount, reason } = form.edits ?? { op: first, amount: "", reason: "" };
  const change = (c: Partial<Omit<Draft, "base">>) => {
    if (save.isError && form.conflict === null) {
      save.reset(); // the refusal was of what is changed now
    }
    form.edit((d, now) => ({ base: now, op, amount, reason, ...d, ...c }));
  };
  const errors = fieldErrors(save.error);
  const known = errors.amount !== undefined || errors.reason !== undefined;
  const n = amountOf(op, amount);
  const why = reason.trim();
  const count = [...why].length;
  const ready =
    n !== undefined &&
    count > 0 &&
    count <= MaxXPReason &&
    !save.isPending &&
    form.conflict === null;
  const send = (e: FormEvent) => {
    e.preventDefault();
    if (ready) {
      save.mutate({
        op,
        amount: n,
        reason: why,
        once,
        ...(op === XPSet && { base: newest(form.base) }),
      });
    }
  };
  return (
    <AlertDialog open onOpenChange={(open) => !open && !save.isPending && onClose()}>
      <AlertDialogContent
        aria-describedby={undefined}
        className="sm:max-w-md"
        onOpenAutoFocus={(e) => {
          e.preventDefault();
          document.getElementById(`${id}-amount`)?.focus();
        }}
        onCloseAutoFocus={(e) => {
          e.preventDefault();
          trigger.current?.focus();
        }}
      >
        <form onSubmit={send} className="flex min-w-0 flex-col gap-4">
          <div className="flex min-w-0 flex-col gap-1">
            <AlertDialogTitle>{t("levels.adjust")}</AlertDialogTitle>
            <PersonName id={userId} person={named[userId]} />
          </div>
          <Labelled id={`${id}-op`} group label={t("levels.op")} errors={undefined}>
            <ToggleGroup
              type="single"
              variant="outline"
              size="sm"
              spacing={0}
              aria-labelledby={`${id}-op-label`}
              value={op}
              onValueChange={(v) => v !== "" && change({ op: v })}
            >
              {xpOps.map((o) => (
                <ToggleGroupItem key={o} value={o}>
                  {t(`levels.op.${o}` as MessageId)}
                </ToggleGroupItem>
              ))}
            </ToggleGroup>
          </Labelled>
          <Labelled
            id={`${id}-amount`}
            label={t("levels.xp")}
            aside={
              <span
                id={`${id}-amount-aside`}
                className="text-muted-foreground text-xs tabular-nums"
              >
                {levels.xp.toLocaleString()}
              </span>
            }
            errors={errors.amount}
          >
            <Input
              id={`${id}-amount`}
              inputMode="numeric"
              autoComplete="off"
              className="w-40 tabular-nums"
              aria-describedby={`${id}-amount-aside ${id}-amount-problem`}
              aria-invalid={(amount !== "" && n === undefined) || errors.amount !== undefined}
              value={amount}
              onChange={(e) => change({ amount: e.target.value })}
            />
          </Labelled>
          <Labelled
            id={`${id}-reason`}
            label={t("levels.reason")}
            aside={<Counter id={`${id}-reason-aside`} count={count} max={MaxXPReason} />}
            errors={errors.reason}
          >
            <Textarea
              id={`${id}-reason`}
              aria-describedby={`${id}-reason-aside ${id}-reason-problem`}
              aria-invalid={count > MaxXPReason || errors.reason !== undefined}
              value={reason}
              onChange={(e) => change({ reason: e.target.value })}
              className="max-h-[40vh] min-h-20"
            />
          </Labelled>
          <ConflictNotice
            conflict={form.conflict}
            action={t("state.reload")}
            onReload={form.reload}
            detail={(now) => {
              const c = now.changes?.[0];
              return c === undefined ? null : (
                <>
                  <span className="tabular-nums">
                    {t("levels.changed", { old: c.oldXp, new: c.newXp })}
                  </span>
                  <ChangedBy by={c.actor} people={now.people} at={c.at} />
                </>
              );
            }}
          />
          {save.isError && !known && !isConflict(save.error) && <Problem error={save.error} />}
          <AlertDialogFooter>
            <AlertDialogCancel type="button" disabled={save.isPending}>
              {t("levels.cancel")}
            </AlertDialogCancel>
            <Button type="submit" disabled={!ready}>
              {t(`levels.op.${op}` as MessageId)}
            </Button>
          </AlertDialogFooter>
        </form>
      </AlertDialogContent>
    </AlertDialog>
  );
}
