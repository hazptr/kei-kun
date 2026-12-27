import type { Section } from "@/api/gen/dashboard";
import type {
  Emoji,
  List,
  ResolvedEmoji,
  Roles,
  SearchItem,
  SearchResults,
  Suggestion,
  Suggestions,
  Vote,
  VoteCandidate,
} from "@/api/gen/emoji";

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
    roles: [],
    createdAt: "2024-03-07T00:00:00Z",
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
    uses: { [emojiIds.dance]: 1240, [emojiIds.wave]: 12, [emojiIds.sub]: 12 },
    static: { used: 37, max: 50 },
    animated: { used: 12, max: 50 },
    canAdd: true,
    canManage: false,
    sources: { sevenTv: true, bttv: true },
    ...over,
  };
}

export function candidate(over: Partial<ResolvedEmoji> = {}): ResolvedEmoji {
  return {
    source: "discord",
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

/** 7TV emote IDs of the search results. */
export const sevenTvIds = {
  cat: "01F72M0M2800025C1Q6GVC52P0",
  catJam: "01FYAADND000097X2PH7FSEZWJ",
  huge: "01GZE915N00003Y4J4V5GZZ3SG",
} as const;

export function searchItem(over: Partial<SearchItem> = {}): SearchItem {
  const id = over.id ?? sevenTvIds.cat;
  return {
    id,
    name: "Cat",
    animated: true,
    px: 96,
    bytes: 195257,
    fits: true,
    preview: `/api/m/emoji/emoji/preview/7tv/${id}`,
    ...over,
  };
}

export function searchResults(over: Partial<SearchResults> = {}): SearchResults {
  return {
    items: [
      searchItem(),
      searchItem({ id: sevenTvIds.catJam, name: "catJAM", px: 128, bytes: 88000 }),
      searchItem({
        id: sevenTvIds.huge,
        name: "huge",
        animated: false,
        px: 32,
        bytes: 300000,
        fits: false,
      }),
    ],
    page: 1,
    pages: 3,
    ...over,
  };
}

/** A page of 7TV's hot list. */
export function hotResults(over: Partial<SearchResults> = {}): SearchResults {
  return {
    items: [
      searchItem({ id: "01F5VW2TKR0003RCV2Z6JBHCST", name: "catKISS", px: 128, bytes: 61000 }),
      searchItem({ id: "01GY6AM3T000092DZSHC04S3AZ", name: "happie", px: 128, bytes: 42000 }),
      searchItem({
        id: "01EZPG1FN80001SNAW00ADK2DY",
        name: "Sadge",
        animated: false,
        px: 128,
        bytes: 9000,
      }),
    ],
    page: 1,
    pages: 50,
    ...over,
  };
}

/** Who suggested: ana, and someone who left. */
export const suggesters = { ana: "1215000000000000601", gone: "1215000000000000602" } as const;

export function suggestion(over: Partial<Suggestion> = {}): Suggestion {
  return {
    id: 7,
    name: "foxnod",
    animated: false,
    hash: "5e".repeat(32),
    userId: suggesters.ana,
    at: "2026-12-21T10:00:00Z",
    ...over,
  };
}

export function suggestions(over: Partial<Suggestions> = {}): Suggestions {
  return {
    items: [
      suggestion(),
      suggestion({ id: 9, name: "pinkwow", animated: true, userId: suggesters.gone }),
    ],
    open: true,
    people: {
      [suggesters.ana]: { id: suggesters.ana, name: "ana", avatar: "", left: false },
      [suggesters.gone]: { id: suggesters.gone, name: "", avatar: "", left: true },
    },
    ...over,
  };
}

export function voteCandidate(over: Partial<VoteCandidate> = {}): VoteCandidate {
  return {
    id: 3,
    name: "foxhug",
    animated: false,
    hash: "7a".repeat(32),
    userId: suggesters.ana,
    votes: 0,
    added: false,
    reason: "",
    ...over,
  };
}

/** A vote that runs; its second emoji's member had their data deleted. */
export function vote(over: Partial<Vote> = {}): Vote {
  return {
    id: 4,
    state: "running",
    url: "https://discord.com/channels/1/2/3",
    endsAt: "2026-12-24T10:00:00Z",
    problem: "",
    winners: 0,
    adding: false,
    deletePoll: false,
    pollDeleted: false,
    candidates: [
      voteCandidate(),
      {
        id: 5,
        name: "pinkjam",
        animated: true,
        hash: "9b".repeat(32),
        votes: 0,
        added: false,
        reason: "",
      },
    ],
    ...over,
  };
}

/** A vote that is over: foxhug has 5 votes, pinkjam 2 and is on the server. */
export function lastVote(over: Partial<Vote> = {}): Vote {
  return vote({
    id: 2,
    state: "over",
    candidates: [
      voteCandidate({ votes: 5 }),
      voteCandidate({ id: 5, name: "pinkjam", animated: true, votes: 2, added: true }),
    ],
    ...over,
  });
}

export const emojiSection: Section = { name: "emoji", title: "Emoji", cap: "dashboard.use" };

/** Role IDs of the roles picker. */
export const roleIds = {
  mods: "1215000000000000501",
  booster: "1215000000000000502",
  twitch: "1215000000000000503",
  gone: "1215000000000000504",
} as const;

/** GET /emoji/roles: two the picker offers, a subscription role an emoji may only keep. */
export function roles(over: Partial<Roles> = {}): Roles {
  return {
    roles: [
      { id: roleIds.mods, name: "Mods", color: 0x3498db, position: 3 },
      { id: roleIds.booster, name: "Server Booster", color: 0xf47fff, position: 2 },
    ],
    fixed: [{ id: roleIds.twitch, name: "Twitch Subscriber", color: 0, position: 1 }],
    ...over,
  };
}

/** A server whose emoji the viewer may manage: one restricted to a kept and a lost role. */
export function managedList(over: Partial<List> = {}): List {
  return list({
    canManage: true,
    emoji: [
      emoji({ id: emojiIds.dance, name: "dance", animated: true }),
      emoji({ id: emojiIds.lost, name: "lost", roles: [roleIds.twitch, roleIds.gone] }),
      emoji({ id: emojiIds.sub, name: "sub_hype", managed: true }),
      emoji(),
    ],
    ...over,
  });
}
