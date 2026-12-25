# Event logging

Package `internal/modlog`. It keeps its own message cache in Postgres, records deleted and edited
messages in `message_log` for the dashboard ([ADR 0013](adr/0013-dashboard-history-and-actions.md)
§6), and posts embeds to per-category log channels. Embed builders are in `embeds.go` (pure, unit-tested); event
handling is in `modlog.go`.

Only events from the bound server ([configuration.md](configuration.md#server)) are handled. Log posts never ping anyone (allowed mentions are empty).

Message events (create, edit, delete, bulk delete) are handled per channel in gateway order, one at a
time, so a message's edit or delete always finds what its create cached; member events per user. Its
`/status` row shows the estimated number of cached messages (Postgres's planner estimate, refreshed by
autovacuum; "Not counted yet" on a fresh table). It is Down when the cache can't be read, and Degraded, `No log
channel. Choose one`, while neither a channel of its own nor the mod log is set: nothing would be posted.

## Categories

| Category | Channel variable | Logged |
|---|---|---|
| Messages | `LOG_CHANNEL_MESSAGES` | edits, deletes, bulk deletes |
| Members | `LOG_CHANNEL_MEMBERS` | joins, leaves |
| Member updates | `LOG_CHANNEL_MEMBER_UPDATES` | nickname, role and server avatar changes |
| Mod | `LOG_CHANNEL_MOD` | bans, unbans, kicks, timeouts, timeout removals, [missed events](#missed-events) (and [anti-spam](antispam.md) alerts) |

An empty variable falls back to `LOG_CHANNEL_ID`; a category with neither is off. The variables seed
the `modlog` group's `log_messages`, `log_members` and `log_member_updates` and the `shared` group's `log_mod`
on the first start; after that the database holds them. On
Logging's Settings tab an unset log channel reads *Off*; with none set the page says `No log channel`.

## Message cache

Discord sends no content with a delete event, and only the new content with an edit, so the bot stores
every message it sees in `message_cache`:

- Every new message in the guild is cached, bots' messages included, except in log channels and
  channels in `LOG_IGNORED_CHANNEL_IDS` and their threads and forum posts, whose messages are never
  logged (see [the channel rule](#messages)). Stored: IDs, the thread's parent channel (from the
  channel cache), author username, the name the server showed (nickname, else global name, else
  username), the avatar it showed (as a CDN path: the server avatar, else the user's), bot flag (bots
  and webhooks), content, attachment metadata (ID, name, URL, proxy URL, size, type), created and
  edited times.
- A forwarded message has no text or files of its own: its cached content and attachments are those of
  the message it forwards, what the channel showed. Embeds (link previews, bots' embeds) are not stored.
- An edit overwrites content, attachments, edited time and the author's username, name and avatar.
- A delete or bulk delete removes the rows it reads.
- At start and then every hour (the `purge` job), messages sent more than `MESSAGE_CACHE_TTL` (default 7
  days, must be above 0) ago are deleted, by message ID (a snowflake carries its send time), in
  batches of 5,000 with a 100 ms pause between them, each batch its own transaction.

Only messages sent while the bot was running are in the cache. Attachment URLs are Discord CDN links and
expire after a while; the files themselves are kept only with [attachment copies](#attachment-copies) on.

## Messages

One rule decides both the post and the [message log](#message-log) row:

- **The channel rule**: edits and deletes are not logged in a log channel or a channel in
  `LOG_IGNORED_CHANNEL_IDS`. A thread or forum post is judged by its parent channel from the channel
  cache, so a thread under an ignored or log channel is neither posted nor recorded. A channel missing
  from the channel cache (it could be such a thread) is never recorded, and is posted judged by its
  own ID alone.
- **The author rule**: nor for messages by a bot (this one included) or a webhook; for deletes the
  author is known only when the message is cached, so an uncached one is logged.

Bulk deletes follow the channel rule; their post lists every author, while their rows follow the author
rule too.

**Edit** (yellow, `Message edited`): author, channel, jump link, *Before* and *After* (up to 1024
characters each), message ID in the footer, and *Files removed* (name, link, size) when the edit took files off, with
*Copies* and the files themselves as for a delete. Skipped when
the text is the same and no file went (link previews unfurling, pins). When the message isn't cached, *Before* reads `(not kept)`, and the
update is logged only if Discord's edit time is within a minute of the event: pins and late link
previews resend a message with its old edit time.

The text of an edited or deleted message shows as the message looked: markdown, links, mentions (which ping nobody in an
embed) and the server's own emoji. Discord shows no other server's emoji in an embed, so those are links to their picture,
`:name:`. A message without text, just files or stickers, reads `(no text)`.

**Delete** (red, `Message deleted`): author, channel, when it was sent, the text (up to about 3900
characters) and an *Attachments* field (name, link, size). If the message isn't cached: only the channel
and the send time (from the message ID), marked `not kept`. When the bot has a [copy](#attachment-copies) of one of its files, a
*Copies* field links the message's page on the dashboard, and the post can get [the files themselves](#files-in-the-log-channel).

**Bulk delete** (red, `Messages bulk deleted`): one post per bulk delete (Discord's purge, a ban with
message deletion, anti-spam's batched deletes of honeypot repeats and late duplicate copies), not one
per message. It gives the number deleted and how many were cached, an
*Authors* field (mentions with counts, most first) and, when any were cached, a transcript file
`bulk-delete-<channel id>.txt`: one line per message, `[YYYY-MM-DD HH:MM:SS] username (id): text` in UTC
and oldest first, with indented `attachment: name url` lines. The file is capped at 1 MiB: past that it
keeps the oldest messages that fit and ends with `[truncated: N more messages]`, and the description adds
`transcript truncated: N omitted`. `internal/gwext` replaces disgo's
handler for this event, which would otherwise report each message as a separate delete.

## Message log

`message_log` keeps one row per edit or delete that passes [the rules above](#messages), whether or
not the messages log channel is set: with it unset nothing is posted, but rows are still written. Each
row holds the kind (`deleted`, `edited`), the message, channel and thread parent, the author's ID,
name and avatar as the cache or the event had them, whether the old text was cached, whether it came
from a bulk delete, the text and attachments (for an edit, before and after), when the message was
sent and when the row was written.

- **Edit**: a row when the cached text differs from the new one or a file was taken off (told by the
  attachments' IDs; a forwarded message's files don't count), or, uncached, when Discord's edit time is
  within a minute (the post's rule). Every logged edit is a row, so the first row of a
  message edited three times holds its original text.
- **Delete**: a row for a cached message unless a bot, a webhook or this bot wrote it; for an
  uncached one, a row without author or text. The thread parent is the channel cache's at the delete
  (a thread cached only after its message was still gets one), else what the cache stored; a message
  cached before names were stored is named by its username.
- **Bulk delete**: a row per message by the delete's rules, marked bulk: cached messages of people,
  and every ID that wasn't cached.

Each is written by the statement that changes the cache (one statement per event, no transaction
around two), so a row never exists without its cache change or the other way round.

**Retention**: `modlog` `message_log_ttl`, default 30 days, 1 to 90 days, protected on the dashboard
(`settings.protected`, the owner and Administrators by default). The hourly `purge` job finds the first row recorded at or after the cutoff
(on the `at` index), then deletes the rows below it by primary key in batches of 5,000 with a 100 ms
pause between them, until a batch deletes fewer or the bot shuts down. Each batch is
`id = ANY(ARRAY(…))`, not `IN (…)`, so it stays on the primary key however large the backlog
(`TestScalePurgePlans`, run with `KEIKUN_TEST_SCALE=1`). About 0.15 GB at 30 days on
100,000 messages a day.

The dashboard reads it through the Messages section's API ([dashboard.md](dashboard.md#messages-api)),
under the capability `modlog.messages` (Staff by default, sensitive; [access.md](access.md#catalog)).

## Attachment copies

Discord drops a message's files soon after the message is deleted, and its links to them run out within
about a day. With *Attachment copies* on (off by default) the bot downloads each file when its message
arrives, so the files of a deleted or edited message can still be seen. Settings:
[configuration.md](configuration.md#attachment-copies); room and backups: [operations.md](operations.md#attachment-copies).

- **What is copied**: the files a person's message is sent with, in a channel whose edits and deletes are
  logged ([the channel rule](#messages); an unknown channel is not). Not bots' or webhooks' files, not
  those of a forwarded message, not embeds or stickers. Both the switch and the channel are looked at
  again when a waiting file's turn comes.
- **How long**: as long as `message_cache` or `message_log` lists the file: `message_cache_ttl` for every
  message, `message_log_ttl` from the edit or delete for a logged one. The hourly `purge` job drops the
  copies nothing lists any more, after it has purged both. A file taken off a message is
  an edit in the log, so its copy stays as long as a deleted message's. Turning copies off stops new ones;
  those there run out as before.
- **PNGs are kept as WebP**: a PNG that doesn't move is downloaded from Discord's image proxy as WebP, and its
  name ends in `.webp`. When that isn't smaller, has other dimensions or doesn't come at the first try, the file is
  kept as it was uploaded, as is every other file, JPEGs too. Name, size and SHA-256 are those of the kept file.
- **Who sees them**: readers of the log channel, [in its posts](#files-in-the-log-channel) if that is on, and holders of `modlog.messages`, on the Messages page and the member's page, but only the files
  of a message that was deleted or edited, in a channel that is still logged. A file of a message that is up as
  it was sent is never served, though the bot has it. Opening a file isn't audited.
- **Remove file** (`modlog.files.remove`, Administrators by default) deletes a file's copies, whoever posted it,
  and keeps the SHA-256 of the kept file so that the same file isn't copied again. It shows as *Removed*. A PNG can come
  back: its SHA-256 is that of Discord's WebP, which changes when Discord makes it differently, or when the PNG itself is kept.
- **Limits**, counted with the size as uploaded: a file over `attachment_max_size` isn't downloaded. All downloads together stay under 200 MB
  a minute, and one author's under 50 MB an hour (a file past that isn't copied). Past
  `attachment_budget` the copies shrink to 95% of it: files of no logged message first, oldest first. Under
  2 GB free on the database's disk, downloads wait, if the database says how much is free ([operations.md](operations.md#attachment-copies)).
- **Load**: a message's event only queues its files (2,000 at most; past that they are dropped, counted and
  the health row is Degraded for 10 minutes). Three workers download, 30 seconds a file, and try once more
  5 seconds after a transient failure (the request for a WebP doesn't: then the upload is downloaded). No message waits for a file. The same file posted many times is stored once.
- **At start** rows whose file isn't in the database (after a [restore](operations.md#restore)) become `failed`; then
  files of the last hour's messages that weren't copied are queued, but none from before the copies were switched on.
- **Only Discord's addresses** (`cdn.discordapp.com`, `media.discordapp.net`, over HTTPS) are fetched, without
  redirects ([ADR 0013](adr/0013-dashboard-history-and-actions.md) §16).

### Files in the log channel

With *Files in the log channel* on (`attachment_uploads`, Off by default) and *Attachment copies* too, the post of a deleted message, or of an edit that took files off, shows the bot's copies as
uploaded files. The post goes out at once, listing the files with Discord's links; an edit then adds the copies and
takes their lines out; the *Files removed* of an edit's post keeps them, without the link. So no post waits for its own files, and
one whose upload fails stays as it was, with a line in the process log.

- **Which files**: up to 10 a post and 20 MiB together, in the message's order; one that doesn't fit is passed over for the
  next. A spoiler stays one. The others stay listed: too large, not copied, removed by staff, or of a forwarded message. Bulk deletes keep their transcript only.
- **Deleted right after it was sent**: the upload waits until every file is copied or has failed, at most until a minute
  after the message was sent.
- **Many posts at once**: with more than 10 waiting in the channel, posts share messages, and one that does gets no files; nor do posts past 500 whose files wait.
  The copies are on the dashboard all the same. One post's files are uploaded at a time, 20 seconds at most. What waits at a shutdown isn't uploaded.
- **One channel for messages and the mod log**: Discord limits edits by channel, so a case post's edit there waits for the upload under
  way, and the posts queued behind that edit wait with it, up to 20 seconds. None is lost.
- **Who sees them**: whoever can read the log channel. An uploaded file stays there until someone deletes the post: *Remove file*,
  **Delete data** and the retention don't reach it. A file removed before its upload isn't uploaded.
- **A linked image**: the first link in a deleted message's text to an image on Discord's CDN shows as the post's image,
  unless it is behind a spoiler. With the setting off it is just the link.
- **Shadow** uploads only to the posts it makes, those in the mod log.

## Members

**Join** (green, `Member joined`): user, avatar, account creation date. Accounts younger than 7 days turn
the embed orange with a *New account* field. Bots get a *Bot* field.

**Leave** (grey, `Member left`): user, avatar, and from the member cache, when they joined and their roles.
Kicks and bans also produce a leave.

## Member history

Each person's joins, leaves, kicks, bans, unbans and name changes are recorded in `member_events`
([ADR 0013](adr/0013-dashboard-history-and-actions.md) §7), for the dashboard's member page,
**whether or not the members, member-update or mod log channels are set**. One row per event, written by
the handler that posts it (one `INSERT`, in order per person):

| Event | Row | What it holds |
|---|---|---|
| Join | `joined` | username, display name, nickname, avatar hash, the member's flags (a rejoin, a verification bypass) and whether membership screening is pending |
| Leave (kicks and bans too) | `left` | the user's names and avatar hash, the nickname from the member cache |
| Member update | `renamed` | only when the nickname, username or display name differs from the cached member (nothing when it wasn't cached, as for the post): the names after, and before as `{"username", "global_name", "nick"}`; roles and avatars aren't recorded (Discord's audit log has roles) |
| Audit entry: kick, ban, unban | `kicked`, `banned`, `unbanned` | the target, moderator, reason and audit entry ID; names from the member cache, else from the users who recently left (a kick or ban has usually removed the target from the cache); none when neither holds them, the `left` row carrying them then |

An empty display name or nickname is stored as none. Each row also keeps its names folded as the
dashboard's member search folds a query (`names_folded`: format characters dropped, NFKC, case folded, Latin, Greek and Cyrillic accents
stripped, the words joined by spaces), which the search for people who left matches. Rows recorded
before migration 00023 are folded by the same function after it: the hourly `purge` job writes
their `names_folded` in batches of 5,000 (a partial index finds them), and the search doesn't find
them until it has. A row's `event_at` is when it happened: the audit
entry's time (from its ID) for kicks, bans and unbans, Discord's join time for joins, and the bot's
clock when the event arrived for leaves (the remove event carries no time) and renames. The pending
flag is the state at the join and isn't updated afterwards. The bot's own kicks and
bans are recorded too, though they still aren't posted as mod actions. An audit entry delivered twice
(a resumed gateway session) is recorded once (unique on the entry ID). Timeouts and other audit entries
aren't recorded: Discord has them.

A kick or ban gives both a `left` and a `kicked` or `banned` row, in either order and possibly seconds
apart; the dashboard's read shows the kick or ban and hides the leave nearest to it when their times
are within 60 s (each kick or ban hides at most one leave), which needs the host's clock
synchronised ([operations.md](operations.md#clock)). A leave handled more than 60 s late (an outage, a
reconnect backlog) shows as a separate leave. People who joined before the bot ran have no `joined` row.
Join method (the invite used) isn't recorded: the gateway doesn't say.

Rows are kept for `member_events_ttl` (default 3 years, `30d` to `3650d`, protected;
[configuration.md](configuration.md#log-channels)). The hourly `purge` job finds the first row recorded
since the cutoff once, then deletes the rows below its ID in batches of 5,000 by primary key, each its
own statement, with a 100 ms pause between full batches, until a batch comes up short or the bot shuts
down; the rest waits for the next run. A failed write is logged at error level; the post still goes
out.

## Member updates

Compared with the cached member before the update; nothing is logged if the member wasn't cached. One
embed (blue) per kind of change, sent together:

- `Nickname changed`: before and after (`(none)` for no nickname).
- `Roles changed`: *Added* and/or *Removed* role mentions.
- `Server avatar changed`: the new avatar as thumbnail, or *After* `(removed)`.

## Mod actions

While the `mod` module is On with `mod.native_cases`, these are [cases](cases.md#cases-and-the-audit-log), which
it posts, and `modlog` posts none of them. Otherwise `modlog` posts them as below.

Read from audit log entries (`GUILD_AUDIT_LOG_ENTRY_CREATE`), so they include who did it and why,
whether done through Discord or another bot:

| Audit entry | Logged as |
|---|---|
| Member ban add | `Member banned` (red) |
| Member ban remove | `Member unbanned` (green) |
| Member kick | `Member kicked` (orange) |
| Member update setting a timeout end later than the entry | `Member timed out` (orange), with *Until* |
| Member update clearing the timeout or setting it in the past | `Timeout removed` (green) |

Each shows the member, the moderator and the reason (`(no reason)` if none). The member's name comes
from the member cache, or, when a ban or kick has already removed them from it, from the users who
left in the last 15 minutes (up to 1024 distinct users, kept in memory). Discord may send a ban or
kick before the member's leave: such an entry waits for the leave up to 5 seconds, then posts
without a name; at shutdown waiting entries post at once. Without a name the post shows the
mention and the ID: most unbans, and a ban by ID of a user who isn't a member (raid cleanup). No
request to Discord is made for the name, so a wave of bans doesn't hold up other logging.
Other audit entries are ignored. Entries for actions the bot took itself (anti-spam's, and the
moderation commands' such as `/ban`) are skipped: the module that acted posts its case and alert as
one message ([architecture.md](architecture.md#cases-and-the-audit-log)), so each action shows once.
These posts don't create cases.

## Missed events

When the bot can't keep up and drops deletes, bulk deletes, member events or audit entries (a full
queue, below; in practice a database outage), those logs are lost, and the mod log gets one notice
saying what is missing and when ([ADR 0014](adr/0014-action-queue.md) G17). Dropped message creates
and edits cost only a cache row and aren't in it.

- **When.** A notice covers a period of drops: it goes out a minute after the last drop, or 10
  minutes after the first if they keep coming, and at least 10 minutes after the previous notice, so
  at most 6 an hour. At shutdown the open period is posted at once, with any events the bot had
  received but discarded unhandled because it ran out of time.
- **What.** One embed, `N events missed` (orange), N being the deletes, member events and audit
  entries dropped (the lines below, summed; not the events discarded at shutdown, a separate lower
  bound), or `Events missed at shutdown` when only events were discarded. *The bot couldn't keep up from* the first drop *to*
  the last (Discord timestamps), *these events are not in the logs; the server's audit log has the
  moderation actions of that time*; then a line per type with its count (`Message deletions`, `Bulk
  deletions`, `Member joins`, `Member leaves`, `Member updates`, `Audit log entries`), and at shutdown
  `at least N events of any kind not handled at shutdown`. A notice of discarded events only has no
  span line. It names no member and pings nobody.
- **Where.** The mod log channel as set when the notice is posted; none set, no post. It goes ahead
  of the posts waiting in that channel (`logpost`'s `First` lane, below), so it isn't stuck behind a
  raid's backlog and goes out inside the 5 s the bot has at shutdown to send its posts.
- **The record.** Each notice is also logged at warn, posted or not: `events missed` with `since`,
  `last` (left out when only events were discarded), `discarded` and, in the group `events`, one
  attribute per event type with its count (`events.GuildMessageDelete=12`). The post can still be lost like any post (the channel
  unwritable, Discord down, or at shutdown past the 5 s); the warn line remains.

## Modes

`modlog` has no Shadow: it is Off or On (`modules` `modlog`, [architecture.md](architecture.md#module-modes)).
Off, nothing is cached, recorded or posted. On, each category posts while its channel is set; with
none set it still caches messages and records `message_log` and `member_events`. Its posts go
through the build's poster and REST client, like every module's. Another module's Shadow doesn't
change what is logged; anti-spam's own bans and timeouts appear only as its alert, since the bot's
own audit entries are skipped. `log_mod` also takes the alerts of modules in Shadow.

## Posting

Posts go through `internal/logpost`, which every feature shares. A handler queues its post and moves on;
each log channel has its own sender, so a slow or rate-limited channel holds up neither the handlers nor
the other channels.

- Each channel's posts go out in the order they were queued. A feature may also queue an edit of a
  message it posted earlier (a case's post after a reason edit); it waits in the same queue, behind
  the posts queued before it, never shares a message, and builds its content when it is sent, so of
  several edits of one message the last sent shows the latest state. An edit of a message that has been
deleted is handed back to the feature (which forgets the message) and is not counted as a failure.
- Each channel's queue holds up to 1000 waiting posts and 16 MiB of them; the message a sender is
  sending is no longer waiting, so a channel holds at most that plus one in flight. The size is
  approximate: a post's text, its files (a file whose reader doesn't report its length counts as
  1 MiB), and a fixed 256 bytes per post and per embed; an edit counts as 256 bytes, since it is built
  when sent. The size bounds the memory of posts with files (bulk-delete transcripts, up to 1 MiB
  each), which the count alone does not. A post that would go past either limit is dropped (`queue
  full`, `queue size limit`), counted, and warned about in the process log (at most once a minute); a
  post larger than 16 MiB on its own is still taken by an empty queue.
- Both limits drop the new post rather than the oldest, so what was accepted keeps its place and order
  (a case post ahead of its edits, an alert ahead of its follow-ups). An accepted post is lost only
  when its send fails (logged and counted, not retried) or at shutdown. The count limit cuts a burst's
  tail; the size limit can drop a large post and still take smaller ones queued after it, so a burst of
  mixed sizes loses posts from its middle, not only its end.
- A notice of dropped protected work (the [missed events](#missed-events) notice, and anti-spam's
  [dropped actions](antispam.md#action-queue))
  is queued ahead of the channel's waiting posts, behind the message being sent and earlier such
  notices, never combined with other posts, and past both limits, up to 4 waiting per channel. A
  fifth is dropped (`first lane full`), as is one with a file (`first post with files`) or over
  32 KiB (`first post too large`); each is counted and warned like any dropped post.
- Consecutive posts that are embeds only are combined: up to 10 embeds and 6000 characters of embed
  text per message (Discord's limits). Under load several log entries therefore share one message. A
  post with content, a file or a ping, and one with more than 10 embeds, goes out on its own (split
  into messages of 10 embeds).
- A feature may give up its post's own message when more than 10 posts wait in the channel (`MayShare`), and may edit a
  message past the queue, when the edit takes long (`EditNow`): Logging does both for [files](#files-in-the-log-channel).
- Each message has 30 seconds, including any wait for Discord's rate limit; a global wait longer
  than that fails the message unsent ([operations.md](operations.md#discord-rate-limits)).
- At shutdown the bot first lets the modules finish (up to 10 s), then sends what is still queued (up
  to 5 s); what is left after that is discarded and the number logged. While it drains, a channel's
  sender still takes the follow-ups its own posts queue (a case post's catch-up edit), within the same
  5 s.
- A post offered by a handler whose context was cancelled (the bot shutting down) is dropped; one whose
  handler only ran out of time is still sent, so an action that timed out still gets its alert.
- A failure or panic while sending (including in a post's callback) is logged with the channel and
  counted; the sender goes on with the next post.
- Its `/status` row (*Log posts*) shows the messages *Sent* (a post can need several, and coalesced posts
  share one; an edit counts as one of each); the dashboard adds the queue *Posts*: waiting, its size,
  dropped, and the messages that failed. It is Degraded while posts are being dropped, and after a
  failed message until the next one goes out; the log has Discord's answer.

## Configuration

`LOG_CHANNEL_ID`, `LOG_CHANNEL_MESSAGES`, `LOG_CHANNEL_MEMBERS`, `LOG_CHANNEL_MEMBER_UPDATES`,
`LOG_CHANNEL_MOD`, `LOG_IGNORED_CHANNEL_IDS`, `MESSAGE_CACHE_TTL`: seeds of the `shared` and `modlog`
settings groups, read on the first start only; `member_events_ttl` has no variable. See
[configuration.md](configuration.md).

## Required permissions and intents

| Needed | For |
|---|---|
| View Channel in watched channels | receiving messages for the cache |
| View Channel, Send Messages, Embed Links, Attach Files in log channels | posts, bulk-delete transcripts and deleted messages' files |
| View Audit Log | mod action entries |
| Message Content intent (privileged) | message text in the cache |
| Server Members intent (privileged) | joins, leaves, member updates, and the member cache they diff against |
| Guild Moderation intent | audit log entries |
| Guild Expressions intent | which emoji are the server's, for the text in the posts |

## Failure behaviour

- Each event has a 30-second budget from when its turn comes. Events of one channel (messages) or
  one user (member events, and mod actions by their target) are handled in order; different
  channels and users are handled concurrently.
- An event's database statements share 2 seconds (`db.HandlerTimeout`) within that budget, waiting
  for a free database connection included. A database that doesn't answer in time fails the
  statement like any other failure below: the event is logged at error level once (`handler
  failed`) and counted in `modlog`'s errors in `/status`, and a post the event has still goes out.
- A failed cache statement (an edit's, a delete's, a bulk delete's) is logged at error level; the
  event is posted as if the message weren't cached. The cache change and its message log row are one
  statement, so they happen together or not at all; after a timeout they may or may not have
  happened (Postgres may finish the statement after the bot stops waiting), so the database stays
  consistent and only the post may say less than the message log holds. A failed create's cache write is logged. A failed member history row (a join's,
  leave's, name change's or mod action's) is logged; the event is still posted.
- A failed post is logged at error level (with the channel) and not retried. All failures of one event
  are logged together, once.
- A failed purge of any table (message cache, message log, member history) is logged, except during
  shutdown; the tables after it are still purged and the next run tries again.
- Events wait in a bounded queue per channel or user group ([ADR 0014](adr/0014-action-queue.md) G9):
  at most 10 000 events and 24 MiB of estimated size for the module, split over 8 queues. When a
  queue is full the incoming event is dropped, never one already waiting, so the order holds.
  Message creates and edits stop at three quarters of a queue (937 events, 2.25 MiB), keeping the
  rest for deletes, bulk deletes, member events and audit entries; under pressure the module loses
  creates and edits first. A dropped create or edit costs a cache row: the message's later edit or
  delete is posted as uncached, as for a message older than the bot. A dropped protected event
  costs a delete log, a member history row or a parked action's name. Drops are counted in
  the dashboard's overview (*Dropped*, *Dropped protected*) and warned at most once a minute (`queue full, events
  dropped` with `dropped`, the count since the last warning, and `protected`, how many of them were
  protected events); the row is Degraded for a minute after a drop, with `Too many events:
  deletes and member events were missed` after a protected one. Protected drops also get a
  [missed events](#missed-events) notice in the mod log.
- Anti-spam's alerts and the bans, timeouts and deletes behind them wait in its own bounded action
  queue ([antispam.md](antispam.md#action-queue)); an action it drops posts nothing. Its warning
  `actions dropped` carries `dropped`, `protected` (the bans, softbans and duplicate runs among
  them), `reason` (the last drop's: `queue full`, `queue bytes full`, `low-priority share full` or
  `shutdown`) and, when `protected` is nonzero, `protected_reason` (the last protected drop's:
  `queue full`, `queue bytes full` or `shutdown`).
- An action queue with an expiry (`github`'s replies and hints, after 1 minute; anti-spam's never
  expire) logs the actions it expired at info, at most once a minute: `actions expired` with
  `expired` (the count since the last line) and `action` (the last one's name). An expired action
  is not a drop: it isn't warned about and doesn't make health Degraded.
- An action queue pauses a route (a group of Discord calls, such as `github`'s `send`) whose calls
  fail transiently 5 times in a row (ADR 0014 G3): it logs at warn `actions paused: transient
  failures` with `route`, `failures` (the run that tripped it), `err` (the last failure) and
  `until` (the pause's end), once per pause; a probe that fails at info `actions pause extended`
  with `route`, `tries` (probes so far in this pause) and `until`; the route recovering at info
  `actions resumed` with `route`, `paused_for` (since it paused), `tries` and `held` (actions
  waiting on it then). An hour's outage is one warning and about 62 info lines per route. A 17th
  route of one queue logs `action route ignored: too many routes` at error, once (a bug).
- The members of the bans, softbans and duplicate runs anti-spam dropped are posted to the mod log
  channel ([antispam.md](antispam.md#action-queue)): one post per period of drops at a full queue
  (a minute after the last drop, at least 10 minutes apart, not during a global rate limit) and
  one at shutdown, each with an embed per kind, `Actions dropped for <n> members`, the span or the
  shutdown, the IDs as text in a code block (at most 100, then `…and <n> more`), no pings. Before
  posting it logs at warn, per kind, `members with dropped actions` with `reason` (`queue full`
  and/or `queue bytes full`, comma-separated, or `shutdown`), `members` (the count, with `+` past
  10 000), `ids` (the listed IDs, space-separated), `since` and `last`: with no mod log channel,
  or when the post is lost, that line is the record. An action dropped after the drain reported
  (queued by a handler the host gave up on) is logged at warn, `action dropped after drop report`,
  with `key`, `subject` and `reason`, and is in no notice.
