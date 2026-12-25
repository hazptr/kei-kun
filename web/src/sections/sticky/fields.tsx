import { useQuery } from "@tanstack/react-query";
import type { Channels } from "@/api/gen/pickers";
import type { Embed } from "@/api/gen/reply";
import { KindText, MaxContent, MaxEvery, MinEvery } from "@/api/gen/sticky";
import { useApi } from "@/app/api";
import { pollEvery, slowPollMs } from "@/app/query";
import { t } from "@/app/strings";
import { mentionedIds } from "@/components/discord-markdown-model";
import { DurationInput } from "@/components/duration-input";
import { EmbedEditor, EmbedPreview } from "@/components/embed";
import { embedTexts, trimEmbed } from "@/components/embed-model";
import type { FieldErrors } from "@/components/field-errors";
import { Check, Counter, describe, Labelled } from "@/components/form";
import { channelsKind, listStatus, SinglePicker } from "@/components/picker";
import { useRoleNames } from "@/components/post-text/mentions";
import { type Offers, PostText } from "@/components/post-text/post-text";
import { ProblemText } from "@/components/problem-text";
import { Input } from "@/components/ui/input";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { useMentionLists } from "@/sections/settings/mention-lists";
import { channelsKey, channelsPath, channelTypes, type Draft, kinds } from "./model";

// A sticky's fields, each with the server's refusal under it.

/** What a sticky's text may hold; it pings nobody and fills nothing in. */
function useOffers(): Offers {
  return {
    emoji: "all",
    fills: [],
    ...useMentionLists({ channels: { key: channelsKey, path: channelsPath } }),
  };
}

/** The channels the viewer may see; asked only once `enabled`. */
function useChannels(enabled = true) {
  const api = useApi();
  return useQuery({
    queryKey: channelsKey,
    queryFn: ({ signal }) => api.get<Channels>(channelsPath, signal),
    refetchInterval: pollEvery(slowPollMs),
    enabled,
  });
}

/** An embed sticky as Discord shows it, the roles and channels it mentions named. */
function StickyPreview({ embed }: { readonly embed: Embed }) {
  const ids = mentionedIds(embedTexts(embed));
  const { data } = useChannels(ids.channels.length > 0);
  const roles = useRoleNames(useMentionLists({}).roles, ids.roles.length > 0);
  return <EmbedPreview embed={embed} names={{ roles, channels: data?.channels }} />;
}

/** A new sticky's channel: the text and announcement channels the viewer may see. */
export function ChannelField({
  id,
  value,
  errors,
  onChange,
}: {
  readonly id: string;
  readonly value: string | null;
  readonly errors: readonly string[] | undefined;
  readonly onChange: (v: string | null) => void;
}) {
  const channels = useChannels();
  return (
    <Labelled id={id} group label={t("sticky.channel")} errors={errors}>
      <SinglePicker
        id={id}
        labelId={`${id}-label`}
        label={t("sticky.channel")}
        value={value}
        onChange={onChange}
        invalid={errors !== undefined}
        describedBy={errors !== undefined ? `${id}-problem` : undefined}
        {...channelsKind(channels.data?.channels ?? [], channelTypes, listStatus(channels))}
      />
    </Labelled>
  );
}

/** Every field but the channel. */
export function StickyFields({
  id,
  value,
  errors,
  onChange,
}: {
  /** Prefixes the controls' IDs, each ending in its field's name. */
  readonly id: string;
  readonly value: Draft;
  readonly errors: FieldErrors;
  readonly onChange: (change: Partial<Draft>) => void;
}) {
  const at = (field: keyof Draft) => `${id}-${field}`;
  const offers = useOffers();
  const over = value.content.length > MaxContent;
  const shown = trimEmbed(value.embed);
  const everyBad =
    !Number.isInteger(value.every) || value.every < MinEvery || value.every > MaxEvery;
  return (
    <>
      <Labelled id={at("kind")} group label={t("sticky.kind")} errors={errors.kind}>
        <ToggleGroup
          type="single"
          variant="outline"
          size="sm"
          spacing={0}
          aria-labelledby={`${at("kind")}-label`}
          value={value.kind}
          onValueChange={(v) => {
            const next = kinds.find((k) => k === v);
            if (next !== undefined) {
              onChange({ kind: next });
            }
          }}
        >
          {kinds.map((k) => (
            <ToggleGroupItem key={k} value={k}>
              {t(`sticky.kind.${k}`)}
            </ToggleGroupItem>
          ))}
        </ToggleGroup>
      </Labelled>
      {value.kind === KindText ? (
        <Labelled
          id={at("content")}
          label={t("sticky.kind.text")}
          errors={errors.content}
          aside={
            <Counter id={`${at("content")}-aside`} count={value.content.length} max={MaxContent} />
          }
        >
          <PostText
            id={at("content")}
            offers={offers}
            className="min-h-40 font-mono"
            value={value.content}
            aria-invalid={over || errors.content !== undefined}
            aria-describedby={describe(at("content"), errors.content)}
            onChange={(content) => onChange({ content })}
          />
        </Labelled>
      ) : (
        <div
          className="flex min-w-0 flex-col gap-3"
          data-refused={errors.embed !== undefined || undefined}
        >
          <EmbedEditor
            id={at("embed")}
            value={value.embed}
            offers={offers}
            refused={errors.embed !== undefined}
            onChange={(embed) => onChange({ embed })}
          />
          <ProblemText id={`${at("embed")}-problem`} messages={errors.embed} />
          {shown !== null && <StickyPreview embed={shown} />}
        </div>
      )}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
        <Labelled id={at("quiet")} label={t("sticky.quiet")} errors={errors.quiet}>
          <DurationInput
            id={at("quiet")}
            value={value.quiet}
            onChange={(quiet) => onChange({ quiet })}
            invalid={errors.quiet !== undefined}
            describedBy={errors.quiet !== undefined ? `${at("quiet")}-problem` : undefined}
          />
        </Labelled>
        <Labelled id={at("every")} label={t("sticky.every")} errors={errors.every}>
          <Input
            id={at("every")}
            type="number"
            min={MinEvery}
            max={MaxEvery}
            value={Number.isNaN(value.every) ? "" : value.every}
            aria-invalid={everyBad || errors.every !== undefined}
            aria-describedby={errors.every !== undefined ? `${at("every")}-problem` : undefined}
            onChange={(e) => onChange({ every: e.target.valueAsNumber })}
          />
        </Labelled>
      </div>
      <Check
        id={at("enabled")}
        label={t("sticky.enabled")}
        value={value.enabled}
        onChange={(enabled) => onChange({ enabled })}
      />
    </>
  );
}
