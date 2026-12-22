import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ExternalLink, Trash2 } from "lucide-react";
import { type FormEvent, type ReactNode, useId, useState } from "react";
import { Link, Navigate, useNavigate, useParams } from "react-router";
import type { Person } from "@/api/gen/people";
import type { CreateSticky, Deleted, EditSticky, Sticky } from "@/api/gen/sticky";
import { useApi } from "@/app/api";
import {
  isNotFound,
  latest,
  type RecordForm,
  useInstall,
  useRecordForm,
  useReread,
} from "@/app/form-base";
import { isId, When } from "@/app/list";
import { PersonName } from "@/app/people";
import { pollEvery } from "@/app/query";
import { useSession } from "@/app/session";
import { ErrorState, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { withoutFields } from "@/components/field-errors";
import { ChangedBy, ConflictNotice, Problem } from "@/components/form";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button, buttonVariants } from "@/components/ui/button";
import { BackLink } from "./back";
import { ChannelField, StickyFields } from "./fields";
import {
  capManage,
  channelName,
  type Draft,
  draftOf,
  draftOk,
  emptyDraft,
  inputOf,
  listKey,
  listPath,
  pollFor,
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

function Page({ title, children }: { readonly title: string; readonly children?: ReactNode }) {
  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-6">
      <div className="flex flex-col gap-3">
        <BackLink />
        <h1 className="break-all font-semibold text-2xl">{title}</h1>
      </div>
      {children}
    </div>
  );
}

const blank = () => emptyDraft;
const fieldsOf = (s: Sticky) => draftOf(s.input);
const updatedAt = (s: Sticky) => s.updatedAt;

/** A saved sticky goes in the cache and the list opens. */
function useSaved() {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const install = useInstall();
  return async (s: Sticky) => {
    await install(stickyKey(s.post.channelId), latest(s, updatedAt));
    await queryClient.invalidateQueries({ queryKey: listKey });
    await navigate(listPath);
  };
}

/** /m/sticky/new. */
export function NewStickyPage() {
  const api = useApi();
  const id = useId();
  const [channel, setChannel] = useState<string | null>(null);
  const onSaved = useSaved();
  const canManage = useCanManage();
  const form = useRecordForm<Sticky | null, Draft, Sticky>({
    current: null,
    fields: blank,
    save: (draft) => {
      const body: CreateSticky = { channelId: channel ?? "", sticky: inputOf(draft) };
      return api.send<Sticky>("POST", stickiesPath, body);
    },
    onSaved,
  });
  if (!canManage) {
    return <Navigate to={listPath} replace />;
  }
  return (
    <Page title={t("sticky.new")}>
      <StickyForm form={form} submitLabel={t("sticky.create")} ready={channel !== null}>
        <ChannelField
          id={`${id}-channel`}
          value={channel}
          errors={form.errors.channelId}
          onChange={(v) => {
            setChannel(v);
            form.setErrors((e) => withoutFields(e, ["channelId"]));
          }}
        />
      </StickyForm>
    </Page>
  );
}

/** /m/sticky/<channel>. */
export function StickyPage() {
  const channel = useParams().channel ?? "";
  return isId(channel) ? <StickyView channel={channel} /> : <Page title={t("state.notFound")} />;
}

function StickyView({ channel }: { readonly channel: string }) {
  const api = useApi();
  const query = useQuery({
    queryKey: stickyKey(channel),
    queryFn: ({ signal }) => api.get<Sticky>(stickyPath(channel), signal),
    // Its state follows the bot.
    refetchInterval: pollEvery((s: Sticky) => pollFor([s.post])),
  });
  const gone = isNotFound(query.error);
  if (query.data !== undefined) {
    return <StickyEditor key={channel} sticky={query.data} gone={gone} />;
  }
  if (query.isPending) {
    return <Loading />;
  }
  return gone ? (
    <Page title={t("state.notFound")} />
  ) : (
    <ErrorState error={query.error} onRetry={() => void query.refetch()} />
  );
}

/** A stored sticky's form, state and Delete. A deleted sticky stays while it has unsaved edits. */
function StickyEditor({ sticky, gone }: { readonly sticky: Sticky; readonly gone: boolean }) {
  const api = useApi();
  const canManage = useCanManage();
  const channel = sticky.post.channelId;
  const form = useRecordForm<Sticky, Draft>({
    current: sticky,
    version: updatedAt,
    gone,
    reread: useReread<Sticky>(stickyKey(channel)),
    fields: fieldsOf,
    save: (draft, base) => {
      const body: EditSticky = { sticky: inputOf(draft), baseUpdatedAt: base.updatedAt };
      return api.send<Sticky>("PATCH", stickyPath(channel), body);
    },
    onSaved: useSaved(),
  });
  if (gone && !form.edited) {
    return <Page title={t("state.notFound")} />;
  }
  return (
    <Page title={channelName(sticky.post)}>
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
      {canManage && <DeleteSticky sticky={sticky} />}
    </Page>
  );
}

/** The fields, `children` before them, and the buttons. A refusal shows at its fields, one naming
 * none above the buttons, as does `notice`. */
function StickyForm<T>({
  form,
  submitLabel,
  ready = true,
  notice,
  children,
}: {
  readonly form: RecordForm<T, Draft>;
  readonly submitLabel: string;
  readonly ready?: boolean;
  readonly notice?: ReactNode;
  readonly children?: ReactNode;
}) {
  const canManage = useCanManage();
  const id = useId();
  const ok = ready && draftOk(form.value) && form.ready;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (ok) {
      form.submit();
    }
  };
  return (
    <form onSubmit={submit} className="rounded-lg border p-4 md:p-6">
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
            <Button type="submit" size="sm" disabled={!ok}>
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

/** Delete, confirmed in a dialog; the list opens after it. */
function DeleteSticky({ sticky }: { readonly sticky: Sticky }) {
  const api = useApi();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const [confirming, setConfirming] = useState(false);
  const channel = sticky.post.channelId;
  const remove = useMutation({
    mutationFn: () => api.send<Deleted>("DELETE", stickyPath(channel)),
    onSuccess: async () => {
      queryClient.removeQueries({ queryKey: stickyKey(channel) });
      await queryClient.invalidateQueries({ queryKey: listKey });
      await navigate(listPath, { replace: true });
    },
  });
  return (
    <div className="flex flex-col gap-3">
      {remove.isError && <Problem error={remove.error} />}
      <Button
        variant="outline"
        size="sm"
        className="w-fit"
        disabled={remove.isPending}
        onClick={() => setConfirming(true)}
      >
        <Trash2 aria-hidden />
        {t("sticky.delete")}
      </Button>
      <AlertDialog open={confirming} onOpenChange={setConfirming}>
        <AlertDialogContent aria-describedby={undefined}>
          <AlertDialogTitle className="break-all">
            {t("sticky.deleteTitle", { name: channelName(sticky.post) })}
          </AlertDialogTitle>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("sticky.cancel")}</AlertDialogCancel>
            <AlertDialogAction
              className={buttonVariants({ variant: "destructive" })}
              onClick={() => remove.mutate()}
            >
              {t("sticky.delete")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
