import { useMutation, useQueryClient } from "@tanstack/react-query";
import {
  Ban as BanIcon,
  CalendarClock,
  ChevronDown,
  DoorOpen,
  Eraser,
  NotebookPen,
  Pencil,
  Timer,
  TimerOff,
  TriangleAlert,
  Undo2,
} from "lucide-react";
import {
  type ComponentType,
  type FormEvent,
  type ReactNode,
  type RefObject,
  useId,
  useRef,
  useState,
} from "react";
import { Link } from "react-router";
import {
  ActionBan,
  ActionKick,
  ActionNote,
  type ActionResult,
  ActionSoftban,
  ActionTempban,
  ActionTimeout,
  ActionUnban,
  ActionUntimeout,
  ActionWarn,
  type Ban,
  type Case,
  ChangeLiftUnknown,
  ChangeNotLifted,
  CodeDiscordNoAnswer,
  type EditReason,
  type Kick,
  type Lift,
  MaxReason,
  type Note,
  PathBan,
  PathKick,
  PathNote,
  PathSoftban,
  PathTempban,
  PathTimeout,
  PathUnban,
  PathUntimeout,
  PathWarn,
  ProblemCaseNotRecorded,
  ProblemDMNotRecorded,
  type Tempban,
  type Timeout,
  type Warn,
} from "@/api/gen/mod";
import type { Person } from "@/api/gen/people";
import { ApiError, useApi } from "@/app/api";
import { useInstall, useRecordForm, useReread } from "@/app/form-base";
import { onceId } from "@/app/once";
import { PersonName, useNames } from "@/app/people";
import type { MemberPanelProps } from "@/app/sections";
import { type MessageId, t } from "@/app/strings";
import { DurationInput } from "@/components/duration-input";
import { ChangedBy, Check, ConflictNotice, Counter, Labelled, Problem } from "@/components/form";
import { PostText } from "@/components/post-text/post-text";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { caseReasonOffers } from "./channels-model";
import {
  activeKey,
  capBan,
  capKick,
  capTimeout,
  capWarn,
  caseKey,
  casePath,
  changeLabels,
  dmLabels,
  labelOf,
  memberActionPath,
  reasonPath,
} from "./model";
import { SavedReasonsButton } from "./reason";

// The moderation actions (ADR 0025 §10): the Actions menu of a member page and a case, a dialog per
// action, and a case's Edit reason. An action the viewer may not take isn't listed. The server
// refuses in its command's words, shown in the dialog.

/** What an action's dialog gets. */
export interface ActionDialogProps {
  readonly userId: string;
  readonly person: Person | undefined;
  /** What the focus returns to. */
  readonly trigger: RefObject<HTMLButtonElement | null>;
  readonly onDone: (result: ActionResult) => void;
  readonly onClose: () => void;
}

interface Action {
  readonly label: MessageId;
  /** The capability it takes. */
  readonly cap: string;
  readonly icon: ComponentType<{ "aria-hidden"?: boolean }>;
  readonly dialog: ComponentType<ActionDialogProps>;
}

/** The actions about a person by name, in the menu's order. A new one is its entry here. */
const actions: ReadonlyMap<string, Action> = new Map([
  [ActionWarn, { label: "mod.action.warn", cap: capWarn, icon: TriangleAlert, dialog: WarnDialog }],
  [ActionNote, { label: "mod.action.note", cap: capWarn, icon: NotebookPen, dialog: NoteDialog }],
  [
    ActionTimeout,
    { label: "mod.action.timeout", cap: capTimeout, icon: Timer, dialog: TimeoutDialog },
  ],
  [
    ActionUntimeout,
    { label: "mod.action.untimeout", cap: capTimeout, icon: TimerOff, dialog: UntimeoutDialog },
  ],
  [ActionKick, { label: "mod.action.kick", cap: capKick, icon: DoorOpen, dialog: KickDialog }],
  [ActionBan, { label: "mod.action.ban", cap: capBan, icon: BanIcon, dialog: BanDialog }],
  [
    ActionTempban,
    { label: "mod.action.tempban", cap: capBan, icon: CalendarClock, dialog: TempbanDialog },
  ],
  [
    ActionSoftban,
    { label: "mod.action.softban", cap: capBan, icon: Eraser, dialog: SoftbanDialog },
  ],
  [ActionUnban, { label: "mod.action.unban", cap: capBan, icon: Undo2, dialog: UnbanDialog }],
]);

/** The member page's Actions. */
export function MemberActions({ userId, can }: MemberPanelProps) {
  const allowed = [...actions].filter(([, { cap }]) => can(cap)).map(([name]) => name);
  return <ActionsMenu userId={userId} person={undefined} allowed={allowed} />;
}

/** The Actions menu about a person (looked up when a dialog opens, if not known), with what the last
 * action did beside it; nothing when none of `allowed` is an action about a person. */
export function ActionsMenu({
  userId,
  person,
  allowed,
}: {
  readonly userId: string;
  readonly person: Person | undefined;
  readonly allowed: readonly string[];
}) {
  const [open, setOpen] = useState("");
  const [result, setResult] = useState<ActionResult | undefined>();
  const trigger = useRef<HTMLButtonElement>(null);
  // Choosing an item moves the focus into its dialog; closing the menu without one returns it.
  const chose = useRef(false);
  const listed = [...actions].filter(([name]) => allowed.includes(name));
  if (listed.length === 0) {
    return null;
  }
  const Dialog = actions.get(open)?.dialog;
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button ref={trigger} type="button" variant="outline" size="sm">
            {t("mod.actions")}
            <ChevronDown aria-hidden />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent
          align="start"
          onCloseAutoFocus={(e) => {
            if (chose.current) {
              e.preventDefault();
              chose.current = false;
            }
          }}
        >
          {listed.map(([name, { label, icon: Icon }]) => (
            <DropdownMenuItem
              key={name}
              onSelect={() => {
                chose.current = true;
                setResult(undefined);
                setOpen(name);
              }}
            >
              <Icon aria-hidden />
              {t(label)}
            </DropdownMenuItem>
          ))}
        </DropdownMenuContent>
      </DropdownMenu>
      {result !== undefined && <Result result={result} />}
      {Dialog !== undefined && (
        <Dialog
          userId={userId}
          person={person}
          trigger={trigger}
          onDone={(r) => {
            setResult(r);
            setOpen("");
          }}
          onClose={() => setOpen("")}
        />
      )}
    </div>
  );
}

/** What an action did: its case, what became of its DM, and what couldn't be recorded. */
export function Result({ result }: { readonly result: ActionResult }) {
  return (
    <span role="status" className="flex flex-wrap items-center gap-x-2 text-sm">
      {result.case !== null && (
        <Link to={casePath(result.case)} className="font-medium underline underline-offset-4">
          {t("mod.case", { number: result.case })}
        </Link>
      )}
      {result.change !== "" && (
        <span
          className={
            result.change === ChangeNotLifted || result.change === ChangeLiftUnknown
              ? "text-destructive"
              : "text-muted-foreground"
          }
        >
          {labelOf(changeLabels, result.change)}
        </span>
      )}
      {result.dm !== "" && (
        <span className={result.dm === "failed" ? "text-destructive" : "text-muted-foreground"}>
          {t("mod.dmState", { state: labelOf(dmLabels, result.dm) })}
        </span>
      )}
      {result.problem === ProblemCaseNotRecorded && (
        <span className="text-destructive">{t("mod.caseNotRecorded")}</span>
      )}
      {result.problem === ProblemDMNotRecorded && (
        <span className="text-destructive">{t("mod.dmNotRecorded")}</span>
      )}
    </span>
  );
}

function WarnDialog(props: ActionDialogProps) {
  const [dm, setDM] = useState(true);
  const id = useId();
  return (
    <ActionForm
      {...props}
      path={memberActionPath(PathWarn, props.userId)}
      title={t("mod.action.warn")}
      label={t("mod.reason")}
      body={(reason, once): Warn => ({ reason, dm, once })}
    >
      <Check id={`${id}-dm`} label={t("mod.dm")} value={dm} onChange={setDM} />
    </ActionForm>
  );
}

function NoteDialog(props: ActionDialogProps) {
  return (
    <ActionForm
      {...props}
      path={memberActionPath(PathNote, props.userId)}
      title={t("mod.action.note")}
      label={t("mod.text")}
      body={(text, once): Note => ({ text, once })}
      saved={false}
    />
  );
}

/** A dialog's field for a duration. */
function DurationField({
  id,
  label,
  value,
  onChange,
}: {
  readonly id: string;
  readonly label: MessageId;
  readonly value: string;
  readonly onChange: (value: string) => void;
}) {
  return (
    <Labelled id={id} label={t(label)} errors={undefined}>
      <DurationInput
        id={id}
        value={value}
        onChange={onChange}
        invalid={false}
        describedBy={undefined}
      />
    </Labelled>
  );
}

/** Times a member out; for one timed out already it sets another end. */
function TimeoutDialog(props: ActionDialogProps) {
  const [duration, setDuration] = useState("");
  const [dm, setDM] = useState(true);
  const id = useId();
  return (
    <ActionForm
      {...props}
      path={memberActionPath(PathTimeout, props.userId)}
      title={t("mod.action.timeout")}
      label={t("mod.reason")}
      body={(reason, once): Timeout => ({ duration: duration.trim(), reason, dm, once })}
      optional
      ready={duration.trim() !== ""}
      focus={`${id}-duration`}
      lead={
        <DurationField
          id={`${id}-duration`}
          label="mod.duration"
          value={duration}
          onChange={setDuration}
        />
      }
    >
      <Check id={`${id}-dm`} label={t("mod.dm")} value={dm} onChange={setDM} />
    </ActionForm>
  );
}

export function UntimeoutDialog(props: ActionDialogProps) {
  return <LiftDialog {...props} path={PathUntimeout} title="mod.action.untimeout" />;
}

export function UnbanDialog(props: ActionDialogProps) {
  return <LiftDialog {...props} path={PathUnban} title="mod.action.unban" />;
}

/** Ends a timeout or a ban: a reason, and no DM. */
function LiftDialog({
  path,
  title,
  ...props
}: ActionDialogProps & { readonly path: string; readonly title: MessageId }) {
  return (
    <ActionForm
      {...props}
      path={memberActionPath(path, props.userId)}
      title={t(title)}
      label={t("mod.reason")}
      body={(reason, once): Lift => ({ reason, once })}
      optional
    />
  );
}

function KickDialog(props: ActionDialogProps) {
  const [dm, setDM] = useState(true);
  const id = useId();
  return (
    <ActionForm
      {...props}
      path={memberActionPath(PathKick, props.userId)}
      title={t("mod.action.kick")}
      label={t("mod.reason")}
      body={(reason, once): Kick => ({ reason, dm, once })}
      optional
      destructive
    >
      <Check id={`${id}-dm`} label={t("mod.dm")} value={dm} onChange={setDM} />
    </ActionForm>
  );
}

function BanDialog(props: ActionDialogProps) {
  return <BanForm {...props} path={PathBan} title="mod.action.ban" />;
}

function SoftbanDialog(props: ActionDialogProps) {
  return <BanForm {...props} path={PathSoftban} title="mod.action.softban" deletes="1d" />;
}

/** Bans for a time; for someone banned so already it moves the end, which needs no DM. */
function TempbanDialog(props: ActionDialogProps) {
  return <BanForm {...props} path={PathTempban} title="mod.action.tempban" timed />;
}

/** A ban, with its duration when `timed`; `deletes` is the history it deletes at first. */
function BanForm({
  path,
  title,
  deletes: initial = "",
  timed = false,
  ...props
}: ActionDialogProps & {
  readonly path: string;
  readonly title: MessageId;
  readonly deletes?: string;
  readonly timed?: boolean;
}) {
  const [duration, setDuration] = useState("");
  const [deletes, setDeletes] = useState(initial);
  const [dm, setDM] = useState(true);
  const id = useId();
  return (
    <ActionForm
      {...props}
      path={memberActionPath(path, props.userId)}
      title={t(title)}
      label={t("mod.reason")}
      body={(reason, once): Ban | Tempban => ({
        ...(timed ? { duration: duration.trim() } : {}),
        reason,
        deleteMessages: deletes.trim(),
        dm,
        once,
      })}
      optional
      destructive
      ready={!timed || duration.trim() !== ""}
      {...(timed && {
        focus: `${id}-duration`,
        lead: (
          <DurationField
            id={`${id}-duration`}
            label="mod.duration"
            value={duration}
            onChange={setDuration}
          />
        ),
      })}
    >
      <DurationField
        id={`${id}-delete`}
        label="mod.deleteMessages"
        value={deletes}
        onChange={setDeletes}
      />
      <Check id={`${id}-dm`} label={t("mod.dm")} value={dm} onChange={setDM} />
    </ActionForm>
  );
}

/** The dialog of an action about a person: who, its text, and the action's own fields. */
function ActionForm({
  userId,
  person,
  path,
  title,
  label,
  body,
  ready = true,
  children,
  trigger,
  onDone,
  onClose,
  ...text
}: ActionDialogProps & {
  readonly path: string;
  readonly title: string;
  readonly label: string;
  /** The request; `once` is the dialog's ID, the same for each press. */
  readonly body: (text: string, once: string) => unknown;
  /** Whether the action's own fields are filled in. */
  readonly ready?: boolean;
} & TextOptions) {
  const api = useApi();
  const queryClient = useQueryClient();
  const reload = useReloadCases();
  const [once] = useState(onceId);
  const [value, setValue] = useState("");
  const named = useNames([userId], person === undefined ? {} : { [userId]: person }, true);
  const act = useMutation({
    mutationFn: (text: string) => api.send<ActionResult>("POST", path, body(text, once)),
    onSuccess: onDone,
    // After a failure too: one without a clear answer may have been done.
    onSettled: () => {
      reload();
      // The case the page shows may be the temporary ban this one changed.
      void queryClient.invalidateQueries({ queryKey: ["mod", "case"] });
      void queryClient.invalidateQueries({ queryKey: activeKey });
    },
  });
  // It may have been done, and sending it again gets the same answer: whoever has looked opens the
  // dialog again.
  const unknown = act.error instanceof ApiError && act.error.code === CodeDiscordNoAnswer;
  return (
    <TextDialog
      title={title}
      label={label}
      value={value}
      onChange={setValue}
      ready={ready && !unknown}
      submit={title}
      pending={act.isPending}
      error={act.error}
      trigger={trigger}
      onSubmit={act.mutate}
      onClose={onClose}
      about={<PersonName id={userId} person={named[userId]} />}
      {...text}
    >
      {children}
    </TextDialog>
  );
}

/** A case's Edit reason. */
export function EditReasonButton({ c }: { readonly c: Case }) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  return (
    <>
      <Button ref={trigger} type="button" variant="outline" size="sm" onClick={() => setOpen(true)}>
        <Pencil aria-hidden />
        {t("mod.editReason")}
      </Button>
      {open && <ReasonDialog c={c} trigger={trigger} onClose={() => setOpen(false)} />}
    </>
  );
}

const reasonOf = (c: Case) => ({ reason: c.reason });
const sameReason = (a: Case, b: Case) => a.reason === b.reason;

function ReasonDialog({
  c,
  trigger,
  onClose,
}: {
  readonly c: Case;
  readonly trigger: RefObject<HTMLButtonElement | null>;
  readonly onClose: () => void;
}) {
  const api = useApi();
  const queryClient = useQueryClient();
  const install = useInstall();
  const reload = useReloadCases();
  const key = caseKey(c.number);
  const form = useRecordForm({
    current: c,
    same: sameReason,
    reread: useReread<Case>(key),
    fields: reasonOf,
    save: async ({ reason }, base) => {
      try {
        const body: EditReason = { reason: reason.trim(), baseReason: base.reason };
        return await api.send<Case>("PATCH", reasonPath(c.number), body);
      } catch (err) {
        // One without a clear answer may have been saved.
        void queryClient.invalidateQueries({ queryKey: key });
        throw err;
      } finally {
        reload();
      }
    },
    onSaved: async (next) => {
      await install<Case>(key, () => next);
      onClose();
    },
  });
  return (
    <TextDialog
      title={t("mod.editReason")}
      label={t("mod.reason")}
      value={form.value.reason}
      onChange={(reason) => form.change({ reason })}
      ready={form.ready && form.value.reason.trim() !== form.base.reason}
      submit={t("mod.save")}
      pending={form.saving}
      error={form.problem}
      trigger={trigger}
      onSubmit={form.submit}
      onClose={onClose}
    >
      <ConflictNotice
        conflict={form.conflict}
        onReload={form.reload}
        detail={(now) =>
          now.reasonEditedAt !== null && (
            <ChangedBy by={now.reasonEditedBy} people={now.people} at={now.reasonEditedAt} />
          )
        }
      />
    </TextDialog>
  );
}

/** Loads the case lists again, the member page's included. */
function useReloadCases() {
  const queryClient = useQueryClient();
  return () => {
    void queryClient.invalidateQueries({ queryKey: ["mod", "cases"] });
  };
}

/** What a dialog's text may have around it. */
interface TextOptions {
  /** Whether it is a reason, which a saved one may fill in: true by default. */
  readonly saved?: boolean;
  /** The text may be left empty. */
  readonly optional?: boolean;
  readonly destructive?: boolean;
  /** The fields before the text, and those after it. */
  readonly lead?: ReactNode;
  readonly children?: ReactNode;
  /** The ID of the field that gets the focus first; the text without it. */
  readonly focus?: string;
}

/** A dialog around one text, at most MaxReason characters. It stays open while the request
 * runs and when it fails. */
function TextDialog({
  title,
  about,
  label,
  value,
  onChange,
  ready: allowed,
  submit,
  pending,
  error,
  trigger,
  onSubmit,
  onClose,
  saved = true,
  optional = false,
  destructive = false,
  lead,
  children,
  focus,
}: {
  readonly title: string;
  readonly about?: ReactNode;
  readonly label: string;
  readonly value: string;
  readonly onChange: (value: string) => void;
  /** Whether it may be sent, the text's length aside. */
  readonly ready: boolean;
  readonly submit: string;
  readonly pending: boolean;
  readonly error: unknown;
  readonly trigger: RefObject<HTMLButtonElement | null>;
  readonly onSubmit: (text: string) => void;
  readonly onClose: () => void;
} & TextOptions) {
  const id = useId();
  const field = useRef<HTMLElement>(null);
  const text = value.trim();
  const count = [...text].length;
  const ready = allowed && (optional || count > 0) && count <= MaxReason && !pending;
  const send = (e: FormEvent) => {
    e.preventDefault();
    if (ready) {
      onSubmit(text);
    }
  };
  return (
    <AlertDialog open onOpenChange={(open) => !open && !pending && onClose()}>
      <AlertDialogContent
        aria-describedby={undefined}
        className="sm:max-w-md"
        onOpenAutoFocus={(e) => {
          e.preventDefault();
          const first = focus === undefined ? null : document.getElementById(focus);
          (first ?? field.current)?.focus();
        }}
        onCloseAutoFocus={(e) => {
          e.preventDefault();
          trigger.current?.focus();
        }}
      >
        <form onSubmit={send} className="flex min-w-0 flex-col gap-4">
          <div className="flex min-w-0 flex-col gap-1">
            <AlertDialogTitle>{title}</AlertDialogTitle>
            {about}
          </div>
          {lead}
          <Labelled
            id={id}
            label={label}
            aside={
              <span className="flex items-baseline gap-2">
                {saved && <SavedReasonsButton field={field} />}
                <Counter id={`${id}-aside`} count={count} max={MaxReason} />
              </span>
            }
            errors={undefined}
          >
            <PostText
              id={id}
              offers={caseReasonOffers}
              ref={field}
              aria-describedby={`${id}-aside`}
              aria-invalid={count > MaxReason}
              value={value}
              onChange={onChange}
              className="max-h-[40vh] min-h-24"
            />
          </Labelled>
          {children}
          {error !== null && <Problem error={error} />}
          <AlertDialogFooter>
            <AlertDialogCancel type="button" disabled={pending}>
              {t("mod.cancel")}
            </AlertDialogCancel>
            <Button
              type="submit"
              variant={destructive ? "destructive" : "default"}
              disabled={!ready}
            >
              {submit}
            </Button>
          </AlertDialogFooter>
        </form>
      </AlertDialogContent>
    </AlertDialog>
  );
}
