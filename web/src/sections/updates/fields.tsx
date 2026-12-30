import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { Plus } from "lucide-react";
import { useEffect, useState } from "react";
import {
  type Channels,
  type Extension,
  type Extensions,
  MaxPost,
  MaxShort,
  MaxTitle,
  type Update,
} from "@/api/gen/updates";
import { useApi } from "@/app/api";
import { pollEvery, slowPollMs } from "@/app/query";
import { searchDelayMs, searchText } from "@/app/search";
import { t } from "@/app/strings";
import { mentionedIds } from "@/components/discord-markdown-model";
import type { FieldErrors } from "@/components/field-errors";
import { Check, Counter, describe, Labelled } from "@/components/form";
import { filterGroups, ListPicker, listStatus } from "@/components/picker";
import { PostPreview } from "@/components/post-preview";
import { type Offers, PostText } from "@/components/post-text/post-text";
import { Input } from "@/components/ui/input";
import { useMentionLists } from "@/sections/settings/mention-lists";
import {
  channelsKey,
  channelsPath,
  characters,
  type Draft,
  extensionsKey,
  extensionsPath,
  postLength,
  postText,
} from "./model";

// An update's fields, each with the server's refusal under it, and how its post will look.

/** Where updates are posted, the channels a text may mention, and what a post has besides its texts. */
export function useChannels() {
  const api = useApi();
  return useQuery({
    queryKey: channelsKey,
    queryFn: ({ signal }) => api.get<Channels>(channelsPath, signal),
    refetchInterval: pollEvery(slowPollMs),
  });
}

/** What the texts may hold; they ping nobody and fill nothing in. */
function useOffers(): Offers {
  return {
    emoji: "all",
    fills: [],
    ...useMentionLists({ channels: { key: channelsKey, path: channelsPath } }),
  };
}

interface FieldsProps {
  /** Prefixes the controls' IDs, each ending in its field's name. */
  readonly id: string;
  readonly value: Draft;
  /** Those of the saved names that a listed extension has by now. */
  readonly listedNames: readonly string[];
  /** What the post's last line is dated. */
  readonly date: string;
  /** The update's post; without one it will be in the settings' channel. */
  readonly post?: Pick<Update, "news" | "published"> | undefined;
  readonly errors: FieldErrors;
  readonly onChange: (change: Partial<Draft>, also?: readonly string[]) => void;
}

export function UpdateFields({
  id,
  value,
  listedNames,
  date,
  post,
  errors,
  onChange,
}: FieldsProps) {
  const offers = useOffers();
  const { data: channels } = useChannels();
  const { title, text, short, publish } = value;
  const [titleId, textId, shortId] = [`${id}-title`, `${id}-text`, `${id}-short`];
  const length = postLength(value, channels?.room ?? 0);
  const listed = listedNames.filter((n) => value.names.includes(n));
  return (
    <>
      <Labelled
        id={titleId}
        label={t("updates.field.title")}
        errors={errors.title}
        aside={<Counter id={`${titleId}-aside`} count={characters(title)} max={MaxTitle} />}
      >
        <Input
          id={titleId}
          autoComplete="off"
          value={title}
          aria-invalid={characters(title) > MaxTitle || errors.title !== undefined}
          aria-describedby={describe(titleId, errors.title)}
          onChange={(e) => onChange({ title: e.target.value }, ["text"])}
        />
      </Labelled>
      <Labelled
        id={textId}
        label={t("updates.text")}
        errors={errors.text}
        aside={<Counter id={`${textId}-aside`} count={length} max={MaxPost} />}
      >
        <PostText
          id={textId}
          offers={offers}
          className="min-h-40 font-mono"
          value={text}
          aria-invalid={length > MaxPost || errors.text !== undefined}
          aria-describedby={describe(textId, errors.text)}
          onChange={(v) => onChange({ text: v })}
        />
      </Labelled>
      <ExtensionsField
        id={`${id}-extensions`}
        value={value.extensions}
        errors={errors.extensions}
        onChange={(extensions) => onChange({ extensions }, ["text", "short"])}
      />
      <NamesField
        id={`${id}-names`}
        value={value.names}
        errors={
          errors.names ??
          (listed.length === 0 ? undefined : [t("updates.nowListed", { names: listed.join(", ") })])
        }
        onChange={(names) => onChange({ names }, ["short"])}
      />
      <Labelled
        id={shortId}
        label={t("updates.short")}
        errors={errors.short}
        aside={<Counter id={`${shortId}-aside`} count={characters(short)} max={MaxShort} />}
      >
        <PostText
          id={shortId}
          offers={offers}
          className="min-h-16 font-mono"
          value={short}
          aria-invalid={characters(short) > MaxShort || errors.short !== undefined}
          aria-describedby={describe(shortId, errors.short)}
          onChange={(v) => onChange({ short: v })}
        />
      </Labelled>
      {(post ?? channels?.target)?.news === true && (
        <Check
          id={`${id}-publish`}
          label={t("updates.publish")}
          value={publish}
          disabled={post?.published}
          onChange={(v) => onChange({ publish: v })}
        />
      )}
      <Preview draft={value} word={channels?.updated ?? ""} date={date} channels={channels} />
    </>
  );
}

/** The post as Discord shows it, the channels it mentions named. */
function Preview({
  draft,
  word,
  date,
  channels,
}: {
  readonly draft: Draft;
  readonly word: string;
  readonly date: string;
  readonly channels: Channels | undefined;
}) {
  const blank = draft.title.trim() === "" && draft.text.trim() === "";
  const text = blank || word === "" ? "" : postText(draft, word, date);
  const named = mentionedIds([text]).channels.length > 0;
  return (
    <PostPreview text={text} embed={null} names={named ? { channels: channels?.channels } : {}} />
  );
}

/** What tells an extension from one of the same name: its language, or that it is no longer listed. */
function noteOf(x: Extension): string | undefined {
  if (!x.listed) {
    return t("updates.notListed");
  }
  return x.lang === "" ? undefined : x.lang;
}

const optionOf = (x: Extension) => {
  const note = noteOf(x);
  return { id: x.pkg, name: x.name, marker: null, ...(note !== undefined && { note }) };
};

/** `v` once it has stayed the same for searchDelayMs. */
function useSettled(v: string): string {
  const [settled, setSettled] = useState(v);
  useEffect(() => {
    const timer = setTimeout(() => setSettled(v), searchDelayMs);
    return () => clearTimeout(timer);
  }, [v]);
  return settled;
}

/** The extensions an update is about, picked from those the server finds. */
function ExtensionsField({
  id,
  value,
  errors,
  onChange,
}: {
  readonly id: string;
  readonly value: readonly Extension[];
  readonly errors: readonly string[] | undefined;
  readonly onChange: (v: readonly Extension[]) => void;
}) {
  const api = useApi();
  // null until the picker is opened.
  const [typed, setTyped] = useState<string | null>(null);
  const wanted = searchText(typed ?? "");
  const q = useSettled(wanted);
  const query = useQuery({
    queryKey: extensionsKey(q),
    queryFn: ({ signal }) => api.get<Extensions>(extensionsPath(q), signal),
    placeholderData: keepPreviousData,
    enabled: typed !== null,
  });
  const found = query.data?.items ?? [];
  const groups = [{ id: "", options: found.map(optionOf) }];
  // What was found for the text before stays while it matches: Enter picks nothing else.
  const waits = q !== wanted || query.isPlaceholderData;
  const shown = waits ? filterGroups(groups, wanted) : groups;
  const of = (pkg: string) => value.find((x) => x.pkg === pkg) ?? found.find((x) => x.pkg === pkg);
  return (
    <Labelled id={id} group label={t("updates.extensions")} errors={errors}>
      <ListPicker
        id={id}
        labelId={`${id}-label`}
        label={t("updates.extensions")}
        invalid={errors !== undefined}
        describedBy={errors !== undefined ? `${id}-problem` : undefined}
        groups={shown}
        onSearch={setTyped}
        status={waits && shown.length === 0 && !query.isError ? "pending" : listStatus(query)}
        value={value.map((x) => x.pkg)}
        onChange={(pkgs) => onChange(pkgs.flatMap((pkg) => of(pkg) ?? []))}
        nameOf={(pkg) => of(pkg)?.name ?? pkg}
        noteOf={(pkg) => {
          const x = of(pkg);
          return x && noteOf(x);
        }}
        markerOf={() => null}
        addLabel={t("updates.addExtension")}
        searchLabel={t("updates.searchExtensions")}
      />
    </Labelled>
  );
}

/** The typed names of what isn't listed. */
function NamesField({
  id,
  value,
  errors,
  onChange,
}: {
  readonly id: string;
  readonly value: readonly string[];
  readonly errors: readonly string[] | undefined;
  readonly onChange: (v: readonly string[]) => void;
}) {
  return (
    <Labelled id={id} group label={t("updates.names")} errors={errors}>
      <ListPicker
        id={id}
        labelId={`${id}-label`}
        label={t("updates.names")}
        invalid={errors !== undefined}
        describedBy={errors !== undefined ? `${id}-problem` : undefined}
        groups={[]}
        status="success"
        value={value}
        onChange={onChange}
        nameOf={(name) => name}
        markerOf={() => null}
        addLabel={t("updates.addName")}
        searchLabel={t("updates.enterName")}
        typed={(name) =>
          value.includes(name)
            ? undefined
            : {
                id: name,
                name: t("settings.addTyped", { name }),
                marker: <Plus aria-hidden className="size-4 shrink-0 text-muted-foreground" />,
              }
        }
      />
    </Labelled>
  );
}
