import {
  type AlreadySent,
  type Channels,
  CodeAlreadySent,
  type Input,
  MaxContent,
  type Message,
  PathChannels,
  PathMessage,
  PathMessages,
  PathSend,
  type Row,
} from "@/api/gen/botmsg";
import type { Embed } from "@/api/gen/reply";
import { ApiError } from "@/app/api";
import type { RecordKind } from "@/app/record";
import { t } from "@/app/strings";
import { embedOk, trimEmbed } from "@/components/embed-model";

// The Bot messages section's requests and the client-side limits its form hints at; the server is
// authoritative on both.

const apiBase = "/api/m/botmsg";

/** The app's paths of the list and the new message form. */
export const listPath = "/m/botmsg/sent";
export const newPath = "/m/botmsg/new";

/** The query keys: the list, the channels and one message. */
export const listKey = ["botmsg", "sent"] as const;
export const channelsKey = ["botmsg", "channels"] as const;
export function messageKey(id: string): readonly [string, string, string] {
  return ["botmsg", "message", id];
}

export const messagesPath = `${apiBase}${PathMessages}`;
export const channelsPath = `${apiBase}${PathChannels}`;

/** /messages/{id}'s path. */
export function messagePath(id: string): string {
  return `${apiBase}${PathMessage.replace("{id}", id)}`;
}

/** /messages/{id}/send's path. */
export function sendPath(id: string): string {
  return `${apiBase}${PathSend.replace("{id}", id)}`;
}

/** Where messages are, for the parts the record pages share. */
export const messages: RecordKind<Message> = {
  listPath,
  listKey,
  key: (m) => messageKey(m.id),
  path: (m) => messagePath(m.id),
};

/** The app's path of a message. */
export function messagePage(id: string): string {
  return `/m/botmsg/${id}`;
}

/** Whether `id` can name a message: a UUID, as the server writes it. */
export function isMessageId(id: string): boolean {
  return /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(id);
}

/** What a message says as the form edits it: its embed always at hand. */
export interface Draft {
  readonly content: string;
  readonly embed: Embed;
}

export function draftOf(m: Input): Draft {
  return { content: m.content, embed: m.embed ?? {} };
}

/** `d` as sent: blank parts left out. */
export function inputOf(d: Draft): Input {
  const embed = trimEmbed(d.embed);
  return { content: d.content.trim() === "" ? "" : d.content, ...(embed !== null && { embed }) };
}

/** Whether `d` says anything: a text or an embed. */
function saysSomething(d: Draft): boolean {
  return d.content.trim() !== "" || trimEmbed(d.embed) !== null;
}

/** Whether `d` may be sent: a text or an embed, within their limits. */
export function draftOk(d: Draft): boolean {
  return d.content.length <= MaxContent && embedOk(d.embed) && saysSomething(d);
}

/** What `d` lacks to be sent, else what the bot lacks (`missing`), for next to the button; undefined for
 * nothing. What is over its limit says so at its field. */
export function lacks(d: Draft, missing: readonly string[] = []): string | undefined {
  if (!saysSomething(d)) {
    return t("botmsg.nothing");
  }
  return missing.length > 0 ? missingText(missing) : undefined;
}

/** The permissions `missing` as shown. */
export function missingText(missing: readonly string[]): string {
  return t("botmsg.missing", { permissions: missing.join(", ") });
}

/** The message a 409 says was sent before from the same form; undefined for another error. */
export function sentBefore(error: unknown): string | undefined {
  return error instanceof ApiError && error.code === CodeAlreadySent
    ? (error.data as AlreadySent).id
    : undefined;
}

/** What the bot lacks to send `d` in `channel`, by Discord's names; none while the channels load. */
export function missingIn(
  channels: Channels | undefined,
  channel: string | null,
  d: Draft,
): readonly string[] {
  const to = channels?.targets.find((c) => c.channelId === channel);
  return (trimEmbed(d.embed) === null ? to?.missing : to?.missingEmbed) ?? [];
}

/** A message's channel as shown: "#rules", Deleted channel for one Discord lacks. */
export function channelName({ channel }: Pick<Row, "channel">): string {
  return channel === "" ? t("botmsg.deletedChannel") : `#${channel}`;
}
