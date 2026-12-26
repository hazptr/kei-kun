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
  type Ping,
  type Role,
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

/** `content` as posted: under the mention of the role `ping`, which counts to its limit. */
export function withPing(ping: string | null, content: string): string {
  if (ping === null) {
    return content;
  }
  return content.trim() === "" ? `<@&${ping}>` : `<@&${ping}>\n${content}`;
}

/** Whether `d` may be sent, pinging the role `ping`: a text or an embed, within their limits. */
export function draftOk(d: Draft, ping: string | null = null): boolean {
  return withPing(ping, d.content).length <= MaxContent && embedOk(d.embed) && saysSomething(d);
}

/** What `d` lacks to be sent, for next to the button; undefined for nothing. What is over its limit says so at
 * its field. */
export function lacks(d: Draft): string | undefined {
  return saysSomething(d) ? undefined : t("botmsg.nothing");
}

/** The permissions `missing` as shown; undefined for none. */
function missingText(missing: readonly string[]): string | undefined {
  return missing.length === 0
    ? undefined
    : t("botmsg.missing", { permissions: missing.join(", ") });
}

/** The message a 409 says was sent before from the same form; undefined for another error. */
export function sentBefore(error: unknown): string | undefined {
  return error instanceof ApiError && error.code === CodeAlreadySent
    ? (error.data as AlreadySent).id
    : undefined;
}

/** Why the bot can't send `d` in `channel`: what it lacks there; undefined for nothing, and while the channels
 * load. */
export function channelProblem(
  channels: Channels | undefined,
  channel: string | null,
  d: Draft,
): string | undefined {
  const to = channels?.targets.find((c) => c.channelId === channel);
  return missingText((trimEmbed(d.embed) === null ? to?.missing : to?.missingEmbed) ?? []);
}

/** The roles the viewer may ping in `channel`; while none is picked, those they may ping in some. */
export function pingable(channels: Channels | undefined, channel: string | null): readonly Role[] {
  const to = channels?.targets.find((c) => c.channelId === channel);
  const every = to?.pings ?? channels?.targets.some((c) => c.pings);
  return (channels?.roles ?? []).filter((r) => r.mentionable || every);
}

/** Why the role `ping` can't be pinged in `channel`, by the viewer or by the bot; undefined when it can, and
 * while that isn't known. */
export function pingProblem(
  channels: Channels | undefined,
  channel: string | null,
  ping: string | null,
): string | undefined {
  if (channels === undefined || ping === null) {
    return undefined;
  }
  const role = pingable(channels, channel).find((r) => r.id === ping);
  if (role === undefined) {
    return t("botmsg.pingNotHere");
  }
  const to = channels.targets.find((c) => c.channelId === channel);
  return role.mentionable ? undefined : missingText(to?.missingPing ?? []);
}

/** A role a message pinged, as shown. */
export function pingName({ name }: Pick<Ping, "name">): string {
  return name === "" ? t("botmsg.deletedRole") : name;
}

/** A message's channel as shown: "#rules", Deleted channel for one Discord lacks. */
export function channelName({ channel }: Pick<Row, "channel">): string {
  return channel === "" ? t("botmsg.deletedChannel") : `#${channel}`;
}
