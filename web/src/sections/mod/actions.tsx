import { useMutation, useQueryClient } from "@tanstack/react-query";
import { CalendarClock, ChevronDown, NotebookPen, Pencil, TriangleAlert } from "lucide-react";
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
  ActionNote,
  type ActionResult,
  ActionTempban,
  ActionWarn,
  type Case,
  ChangeEnd,
  type EditReason,
  MaxReason,
  type Note,
  PathNote,
  PathTempban,
  PathWarn,
  ProblemCaseNotRecorded,
  ProblemDMNotRecorded,
  type Tempban,
  type Warn,
} from "@/api/gen/mod";
import type { Person } from "@/api/gen/people";
import { useApi } from "@/app/api";
import { useInstall, useRecordForm, useReread } from "@/app/form-base";
import { onceId } from "@/app/once";
import { PersonName, useNames } from "@/app/people";
import type { MemberPanelProps } from "@/app/sections";
import { type MessageId, t } from "@/app/strings";
import { DurationInput } from "@/components/duration-input";
import { ChangedBy, Check, ConflictNotice, Counter, Labelled, Problem } from "@/components/form";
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
import { Textarea } from "@/components/ui/textarea";
import {
  capBan,
  capWarn,
  caseKey,
  casePath,
  dmLabels,
  labelOf,
  memberActionPath,
  reasonPath,
} from "./model";

// The moderation actions (ADR 0025 §10): the Actions menu of a member page and a case, a dialog per
// action, and a case's Edit reason. An action the viewer may not take isn't listed. The server
// refuses in its command's words, shown in the dialog.

/** What an action's dialog gets. */
interface ActionDialogProps {
  readonly userId: string;
  readonly person: Person | undefined;
  /** What the focus returns to. */
  readonly trigger: RefObject<HTMLButtonElement | null>;
  readonly onDone: (result: ActionResult) => void;
  readonly onClose: () => void;
}

interface Action {
  readonly label: MessageId;
  readonly icon: ComponentType<{ "aria-hidden"?: boolean }>;
  readonly dialog: ComponentType<ActionDialogProps>;
}

/** The actions about a person by name, in the menu's order. A new one is its entry here. */
const actions: ReadonlyMap<string, Action> = new Map([
  [ActionWarn, { label: "mod.action.warn", icon: TriangleAlert, dialog: WarnDialog }],
  [ActionNote, { label: "mod.action.note", icon: NotebookPen, dialog: NoteDialog }],
  [ActionTempban, { label: "mod.action.tempban", icon: CalendarClock, dialog: TempbanDialog }],
]);

/** The member page's Actions. */
export function MemberActions({ userId, can }: MemberPanelProps) {
  const allowed = [
    ...(can(capWarn) ? [ActionWarn, ActionNote] : []),
    ...(can(capBan) ? [ActionTempban] : []),
  ];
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
function Result({ result }: { readonly result: ActionResult }) {
  return (
    <span role="status" className="flex flex-wrap items-center gap-x-2 text-sm">
      {result.case !== null && (
        <Link to={casePath(result.case)} className="font-medium underline underline-offset-4">
          {t("mod.case", { number: result.case })}
        </Link>
      )}
      {result.change === ChangeEnd && (
        <span className="text-muted-foreground">{t("mod.endChanged")}</span>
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
    />
  );
}

/** Bans for a time; for someone banned so already it moves the end, which needs no DM. */
function TempbanDialog(props: ActionDialogProps) {
  const [duration, setDuration] = useState("");
  const [deletes, setDeletes] = useState("");
  const [dm, setDM] = useState(true);
  const id = useId();
  return (
    <ActionForm
      {...props}
      path={memberActionPath(PathTempban, props.userId)}
      title={t("mod.action.tempban")}
      label={t("mod.reason")}
      body={(reason, once): Tempban => ({
        duration: duration.trim(),
        reason,
        deleteMessages: deletes.trim(),
        dm,
        once,
      })}
      optional
      destructive
      ready={duration.trim() !== ""}
      focus={`${id}-duration`}
      lead={
        <Labelled id={`${id}-duration`} label={t("mod.duration")} errors={undefined}>
          <DurationInput
            id={`${id}-duration`}
            value={duration}
            onChange={setDuration}
            invalid={false}
            describedBy={undefined}
          />
        </Labelled>
      }
    >
      <Labelled id={`${id}-delete`} label={t("mod.deleteMessages")} errors={undefined}>
        <DurationInput
          id={`${id}-delete`}
          value={deletes}
          onChange={setDeletes}
          invalid={false}
          describedBy={undefined}
        />
      </Labelled>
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
    },
  });
  return (
    <TextDialog
      title={title}
      label={label}
      value={value}
      onChange={setValue}
      ready={ready}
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
  const field = useRef<HTMLTextAreaElement>(null);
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
            aside={<Counter id={`${id}-aside`} count={count} max={MaxReason} />}
            errors={undefined}
          >
            <Textarea
              id={id}
              ref={field}
              aria-describedby={`${id}-aside`}
              aria-invalid={count > MaxReason}
              value={value}
              onChange={(e) => onChange(e.target.value)}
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
