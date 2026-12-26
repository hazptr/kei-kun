import { useMutation, useQuery } from "@tanstack/react-query";
import { Copy, ExternalLink } from "lucide-react";
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import { Link, useLocation, useNavigate, useParams } from "react-router";
import type { EditMessage, Message, SendMessage } from "@/api/gen/botmsg";
import type { Person } from "@/api/gen/people";
import { useApi } from "@/app/api";
import { useReread } from "@/app/form-base";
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
import { t } from "@/app/strings";
import { ChangedBy, ConflictNotice, Problem } from "@/components/form";
import { ProblemText } from "@/components/problem-text";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Back } from "./back";
import { ChannelField, MessageFields, useChannels } from "./fields";
import {
  channelName,
  type Draft,
  draftOf,
  draftOk,
  inputOf,
  isMessageId,
  lacks,
  listPath,
  messageKey,
  messagePage,
  messagePath,
  messages,
  messagesPath,
  missingIn,
  newPath,
  sendPath,
  sentBefore,
} from "./model";

// A message's page: the form of a new or sent one, when and by whom it was sent and edited, Copy and Delete.

interface NewDraft extends Draft {
  readonly channelId: string | null;
}

const empty: NewDraft = { channelId: null, content: "", embed: {} };
const blank = () => empty;
const fieldsOf = (m: Message) => draftOf(m.input);
const updatedAt = (m: Message) => m.updatedAt;

/** What Copy hands to the new message's page. */
interface Copied {
  readonly copied: Draft;
}

/** /m/botmsg/new. */
export function NewMessagePage() {
  const api = useApi();
  const id = useId();
  // Sent twice, by a second press or after a lost answer, it is one message. Another ID only once the
  // sender was told that the first was sent and that what they changed since wasn't.
  const [messageId, setMessageId] = useState(onceId);
  const channels = useChannels().data;
  const form = usePageForm<Message | null, NewDraft, Message>({
    kind: messages,
    current: null,
    fields: blank,
    ok: (d) => {
      return d.channelId !== null && draftOk(d) && missingIn(channels, d.channelId, d).length === 0;
    },
    save: async ({ channelId, ...draft }) => {
      const body: SendMessage = {
        id: messageId,
        channelId: channelId ?? "",
        message: inputOf(draft),
      };
      try {
        return await api.send<Message>("POST", messagesPath, body);
      } catch (err) {
        if (sentBefore(err) !== undefined) {
          setMessageId(onceId());
        }
        throw err;
      }
    },
    onSaved: (sent, open) => open(messagePage(sent.id), { replace: true }),
  });
  const copied = (useLocation().state as Copied | null)?.copied;
  const taken = useRef(false);
  useEffect(() => {
    if (copied !== undefined && !taken.current) {
      taken.current = true;
      form.change(copied);
    }
  });
  const { channelId } = form.value;
  const missing = missingIn(channels, channelId, form.value);
  const name = channels?.channels.find((c) => c.id === channelId)?.name;
  return (
    <RecordPage back={<Back />} title={t("botmsg.new")} form={form}>
      <MessageForm
        form={form}
        submitLabel={name === undefined ? t("botmsg.send") : t("botmsg.sendTo", { channel: name })}
        lacks={channelId === null ? t("botmsg.noChannel") : lacks(form.value, missing)}
      >
        <ChannelField
          id={`${id}-channel`}
          value={channelId}
          missing={missing}
          errors={form.errors.channelId}
          onChange={(to) => form.change({ channelId: to })}
        />
      </MessageForm>
    </RecordPage>
  );
}

/** /m/botmsg/<id>. */
export function MessagePage() {
  const id = useParams().id ?? "";
  return isMessageId(id) ? <MessageView id={id} /> : <RecordNotFound back={<Back />} />;
}

function MessageView({ id }: { readonly id: string }) {
  const api = useApi();
  const query = useQuery({
    queryKey: messageKey(id),
    queryFn: ({ signal }) => api.get<Message>(messagePath(id), signal),
    refetchInterval: pollEvery(pollMs),
  });
  return (
    <RecordState query={query} back={<Back />}>
      {(message, gone) => <MessageEditor key={id} message={message} gone={gone} />}
    </RecordState>
  );
}

/** A sent message's form. One not confirmed, or of a deleted channel, can only be read. One deleted in
 * Discord stays while it has unsaved edits. */
function MessageEditor({ message, gone }: { readonly message: Message; readonly gone: boolean }) {
  const api = useApi();
  const id = useId();
  const navigate = useNavigate();
  const sealed = !message.confirmed || message.channel === "";
  const form = usePageForm<Message, Draft, Message>({
    kind: messages,
    readOnly: sealed,
    current: message,
    version: updatedAt,
    gone,
    reread: useReread<Message>(messageKey(message.id)),
    fields: fieldsOf,
    ok: draftOk,
    save: (draft, base) => {
      const body: EditMessage = { message: inputOf(draft), baseUpdatedAt: base.updatedAt };
      return api.send<Message>("PATCH", messagePath(message.id), body);
    },
    onSaved: (_, open) => open(listPath),
  });
  const remove = useDelete(messages, message, form);
  if (gone && !form.edited) {
    return <RecordNotFound back={<Back />} />;
  }
  const copy = () => {
    const { content, embed } = form.value;
    const state: Copied = { copied: { content, embed } };
    void form.guard.leaving.done(() => navigate(newPath, { state }));
  };
  return (
    <RecordPage
      back={<Back />}
      title={channelName(message)}
      badges={!message.confirmed && <Badge variant="destructive">{t("botmsg.notConfirmed")}</Badge>}
      form={form}
    >
      {!message.confirmed && message.channel !== "" && <SendAgain message={message} />}
      <MessageForm
        form={form}
        {...(!sealed && { submitLabel: t("botmsg.save"), lacks: lacks(form.value) })}
        notice={
          <>
            <ProblemText id={`${id}-channel-problem`} messages={form.errors.channelId} />
            <ConflictNotice
              conflict={form.conflict}
              goneTitle={t("botmsg.deletedInDiscord")}
              detail={(m) => <ChangedBy by={m.editedBy} people={m.people} at={m.updatedAt} />}
              onReload={form.reload}
            />
          </>
        }
      />
      <History message={message} />
      <div className="flex flex-col gap-3">
        {remove.isError && <Problem error={remove.error} />}
        <div className="flex flex-wrap gap-2">
          <Button variant="outline" size="sm" onClick={copy}>
            <Copy aria-hidden />
            {t("botmsg.copy")}
          </Button>
          {!gone && (
            <DeleteButton
              remove={remove}
              label={t("botmsg.delete")}
              title={
                message.channel === ""
                  ? t("botmsg.deleteTitle.noChannel")
                  : t("botmsg.deleteTitle", { name: channelName(message) })
              }
            />
          )}
        </div>
      </div>
    </RecordPage>
  );
}

/** Of a message whose sending had no answer: that it may be there, and the button that looks for it and else sends it. */
function SendAgain({ message }: { readonly message: Message }) {
  const api = useApi();
  const stored = useStored(messages);
  const send = useMutation({
    mutationFn: () => api.send<Message>("POST", sendPath(message.id), {}),
    onSuccess: stored,
  });
  return (
    <div className="flex flex-col gap-3">
      {send.isError && <Problem error={send.error} />}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="text-sm">{t("botmsg.noAnswer")}</p>
        <Button size="sm" disabled={send.isPending} onClick={() => send.mutate()}>
          {t("botmsg.sendAgain")}
        </Button>
      </div>
    </div>
  );
}

/** The fields, `children` before them, and the buttons; without a `submitLabel` the fields are for
 * reading. What it `lacks` stands by the button. A refusal shows at its fields, one naming none above the buttons, as does `notice`. */
function MessageForm<T>({
  form,
  submitLabel,
  lacks: lacking,
  notice,
  children,
}: {
  readonly form: PageForm<T, Draft>;
  readonly submitLabel?: string;
  readonly lacks?: string | undefined;
  readonly notice?: ReactNode;
  readonly children?: ReactNode;
}) {
  const id = useId();
  const before = sentBefore(form.problem);
  return (
    <form {...form.element} className="rounded-lg border p-4 md:p-6">
      <fieldset
        disabled={submitLabel === undefined || form.saving}
        className="m-0 flex min-w-0 flex-col gap-4 border-0 p-0 disabled:opacity-70"
      >
        {children}
        <MessageFields id={id} value={form.value} errors={form.errors} onChange={form.change} />
        {notice}
        {form.problem !== null && (
          <Problem
            error={form.problem}
            action={before !== undefined && <MessageLink href={messagePage(before)} />}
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
                <Link to={listPath}>{t("botmsg.cancel")}</Link>
              </Button>
              <Button
                type="submit"
                size="sm"
                disabled={!form.ready}
                aria-describedby={lacking === undefined ? undefined : `${id}-lacks`}
                className="min-w-0"
              >
                <span className="truncate">{submitLabel}</span>
              </Button>
            </div>
          </div>
        )}
      </fieldset>
    </form>
  );
}

/** Opens a message in another tab, so what is typed here stays. */
function MessageLink({ href }: { readonly href: string }) {
  return (
    <a
      href={href}
      target="_blank"
      rel="noreferrer"
      className="inline-flex min-h-8 items-center gap-1 underline underline-offset-4"
    >
      {t("botmsg.open")}
      <ExternalLink aria-hidden className="size-3.5" />
    </a>
  );
}

/** When a message was sent and last edited, and by whom, with its link. */
function History({ message }: { readonly message: Message }) {
  const by = (id: string): ReactNode => (
    <PersonName id={id} person={message.people[id] as Person | undefined} />
  );
  return (
    <dl className="grid grid-cols-[auto_1fr] items-center gap-x-6 gap-y-2 rounded-lg border p-4 text-sm md:p-6">
      <dt className="font-medium text-muted-foreground">{t("botmsg.sent")}</dt>
      <dd className="flex flex-wrap items-center gap-x-3">
        <When at={message.sentAt} />
        {by(message.sentBy)}
        {message.url !== "" && <MessageLink href={message.url} />}
      </dd>
      {message.editedAt !== null && (
        <>
          <dt className="font-medium text-muted-foreground">{t("botmsg.edited")}</dt>
          <dd className="flex flex-wrap items-center gap-x-3">
            <When at={message.editedAt} />
            {message.editedBy !== null && by(message.editedBy)}
          </dd>
        </>
      )}
    </dl>
  );
}
