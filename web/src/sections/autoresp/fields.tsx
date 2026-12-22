import { useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";
import {
  type Channels,
  MatchRegex,
  MaxChannels,
  MaxName,
  MaxPattern,
  MaxResponse,
  type RuleInput,
} from "@/api/gen/autoresp";
import { useApi } from "@/app/api";
import { t } from "@/app/strings";
import { DurationInput } from "@/components/duration-input";
import { Counter } from "@/components/form";
import { channelsKind, ListPicker } from "@/components/picker";
import { describedBy, ProblemText } from "@/components/problem-text";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Textarea } from "@/components/ui/textarea";
import { channelsKey, channelsPath, chars, type FieldErrors, matchTypes, typeLabel } from "./model";

// A rule's fields, each with the server's refusal under it.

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
function describe(id: string, errors: readonly string[] | undefined): string | undefined {
  return describedBy(`${id}-aside`, errors !== undefined && `${id}-problem`);
}

interface FieldsProps {
  /** Prefixes the controls' IDs, each ending in its field's name. */
  readonly id: string;
  readonly value: RuleInput;
  readonly errors: FieldErrors;
  readonly onChange: (change: Partial<RuleInput>) => void;
}

/** Every field of a rule. */
export function RuleFields({ id, value, errors, onChange }: FieldsProps) {
  const at = (field: keyof RuleInput) => `${id}-${field}`;
  const text = (field: "name" | "pattern" | "response", count: number, max: number) => ({
    id: at(field),
    value: value[field],
    "aria-invalid": count > max || errors[field] !== undefined,
    "aria-describedby": describe(at(field), errors[field]),
  });
  const labelled = (field: keyof RuleInput) => ({ id: at(field), errors: errors[field] });
  const name = chars(value.name.trim());
  const pattern = chars(value.pattern);
  const response = value.response.length;
  const regex = value.matchType === MatchRegex;
  return (
    <>
      <Labelled
        {...labelled("name")}
        label={t("autoresp.name")}
        aside={<Counter id={`${at("name")}-aside`} count={name} max={MaxName} />}
      >
        <Input
          {...text("name", name, MaxName)}
          autoComplete="off"
          onChange={(e) => onChange({ name: e.target.value })}
        />
      </Labelled>
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-[10rem_1fr]">
        <Labelled {...labelled("matchType")} label={t("autoresp.matchType")}>
          <NativeSelect
            id={at("matchType")}
            className="w-full"
            value={value.matchType}
            onChange={(e) => {
              const next = matchTypes.find((m) => m === e.target.value);
              if (next !== undefined) {
                onChange({ matchType: next });
              }
            }}
          >
            {matchTypes.map((m) => (
              <NativeSelectOption key={m} value={m}>
                {t(typeLabel(m))}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </Labelled>
        <Labelled
          {...labelled("pattern")}
          label={t("autoresp.pattern")}
          aside={<Counter id={`${at("pattern")}-aside`} count={pattern} max={MaxPattern} />}
        >
          <Input
            {...text("pattern", pattern, MaxPattern)}
            autoComplete="off"
            autoCapitalize="none"
            spellCheck={false}
            className="font-mono"
            onChange={(e) => onChange({ pattern: e.target.value })}
          />
        </Labelled>
      </div>
      <Check
        id={at("ignoreCase")}
        label={t("autoresp.ignoreCase")}
        value={value.ignoreCase}
        onChange={(ignoreCase) => onChange({ ignoreCase })}
      />
      <Labelled
        {...labelled("response")}
        label={t("autoresp.response")}
        aside={<Counter id={`${at("response")}-aside`} count={response} max={MaxResponse} />}
      >
        <Textarea
          {...text("response", response, MaxResponse)}
          className="min-h-32 font-mono"
          onChange={(e) => onChange({ response: e.target.value })}
        />
        <p className="font-mono text-muted-foreground text-xs">
          {t(regex ? "autoresp.regexPlaceholders" : "autoresp.placeholders")}
        </p>
      </Labelled>
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
        <ChannelsField
          {...labelled("onlyIn")}
          label={t("autoresp.onlyIn")}
          empty={t("autoresp.allChannels")}
          value={value.onlyIn}
          onChange={(onlyIn) => onChange({ onlyIn })}
        />
        <ChannelsField
          {...labelled("notIn")}
          label={t("autoresp.notIn")}
          empty={t("autoresp.none")}
          value={value.notIn}
          onChange={(notIn) => onChange({ notIn })}
        />
      </div>
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
        <Labelled {...labelled("cooldown")} label={t("autoresp.cooldown")}>
          <DurationInput
            id={at("cooldown")}
            value={value.cooldown}
            onChange={(cooldown) => onChange({ cooldown })}
            invalid={errors.cooldown !== undefined}
            describedBy={errors.cooldown !== undefined ? `${at("cooldown")}-problem` : undefined}
          />
        </Labelled>
        <div className="flex flex-col gap-3">
          <Check
            id={at("reply")}
            label={t("autoresp.reply")}
            value={value.reply}
            onChange={(reply) => onChange({ reply })}
          />
          <Check
            id={at("deleteMessage")}
            label={t("autoresp.deleteMessage")}
            value={value.deleteMessage}
            onChange={(deleteMessage) => onChange({ deleteMessage })}
          />
          <Check
            id={at("enabled")}
            label={t("autoresp.enabled")}
            value={value.enabled}
            onChange={(enabled) => onChange({ enabled })}
          />
        </div>
      </div>
    </>
  );
}

function Check({
  id,
  label,
  value,
  onChange,
}: {
  readonly id: string;
  readonly label: string;
  readonly value: boolean;
  readonly onChange: (v: boolean) => void;
}) {
  return (
    <div className="flex items-center gap-2.5">
      <Checkbox id={id} checked={value} onCheckedChange={(v) => onChange(v === true)} />
      <label htmlFor={id} className="font-medium text-sm">
        {label}
      </label>
    </div>
  );
}

/** A channel list: the settings pages' picker over the channels the viewer may see; `empty` says
 * what none means. */
function ChannelsField({
  id,
  label,
  empty,
  value,
  errors,
  onChange,
}: {
  readonly id: string;
  readonly label: string;
  readonly empty: string;
  readonly value: readonly string[];
  readonly errors: readonly string[] | undefined;
  readonly onChange: (v: string[]) => void;
}) {
  const api = useApi();
  const channels = useQuery({
    queryKey: channelsKey,
    queryFn: ({ signal }) => api.get<Channels>(channelsPath, signal),
  });
  return (
    <Labelled
      id={id}
      group
      label={label}
      errors={errors}
      aside={
        value.length === 0 ? (
          <span id={`${id}-aside`} className="text-muted-foreground text-xs">
            {empty}
          </span>
        ) : (
          <Counter id={`${id}-aside`} count={value.length} max={MaxChannels} />
        )
      }
    >
      <ListPicker
        id={id}
        labelId={`${id}-label`}
        label={label}
        value={value}
        onChange={(v) => onChange([...v])}
        invalid={value.length > MaxChannels || errors !== undefined}
        describedBy={describe(id, errors)}
        {...channelsKind(channels.data?.channels ?? [], [], channels.status)}
      />
    </Labelled>
  );
}
