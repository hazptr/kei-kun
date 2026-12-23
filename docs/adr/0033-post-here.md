# 0033. Post here

- Status: Proposed
- Date: 2026-12-23
- Deciders: the maintainer

The maintainer decided what members and admins see (Decision 1, 2 and the refusals of 5). How it is built is proposed here.

## Context

`/rank`, `/leaderboard`, `/issue search` and `/ext` answered in the channel with an option (`public`, `show`) that had to be
set before the answer was seen, each with its own channel limit (30 s in `levels`, 10 s in `extlookup` and `github`) and its own
refusal. Other private answers couldn't be posted at all. Four features need the same button, checks and limit, and
features don't depend on each other ([ADR 0003](0003-module-architecture.md)).

A press may come minutes later or after a restart. It must post the answer that was shown, only for the member it was shown
to, and nothing private may be kept longer than the button works.

## Options

**Where the shown answer is between showing and the press**

1. **In memory**, by a key in the button: gone at a restart, and private text of up to 50,000 members to bound and expire.
2. **In the database**: survives a restart; stores private answers, their images included, and needs a trim.
3. **The query in the button, asked again at the press**: nothing stored, but posts a newer answer than the one shown, and a
   search text doesn't fit a custom ID (100 characters).
4. **In the message itself**: Discord sends the message a pressed button is on, whole, with every press: text, embeds,
   controls and links to its files. Nothing is stored by the bot; Discord drops the message when the member dismisses it.

**Who posts**: the interaction's follow-up needs no permission in the channel and shows as a reply to a message nobody
else can open; the bot's own message needs its permissions and stands alone.

## Decision

1. **Two kinds of answer.** Private: only the caller sees it, with *Post here* last in its last row of buttons. Public: posted
   at once, without the button. The four commands have a setting each, **Answers**, read at every command:
   `levels.rank_answers`, `levels.leaderboard_answers`, `github.search_answers`, `extlookup.answers` (a new group).
   Default Private.
   The other answers with the button are always private: the card from a leaderboard's *Member* menu, `/tags info`,
   `/tags list`, and `/tag` when it couldn't post. Never on a refusal, an empty answer, an error, a moderation or a staff
   answer, or a tag with allowed roles.
2. **Public falls back to private**, with the button and no error, while the member or the bot can't write in the channel
   or the cooldown runs.
3. **One shared package, `internal/posthere`**, no module of its own: `main` builds one `Service`, each feature gets it through
   `New` and registers its buttons under its own components (`Service.Poster`), so a feature that is Off or in Shadow has no
   button and a press of an old one says `Expired.`
4. **The message is the store** (option 4). The custom ID is `/<module>/<route>/<caller>/<embeds>`: the caller's ID in base 36
   and how many embeds the answer has, since Discord appends those it makes of links. The post is a copy of the text, those
   embeds, the files (downloaded from Discord's CDN, 4 MiB in all, two copies at a time) and the controls without *Post
   here*, under the line `Asked by <name>` in the server's language. It pings nobody.
   **The copy keeps the language it was shown in**, the caller's: translating it would mean making it anew.
   One exception: `/tags list` is made anew at the press, with only the tags everyone may use, in the server's language.
5. **A press checks, in this order**: the caller (`Not allowed.`); that the member, by the permissions Discord sends with the
   press, and the bot may write here, the bot also embeds and files the answer has (`Can't post here.`); the cooldown (`Too
   soon. Try again <time>.`). A refusal is private and leaves the button usable. Then the button turns to a disabled *Posted*, which
   is the interaction's answer, and the bot sends its message. If that fails, the button is back.
6. **One cooldown for all posts of the shared package**: one per 30 seconds in a channel (a thread is its own) and one per
   30 seconds by a member, Public answers and presses together. In memory, at most 2,000 entries; full, an answer stays
   private. A post that certainly didn't happen gives its place back. 30 seconds is `levels`' limit. The answer of `/tag` is
   under the tags' own cooldown too, so the button is no way around it. Issue references keep their own limit.
7. **Off the event path** ([ADR 0014](0014-action-queue.md) §1): commands and presses are interactions, each on its own
   goroutine under a time limit; a post takes at most 15 seconds.

### Why this holds with all four on Public

In a server of 50,000 members the bot writes at most two such posts a minute in a channel, whoever asks and whatever they
ask. Everyone else gets their answer at once, privately. The cooldown holds an entry for each post of the last 30 seconds
and two at most, so its size follows the channels in use, not the members.

## Consequences

- The options `public` and `show` are gone, and with them `levels`' and `extlookup`'s limits. `github` keeps its channel limit
  for references alone. `/issue search` may be posted in any channel the member can write in.
- `/issue search` and `/ext` may be posted every 30 seconds in a channel instead of 10.
- `extlookup` and `levels` now need the permissions to post with embeds and files. The bot's set as a whole is unchanged.
- This changes ADR 0010 and 0011 (`show`), 0015 §8 and §9 (`public`) and 0017 §2 (`extlookup` has a settings group).
- A new command that answers a member uses the same package.
