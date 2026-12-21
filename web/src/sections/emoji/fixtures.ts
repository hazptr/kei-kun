import type { Section } from "@/api/gen/dashboard";
import type { Emoji, List, ResolvedEmoji } from "@/api/gen/emoji";

// The emoji tests' data: a server with emoji of every kind, and what a paste resolves to.

export const emojiIds = {
  wave: "1215000000000000401",
  dance: "1215000000000000402",
  sub: "1215000000000000403",
  lost: "1215000000000000404",
  cat: "1215000000000000411",
  party: "1215000000000000412",
  linked: "1215000000000000413",
} as const;

export function emoji(over: Partial<Emoji> = {}): Emoji {
  return {
    id: emojiIds.wave,
    name: "wave",
    animated: false,
    available: true,
    managed: false,
    ...over,
  };
}

/** Who added an emoji: rowan unless named. */
function by(name = "rowan", id = "100"): Partial<Emoji> {
  return { creatorId: id, creatorName: name };
}

export function list(over: Partial<List> = {}): List {
  return {
    emoji: [
      emoji({ id: emojiIds.dance, name: "dance", animated: true, ...by("sam", "101") }),
      emoji({ id: emojiIds.lost, name: "lost", available: false, ...by() }),
      emoji({ id: emojiIds.sub, name: "sub_hype", managed: true }),
      emoji(by()),
    ],
    static: { used: 37, max: 50 },
    animated: { used: 12, max: 50 },
    canAdd: true,
    ...over,
  };
}

export function candidate(over: Partial<ResolvedEmoji> = {}): ResolvedEmoji {
  return {
    ref: `s:${emojiIds.cat}:cat`,
    id: emojiIds.cat,
    animated: false,
    name: "cat",
    preview: `https://cdn.discordapp.com/emojis/${emojiIds.cat}.webp?size=64`,
    ...over,
  };
}

export const candidates: ResolvedEmoji[] = [
  candidate(),
  candidate({
    ref: `a:${emojiIds.party}:party`,
    id: emojiIds.party,
    animated: true,
    name: "party",
    preview: `https://cdn.discordapp.com/emojis/${emojiIds.party}.webp?size=64&animated=true`,
  }),
  candidate({
    ref: `s:${emojiIds.linked}:`,
    id: emojiIds.linked,
    name: "",
    preview: `https://cdn.discordapp.com/emojis/${emojiIds.linked}.webp?size=64`,
  }),
];

export const emojiSection: Section = { name: "emoji", title: "Emoji", cap: "dashboard.use" };
