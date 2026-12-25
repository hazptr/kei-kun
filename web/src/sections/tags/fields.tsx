import { useQuery } from "@tanstack/react-query";
import { Plus } from "lucide-react";
import { type ComponentProps, useId } from "react";
import type { Embed } from "@/api/gen/reply";
import { MaxAllowedRoles, MaxContent, MaxName, type Roles } from "@/api/gen/tags";
import { useApi } from "@/app/api";
import type { People } from "@/app/people";
import { pollEvery, slowPollMs } from "@/app/query";
import { t } from "@/app/strings";
import { Markdown, type MentionNames, useMentionNames } from "@/components/discord-markdown";
import { mentionedIds } from "@/components/discord-markdown-model";
import { EmbedEditor, EmbedPreview } from "@/components/embed";
import { embedTexts, newEmbed, trimEmbed } from "@/components/embed-model";
import type { FieldErrors } from "@/components/field-errors";
import { tagFills, useCaller } from "@/components/fill-ins";
import { Check, Counter, describe, Labelled } from "@/components/form";
import { ListField, type ListFieldProps } from "@/components/list-field";
import { listStatus, RoleDot, roleName, rolesKind } from "@/components/picker";
import { useChannelNames } from "@/components/post-text/mentions";
import { type Offers, PostText } from "@/components/post-text/post-text";
import { describedBy, ProblemText } from "@/components/problem-text";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useMentionLists } from "@/sections/settings/mention-lists";
import { contentLength, type Draft, nameLength, rolesKey, rolesPath } from "./model";
import { fillEmbed, fillPlaceholders } from "./placeholders";

// The tag forms' fields, and the allowed roles as badges.

/** A name (primary or alias): its label, the input, its length in characters and how a name of
 * two words is called. */
export function NameField({
  id,
  label,
  value,
  errors,
  onChange,
  ...rest
}: {
  readonly id: string;
  readonly label: string;
  readonly value: string;
  readonly errors?: readonly string[] | undefined;
  readonly onChange: (v: string) => void;
} & Omit<ComponentProps<typeof Input>, "id" | "value" | "onChange">) {
  const n = nameLength(value.trim());
  return (
    <Labelled
      id={id}
      label={label}
      errors={errors}
      aside={<Counter id={`${id}-aside`} count={n} max={MaxName} />}
    >
      <Input
        id={id}
        autoComplete="off"
        aria-describedby={describedBy(describe(id, errors), `${id}-args`)}
        aria-invalid={n > MaxName || errors !== undefined}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        {...rest}
      />
      <p id={`${id}-args`} className="text-muted-foreground text-xs">
        {t("tags.nameArgs")}
      </p>
    </Labelled>
  );
}

/** What a tag's texts may hold; a tag pings no role it mentions. */
function useOffers(): Offers {
  return {
    emoji: "all",
    fills: tagFills,
    ...useMentionLists({ roles: { key: rolesKey, path: rolesPath } }),
  };
}

/** What a new and a stored tag's form share: the body, the embed, how both show, the allowed roles and
 * whether calls are deleted, each with the server's refusal under it. */
export function TagFields({
  id,
  value,
  errors,
  people,
  onChange,
}: {
  /** Prefixes the controls' IDs. */
  readonly id: string;
  readonly value: Draft;
  readonly errors: FieldErrors;
  /** Names for the preview's mentions. */
  readonly people?: People;
  readonly onChange: (change: Partial<Draft>, also?: readonly string[]) => void;
}) {
  const { content, embed } = value;
  return (
    <>
      <BodyField
        id={`${id}-body`}
        value={content}
        errors={errors.content}
        onChange={(v) => onChange({ content: v })}
      />
      <EmbedPart
        id={`${id}-embed`}
        value={embed}
        errors={errors.embed}
        // A body may be empty beside an embed.
        onChange={(v) => onChange({ embed: v }, ["content"])}
      />
      <TagPreview content={content} embed={embed} {...(people !== undefined && { people })} />
      <RolesField
        id={`${id}-roles`}
        value={value.allowedRoles}
        errors={errors.allowedRoles}
        onChange={(v) => onChange({ allowedRoles: v })}
      />
      <Check
        id={`${id}-delete`}
        label={t("tags.deleteCall")}
        value={value.deleteCall}
        onChange={(v) => onChange({ deleteCall: v })}
      />
    </>
  );
}

/** A tag's body: its label, the text area and its length in UTF-16 code units. */
function BodyField({
  id,
  value,
  errors,
  onChange,
}: {
  readonly id: string;
  readonly value: string;
  readonly errors: readonly string[] | undefined;
  readonly onChange: (v: string) => void;
}) {
  const n = contentLength(value);
  return (
    <Labelled
      id={id}
      label={t("tags.body")}
      errors={errors}
      aside={<Counter id={`${id}-aside`} count={n} max={MaxContent} />}
    >
      <PostText
        id={id}
        offers={useOffers()}
        aria-describedby={describe(id, errors)}
        aria-invalid={n > MaxContent || errors !== undefined}
        value={value}
        onChange={onChange}
        className="min-h-40 font-mono"
      />
    </Labelled>
  );
}

/** A tag's embed in a form: Add embed while there is none, else its editor. */
function EmbedPart({
  id,
  value,
  errors,
  onChange,
}: {
  readonly id: string;
  readonly value: Embed | null;
  readonly errors: readonly string[] | undefined;
  readonly onChange: (v: Embed | null) => void;
}) {
  const offers = useOffers();
  if (value === null) {
    return (
      <Button
        type="button"
        variant="outline"
        size="sm"
        className="self-start"
        onClick={() => onChange(newEmbed())}
      >
        <Plus aria-hidden />
        {t("embed.add")}
      </Button>
    );
  }
  return (
    <div className="flex min-w-0 flex-col gap-1.5" data-refused={errors !== undefined || undefined}>
      <EmbedEditor
        id={id}
        value={value}
        offers={offers}
        refused={errors !== undefined}
        onChange={onChange}
        onRemove={() => onChange(null)}
      />
      <ProblemText id={`${id}-problem`} messages={errors} />
    </div>
  );
}

/** What a tag's mentions name: `people` and, once a text mentions one, the roles and the channels. */
function useTagNames(texts: readonly string[], people?: People): MentionNames {
  const ids = mentionedIds(texts);
  const roles = useTagRoles(ids.roles.length > 0).data?.roles;
  const channels = useChannelNames(useMentionLists({}).channels, ids.channels.length > 0);
  return { roles, channels, ...(people !== undefined && { people }) };
}

/** A tag's embed as Discord shows it, the placeholders filled as for the viewer. `review`: the
 * stored tag is flagged, and sends the later ones as written. */
export function TagEmbed({
  embed,
  people,
  review = false,
}: {
  readonly embed: Embed;
  readonly people?: People;
  readonly review?: boolean;
}) {
  const shown = fillEmbed(embed, useCaller(), !review);
  return <EmbedPreview embed={shown} names={useTagNames(embedTexts(shown), people)} />;
}

/** The message a tag's body and embed make once saved; nothing while both are blank. */
function TagPreview({
  content,
  embed,
  people,
}: {
  readonly content: string;
  readonly embed: Embed | null;
  readonly people?: People;
}) {
  const shown = embed === null ? null : trimEmbed(embed);
  const text = fillPlaceholders(content, useCaller(), true);
  const names = useMentionNames([text], useTagNames([text], people));
  const labelId = useId();
  if (content.trim() === "" && shown === null) {
    return null;
  }
  return (
    <section aria-labelledby={labelId} className="flex min-w-0 flex-col gap-1.5">
      <span id={labelId} className="font-medium text-sm">
        {t("tags.preview")}
      </span>
      {content.trim() !== "" && (
        <div className="whitespace-pre-wrap break-words rounded-md border p-3 text-sm">
          <Markdown text={text} names={names} />
        </div>
      )}
      {shown !== null && <TagEmbed embed={shown} {...(people !== undefined && { people })} />}
    </section>
  );
}

/** The roles a tag's allowed roles may name (GET /roles), highest first; asked only once
 * `enabled`. */
export function useTagRoles(enabled = true) {
  const api = useApi();
  return useQuery({
    queryKey: rolesKey,
    queryFn: ({ signal }) => api.get<Roles>(rolesPath, signal),
    refetchInterval: pollEvery(slowPollMs),
    enabled,
  });
}

/** A tag's allowed roles; none reads Everyone. */
function RolesField(field: ListFieldProps) {
  const query = useTagRoles();
  const roles = query.data?.roles;
  return (
    <ListField
      {...field}
      label={t("tags.allowedRoles")}
      empty={t("tags.everyone")}
      max={MaxAllowedRoles}
      kind={{
        ...rolesKind(roles ?? [], listStatus(query)),
        nameOf: (role) => roleName(roles, role),
      }}
    />
  );
}

/** A tag's allowed roles as badges, named from the role list; Everyone for none. */
export function RoleBadges({ ids }: { readonly ids: readonly string[] }) {
  const roles = useTagRoles(ids.length > 0);
  if (ids.length === 0) {
    return <span>{t("tags.everyone")}</span>;
  }
  const list = roles.data?.roles;
  return (
    <ul aria-label={t("tags.allowedRoles")} className="flex flex-wrap gap-1.5">
      {ids.map((id) => (
        <li key={id}>
          <Badge variant="outline" className="gap-1.5">
            <RoleDot color={list?.find((r) => r.id === id)?.color} />
            {roleName(list, id)}
          </Badge>
        </li>
      ))}
    </ul>
  );
}
