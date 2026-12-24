import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  type FormEvent,
  type ReactNode,
  type RefObject,
  useEffect,
  useId,
  useRef,
  useState,
} from "react";
import {
  type Channel,
  type ChannelAction,
  type Channels,
  type Lock,
  MaxContains,
  MaxPurge,
  MaxReason,
  type PurgeConfirm,
  type PurgeFilter,
  type PurgePreview,
  type Slowmode,
  StateDone,
  StateRunning,
  type Unlock,
} from "@/api/gen/mod";
import { useApi } from "@/app/api";
import { useInstall, useRecordForm } from "@/app/form-base";
import { fullTime } from "@/app/list";
import { MemberPicker, nameOf, useNames } from "@/app/people";
import { pollEvery } from "@/app/query";
import { t } from "@/app/strings";
import { ConflictNotice, Counter, Labelled, Problem } from "@/components/form";
import { ChannelIcon } from "@/components/picker";
import { PostText } from "@/components/post-text/post-text";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect } from "@/components/ui/native-select";
import { cn } from "@/lib/utils";
import {
  actionKey,
  actionPath,
  activeChannelsKey,
  channelsKey,
  delayText,
  deletedText,
  hasLock,
  historyKey,
  labelOfOnly,
  lockPath,
  onlyLabels,
  previewPath,
  purgePath,
  slowmodePath,
  stateOf,
  unfinished,
  unlockPath,
} from "./channels-model";
import { reasonOffers } from "./model";

// The Channels page's dialogs (ADR 0025 §10): a channel's slowmode, and a purge, which shows what it
// would delete before its Delete. The server refuses in its command's words, shown in the dialog.

export interface ChannelDialogProps {
  /** The channel as it is now, or as it was last seen. */
  readonly channel: Channel;
  /** The channel is no longer listed. */
  readonly gone: boolean;
  /** What the focus returns to. */
  readonly trigger: RefObject<HTMLButtonElement | null>;
  readonly onClose: () => void;
}

const delayOf = (c: Pick<Channel, "delay">) => ({ delay: delayText(c.delay) });
const sameDelay = (a: Pick<Channel, "delay">, b: Pick<Channel, "delay">) => a.delay === b.delay;

/** A channel's slowmode. */
export function SlowmodeDialog({ channel, gone, trigger, onClose }: ChannelDialogProps) {
  const api = useApi();
  const queryClient = useQueryClient();
  const install = useInstall();
  const id = useId();
  const form = useRecordForm<Pick<Channel, "delay">, { delay: string }>({
    current: channel,
    same: sameDelay,
    gone,
    fields: delayOf,
    save: async ({ delay }) => {
      try {
        const body: Slowmode = { delay: delay.trim() };
        const done = await api.send<ChannelAction>("POST", slowmodePath(channel.id), body);
        return { delay: done.delay ?? 0 };
      } finally {
        // After a failure too: it may be in the history.
        void queryClient.invalidateQueries({ queryKey: historyKey });
      }
    },
    onSaved: async ({ delay }) => {
      // Not read again: the bot hears of its own change from Discord a moment later.
      await install<Channels>(channelsKey, (old) =>
        old === undefined
          ? old
          : { channels: old.channels.map((c) => (c.id === channel.id ? { ...c, delay } : c)) },
      );
      onClose();
    },
  });
  return (
    <Dialog
      title={t("mod.slowmode")}
      channel={channel}
      pending={form.saving}
      trigger={trigger}
      onClose={onClose}
      onSubmit={() => form.edited && form.submit()}
      footer={
        <>
          <Cancel pending={form.saving} />
          <Button type="submit" disabled={!form.ready || !form.edited || form.value.delay === ""}>
            {t("mod.save")}
          </Button>
        </>
      }
    >
      <ConflictNotice conflict={form.conflict} onReload={form.reload} />
      <Labelled
        id={id}
        label={t("mod.delay")}
        aside={<Aside id={id} text={t("mod.delayRange")} />}
        errors={undefined}
      >
        <Input
          id={id}
          aria-describedby={`${id}-aside`}
          autoComplete="off"
          maxLength={20}
          value={form.value.delay}
          onChange={(e) => form.change({ delay: e.target.value })}
        />
      </Labelled>
      {form.problem !== null && <Problem error={form.problem} />}
    </Dialog>
  );
}

/** Locking or unlocking a channel: the request, and what became of it when that isn't simply done. */
function useLocking<T>(path: string, onClose: () => void) {
  const api = useApi();
  const queryClient = useQueryClient();
  const reload = () => {
    for (const queryKey of [channelsKey, activeChannelsKey, historyKey]) {
      void queryClient.invalidateQueries({ queryKey });
    }
  };
  const change = useMutation({
    mutationFn: (body: T) => api.send<ChannelAction>("POST", path, body),
    // After a failure too: the channel is no longer as it was shown.
    onSettled: reload,
    onSuccess: (a) => a.state === StateDone && a.kept === 0 && onClose(),
  });
  return { change, reload };
}

/** What is typed about a lock's end and reason. */
export interface LockTerms {
  readonly for: string;
  readonly reason: string;
}

export const noTerms: LockTerms = { for: "", reason: "" };

/** The request's part for the fields; those left empty are left out. */
export function termsOf(f: LockTerms): Lock {
  const time = f.for.trim();
  const reason = f.reason.trim();
  return { ...(time !== "" && { for: time }), ...(reason !== "" && { reason }) };
}

/** How long the reason is, in characters, as it is sent. */
const reasonLength = (f: LockTerms) => [...f.reason.trim()].length;

/** Whether the fields can be sent. */
export function termsFit(f: LockTerms): boolean {
  return reasonLength(f) <= MaxReason;
}

/** How long a lock, or a lockdown, lasts, and why. */
export function LockFields({
  fields,
  forever = t("mod.untilUnlocked"),
  disabled,
  onChange,
}: {
  readonly fields: LockTerms;
  /** What no length means. */
  readonly forever?: string;
  readonly disabled: boolean;
  readonly onChange: (change: Partial<LockTerms>) => void;
}) {
  const id = useId();
  return (
    <fieldset disabled={disabled} className="m-0 flex min-w-0 flex-col gap-4 border-0 p-0">
      <Labelled
        id={`${id}-for`}
        label={t("mod.for")}
        aside={<Aside id={`${id}-for`} text={t("mod.lockRange")} />}
        errors={undefined}
      >
        <Input
          id={`${id}-for`}
          aria-describedby={`${id}-for-aside`}
          autoComplete="off"
          placeholder={forever}
          maxLength={20}
          value={fields.for}
          onChange={(e) => onChange({ for: e.target.value })}
        />
      </Labelled>
      <Labelled
        id={`${id}-reason`}
        label={t("mod.reason")}
        aside={<Counter id={`${id}-reason-aside`} count={reasonLength(fields)} max={MaxReason} />}
        errors={undefined}
      >
        <PostText
          id={`${id}-reason`}
          offers={reasonOffers}
          multiline={false}
          aria-describedby={`${id}-reason-aside`}
          aria-invalid={!termsFit(fields)}
          value={fields.reason}
          onChange={(reason) => onChange({ reason })}
        />
      </Labelled>
    </fieldset>
  );
}

/** Locks a channel, for a while or until it is unlocked; one locked already once more, with that end. */
export function LockDialog({ channel, trigger, onClose }: ChannelDialogProps) {
  const [fields, setFields] = useState(noTerms);
  const { change, reload } = useLocking<Lock>(lockPath(channel.id), onClose);
  const ready = termsFit(fields) && !change.isPending;
  // As it was opened: the lock appears in the channel while the request runs.
  const [title] = useState(() => t(hasLock(channel) ? "mod.lockAgain" : "mod.lock"));
  const frame = { title, channel, pending: change.isPending, trigger, onClose };
  if (change.data !== undefined) {
    return (
      <Dialog {...frame} footer={<AlertDialogCancel>{t("mod.close")}</AlertDialogCancel>}>
        <LockResult action={change.data} onEnd={reload} />
      </Dialog>
    );
  }
  return (
    <Dialog
      {...frame}
      onSubmit={() => ready && change.mutate(termsOf(fields))}
      footer={
        <>
          <Cancel pending={change.isPending} />
          <Button type="submit" disabled={!ready}>
            {title}
          </Button>
        </>
      }
    >
      <LockFields
        fields={fields}
        disabled={change.isPending}
        onChange={(c) => setFields((f) => ({ ...f, ...c }))}
      />
      {change.isError && <Problem error={change.error} />}
    </Dialog>
  );
}

/** What unlocking takes: a channel of the page's list, or a locked one of the Active page's. */
interface UnlockDialogProps extends Omit<ChannelDialogProps, "channel" | "gone"> {
  readonly channel: Pick<Channel, "id" | "name" | "type">;
}

/** Unlocks a channel. */
export function UnlockDialog({ channel, trigger, onClose }: UnlockDialogProps) {
  const { change, reload } = useLocking<Unlock>(unlockPath(channel.id), onClose);
  const frame = { title: t("mod.unlock"), channel, pending: change.isPending, trigger, onClose };
  if (change.data !== undefined) {
    return (
      <Dialog {...frame} footer={<AlertDialogCancel>{t("mod.close")}</AlertDialogCancel>}>
        <LockResult action={change.data} onEnd={reload} />
      </Dialog>
    );
  }
  return (
    <Dialog
      {...frame}
      onSubmit={() => !change.isPending && change.mutate({})}
      footer={
        <>
          <Cancel pending={change.isPending} />
          <Button type="submit" disabled={change.isPending}>
            {t("mod.unlock")}
          </Button>
        </>
      }
    >
      {change.isError && <Problem error={change.error} />}
    </Dialog>
  );
}

/** What became of a lock or unlock, followed until it ends. */
function LockResult({
  action,
  onEnd,
}: {
  readonly action: ChannelAction;
  readonly onEnd: () => void;
}) {
  const now = useAction(action);
  useEnded(action, now, onEnd);
  const state = stateOf(now);
  return (
    <div role="status" className="flex flex-col gap-1 text-sm">
      <span className={cn(state.bad ? "text-destructive" : "text-muted-foreground")}>
        {state.text}
      </span>
      {now.kept > 0 && <span>{t("mod.lockKept", { count: now.kept })}</span>}
    </div>
  );
}

/** What is typed in the purge's form. */
interface PurgeFields {
  readonly count: string;
  readonly member: readonly string[]; // one at most
  readonly only: string;
  readonly contains: string;
  readonly after: string;
  readonly before: string;
}

const noFields: PurgeFields = {
  count: "",
  member: [],
  only: "",
  contains: "",
  after: "",
  before: "",
};

/** The request for the fields; those left empty are left out. */
function filterOf(f: PurgeFields): PurgeFilter {
  const [member] = f.member;
  const after = f.after.trim();
  const before = f.before.trim();
  return {
    ...(f.count !== "" && { count: Number(f.count) }),
    ...(member !== undefined && { member }),
    ...(f.only !== "" && { only: f.only }),
    ...(f.contains !== "" && { contains: f.contains }),
    ...(after !== "" && { after }),
    ...(before !== "" && { before }),
  };
}

/** Whether the form may be sent: a count in range, or none with where to stop. */
function complete(f: PurgeFields): boolean {
  return f.count === "" ? f.after.trim() !== "" : /^\d+$/.test(f.count) && inRange(Number(f.count));
}

const inRange = (n: number) => n >= 1 && n <= MaxPurge;

/** A purge of a channel: which messages, then what that finds, then what became of it. */
export function PurgeDialog({ channel, trigger, onClose }: ChannelDialogProps) {
  const api = useApi();
  const queryClient = useQueryClient();
  const [fields, setFields] = useState(noFields);
  const reload = () => void queryClient.invalidateQueries({ queryKey: historyKey });
  const preview = useMutation({
    mutationFn: (f: PurgeFields) =>
      api.send<PurgePreview>("POST", previewPath(channel.id), filterOf(f)),
  });
  const purge = useMutation({
    mutationFn: (token: string) => {
      const body: PurgeConfirm = { token };
      return api.send<ChannelAction>("POST", purgePath(channel.id), body);
    },
    // After a failure too: one without a clear answer may have been done.
    onSettled: reload,
  });
  const pending = preview.isPending || purge.isPending;
  const frame = { title: t("mod.purge"), channel, pending, trigger, onClose };

  if (purge.data !== undefined) {
    return (
      <Dialog {...frame} footer={<AlertDialogCancel>{t("mod.close")}</AlertDialogCancel>}>
        <PurgeResult action={purge.data} onEnd={reload} />
      </Dialog>
    );
  }
  if (preview.data !== undefined) {
    const { token } = preview.data;
    return (
      <Dialog
        {...frame}
        footer={
          <>
            <BackButton
              disabled={pending}
              onClick={() => {
                preview.reset();
                purge.reset();
              }}
            />
            {/* Used once, whatever came of it: the next Delete takes a new preview. */}
            <DeleteButton
              key={token}
              disabled={pending || purge.isError}
              onClick={() => purge.mutate(token)}
            />
          </>
        }
      >
        <Preview preview={preview.data} fields={preview.variables} />
        {purge.isError && <Problem error={purge.error} />}
      </Dialog>
    );
  }
  return (
    <Dialog
      {...frame}
      onSubmit={() => complete(fields) && !pending && preview.mutate(fields)}
      footer={
        <>
          <Cancel pending={pending} />
          <Button type="submit" disabled={pending || !complete(fields)}>
            {t("mod.preview")}
          </Button>
        </>
      }
    >
      <PurgeForm
        fields={fields}
        disabled={pending}
        onChange={(c) => setFields((f) => ({ ...f, ...c }))}
      />
      {preview.isError && <Problem error={preview.error} />}
    </Dialog>
  );
}

interface ButtonProps {
  readonly disabled: boolean;
  readonly onClick: () => void;
}

/** Back, which takes the focus from Preview: a second Enter goes back rather than deletes. */
function BackButton({ disabled, onClick }: ButtonProps) {
  const button = useRef<HTMLButtonElement>(null);
  useEffect(() => button.current?.focus(), []);
  return (
    <Button ref={button} type="button" variant="outline" disabled={disabled} onClick={onClick}>
      {t("mod.back")}
    </Button>
  );
}

/** How long Delete stays off once shown. */
export const armMs = 600;

/** Delete, where Preview was: off at first, so a double click on Preview can't press it. */
function DeleteButton({ disabled, onClick }: ButtonProps) {
  const [armed, setArmed] = useState(false);
  useEffect(() => {
    const timer = setTimeout(() => setArmed(true), armMs);
    return () => clearTimeout(timer);
  }, []);
  return (
    <Button type="button" variant="destructive" disabled={disabled || !armed} onClick={onClick}>
      {t("mod.delete")}
    </Button>
  );
}

function PurgeForm({
  fields,
  disabled,
  onChange,
}: {
  readonly fields: PurgeFields;
  readonly disabled: boolean;
  readonly onChange: (change: Partial<PurgeFields>) => void;
}) {
  const id = useId();
  const people = useNames(fields.member, {}, true);
  const badCount = fields.count !== "" && !inRange(Number(fields.count));
  const text = (name: "contains" | "after" | "before", label: string, placeholder?: string) => (
    <Labelled id={`${id}-${name}`} label={label} errors={undefined}>
      <Input
        id={`${id}-${name}`}
        autoComplete="off"
        placeholder={placeholder}
        maxLength={name === "contains" ? MaxContains : 200}
        value={fields[name]}
        onChange={(e) => onChange({ [name]: e.target.value })}
      />
    </Labelled>
  );
  return (
    <fieldset disabled={disabled} className="m-0 flex min-w-0 flex-col gap-4 border-0 p-0">
      <div className="grid grid-cols-2 gap-4">
        <Labelled
          id={`${id}-count`}
          label={t("mod.count")}
          aside={<Aside id={`${id}-count`} text={t("mod.countRange", { max: MaxPurge })} />}
          errors={undefined}
        >
          <Input
            id={`${id}-count`}
            inputMode="numeric"
            autoComplete="off"
            maxLength={3}
            aria-invalid={badCount || undefined}
            aria-describedby={`${id}-count-aside`}
            value={fields.count}
            onChange={(e) => onChange({ count: e.target.value.replace(/\D/g, "") })}
          />
        </Labelled>
        <Labelled id={`${id}-only`} label={t("mod.only")} errors={undefined}>
          <NativeSelect
            id={`${id}-only`}
            className="w-full"
            value={fields.only}
            onChange={(e) => onChange({ only: e.target.value })}
          >
            <option value="">{t("mod.onlyAny")}</option>
            {Object.keys(onlyLabels).map((o) => (
              <option key={o} value={o}>
                {labelOfOnly(o)}
              </option>
            ))}
          </NativeSelect>
        </Labelled>
      </div>
      <Labelled id={`${id}-member`} label={t("mod.member")} group errors={undefined}>
        <MemberPicker
          id={`${id}-member`}
          labelId={`${id}-member-label`}
          value={fields.member}
          people={people}
          max={1}
          onChange={(member) => onChange({ member })}
        />
      </Labelled>
      {text("contains", t("mod.contains"))}
      {text("after", t("mod.after"), t("mod.messageLink"))}
      {text("before", t("mod.before"), t("mod.messageLink"))}
    </fieldset>
  );
}

/** What the purge would delete: how many, their times, and what it was limited to. */
function Preview({
  preview: p,
  fields,
}: {
  readonly preview: PurgePreview;
  readonly fields: PurgeFields;
}) {
  const people = useNames(fields.member, {}, true);
  const [member] = fields.member;
  const kept =
    p.kept === "age"
      ? t("mod.kept.age")
      : p.kept === "scan" && t("mod.kept.scan", { count: p.scanned });
  return (
    <div className="flex min-w-0 flex-col gap-3 text-sm">
      <p role="status" className="font-medium text-base">
        {t("mod.messages", { count: p.count })}
      </p>
      <dl className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5">
        <Fact label={t("mod.newest")} value={fullTime(p.to)} />
        <Fact label={t("mod.oldest")} value={fullTime(p.from)} />
        {member !== undefined && <Fact label={t("mod.member")} value={nameOf(people, member)} />}
        {fields.only !== "" && <Fact label={t("mod.only")} value={labelOfOnly(fields.only)} />}
        {fields.contains !== "" && <Fact label={t("mod.contains")} value={fields.contains} />}
      </dl>
      {kept !== false && <p className="text-muted-foreground">{kept}</p>}
    </div>
  );
}

function Fact({ label, value }: { readonly label: string; readonly value: string }) {
  return (
    <>
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="min-w-0 break-words">{value}</dd>
    </>
  );
}

/** How often a running action is read again. */
export const runningPollMs = 2000;

/** The action as it is now: one still running is read until it ends. */
function useAction(action: ChannelAction): ChannelAction {
  const api = useApi();
  const { data } = useQuery({
    queryKey: actionKey(action.id),
    queryFn: ({ signal }) => api.get<ChannelAction>(actionPath(action.id), signal),
    initialData: action,
    enabled: (q) => unfinished(q.state.data ?? action),
    refetchInterval: pollEvery(runningPollMs),
  });
  return data;
}

/** Calls onEnd when an action that was running has ended. */
function useEnded(action: ChannelAction, now: ChannelAction, onEnd: () => void) {
  const ended = action.state === StateRunning && now.state !== StateRunning;
  // biome-ignore lint/correctness/useExhaustiveDependencies: once, when it ends
  useEffect(() => {
    if (ended) {
      onEnd();
    }
  }, [ended]);
}

/** What became of a purge, followed until it ends. */
function PurgeResult({
  action,
  onEnd,
}: {
  readonly action: ChannelAction;
  readonly onEnd: () => void;
}) {
  const now = useAction(action);
  const state = stateOf(now);
  useEnded(action, now, onEnd);
  return (
    <div role="status" className="flex flex-col gap-1 text-sm">
      {now.purge !== null && (
        <span className="font-medium text-base">{deletedText(now, now.purge)}</span>
      )}
      <span className={cn(state.bad ? "text-destructive" : "text-muted-foreground")}>
        {state.text}
      </span>
    </div>
  );
}

function Aside({ id, text }: { readonly id: string; readonly text: string }) {
  return (
    <span id={`${id}-aside`} className="text-muted-foreground text-xs tabular-nums">
      {text}
    </span>
  );
}

export function Cancel({ pending }: { readonly pending: boolean }) {
  return (
    <AlertDialogCancel type="button" disabled={pending}>
      {t("mod.cancel")}
    </AlertDialogCancel>
  );
}

interface DialogProps {
  readonly title: string;
  /** What it is about; absent for the whole server. */
  readonly channel?: Pick<Channel, "name" | "type">;
  readonly pending: boolean;
  readonly trigger: RefObject<HTMLButtonElement | null>;
  readonly onClose: () => void;
  readonly onSubmit?: () => void;
  readonly footer: ReactNode;
  readonly children: ReactNode;
}

/** A dialog about a channel, or the whole server. It stays open while a request runs and when it fails. */
export function Dialog({
  title,
  channel,
  pending,
  trigger,
  onClose,
  onSubmit,
  footer,
  children,
}: DialogProps) {
  const send = (e: FormEvent) => {
    e.preventDefault();
    onSubmit?.();
  };
  return (
    <AlertDialog open onOpenChange={(open) => !open && !pending && onClose()}>
      <AlertDialogContent
        aria-describedby={undefined}
        className="sm:max-w-md"
        onCloseAutoFocus={(e) => {
          e.preventDefault();
          trigger.current?.focus();
        }}
      >
        <form onSubmit={send} className="flex min-w-0 flex-col gap-4">
          <div className="flex min-w-0 flex-col gap-1">
            <AlertDialogTitle>{title}</AlertDialogTitle>
            {channel !== undefined && (
              <span className="flex min-w-0 items-center gap-1.5 text-sm">
                <ChannelIcon type={channel.type} />
                <span className="truncate">{channel.name}</span>
              </span>
            )}
          </div>
          {children}
          <AlertDialogFooter>{footer}</AlertDialogFooter>
        </form>
      </AlertDialogContent>
    </AlertDialog>
  );
}
