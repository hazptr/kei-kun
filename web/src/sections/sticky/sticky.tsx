import { useQuery } from "@tanstack/react-query";
import { ExternalLink } from "lucide-react";
import { type ReactNode, useId } from "react";
import { Link, Navigate, useParams } from "react-router";
import type { Person } from "@/api/gen/people";
import type { CreateSticky, EditSticky, Sticky } from "@/api/gen/sticky";
import { useApi } from "@/app/api";
import { useReread } from "@/app/form-base";
import { isId, When } from "@/app/list";
import { PersonName } from "@/app/people";
import { pollEvery } from "@/app/query";
import {
  DeleteButton,
  type PageForm,
  RecordNotFound,
  RecordPage,
  RecordState,
  useDelete,
  usePageForm,
} from "@/app/record";
import { useSession } from "@/app/session";
import { t } from "@/app/strings";
import { ChangedBy, ConflictNotice, Problem } from "@/components/form";
import { Button } from "@/components/ui/button";
import { Back } from "./back";
import { ChannelField, StickyFields } from "./fields";
import {
  capManage,
  channelName,
  type Draft,
  draftOf,
  draftOk,
  emptyDraft,
  inputOf,
  listPath,
  pollFor,
  stickies,
  stickiesPath,
  stickyKey,
  stickyPath,
} from "./model";
import { PostProblem, StateBadge } from "./state";

// A sticky's page: the form for a new or stored one, what became of it in its channel, and
// Delete. A viewer without sticky.manage sees the fields disabled and no buttons.

/** Whether the viewer may change stickies. */
function useCanManage(): boolean {
  return useSession().me.caps.includes(capManage);
}

interface NewDraft extends Draft {
  readonly channelId: string | null;
}

const empty: NewDraft = { ...emptyDraft, channelId: null };
const blank = () => empty;
const newOk = (draft: NewDraft) => draft.channelId !== null && draftOk(draft);
const fieldsOf = (s: Sticky) => draftOf(s.input);
const updatedAt = (s: Sticky) => s.updatedAt;

/** /m/sticky/new. */
export function NewStickyPage() {
  const api = useApi();
  const id = useId();
  const canManage = useCanManage();
  const form = usePageForm<Sticky | null, NewDraft, Sticky>({
    kind: stickies,
    readOnly: !canManage,
    current: null,
    fields: blank,
    ok: newOk,
    save: ({ channelId, ...draft }) => {
      const body: CreateSticky = { channelId: channelId ?? "", sticky: inputOf(draft) };
      return api.send<Sticky>("POST", stickiesPath, body);
    },
    onSaved: (_, open) => open(listPath),
  });
  if (!canManage && !form.guard.leaving.held) {
    return <Navigate to={listPath} replace />;
  }
  return (
    <RecordPage back={<Back />} title={t("sticky.new")} form={form}>
      <StickyForm form={form} submitLabel={t("sticky.create")}>
        <ChannelField
          id={`${id}-channel`}
          value={form.value.channelId}
          errors={form.errors.channelId}
          onChange={(channelId) => form.change({ channelId })}
        />
      </StickyForm>
    </RecordPage>
  );
}

/** /m/sticky/<channel>. */
export function StickyPage() {
  const channel = useParams().channel ?? "";
  return isId(channel) ? <StickyView channel={channel} /> : <RecordNotFound back={<Back />} />;
}

function StickyView({ channel }: { readonly channel: string }) {
  const api = useApi();
  const query = useQuery({
    queryKey: stickyKey(channel),
    queryFn: ({ signal }) => api.get<Sticky>(stickyPath(channel), signal),
    // Its state follows the bot.
    refetchInterval: pollEvery((s: Sticky) => pollFor([s.post])),
  });
  return (
    <RecordState query={query} back={<Back />}>
      {(sticky, gone) => <StickyEditor key={channel} sticky={sticky} gone={gone} />}
    </RecordState>
  );
}

/** A stored sticky's form, state and Delete. A deleted sticky stays while it has unsaved edits. */
function StickyEditor({ sticky, gone }: { readonly sticky: Sticky; readonly gone: boolean }) {
  const api = useApi();
  const canManage = useCanManage();
  const channel = sticky.post.channelId;
  const form = usePageForm<Sticky, Draft, Sticky>({
    kind: stickies,
    readOnly: !canManage,
    current: sticky,
    version: updatedAt,
    gone,
    reread: useReread<Sticky>(stickyKey(channel)),
    fields: fieldsOf,
    ok: draftOk,
    save: (draft, base) => {
      const body: EditSticky = { sticky: inputOf(draft), baseUpdatedAt: base.updatedAt };
      return api.send<Sticky>("PATCH", stickyPath(channel), body);
    },
    onSaved: (_, open) => open(listPath),
  });
  const remove = useDelete(stickies, sticky, form);
  if (gone && !form.edited) {
    return <RecordNotFound back={<Back />} />;
  }
  return (
    <RecordPage back={<Back />} title={channelName(sticky.post)} form={form}>
      <StickyForm
        form={form}
        submitLabel={t("sticky.save")}
        notice={
          <ConflictNotice
            conflict={form.conflict}
            detail={(s) => <ChangedBy by={s.updatedBy} people={s.people} at={s.updatedAt} />}
            onReload={form.reload}
          />
        }
      />
      <Posted sticky={sticky} />
      {canManage && (
        <div className="flex flex-col gap-3">
          {remove.isError && <Problem error={remove.error} />}
          <DeleteButton
            remove={remove}
            label={t("sticky.delete")}
            title={t("sticky.deleteTitle", { name: channelName(sticky.post) })}
          />
        </div>
      )}
    </RecordPage>
  );
}

/** The fields, `children` before them, and the buttons. A refusal shows at its fields, one naming
 * none above the buttons, as does `notice`. */
function StickyForm<T>({
  form,
  submitLabel,
  notice,
  children,
}: {
  readonly form: PageForm<T, Draft>;
  readonly submitLabel: string;
  readonly notice?: ReactNode;
  readonly children?: ReactNode;
}) {
  const canManage = useCanManage();
  const id = useId();
  return (
    <form {...form.element} className="rounded-lg border p-4 md:p-6">
      <fieldset
        disabled={!canManage || form.saving}
        className="m-0 flex min-w-0 flex-col gap-4 border-0 p-0 disabled:opacity-70"
      >
        {children}
        <StickyFields id={id} value={form.value} errors={form.errors} onChange={form.change} />
        {notice}
        {form.problem !== null && <Problem error={form.problem} />}
        {canManage && (
          <div className="flex justify-end gap-2">
            <Button asChild variant="outline" size="sm">
              <Link to={listPath}>{t("sticky.cancel")}</Link>
            </Button>
            <Button type="submit" size="sm" disabled={!form.ready}>
              {submitLabel}
            </Button>
          </div>
        )}
      </fieldset>
    </form>
  );
}

/** What became of a sticky in its channel, and who made and last changed it. */
function Posted({ sticky }: { readonly sticky: Sticky }) {
  const by = (id: string | null): ReactNode =>
    id !== null && <PersonName id={id} person={sticky.people[id] as Person | undefined} />;
  const { post } = sticky;
  return (
    <dl className="grid grid-cols-[auto_1fr] items-center gap-x-6 gap-y-2 rounded-lg border p-4 text-sm md:p-6">
      <dt className="font-medium text-muted-foreground">{t("sticky.state")}</dt>
      <dd className="flex flex-wrap items-center gap-x-3">
        <StateBadge state={post.state} />
        <PostProblem post={post} />
      </dd>
      <dt className="font-medium text-muted-foreground">{t("sticky.lastPost")}</dt>
      <dd className="flex flex-wrap items-center gap-x-3">
        {post.postedAt === null ? t("sticky.never") : <When at={post.postedAt} />}
        {post.url !== "" && (
          <a
            href={post.url}
            target="_blank"
            rel="noreferrer"
            className="inline-flex min-h-8 items-center gap-1 underline underline-offset-4"
          >
            {t("sticky.open")}
            <ExternalLink aria-hidden className="size-3.5" />
          </a>
        )}
      </dd>
      <dt className="font-medium text-muted-foreground">{t("sticky.created")}</dt>
      <dd className="flex flex-wrap items-center gap-x-3">
        <When at={sticky.createdAt} />
        {by(sticky.createdBy)}
      </dd>
      <dt className="font-medium text-muted-foreground">{t("sticky.updated")}</dt>
      <dd className="flex flex-wrap items-center gap-x-3">
        <When at={sticky.updatedAt} />
        {by(sticky.updatedBy)}
      </dd>
    </dl>
  );
}
