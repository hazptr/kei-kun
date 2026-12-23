import type { Hit, HitFile, Hits } from "@/api/gen/antispam";
import type { Person } from "@/api/gen/people";
import type { Api } from "@/app/api";
import { fakeApi, me } from "@/test/app";

// The hits' test data.

export const ana = "1188000000000000472";
export const bo = "1188000000000000999";
export const hitsUrl = "/api/m/antispam/hits";

export const people: Record<string, Person> = {
  [ana]: { id: ana, name: "ana", avatar: "", left: true },
  [bo]: { id: bo, name: "bo", avatar: "", left: false },
};

export function hit(over: Partial<Hit> = {}): Hit {
  return {
    id: 1,
    userId: ana,
    at: "2026-12-11T21:15:00Z",
    content: "Free nitro",
    files: [],
    action: "ban",
    shadow: false,
    failed: false,
    error: "",
    appId: null,
    case: 42,
    ...over,
  };
}

export function file(over: Partial<HitFile> = {}): HitFile {
  return {
    id: "4",
    filename: "scam.png",
    url: "https://cdn.discordapp.com/attachments/1/4/scam.png?ex=1",
    size: 245_000,
    contentType: "image/png",
    expiresAt: null,
    ...over,
  };
}

export function hits(items: Hit[], next = ""): Hits {
  return { items, next, people };
}

/** A fake API: GETs answered from `gets` by path, each path recorded; the viewer's `caps`. */
export function hitsApi(
  gets: Record<string, unknown>,
  caps: readonly string[] = ["dashboard.use", "antispam.hits", "mod.cases.view"],
): { api: Api; calls: string[] } {
  const calls: string[] = [];
  const api = fakeApi({
    me: () =>
      Promise.resolve(
        me({
          caps: [...caps],
          sections: [
            { name: "antispam", title: "Anti-spam", cap: "dashboard.use" },
            { name: "mod", title: "Moderation", cap: "mod.cases.view" },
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
