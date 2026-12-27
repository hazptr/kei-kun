# Emoji

Package `internal/emoji` ([ADR 0022](adr/0022-emoji.md)). Staff add emoji to the server without
going through Discord's settings: a custom emoji seen in a message or pasted, its link on Discord's
CDN, an emote from 7TV (searched or linked) or BetterTTV (linked), or an image file. Every way runs the same checks, writes the same mod-log line and leaves the
same reason in Discord's audit log. Staff also rename and delete the server's emoji and restrict
them to roles ([Managing](#managing)). The module is Off by default and has no Shadow mode
([configuration.md](configuration.md#modules)). Members can suggest emoji to staff
([Suggestions](#suggestions)), who can put them to a vote ([Votes](#votes)). The bot counts how often each emoji is
used ([Uses](#uses)).

## Adding

All answers are ephemeral and ping nobody; everything needs `emoji.add` ([access](#access)).

- **`/emoji add emoji:<text> [name]`**: up to 10 custom emoji (`<:name:id>`, `<a:name:id>`, the way
  Discord writes them in a message; copy a message's text to get them) or one link: to a custom
  emoji on Discord's CDN (`https://cdn.discordapp.com/emojis/<id>.webp`, `.png`, `.gif`; also
  `media.discordapp.net`), to a 7TV emote (`https://7tv.app/emotes/<id>`,
  `https://cdn.7tv.app/emote/<id>/<file>`) or to a BTTV emote (`https://betterttv.com/emotes/<id>`,
  `https://cdn.betterttv.net/emote/<id>/<1x|2x|3x>[.webp|.png|.gif]`). Each emoji keeps its own
  name; `name` renames it and is allowed only with one emoji. A Discord link that carries the emoji's
  name (`?name=`, masked or bare, as modified clients send emoji the account can't use) counts as a
  custom emoji. Any other Discord link and a BTTV link have no name: `name` is required; a 7TV emote's default is its 7TV name. The answer comes after the
  adds, one line per emoji when there are several.
- **`/emoji 7tv emote:<text> [name]`**: searches 7TV as you type (25 choices, `name · animated`);
  with nothing typed, the choices are 7TV's hot list of the week ([below](#7tv)). A choice, or
  text that isn't one (searched, its first result taken; blank text: `No results.`), answers with a preview: the
  image an add would take, its size and slot kind, and an **Add** button that adds it under the
  name (the emote's own by default). The button works after a restart: the emote's ID and the name
  ride in it.
- **`/emoji upload file:<attachment> name:<text>`**: a PNG, JPEG, GIF, WebP or AVIF file of at most
  256 KiB. A larger file is refused at once, before anything is downloaded.
- **Add emoji** (right-click a message → Apps): the custom emoji in the message and in a forwarded
  message's text, also those sent as links to Discord's CDN (one whose link has no name is offered
  as `emoji_<id>`), not stickers or reactions. None: `No custom emoji.` One: a form with its name to
  edit. Several (at most 25 offered): a form to pick up to 10, added under their own names. The
  form works after a restart: everything it needs rides in it.
- **The dashboard's Emoji page** ([below](#dashboard)).

Names are 2–32 letters, digits or `_`; a default name drops every other character. A name already
in use on the server, in any case, is refused (`Name in use: <emoji>.`), so a repeated add never
makes a duplicate.

### Formats, sizes and slots

No image is converted. A custom emoji is downloaded from Discord's CDN as WebP at 128 px, then 96
and 64 when a size is over 256 KiB (Discord resizes on request); a 7TV emote's largest file listed
at most 256 KiB (by size, 128 px at most, then WebP, AVIF, GIF for an animated emote and WebP, PNG,
AVIF for a still one; a file listed larger is never downloaded, and an animated emote's still
`_static` files are never used); a BTTV emote's `3x`, `2x`, `1x` WebP, then its `3x` as uploaded
(BTTV lists no sizes, so each is tried in turn); at most 4 downloads per add. A file is taken as
sent. The bytes
decide the format (PNG, JPEG, GIF, WebP or AVIF; anything else `Not a PNG, JPEG, GIF, WebP or AVIF
image.`, whatever its name or type said) and the slot: animated for a GIF, a WebP with an animation
chunk and an AVIF image sequence, static otherwise. An emoji's `a` prefix only picks which image is
downloaded.

Each server has 50 static and 50 animated slots, 100 / 150 / 250 at boost levels 1–3, at least 200
with Discord's `MORE_EMOJI` feature. The bot's count is an estimate; Discord's own refusal is the
final word (`No free static slots.`, `No free animated slots.`). Emoji from integrations (Twitch
subscriber emoji) take no slot.

### What happens on an add

1. The source (7TV, BTTV: [settings](#settings-and-modes)), the name and the rate-limit pause below
   are checked. A 7TV emote is read from 7TV every time, whichever way the add came (a typed
   link, an autocomplete choice, the Add button, the dashboard): one deleted, private or NSFW is
   refused `Not available.`, and its files and kind come from the read, never from the request.
   With the server's emoji read in the last minute, a name in use or a full kind is refused here,
   before any download.
2. The image is downloaded, within 15 s in all, from the source's CDN only. At most 3 adds run at
   once, each holding its image; a fourth is refused `Busy.` before it downloads anything.
3. One add at a time: the server's emoji are read again, the name and the free slot checked, and the
   emoji created, with the reason `<user> (<id>) via <command|dashboard>: <source> <ref>` in
   Discord's audit log. This step takes at most 20 s.
4. The mod log gets `Emoji added: <emoji> name · <source> · by <@user>`, with `(Dashboard)` for a
   dashboard add; the dashboard's audit trail gets `emoji <name>: add (<source>)`.

Several emoji in one command are added one after another. Each needs up to 75 s at worst, so one
starts only while the command has that much of its 5 minutes left; the rest answer
`Out of time.`.

### Refusals

| Answer | Why |
|---|---|
| `Name: 2–32 letters, digits or _.` | The name given, or the default, isn't valid (a link needs a name). |
| `Name in use: <emoji>.` | The server has an emoji of that name. |
| `No free static slots.`, `No free animated slots.` | The kind the image needs is full. |
| `Over 256 KiB.` | Every size of the emoji, or the file, is over Discord's limit. |
| `Not a PNG, JPEG, GIF, WebP or AVIF image.` | The bytes aren't an image Discord takes. |
| `Image refused.` | Discord refused the image. |
| `Image not found.` | The emoji or file is gone from Discord's CDN, or the emote from its CDN. |
| `Download failed.` | Discord's CDN didn't answer. |
| `Not available.` | 7TV doesn't serve the emote: deleted, private, NSFW or unknown. |
| `7TV unavailable.`, `BTTV unavailable.` | The source didn't answer, or 7TV is [backing off](#7tv). |
| `7TV search busy.` | 7TV searches are paused to stay within 7TV's limit ([below](#7tv)). |
| `No results.` | The 7TV search found nothing. |
| `Off.` | The source is switched off. |
| `Missing permission: Create Expressions.` | The bot lacks Create Expressions. |
| `Rate limited until <time>.` | Discord rate-limited an emoji write (below). |
| `Busy.` | Three adds are running, or the add waited 40 s for the lock; try again in a moment. |
| `Discord unavailable.` | Reading the server's emoji failed; after a write without a clear answer, it may have been done. |
| `Not added.` | The create failed and Discord shows no new emoji, or an earlier emoji of the same command was rate-limited. |
| `Out of time.` | No time was left in the command or request for this emoji. |
| `Nothing to add.`, `Not an emoji or emoji link: "…"`, `One link at a time.`, `Over 10 emoji.`, `A name only with one emoji.` | The text or form didn't name emoji the bot takes. |

### Rate limits

Discord limits emoji writes per server, beyond what its rate-limit headers announce. The bot never
waits on or retries a `429` while it holds the write step: its emoji calls go through a REST client
that hands the first `429` back. The `Retry-After` (at least 5 s, at most an hour) then pauses
every emoji write, add, rename, roles change and delete alike (Discord's emoji limits are per
server and undocumented, so one pause is the safe reading), each refused at once with the time the
pause ends, before any download; a command with several emoji stops at the first `429` and answers
the rest `Not added.` (a batch of deletes: `Not deleted.`). A rename, roles change or delete waits up
to 20 s for a rate limit Discord announced (10 per 20 s each, measured); a call the bot's own rate
limiter can't send within its time pauses writes for 30 s, unless it was cut by the command's or
request's own time (`Out of time.`). A command or request already over when its add would
run, or ending while the server's emoji are read, is answered `Out of time.`. The pause is in
health (*Changes paused until*) and on the Emoji page.

### 7TV

The bot uses 7TV's public GraphQL API (`https://7tv.io/v4/gql`), with no account: a search sorted by
all-time popularity with 7TV's NSFW filter (NSFW, private and deleted results are left out again
by the bot), and one emote read by ID per add. An empty search is the **hot list** of a period,
sorted as 7TV ranks it: `day` (trending today, `TRENDING_DAILY`), `week` (trending this week,
`TRENDING_WEEKLY`, the default), `month` (trending this month, `TRENDING_MONTHLY`) or `all` (most
added of all time, `TOP_ALL_TIME`). A hot search is a search: same filter, budget, pause and
backoff. Answers are JSON, gzip allowed, at most 1 MiB
decompressed; 5 s per request (autocomplete waits at most 1.5 s, the search running on to fill
the cache).

- **Cache**: each search page is kept 10 minutes, a hot list page at most an hour; 256 pages at
  most in all (least recently used out, so a hot page can go sooner); identical searches running
  at once share one request. Nothing is fetched ahead: the first look at a page pays its search.
- **Budget**: 7TV allows 100 searches a minute per address and reports what is left in each
  answer (`x-ratelimit-search-remaining`, `-reset`). At 10 left or fewer the bot stops searching
  until the reset: autocomplete offers nothing new, the dashboard answers `503` `source_busy`, the
  cache still answers. 7TV's own refusal (`RATE_LIMIT_EXCEEDED`, an HTTP 200 GraphQL error
  carrying the same counters) pauses searching the same way. Emote reads and downloads don't
  count against it; the same refusal on an emote read fails that read (`7TV unavailable.`) and
  pauses nothing.
- **Backoff**: a `429` (its `Retry-After` when longer), a `5xx`, a timeout or a failed connection
  stops every 7TV request for 30 s, doubling to 10 minutes while failures go on; the next answer
  clears it. Requests already sent that fail while it runs don't double it, only stretch it to
  their own `Retry-After`. During it 7TV searches, links and adds answer `7TV unavailable.` at once; Discord
  emoji, BTTV links and uploads still work.

BTTV's API needs a signed-in BTTV account, so the bot takes BTTV links only. BTTV's CDN failing
answers `BTTV unavailable.` for that add, with no backoff.

### A create that may have landed

When the create fails without a clear answer (a server error, a timeout, the network), the bot
reads the server's emoji once more, even if the command or request is already gone: a new emoji of
the name created by the bot is the result; otherwise `Not added.`, or `Discord unavailable.` when that read fails too (a `429` on it pauses
adds like any other). A restart in the middle loses the
add's answer, mod-log line and audit row; Discord's audit log still has the create with its reason,
and a retry finds the name in use.

## Managing

Holders of `emoji.manage` rename emoji, restrict them to roles and delete them, one at a time or
up to 25 at once on the dashboard. Emoji of an integration (Twitch subscriber emoji) are refused
`Managed by an integration.`. Stickers and application emoji aren't covered.

- **`/emoji-manage rename emoji:<emoji> name:<text>`**: renames the emoji. `emoji` autocompletes
  the server's emoji (names starting with the text first, then names holding it; 25 choices,
  `name · animated`); a typed value that isn't a choice is taken as a name in any case. Two emoji
  whose names differ only in case answer `Several emoji named <name>: pick one from the list.`. The
  answer is `Renamed to <emoji>.`.
- **`/emoji-manage delete emoji:<emoji>`**: answers `Delete <emoji> name? This can't be undone.`
  with a **Delete** button; the press deletes it and answers `Deleted <name>.`. Only the emoji's ID
  rides in the button, so it works after a restart. An emoji still used in messages is deleted
  anyway; they show `:name:` from then on.
- **The dashboard** ([below](#dashboard)): rename, roles, delete, several deletes.

`/emoji-manage` is a command of its own so that Discord's picker can show it only to members with
Manage Expressions while `/emoji` stays visible to those with Create Expressions.

### What happens on a change

1. The new name is checked (2–32 letters, digits or `_`), and the rate-limit pause. One management
   operation runs at a time (a rename, a roles change, or one request's batch of deletes); a second
   is refused `Busy.`. Adds have their own 3 slots and aren't held up by it.
2. With the add's lock (waiting at most 40 s, else `Busy.`; never past what the command or request
   has left, else `Out of time.`): the bot's own Manage Expressions from the cache (missing:
   `Missing permission: Manage Expressions.`, no call), the server's emoji (the last read when under
   a minute old, else read again; always read again for a rename or a roles change from the
   dashboard, which is refused when the emoji no longer has what the page showed), the emoji by its ID (`Emoji not found.`), not an integration's. A
   rename to a name another emoji uses in any case is refused `Name in use: <emoji>.`; to the same
   name exactly (a case-only rename is sent), `Unchanged.` with no call. A roles change to the same
   set is `Unchanged.` with no call.
3. One `PATCH` or `DELETE` on Discord, with the reason `<user> (<id>) via <command|dashboard>: rename
   <old> → <new>` (or `roles`, or `delete`) in Discord's audit log. Discord's own answers: an emoji
   already gone is a done delete (no mod-log line) and `Emoji not found.` for a rename or a roles
   change; a missing permission `Missing permission: Manage Expressions.`; an invalid name `Name:
   2–32 letters, digits or _.`; a role set Discord refuses `Roles refused.`. An answer that leaves it
   unclear (a server error, a timeout, the network) is settled by reading the server's emoji once
   more, even after the command or request is gone: done when the emoji shows the change (gone, for
   a delete), else `Not changed.`, or `Discord unavailable.` when that read fails too. The step takes at most 20 s.
4. The mod log gets one line per change, pinging nobody, with ` (Dashboard)` for a dashboard change:
   `Emoji renamed: <emoji> old → new · by <@user>`, `Emoji roles: <emoji> · @a, @b · by <@user>`
   (`everyone` when cleared), `Emoji deleted: name (id) · by <@user>`. The dashboard's audit trail
   gets `emoji <name>: rename (<old>)`, `emoji <name>: roles`, and for a delete request `emoji
   delete: <names deleted> (<n> of <m>)`, with no summary when nothing was deleted.

A restart in the middle loses the change's answer, mod-log line and audit summary; Discord's audit
log still has it with its reason.

### Roles

An emoji restricted to roles can be used only by members with one of them; none is everyone.

- Roles the emoji already holds are kept whatever they are, a subscription role or a role the bot
  can't see included.
- A role added must be one the bot sees, and not `@everyone`, a role an integration manages
  (Twitch, server subscriptions), or a bot's role. The **Server Booster** role is allowed.
- At most 25 roles, or as many as the emoji already has when that is more. Discord refuses an emoji
  mixing a subscription role with other roles (`Roles refused.`).

### Several deletes

The dashboard deletes up to 25 emoji per request, one after another, under one management
operation; each is its own change. A batch from a server read in the last minute sends only the
deletes. Discord lets the bot delete 10 emoji per 20 s, so a batch waits for that limit to reset
(25 deletes take about 40 s); meanwhile an add waits for the delete in flight, then goes first.
Each emoji's wait is cut so the request answers within its 90 s: once no room is left, that emoji
and the rest answer `Out of time.` without waiting. The first `429` stops the batch: that emoji
answers `Rate limited by Discord.`, the rest `Not deleted.`. The answer lists each emoji's result, and the
page keeps the failed ones selected.

## Suggestions

While a *Vote channel* is set ([settings](#settings-and-modes)), everyone can suggest an emoji:

- **`/suggest-emoji emoji:<text> file:<attachment> name:<text>`**: one of `emoji` (one custom emoji or
  one link, as `/emoji add` takes them) and `file`. `name` is needed for a file and for a link without
  a name of its own; else it is the emoji's. The answer is ephemeral.

The image passes [the checks of an add](#what-happens-on-an-add), but for the free slots and the
rate-limit pause, and is kept as it was downloaded, 256 KiB at most.

| Answer | When |
|---|---|
| `<name> suggested.`, with the image | Staff can see it now. |
| `<name> suggested. It replaces your last one.` | The member had one waiting: each has one at a time, besides one in a vote. |
| `Already suggested.` | The same image waits already, or is in a [vote](#votes) that isn't over, whoever suggested it. The member's own under another name replaces it. |
| `Too many suggestions. Try again later.` | 100 are waiting. Replacing one's own still works. |
| `One suggestion a minute.` | The member's last try is under a minute old. What is refused before any download (`Off.`, a bad name, a large file) is no try. |
| `Busy.` | Another suggestion is being worked on, or its answer sent: one at a time, apart from the adds. That is no try either. |
| `Over 512 px.` | A side of the image is longer. 7TV's, BetterTTV's and Discord's are smaller; a file may not be. |
| `Off.` | No vote channel is set, or the source is switched off. |
| `One of emoji and file.`, `One emoji at a time.` | Both options or none; several emoji. |
| an add's [refusals](#refusals) | `Name in use: <emoji>.`, `Over 256 KiB.`, `Image not found.` and the rest, as the add would. The server's emoji are read at most once a minute for it. |

A suggestion waits until staff decline it or start a vote on it, 30 days at most (a job deletes older ones each hour while the
module runs). It outlives restarts, the module being Off, and its member leaving or being banned. An
emoji of the same name added meanwhile changes nothing. [Delete data](dashboard.md#delete-data) deletes
the member's.

Staff see the suggestions on the **Vote** tab ([below](#dashboard)). Clearing the vote channel takes no new ones; those
waiting stay.

## Votes

On the **Vote** tab staff pick 1 to 10 of the waiting suggestions and how long the vote runs (1, 3 or 7 days), and press **Start
vote**. **Add winners** is how many of the first the bot [adds by itself](#at-the-end-of-a-vote) at the end: *None*, or 1 (the
default) to as many as are picked. **Delete poll** (off by default) deletes the poll after that. Both are kept with the vote. The bot posts a Discord poll in the vote channel: `Which emoji should we add?`, one answer per suggestion with its image
and name, several of which a member may pick. It pings nobody. One vote runs at a time.

The images are shown as emoji of the bot's own application, named `vote_…`, so a vote takes none of the server's slots. They go
with the vote. The bot deletes only those it uploaded for a vote; the application's other emoji stay, whatever their names.

- **Stop** ends the poll now. Its votes are counted as at its end.
- **The result** is read by a job at the vote's end, and when staff open the tab, at most every 15 seconds. Discord counts a poll once
  more after its end, and only that final count is stored and shown, most votes first: the tab says `Counting votes` until then,
  and looks every 2 seconds.
- **Add** adds an emoji of the result to the server with the stored image, as [any add](#what-happens-on-an-add) (source `vote`
  in the mod log). The name is checked again; when an add is refused, another name can be typed. An emoji added shows `Added`.
- **The poll or its channel deleted** before the final count is stored: the vote is gone and its suggestions wait again, for another
  30 days. The bot sees it when the tab is opened, or at the vote's end. After that the result stays, whoever deletes the poll.
- A vote, its suggestions and its images are deleted 30 days after its end. The tab shows the last vote that is over.

### At the end of a vote

By time or by **Stop**, a job reads the final count, adds the winners, then deletes the poll. Each step is stored before the
next, so a restart goes on where the last run ended. Nobody is pinged and nothing is posted in the vote channel.

- **Who wins**: the first *Add winners* by votes. An emoji without votes doesn't. Of those tied over the last places none is added:
  they show `Tied.`, and staff decide.
- **The add** is [the same as staff's](#what-happens-on-an-add), under the suggestion's name. The mod log gets `Emoji added:
  <emoji> name · by vote`, Discord's audit log the reason `Added by vote: <name>`, and the tab says `Added`.
- **Staff's adds come on top.** A winner they add from the result meanwhile isn't added again; any other takes no winner's place.
- **Refused** (no free slot, the name in use, the image or a permission): the emoji stays on the tab with the reason and **Add**. The next
  one doesn't take its place, and it isn't tried again, also when a slot frees up later.
- **Rate limits, outages and unclear answers** are tried again, after a minute at least, for a day after the vote's end. Then the
  rest shows `Vote ended over a day ago.` and is left to staff. Before each add the bot looks
  for an emoji of the winner's name that it made itself since the vote's end (a minute's difference between the clocks allowed). One that is there counts
  as the winner, so an add with an unclear answer or cut off by a restart isn't made twice. The mod log may then have its line twice.
- **The poll deleted by somebody** after the count changes nothing: the winners are added all the same.
- **Delete poll**: the poll goes once the winners are added, refused or left to staff. The tab shows the result, the images and **Add**
  without it for the 30 days, with `Poll deleted` in place of the link. A poll whose final count isn't stored is never
  deleted. A failed delete is tried again until the vote is deleted; a poll that is gone is done. Discord's own message with the result stays in the channel.
- The waits between two tries grow with the time since the end, from 2 seconds to an hour.
- **The bot stopped or the module Off** at the end: all of this happens when it is back On. If that is over a day after the vote's end,
  the count is still read and the poll still deleted, but nothing is added.
- A vote started before the bot had this adds nothing and keeps its poll.
- From the [command line](cli.md): `kei-kun emoji votes --ids 7,9 --days 3 --winners 2 --delete-poll`. Without `--winners` one is added, without `--delete-poll` the poll stays.

A member whose suggestion is in a vote can suggest another. A suggestion in a vote can't be declined. [Delete
data](dashboard.md#delete-data) deletes a member's suggestions that wait or whose vote is over; one in a vote that isn't over loses
the member, and goes with the vote. The job deletes its image from the bot's application within the hour.

A start that fails leaves nothing: the suggestions wait again and the images are deleted. When Discord doesn't say whether it
posted the poll, or the bot stops in the middle, the bot looks for the poll in the channel: if it is there the vote runs. While
that is open the tab says `Starting`. A job settles it at once, once the bot is connected after a restart, and again after an error.

| Answer | Why |
|---|---|
| `No vote channel.`, `Vote channel not found.` | The setting is empty, or names a channel that is gone. |
| `Missing: Create Polls.` (and others), `Missing permissions in the vote channel.` | What the bot lacks in the vote channel; the second when only Discord's refusal says so. |
| `Another vote isn't over.` | One runs or is counted. |
| `Two emoji are named <name>.` | Two of those picked have one name, in any case: nobody could tell the poll's answers apart. Decline one, or put it in another vote. |
| `A picked suggestion is gone.` | It was declined or replaced meanwhile. |
| `<name>: Image refused.` | Discord refused an image for the poll. |
| `Refused by Discord.` | Discord refused the poll. |
| `Rate limited by Discord.`, `Discord unavailable.`, `Busy.` | Try again later. `Busy.`: someone else starts, stops or adds, or a start is being settled. |
| `The poll was deleted.` | On Stop. |
| `Already added.` | On Add: another staff member was faster. |

## Uses

The Emoji page shows how often members used each of the server's emoji in the last 30 days, today included (in UTC), so
that staff see which ones nobody would miss: sort by *Least used*, then **Select** and **Delete**.

- A use is the emoji in a member's own message or reaction. A member's uses of an emoji on one day count **once**, however many
  there are and wherever: a spammer can't push an emoji up.
- What doesn't count: bots, webhooks and Discord's own messages; messages [anti-spam](antispam.md) acted on; what an edit adds;
  other servers' emoji, standard emoji, stickers and links to an emoji's image. Taking a reaction back or deleting a message
  takes no use back.
- Every channel the bot sees counts, private and NSFW ones too. An emoji restricted to roles counts as any other: what few may use
  is used less.
- **Only sums are stored**: emoji, day, uses (`emoji_use`), for 30 days. Who used an emoji is in memory only, until the
  day ends. So a restart counts a member's uses of that day a second time, and there is nothing for *Delete data* to delete.
- The sums are saved once a minute and at shutdown; a crash loses that minute. A failed save is tried again with the next one.
- At most 200,000 pairs of a member and an emoji are held a day. More aren't counted until the next day, and
  [health](#health) says so.
- While staff select or rename emoji, new numbers don't move them; they are sorted again after that, or by another **Sort**.
- A renamed emoji keeps its uses. A deleted one's go with their days.
- In the first 30 days the page says since when it counts. Days the module was Off have no uses, which the page doesn't say.

### Most used

**`/emojis`**, for everyone, lists the 15 most used emoji with their uses, and in the first 30 days since when they are counted.
Only the member sees the answer, with [*Post here*](commands.md#post-here).

- An emoji restricted to roles isn't listed, nor one Discord has disabled since the server lost boosts: not everyone, or nobody, can use it.
- Without any use: `No emoji used yet.`

## Dashboard

Section "Emoji" (`emoji`), viewed under `dashboard.use`:

- the header `Static: 37/50 · Animated: 12/50`, and a notice while emoji writes are rate-limited,
  with when the pause ends;
- the server's emoji as a grid (from Discord's CDN), with who added each when Discord says, its [uses](#uses), and *New* for
  one made in the last 30 days, which had less time to be used; **Sort** by *Name* (the default), *Most used* or *Least used*;
- a notice while 7TV is backing off, with when it ends;
- for holders of `emoji.add`, **Add** with three tabs: **Search** (7TV, while it is on: a query,
  24 results a page with previews, size and kind, one picked to name and add; an emote over
  256 KiB can't be picked; with no query, on open or an empty one submitted, **Hot on 7TV** with
  a period selector, *Today*, *This week* (the default), *This month*, *All time*, above the same
  grid), **Paste** (emoji or links, read into rows with an editable name each
  and **Add** per row) and **Upload** (a file, a name, a preview). Without `emoji.add` the page has
  no Add;
- for holders of `emoji.manage`, a menu on each emoji (on a phone, the emoji's own tap target):
  **Rename** (edits the name in place; Enter saves, Escape cancels), **Roles** (a sheet with the
  role picker; the roles the emoji holds stay checked, a role the bot can't see shown by its ID),
  **Open image** (the emoji's image on Discord's CDN at 128 px, animated when it is, in a new tab)
  and **Delete** (asks first: `Delete <name>? This can't be undone.`). An emoji restricted to roles
  shows `Roles: <n>`; an integration's emoji has no menu. **Select** turns the grid into
  checkboxes, with a bar (`<n> selected`, **Delete**, **Cancel**; at most 25) that sticks to the
  bottom on a phone; the results come back per emoji, failures listed. Without `emoji.manage` the
  grid is as above;
- the tab **Vote**, for holders of `emoji.add`: the [vote](#votes) that runs with its emoji, its end, what it does then (`Adds winners: 2 · Deletes poll`), the way to the poll and
  **Stop** (asks first); the last vote's result with **Add**, and what [the vote added](#at-the-end-of-a-vote) or why not; and the [suggestions](#suggestions), oldest first, each with
  its image, its name, its member, static or animated, and **Decline**, which deletes it and tells
  nobody. Those selected by their checkboxes, or by **Select all**, are declined together (asks first). While no vote
  runs, **Runs for**, **Add winners**, **Delete poll** and **Start vote** are below, for 1 to 10 selected. Without a vote
  channel: `No vote channel`, with the way to the setting.

Previews of 7TV and BTTV emotes come through the bot (`/preview`), so the page's
Content-Security-Policy keeps Discord's CDN as its only outside image host.

| Route | Capability | What |
|---|---|---|
| `GET /api/m/emoji/emoji` | `dashboard.use` | The server's emoji (ID, name, animated, available, managed, creator, roles, `createdAt`), `uses` by emoji ID over the last 30 days (none used: absent; up to a minute old) and `countedSince`, the first day counted, while that is less than 30 days ago, the slots used and their maximum per kind, the pause's end, whether the viewer may add (`canAdd`) and manage (`canManage`). Read from Discord at most once a minute, and not at all while adds are paused; a failed read, or the pause, with an older list answers the older list; the pause without one is `503` `paused` with `data` `{"pausedUntil"}` (apart from the viewer's own `429` `rate_limited`). |
| `POST /api/m/emoji/emoji/resolve` | `emoji.add` | `{text}` → the emoji `/emoji add` would see (`source`, `ref`, ID, animated, default name, preview URL). A 7TV link costs its emote read (its name and kind; one 7TV doesn't serve is refused); nothing is downloaded. |
| `POST /api/m/emoji/emoji` | `emoji.add` | `{source, ref, name}`: `source` `discord` (`ref` from resolve), `7tv` (`ref` the emote's ID) or `bttv` (`ref` the emote's ID; `name` required); `name` empty for the default → `201` `{emoji}`. Timeout 90 s. |
| `GET /api/m/emoji/emoji/search?q=&page=&period=` | `emoji.add` | 7TV results, 24 a page (pages 1–100): ID, name, animated, the pixel size and bytes of the file an add would take, whether it fits, the preview path. With `q` empty or blank, the [hot list](#7tv) of `period` (`day`, `week`, `month`, `all`; absent: `week`); a `period` with a non-blank `q`, or an unknown one, is `400` `bad_request`. `409` `source_off` while 7TV is off, `503` `source_busy` while searches are paused, `503` `source_unavailable` while 7TV fails. |
| `GET /api/m/emoji/emoji/preview/{source}/{id}` | `emoji.add` | A 7TV (`7tv`) or BTTV (`bttv`) emote's `1x` image through the bot (7TV: AVIF, else WebP; BTTV: WebP, else as uploaded), at most 64 KiB, served with the type its bytes say, `nosniff` and `Cache-Control: private, max-age=86400`. Counted as a file, not a read. Only for an emote the section listed (a search or hot list result) or resolved (a pasted link) in the last 10 minutes, at most 2048 remembered; `404` for any other, an ID of the wrong form, a source switched off or no image within the cap (a rendition missing, refused or too large passes to the next). |
| `POST /api/m/emoji/emoji/upload` | `emoji.add` | Multipart `name` and `file` → `201` `{emoji}`. Body limit 300 KiB, timeout 90 s. The one route whose CSRF check takes `multipart/form-data` (`RawOpts.Multipart`); the origin and token checks apply as everywhere. |
| `GET /api/m/emoji/emoji/{id}` | `emoji.manage` | One emoji, as in the list; `404` `not_found` for one the server hasn't. |
| `PATCH /api/m/emoji/emoji/{id}` | `emoji.manage` | Exactly one of `{name, baseName}` or `{roles, baseRoles}` (`[]` for everyone; both, neither or no base: `400` `bad_request`), the base being the name or the roles the edit started from → `200` the emoji as `GET` answers it, also when nothing changed; `404` `not_found` (`Emoji not found.`), `409` `conflict` when the emoji has another name or other roles than the base, `409` `refused` with the message, `503` `paused` (`data` `{"pausedUntil"}`), `busy` or `discord_unavailable`. Timeout 90 s. |
| `POST /api/m/emoji/emoji/delete` | `emoji.manage` | `{ids}`: 1–25 distinct emoji IDs (else `400` `bad_request`) → `200` `{results: [{id, done, msg}]}` in the request's order; `503` `busy` while another management operation runs. Timeout 90 s. |
| `GET /api/m/emoji/emoji/roles` | `emoji.manage` | `roles`: the roles an emoji's roles may add ([above](#roles)), highest first; `fixed`: the other roles the bot sees but `@everyone`, which an emoji may hold and keep but not add. Under `emoji.manage`, since `settings.view` isn't implied. |
| `GET /api/m/emoji/suggestions` | `emoji.add` | The waiting suggestions, oldest first, at most 100: ID, name, animated, hash, member and time; `vote`, the one that isn't over (`state` `starting`, `running` or `counting`, the poll's URL, its end, `problem` why the poll can't be read, `winners` and `deletePoll` as started, its candidates), and `last`, the newest that is over (`state` `over`, `adding` while it may still add some, `pollDeleted`, candidates by votes, each with `added` and the `reason` why the vote didn't add it), each absent without one; `people` names the members; `open` is whether a vote channel is set. Reads the poll from Discord at most every 15 s. |
| `GET /api/m/emoji/suggestions/{id}/image/{hash}` | `emoji.add` | A suggestion's image, one in a vote too, served as the previews are; `404` `not_found` unless `hash` is the list's, the image's SHA-256. |
| `DELETE /api/m/emoji/suggestions/{id}` | `emoji.add` | Declines it → `200` `{id}`; `404` `not_found` once it is gone or its member replaced it: the new one has another ID. Audit trail: `emoji <name>: suggestion declined`. |
| `POST /api/m/emoji/suggestions/decline` | `emoji.add` | `{ids}`: 1–200 distinct (else `400` `bad_request`) → `200` `{ids}`, those declined; the others were gone or are in a vote. Audit trail: `emoji: <n> suggestions declined (<names>)`. |
| `POST /api/m/emoji/votes` | `emoji.add` | `{ids, days, winners, deletePoll}`: 1–10 distinct waiting suggestions; 1, 3 or 7; how many winners are added, 0 (also when absent) to as many as `ids`; whether the poll is deleted at the end (else `400` `bad_request`) → `200` with the vote; `409` `refused` with the message, `503` `busy` or `discord_unavailable`. Timeout 90 s. Audit trail: `emoji vote: start (<names>)`. |
| `POST /api/m/emoji/votes/{id}/stop` | `emoji.add` | Ends it → `200` `{id}`, also when it had ended; `404` `not_found` once its poll or the vote is gone; `503` `busy` or `discord_unavailable`. Audit trail: `emoji vote: stop`. |
| `POST /api/m/emoji/suggestions/{id}/add` | `emoji.add` | `{name}`, empty for the suggestion's: adds an emoji of a vote that is over → `200` `{emoji}`; `404` `not_found` for any other; the refusals of an add. Timeout 90 s. Audit trail: `emoji <name>: add (vote)`. |

Every value the page sends is checked again as if typed: `ref` is parsed like a form's value (a
7TV emote is read again), and the add runs every check above. Refusals are `409` `refused` with the message (rate limited:
`data` `{"pausedUntil": "<RFC 3339>"}`), `409` `source_off`, `503` `busy`, `503`
`discord_unavailable`, `503` `source_unavailable`; a malformed body
`400` `bad_request`, an upload past 300 KiB `413` `too_large`.

## Access

| Capability | Default | Discord permission | |
|---|---|---|---|
| `emoji.add` | Staff, and by hand | Create Expressions, required | |
| `emoji.manage` | Staff, and by hand | Manage Expressions, required | dangerous: a deleted emoji is gone with its image |

Every add (command, form, dashboard route) needs `emoji.add`, and with it the member's own Create
Expressions; every rename, roles change and delete (`/emoji-manage`, its **Delete** button, the
dashboard's edit, delete and roles routes) needs `emoji.manage`, and with it the member's own
Manage Expressions: a grant never lets a member make the bot do what Discord wouldn't let them do
by hand. Discord's picker shows `/emoji` and *Add emoji* only to members holding Create
Expressions, `/emoji-manage` only to those holding Manage Expressions. Discord lets a member with
Create Expressions edit the emoji they created; through the bot every emoji is the bot's creation,
so that isn't offered here. See [access.md](access.md).

`/suggest-emoji` and `/emojis` are for everyone; seeing and declining the suggestions, the votes and adding from one are `emoji.add`.

The bot needs **Create Expressions** and **Manage Expressions** (both in the invite); every rename,
roles change and delete needs Manage Expressions, the bot's own emoji included. In the vote channel it needs
**View Channel**, **Send Messages**, **Read Message History** and **Create Polls** (in the invite too; a server that has the bot
already grants Create Polls to its role). [*Post here*](commands.md#post-here) needs what it needs everywhere.

## Settings and modes

The mode is `off` (default) or `on`. There is no Shadow, since staff ask for every change. While Off there is no command
and no page, and no use is counted.

The `emoji` group switches 7TV and BTTV and names the vote channel ([configuration.md](configuration.md#emoji)). All apply at once. The module also reads `shared`, for the mod log
and the server's language; with either group invalid it is Down.

## Health

*Static* and *Animated* are the used and all slots of the last read, *Last listed* its time (absent
before the first); *Changes paused until* shows while the pause runs. Degraded, each with its next try:
`7TV can't be reached` while its backoff runs, and `7TV search paused: too many requests` once a search
pause has held over a minute. Also Degraded: `Too many emoji uses today to count them
all` past the [bound](#uses), until the day ends in UTC, and `Emoji uses not saved` once saving has failed for a minute. From 10 minutes after [a vote's end](#at-the-end-of-a-vote), each until its next try works: `Emoji vote not counted`,
`Emoji vote: winners not added` and `Emoji vote: poll not deleted`. A full server is a figure, not a problem. A missing Create or Manage
Expressions, or Create Polls, shows in the permissions row.

## Outbound requests

The module requests only `7tv.io` (`POST /v4/gql`), `cdn.7tv.app` (`/emote/<id>/<file>`),
`cdn.betterttv.net` (`/emote/<id>/<1x|2x|3x>[.ext]`), `cdn.discordapp.com` and
`media.discordapp.net` (the emoji and attachment paths), on port 443, through
`internal/outbound`: https only, no redirects, private and reserved addresses refused at resolve
and at the socket, at most 5 requests at once: 4 that adds, searches and previews share (previews at most 2 of them, so a page of previews never holds up a search), and that of the suggestion being worked on. Images:
10 s and 256 KiB each (previews 64 KiB), no encoded body. API answers: 5 s, gzip allowed, 1 MiB
decompressed.
