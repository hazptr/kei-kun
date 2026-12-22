import type { Channels } from "@/api/gen/pickers";
import type { Post, Row, Stickies, Sticky } from "@/api/gen/sticky";
import type { Api } from "@/app/api";
import { fakeApi, me } from "@/test/app";
import { capManage } from "./model";

// The sticky messages tests' data and fake API.

export const base = "/api/m/sticky";
export const list = `${base}/stickies`;

export const rowan = "1100000000000000001";
export const sora = "1188000000000000101";
export const rules = "1188000000000000201";
export const news = "1188000000000000202";
export const updated = "2026-12-11T21:15:00.123456Z";
export const posted = "2026-12-13T17:30:00Z";

export function post(over: Partial<Post> = {}): Post {
  return {
    channelId: rules,
    channel: "rules",
    state: "posted",
    problem: "",
    postedAt: posted,
    url: `https://discord.com/channels/1/${rules}/7`,
    ...over,
  };
}

export function row(over: Partial<Row> = {}, at: Partial<Post> = {}): Row {
  return {
    post: post(at),
    kind: "embed",
    title: "Read first",
    preview: "Be kind",
    color: 0x5865f2,
    enabled: true,
    updatedAt: updated,
    ...over,
  };
}

export function stickies(...items: Row[]): Stickies {
  return { items };
}

export function sticky(over: Partial<Sticky> = {}, at: Partial<Post> = {}): Sticky {
  return {
    post: post(at),
    input: {
      kind: "embed",
      content: "",
      embed: { title: "Read first", description: "Be kind", color: 0x5865f2 },
      quiet: "30s",
      every: 10,
      enabled: true,
    },
    createdAt: "2026-12-01T10:00:00Z",
    updatedAt: updated,
    createdBy: sora,
    updatedBy: rowan,
    people: {
      [sora]: { id: sora, name: "sora", avatar: "", left: false },
      [rowan]: { id: rowan, name: "Rowan", avatar: "", left: false },
    },
    ...over,
  };
}

export const channels: Channels = {
  channels: [
    { id: "1188000000000000200", name: "Info", type: 4, position: 0, parentId: null },
    { id: rules, name: "rules", type: 0, position: 1, parentId: "1188000000000000200" },
    { id: news, name: "news", type: 5, position: 2, parentId: "1188000000000000200" },
    { id: "1188000000000000203", name: "Lounge", type: 2, position: 3, parentId: null },
    { id: "1188000000000000204", name: "help-forum", type: 15, position: 4, parentId: null },
  ],
};

export interface Sent {
  readonly method: string;
  readonly path: string;
  readonly body: unknown;
}

/** A fake API for a viewer who may change stickies (or not): GETs answered from `gets` by path, the
 * channels unless it says otherwise, any other call by `answer`; both recorded. */
export function stickyApi(
  gets: Record<string, unknown>,
  answer: (s: Sent) => unknown = () => new Error("unexpected send"),
  canManage = true,
): { api: Api; calls: string[]; sent: Sent[] } {
  const calls: string[] = [];
  const sent: Sent[] = [];
  const settle = <T>(v: unknown, what: string) => {
    if (v instanceof Error) {
      return Promise.reject(v);
    }
    return v === undefined
      ? Promise.reject(new Error(`unexpected ${what}`))
      : Promise.resolve(v as T);
  };
  const viewer = me({
    sections: [{ name: "sticky", title: "Sticky messages", cap: "dashboard.use" }],
  });
  const api = fakeApi({
    me: () =>
      Promise.resolve(canManage ? { ...viewer, caps: [...viewer.caps, capManage] } : viewer),
    get: <T>(path: string) => {
      calls.push(path);
      return settle<T>({ [`${base}/channels`]: channels, ...gets }[path], path);
    },
    send: <T>(method: string, path: string, body?: unknown) => {
      const s = { method, path, body };
      sent.push(s);
      return settle<T>(answer(s), `${method} ${path}`);
    },
  });
  return { api, calls, sent };
}
