import { describe, expect, it } from "vitest";
import type { Channel, MessageEntry, MessageFile, Messages } from "@/api/gen/modlog";
import { personAvatarUrl } from "@/app/avatar";
import { dayStart, isId } from "@/app/list";
import {
  displayText,
  fileView,
  filterSearch,
  groupEntries,
  messageFilters,
  messageList,
  messagesQuery,
  noFilters,
  onCdn,
  runKeys,
  textRangeTooLong,
} from "./model";

function entry(over: Partial<MessageEntry> = {}): MessageEntry {
  return {
    id: 1,
    kind: "deleted",
    messageId: "1300000000000000001",
    channelId: "1200000000000000010",
    parentId: null,
    authorId: "1188000000000000101",
    cached: true,
    bulk: false,
    content: "hello",
    after: null,
    attachments: [],
    afterAttachments: null,
    sentAt: "2026-12-11T20:00:00Z",
    at: "2026-12-11T21:00:00Z",
    jump: "https://discord.com/channels/1/1200000000000000010",
    ...over,
  };
}

describe("filters", () => {
  it("reads the URL, dropping what isn't valid", () => {
    const f = messageFilters(
      new URLSearchParams(
        "q=+nitro+&kind=edited&author=1188000000000000101&author=bad&author=1188000000000000101" +
          "&channel=1200000000000000010&from=2026-12-01&to=2026-13-01&message=12x",
      ),
    );
    expect(f).toEqual({
      q: "nitro",
      kind: "edited",
      authors: ["1188000000000000101"],
      channels: ["1200000000000000010"],
      from: "2026-12-01",
      to: "",
      message: "",
    });
    expect(messageFilters(new URLSearchParams("kind=all")).kind).toBe("");
  });

  it("takes IDs that fit a BIGINT only", () => {
    expect(isId("9223372036854775807")).toBe(true);
    expect(isId("9223372036854775808")).toBe(false);
    expect(isId("0")).toBe(false);
    expect(isId("0123")).toBe(false);
    expect(isId("12a")).toBe(false);
    expect(messageFilters(new URLSearchParams("author=99999999999999999999")).authors).toEqual([]);
  });

  it("keeps at most 25 authors", () => {
    const params = new URLSearchParams();
    for (let i = 0; i < 30; i++) {
      params.append("author", `11880000000000001${String(i).padStart(2, "0")}`);
    }
    expect(messageFilters(params).authors).toHaveLength(25);
  });

  it("round-trips through the URL", () => {
    const f = {
      ...noFilters,
      q: "free nitro",
      kind: "deleted" as const,
      authors: ["1188000000000000101", "1188000000000000202"],
      channels: ["1200000000000000010"],
      from: "2026-12-01",
      to: "2026-12-11",
      message: "",
    };
    expect(messageFilters(filterSearch(f))).toEqual(f);
    expect(filterSearch(noFilters).toString()).toBe("");
  });

  it("builds the API query: repeated IDs, days as times, To through its day", () => {
    expect(messagesQuery(noFilters)).toBe("/api/m/modlog/messages");
    const path = messagesQuery({
      ...noFilters,
      q: "a&b",
      kind: "edited",
      authors: ["1188000000000000101", "1188000000000000202"],
      channels: ["1200000000000000010"],
      from: "2026-12-01",
      to: "2026-12-11",
    });
    const [p, query] = path.split("?");
    expect(p).toBe("/api/m/modlog/messages");
    const q = new URLSearchParams(query);
    expect(q.getAll("author")).toEqual(["1188000000000000101", "1188000000000000202"]);
    expect(q.getAll("channel")).toEqual(["1200000000000000010"]);
    expect(q.get("kind")).toBe("edited");
    expect(q.get("q")).toBe("a&b");
    expect(q.get("from")).toBe(dayStart("2026-12-01"));
    expect(q.get("to")).toBe(dayStart("2026-12-12"));
    expect(
      new URLSearchParams(messagesQuery({ ...noFilters, message: "13" }).split("?")[1]).get(
        "message",
      ),
    ).toBe("13");
  });

  it("holds a text search to 31 days", () => {
    const now = Date.parse(dayStart("2026-12-13")) + 3_600_000;
    const search = { ...noFilters, q: "nitro" };
    expect(textRangeTooLong(search, now)).toBe(false); // the default week
    expect(textRangeTooLong({ ...search, from: "2026-11-13" }, now)).toBe(false);
    expect(textRangeTooLong({ ...search, from: "2026-11-12" }, now)).toBe(true);
    expect(textRangeTooLong({ ...search, from: "2026-10-01", to: "2026-10-31" }, now)).toBe(false);
    expect(textRangeTooLong({ ...search, from: "2026-10-01", to: "2026-11-01" }, now)).toBe(true);
    expect(textRangeTooLong({ ...noFilters, from: "2026-01-01" }, now)).toBe(false); // no text
  });
});

describe("groupEntries", () => {
  const a = "1188000000000000101";
  const b = "1188000000000000202";
  const at = (iso: string) => new Date(iso).toISOString();

  it("groups one author's entries within 7 minutes under one header", () => {
    const days = groupEntries([
      entry({ id: 6, authorId: a, at: at("2026-12-11T21:00:00") }),
      entry({ id: 5, authorId: a, at: at("2026-12-11T20:55:00") }),
      entry({ id: 4, authorId: a, at: at("2026-12-11T20:48:00") }), // 7 min after 5: same group
      entry({ id: 3, authorId: a, at: at("2026-12-11T20:40:59") }), // over 7 min: new group
      entry({ id: 2, authorId: b, at: at("2026-12-11T20:40:00") }),
      entry({ id: 1, authorId: a, at: at("2026-12-11T20:39:00") }), // another author between
    ]);
    expect(days).toHaveLength(1);
    expect(days[0]?.groups.map((g) => g.entries.map((e) => e.id))).toEqual([
      [6, 5, 4],
      [3],
      [2],
      [1],
    ]);
  });

  it("puts a divider between days and starts a group after it", () => {
    const days = groupEntries([
      entry({ id: 3, authorId: a, at: at("2026-12-12T00:02:00") }),
      entry({ id: 2, authorId: a, at: at("2026-12-11T23:59:00") }),
      entry({ id: 1, authorId: a, at: at("2026-12-10T12:00:00") }),
    ]);
    expect(days.map((d) => d.day)).toEqual(["2026-12-12", "2026-12-11", "2026-12-10"]);
    expect(days.map((d) => d.groups.length)).toEqual([1, 1, 1]);
  });

  it("never groups entries without an author", () => {
    const days = groupEntries([
      entry({ id: 2, authorId: null, cached: false, at: at("2026-12-11T21:00:00") }),
      entry({ id: 1, authorId: null, cached: false, at: at("2026-12-11T21:00:00") }),
    ]);
    expect(days[0]?.groups).toHaveLength(2);
  });
});

describe("messageList", () => {
  it("reads two answers without changes as the same, though their range moves with the clock", () => {
    const answer = (from: string): Messages => ({
      items: [],
      next: "",
      people: {},
      threads: {},
      from,
    });
    const { read } = messageList("/x");
    const [a, b] = [answer("2026-12-15T12:00:07.5Z"), answer("2026-12-15T12:00:17.9Z")];
    expect(read?.(a as never)).toEqual(read?.(b as never));
  });
});

describe("runKeys", () => {
  const run = (...ids: number[]) => ids.map((id) => entry({ id }));
  const keys = (m: ReadonlyMap<number, number>, ...ids: number[]) => ids.map((id) => m.get(id));

  it("keeps a run's key while rows come in and go at both ends", () => {
    const first = runKeys([run(5, 4), run(3)], new Map());
    expect(keys(first, 5, 4, 3)).toEqual([5, 5, 3]);
    const next = runKeys([run(7), run(6, 5, 4), run(3, 2)], first);
    expect(keys(next, 7, 6, 5, 4, 3, 2)).toEqual([7, 5, 5, 5, 3, 3]);
    expect(keys(runKeys([run(6, 5)], next), 6, 5)).toEqual([5, 5]);
  });

  it("gives the parts of a run that was split a key each", () => {
    const whole = runKeys([run(5, 4, 2)], new Map());
    const split = runKeys([run(5, 4), run(3), run(2)], whole);
    expect(keys(split, 5, 4, 3, 2)).toEqual([5, 5, 3, 2]);
  });

  it("gives them different ones when the key was an entry's further down", () => {
    const whole = runKeys([run(5, 4)], new Map([[4, 4]]));
    expect(keys(whole, 5, 4)).toEqual([4, 4]);
    const split = runKeys([run(5), run(4)], whole);
    expect(new Set(split.values()).size).toBe(2);
  });
});

describe("displayText", () => {
  const channel: Channel = {
    id: "1200000000000000010",
    name: "general",
    type: 0,
    position: 0,
    parentId: null,
  };
  const names = {
    people: {
      "1188000000000000101": { id: "1188000000000000101", name: "sora", avatar: "", left: false },
    },
    channels: new Map([[channel.id, channel]]),
    threads: {},
  };

  it("names mentions it knows and keeps the rest", () => {
    expect(
      displayText(
        "hi <@1188000000000000101> and <@!1188000000000000101> in <#1200000000000000010> <:wave:123> <@999>",
        names,
      ),
    ).toBe("hi @sora and @sora in #general :wave: <@999>");
  });
});

describe("attachments", () => {
  const file = (over: Partial<MessageFile> = {}): MessageFile => ({
    id: "1",
    filename: "shot.png",
    url: "https://cdn.discordapp.com/attachments/1/2/shot.png?ex=6760c2a0&is=1&hm=abc",
    size: 245_000,
    contentType: "image/png",
    expiresAt: "2026-12-14T00:00:00Z",
    ...over,
  });
  const now = Date.parse("2026-12-13T00:00:00Z");

  it("previews an image on the CDN until its link expires or it fails to load", () => {
    expect(fileView(file(), now, false)).toBe("image");
    expect(fileView(file({ expiresAt: null }), now, false)).toBe("image");
    expect(fileView(file(), now, true)).toBe("expired");
    expect(fileView(file({ expiresAt: "2026-12-12T23:59:59Z" }), now, false)).toBe("expired");
  });

  it("links files, and images off the CDN", () => {
    expect(fileView(file({ contentType: "text/plain", filename: "log.txt" }), now, false)).toBe(
      "file",
    );
    expect(
      fileView(file({ url: "https://media.discordapp.net/attachments/1/2/shot.png" }), now, false),
    ).toBe("file");
  });

  it("takes only https on cdn.discordapp.com as an image host", () => {
    expect(onCdn("https://cdn.discordapp.com/a.png")).toBe(true);
    expect(onCdn("http://cdn.discordapp.com/a.png")).toBe(false);
    expect(onCdn("https://cdn.discordapp.com:8443/a.png")).toBe(false);
    expect(onCdn("https://cdn.discordapp.com.evil.example/a.png")).toBe(false);
    expect(onCdn("not a url")).toBe(false);
  });

  it("builds avatars on the CDN", () => {
    expect(personAvatarUrl({ id: "1", avatar: "avatars/1/abc" })).toBe(
      "https://cdn.discordapp.com/avatars/1/abc.png?size=64",
    );
    expect(personAvatarUrl({ id: "1188000000000000101", avatar: "" })).toMatch(
      /^https:\/\/cdn\.discordapp\.com\/embed\/avatars\/[0-5]\.png$/,
    );
  });
});
