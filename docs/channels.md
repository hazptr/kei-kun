# Channel actions

Package `internal/mod` ([ADR 0025](adr/0025-moderation-tools.md) §4 to §8): deleting a channel's
messages in bulk, setting its slowmode, and locking it, alone or with every other open channel, as commands and on the dashboard's
[Channels page](dashboard.md#moderation).

| Command | |
|---|---|
| `/purge [count] [member] [only] [contains] [before] [after]` | Deletes messages of the channel, thread or forum post it is used in. `mod.purge` |
| *Purge to here* (message) | The same for a message and everything after it. `mod.purge` |
| `/slowmode <delay> [channel]` | Sets a channel's slowmode: `0` to `6h`, whole seconds. `mod.channels` |
| `/lock [duration] [reason] [channel]` | Only staff can write in a channel, until `/unlock` or for `1m` to `4w`. `mod.channels` |
| `/unlock [channel]` | Puts a channel the bot locked back as it was. `mod.channels` |
| `/lockdown start [duration] [reason]` | [Locks every open channel](#lockdown), until `/lockdown end` or for `1m` to `4w`. `mod.lockdown` |
| `/lockdown end` | Unlocks them. `mod.lockdown` |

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

- A lockdown acts on the whole server: the capability alone decides.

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
delete, messages older than 14 days, and anything sent after the command. The log channels, the
[reports](reports.md) channel and their threads can't be purged (`Log channel.`). Without `count`, more than 500 matches are refused (`Over 500 messages.`).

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

1. The roles of the scope `mod.lock_exempt` (*Can write when locked*, Staff by default; on
   Moderation's settings page) are allowed those of the four that a member with only that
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

- Locking a channel synced with its category ends the sync, and the category's
  changes meanwhile don't reach it; after the unlock Discord shows it as synced again if both are equal.
- A member with an allow of their own keeps writing.
- Changes to *Can write when locked* reach a locked channel only by `/unlock` and `/lock`.
- Another bot that locks the same channel restores what it saw. Use one of them.

## Lockdown

Locks every open channel at once, with a [lock](#locks) each: `/lockdown start`, or **Lockdown** on the
dashboard's Channels page. It first says what it would do, `Lock 84 channels? Already locked: 2.`, and
**Lock** does it. If other channels would be locked by then, it asks again.
Whoever has no role in *Can write when locked* is told `You couldn't write either.`, and may start it all the same.
Without any such role on the server it is refused, `No staff roles.`: it would silence staff everywhere.
The button works once, for 10 minutes, like a [purge's](#preview).

**Which channels**: those of the kinds `/lock` takes, but for threads, that people outside *Can write when
locked* can see by a role, `@everyone` included, and write in by one. Left alone:

- channels only staff see, so staff rooms and the log channels, and those only staff write in;
- a channel open only to members allowed by name, or to another bot's own role. That is the one Discord makes
  for the bot: a "Bots" role made by hand counts as people, so a log channel open to it is locked, and the
  bots in it can't write there meanwhile. Add the role to *Can write when locked* to keep them writing;
- channels the bot isn't allowed to lock, shown as `No permission: 1.`

**Channels locked already** stay as they were: they aren't locked again and stay locked afterwards. One whose
own end comes during the lockdown is unlocked when the lockdown ends. One that people can write in
all the same, synced with its category since for instance, is locked again as [`/lock` there](#locks) would, counts
as one of the lockdown's, and keeps its own lock and end. One just being unlocked is locked again, by the lockdown.

| | During a lockdown |
|---|---|
| `/lockdown start` | `Lockdown running.` There is one at a time |
| `/lock` in one of its channels, or in one locked before | `Lockdown running.` |
| `/lock` elsewhere, a new channel for instance | Locks it; it stays locked afterwards |
| `/unlock` | Unlocks the channel, and takes it out of the lockdown |

`/lockdown end` or its **End lockdown** on the dashboard asks nothing. It works at any time, also while channels
are still being locked, and the next lockdown can start right after: it takes over the channels still
being unlocked. While channels of one that ended are still locked, `/lockdown end`, or **Retry** on the
dashboard, tries them all again at once: `Unlocking 3 channels.` A lockdown with a `duration` ends up to a minute late, as a lock does.

Channels aren't told. The mod log says it once each: `82 locked, 2 failed` when every channel
was tried, `84 unlocked` at the end when all are open. Which ones failed is on the dashboard, for those the viewer can
see; the others are a number. `/status` shows `Lockdown: 84` while it lasts, and `Lockdown: 2 channels not locked`.

### When a lockdown goes wrong

| | |
|---|---|
| Two moderators start one at once | One does; the other is told `Lockdown running.` |
| The bot stops in the middle | It goes on at the next start, locking or unlocking |
| Discord refuses a channel | It is put back as it was and counts as failed; the others go on |
| Someone allows a role to write while a channel is being locked, or in one locked before | That stays, as after a `/lock`, and the channel counts as failed: `still open` |
| Rate limit, server error, no answer | That channel is [tried again](#when-something-goes-wrong); the others go on. The count waits for it |
| A channel can't be unlocked | It is tried again without end, `Unlock failing: 84 channels` is posted once per lockdown, and nothing else waits for it. `/lockdown end` tries all now, `/unlock` one |

Four channels are locked at a time, single locks first. With many the time is Discord's limit on changes of permissions.

### Limits of a lockdown

- A channel created during it isn't locked, but `/lock` works there. One cloned from a locked channel, or made in a
  category whose permissions were changed, starts with those permissions, and the end doesn't change them.
- It goes by what the bot has cached of the channels and roles; one changed in that second may be missed.
- Threads close with their channel. Invites, slowmode and voice members already connected aren't touched.

## History

Each action is a row of `mod_channel_actions`, `running` from before anything changes until its result is
known, and one post in the mod log with the channel (none for a lockdown), the moderator, the result, a purge's filters and a
lock's reason and end. The unlock at a lock's end is the bot's.
A lockdown and its end are one row each, not one per channel; a lockdown's is `running` while it lasts, its end's
until every channel is unlocked.
There is no case: it isn't about a person. The rows are kept.

| State | |
|---|---|
| Running | Waiting or under way |
| Done | |
| Partial | Stopped, or without a clear answer, after some of it; a lock others than staff can still write in; a lockdown with channels that failed, or ended before all were tried |
| Failed | Nothing done, or a lock put back |
| Interrupted | The bot was killed in the middle: how many messages are gone isn't known. A lock or unlock: a later one took its place |

A normal stop lets running and waiting purges finish within the [shutdown
budget](architecture.md#shutdown-budget) and otherwise ends one between two requests, with its count. At
the next start, purges and slowmodes still `running` become `interrupted` and are posted; they aren't resumed.
Locks, unlocks and lockdowns are.

## Locks in the code

[ADR 0025](adr/0025-moderation-tools.md) §7 and §8.

- **A command only records** (`locks.go`). It writes the action and the lock's state (`applying`, `active`, `lifting`,
  `ended`) in one transaction, wakes the feeder, and waits up to 10 s for the result.
- **The feeder** (`lockwork.go`, job `locks`) is the only code that queues lock work, one item per channel. It runs at
  start, at a signal and every minute. It waits until the bot's member and the server's roles are cached: planned
  without them, a lock would shut staff out.
- **An item starts from what is there.** It reads the lock and the channel and makes what is missing. One that stopped
  anywhere is simply run again.
- **The plan** (`lockplan.go`) is stored before the first change. For each permission it holds the state before and the one
  set. A permission at neither is someone else's change and is left alone.
- **`unsure_until`.** A write without a clear answer may still land. The lock counts as made or ended only when a read a
  minute later finds the channel as it should be.
- **Locking again** (`lockScene.again`) plans from the channel as an unlock would leave it now, so the unlock gives back
  the same as before (`TestLockAgainPlan`).

A **lockdown** (`lockdown.go`) also only records: one row for itself and a lock per channel, marked with its
`lockdown_id`.

- A lock that was there before is held: it doesn't end while the lockdown lasts, and is let go at the end.
- `lockScene.public` picks the channels. A preview's `version` is a hash of their IDs, compared in the
  transaction that starts the lockdown.
- A transaction takes the lockdown's row before its locks' rows. An item changes only its own lock, and the feeder
  does the counting, so two items never wait for each other.
- Whoever sets `counted` in the row makes the post, so it is made once.

`TestLockStops` stops the bot before and after every step. `TestLockRestores` locks and unlocks random overwrites, with
random edits in between.
