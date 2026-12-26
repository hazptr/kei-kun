import type { Channels, Message, Messages, Row } from "@/api/gen/botmsg";
import { answering, person, rowan, type Sent, sectionOf, staff } from "@/test/app";

// The bot messages tests' data and fake API.

export const base = "/api/m/botmsg";
export const list = `${base}/messages`;

export const sora = "1188000000000000101";
export const rules = "1188000000000000201";
export const news = "1188000000000000202";
export const bare = "1188000000000000205";
export const helpers = "1188000000000000301";
export const readers = "1188000000000000302";
export const uuid = "0f8b6c1e-3a52-4d7b-9c10-5e2f7a9b4d31";
export const one = `${list}/${uuid}`;
export const page = `/m/botmsg/${uuid}`;
export const sentAt = "2026-12-13T17:30:00Z";
export const editedAt = "2026-12-13T17:40:00Z";
export const updated = "2026-12-11T21:15:00.123456Z";

export function row(over: Partial<Row> = {}): Row {
  return {
    id: uuid,
    channelId: rules,
    channel: "rules",
    title: "Read first",
    preview: "Be kind",
    color: 0x5865f2,
    confirmed: true,
    sentAt,
    sentBy: rowan,
    ...over,
  };
}

const people = { [sora]: person(sora, "sora"), [rowan]: person(rowan, "Rowan") };

export function sentMessages(...items: Row[]): Messages {
  return { items, next: "", people };
}

export function message(over: Partial<Message> = {}): Message {
  return {
    id: uuid,
    channelId: rules,
    channel: "rules",
    input: {
      content: "",
      embed: { title: "Read first", description: "Be kind", color: 0x5865f2 },
    },
    ping: null,
    confirmed: true,
    url: `https://discord.com/channels/1/${rules}/7`,
    sentAt,
    sentBy: sora,
    editedAt,
    editedBy: rowan,
    updatedAt: updated,
    people,
    ...over,
  };
}

const info = "1188000000000000200";

/** What the viewer sees: rules and news to send to, embeds missing in bare, the rest only by name.
 * The viewer may ping every role in rules and bare, where the bot can't; in news only readers. */
export const channels: Channels = {
  channels: [
    { id: info, name: "Info", type: 4, position: 0, parentId: null },
    { id: rules, name: "rules", type: 0, position: 1, parentId: info },
    { id: news, name: "news", type: 5, position: 2, parentId: info },
    { id: "1188000000000000203", name: "Lounge", type: 2, position: 3, parentId: null },
    { id: "1188000000000000204", name: "read-only", type: 0, position: 4, parentId: info },
    { id: bare, name: "bare", type: 0, position: 5, parentId: info },
  ],
  targets: [
    { channelId: rules, missing: [], missingEmbed: [], pings: true, missingPing: [] },
    { channelId: news, missing: [], missingEmbed: [], pings: false, missingPing: [] },
    {
      channelId: bare,
      missing: [],
      missingEmbed: ["Embed Links"],
      pings: true,
      missingPing: ["Mention Everyone"],
    },
  ],
  roles: [
    { id: helpers, name: "helpers", color: 0x57f287, mentionable: false },
    { id: readers, name: "readers", color: 0, mentionable: true },
  ],
};

/** The API of a viewer who may send messages, the channels among its reads. */
export function botmsgApi(gets: Record<string, unknown>, answer?: (s: Sent) => unknown) {
  return answering(
    staff([sectionOf("botmsg", "Bot messages")], ["botmsg.send"]),
    (path) => ({ [`${base}/channels`]: channels, [list]: sentMessages(), ...gets })[path],
    answer,
  );
}
