# 0022. Emoji: adding emoji from messages, links, 7TV and BTTV, members' suggestions and votes on them, and their uses

- Status: Accepted
- Date: 2026-12-21; §15 added 2026-12-26
- Deciders: the maintainer

## Context

Staff want to add emoji without the round trip through Discord's settings: one seen in a message, an image, or an emote from
7TV or BetterTTV (BTTV). They also want to rename, restrict and delete them from the same place.

What Discord and the sources give decides most of it:

- Discord takes PNG, JPEG, GIF, WebP and AVIF up to 256 KiB, and resizes its own emoji on request.
- Its emoji routes are limited per server in ways the rate-limit headers don't announce, and disgo waits out and retries a
  `429` by itself.
- 7TV has an anonymous API that lists the byte size of every file of an emote. It allows 100 searches a minute per address.
- BTTV's search needs a signed-in account. Its image files don't.

How it works for staff is in [emoji.md](../emoji.md).

## Options

- **Images over the limit**: transcoding. There is no maintained encoder in pure Go for animated WebP or AVIF, an external
  one breaks the single binary ([ADR 0001](0001-foundations.md)), and decoding untrusted images invites decompression bombs.
  Chosen: take a smaller file of the same emote. Every emote of a sample of 300 had one that fits.
- **Where the bot may fetch**: any `https` address would let everyone with the capability send the bot anywhere, for something
  an upload covers. Chosen: a fixed list of hosts.
- **The server's emoji and free slots**: the gateway intent for expressions changes the whole process for one staff feature,
  and a write needs a fresh read anyway. Chosen: read them over REST when needed.
- **Previews on the dashboard**: allowing two more image hosts makes staff's browsers contact third parties. Chosen: previews
  come through the bot, and Discord's CDN stays the only outside image host.
- **Message commands in core**: widening `Command.Create` to every command type costs each module a type assertion. Chosen: a
  second interface beside `Commander`.
- **BTTV search** with a token of the deployment: its lifetime is unknown. Chosen: BTTV links only.

## Decision

A feature module `emoji`, Off by default, with one core for adding and one for managing. Commands, forms and the dashboard
call the same core.

### 1. Message commands in core

`core.MessageCommander` declares message context-menu commands ([ADR 0003](0003-module-architecture.md) §1). Each names its
capability, and the host mounts it, gates it and recovers it as it does a slash command. `cmdsync` hides it from members
without the permission its capability requires ([ADR 0018](0018-access-control.md) §6).

A command's path carries no type, so a slash command and a message command may not have the same name, across modules too.
`Register` refuses the second.

### 3. The add core

**Everything a client sends is untrusted**: autocomplete values, button IDs, form values, the dashboard's fields. Every add
runs all checks, whichever surface it came from. A 7TV emote is read from 7TV again each time, so a forged button can't add
one that is deleted, private or NSFW.

An add has two halves:

- **Prepare** holds no lock. It checks the name and the pause, refuses early what the last read of the server's emoji already
  rules out, and downloads the image. The bytes decide the format and whether it takes an animated slot, never a flag from
  the client or a `Content-Type`.
- **Run** holds the module's one lock for the list, the create and, if needed, a second list. The name and the free slot are
  checked under it, so two adds can't both take the last slot or the same name.

**The bounds.** At most three adds run at once, because each holds its image; a fourth is refused before it downloads. Every
step has its own time limit, so one add ends within 75 s. A command with several emoji starts the next only while that much
time is left.

**No retries under the lock.** The module calls Discord through `restlimit.NoRetry`: it shares the process's buckets and the
global limit, but the first `429` comes back at once. That `429` **pauses every emoji write**, add or change, for the time
Discord names. The limits per server are undocumented, so one pause is the safe reading. While it runs, writes are refused
before any download and nobody waits.

**A create without a clear answer** is settled by one more read of the server's emoji, on a context of its own, so a caller
who has gone doesn't stop it. A new emoji of that name made by the bot is the result.

Nothing about an add is stored. After a restart in the middle of an add, Discord's audit log has the emoji with who added it, but the mod
log doesn't. A second try finds the name in use, so there is no duplicate.

### 4. Which file is taken

The largest that fits 256 KiB, up to 128 px, and at one size WebP first (animated: then AVIF, GIF; static: then PNG, AVIF).
An attachment is taken as sent. No image is decoded: the module reads headers only.

### 5. Settings

Group `emoji`: 7TV and BTTV, each on or off. A source that is off refuses its links too.

### 6. Commands

- Everything a button or form needs rides in its ID and values, so it works after a restart.
- An emoji sent as a link to Discord's CDN with its name, as modified clients send it, counts as a custom emoji. The name is
  input like any other.

### 7. The dashboard

The Emoji page has the same powers as the commands, and more where a slash command doesn't fit: search with previews, roles,
several deletes. Its write routes have a 90 s limit of their own, because an add can take longer than the 15 s of a normal
route.

**An edit carries what it started from** (the name or the roles). If the emoji has something else by then, the edit is refused
as a conflict, judged under the lock on a fresh read ([ADR 0029](0029-live-dashboard.md)). The commands show no older state,
so they send none.

### 8. Outbound HTTP

`internal/outbound` builds the client of the features that fetch from addresses others name: `https` only, no proxy, no
cookies, and every address checked at the socket, so no name can lead to a private address, unless the caller allows private
ones, as the extension index can. Each caller chooses its hosts, whether other ports than 443 are allowed, how redirects are
treated, and whether all addresses are resolved and checked before dialling. By default a redirect is refused. A cap on a
body counts decompressed bytes.

The emoji module reaches the 7TV API, the 7TV and BTTV CDNs and Discord's two CDN hosts, only at the paths it needs.

**7TV's budget.** Search results are cached for ten minutes, the hot lists for an hour, because they move over hours. Nothing
is fetched ahead. When ten searches or fewer are left, searching stops until the reset, so the bot never runs into the limit.
Reading one emote and downloading go on. Failures of the API pause every 7TV request for a growing time; a failed download
doesn't.

Without a query, the search shows what is hot this week. The list of the day is short and swings within hours, and that of
the month is mostly new uploads.

### 9. Access

- `emoji.add` requires Create Expressions, `emoji.manage` Manage Expressions, from the member as well as the grant
  ([ADR 0018](0018-access-control.md) §4). Both go to Staff and to whoever holds the permission.
- `emoji.manage` is dangerous: a deleted emoji is gone with its image. `emoji.add` isn't, an emoji is one click to delete.
- Discord lets a member edit the emoji they created. The bot doesn't offer that: whatever it adds is its own creation in
  Discord's eyes, and knowing who asked would need a table.
- The bot needs both permissions, and Manage Expressions even for its own emoji: one rule, the one the health check shows.

### 10. Modes

Off and On. Shadow is for modules that act on members or messages ([ADR 0020](0020-module-modes.md)); here every write is a
staff request.

### 11. Health

Degraded while 7TV fails or its searches stay paused. A full server is a figure, not a problem: it is the server's state, not
a fault of the bot. The running pause of the writes shows with its end.

### 12. Managing the server's emoji

Rename, roles and delete, one change per call to Discord.

- **One operation at a time**, a batch of deletes counting as one. It takes none of the three slots of the adds. The lock is
  released between two emoji of a batch, so an add goes in between.
- **A batch waits for a limit that Discord announced**, 10 changes in 20 s as measured, instead of failing at the eleventh.
  Its waits are cut so that the request still answers in time. A real `429` stops it.
- **Roles an emoji already has can always be kept**, also a subscription role or one the bot can't see. A role added must be
  one a person can hand out, or the Server Booster role.
- `/emoji-manage` is a command of its own, because Discord hides whole commands only: under `/emoji` it would make both
  visible to everyone.

### 13. Members' suggestions

Amended 2026-12-25. `/suggest-emoji` keeps an emoji a member proposes until staff decide on it, on the *Vote* tab of the Emoji
page. It is there while the setting `vote_channel` names a channel.

- **The same sources and checks as an add**, so that a suggestion can be added later. Only the free slots don't matter: the
  server is often full when members suggest. The rate-limit pause doesn't either, as nothing is written to Discord.
- **The image is stored**, at most 256 KiB, not a link: what staff decide on is what the member sent, and the source may be gone
  by then. It is served through the bot, at an address with the image's hash.
- **At most 512 px a side**, which an add doesn't check: staff's browsers decode the file as it is, and a PNG of 31 KiB can
  take over a gigabyte. The size is read from the file's own headers, for every source and format. 100 animations at the limit
  leave the tab usable. An AVIF whose AV1 data is larger than its headers say gets past it; browsers decode it, but draw
  it small, and the tab still works.
- **Bounds**: 100 wait at most, one per member, each image once, for 30 days. A member has one try a minute, counted
  once the bot starts to work on it. A lock in the database makes the 100 and the comparisons hold for suggestions at the same moment.
- **A place of their own**: one suggestion is worked on at a time, and it takes none of the three slots of the adds. The fetcher
  has one request more for it, and the place is taken until the answer, which has the image too, is sent. Two pauses are
  shared, as the address and the bot are the same: 7TV's backoff, which a member's 7TV link can start (30 s to 10 minutes
  without 7TV), and Discord's rate-limit pause of emoji writes, which reading the server's emoji for a name can start.
- **A new suggestion of a member is a new row.** Declining names the row, so it never takes one that staff haven't seen.
- The member who left or was banned keeps their suggestion: staff decide on the image. *Delete data* deletes it, whatever the
  module's mode.
- `/suggest-emoji` is a command of its own, because Discord shows `/emoji` to holders of Create Expressions only. Seeing and
  declining suggestions is `emoji.add`: who may add emoji decides which.
- Declining tells nobody. The audit trail has it.

### 14. Votes on suggestions

Amended 2026-12-25. Staff put waiting suggestions to a vote on the *Vote* tab. It runs as a Discord poll in the vote channel.

- **Discord's own poll**, not buttons of the bot: members know it, Discord counts it and ends it, and the bot keeps no record of who
  voted. It needs Create Polls, which joins the invite.
- **The images are emoji of the bot's application**, as an answer of a poll can only show an emoji. They need no server slot, and
  the server is often full. An application holds 2000; a vote uses 10 at most.
  The [starboard](0042-starboard.md) keeps copies of emoji in the same 2000, and leaves 100 free (amended 2026-12-29).
- **The database is the truth.** The vote is stored first, without a poll. Then the images go up, then the poll, then the vote gets
  the poll's ID. Each image has a row from before its upload until its emoji is deleted, with the emoji's ID. An image whose
  suggestion is in no vote any more is deleted by that ID, however it came to be left: by a failure, a crash, *Delete data* or a
  deleted poll. Only when an upload had no answer is there no ID; then the emoji is found by its name among the bot's own uploads,
  for an hour. Emoji others put into the application are never touched.
- **A start is finished whether or not the viewer waits**, within a minute, on a context of its own. If the process ends in the
  middle, the job of the next run settles it, once the gateway has told the bot its own ID.
- **No second poll.** The poll is sent with a nonce Discord enforces, so one more try after an unclear answer can't make another.
  After a crash, or when that try is unclear too, the bot looks through the channel for its poll, by its images. One
  that is there becomes the vote's. Deleting it instead would throw away votes members may have cast.
- **One vote at a time**, by a unique index. Start, Stop and Add take turns in the process, so two staff who press at once do it
  once. The clean-up job takes the same turn, and can't delete the images of a start under way.
- **The result is read at the end**, by a job that sleeps until then, and while staff look, at most every 15 seconds. While Discord
  counts, the page looks every 2 seconds. Only the count Discord calls final is stored, never one before it. A gateway intent for votes would tell of every vote cast, for one number at the end.
- **The first ones are added by themselves**, as many as staff chose at the start (amended 2026-12-27; before, staff added every one).
  It is staff's decision, made in advance, so the default is one and *None* is a choice. The add is that of staff, with the stored image and
  all checks, as names and slots change while a vote runs. The winners are stored with the final count: nothing moves up later.
- **A tie over the last places, a refusal: staff decide.** Choosing among equals, or taking the next one down, would add what
  members didn't put first.
- **No add long after the vote.** One refused for want of a slot isn't tried again when a slot frees up, and nothing is added over a day after
  the end. Staff who delete an emoji to make room have a use for that slot in mind, and an emoji that appears days later surprises everybody. *Add* is one press.
- **Every winner is added**, whatever staff add besides: their *Add* of another one is no vote against a winner.
- **An emoji of a winner's name that the bot made since the vote's end counts as the winner's.** So an add whose answer or record was lost isn't
  made twice, and no try has to be stored. The price: staff's own add cut off under another name is made again under the winner's, and
  another picture staff added through the bot under that name since the end is taken for the winner. The mod-log line is written again then: twice is better than never.
- **The poll can be deleted at the end**, chosen at the start, off by default: after the final count and the adds, since the count is all
  the bot needs from it. For the same reason a poll that somebody deletes after the count stops nothing. That it is gone is stored, so that no link leads nowhere.
- **No two of one name in a vote**: the poll's answers would read the same. The start is refused, and staff choose.
- **A poll deleted before its final count is stored ends the vote.** Its suggestions wait again for a full 30 days, so that they can go to another vote.
- *Delete data* leaves a suggestion in a vote that isn't over, without the member: the poll shows it, and the result is matched to
  its answers by order.

### 15. Uses

Staff want to know which emoji nobody would miss, without reading along with members.

- **Counted from the gateway, sums only.** Asking Discord for old messages would cost millions of requests, and a table of who
  used what would be a record of members nobody needs. So the count starts when the module does, and who used what is held in
  memory for the day alone.
- **Once per member, emoji and day.** A plain count measures the loudest member. It needs the pairs of the day in memory: 200,000
  at most, in 7 MiB. Past them new pairs aren't counted, rather than old ones forgotten, which would count twice.
- **The reactions' gateway intent** brings every reaction of the server to the process. The module listens to the adds alone, with a
  queue of its own, one shard and 2 MiB, as its handler waits for nothing. The host knows the other reaction events too.
- **Messages in the chain**, late in it, so that anti-spam's catch isn't counted. The step never claims a message. One without an
  emoji costs a text search and no allocation.
- **Which emoji are the server's** comes from the gateway's cache, which the dashboard brought after §3 was decided:
  another server's emoji takes no place in memory, and a new one counts at once. §3 still reads over REST, for free slots.
- **The sums are saved once a minute**, in one statement, and at shutdown. A save whose answer was lost may count twice, and so may a
  day with a restart: too little to change an order.
- **A day that was counted is marked** by a row of emoji 0, so the page can say since when it counts, also on a quiet server.
- **30 days**, a constant: long enough for an emoji of a monthly event, and for the same span an emoji is *New*.
- **`/emojis` shows members the most used ones**, privately with *Post here* ([ADR 0033](0033-post-here.md)), without a setting. It leaves
  out emoji restricted to roles, which would advertise what most can't use, and has no list of unused ones: that is for staff, on
  the page.

## Consequences

- The invite asks for Create Expressions, Manage Expressions and Create Polls. A server without the module can leave them out.
- Staff without Create Expressions can't add emoji through the bot either.
- Memory: the three slots, the one of the suggestions and the search cache, a few MiB in all; and the uses of a day, 7 MiB at most.
- The waiting suggestions take at most 25 MiB in the database, and in its backups; each vote of the last 30 days 2.5 MiB more.
- Stickers, a BTTV search and an export are not built.
