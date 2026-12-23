import { useQuery } from "@tanstack/react-query";
import {
  type ImageReader,
  MatchRegex,
  MaxChannels,
  MaxName,
  MaxPattern,
  MaxResponse,
  MaxRoles,
  ReaderStateRunning,
  type Roles,
  type RuleInput,
  type TagRef,
} from "@/api/gen/autoresp";
import type { Channels } from "@/api/gen/pickers";
import { useApi } from "@/app/api";
import { pollEvery, slowPollMs } from "@/app/query";
import { t } from "@/app/strings";
import { DurationInput } from "@/components/duration-input";
import type { FieldErrors } from "@/components/field-errors";
import { Check, Counter, describe, Labelled } from "@/components/form";
import {
  channelsKind,
  ListPicker,
  listStatus,
  type PickerKind,
  rolesKind,
} from "@/components/picker";
import { type Offers, PostText } from "@/components/post-text/post-text";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import {
  channelsKey,
  channelsPath,
  chars,
  matchTypes,
  noTag,
  readerKey,
  readerLabel,
  readerPath,
  rolesKey,
  rolesPath,
  typeLabel,
} from "./model";
import { TagField } from "./tag-field";

// A rule's fields, each with the server's refusal under it.

interface FieldsProps {
  /** Prefixes the controls' IDs, each ending in its field's name. */
  readonly id: string;
  readonly value: RuleInput;
  readonly errors: FieldErrors;
  /** The saved rule's tag; null for none. */
  readonly tag: TagRef | null;
  readonly onChange: (change: Partial<RuleInput>) => void;
}

/** What a response may hold; it pings no role. */
const offers: Offers = {
  emoji: "all",
  roles: { key: rolesKey, path: rolesPath },
  channels: { key: channelsKey, path: channelsPath },
};

/** Every field of a rule. */
export function RuleFields({ id, value, tag, errors, onChange }: FieldsProps) {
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
      <Labelled id={`${id}-answer`} label={t("autoresp.answer")} errors={undefined}>
        <NativeSelect
          id={`${id}-answer`}
          className="w-full sm:w-40"
          value={value.tagId === null ? "text" : "tag"}
          onChange={(e) =>
            onChange({ tagId: e.target.value === "tag" ? (tag?.id ?? noTag) : null })
          }
        >
          <NativeSelectOption value="text">{t("autoresp.answer.text")}</NativeSelectOption>
          <NativeSelectOption value="tag">{t("autoresp.answer.tag")}</NativeSelectOption>
        </NativeSelect>
      </Labelled>
      {value.tagId === null ? (
        <Labelled
          {...labelled("response")}
          label={t("autoresp.response")}
          aside={<Counter id={`${at("response")}-aside`} count={response} max={MaxResponse} />}
        >
          <PostText
            {...text("response", response, MaxResponse)}
            offers={offers}
            className="min-h-32 font-mono"
            onChange={(v) => onChange({ response: v })}
          />
          <p className="font-mono text-muted-foreground text-xs">
            {t(regex ? "autoresp.regexPlaceholders" : "autoresp.placeholders")}
          </p>
        </Labelled>
      ) : (
        <TagField
          id={at("tagId")}
          value={value.tagId}
          stored={tag}
          errors={errors.tagId}
          onChange={(tagId) => onChange({ tagId })}
        />
      )}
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
        <RolesField
          {...labelled("notForRoles")}
          value={value.notForRoles}
          onChange={(notForRoles) => onChange({ notForRoles })}
        />
        <ImagesField
          {...labelled("imagesIn")}
          value={value.imagesIn}
          onChange={(imagesIn) => onChange({ imagesIn })}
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
            id={at("showExtension")}
            label={t("autoresp.showExtension")}
            value={value.showExtension}
            onChange={(showExtension) => onChange({ showExtension })}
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

interface ListFieldProps {
  readonly id: string;
  readonly value: readonly string[];
  readonly errors: readonly string[] | undefined;
  readonly onChange: (v: string[]) => void;
}

/** The channels the viewer may see. */
export function useChannels() {
  const api = useApi();
  return useQuery({
    queryKey: channelsKey,
    queryFn: ({ signal }) => api.get<Channels>(channelsPath, signal),
    refetchInterval: pollEvery(slowPollMs),
  });
}

/** A channel list: the settings pages' picker over the channels the viewer may see; `empty` says
 * what none means. */
function ChannelsField({
  label,
  empty,
  addDisabled,
  ...field
}: ListFieldProps & {
  readonly label: string;
  readonly empty: string;
  readonly addDisabled?: boolean | undefined;
}) {
  const channels = useChannels();
  return (
    <ListField
      {...field}
      label={label}
      empty={empty}
      max={MaxChannels}
      addDisabled={addDisabled}
      kind={channelsKind(channels.data?.channels ?? [], [], listStatus(channels))}
    />
  );
}

/** Whether images are read; undefined until known. */
export function useImageReader() {
  const api = useApi();
  const { data } = useQuery({
    queryKey: readerKey,
    queryFn: ({ signal }) => api.get<ImageReader>(readerPath, signal),
  });
  return data?.state;
}

/** The image reader's state, once known. */
export function ReaderStatus({ id }: { readonly id?: string }) {
  const state = useImageReader();
  return (
    state !== undefined && (
      <p id={id} className="text-muted-foreground text-xs">
        {t(readerLabel(state))}
      </p>
    )
  );
}

/** The channels whose images a rule reads. Without a reader none can be added; those it has stay
 * until they are removed. */
function ImagesField(field: ListFieldProps) {
  const state = useImageReader();
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <ChannelsField
        {...field}
        label={t("autoresp.imagesIn")}
        empty={t("autoresp.off")}
        addDisabled={state !== ReaderStateRunning}
      />
      <ReaderStatus />
    </div>
  );
}

/** The roles a rule may name, highest first, and each one's name: Deleted role for one the server
 * lacks, the ID until they are read. */
export function useRoles() {
  const api = useApi();
  const query = useQuery({
    queryKey: rolesKey,
    queryFn: ({ signal }) => api.get<Roles>(rolesPath, signal),
    refetchInterval: pollEvery(slowPollMs),
  });
  const { data } = query;
  const roles = data?.roles ?? [];
  const nameOf = (id: string) =>
    roles.find((r) => r.id === id)?.name ?? (data === undefined ? id : t("autoresp.deletedRole"));
  return { roles, status: listStatus(query), nameOf };
}

/** The roles a rule is not for. One deleted in Discord stays listed until it is removed. */
function RolesField(field: ListFieldProps) {
  const { roles, status, nameOf } = useRoles();
  return (
    <ListField
      {...field}
      label={t("autoresp.notForRoles")}
      empty={t("autoresp.none")}
      max={MaxRoles}
      kind={{ ...rolesKind(roles, status), nameOf }}
    />
  );
}

/** A list with the settings pages' picker: how many it has of `max`, or `empty` for none. */
function ListField({
  id,
  label,
  empty,
  max,
  kind,
  addDisabled,
  value,
  errors,
  onChange,
}: ListFieldProps & {
  readonly label: string;
  readonly empty: string;
  readonly max: number;
  readonly kind: PickerKind;
  readonly addDisabled?: boolean | undefined;
}) {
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
          <Counter id={`${id}-aside`} count={value.length} max={max} />
        )
      }
    >
      <ListPicker
        id={id}
        labelId={`${id}-label`}
        label={label}
        value={value}
        onChange={(v) => onChange([...v])}
        invalid={value.length > max || errors !== undefined}
        describedBy={describe(id, errors)}
        addDisabled={addDisabled}
        {...kind}
      />
    </Labelled>
  );
}
