import type { MemberEvent, MessageEntry, Profile } from "@/api/gen/modlog";
import { ana, person, rowan } from "@/test/app";

// The Messages page's and the member page's test data.

export const general = "1200000000000000010";

export function entry(over: Partial<MessageEntry> = {}): MessageEntry {
  return {
    id: 1,
    kind: "deleted",
    messageId: "1300000000000000001",
    channelId: general,
    parentId: null,
    authorId: ana,
    cached: true,
    bulk: false,
    content: "hello",
    after: null,
    attachments: [],
    afterAttachments: null,
    sentAt: "2026-12-11T20:00:00Z",
    at: "2026-12-11T21:00:00Z",
    jump: `https://discord.com/channels/1/${general}`,
    ...over,
  };
}

export function event(over: Partial<MemberEvent> = {}): MemberEvent {
  return {
    id: 1,
    kind: "joined",
    at: "2026-12-01T10:00:00Z",
    names: { username: "ana", globalName: null, nick: null },
    before: null,
    moderatorId: null,
    reason: null,
    case: null,
    rejoin: false,
    bypass: false,
    pending: false,
    ...over,
  };
}

export function profile(events: MemberEvent[], next = "", over: Partial<Profile> = {}): Profile {
  return {
    person: person(ana, "ana"),
    inServer: true,
    left: false,
    joinedAt: "2025-03-01T10:00:00Z",
    createdAt: "2019-07-01T10:00:00Z",
    events: { items: events, next },
    people: { [rowan]: person(rowan, "Rowan") },
    ...over,
  };
}
