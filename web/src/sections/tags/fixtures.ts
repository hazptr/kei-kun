import type { Person } from "@/api/gen/people";
import type { Tag, TagRow, Tags } from "@/api/gen/tags";
import { ana, answering, person, rowan, type Sent, sectionOf, staff } from "@/test/app";

// The tags tests' data and fake API.

export const base = "/api/m/tags/tags";

export const people: Record<string, Person> = {
  [ana]: person(ana, "ana"),
  [rowan]: person(rowan, "Rowan"),
};

/** A tag in the list. */
export function row(over: Partial<TagRow> = {}): TagRow {
  return {
    id: 5,
    name: "faq",
    aliases: ["questions", "help"],
    preview: "Read the pinned message first…",
    ownerId: ana,
    uses: 1234,
    updatedAt: "2026-12-11T21:15:00Z",
    review: false,
    allowedRoles: [],
    deleteCall: false,
    embed: false,
    ...over,
  };
}

export function page(items: TagRow[], next = ""): Tags {
  return { items, next, people };
}

export function tag(over: Partial<Tag> = {}): Tag {
  return {
    id: 5,
    name: "faq",
    aliases: ["questions"],
    content: "Read the pinned message first.\n<b>Then</b> ask.",
    ownerId: ana,
    uses: 1234,
    createdAt: "2026-12-01T10:00:00Z",
    updatedAt: "2026-12-11T21:15:00Z",
    updatedBy: rowan,
    review: false,
    allowedRoles: [],
    deleteCall: false,
    embed: null,
    reviewNotes: [],
    people,
    ...over,
  };
}

/** The API of a viewer of the tags. */
export function tagsApi(gets: Record<string, unknown>, answer?: (s: Sent) => unknown) {
  return answering(staff([sectionOf("tags", "Tags")]), gets, answer);
}
