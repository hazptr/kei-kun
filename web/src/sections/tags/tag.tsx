import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Pencil, Plus, Trash2, XIcon } from "lucide-react";
import { type FormEvent, type ReactNode, useId, useState } from "react";
import { useNavigate, useParams } from "react-router";
import type { Embed } from "@/api/gen/reply";
import { type AddAlias, type Deleted, type EditTag, MaxAliases, type Tag } from "@/api/gen/tags";
import { CodeNotFound } from "@/api/gen/webapi";
import { ApiError, useApi } from "@/app/api";
import { When } from "@/app/list";
import { PersonName } from "@/app/people";
import { ErrorState, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { EmbedPreview } from "@/components/embed";
import { trimEmbed } from "@/components/embed-model";
import { Problem } from "@/components/form";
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
import { BodyField, DeleteCallField, EmbedPart, NameField, RoleBadges, RolesField } from "./fields";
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
  if (query.isPending) {
    return <Loading />;
  }
  if (query.isError) {
    if (query.error instanceof ApiError && query.error.code === CodeNotFound) {
      return <NotFound />;
    }
    return <ErrorState error={query.error} onRetry={() => void query.refetch()} />;
  }
  return <TagDetail tag={query.data} />;
}

/** The mutations' shared answer: the tag as it is now goes in the cache, the lists go stale. */
function useTagChange() {
  const queryClient = useQueryClient();
  return async (tag: Tag) => {
    queryClient.setQueryData(tagKey(tag.id), tag);
    await queryClient.invalidateQueries({ queryKey: listKey });
  };
}

function TagDetail({ tag }: { readonly tag: Tag }) {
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
            <EditTagForm tag={tag} onDone={() => setEditing(false)} />
          ) : (
            <div className="flex flex-col gap-3">
              {tag.content !== "" && (
                <pre className="whitespace-pre-wrap break-words font-mono text-sm">
                  {tag.content}
                </pre>
              )}
              {tag.embed !== null && <EmbedPreview embed={tag.embed} />}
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

/** The body and options' editor, prefilled; Save sends them, Cancel drops them. */
function EditTagForm({ tag, onDone }: { readonly tag: Tag; readonly onDone: () => void }) {
  const api = useApi();
  const changed = useTagChange();
  const id = useId();
  const [content, setContent] = useState(tag.content);
  const [embed, setEmbed] = useState<Embed | null>(tag.embed);
  const [roles, setRoles] = useState<readonly string[]>(tag.allowedRoles);
  const [deleteCall, setDeleteCall] = useState(tag.deleteCall);
  const save = useMutation({
    mutationFn: (body: EditTag) => api.send<Tag>("PATCH", tagPath(tag.id), body),
    onSuccess: async (next) => {
      await changed(next);
      onDone();
    },
  });
  const ready = bodyOk(content, embed) && rolesOk(roles) && !save.isPending;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (ready) {
      const sent = embed === null ? null : trimEmbed(embed);
      const body: EditTag = { content, allowedRoles: [...roles], deleteCall };
      if (sent !== null) {
        body.embed = sent;
      }
      save.mutate(body);
    }
  };
  return (
    <form onSubmit={submit} className="flex flex-col gap-4">
      <BodyField id={`${id}-body`} label={t("tags.body")} value={content} onChange={setContent} />
      <EmbedPart id={`${id}-embed`} value={embed} onChange={setEmbed} />
      <RolesField id={`${id}-roles`} value={roles} onChange={setRoles} />
      <DeleteCallField id={`${id}-delete`} value={deleteCall} onChange={setDeleteCall} />
      {save.isError && <Problem error={save.error} />}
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
