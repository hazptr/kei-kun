import { useQuery } from "@tanstack/react-query";
import { Plus } from "lucide-react";
import { type ComponentProps, useId } from "react";
import type { Embed } from "@/api/gen/reply";
import { MaxAllowedRoles, MaxContent, MaxName, type Roles } from "@/api/gen/tags";
import { useApi } from "@/app/api";
import { avatarUrl, defaultAvatarUrl } from "@/app/avatar";
import { useNow } from "@/app/clock";
import type { People } from "@/app/people";
import { pollEvery, slowPollMs } from "@/app/query";
import { useSession } from "@/app/session";
import { t } from "@/app/strings";
import { Markdown, type MentionNames, useMentionNames } from "@/components/discord-markdown";
import { mentionedIds } from "@/components/discord-markdown-model";
import { EmbedEditor, EmbedPreview } from "@/components/embed";
import { embedTexts, newEmbed, trimEmbed } from "@/components/embed-model";
import { Counter } from "@/components/form";
import { ListPicker, listStatus, RoleDot, rolesKind } from "@/components/picker";
import { useChannelNames } from "@/components/post-text/mentions";
import { type Offers, PostText } from "@/components/post-text/post-text";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { useMentionLists } from "@/sections/settings/mention-lists";
import { contentLength, nameLength, roleNameOf, rolesKey, rolesPath } from "./model";
import { type Caller, fillEmbed, fillPlaceholders } from "./placeholders";

// The tag forms' fields, and the allowed roles as badges.

interface FieldProps {
  readonly id: string;
  readonly label: string;
  readonly value: string;
  readonly onChange: (v: string) => void;
}

/** A name (primary or alias): its label, the input, its length in characters and how a name of
 * two words is called. */
export function NameField({
  id,
  label,
  value,
  onChange,
  ...rest
}: FieldProps & Omit<ComponentProps<typeof Input>, "id" | "value" | "onChange">) {
  const n = nameLength(value.trim());
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="flex items-baseline justify-between gap-2">
        <label htmlFor={id} className="font-medium text-sm">
          {label}
        </label>
        <Counter id={`${id}-count`} count={n} max={MaxName} />
      </div>
      <Input
        id={id}
        autoComplete="off"
        aria-describedby={`${id}-count ${id}-args`}
        aria-invalid={n > MaxName}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        {...rest}
      />
      <p id={`${id}-args`} className="text-muted-foreground text-xs">
        {t("tags.nameArgs")}
      </p>
    </div>
  );
}

/** What a tag's texts may hold; a tag pings no role it mentions. */
function useOffers(): Offers {
  return { emoji: "all", ...useMentionLists({ roles: { key: rolesKey, path: rolesPath } }) };
}

/** A tag's body: its label, the text area and its length in UTF-16 code units. */
export function BodyField({ id, label, value, onChange }: FieldProps) {
  const n = contentLength(value);
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="flex items-baseline justify-between gap-2">
        <label htmlFor={id} className="font-medium text-sm">
          {label}
        </label>
        <Counter id={`${id}-count`} count={n} max={MaxContent} />
      </div>
      <PostText
        id={id}
        offers={useOffers()}
        aria-describedby={`${id}-count`}
        aria-invalid={n > MaxContent}
        value={value}
        onChange={onChange}
        className="min-h-40 font-mono"
      />
      <p className="font-mono text-muted-foreground text-xs">{t("tags.placeholders")}</p>
    </div>
  );
}

/** A tag's embed in a form: Add embed while there is none, else its editor. `refused`: the server
 * refused the tag. */
export function EmbedPart({
  id,
  value,
  refused,
  onChange,
}: {
  readonly id: string;
  readonly value: Embed | null;
  readonly refused: boolean;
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
    <EmbedEditor
      id={id}
      value={value}
      offers={offers}
      refused={refused}
      onChange={onChange}
      onRemove={() => onChange(null)}
    />
  );
}

/** What a tag's mentions name: `people` and, once a text mentions one, the roles and the channels. */
function useTagNames(texts: readonly string[], people?: People): MentionNames {
  const ids = mentionedIds(texts);
  const roles = useTagRoles(ids.roles.length > 0).data?.roles;
  const channels = useChannelNames(useMentionLists({}).channels, ids.channels.length > 0);
  return { roles, channels, ...(people !== undefined && { people }) };
}

/** The viewer as the tag's placeholders show them. */
function useCaller(): Caller {
  const { user } = useSession().me;
  const avatar = avatarUrl(user) || defaultAvatarUrl(user.id, "0");
  return { id: user.id, name: user.name, avatar, now: useNow() };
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
export function TagPreview({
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

/** A tag's allowed roles: the settings pages' role picker; none reads Everyone. */
export function RolesField({
  id,
  value,
  onChange,
}: {
  readonly id: string;
  readonly value: readonly string[];
  readonly onChange: (v: readonly string[]) => void;
}) {
  const roles = useTagRoles();
  const labelId = `${id}-label`;
  const over = value.length > MaxAllowedRoles;
  const known = roles.data?.roles ?? [];
  const kind = rolesKind(known, listStatus(roles));
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="flex items-baseline justify-between gap-2">
        <span id={labelId} className="font-medium text-sm">
          {t("tags.allowedRoles")}
        </span>
        {value.length === 0 ? (
          <span id={`${id}-state`} className="text-muted-foreground text-xs">
            {t("tags.everyone")}
          </span>
        ) : (
          <Counter id={`${id}-state`} count={value.length} max={MaxAllowedRoles} />
        )}
      </div>
      <ListPicker
        id={id}
        labelId={labelId}
        label={t("tags.allowedRoles")}
        value={value}
        onChange={onChange}
        invalid={over}
        describedBy={`${id}-state`}
        {...kind}
        nameOf={(role) =>
          roleNameOf(known, role) ?? (roles.data !== undefined ? t("tags.deletedRole") : role)
        }
      />
    </div>
  );
}

/** Whether a prefix call the tag answers is deleted: a checkbox. */
export function DeleteCallField({
  id,
  value,
  onChange,
}: {
  readonly id: string;
  readonly value: boolean;
  readonly onChange: (v: boolean) => void;
}) {
  return (
    <div className="flex items-center gap-2.5">
      <Checkbox id={id} checked={value} onCheckedChange={(v) => onChange(v === true)} />
      <label htmlFor={id} className="font-medium text-sm">
        {t("tags.deleteCall")}
      </label>
    </div>
  );
}

/** A tag's allowed roles as badges, named from the role list; Everyone for none. */
export function RoleBadges({ ids }: { readonly ids: readonly string[] }) {
  const roles = useTagRoles(ids.length > 0);
  if (ids.length === 0) {
    return <span>{t("tags.everyone")}</span>;
  }
  const list = roles.data?.roles ?? [];
  return (
    <ul aria-label={t("tags.allowedRoles")} className="flex flex-wrap gap-1.5">
      {ids.map((id) => (
        <li key={id}>
          <Badge variant="outline" className="gap-1.5">
            <RoleDot color={list.find((r) => r.id === id)?.color} />
            {roleNameOf(list, id) ?? (roles.data !== undefined ? t("tags.deletedRole") : id)}
          </Badge>
        </li>
      ))}
    </ul>
  );
}
