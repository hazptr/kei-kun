import { Check, Lock, RotateCcw } from "lucide-react";
import type { Field } from "@/api/gen/settingsapi";
import { landingFrame } from "@/app/landing";
import { t } from "@/app/strings";
import { DurationInput } from "@/components/duration-input";
import type { PickerKind } from "@/components/picker";
import { type Offers, PostText } from "@/components/post-text/post-text";
import { describedBy, ProblemText } from "@/components/problem-text";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import {
  displayValue,
  type FormValue,
  ids,
  type Problems,
  type RecordRow,
  type RowsChange,
} from "./model";
import {
  ChannelPicker,
  ChannelsPicker,
  channelKind,
  RolePicker,
  RolesPicker,
  roleKind,
} from "./pickers";
import type { Pickers } from "./queries";
import { RecordsEditor } from "./records";

export interface FieldRowProps {
  readonly field: Field;
  readonly value: FormValue;
  /** Changed in the form and not saved. */
  readonly edited: boolean;
  /** A reset to the default waits for the save. */
  readonly resetQueued: boolean;
  /** Another writer's value for a key changed here (after a conflict's Reload); undefined when
   * there is none. */
  readonly elsewhere: { readonly value: unknown } | undefined;
  readonly problems: Problems;
  /** A save is in flight: records items can't move or go. */
  readonly saving: boolean;
  readonly showKeys: boolean;
  /** The whole form is read-only, which is said over it. */
  readonly formReadOnly: boolean;
  readonly pickers: Pickers;
  /** The item fields (by problem path) shown though they have no effect. */
  readonly held: ReadonlySet<string>;
  readonly onChange: (v: FormValue, change?: RowsChange) => void;
  readonly onReset: () => void;
  readonly onUseTheirs: () => void;
}

/** One setting: label, help and key on the left; the input, its problems and state on the right. */
export function FieldRow(p: FieldRowProps) {
  const { field, problems } = p;
  const key = field.key;
  const errors = problems.at.get(key);
  const invalid = errors !== undefined && errors.length > 0;
  const errorId = ids.error(key);
  const helpId = field.help !== "" ? ids.help(key) : undefined;
  const described = describedBy(helpId, invalid && errorId);
  const marked = p.edited || p.resetQueued;
  return (
    <div
      data-setting={key}
      className={cn(
        // What a link landed on (its name has the focus) gets a frame.
        landingFrame,
        "-mx-6 grid gap-3 border-l-2 border-transparent px-6 py-1",
        // Records take the full width: their rows hold several inputs.
        field.kind !== "records" && "md:grid-cols-2 md:gap-8",
        marked && "border-l-blue-500",
        p.elsewhere !== undefined && "border-l-amber-500",
        invalid && "border-l-destructive",
      )}
    >
      <div className="flex min-w-0 flex-col gap-1">
        <div className="flex flex-wrap items-center gap-2">
          <FieldLabel field={field} />
          {/* Only to those it stops. */}
          {field.protected && field.readOnly && !p.formReadOnly && (
            <Badge variant="outline">
              <Lock aria-hidden />
              {t("settings.protected")}
            </Badge>
          )}
        </div>
        {helpId !== undefined && (
          <p id={helpId} className="text-muted-foreground text-sm">
            {field.help}
          </p>
        )}
        {p.showKeys && <code className="text-muted-foreground text-xs">{key}</code>}
      </div>
      <div className="flex min-w-0 flex-col gap-1.5">
        {field.readOnly ? (
          <ReadOnlyValue {...p} />
        ) : (
          <FieldInput {...p} invalid={invalid} describedBy={described} />
        )}
        <ProblemText id={errorId} messages={errors} />
        <FieldState {...p} />
      </div>
    </div>
  );
}

/** Kinds whose control is one labelable element (the label's `for`). */
const labelable = new Set(["bool", "int", "duration", "string", "enum"]);

function FieldLabel({ field }: { readonly field: Field }) {
  const name = {
    id: ids.label(field.key),
    "data-setting-name": true,
    className: "font-medium text-sm outline-none",
  };
  return labelable.has(field.kind) && !field.readOnly ? (
    <label htmlFor={ids.input(field.key)} {...name}>
      {field.label}
    </label>
  ) : (
    <span {...name}>{field.label}</span>
  );
}

/** Chips for a list of IDs, as the pickers show them. */
function Chips({
  ids: list,
  kind,
}: {
  readonly ids: readonly string[];
  readonly kind: PickerKind;
}) {
  if (list.length === 0) {
    return <span className="text-muted-foreground">{t("settings.notSet")}</span>;
  }
  return (
    <span className="flex flex-wrap gap-1.5">
      {list.map((id) => (
        <span
          key={id}
          className="inline-flex items-center gap-1.5 rounded-md bg-secondary px-2 py-0.5 font-medium text-xs"
        >
          {kind.markerOf(id)}
          {kind.status === "pending" ? t("state.loading") : kind.nameOf(id)}
        </span>
      ))}
    </span>
  );
}

function ReadOnlyValue({ field, value, pickers, formReadOnly }: FieldRowProps) {
  const list = Array.isArray(value) ? (value as readonly string[]) : [];
  return (
    <>
      <fieldset
        aria-labelledby={ids.label(field.key)}
        aria-describedby={formReadOnly ? undefined : ids.readOnly(field.key)}
        className="m-0 flex min-h-9 min-w-0 items-center gap-2 rounded-md border border-dashed px-2.5 py-1.5 text-sm"
      >
        <span className="min-w-0 flex-1">
          {field.kind === "roles" ? (
            <Chips ids={list} kind={roleKind(pickers)} />
          ) : field.kind === "channels" ? (
            <Chips ids={list} kind={channelKind(pickers, [])} />
          ) : (
            displayValue(field, value, pickers.names)
          )}
        </span>
        <Lock aria-hidden className="size-4 shrink-0 text-muted-foreground" />
      </fieldset>
      {!formReadOnly && (
        <p id={ids.readOnly(field.key)} className="text-muted-foreground text-xs">
          {t("settings.readOnly")}
        </p>
      )}
    </>
  );
}

/** The default, Reset (when the value isn't the default), whether the field is changed, and
 * another writer's value. */
function FieldState(p: FieldRowProps) {
  const { field, edited, resetQueued, pickers } = p;
  const show = (v: unknown) => displayValue(field, v, pickers.names);
  const parts = [];
  if (resetQueued) {
    parts.push(
      <span key="reset" className="font-medium text-blue-600 dark:text-blue-400">
        {t("settings.resetQueued")}
      </span>,
    );
  } else if (edited) {
    parts.push(
      <span key="edited" className="font-medium text-blue-600 dark:text-blue-400">
        {field.kind === "records"
          ? t("settings.changedRecords")
          : t("settings.changed", { value: show(field.value) })}
      </span>,
    );
  }
  parts.push(
    <span key="default" className="inline-flex items-center gap-1">
      {field.isDefault && !edited && !resetQueued && <Check aria-hidden className="size-3" />}
      {t("settings.default", { value: show(field.default) })}
    </span>,
  );
  if (!field.isDefault && !field.readOnly && !resetQueued) {
    parts.push(
      <Button
        key="resetButton"
        type="button"
        variant="outline"
        size="xs"
        aria-label={t("settings.resetField", { label: field.label })}
        onClick={p.onReset}
      >
        <RotateCcw aria-hidden />
        {t("settings.reset")}
      </Button>,
    );
  }
  if (field.kind === "string" && field.maxLen > 0) {
    parts.push(<span key="maxLen">{t("settings.maxLen", { count: field.maxLen })}</span>);
  }
  return (
    <>
      {p.elsewhere !== undefined && (
        <div className="flex flex-wrap items-center gap-2 text-amber-700 text-xs dark:text-amber-400">
          <span className="font-medium">
            {t("settings.changedElsewhere", { value: show(p.elsewhere.value) })}
          </span>
          <Button
            type="button"
            variant="outline"
            size="xs"
            aria-label={t("settings.useTheirsField", { label: field.label })}
            onClick={p.onUseTheirs}
          >
            {t("settings.useTheirs")}
          </Button>
        </div>
      )}
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground text-xs">
        {parts}
      </div>
    </>
  );
}

interface InputProps extends FieldRowProps {
  readonly invalid: boolean;
  readonly describedBy: string | undefined;
}

/** The texts Discord shows on the bot's profile, and the emoji each shows: a custom one in the status is text. */
const withEmoji: ReadonlyMap<string, Offers> = new Map([
  ["bot_status_text", { emoji: "standard" }],
  ["bot_description", { emoji: "all" }],
]);

function FieldInput(p: InputProps) {
  const { field, value, onChange, invalid, pickers } = p;
  const offers = withEmoji.get(field.key);
  const id = ids.input(field.key);
  const aria = {
    "aria-invalid": invalid || undefined,
    "aria-describedby": p.describedBy,
  } as const;
  const picker = {
    id,
    labelId: ids.label(field.key),
    label: field.label,
    pickers,
    invalid,
    describedBy: p.describedBy,
  };
  switch (field.kind) {
    case "bool":
      return (
        <div className="flex h-9 items-center gap-2">
          <Switch id={id} checked={value === true} onCheckedChange={(v) => onChange(v)} {...aria} />
          <span aria-hidden className="text-sm">
            {t(value === true ? "settings.on" : "settings.off")}
          </span>
        </div>
      );
    case "int":
      return (
        <Input
          id={id}
          inputMode="numeric"
          className="w-40"
          value={String(value ?? "")}
          onChange={(e) => onChange(e.target.value)}
          {...aria}
        />
      );
    case "duration":
      return (
        <DurationInput
          id={id}
          value={String(value ?? "")}
          onChange={onChange}
          invalid={invalid}
          describedBy={p.describedBy}
        />
      );
    case "string":
      if (offers !== undefined) {
        return (
          <PostText
            id={id}
            value={String(value ?? "")}
            onChange={onChange}
            offers={offers}
            multiline={field.multiline}
            className={field.multiline ? "min-h-24" : ""}
            aria-invalid={invalid}
            aria-describedby={p.describedBy}
          />
        );
      }
      return field.multiline ? (
        <Textarea
          id={id}
          rows={4}
          value={String(value ?? "")}
          placeholder={field.placeholder || undefined}
          aria-required={!field.optional || undefined}
          onChange={(e) => onChange(e.target.value)}
          {...aria}
        />
      ) : (
        <Input
          id={id}
          value={String(value ?? "")}
          placeholder={field.placeholder || undefined}
          aria-required={!field.optional || undefined}
          onChange={(e) => onChange(e.target.value)}
          {...aria}
        />
      );
    case "enum":
      return (
        <NativeSelect
          id={id}
          className="w-full"
          value={String(value ?? "")}
          onChange={(e) => onChange(e.target.value)}
          {...aria}
        >
          {!field.choices.some((c) => c.value === value) && (
            <NativeSelectOption value={String(value ?? "")}>
              {value === "" ? t("settings.notSet") : String(value)}
            </NativeSelectOption>
          )}
          {field.choices.map((c) => (
            <NativeSelectOption key={c.value} value={c.value}>
              {c.label}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      );
    case "channel":
      return (
        <ChannelPicker
          {...picker}
          types={field.channelTypes}
          unsetOff={field.unsetOff}
          value={typeof value === "string" ? value : null}
          onChange={onChange}
        />
      );
    case "channels":
      return (
        <ChannelsPicker
          {...picker}
          types={field.channelTypes}
          value={Array.isArray(value) ? (value as string[]) : []}
          onChange={onChange}
        />
      );
    case "role":
      return (
        <RolePicker
          {...picker}
          value={typeof value === "string" ? value : null}
          onChange={onChange}
        />
      );
    case "roles":
      return (
        <RolesPicker
          {...picker}
          value={Array.isArray(value) ? (value as string[]) : []}
          onChange={onChange}
        />
      );
    case "records":
      return (
        <RecordsEditor
          field={field}
          rows={Array.isArray(value) ? (value as RecordRow[]) : []}
          onChange={onChange}
          problems={p.problems}
          held={p.held}
          pickers={pickers}
          invalid={invalid}
          describedBy={p.describedBy}
          frozen={p.saving}
        />
      );
  }
}
