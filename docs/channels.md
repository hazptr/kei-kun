# Channel actions

Package `internal/mod` ([ADR 0025](adr/0025-moderation-tools.md) §4 to §6): deleting a channel's
messages in bulk and setting its slowmode, as commands and on the dashboard's
[Channels page](dashboard.md#moderation).

| Command | |
|---|---|
| `/purge [count] [member] [only] [contains] [before] [after]` | Deletes messages of the channel, thread or forum post it is used in. `mod.purge` |
| *Purge to here* (message) | The same for a message and everything after it. `mod.purge` |
| `/slowmode <delay> [channel]` | Sets a channel's slowmode: `0` to `6h`, whole seconds. `mod.channels` |

## Who may, and where

Besides the capability, the moderator needs the Discord permission **in that channel**, overrides
included, and so does the bot. The dashboard leaves out channels the viewer can't see.

| | Moderator | Bot |
|---|---|---|
| Purge | View Channel, Manage Messages | the same and Read Message History |
| Slowmode | View Channel, Manage Channels | the same |
| Slowmode of a thread | View Channel, Manage Threads | the same |

- A thread is judged by its parent channel; a private thread also takes Manage Threads, or being in
  it. A thread whose parent isn't known is refused.
- Voice and stage channels take Connect too.
- Refusals: `Missing here: Manage Messages.`, `Bot lacks Manage Messages here.`, `Bot has no access
  here.`, `Unknown channel.`

The permissions are checked again when a preview's Delete is pressed.

## Purge

Newest first, up to `count` matching messages (1 to 500), or all of them down to `after`; one of the two
is needed (`Count or After needed.`).

| Option | Takes only |
|---|---|
| `member` | this user's messages |
| `only` | bots and webhooks; messages with a link; messages with a file |
| `contains` | messages with this text, ignoring case, up to 100 characters |
| `before`, `after` | older or newer than a message, given by its link or ID; that message stays |

Filters combine, and look in forwarded messages too. `before` and `after` must be messages of the
channel, else it is refused.

**Never deleted**: pinned messages, a forum post's opening message, notices Discord doesn't let anyone
delete, messages older than 14 days, and anything sent after the command. The log channels and their
threads can't be purged (`Log channel.`). Without `count`, more than 500 matches are refused (`Over 500 messages.`).

A search reads 1000 messages at most. When it ends there, or at 14 days, before the count or `after`,
the answer says so: `Scanned: 1000.`, `Older than 14 days: kept.`

### Preview

More than 50 messages, every *Purge to here* and every purge from the dashboard are shown first: how many,
and the times of the oldest and the newest. **Delete** then deletes exactly those messages, one edited meanwhile too, but
none pinned meanwhile. A preview
works once, for 10 minutes, for the moderator it was shown to and in its channel; otherwise `Expired.`
At most 50 are kept, in memory: a new one past that drops the oldest, and a restart drops all.

### Deleting

Purges run on a queue, one at a time per channel, four at once, newest messages first, at most 100 per
request. A message someone else deleted meanwhile is no failure.
The waiting and running ones are the queue *Purges* of *Moderation* in `/status` and on the dashboard.

When its turn comes, the moderator's and the bot's permissions are checked again and the channel's pins
read again. Messages pinned since they were picked are kept: the answer, the row and the post say how many
of those picked are gone. If the permissions or the pins say no, or the pins can't be read, nothing is
deleted and the row fails with its cause.

| Answer | |
|---|---|
| `Purge: 340 deleted.` | All of them |
| `Purge: 339 of 340 deleted.` | One was pinned meanwhile |
| `Purge: 200 of 340 deleted: missing permissions.` | It stopped at the first failure |
| `Purge: 200 of 340 confirmed. No answer from Discord.` | It stopped as Discord gave no clear answer: up to 100 more may be gone |
| `Purge failed: missing permissions.` | Nothing deleted. Also `pins unreadable`, `log channel`, `channel deleted`, `rate limited` |
| `Queued.` | Not over after 40 seconds, 10 on the dashboard; the result is in the mod log and the history |
| `Busy. Nothing done.` | 64 purges wait already, or this one waited for 2 minutes |

A purge gets 2 minutes. The messages are picked down to 14 days less 15 minutes, of which the preview, the
queue and the deleting take 14 at most; the search itself may take one more. Should a message grow too old
all the same, Discord refuses its request and the purge ends partial. The message log posts the deleted messages as for any bulk delete, one
transcript per request.

## Slowmode

Text, voice and stage channels, forums (the time between a member's new posts) and open threads.
Announcement channels have none (`No slowmode here.`), and an archived thread is refused (`Archived.`).
A call without a clear answer says `No answer from Discord. Check before trying again.`

## History

Each action is a row of `mod_channel_actions`, `running` from before anything changes until its result is
known, and one post in the mod log with the channel, the moderator, the result and a purge's filters.
There is no case: it isn't about a person. The rows are kept.

| State | |
|---|---|
| Running | Waiting or under way |
| Done | |
| Partial | Stopped, or without a clear answer, after some of it |
| Failed | Nothing done |
| Interrupted | The bot was killed in the middle: how many messages are gone isn't known |

A normal stop lets running and waiting purges finish within the [shutdown
budget](architecture.md#shutdown-budget) and otherwise ends one between two requests, with its count. At
the next start, rows still `running` become `interrupted` and are posted; nothing is resumed.
