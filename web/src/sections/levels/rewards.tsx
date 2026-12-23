import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { CircleAlert, Plus, Trash2 } from "lucide-react";
import { type FormEvent, useId, useState } from "react";
import { Link } from "react-router";
import {
  type AddReward,
  MaxRewardLevel,
  MaxRewards,
  type Reward,
  type RewardRole,
  type Rewards,
  StateAboveBot,
  StateDeleted,
  StateManaged,
  SyncsOff,
  SyncsShadow,
} from "@/api/gen/levels";
import { CodeNotFound, CodeValidation } from "@/api/gen/webapi";
import { ApiError, useApi } from "@/app/api";
import { useInstall } from "@/app/form-base";
import { pollEvery, pollMs } from "@/app/query";
import { visibleSections } from "@/app/sections";
import { useSession } from "@/app/session";
import { ErrorState, errorText, Loading } from "@/app/states";
import { type MessageId, t } from "@/app/strings";
import { Alert, AlertTitle } from "@/components/ui/alert";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button, buttonVariants } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { cn } from "@/lib/utils";
import {
  capRewards,
  draining,
  levelOf,
  outboxPollMs,
  rewardPath,
  rewardsKey,
  rewardsPath,
  roleColor,
  waiting,
} from "./model";
import { ResyncButton } from "./resync";

// The Rewards page: the role rewards by level, each role's state, the reward mode, and for
// levels.rewards the form that adds one and Remove. Every change answers the rewards as they are
// now; a change refused because the list moved under it (a role rewarded meanwhile, a reward
// already removed) reloads the list beside the refusal. A change queues no role sync: Resync roles
// (levels.rewards) queues one for every member, and the page reloads while syncs wait so the
// outbox shows them draining.

/** /m/levels/rewards. */
export function RewardsPage() {
  const api = useApi();
  const query = useQuery({
    queryKey: rewardsKey,
    queryFn: ({ signal }) => api.get<Rewards>(rewardsPath, signal),
    refetchInterval: pollEvery((r: Rewards) => (draining(r) ? outboxPollMs : pollMs)),
  });
  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-6">
      <h1 className="font-semibold text-2xl">{t("levels.rewards")}</h1>
      {query.data !== undefined ? (
        <RewardsView rewards={query.data} />
      ) : query.isPending ? (
        <Loading />
      ) : (
        <ErrorState error={query.error} onRetry={() => void query.refetch()} />
      )}
    </div>
  );
}

/** The mutations' answers: the rewards as they are now go in the cache. */
function useRewardsChange() {
  const queryClient = useQueryClient();
  const install = useInstall();
  return {
    changed: (next: Rewards) => install<Rewards>(rewardsKey, () => next),
    /** A refusal the list's state may explain (validation, not found): load it again. */
    refused: async (err: unknown) => {
      if (err instanceof ApiError && (err.code === CodeValidation || err.code === CodeNotFound)) {
        await queryClient.invalidateQueries({ queryKey: rewardsKey });
      }
    },
  };
}

function RewardsView({ rewards }: { readonly rewards: Rewards }) {
  const { me } = useSession();
  const canEdit = me.caps.includes(capRewards);
  const settings = visibleSections(me).some((s) => s.name === "settings");
  const [removing, setRemoving] = useState<Reward | undefined>();
  const api = useApi();
  const { changed, refused } = useRewardsChange();
  const remove = useMutation({
    mutationFn: (role: string) => api.send<Rewards>("DELETE", rewardPath(role)),
    onSuccess: changed,
    onError: refused,
  });
  const mode = rewards.mode === "replace" ? t("levels.mode.replace") : t("levels.mode.stack");
  return (
    <div className="flex flex-col gap-6">
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 text-muted-foreground text-sm">
        <span className="flex flex-wrap items-center gap-x-2">
          <span>{t("levels.mode", { mode })}</span>
          {settings && (
            <Link
              to="/m/settings/levels"
              className="underline decoration-muted-foreground/50 underline-offset-4 hover:text-foreground hover:decoration-foreground"
            >
              {t("levels.settings")}
            </Link>
          )}
        </span>
        <span className="tabular-nums">
          {t("levels.count", { count: rewards.rewards.length, max: MaxRewards })}
        </span>
      </div>
      <SyncsPanel rewards={rewards} canEdit={canEdit} settings={settings} />
      {canEdit && <AddForm rewards={rewards} />}
      {remove.isError && <Problem error={remove.error} />}
      {rewards.rewards.length === 0 ? (
        <p className="rounded-lg border p-6 text-center text-muted-foreground text-sm">
          {t("levels.none")}
        </p>
      ) : (
        <ul className="divide-y rounded-lg border">
          {rewards.rewards.map((r) => (
            <RewardItem
              key={r.role}
              reward={r}
              canEdit={canEdit}
              busy={remove.isPending}
              onRemove={() => setRemoving(r)}
            />
          ))}
        </ul>
      )}
      <AlertDialog
        open={removing !== undefined}
        onOpenChange={(open) => !open && setRemoving(undefined)}
      >
        <AlertDialogContent aria-describedby={undefined}>
          <AlertDialogTitle className="break-all">
            {t("levels.removeTitle", { name: removing === undefined ? "" : rewardName(removing) })}
          </AlertDialogTitle>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("levels.cancel")}</AlertDialogCancel>
            <AlertDialogAction
              className={buttonVariants({ variant: "destructive" })}
              onClick={() => removing !== undefined && remove.mutate(removing.role)}
            >
              {t("levels.removeConfirm")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

/** The role syncs waiting, whether they run (off: with the setting, for who can open it), and for
 * levels.rewards Resync. */
function SyncsPanel({
  rewards,
  canEdit,
  settings,
}: {
  readonly rewards: Rewards;
  readonly canEdit: boolean;
  readonly settings: boolean;
}) {
  const { outbox, syncs } = rewards;
  return (
    <section aria-label={t("levels.syncs")} className="flex flex-col gap-3 rounded-lg border p-4">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <h2 className="font-medium text-sm">{t("levels.syncs")}</h2>
        <span className="text-muted-foreground text-sm tabular-nums">
          {waiting(outbox) === 0
            ? t("levels.syncs.idle")
            : t("levels.syncs.pending", { due: outbox.due, retrying: outbox.retrying })}
        </span>
        {syncs === SyncsShadow && <Badge variant="secondary">{t("levels.syncs.shadow")}</Badge>}
        {syncs === SyncsOff && (
          <Badge variant="secondary" asChild={settings}>
            {settings ? (
              <Link to="/m/settings/levels#reward_roles" className="underline underline-offset-2">
                {t("levels.syncs.off")}
              </Link>
            ) : (
              t("levels.syncs.off")
            )}
          </Badge>
        )}
      </div>
      {canEdit && <ResyncButton label="levels.resync" />}
    </section>
  );
}

/** A reward's role as the list names it: its name, or "Deleted role <id>". */
function rewardName(r: Reward): string {
  return r.state === StateDeleted ? t("levels.deletedRole", { id: r.role }) : r.name;
}

const stateLabels: Readonly<Record<string, MessageId>> = {
  [StateAboveBot]: "levels.state.above_bot",
  [StateManaged]: "levels.state.managed",
  [StateDeleted]: "levels.state.deleted",
};

/** One reward: its level, its role, the state when the bot can't give it, Remove. */
function RewardItem({
  reward,
  canEdit,
  busy,
  onRemove,
}: {
  readonly reward: Reward;
  readonly canEdit: boolean;
  readonly busy: boolean;
  readonly onRemove: () => void;
}) {
  const state = stateLabels[reward.state];
  const name = rewardName(reward);
  return (
    <li className="flex min-h-12 flex-wrap items-center gap-x-3 gap-y-1 px-4 py-2">
      <span className="w-20 shrink-0 font-medium text-sm tabular-nums">
        {t("levels.levelLabel", { level: reward.level })}
      </span>
      <span
        className={cn(
          "flex min-w-0 items-center gap-2 text-sm",
          reward.state === StateDeleted && "text-muted-foreground",
        )}
      >
        <RoleDot color={reward.color} />
        <span className="truncate">{name}</span>
      </span>
      {state !== undefined && <Badge variant="destructive">{t(state)}</Badge>}
      {canEdit && (
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          className="ml-auto"
          aria-label={t("levels.remove", { name })}
          disabled={busy}
          onClick={onRemove}
        >
          <Trash2 aria-hidden />
        </Button>
      )}
    </li>
  );
}

function RoleDot({ color }: { readonly color: number }) {
  const css = roleColor(color);
  return (
    <span
      aria-hidden
      className={cn(
        "inline-block size-2.5 shrink-0 rounded-full",
        css === undefined && "bg-muted-foreground",
      )}
      style={css === undefined ? undefined : { backgroundColor: css }}
    />
  );
}

const refusalLabels: Readonly<Record<string, MessageId>> = {
  managed: "levels.refusal.managed",
  above_bot: "levels.refusal.above_bot",
  above_you: "levels.refusal.above_you",
  rewarded: "levels.refusal.rewarded",
};

/** A role as the picker offers it: its name, and why it can't be chosen when it can't. */
function optionText(r: RewardRole): string {
  const reason = refusalLabels[r.refusal];
  if (reason === undefined) {
    return r.name;
  }
  return t("levels.option", { name: r.name, reason: t(reason, { level: r.level }) });
}

/** The level and the role of a new reward; roles the viewer can't add are listed, disabled. */
function AddForm({ rewards }: { readonly rewards: Rewards }) {
  const api = useApi();
  const id = useId();
  const { changed, refused } = useRewardsChange();
  const [level, setLevel] = useState("");
  const [role, setRole] = useState("");
  const add = useMutation({
    mutationFn: (body: AddReward) => api.send<Rewards>("POST", rewardsPath, body),
    onSuccess: async (next) => {
      await changed(next);
      setLevel("");
      setRole("");
    },
    onError: refused,
  });
  const full = rewards.rewards.length >= MaxRewards;
  const n = levelOf(level);
  const chosen = rewards.roles.find((r) => r.id === role && r.refusal === "");
  const ready = !full && n !== undefined && chosen !== undefined && !add.isPending;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (ready) {
      add.mutate({ level: n, role: chosen.id });
    }
  };
  return (
    <form
      onSubmit={submit}
      aria-labelledby={`${id}-title`}
      className="flex flex-col gap-3 rounded-lg border p-4"
    >
      <h2 id={`${id}-title`} className="font-medium text-sm">
        {t("levels.addTitle")}
      </h2>
      <div className="flex flex-wrap items-end gap-3">
        <div className="flex w-24 flex-col gap-1.5">
          <label htmlFor={`${id}-level`} className="text-muted-foreground text-xs">
            {t("levels.level")}
          </label>
          <Input
            id={`${id}-level`}
            type="number"
            inputMode="numeric"
            min={1}
            max={MaxRewardLevel}
            step={1}
            autoComplete="off"
            aria-invalid={level !== "" && n === undefined}
            value={level}
            onChange={(e) => setLevel(e.target.value)}
          />
        </div>
        <div className="flex min-w-48 flex-1 flex-col gap-1.5">
          <label htmlFor={`${id}-role`} className="text-muted-foreground text-xs">
            {t("levels.role")}
          </label>
          <NativeSelect
            id={`${id}-role`}
            className="w-full"
            value={role}
            onChange={(e) => setRole(e.target.value)}
          >
            <NativeSelectOption value="">{t("levels.selectRole")}</NativeSelectOption>
            {rewards.roles.map((r) => (
              <NativeSelectOption key={r.id} value={r.id} disabled={r.refusal !== ""}>
                {optionText(r)}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </div>
        <Button type="submit" disabled={!ready}>
          <Plus aria-hidden />
          {full ? t("levels.full") : t("levels.add")}
        </Button>
      </div>
      {add.isError && <Problem error={add.error} />}
    </form>
  );
}

/** A change that failed: the server's message as it comes (a refusal), near its form. */
function Problem({ error }: { readonly error: unknown }) {
  return (
    <Alert variant="destructive">
      <CircleAlert aria-hidden />
      <AlertTitle className="whitespace-pre-wrap break-words">{errorText(error)}</AlertTitle>
    </Alert>
  );
}
