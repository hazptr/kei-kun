import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ExternalLink, RotateCw, Trash2 } from "lucide-react";
import { type FormEvent, type ReactNode, useId, useState } from "react";
import { Link, Navigate, useNavigate, useParams } from "react-router";
import type { Person } from "@/api/gen/people";
import type { CreateSticky, Deleted, EditSticky, Input, Sticky } from "@/api/gen/sticky";
import { CodeConflict, CodeNotFound } from "@/api/gen/webapi";
import { ApiError, useApi } from "@/app/api";
import { isId, When } from "@/app/list";
import { PersonName } from "@/app/people";
import { useSession } from "@/app/session";
import { ErrorState, Loading } from "@/app/states";
import { t } from "@/app/strings";
import { type FieldErrors, fieldErrors, withoutFields } from "@/components/field-errors";
import { Problem } from "@/components/form";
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

/** /m/sticky/new. */
export function NewStickyPage() {
  const api = useApi();
  const id = useId();
  const [channel, setChannel] = useState<string | null>(null);
  if (!useCanManage()) {
    return <Navigate to={listPath} replace />;
  }
  return (
    <Page title={t("sticky.new")}>
      <StickyForm
        initial={emptyDraft}
        submitLabel={t("sticky.create")}
        ready={channel !== null}
        save={(sticky) => {
          const body: CreateSticky = { channelId: channel ?? "", sticky };
          return api.send<Sticky>("POST", stickiesPath, body);
        }}
      >
        {(errors, changed) => (
          <ChannelField
            id={`${id}-channel`}
            value={channel}
            errors={errors.channelId}
            onChange={(v) => {
              setChannel(v);
              changed("channelId");
            }}
          />
        )}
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
  const canManage = useCanManage();
  const query = useQuery({
    queryKey: stickyKey(channel),
    queryFn: ({ signal }) => api.get<Sticky>(stickyPath(channel), signal),
    // Its state follows the bot; the form keeps the version it opened (below).
    refetchInterval: (q) => pollFor(q.state.data === undefined ? [] : [q.state.data.post]),
  });
  // The version being edited: one someone else saves meanwhile must not replace what is being
  // typed. Saving says so, and Reload takes it.
  const [editing, setEditing] = useState<Sticky>();
  if (query.isPending) {
    return <Loading />;
  }
  // Also when the sticky shown before is still at hand: Reload found it deleted.
  if (query.error instanceof ApiError && query.error.code === CodeNotFound) {
    return <Page title={t("state.notFound")} />;
  }
  const sticky = query.data;
  if (sticky === undefined) {
    return <ErrorState error={query.error} onRetry={() => void query.refetch()} />;
  }
  const base = editing ?? sticky;
  if (editing === undefined) {
    setEditing(sticky);
  }
  return (
    <Page title={channelName(sticky.post)}>
      <StickyForm
        // Another version starts the form over.
        key={base.updatedAt}
        initial={draftOf(base.input)}
        submitLabel={t("sticky.save")}
        save={(next) => {
          const body: EditSticky = { sticky: next, baseUpdatedAt: base.updatedAt };
          return api.send<Sticky>("PATCH", stickyPath(channel), body);
        }}
        onReload={() => void query.refetch().then((r) => setEditing(r.data))}
      />
      <Posted sticky={sticky} />
      {canManage && <DeleteSticky sticky={sticky} />}
    </Page>
  );
}

/** The fields prefilled with `initial`, those of `children` before them, and the buttons. A saved
 * sticky goes in the cache and the list opens; a refusal shows at its fields, one naming none
 * above the buttons, a conflict with Reload (`onReload`). */
function StickyForm({
  initial,
  submitLabel,
  ready = true,
  save,
  onReload,
  children,
}: {
  readonly initial: Draft;
  readonly submitLabel: string;
  readonly ready?: boolean;
  readonly save: (sticky: Input) => Promise<Sticky>;
  readonly onReload?: () => void;
  readonly children?: (errors: FieldErrors, changed: (field: string) => void) => ReactNode;
}) {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const canManage = useCanManage();
  const id = useId();
  const [value, setValue] = useState(initial);
  const [errors, setErrors] = useState<FieldErrors>({});
  const saving = useMutation({
    mutationFn: save,
    onSuccess: async (s) => {
      queryClient.setQueryData(stickyKey(s.post.channelId), s);
      await queryClient.invalidateQueries({ queryKey: listKey });
      await navigate(listPath);
    },
    onError: (err) => setErrors(fieldErrors(err)),
  });
  const ok = ready && draftOk(value) && !saving.isPending;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (ok) {
      saving.mutate(inputOf(value));
    }
  };
  const conflict = saving.error instanceof ApiError && saving.error.code === CodeConflict;
  const general = saving.isError && Object.keys(fieldErrors(saving.error)).length === 0;
  return (
    <form onSubmit={submit} className="rounded-lg border p-4 md:p-6">
      <fieldset
        disabled={!canManage}
        className="m-0 flex min-w-0 flex-col gap-4 border-0 p-0 disabled:opacity-70"
      >
        {children?.(errors, (field) => setErrors((e) => withoutFields(e, [field])))}
        <StickyFields
          id={id}
          value={value}
          errors={errors}
          onChange={(c) => {
            setValue((v) => ({ ...v, ...c }));
            setErrors((e) => withoutFields(e, Object.keys(c)));
          }}
        />
        {general && (
          <Problem
            error={saving.error}
            action={
              conflict && onReload !== undefined ? (
                <Button type="button" variant="outline" size="sm" onClick={onReload}>
                  <RotateCw aria-hidden />
                  {t("sticky.reload")}
                </Button>
              ) : undefined
            }
          />
        )}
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
