import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ExternalLink } from "lucide-react";
import { type ReactNode, useId, useState } from "react";
import { Link, useParams } from "react-router";
import type { Person } from "@/api/gen/people";
import {
  type CreateUpdate,
  type EditUpdate,
  type PostUpdate,
  type Status,
  StatusDraft,
  StatusEnded,
  StatusGone,
  StatusNotConfirmed,
  StatusRemoving,
  type Update,
} from "@/api/gen/updates";
import { useApi } from "@/app/api";
import { modeOff } from "@/app/features";
import { isConflict, useReread } from "@/app/form-base";
import { When } from "@/app/list";
import { onceId } from "@/app/once";
import { PersonName } from "@/app/people";
import { pollEvery, pollMs } from "@/app/query";
import {
  DeleteButton,
  type PageForm,
  RecordNotFound,
  RecordPage,
  RecordState,
  useDelete,
  usePageForm,
  useStored,
} from "@/app/record";
import { useSession } from "@/app/session";
import { t } from "@/app/strings";
import { ConfirmDialog } from "@/components/confirm";
import { ChangedBy, ConflictNotice, Problem } from "@/components/form";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Back } from "./back";
import { UpdateFields, useChannels } from "./fields";
import {
  type Draft,
  draftOf,
  draftOk,
  endPath,
  inputOf,
  isUpdateId,
  lacks,
  listOf,
  postDate,
  postPath,
  postProblem,
  sameInput,
  sendPath,
  updateKey,
  updatePage,
  updatePath,
  updates,
  updatesPath,
  writtenBefore,
} from "./model";
import { Marks } from "./status";

// An update's page: the form of a new or stored one, what can be done with its post, and by whom and when it was
// written, changed, posted and ended.

const empty: Draft = {
  title: "",
  text: "",
  extensions: [],
  names: [],
  short: "",
  publish: true,
};
const blank = () => empty;
const updatedAt = (u: Update) => u.updatedAt;

/** When the page was opened: the date of what isn't posted yet. */
const useOpened = () => useState(() => new Date().toISOString())[0];

/** /m/updates/new. */
export function NewUpdatePage() {
  const api = useApi();
  // Saved twice, by a second press or after a lost answer, it is one draft. Another ID only once the writer was
  // told that the first was saved and that what they changed since wasn't.
  const [updateId, setUpdateId] = useState(onceId);
  const room = useChannels().data?.room ?? 0;
  const opened = useOpened();
  const form = usePageForm<Update | null, Draft, Update>({
    kind: updates,
    current: null,
    fields: blank,
    ok: (d) => draftOk(d, room),
    save: async (d) => {
      const body: CreateUpdate = { id: updateId, update: inputOf(d) };
      try {
        return await api.send<Update>("POST", updatesPath, body);
      } catch (err) {
        if (writtenBefore(err) !== undefined) {
          setUpdateId(onceId());
        }
        throw err;
      }
    },
    onSaved: (saved, open) => open(updatePage(saved.id), { replace: true }),
  });
  return (
    <RecordPage back={<Back />} title={t("updates.new")} form={form}>
      <UpdateForm
        form={form}
        submitLabel={t("updates.saveDraft")}
        cancel={listOf("up")}
        date={opened}
      />
    </RecordPage>
  );
}

/** /m/updates/<id>. */
export function UpdatePage() {
  const id = useParams().id ?? "";
  return isUpdateId(id) ? <UpdateView id={id} /> : <RecordNotFound back={<Back />} />;
}

function UpdateView({ id }: { readonly id: string }) {
  const api = useApi();
  const query = useQuery({
    queryKey: updateKey(id),
    queryFn: ({ signal }) => api.get<Update>(updatePath(id), signal),
    refetchInterval: pollEvery(pollMs),
  });
  return (
    <RecordState query={query} back={<Back />}>
      {(update, gone) => <UpdateEditor key={id} update={update} gone={gone} />}
    </RecordState>
  );
}

/** A stored update's form and its post's buttons. While the feature is Off only a draft can be changed. */
function UpdateEditor({ update, gone }: { readonly update: Update; readonly gone: boolean }) {
  const api = useApi();
  const { me } = useSession();
  const room = useChannels().data?.room ?? 0;
  const opened = useOpened();
  const off = me.features.find((f) => f.name === "updates")?.mode === modeOff;
  const isDraft = update.status === StatusDraft;
  const sealed = off && !isDraft;
  const form = usePageForm<Update, Draft, Update>({
    kind: updates,
    readOnly: sealed,
    current: update,
    version: updatedAt,
    // Posted or ended meanwhile: what is typed stays, and can be saved.
    same: sameInput,
    gone,
    reread: useReread<Update>(updateKey(update.id)),
    fields: draftOf,
    ok: (d) => draftOk(d, room),
    save: (d, base) => {
      const body: EditUpdate = { update: inputOf(d), baseUpdatedAt: base.updatedAt };
      return api.send<Update>("PATCH", updatePath(update.id), body);
    },
    // It stays open: a draft is posted from here.
    onSaved: () => {},
  });
  const remove = useDelete(updates, update, form);
  if (gone && !form.edited) {
    return <RecordNotFound back={<Back status={update.status} />} />;
  }
  return (
    <RecordPage
      back={<Back status={update.status} />}
      title={update.input.title}
      badges={
        <>
          <Marks update={update} />
          {off && <Badge variant="outline">{t("updates.off")}</Badge>}
        </>
      }
      form={form}
    >
      {!off && !gone && <PostState update={update} edited={form.edited} />}
      <UpdateForm
        form={form}
        listedNames={update.listedNames}
        post={postable.includes(update.status) ? undefined : update}
        date={form.edited ? opened : postDate(update, opened)}
        {...(!sealed && {
          submitLabel: t(isDraft ? "updates.saveDraft" : "updates.save"),
          cancel: listOf(update.status),
        })}
        unchanged={!form.edited}
        notice={
          <ConflictNotice
            conflict={form.conflict}
            detail={(u) => (
              // Who posted or ended it last isn't known.
              <ChangedBy
                by={u.editedAt === u.updatedAt ? u.editedBy : null}
                people={u.people}
                at={u.updatedAt}
              />
            )}
            onReload={form.reload}
          />
        }
      />
      <History update={update} />
      {isDraft && !gone && (
        <div className="flex flex-col gap-3">
          {remove.isError && <Problem error={remove.error} />}
          <DeleteButton
            remove={remove}
            label={t("updates.discard")}
            title={t("updates.discardTitle", { title: update.input.title })}
          />
        </div>
      )}
    </RecordPage>
  );
}

/** The statuses a post can be made in. */
const postable: readonly Status[] = [StatusDraft, StatusEnded, StatusGone];
/** The statuses there is nothing to end in. */
const over: readonly Status[] = [StatusDraft, StatusEnded, StatusRemoving];

/** What a button of the post sends, and the update it was pressed `on`. */
interface Press {
  readonly path: string;
  readonly body: object;
  readonly on: Update;
}

/** What keeps the post from being as it should, and its buttons: Post, Post again, Send if missing and End. They wait
 * for `edited` fields to be saved. */
function PostState({ update, edited }: { readonly update: Update; readonly edited: boolean }) {
  const api = useApi();
  const queryClient = useQueryClient();
  const id = useId();
  const stored = useStored(updates);
  const channels = useChannels().data;
  const [ending, setEnding] = useState(false);
  const { status, problem, linked } = update;
  const act = useMutation({
    mutationFn: ({ path, body }: Press) => api.send<Update>("POST", path, body),
    onSuccess: stored,
    // What was refused may be of an update as it was.
    onError: () => queryClient.invalidateQueries({ queryKey: updateKey(update.id) }),
  });
  // An error is about the update as it was when the button was pressed: a lost answer's change may show by now. A
  // refusal because of a change stays, the reread being its own.
  const { variables: pressed, error } = act;
  const failed =
    error !== null &&
    pressed?.on.status === status &&
    (isConflict(error) || pressed.on.updatedAt === update.updatedAt);
  if (status === StatusRemoving && problem === "" && !failed) {
    return null;
  }
  const press = (path: string, body: object) => act.mutate({ path, body, on: update });
  const post = () => {
    const body: PostUpdate = { baseUpdatedAt: update.updatedAt };
    press(postPath(update.id), body);
  };
  const target = channels?.target?.name;
  const canPost = postable.includes(status);
  const why = edited ? t("updates.unsaved") : canPost ? postProblem(channels) : undefined;
  const held = act.isPending || why !== undefined;
  const said = why === undefined ? undefined : `${id}-why`;
  return (
    <div className="flex flex-col gap-3">
      {failed && <Problem error={error} />}
      <div className="flex flex-wrap items-center justify-end gap-x-3 gap-y-2">
        {problem !== "" && !(failed && error.message === problem) && (
          <p className="wrap-anywhere mr-auto min-w-0 text-destructive text-sm">{problem}</p>
        )}
        {why !== undefined && (
          <p id={said} className="text-muted-foreground text-sm">
            {why}
          </p>
        )}
        <div className="flex min-w-0 gap-2">
          {!over.includes(status) && (
            <Button
              size="sm"
              variant="outline"
              disabled={act.isPending || edited}
              aria-describedby={said}
              onClick={() => setEnding(true)}
            >
              {t("updates.end")}
            </Button>
          )}
          {status === StatusNotConfirmed && (
            <Button
              size="sm"
              disabled={held}
              aria-describedby={said}
              onClick={() => press(sendPath(update.id), {})}
            >
              {t("updates.sendAgain")}
            </Button>
          )}
          {canPost && (
            <Button
              size="sm"
              disabled={held}
              aria-describedby={said}
              onClick={post}
              className="min-w-0"
            >
              <span className="truncate">
                {status !== StatusDraft
                  ? t("updates.postAgain")
                  : target === undefined
                    ? t("updates.post")
                    : t("updates.postIn", { channel: target })}
              </span>
            </Button>
          )}
        </div>
      </div>
      <ConfirmDialog
        open={ending}
        title={t("updates.endTitle", { title: update.input.title })}
        {...(linked.length > 0 && {
          text: t("updates.linkedIn", { titles: linked.map((x) => x.title).join(", ") }),
        })}
        confirm={t("updates.end")}
        destructive
        onConfirm={() => press(endPath(update.id), {})}
        onOpenChange={setEnding}
      />
    </div>
  );
}

/** The fields and the buttons; without a `submitLabel` the fields are for reading. What is lacking stands by the
 * button, which waits for a change in an `unchanged` form. A refusal shows at its fields, one naming none above the
 * buttons, as does `notice`. */
function UpdateForm<T>({
  form,
  date,
  post,
  listedNames = [],
  unchanged = false,
  submitLabel,
  cancel = "",
  notice,
}: {
  readonly form: PageForm<T, Draft>;
  readonly date: string;
  /** The update, when it has a post. */
  readonly post?: Update | undefined;
  readonly listedNames?: readonly string[];
  readonly unchanged?: boolean;
  readonly submitLabel?: string;
  /** The page Cancel opens. */
  readonly cancel?: string;
  readonly notice?: ReactNode;
}) {
  const id = useId();
  const lacking = lacks(form.value);
  const before = writtenBefore(form.problem);
  return (
    <form {...form.element} className="rounded-lg border p-4 md:p-6">
      <fieldset
        disabled={submitLabel === undefined || form.saving}
        className="m-0 flex min-w-0 flex-col gap-4 border-0 p-0 disabled:opacity-70"
      >
        <UpdateFields
          id={id}
          value={form.value}
          listedNames={listedNames}
          date={date}
          post={post}
          errors={form.errors}
          onChange={form.change}
        />
        {notice}
        {form.problem !== null && (
          <Problem
            error={form.problem}
            action={before !== undefined && <UpdateLink href={updatePage(before)} />}
          />
        )}
        {submitLabel !== undefined && (
          <div className="flex flex-col items-end gap-2 sm:flex-row sm:items-center sm:justify-end">
            {lacking !== undefined && (
              <p id={`${id}-lacks`} className="text-muted-foreground text-sm">
                {lacking}
              </p>
            )}
            <div className="flex max-w-full gap-2">
              <Button asChild variant="outline" size="sm">
                <Link to={cancel}>{t("updates.cancel")}</Link>
              </Button>
              <Button
                type="submit"
                size="sm"
                disabled={!form.ready || unchanged}
                aria-describedby={lacking === undefined ? undefined : `${id}-lacks`}
              >
                {submitLabel}
              </Button>
            </div>
          </div>
        )}
      </fieldset>
    </form>
  );
}

/** Opens an update or its post in another tab, so what is typed here stays. */
function UpdateLink({ href }: { readonly href: string }) {
  return (
    <a
      href={href}
      target="_blank"
      rel="noreferrer"
      className="inline-flex min-h-8 items-center gap-1 underline underline-offset-4"
    >
      {t("updates.open")}
      <ExternalLink aria-hidden className="size-3.5" />
    </a>
  );
}

/** When an update was written, changed, posted and ended, and by whom, with its post's link. */
function History({ update }: { readonly update: Update }) {
  const { people, url } = update;
  const line = (label: string, at: string | null, by: string | null, more?: ReactNode) =>
    at === null ? null : (
      <>
        <dt className="font-medium text-muted-foreground">{label}</dt>
        <dd className="flex flex-wrap items-center gap-x-3">
          <When at={at} />
          {by !== null && <PersonName id={by} person={people[by] as Person | undefined} />}
          {more}
        </dd>
      </>
    );
  return (
    <dl className="grid grid-cols-[auto_1fr] items-center gap-x-6 gap-y-2 rounded-lg border p-4 text-sm md:p-6">
      {line(t("updates.written"), update.createdAt, update.createdBy)}
      {line(t("updates.edited"), update.editedAt, update.editedBy)}
      {line(t("updates.posted"), update.postedAt, null, url !== "" && <UpdateLink href={url} />)}
      {line(t("updates.ended"), update.endedAt, update.endedBy)}
    </dl>
  );
}
