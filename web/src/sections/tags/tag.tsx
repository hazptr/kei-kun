import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Pencil, Plus, Trash2, XIcon } from "lucide-react";
import { type FormEvent, type ReactNode, useId, useState } from "react";
import { useNavigate, useParams } from "react-router";
import type { Embed } from "@/api/gen/reply";
import { type AddAlias, type Deleted, type EditTag, MaxAliases, type Tag } from "@/api/gen/tags";
import { useApi } from "@/app/api";
import { isNotFound, latest, useInstall, useRecordForm, useReread } from "@/app/form-base";
import { When } from "@/app/list";
import { PersonName } from "@/app/people";
import { ErrorState, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { trimEmbed } from "@/components/embed-model";
import { ChangedBy, ConflictNotice, Problem } from "@/components/form";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button, buttonVariants } from "@/components/ui/button";
import { BackLink } from "./back";
import {
  BodyField,
  DeleteCallField,
  EmbedPart,
  NameField,
  RoleBadges,
  RolesField,
  TagEmbed,
  TagPreview,
} from "./fields";
import {
  aliasesPath,
  aliasPath,
  bodyOk,
  listKey,
  listPath,
  nameOk,
  rolesOk,
  tagId,
  tagKey,
  tagPath,
} from "./model";

// A tag: its names, body, embed, review notes, options and history, with Edit (body and options), Add alias, alias
// removal and Delete.

/** /m/tags/<id>. */
export function TagPage() {
  const id = tagId(useParams().id);
  return id === undefined ? <NotFound /> : <TagView id={id} />;
}

function NotFound() {
  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-3">
      <BackLink />
      <h1 className="font-semibold text-2xl">{t("state.notFound")}</h1>
    </div>
  );
}

function TagView({ id }: { readonly id: number }) {
  const api = useApi();
  const query = useQuery({
    queryKey: tagKey(id),
    queryFn: ({ signal }) => api.get<Tag>(tagPath(id), signal),
  });
  const gone = isNotFound(query.error);
  if (query.data !== undefined) {
    return <TagDetail key={id} tag={query.data} gone={gone} />;
  }
  if (query.isPending) {
    return <Loading />;
  }
  return gone ? (
    <NotFound />
  ) : (
    <ErrorState error={query.error} onRetry={() => void query.refetch()} />
  );
}

const updatedAt = (tag: Tag) => tag.updatedAt;

/** The mutations' shared answer: the tag as it is now goes in the cache, the lists go stale. */
function useTagChange() {
  const queryClient = useQueryClient();
  const install = useInstall();
  return async (tag: Tag) => {
    await install(tagKey(tag.id), latest(tag, updatedAt));
    await queryClient.invalidateQueries({ queryKey: listKey });
  };
}

/** The tag. A deleted one stays while its editor is open. */
function TagDetail({ tag, gone }: { readonly tag: Tag; readonly gone: boolean }) {
  const api = useApi();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const [editing, setEditing] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const remove = useMutation({
    mutationFn: () => api.send<Deleted>("DELETE", tagPath(tag.id)),
    onSuccess: async () => {
      queryClient.removeQueries({ queryKey: tagKey(tag.id) });
      await queryClient.invalidateQueries({ queryKey: listKey });
      await navigate(listPath, { replace: true });
    },
  });
  if (gone && !editing) {
    return <NotFound />;
  }
  const people = tag.people;
  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-6">
      <div className="flex flex-col gap-3">
        <BackLink />
        <div className="flex flex-wrap items-center gap-3">
          <h1 className="break-all font-semibold text-2xl">{tag.name}</h1>
          {tag.review && <Badge variant="secondary">{t("tags.needsReview")}</Badge>}
        </div>
        <div className="flex flex-wrap gap-2">
          <Button variant="outline" size="sm" disabled={editing} onClick={() => setEditing(true)}>
            <Pencil aria-hidden />
            {t("tags.edit")}
          </Button>
          <Button
            variant="outline"
            size="sm"
            disabled={remove.isPending}
            onClick={() => setConfirming(true)}
          >
            <Trash2 aria-hidden />
            {t("tags.delete")}
          </Button>
        </div>
        {remove.isError && <Problem error={remove.error} />}
      </div>
      <dl className="grid grid-cols-1 gap-x-6 gap-y-4 rounded-lg border p-4 sm:grid-cols-[8rem_1fr] md:p-6">
        <Row label={t("tags.aliases")}>
          <Aliases tag={tag} />
        </Row>
        <Row label={t(editing ? "tags.edit" : "tags.body")}>
          {editing ? (
            <EditTagForm tag={tag} gone={gone} onDone={() => setEditing(false)} />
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
        </Row>
        {tag.reviewNotes.length > 0 && (
          <Row label={t("tags.reviewNotes")}>
            <ul className="list-disc pl-4">
              {tag.reviewNotes.map((n) => (
                <li key={n} className="break-words">
                  {n}
                </li>
              ))}
            </ul>
          </Row>
        )}
        {!editing && (
          <>
            <Row label={t("tags.allowedRoles")}>
              <RoleBadges ids={tag.allowedRoles} />
            </Row>
            <Row label={t("tags.deleteCall")}>{t(tag.deleteCall ? "tags.on" : "tags.off")}</Row>
          </>
        )}
        <Row label={t("tags.owner")}>
          <PersonName id={tag.ownerId} person={people[tag.ownerId]} />
        </Row>
        <Row label={t("tags.uses")}>
          <span className="tabular-nums">{tag.uses.toLocaleString()}</span>
        </Row>
        <Row label={t("tags.created")}>
          <When at={tag.createdAt} />
        </Row>
        <Row label={t("tags.updated")}>
          <When at={tag.updatedAt} />
        </Row>
        {tag.updatedBy !== null && (
          <Row label={t("tags.editor")}>
            <PersonName id={tag.updatedBy} person={people[tag.updatedBy]} />
          </Row>
        )}
      </dl>
      <AlertDialog open={confirming} onOpenChange={setConfirming}>
        <AlertDialogContent aria-describedby={undefined}>
          <AlertDialogTitle className="break-all">
            {t("tags.deleteTitle", { name: tag.name })}
          </AlertDialogTitle>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("tags.cancel")}</AlertDialogCancel>
            <AlertDialogAction
              className={buttonVariants({ variant: "destructive" })}
              onClick={() => remove.mutate()}
            >
              {t("tags.delete")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

/** What the editor changes. */
interface TagFields {
  readonly content: string;
  readonly embed: Embed | null;
  readonly roles: readonly string[];
  readonly deleteCall: boolean;
}

function fieldsOf(tag: Tag): TagFields {
  return {
    content: tag.content,
    embed: tag.embed,
    roles: tag.allowedRoles,
    deleteCall: tag.deleteCall,
  };
}

/** The body and options' editor, prefilled; Save sends them, Cancel drops them. */
function EditTagForm({
  tag,
  gone,
  onDone,
}: {
  readonly tag: Tag;
  readonly gone: boolean;
  readonly onDone: () => void;
}) {
  const api = useApi();
  const changed = useTagChange();
  const id = useId();
  const form = useRecordForm<Tag, TagFields>({
    current: tag,
    version: updatedAt,
    gone,
    reread: useReread<Tag>(tagKey(tag.id)),
    fields: fieldsOf,
    save: ({ content, embed, roles, deleteCall }, base) => {
      const sent = embed === null ? null : trimEmbed(embed);
      const body: EditTag = {
        content,
        allowedRoles: [...roles],
        deleteCall,
        baseUpdatedAt: base.updatedAt,
      };
      if (sent !== null) {
        body.embed = sent;
      }
      return api.send<Tag>("PATCH", tagPath(tag.id), body);
    },
    onSaved: async (next) => {
      await changed(next);
      onDone();
    },
  });
  const { content, embed, roles, deleteCall } = form.value;
  const ready = bodyOk(content, embed) && rolesOk(roles) && form.ready;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (ready) {
      form.submit();
    }
  };
  return (
    <form onSubmit={submit} className="flex flex-col gap-4">
      <fieldset
        disabled={form.saving}
        className="m-0 flex min-w-0 flex-col gap-4 border-0 p-0 disabled:opacity-70"
      >
        <BodyField
          id={`${id}-body`}
          label={t("tags.body")}
          value={content}
          onChange={(v) => form.change({ content: v })}
        />
        <EmbedPart
          id={`${id}-embed`}
          value={embed}
          refused={form.problem !== null}
          onChange={(v) => form.change({ embed: v })}
        />
        <TagPreview content={content} embed={embed} people={tag.people} />
        <RolesField id={`${id}-roles`} value={roles} onChange={(v) => form.change({ roles: v })} />
        <DeleteCallField
          id={`${id}-delete`}
          value={deleteCall}
          onChange={(v) => form.change({ deleteCall: v })}
        />
      </fieldset>
      <ConflictNotice
        conflict={form.conflict}
        detail={(now) => <ChangedBy by={now.updatedBy} people={now.people} at={now.updatedAt} />}
        onReload={form.reload}
      />
      {form.problem !== null && <Problem error={form.problem} />}
      <div className="flex justify-end gap-2">
        <Button type="button" variant="outline" size="sm" onClick={onDone}>
          {t("tags.cancel")}
        </Button>
        <Button type="submit" size="sm" disabled={!ready}>
          {t("tags.save")}
        </Button>
      </div>
    </form>
  );
}

/** The aliases, each removable, and Add alias opening its form. */
function Aliases({ tag }: { readonly tag: Tag }) {
  const api = useApi();
  const changed = useTagChange();
  const id = useId();
  const [adding, setAdding] = useState(false);
  const [alias, setAlias] = useState("");
  const add = useMutation({
    mutationFn: (body: AddAlias) => api.send<Tag>("POST", aliasesPath(tag.id), body),
    onSuccess: async (next) => {
      await changed(next);
      setAlias("");
      setAdding(false);
    },
  });
  const drop = useMutation({
    mutationFn: (name: string) => api.send<Tag>("DELETE", aliasPath(tag.id, name)),
    onSuccess: changed,
  });
  const full = tag.aliases.length >= MaxAliases;
  const ready = nameOk(alias) && !add.isPending;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (ready) {
      add.mutate({ alias: alias.trim() });
    }
  };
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
            onClick={() => setAdding(true)}
          >
            <Plus aria-hidden />
            {t("tags.addAlias")}
          </Button>
        )}
      </div>
      {drop.isError && <Problem error={drop.error} />}
      {adding && (
        <form onSubmit={submit} className="flex flex-col gap-3">
          <NameField
            id={`${id}-alias`}
            label={t("tags.alias")}
            value={alias}
            onChange={setAlias}
            autoFocus
          />
          {add.isError && <Problem error={add.error} />}
          <div className="flex justify-end gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => {
                setAdding(false);
                setAlias("");
                add.reset();
              }}
            >
              {t("tags.cancel")}
            </Button>
            <Button type="submit" size="sm" disabled={!ready}>
              {t("tags.addAlias")}
            </Button>
          </div>
        </form>
      )}
    </div>
  );
}

function Row({ label, children }: { readonly label: string; readonly children: ReactNode }) {
  return (
    <div className="contents">
      <dt className="font-medium text-muted-foreground text-sm">{label}</dt>
      <dd className="-mt-3 min-w-0 text-sm sm:mt-0">{children}</dd>
    </div>
  );
}
