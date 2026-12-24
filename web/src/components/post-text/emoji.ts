import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { type EmojiChoice, type EmojiChoices, PathEmoji } from "@/api/gen/dashboard";
import { useApi } from "@/app/api";
import { slowPollMs } from "@/app/query";
import { type Match, searchNames } from "./search";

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
  const settled = !standard.isPending && (!withServer || !server.isPending);
  const [waited, setWaited] = useState(false);
  useEffect(() => {
    if (!needed || settled) {
      return;
    }
    const timer = window.setTimeout(() => setWaited(true), serverWaitMs);
    return () => window.clearTimeout(timer);
  }, [needed, settled]);
  return {
    standard: standard.data,
    /** The standard ones couldn't be read. */
    standardFailed: standard.data === undefined && standard.isError,
    server: withServer ? (server.data ?? none) : none,
    /** The server's couldn't be read. */
    serverFailed: withServer && server.data === undefined && server.isError,
    /** Both are in, or failed. */
    settled,
    /** There is something to show: a slow answer of the server's isn't waited for. */
    shown: settled || (waited && !standard.isPending),
  };
}

/** How long a list waits for the server's, so that it seldom changes under a finger. */
const serverWaitMs = 500;

const none: readonly Emoji[] = [];

/** The first `limit` emoji for `query` (searchNames), a space in it a name's "_". */
export function searchEmoji(
  lists: readonly (readonly Emoji[])[],
  query: string,
  limit: number,
): Match<Emoji>[] {
  return searchNames(lists.flat(), (e) => e.names, query.trim().replace(/\s+/g, "_"), limit);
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
