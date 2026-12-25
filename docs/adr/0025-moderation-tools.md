# 0025. Moderation tools: temporary bans, purge, slowmode, locks, native cases, dashboard actions

- Status: Accepted
- Date: 2026-12-22
- Deciders: the maintainer

## Context

To replace a general moderation bot, the `mod` module needs temporary bans, bulk deletes, slowmode, channel locks, cases for
what staff do outside the bot, and the same actions on the dashboard. The hard part is what happens when the bot stops in the
middle, or Discord doesn't answer.

Two facts of Discord decide much of it. A ban's reason can be read back as it was sent. And a ban on a user who is already
banned succeeds, changes nothing, and appears nowhere, not even in the audit log.

What staff see is in [commands.md](../commands.md), [channels.md](../channels.md) and [cases.md](../cases.md); how the parts
fit together is in [architecture.md](../architecture.md).

## Options

- **Whose ban is about to be lifted**: cancelling the unban on ban events is wrong after an outage. Chosen: ask Discord at
  the end, and know the bot's own ban by a marker in its reason.
- **Order of ban, case and schedule**: with the ban first, a crash leaves a temporary ban that nobody ends. Chosen: the
  scheduled row first; whatever happens next, something looks at the ban later.
- **Running the schedule**: a row lock in Postgres held during a call to Discord guards against a second process, which a
  deployment never has. Chosen: one goroutine, a lock per user in memory, conditional writes.
- **Recording channel actions**: as cases, every reader of a case would have to expect a channel as the target. Chosen: a
  table of their own.
- **Locking a channel**: denying `@everyone` alone is ignored by every role the channel allows, and silences moderators.
  Replacing the whole list of overwrites loses edits others make. Chosen: change only the permissions a lock needs, one
  overwrite at a time, and remember each.
- **Lockdown**: taking Send Messages from the server's `@everyone` role is ignored by every role and channel that allows it.
  Chosen: a lock on each channel.
- **Native cases**: from the audit log's events alone, what happens while the bot is down is lost. Chosen: the events, and
  the audit log read for what they missed.

## Decision

### 1. Shared rules

- **One core per action**: a `Prepare…` with every check and a `Run` that acts. The command, the button and the dashboard's
  route call the same one ([ADR 0013](0013-dashboard-history-and-actions.md) §11).
- **Nothing is done before the answer is deferred.** If the final answer can't be delivered, the case or the channel's record
  says what was done.
- **"Refused" and "no answer" are different.** A refusal did nothing. Anything else may have taken effect and is never
  reported as nothing done. A little later the bot reads back once whether a ban, a kick, a timeout or their end took effect,
  anti-spam's too; found done, it goes on as if answered.
- **Every change of a stored state names the state it leaves.** If that matches no row, someone else was first.
- **The ban lock**: one per user, held over the calls to Discord and the records of whatever bans or unbans them, anti-spam's
  honeypot included. Its softban leaves a ban that is there already, which its unban would lift.
- **Posts follow the commit.** A crash between the two loses the post, never the record.

### 2. Temporary bans

The ban's reason starts with `Tempban <row id>`. A ban is **ours** if it carries the marker of the user's pending row. Every
ban command first reads the ban and brings the row in line with it (§3). If the ban can't be read, nothing is done.

| Command | Not banned | Banned, ours | Banned otherwise |
|---|---|---|---|
| `/tempban` | bans | moves the end | `Already banned.` |
| `/ban` | bans | makes it permanent | `Already banned.` |
| `/softban` | bans and unbans | `Already banned.` | `Already banned.` |
| `/unban` | `Not banned.` | lifts it | lifts it |

- **Banning**: the row, the DM, the ban, then a read of the ban, since another may have come first. Only a ban that is ours
  gets its case and its end.
- **For the first minute, no ban proves nothing.** Discord may carry it out late, and without its row it would never end. So
  a row that never saw its ban isn't cancelled before that; ban commands ask the moderator to try again.
- **Moving the end and making it permanent** call nothing on Discord. One transaction closes the old case, opens the new one
  and changes the row.
- A closed case stores how its ban ended and the later case's number, and its post shows it.

### 3. Ending temporary bans

One goroutine looks at the row that is due next. What fell due during a downtime ends at the start. A look reads the row and
the ban, and whether the bot itself has banned the user since, by anti-spam for example:

| Ban on Discord | Banned by the bot since | Before the end | From the end on |
|---|---|---|---|
| Ours | no | opens the case if there is none | lifts it |
| Ours | yes | now permanent | now permanent |
| Another | | now permanent | now permanent |
| None, no unban begun | | lifted by someone: closes the case | the same |
| None, an unban begun | | | the bot lifted it: finishes the records |
| Can't be read | | tries again | tries again |

- That an unban has begun is stored before the call and cleared if Discord refuses it, so a ban lifted by hand isn't taken
  for the bot's.
- A failed look is tried again at growing distances, up to an hour, without end. After three failures health and the mod log
  say so.
- A ban or unban in the audit log makes the loop look early. That only corrects what the dashboard shows sooner: what is
  lifted is decided at the end.
- With the module Off, bans and locks wait and end at the next start with it on. The page says so.

**The limit**: a ban that someone places outside the bot on top of a temporary one can't be seen by any means, and is lifted
with it. `/ban` makes such a ban permanent.

### 4. Channel actions, permissions and the queue

- **Every action is a row**, `running` before anything changes on Discord and finished once. A purge or slowmode still
  running at the start is marked interrupted: its result isn't known. Locks and lockdowns are taken up again.
- **One queue, keyed by channel**, for purges and lock work, so two never overlap in one channel. The answer waits a while
  for the result and otherwise says that it is queued.
- **The moderator and the bot both need the permission in that channel**, overwrites included. A thread is judged by its
  parent, and a private one also needs Manage Threads unless the command is used in it, because its members aren't cached. A
  lockdown acts on the whole server, so its capability alone decides.

### 5. Purge

- **What is deleted is fixed before anyone confirms it**: collecting picks message IDs, deleting takes those and no others.
  More than 50, *Purge to here* and every purge from the dashboard are shown first.
- When its turn comes the purge checks the permissions and the pins again. If either can't be read, it deletes nothing.
- It never takes pinned messages, a forum post's opening message, anything in the log channels, or messages near the 14 days
  after which Discord refuses a bulk delete.
- It stops at the first failure and says how many are confirmed.

### 6. Slowmode

One call, made where it was asked for, like a ban. It isn't on the queue.

### 7. Locks

A lock takes the four permissions to write and to open threads. In this order: the exempt roles (the scope `mod.lock_exempt`,
Staff by default) get an allow of what they or anyone the lock is for had, since staff may write through a member role that
the lock closes, and the bot of what it had; `@everyone` is denied; every other role the channel allows is set to neutral.
Unlocking gives back the other roles first, then `@everyone`, the exempt roles and the bot last, so staff can write
throughout.

- **The plan is stored before the first change**: for each overwrite and permission, the state before and the state set.
  Applying changes only what is still at its state before, lifting only what is still as the bot set it. So both can be
  repeated from any point, and **what someone else changed meanwhile stays as they set it**. If others than staff can still
  write then, the lock is reported as partial.
- **Locking a locked channel plans anew** from the channel as an unlock would leave it now, so the later unlock still gives
  back the original.
- **Commands only record what is wanted.** A lock is `applying`, `active`, `lifting` or `ended`. The feeder alone puts work on
  the queue and an item makes what is missing, so a lock is never refused because the bot is busy, and one that stopped
  anywhere is simply run again.
- **Only a refusal rolls back**, to what it was before: a lock made anew stays the lock it was. After a rate limit, an error
  or no answer the lock is tried again. A lift is tried without end: giving up would leave the channel closed.
- **A change without a clear answer may still land later**, even after its opposite. So a lock counts as made or ended only
  after a read at least a minute later.
- **What Discord allows, seen live**, is why the bot's own overwrite is set before the denies and taken back last. It refuses
  (403, 50013) dropping or deleting an overwrite that carries a permission the bot lacks. With Connect denied to the bot it
  can't change a voice channel's overwrites (403, 50001).
- Members without Manage Threads can't write in a locked thread, so for a thread Discord's own lock is enough.
- Discord takes an overwrite only whole. An edit of the same overwrite in the 100 ms or so between the bot's read and its
  write is lost.

### 8. Lockdown

- **Which channels**: those that people outside the exempt roles can see and write in, by one role or by two. Other bots'
  roles and overwrites for single members don't count, or a log channel would be locked.
- **Starting is one transaction** with a row and a lock for each channel; ending is another. The feeder does the rest, single
  locks first. The channels confirmed are compared, not their number.
- **A lock that was there before keeps its own end**, and only waits for the lockdown's.
- **It is over when it is ended**, not when every channel is open. A channel that can't be unlocked goes on by itself and
  doesn't block the next lockdown.
- It is refused when the server has no exempt role, since it would silence staff too.
- Moderators may start one, so that a raid doesn't wait for an admin.

### 9. Cases for native actions

A ban, unban, kick or timeout by a person or another bot opens a case with the audit log entry's ID, actor and reason.

- **Never the bot's own**: the action that caused the entry opened its case.
- **Exactly once**: the entry's ID is unique, and an entry already recorded takes no case number. The event opens the case at
  once. A job reads the log from a cursor for each kind, at the start, after lost events and every 15 minutes.
- **Bounds of the reading**: 1,000 entries a minute and seven days back. A gap longer than that is announced once. After a
  time Off, the reading starts at now: `modlog` has posted what happened meanwhile.
- **One post per action.** `main` hands `modlog` the interface `core.NativeCases`. While it is active, `modlog` doesn't post
  these actions, and `mod` posts their cases.
- **A raid by another bot** gets a case for every ban, but after five posts a minute the rest become one line.

### 10. The dashboard

- **For an action about a person, the target and the actor are both read from Discord**, never from the cache or the session.
  A gateway gap can leave the cache stale, and a session is too old for someone whose role was just taken away. If either
  can't be read, the action is refused. For a channel action or a case's reason the session's member is enough, at most 30 s
  old.
- **While timed out, a viewer can change nothing**, as Discord refuses their commands.
- **The dialog of an action about a person carries an ID, and its action is done once.** Sending it again repeats the answer,
  also when there was no clear one. Only what Discord refused may be tried again. The IDs are in memory, the last 256, and
  gone after a restart. A purge is safe by its preview instead, a lockdown by its version.
- What concerns a channel the viewer can't see is left out of every list, or is a number only.

### 11. Capabilities

`mod.purge`, `mod.channels` and `mod.lockdown` go to Moderators and to whoever holds the Discord permission, which is also
required. Purge and lockdown are dangerous. The exempt roles are edited with `access.manage`. The bot needs every permission a
lock sets, because Discord lets a bot set only those it holds itself.

### 12. After a crash

| Stopped | What happens |
|---|---|
| a temporary ban, before its ban | The first look finds none and cancels the row. The DM may have gone out. |
| after the ban, before its case | The look finds the marker and opens the case. |
| around the unban at the end | The next look lifts the ban or finishes the records. |
| `/ban`, before its case; `/softban`, between ban and unban | The ban stands without a case. |
| `/unban`, before its record | A temporary ban's case is closed as lifted; the unban has no case. |
| a purge | It is marked interrupted; how many messages are gone isn't known. |
| a lock or lockdown | It goes on where it was. |
| a native action, before its case | It is read from the audit log at the next start. |

## Consequences

- A temporary ban ends late rather than never. If Discord changed how it keeps reasons, temporary bans would become permanent,
  each with a post that says so.
- The ban list on Discord shows `Tempban <id>` before the reason.
- A lock is several calls, so for about a second a channel is half locked.
- Two bots that lock the same channel each restore what they saw. Run one of them.
