import { CircleAlert, RotateCw, TriangleAlert } from "lucide-react";
import type { ReactNode, Ref } from "react";
import type { Person } from "@/api/gen/people";
import type { Conflict } from "@/app/form-base";
import { When } from "@/app/list";
import { PersonName } from "@/app/people";
import { errorText } from "@/app/states";
import { t } from "@/app/strings";
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { cn } from "@/lib/utils";
import { describedBy, ProblemText } from "./problem-text";

// What the sections' forms share: a failed change's line, the notice that what they edit changed
// elsewhere, a field's length, a field with its label and refusal, and a checkbox.

/** A change that failed: the server's message as it comes (a refusal), near its form, and what
 * can be done about it. */
export function Problem({
  error,
  action,
}: {
  readonly error: unknown;
  readonly action?: ReactNode;
}) {
  return (
    <Alert variant="destructive">
      <CircleAlert aria-hidden />
      <AlertTitle className="whitespace-pre-wrap break-words">{errorText(error)}</AlertTitle>
      {action !== undefined && <AlertAction>{action}</AlertAction>}
    </Alert>
  );
}

/**
 * What a form edits changed elsewhere, or was deleted (a form base's conflict): `detail` says who
 * or what changed it and when, and the button takes the newer one.
 */
export function ConflictNotice<T>({
  conflict,
  title = t("form.changedElsewhere"),
  goneTitle = t("form.deleted"),
  detail,
  action = t("form.discardReload"),
  onReload,
  ref,
}: {
  /** Takes the focus when the form sends it here. */
  readonly ref?: Ref<HTMLDivElement>;
  readonly conflict: Conflict<T> | null;
  readonly title?: string;
  /** What it says of one deleted. */
  readonly goneTitle?: string;
  readonly detail?: (theirs: T) => ReactNode;
  /** The button's label: what becomes of the edits. */
  readonly action?: string;
  readonly onReload: () => Promise<unknown>;
}) {
  if (conflict === null) {
    return null;
  }
  const { theirs, gone, failed } = conflict;
  return (
    <Alert
      ref={ref}
      tabIndex={-1}
      role="alert"
      data-conflict
      className="border-amber-500/40 bg-amber-500/10"
    >
      <TriangleAlert aria-hidden className="text-amber-700 dark:text-amber-400" />
      <AlertTitle>{gone ? goneTitle : title}</AlertTitle>
      {failed && <AlertDescription>{t("form.reloadFailed")}</AlertDescription>}
      {theirs !== undefined && detail !== undefined && (
        <AlertDescription>{detail(theirs)}</AlertDescription>
      )}
      {!gone && (
        <div className="col-start-2 mt-1.5">
          <Button type="button" variant="outline" size="sm" onClick={() => void onReload()}>
            <RotateCw aria-hidden />
            {failed ? t("state.retry") : action}
          </Button>
        </div>
      )}
    </Alert>
  );
}

/** Who last changed a record, when known, and when: a ConflictNotice's detail. */
export function ChangedBy({
  by,
  people,
  at,
}: {
  readonly by: string | null;
  readonly people: Readonly<Record<string, Person | undefined>>;
  readonly at: string;
}) {
  return (
    <span className="flex flex-wrap items-center gap-x-3">
      {by !== null && <PersonName id={by} person={people[by]} />}
      <When at={at} />
    </span>
  );
}

/** A field's length against its limit; red once over. */
export function Counter({
  id,
  count,
  max,
}: {
  readonly id: string;
  readonly count: number;
  readonly max: number;
}) {
  return (
    <span
      id={id}
      className={cn(
        "text-xs tabular-nums",
        count > max ? "text-destructive" : "text-muted-foreground",
      )}
    >
      {t("form.count", { count, max })}
    </span>
  );
}

/** A field: its label with what stands across from it (a counter, a state), the control, and the
 * messages the server refused it with. */
export function Labelled({
  id,
  label,
  aside,
  errors,
  group = false,
  children,
}: {
  readonly id: string;
  readonly label: string;
  readonly aside?: ReactNode;
  readonly errors: readonly string[] | undefined;
  /** The control isn't one element a label can name: it is labelled by `${id}-label`. */
  readonly group?: boolean;
  readonly children: ReactNode;
}) {
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="flex items-baseline justify-between gap-2">
        {group ? (
          <span id={`${id}-label`} className="font-medium text-sm">
            {label}
          </span>
        ) : (
          <label htmlFor={id} className="font-medium text-sm">
            {label}
          </label>
        )}
        {aside}
      </div>
      {children}
      <ProblemText id={`${id}-problem`} messages={errors} />
    </div>
  );
}

/** The IDs describing the control `id`: its counter or state, and its refusal. */
export function describe(id: string, errors: readonly string[] | undefined): string | undefined {
  return describedBy(`${id}-aside`, errors !== undefined && `${id}-problem`);
}

/** A checkbox and its label, and the messages the server refused it with. */
export function Check({
  id,
  label,
  value,
  onChange,
  errors,
  disabled,
  note,
}: {
  readonly id: string;
  readonly label: string;
  readonly value: boolean;
  readonly disabled?: boolean | undefined;
  /** The ID of a text about it, as why it is disabled. */
  readonly note?: string | undefined;
  readonly onChange: (v: boolean) => void;
  readonly errors?: readonly string[] | undefined;
}) {
  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex items-center gap-2.5">
        <Checkbox
          id={id}
          checked={value}
          disabled={disabled}
          onCheckedChange={(v) => onChange(v === true)}
          aria-invalid={errors !== undefined}
          aria-describedby={describedBy(note, errors !== undefined && `${id}-problem`)}
        />
        <label htmlFor={id} className="font-medium text-sm peer-data-disabled:opacity-50">
          {label}
        </label>
      </div>
      <ProblemText id={`${id}-problem`} messages={errors} />
    </div>
  );
}
