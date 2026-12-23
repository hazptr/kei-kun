import { useQuery } from "@tanstack/react-query";
import { type EmojiChoice, type EmojiChoices, PathEmoji } from "@/api/gen/dashboard";
import { useApi } from "@/app/api";
import { slowPollMs } from "@/app/query";

// The emoji a text field offers: the standard ones, whose names and characters are a chunk of their
// own, and the server's that the bot can use.

export const emojiGroups = [
  "people",
  "nature",
  "food",
  "activities",
  "travel",
  "objects",
  "symbols",
  "flags",
] as const;

export type EmojiGroup = (typeof emojiGroups)[number];

export interface Emoji {
  /** What goes into the text: the character, or Discord's <:name:id>. */
  readonly text: string;
  /** Its names, the shown one first. */
  readonly names: readonly string[];
  /** The picture of one of the server's. */
  readonly picture?: string;
}

export type StandardEmoji = Readonly<Record<EmojiGroup, readonly Emoji[]>>;

/** Reads emoji-data.ts: one emoji a line, the character and then its names. */
export function readEmoji(data: Readonly<Record<EmojiGroup, string>>): StandardEmoji {
  const read = (g: EmojiGroup): Emoji[] =>
    data[g]
      .trim()
      .split("\n")
      .map((line) => {
        const [text = "", ...names] = line.split(" ");
        return { text, names };
      });
  return Object.fromEntries(emojiGroups.map((g) => [g, read(g)])) as unknown as StandardEmoji;
}

/** One of the server's emoji. Its picture stands still: a grid of moving ones is hard to read. */
export function serverEmoji(e: EmojiChoice): Emoji {
  return {
    text: `<${e.animated ? "a" : ""}:${e.name}:${e.id}>`,
    names: [e.name],
    picture: `https://cdn.discordapp.com/emojis/${e.id}.png?size=48`,
  };
}

/** The emoji a field may take, once `needed`, asked for once and not again while it is shown. */
export function useEmoji(needed: boolean, withServer: boolean) {
  const api = useApi();
  const standard = useQuery({
    queryKey: ["emoji", "standard"],
    queryFn: async () => readEmoji((await import("./emoji-data")).emojiData),
    enabled: needed,
    staleTime: Number.POSITIVE_INFINITY,
    gcTime: Number.POSITIVE_INFINITY,
    refetchInterval: false,
  });
  const server = useQuery({
    queryKey: ["emoji", "server"],
    queryFn: async ({ signal }) =>
      (await api.get<EmojiChoices>(PathEmoji, signal)).emoji.map(serverEmoji),
    enabled: needed && withServer,
    retry: false,
    staleTime: slowPollMs,
    refetchInterval: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  return {
    standard: standard.data,
    server: withServer ? (server.data ?? none) : none,
    /** The server's couldn't be read. */
    serverFailed: withServer && server.data === undefined && server.isError,
    /** Both are in, or failed: what is shown won't move. */
    settled: !standard.isPending && (!withServer || !server.isPending),
  };
}

const none: readonly Emoji[] = [];

/** One that `query` finds, by the name that matched. */
export interface EmojiMatch {
  readonly emoji: Emoji;
  readonly name: string;
}

/**
 * The first `limit` emoji for `query`: one of that name, then names starting with it, then names holding
 * it; within each the order of `lists`.
 */
export function searchEmoji(
  lists: readonly (readonly Emoji[])[],
  query: string,
  limit: number,
): EmojiMatch[] {
  const q = query.trim().toLowerCase().replace(/\s+/g, "_");
  const tiers: [EmojiMatch[], EmojiMatch[], EmojiMatch[]] = [[], [], []];
  for (const emoji of lists.flat()) {
    let best: readonly [number, string] | undefined;
    for (const name of emoji.names) {
      const at = name.toLowerCase().indexOf(q);
      const tier = at < 0 ? 3 : name.length === q.length ? 0 : at === 0 ? 1 : 2;
      if (tier < (best?.[0] ?? 3)) {
        best = [tier, name];
      }
    }
    if (best !== undefined) {
      tiers[best[0]]?.push({ emoji, name: best[1] });
    }
  }
  return tiers.flat().slice(0, limit);
}

/** The emoji called `name`, the server's first and in its exact case first; undefined for none. */
export function emojiNamed(lists: readonly (readonly Emoji[])[], name: string): Emoji | undefined {
  const all = lists.flat();
  const lower = name.toLowerCase();
  return (
    all.find((e) => e.names.includes(name)) ??
    all.find((e) => e.names.some((n) => n.toLowerCase() === lower))
  );
}

const recentKey = "kei-kun-emoji-recent";
const maxRecent = 16;

/** The texts of the emoji put in lately in this browser, the last first. */
export function recentEmoji(): readonly string[] {
  try {
    const v: unknown = JSON.parse(window.localStorage.getItem(recentKey) ?? "[]");
    return Array.isArray(v) ? v.filter((x) => typeof x === "string").slice(0, maxRecent) : [];
  } catch {
    return []; // no storage, or something else's text in it
  }
}

export function rememberEmoji(text: string): void {
  const next = [text, ...recentEmoji().filter((x) => x !== text)].slice(0, maxRecent);
  try {
    window.localStorage.setItem(recentKey, JSON.stringify(next));
  } catch {
    // Without storage nothing is recent.
  }
}
