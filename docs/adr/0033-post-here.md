# 0033. Post here

- Status: Accepted
- Date: 2026-12-23
- Deciders: the maintainer

The maintainer decided what members and admins see (Decision 1, 2 and the refusals of 5).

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
   press, and the bot may write here, the bot also embeds and files the answer has (`Can't post here.`); that everyone may
   still see it, for an answer about a tag; the cooldown (`Too soon. Try again <time>.`). A refusal is private and leaves the
   button usable. Then the button turns to a disabled *Posted*, which is the interaction's answer, and the bot sends its
   message. If that fails, the button is back.
   - **A locked thread** takes Manage Threads from both. An archived one opens for any message, so it takes nothing more.
   - **A tag** is looked up again: its ID is in the button of `/tag` and `/tags info`, and the tags are in memory. One with
     allowed roles by now gets `Not allowed.`, a deleted one `Expired.`: the bot doesn't publish what it no longer shows.
   - **An expired file**: Discord's links to an answer's files end some time after it was shown. The press then says
     `Expired.` and the button stays disabled.
   - **A post with an unknown outcome** may be pressed again after the cooldown. Both carry the same enforced nonce, so
     Discord posts it once within its window of a few minutes.
6. **One cooldown for all posts of the shared package**: one per 3 seconds in a channel (a thread is its own) and one per
   15 seconds by a member, Public answers and presses together. Only a post starts them, a refused press starts neither. In
   memory, at most 2,000 entries; full, an answer stays private. A post that certainly didn't happen gives its place back.
   The answer of `/tag` is under the tags' own cooldown too, so the button is no way around it. Issue references keep
   their own limit.
   30 seconds for both, `levels`' old limit, was tried first: with ten asks a minute in a channel, 83 % of Public answers would
   have come privately, against 33 % now. An admin who wants a quieter channel sets Private.
7. **Off the event path** ([ADR 0014](0014-action-queue.md) §1): commands and presses are interactions, each on its own
   goroutine under a time limit; a post takes at most 15 seconds.

### Why this holds with all four on Public

A member gets at most four posts a minute over all commands, a channel at most twenty, and that only while five or more
members keep asking; neither depends on how many members the server has. Everyone else gets their answer at once, privately.
The cooldown holds two entries a post, for 3 and 15 seconds: 2,000 are enough for some 100 posts a second in the
whole server.

## Consequences

- The options `public` and `show` are gone, and with them `levels`' and `extlookup`'s limits. `github` keeps its channel limit
  for references alone. `/issue search` may be posted in any channel the member can write in.
- A channel gets posts more often than before (every 3 seconds instead of 30 or 10), a member's own are 15 seconds apart.
- `/tag` doesn't post in a locked thread for a member who can't write there either: the check is shared.
- `extlookup` and `levels` now need the permissions to post with embeds and files. The bot's set as a whole is unchanged.
- This changes ADR 0010 and 0011 (`show`), 0015 §8 and §9 (`public`) and 0017 §2 (`extlookup` has a settings group).
- A new command that answers a member uses the same package.
