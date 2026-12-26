import { useQuery } from "@tanstack/react-query";
import { useMemo } from "react";
import { type Channels, MaxContent } from "@/api/gen/botmsg";
import { useApi } from "@/app/api";
import { pollEvery, slowPollMs } from "@/app/query";
import { t } from "@/app/strings";
import { mentionedIds } from "@/components/discord-markdown-model";
import { EmbedEditor } from "@/components/embed";
import { embedTexts, trimEmbed } from "@/components/embed-model";
import type { FieldErrors } from "@/components/field-errors";
import { Counter, describe, Labelled } from "@/components/form";
import { channelsKind, listStatus, roleGroups, rolesKind, SinglePicker } from "@/components/picker";
import { PostPreview } from "@/components/post-preview";
import { type Offers, PostText } from "@/components/post-text/post-text";
import { ProblemText } from "@/components/problem-text";
import { useMentionLists } from "@/sections/settings/mention-lists";
import { channelsKey, channelsPath, type Draft, pingable, withPing } from "./model";

// A message's fields, each with the server's refusal under it, and how it will look.

/** What a message's texts may hold; it pings nobody and fills nothing in. */
function useOffers(): Offers {
  return {
    emoji: "all",
    fills: [],
    ...useMentionLists({ channels: { key: channelsKey, path: channelsPath } }),
  };
}

/** The channels the viewer sees, and those they may send to; asked only once `enabled`. */
export function useChannels(enabled = true) {
  const api = useApi();
  return useQuery({
    queryKey: channelsKey,
    queryFn: ({ signal }) => api.get<Channels>(channelsPath, signal),
    refetchInterval: pollEvery(slowPollMs),
    enabled,
  });
}

/** Discord's number of a category: the picker's headings. */
const category = 4;

/** A new message's channel: those the viewer may send to. `problem` is what the bot lacks there. */
export function ChannelField({
  id,
  value,
  problem,
  errors = problem === undefined ? undefined : [problem],
  onChange,
}: {
  readonly id: string;
  readonly value: string | null;
  readonly problem: string | undefined;
  readonly errors: readonly string[] | undefined;
  readonly onChange: (v: string | null) => void;
}) {
  const query = useChannels();
  const offered = useMemo(() => {
    const targets = new Set(query.data?.targets.map((c) => c.channelId));
    return (query.data?.channels ?? []).filter((c) => c.type === category || targets.has(c.id));
  }, [query.data]);
  return (
    <Labelled id={id} group label={t("botmsg.channel")} errors={errors}>
      <SinglePicker
        id={id}
        labelId={`${id}-label`}
        label={t("botmsg.channel")}
        value={value}
        onChange={onChange}
        invalid={errors !== undefined}
        describedBy={errors !== undefined ? `${id}-problem` : undefined}
        {...channelsKind(offered, [], listStatus(query))}
      />
    </Labelled>
  );
}

/** The role a new message pings: those the viewer may ping in `channel`. `problem` is why the picked one can't
 * be. */
export function PingField({
  id,
  value,
  channel,
  problem,
  errors = problem === undefined ? undefined : [problem],
  onChange,
}: {
  readonly id: string;
  readonly value: string | null;
  readonly channel: string | null;
  readonly problem: string | undefined;
  readonly errors: readonly string[] | undefined;
  readonly onChange: (v: string | null) => void;
}) {
  const query = useChannels();
  const { data } = query;
  const status = listStatus(query);
  return (
    <Labelled id={id} group label={t("botmsg.ping")} errors={errors}>
      <SinglePicker
        id={id}
        labelId={`${id}-label`}
        label={t("botmsg.ping")}
        value={value}
        unset={t("botmsg.noRole")}
        onChange={onChange}
        invalid={errors !== undefined}
        describedBy={errors !== undefined ? `${id}-problem` : undefined}
        // The picked one keeps its name where it can't be pinged.
        {...rolesKind(data?.roles ?? [], status)}
        groups={roleGroups(pingable(data, channel))}
      />
    </Labelled>
  );
}

/** The text, the embed, and the message they make. */
export function MessageFields({
  id,
  value,
  ping,
  errors,
  onChange,
}: {
  /** Prefixes the controls' IDs, each ending in its field's name. */
  readonly id: string;
  readonly value: Draft;
  /** The role it pings, whose mention stands over the text and counts to it. */
  readonly ping: string | null;
  readonly errors: FieldErrors;
  readonly onChange: (change: Partial<Draft>, also?: readonly string[]) => void;
}) {
  const offers = useOffers();
  const { content, embed } = value;
  const contentId = `${id}-content`;
  const length = ping === null ? content.length : withPing(ping, content).length;
  return (
    <>
      <Labelled
        id={contentId}
        label={t("botmsg.text")}
        errors={errors.content}
        aside={<Counter id={`${contentId}-aside`} count={length} max={MaxContent} />}
      >
        <PostText
          id={contentId}
          offers={offers}
          className="min-h-24 font-mono"
          value={content}
          aria-invalid={length > MaxContent || errors.content !== undefined}
          aria-describedby={describe(contentId, errors.content)}
          onChange={(v) => onChange({ content: v })}
        />
      </Labelled>
      <div
        className="flex min-w-0 flex-col gap-3"
        data-refused={errors.embed !== undefined || undefined}
      >
        <EmbedEditor
          id={`${id}-embed`}
          value={embed}
          offers={offers}
          refused={errors.embed !== undefined}
          // Without a text, the embed is the message.
          onChange={(v) => onChange({ embed: v }, ["content"])}
        />
        <ProblemText id={`${id}-embed-problem`} messages={errors.embed} />
      </div>
      <Preview draft={value} ping={ping} />
    </>
  );
}

/** The message as Discord shows it, the roles and channels it mentions named. */
function Preview({
  draft: { content, embed },
  ping,
}: {
  readonly draft: Draft;
  readonly ping: string | null;
}) {
  const shown = trimEmbed(embed);
  const text = withPing(ping, content.trim() === "" ? "" : content);
  const ids = mentionedIds([text, ...(shown === null ? [] : embedTexts(shown))]);
  const { data } = useChannels(ids.channels.length + ids.roles.length > 0);
  return (
    <PostPreview
      text={text}
      embed={shown}
      names={{ roles: data?.roles, channels: data?.channels }}
    />
  );
}
