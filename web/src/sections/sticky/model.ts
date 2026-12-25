import type { Embed } from "@/api/gen/reply";
import {
  type Input,
  KindEmbed,
  KindText,
  MaxContent,
  MaxEvery,
  MinEvery,
  PathChannels,
  PathEnabled,
  PathStickies,
  PathSticky,
  type Post,
  type State,
  StatePending,
  StateRemoving,
  StateRetrying,
  type Sticky,
} from "@/api/gen/sticky";
import { pollMs } from "@/app/query";
import type { RecordKind } from "@/app/record";
import { t } from "@/app/strings";
import { embedOk, trimEmbed } from "@/components/embed-model";

// The Sticky messages section's requests and the client-side limits its form hints at; the server
// is authoritative on both.

/** The capability every change needs. */
export const capManage = "sticky.manage";

const apiBase = "/api/m/sticky";

/** The app's paths of the list and the new sticky form. */
export const listPath = "/m/sticky/list";
export const newPath = `/m/sticky/new`;

/** The query keys: the list, the channels and one channel's sticky. */
export const listKey = ["sticky", "list"] as const;
export const channelsKey = ["sticky", "channels"] as const;
export function stickyKey(channel: string): readonly [string, string, string] {
  return ["sticky", "sticky", channel];
}

export const stickiesPath = `${apiBase}${PathStickies}`;
export const channelsPath = `${apiBase}${PathChannels}`;

/** /stickies/{channel}'s path. */
export function stickyPath(channel: string): string {
  return `${apiBase}${PathSticky.replace("{channel}", channel)}`;
}

/** Where stickies are, for the parts the record pages share. */
export const stickies: RecordKind<Sticky> = {
  listPath,
  listKey,
  key: (sticky) => stickyKey(sticky.post.channelId),
  path: (sticky) => stickyPath(sticky.post.channelId),
};

/** PATCH /stickies/{channel}/enabled's path. */
export function enabledPath(channel: string): string {
  return `${apiBase}${PathEnabled.replace("{channel}", channel)}`;
}

/** The app's path of a channel's sticky. */
export function stickyPage(channel: string): string {
  return `/m/sticky/${channel}`;
}

/** The kinds in the form's order, the default first. */
export const kinds = [KindEmbed, KindText] as const;

/** The channel types a sticky can be in: text and announcement (Discord's numbers). */
export const channelTypes = [0, 5];

/** A sticky as the form edits it: both bodies at hand, so switching the type loses neither. */
export interface Draft extends Input {
  readonly embed: Embed;
}

/** A new sticky's form: an embed. */
export const emptyDraft: Draft = {
  kind: KindEmbed,
  content: "",
  embed: {},
  quiet: "30s",
  every: 10,
  enabled: true,
};

/** A stored sticky's fields as the form edits them. */
export function draftOf(s: Input): Draft {
  return { ...s, embed: s.embed ?? {} };
}

/** `d` as sent: the body its type names, blank parts of an embed left out. */
export function inputOf(d: Draft): Input {
  const { embed, ...rest } = d;
  const shown = d.kind === KindEmbed ? trimEmbed(embed) : null;
  return {
    ...rest,
    content: d.kind === KindText ? d.content : "",
    quiet: d.quiet.trim(),
    ...(shown !== null && { embed: shown }),
  };
}

/** Whether `d` may be sent: a body within its limits, and the numbers within theirs. */
export function draftOk(d: Draft): boolean {
  const body =
    d.kind === KindText
      ? d.content.trim() !== "" && d.content.length <= MaxContent
      : trimEmbed(d.embed) !== null && embedOk(d.embed);
  return (
    body &&
    d.quiet.trim() !== "" &&
    Number.isInteger(d.every) &&
    d.every >= MinEvery &&
    d.every <= MaxEvery
  );
}

/** A post's channel as shown: "#rules", Deleted channel for one Discord lacks. */
export function channelName(p: Post): string {
  return p.channel === "" ? t("sticky.deletedChannel") : `#${p.channel}`;
}

const moving: readonly State[] = [StatePending, StateRemoving, StateRetrying];
const movingPollMs = 3000;

/** How often to ask again: more often while the bot is at work on one of `posts`. */
export function pollFor(posts: readonly Post[]): number {
  return posts.some((p) => moving.includes(p.state)) ? movingPollMs : pollMs;
}
