# Channel actions

Package `internal/mod` ([ADR 0025](adr/0025-moderation-tools.md) §4 to §7): deleting a channel's
messages in bulk, setting its slowmode, and locking it, as commands and on the dashboard's
[Channels page](dashboard.md#moderation).

| Command | |
|---|---|
| `/purge [count] [member] [only] [contains] [before] [after]` | Deletes messages of the channel, thread or forum post it is used in. `mod.purge` |
| *Purge to here* (message) | The same for a message and everything after it. `mod.purge` |
| `/slowmode <delay> [channel]` | Sets a channel's slowmode: `0` to `6h`, whole seconds. `mod.channels` |
| `/lock [for] [reason] [channel]` | Only staff can write in a channel, until `/unlock` or for `1m` to `4w`. `mod.channels` |
| `/unlock [channel]` | Puts a channel the bot locked back as it was. `mod.channels` |

## Who may, and where

Besides the capability, the moderator needs the Discord permission **in that channel**, overrides
included, and so does the bot. The dashboard leaves out channels the viewer can't see.

| | Moderator | Bot |
|---|---|---|
| Purge | View Channel, Manage Messages | the same and Read Message History |
| Slowmode | View Channel, Manage Channels | the same |
| Slowmode of a thread | View Channel, Manage Threads | the same |
| Lock, unlock | View Channel, Manage Channels | View Channel, Manage Roles, and the [four permissions](#locks), in the channel or server-wide |
| Lock, unlock of a thread | View Channel, Manage Threads | the same |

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
The waiting and running ones are the queue *Purges and locks* of *Moderation* in `/status` and on the dashboard.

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

## Locks

Text, announcement, voice and stage channels, forums, media channels and open threads; not categories
(`No lock here.`). A lock takes four permissions: **Send Messages**, **Send Messages in Threads**, **Create Public Threads** and
**Create Private Threads**. In this order:

1. The roles of the scope `mod.lock_exempt` (*Write in locked channels*, Staff by default; the
   [Access page](access.md#the-access-page)) are allowed those of the four that a member with only that
   role had before and those that anyone else had, so a lock doesn't silence staff who see the channel or write
   in it by a member role. Who can't see the channel gets nothing by it. A role with Administrator is left alone.
2. The bot, by an overwrite for itself, the same way.
3. `@everyone` is denied all four.
4. Every other role that the channel allows one of them is set to neutral.

Overwrites for single members stay: someone allowed by name keeps writing. If nobody but the exempt roles
could write, nothing changes: `Already locked.`

What was there before is stored ahead of the first change. Unlocking puts it back in the order 4, 3, 1, 2,
so staff write throughout, and removes the overwrites the bot made. No other permission is touched.

**A permission someone changed meanwhile stays as they set it**, while locking and while unlocking:
`Unlocked. 1 changed since: kept.` So does an overwrite they deleted. An edit of the same overwrite in the
100 ms or so between the bot's read and its write is lost: Discord takes an overwrite only whole.

A **thread** is locked by its own flag, so whoever has Manage Threads keeps writing. Unlocking one archived
meanwhile opens it again.

| | Being locked | Locked | Being unlocked | Not locked |
|---|---|---|---|---|
| `/lock` | Only changes the end: `Lock end changed.` | Closes it again, with the new end | Locks again | Locks |
| `/unlock` | Unlocks | Unlocks | Tries again now: `Unlocking.` | `No lock.` |

**`/lock` in a locked channel** closes what was opened since, by a sync with the category or a deleted overwrite.
What someone allowed since stays, unless it was allowed before the lock too; the unlock gives back the same as it
would have before.

If others than staff can still write by a role, since someone allowed it, the lock is partial: `Partly locked. 1
changed since: kept.` The channel is then not told.

Otherwise it is told `Locked.` or `Locked until <time>.`, and `Unlocked.` at the end; a forum has nowhere to say it.

### When something goes wrong

| | |
|---|---|
| Discord refuses a change while locking | What was changed is put back: `Lock failed: missing permissions.` A channel that was locked already stays locked, with the new end, which the answer names if it changed: `Lock failed: missing permissions. Locked until <time>.` |
| Rate limit, server error, no answer | Tried again after 1, 2, 4 … 60 minutes: `Lock failing: no answer from Discord. Trying again.` |
| Any failure while unlocking or putting back | The same, without end |
| The third failure in a row | The mod log says so, once: `Unlock failing: #general, missing permissions.` |
| The bot stops in the middle | It goes on at the next start, with the plan stored before the first change |
| A change without a clear answer | The channel is read again at least a minute later before the lock counts as made or ended |
| A role is deleted | Skipped |
| The channel is deleted | A lock being made or ended is over. One without an end stays on the dashboard's [Active page](dashboard.md#moderation) until it is unlocked there |

A lock ends up to a minute late, whether it could be made by then or not, or at the next start with `mod` running if
the bot was down, `mod` Off or [its settings invalid](cases.md#configuration). After three failed attempts in a row `/status` also shows *Moderation* as Degraded: `1 channel couldn't be
unlocked: missing permissions. The bot keeps trying`.

Discord refuses the bot any change in a voice or stage channel where it is denied Connect, and any change of an overwrite's
permission that the bot lacks itself. Taking either from the bot while a channel is locked keeps it from being unlocked.

### Limits

- A lock is on one channel. Locking a channel synced with its category ends the sync, and the category's
  changes meanwhile don't reach it; after the unlock Discord shows it as synced again if both are equal.
- A member with an allow of their own keeps writing.
- Changes to *Write in locked channels* reach a locked channel only by `/unlock` and `/lock`.
- Another bot that locks the same channel restores what it saw. Use one of them.

## History

Each action is a row of `mod_channel_actions`, `running` from before anything changes until its result is
known, and one post in the mod log with the channel, the moderator, the result, a purge's filters and a
lock's reason and end. The unlock at a lock's end is the bot's.
There is no case: it isn't about a person. The rows are kept.

| State | |
|---|---|
| Running | Waiting or under way |
| Done | |
| Partial | Stopped, or without a clear answer, after some of it; a lock others than staff can still write in |
| Failed | Nothing done, or a lock put back |
| Interrupted | The bot was killed in the middle: how many messages are gone isn't known. A lock or unlock: a later one took its place |

A normal stop lets running and waiting purges finish within the [shutdown
budget](architecture.md#shutdown-budget) and otherwise ends one between two requests, with its count. At
the next start, purges and slowmodes still `running` become `interrupted` and are posted; they aren't resumed.
Locks and unlocks are.
