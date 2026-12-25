import { useMutation, useQuery } from "@tanstack/react-query";
import { Pencil, Plus, XIcon } from "lucide-react";
import { useId, useState } from "react";
import { useParams } from "react-router";
import { type AddAlias, type EditTag, MaxAliases, type Tag } from "@/api/gen/tags";
import { useApi } from "@/app/api";
import { useReread } from "@/app/form-base";
import { When } from "@/app/list";
import { PersonName } from "@/app/people";
import {
  DeleteButton,
  Detail,
  Details,
  type PageForm,
  RecordNotFound,
  RecordPage,
  RecordState,
  type SentForm,
  useDelete,
  usePageForm,
  useSentForm,
  useStored,
} from "@/app/record";
import { t } from "@/app/strings";
import { ChangedBy, ConflictNotice, Problem } from "@/components/form";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Back } from "./back";
import { NameField, RoleBadges, TagEmbed, TagFields } from "./fields";
import {
  aliasesPath,
  aliasPath,
  type Draft,
  draftOf,
  draftOk,
  nameOk,
  sentDraft,
  tagId,
  tagKey,
  tagPath,
  tags,
} from "./model";

// A tag: its names, body, embed, review notes, options and history, with Edit (body and options), Add alias, alias
// removal and Delete.

/** /m/tags/<id>. */
export function TagPage() {
  const id = tagId(useParams().id);
  return id === undefined ? <RecordNotFound back={<Back />} /> : <TagView id={id} />;
}

function TagView({ id }: { readonly id: number }) {
  const api = useApi();
  const query = useQuery({
    queryKey: tagKey(id),
    queryFn: ({ signal }) => api.get<Tag>(tagPath(id), signal),
  });
  return (
    <RecordState query={query} back={<Back />}>
      {(tag, gone) => <TagDetail key={id} tag={tag} gone={gone} />}
    </RecordState>
  );
}

const updatedAt = (tag: Tag) => tag.updatedAt;

interface NewAlias {
  readonly alias: string;
}

const noAlias: NewAlias = { alias: "" };
const blankAlias = () => noAlias;
const aliasOk = ({ alias }: NewAlias) => nameOk(alias);

/** The tag. A deleted one stays while its editor is open or an alias is typed. */
function TagDetail({ tag, gone }: { readonly tag: Tag; readonly gone: boolean }) {
  const api = useApi();
  const changed = useStored(tags);
  const [adding, setAdding] = useState(false);
  const alias = useSentForm<Tag | null, NewAlias, Tag>({
    current: null,
    gone,
    reread: useReread<Tag>(tagKey(tag.id)),
    fields: blankAlias,
    ok: aliasOk,
    save: (draft) => {
      const body: AddAlias = { alias: draft.alias.trim() };
      return api.send<Tag>("POST", aliasesPath(tag.id), body);
    },
    onSaved: async (next) => {
      await changed(next);
      setAdding(false);
    },
  });
  const [editing, setEditing] = useState(false);
  const form = usePageForm<Tag, Draft, Tag>({
    kind: tags,
    beside: alias,
    current: tag,
    version: updatedAt,
    gone,
    reread: useReread<Tag>(tagKey(tag.id)),
    fields: draftOf,
    ok: draftOk,
    save: (draft, base) => {
      const body: EditTag = { ...sentDraft(draft), baseUpdatedAt: base.updatedAt };
      return api.send<Tag>("PATCH", tagPath(tag.id), body);
    },
    onSaved: () => setEditing(false),
  });
  const remove = useDelete(tags, tag, form);
  if (gone && !editing && !alias.edited) {
    return <RecordNotFound back={<Back />} />;
  }
  const people = tag.people;
  return (
    <RecordPage
      back={<Back />}
      title={tag.name}
      form={form}
      badges={tag.review && <Badge variant="secondary">{t("tags.needsReview")}</Badge>}
      head={
        <>
          <div className="flex flex-wrap gap-2">
            <Button variant="outline" size="sm" disabled={editing} onClick={() => setEditing(true)}>
              <Pencil aria-hidden />
              {t("tags.edit")}
            </Button>
            <DeleteButton
              remove={remove}
              label={t("tags.delete")}
              title={t("tags.deleteTitle", { name: tag.name })}
            />
          </div>
          {remove.isError && <Problem error={remove.error} />}
        </>
      }
    >
      <Details>
        <Detail label={t("tags.aliases")}>
          <Aliases tag={tag} form={alias} adding={adding} onAdding={setAdding} />
        </Detail>
        <Detail label={t(editing ? "tags.edit" : "tags.body")}>
          {editing ? (
            <EditTagForm
              form={form}
              onCancel={() => {
                form.discard();
                setEditing(false);
              }}
            />
          ) : (
            <div className="flex flex-col gap-3">
              {tag.content !== "" && (
                <pre className="whitespace-pre-wrap break-words font-mono text-sm">
                  {tag.content}
                </pre>
              )}
              {tag.embed !== null && (
                <TagEmbed embed={tag.embed} people={people} review={tag.review} />
              )}
            </div>
          )}
        </Detail>
        {tag.reviewNotes.length > 0 && (
          <Detail label={t("tags.reviewNotes")}>
            <ul className="list-disc pl-4">
              {tag.reviewNotes.map((n) => (
                <li key={n} className="break-words">
                  {n}
                </li>
              ))}
            </ul>
          </Detail>
        )}
        {!editing && (
          <>
            <Detail label={t("tags.allowedRoles")}>
              <RoleBadges ids={tag.allowedRoles} />
            </Detail>
            <Detail label={t("tags.deleteCall")}>
              {t(tag.deleteCall ? "tags.on" : "tags.off")}
            </Detail>
          </>
        )}
        <Detail label={t("tags.owner")}>
          <PersonName id={tag.ownerId} person={people[tag.ownerId]} />
        </Detail>
        <Detail label={t("tags.uses")}>
          <span className="tabular-nums">{tag.uses.toLocaleString()}</span>
        </Detail>
        <Detail label={t("tags.created")}>
          <When at={tag.createdAt} />
        </Detail>
        <Detail label={t("tags.updated")}>
          <When at={tag.updatedAt} />
        </Detail>
        {tag.updatedBy !== null && (
          <Detail label={t("tags.editor")}>
            <PersonName id={tag.updatedBy} person={people[tag.updatedBy]} />
          </Detail>
        )}
      </Details>
    </RecordPage>
  );
}

/** The body and options' editor, prefilled; Save sends them, Cancel drops them. */
function EditTagForm({
  form,
  onCancel,
}: {
  readonly form: PageForm<Tag, Draft>;
  readonly onCancel: () => void;
}) {
  const id = useId();
  return (
    <form {...form.element} className="flex flex-col gap-4">
      <fieldset
        disabled={form.saving}
        className="m-0 flex min-w-0 flex-col gap-4 border-0 p-0 disabled:opacity-70"
      >
        <TagFields
          id={id}
          value={form.value}
          errors={form.errors}
          people={form.base.people}
          onChange={form.change}
        />
      </fieldset>
      <ConflictNotice
        conflict={form.conflict}
        detail={(now) => <ChangedBy by={now.updatedBy} people={now.people} at={now.updatedAt} />}
        onReload={form.reload}
      />
      {form.problem !== null && <Problem error={form.problem} />}
      <div className="flex justify-end gap-2">
        <Button type="button" variant="outline" size="sm" onClick={onCancel}>
          {t("tags.cancel")}
        </Button>
        <Button type="submit" size="sm" disabled={!form.ready}>
          {t("tags.save")}
        </Button>
      </div>
    </form>
  );
}

/** The aliases, each removable, and Add alias opening its form. */
function Aliases({
  tag,
  form,
  adding,
  onAdding,
}: {
  readonly tag: Tag;
  readonly form: SentForm<Tag | null, NewAlias>;
  readonly adding: boolean;
  readonly onAdding: (adding: boolean) => void;
}) {
  const api = useApi();
  const changed = useStored(tags);
  const id = useId();
  const drop = useMutation({
    mutationFn: (name: string) => api.send<Tag>("DELETE", aliasPath(tag.id, name)),
    onSuccess: changed,
  });
  const full = tag.aliases.length >= MaxAliases;
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-1.5">
        {tag.aliases.length === 0 && (
          <span className="text-muted-foreground">{t("tags.none")}</span>
        )}
        {tag.aliases.map((a) => (
          <span
            key={a}
            className="inline-flex min-w-0 items-center gap-1 rounded-md bg-secondary py-0.5 pr-0.5 pl-2 font-medium text-xs"
          >
            <span className="max-w-48 truncate">{a}</span>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              className="size-8 sm:size-6"
              aria-label={t("tags.removeAlias", { name: a })}
              disabled={drop.isPending}
              onClick={() => drop.mutate(a)}
            >
              <XIcon aria-hidden />
            </Button>
          </span>
        ))}
        {!adding && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="text-muted-foreground"
            disabled={full}
            onClick={() => onAdding(true)}
          >
            <Plus aria-hidden />
            {t("tags.addAlias")}
          </Button>
        )}
      </div>
      {drop.isError && <Problem error={drop.error} />}
      {adding && (
        <form {...form.element} className="flex flex-col gap-3">
          <fieldset disabled={form.saving} className="m-0 min-w-0 border-0 p-0 disabled:opacity-70">
            <NameField
              id={`${id}-alias`}
              label={t("tags.alias")}
              value={form.value.alias}
              errors={form.errors.alias}
              onChange={(alias) => form.change({ alias })}
              autoFocus
            />
          </fieldset>
          <ConflictNotice conflict={form.conflict} onReload={form.reload} />
          {form.problem !== null && <Problem error={form.problem} />}
          <div className="flex justify-end gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => {
                onAdding(false);
                form.discard();
              }}
            >
              {t("tags.cancel")}
            </Button>
            <Button type="submit" size="sm" disabled={!form.ready}>
              {t("tags.addAlias")}
            </Button>
          </div>
        </form>
      )}
    </div>
  );
}
