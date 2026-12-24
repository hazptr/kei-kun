import type { Person } from "@/api/gen/people";
import type { Entries, Feature, Row } from "@/api/gen/shadowlog";
import type { Api } from "@/app/api";
import { fakeApi, me } from "@/test/app";

// The shadow log's test data.

export const ana = "1188000000000000472";
export const bo = "1188000000000000999";
export const help = "1188000000000000050";
export const regular = "1188000000000000060";
export const entriesUrl = "/api/m/shadowlog/entries";

export const people: Record<string, Person> = {
  [ana]: { id: ana, name: "ana", avatar: "", left: false },
  [bo]: { id: bo, name: "bo", avatar: "", left: false },
};

export const features: Feature[] = [
  { name: "tags", label: "Tags", group: "tags" },
  { name: "autoresp", label: "Auto responses", group: "" },
  { name: "levels", label: "Levels", group: "levels" },
  { name: "github", label: "GitHub", group: "github" },
  { name: "antispam", label: "Anti-spam", group: "antispam" },
];

export function row(over: Partial<Row> = {}): Row {
  return {
    id: 1,
    at: "2026-12-11T21:15:00Z",
    module: "tags",
    kind: "tag",
    label: "Tag",
    channelId: help,
    url: `https://discord.com/channels/1/${help}/8`,
    users: [ana],
    content: "!faq please",
    detail: { name: "faq", text: "Read the pinned message." },
    ...over,
  };
}

/** One of each thing an entry shows. */
export const everything: Row[] = [
  row({
    id: 9,
    module: "levels",
    label: "Level-up",
    users: [ana, bo],
    content: "",
    detail: { levels: [5, 12] },
  }),
  row({
    id: 8,
    module: "levels",
    label: "Role change",
    channelId: null,
    url: "",
    users: [bo],
    content: "",
    detail: { levels: [10], add: [regular], remove: ["77"] },
  }),
  row({
    id: 7,
    module: "github",
    label: "Issue link",
    content: "see #3",
    detail: {
      links: [{ text: "example-org/app#3", url: "https://github.com/example-org/app/issues/3" }],
    },
  }),
  row({
    id: 6,
    module: "antispam",
    label: "Timeout",
    users: [bo],
    content: "<b>Free</b> nitro https://evil.example",
    detail: { duration: "10m", messages: 3 },
  }),
  row({
    id: 5,
    module: "autoresp",
    label: "Auto response",
    channelId: "404",
    content: "",
    detail: { name: "403 error", image: true, deletes: true, private: true },
  }),
  row(),
];

export function entries(items: Row[], next = ""): Entries {
  return {
    items,
    next,
    people,
    channels: { [help]: "help" },
    roles: { [regular]: "Regular" },
    features,
  };
}

/** A fake API: GETs answered from `gets` by path, each path recorded; with `linked`, a viewer of the
 * features' pages. */
export function entriesApi(
  gets: Record<string, unknown>,
  linked = true,
): { api: Api; calls: string[] } {
  const calls: string[] = [];
  const api = fakeApi({
    me: () =>
      Promise.resolve(
        me({
          caps: ["dashboard.use", "shadowlog.view"],
          sections: [
            { name: "shadowlog", title: "Shadow log", cap: "shadowlog.view" },
            ...(linked ? ["autoresp", "levels", "tags"] : []).map((name) => ({
              name,
              title: name,
              cap: "dashboard.use",
            })),
          ],
        }),
      ),
    get: <T>(path: string) => {
      calls.push(path);
      const v = gets[path];
      return v === undefined
        ? Promise.reject(new Error(`unexpected ${path}`))
        : Promise.resolve(v as T);
    },
  });
  return { api, calls };
}
