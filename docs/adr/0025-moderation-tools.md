# 0025. Moderation tools: temporary bans, purge, slowmode, locks, native cases, dashboard actions

- Status: Accepted (2026-12-22)
- Date: 2026-12-22
- Deciders: the maintainer

## Context

The bot warns, notes, times out, kicks, bans, softbans and unbans, by command only. To replace a
general moderation bot it lacks temporary bans, purge, slowmode, channel locks, a case for what
staff do outside the bot, and the same actions from the dashboard.

### What the code does today

- `mod.runMember` holds the checks, then defers, then `act` calls Discord and opens the case. **The
  case comes after the Discord call**: an action whose case fails stands without one.
- `scheduled_actions` (migration 00003) has no code; `architecture.md` prescribes how to claim it.
- `cases.active` is written by nothing: every case is `true`. The case search's `Active` filter
  means running timeouts, by `expires_at`.
- `/ban` refuses a banned user (`Already banned.`); `/softban` doesn't look.
- A native ban, unban, kick or timeout, or another bot's, opens no case. `modlog` posts it to the
  mod log and records bans, unbans and kicks in `member_events`. The source `audit` and the unique
  `cases.audit_entry_id` exist and nothing writes them.
- The dashboard only reads. ADR 0013 designs its actions (§9, §11, slices 8–10, 24a–24c); none is
  built. A dashboard request has 15 s.
- disgo's `MemberPermissionsInChannel` ignores the parent's overwrites for a thread.

### What Discord does

Tested on a server with the bot's token:

- `GET /bans/{user}` returns the ban's reason as it was sent.
- **A ban on a user already banned** answers 204, keeps the first reason and writes no audit log
  entry. Nothing on Discord shows it.

## Options

| Question | Options | Chosen |
|---|---|---|
| **A.** Whose ban is about to be lifted | 1. cancel the unban on ban and unban events: wrong after an outage. 2. Ask Discord then: the ban's reason starts with a marker naming the scheduled row. A ban on top is invisible (above), so the bot's own later `ban` cases are read too. | 2 |
| **B.** Order of ban, case, schedule | 1. ban first: a crash leaves a temporary ban nobody ends. 2. schedule, ban, case: a crash leaves a row whose ban can be checked. | 2 |
| **C.** Running the schedule | 1. `FOR UPDATE SKIP LOCKED` across the Discord call: a transaction open as long as a rate limit, against a second process the deployment never has. 2. one goroutine, an in-memory lock per member, conditional writes. | 2 |
| **D.** Recording channel actions | 1. cases with a channel as target: every reader takes `target_id` for a user. 2. a table of their own. | 2 |
| **E.** Locking a channel | 1. deny on `@everyone`: roles the channel allows ignore it, and moderators are silenced. 2. replace the overwrite list: loses edits made to other roles. 3. change only the permissions a lock needs, one overwrite at a time, remembering each. | 3 |
| **F.** Lockdown | 1. take Send Messages from `@everyone`'s server role: roles and channels that allow it ignore it. 2. lock every channel through E3. | 2 |
| **G.** Purge | 1. in the interaction: a shutdown or a rate limit cuts it. 2. on an `actionq` keyed by channel ([ADR 0014](0014-action-queue.md) §1). | 2 |
| **H.** Native cases | 1. from the audit entry event only: loses what happens while the bot is down. 2. the event, and the audit log read for what it missed. | 2 |

## Decision

The options above. All of it belongs to the `mod` module.

### 1. Shared rules

- **One core per action.** Every action is a `Prepare…`/`Run` pair (ADR 0013 §11), called by the
  command, the button and the dashboard route.
- **Act only after a successful deferral.** An answer that can't be delivered afterwards is logged;
  the case or the channel record says what was done.
- **Failures are classified** by `discorderr`. A *definite* one (refused or rate limited) did
  nothing. Any other may have taken effect and is never reported as "nothing done".
- **State changes are compare-and-set.** Every `UPDATE` of a scheduled row, lock or channel record
  names the state it leaves (and the end, where that matters). No row back means someone else was
  first: the writer rolls back and reads again.
- **The ban lock.** `mod` keeps one mutex per user with a ban action in progress (`/ban`, `/softban`,
  `/tempban`, `/unban`, their routes, the unban loop), dropped when unused, held across the Discord
  calls and the bookkeeping. Waiting for it ends with the caller's context.
- **Posts follow the commit.** A crash between them loses the post, never the record, as today.
- **One clock**: the module's `now` writes and compares every scheduled time.

### 2. `/tempban`

`/tempban <user> <duration> [reason] [delete_messages] [dm]`, under `mod.ban`, with `/ban`'s target
rules. Duration: 1m to 365d.

**The marker.** The ban's audit reason is `Tempban <row id> · By <moderator>: <reason>`, cut to 512
characters. A ban is **ours** when its reason is `Tempban <row id>` or starts with that and a space.

**Every ban command starts the same way**: under the ban lock it reads the ban and the user's pending
row, and settles the row by §3's table. If the ban can't be read, nothing is done. Then:

| Command | Not banned | Banned, ours | Banned otherwise |
|---|---|---|---|
| `/tempban` | bans, below | moves the end | `Already banned.` |
| `/ban` | bans, as today | makes it permanent | `Already banned.` |
| `/softban` | as today | `Already banned.` | `Already banned.` |
| `/unban` | `Not banned.` | lifts it | lifts it |

**Banning** for a time:

1. Insert the row: `run_at` = now + duration, no case, first look in one minute. If that fails,
   nothing is sent or banned.
2. Send the DM with an *Ends* field, then ban.
3. Read the ban again, since another ban may have come first:
   - *ours*: one transaction opens the `tempban` case (`expires_at` = `run_at`), sets the row's
     `case_id` and moves its look to `run_at`. `Case 45: temporary ban, DM sent.` If it fails, the
     look opens the case: `Case not opened: temporary ban done.`
   - *another*: the row is `cancelled`. `Already banned.`, with `DM sent.` if it was.
   - *none*: Discord may not show it yet, so as without an answer (4).
4. A definite refusal of the ban cancels the row: `Temporary ban failed: missing permissions.` No
   answer to the ban or to the read: `No answer from Discord. Checking.`, and the look settles it.
5. **Until that first look, no ban proves nothing**: Discord may carry the ban out late, and with the
   row gone it would never end. A row without a case is never cancelled for a missing ban before then:
   every ban command answers `Checking an earlier ban. Try again in a minute.`, and a look woken early
   waits. A ban that lands later still is permanent.

**Moving the end**: one transaction closes the old case, opens a new `tempban` case and points the row
at it with the new `run_at`, attempts and `started_at` cleared. No Discord call, no DM. `Case 46:
temporary ban, end changed.`

**Making it permanent**: one transaction cancels the row, closes the `tempban` case and opens a `ban`
case. No Discord call; `delete_messages` has no effect. `Case 47: ban, was temporary.`

**`/unban`** lifts first, then one transaction cancels the row, closes the `tempban` case and opens
the `unban` case. If that fails or Discord doesn't answer, the row is due at once.

**Closing a case.** `cases.Service.Close(ctx, q, id, end)` sets `active = false` and stores how the
ban ended in `extra`: `over`, `lifted`, `changed` or `permanent`, with the later case's number if
there is one. The post, refreshed, shows it instead of the expiry: `Ended: Permanent, case 47`. Only
`tempban` cases are closed.

### 3. Ending temporary bans

Migration (owner `mod`) on `scheduled_actions`: `wake_at TIMESTAMPTZ NOT NULL` with the due index on
it, `started_at TIMESTAMPTZ` (the bot is lifting the ban), `unban` the only `action`. The payload
holds the marker, reason, moderator and source, so a look can open the case.

**The loop** is one goroutine in `mod`. It takes the pending row with the oldest `wake_at` at or
before now, due ones (`run_at` passed) first, and looks at it, with 30 s. Then it sleeps until the
next `wake_at`, a signal or one minute; while a global rate limit lasts it waits. Start is the same
query, so what fell due during downtime ends at once.

**A look**, under the ban lock (if held, again in 5 s), reads the row, the ban, and whether the user
has a **newer ban case**: action `ban` (a finished softban leaves no ban), source other than `audit`, opened after the row
was inserted (both by the database's clock). That is a ban by the bot itself on top, anti-spam's included, read from the shared
`cases` service.

| Ban on Discord | Newer case | Before `run_at` | From `run_at` |
|---|---|---|---|
| Ours | no | open the case if the row has none; look again at `run_at` | the same; set `started_at`, unban, finish |
| Ours | yes | now permanent | now permanent |
| Another | | now permanent | now permanent |
| None, `started_at` empty | | lifted outside: `cancelled`, close the case (`lifted`); without a case, only from the first look on | the same |
| None, `started_at` set | | can't happen: a new end clears it | finish: the bot lifted it and stopped before recording it |
| Can't be read | | retry | retry |

- *Now permanent*: one transaction cancels the row and closes the case (`permanent`); then the post
  `Temporary ban now permanent.` No unban.
- *Finish*: one transaction marks the row `done`, closes the case (`over`) and opens an `unban` case
  (moderator: the bot; reason `Temporary ban ended: case 45`; source `expiry`, new in the `CHECK`).
  No DM: they share no server with the bot.
- *A definite refusal of the unban* clears `started_at`, so a later unban by hand isn't taken for the
  bot's.
- *A failed look* comes back after 1, 2, 4 … 60 minutes, without end.
- `audit` cases don't count as newer: Discord writes no entry for a ban on top, so one opened after
  the row is about an earlier ban, recorded late.

**The limit.** A ban placed outside the bot on a user the bot has temporarily banned can't be seen by
any means. It is lifted at the end with ours. To make such a ban permanent, use `/ban`.
A honeypot softban of a banned user lifts whatever ban they have, a temporary one too, as before.

**Looking early.** An audit entry *ban added* or *ban removed*, from the event or §9's reading, sets
`wake_at = now` on the user's pending row and signals the loop. After a look, `wake_at` is written
only if it still has the value the look started from. A missed entry only delays what the dashboard
shows; what is lifted is decided by the look at `run_at`.

**Failures** show in health: Degraded with `<n> temporary bans couldn't be ended` once a row has failed three times, and
one mod-log post at the third.

**Module Off**: due unbans, locks and lockdowns wait and end at the next start with the module On.
`mod`'s `offNote`: `Temporary bans and locks don't end while off.`

### 4. Channel records, permissions and the queue

**Table `mod_channel_actions`** (owner `mod`): one row per purge, slowmode, lock, unlock and
lockdown, kept.

```sql
CREATE TABLE mod_channel_actions (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id     BIGINT      NOT NULL,
    channel_id   BIGINT,     -- NULL for a lockdown
    action       TEXT        NOT NULL CHECK (action IN ('purge', 'slowmode', 'lock', 'unlock', 'lockdown', 'lockdown_end')),
    moderator_id BIGINT      NOT NULL, -- the bot for a timed end
    source       TEXT        NOT NULL CHECK (source IN ('bot', 'dashboard', 'expiry')),
    reason       TEXT,
    state        TEXT        NOT NULL CHECK (state IN ('running', 'done', 'partial', 'failed', 'interrupted')),
    ends_at      TIMESTAMPTZ, -- a timed lockdown's end
    details      JSONB       NOT NULL DEFAULT '{}'::jsonb,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at  TIMESTAMPTZ,
    CHECK ((state = 'running') = (finished_at IS NULL))
);
CREATE INDEX mod_channel_actions_guild_idx   ON mod_channel_actions (guild_id, id DESC);
CREATE INDEX mod_channel_actions_channel_idx ON mod_channel_actions (guild_id, channel_id, id DESC);
CREATE UNIQUE INDEX mod_channel_actions_lockdown_idx ON mod_channel_actions (guild_id)
    WHERE action = 'lockdown' AND state = 'running';
```

A row is inserted `running` before anything changes on Discord and finished once, from `running`.
Each finished row is one mod-log post (channel, moderator, reason, result). At start, purges and
slowmodes still `running` become `interrupted`: `running` means the bot stopped before it knew the
result. Locks and lockdowns resume (§7).

**The queue**: one `actionq.Queue` in `mod`, keyed by channel: 4 workers, 64 items, 1 MiB, 2 minutes
an item. Purges and lock work run on it, so two on one channel never overlap. `mod` becomes a
`Drainer`. The command waits up to 40 s for the result and answers `Queued.` without one; the route waits 10 s
and answers `{running: true}`, and the dashboard polls the row.

**Who may act where.** Besides the capability, the actor needs View Channel and the action's
permission **in that channel**, from the cache: Manage Messages for a purge, Manage Channels for
slowmode and lock, Manage Threads for either in a thread.

- For a thread they are computed **on its parent**. A private thread also needs Manage Threads,
  unless the command was used inside it: membership isn't cached.
- The bot's own permission is checked the same way, with Connect in voice and stage channels, where
  denying it denies the rest too.
- Refusals: `Missing here: Manage Messages.`, `Bot lacks Manage Messages here.` The owner and
  Administrators pass.
- A lockdown acts server-wide: `mod.lockdown` alone decides.

### 5. Purge

`/purge [count] [member] [only] [contains] [before] [after]`, in the current channel, thread or forum
post, under the new `mod.purge`.

| Option | Meaning |
|---|---|
| `count` | How many **matching** messages to delete, newest first: 1 to 500. Required without `after`. |
| `member` | By this user, in the server or not. |
| `only` | `Bots` (webhooks included), `Links` (`http://`, `https://`, `discord.gg/`) or `Attachments`. |
| `contains` | Text, 1 to 100 characters, ignoring case. |
| `before`, `after` | A message link or ID of this channel, itself kept. |

Filters combine and also look in forwarded messages. **Purge to here**, a message command, takes the
message and everything after it, no filters; more than 500 is refused (`Over 500 messages.`).

**Collecting** (`Prepare`, after the deferral) reads pages of 100 newest first, at most 1,000
messages, and stops at the count, at `after`, or at 14 days less 15 minutes. It never picks pinned
messages, a forum post's opening message, or system messages Discord refuses to delete
(`MessageType.Deleteable`). The IDs are fixed here, so later messages are never touched. The answer
says `Older than 14 days: kept.` or `Scanned: 1,000.` when one of those ended the search.

**Confirming.** More than 50 messages, every *Purge to here* and every purge from the dashboard are
shown first: `Delete 340 messages, 14:02 to 15:10?` The IDs wait in memory (50 previews, 10 minutes,
once, for the member who made them). The press checks the capability and the channel again. After a
restart or too late: `Expired.` A message edited after the preview is deleted all the same.

**When its turn comes**, up to 12 minutes after the preview, the purge looks again before the first
chunk: at the moderator's and the bot's permissions, from the cache, and at the channel's pins, from
Discord. Messages pinned meanwhile are dropped, so asked and deleted differ. Anything refused, or pins
that can't be read: nothing is deleted, the row is `failed` with its cause.

**Deleting** (`Run`) is one queue item: chunks of 100, the last two evened out so none is a single
message; a lone message uses the single delete. It stops at the first failure. `Purge: 340 deleted.`,
`Purge: 200 of 340 deleted. Missing permissions.` (`partial`), or, for a chunk without an answer,
`200 of 340 confirmed.` The row records asked, deleted, scanned, filters, and first and last message
ID. A full queue refuses it: `Busy. Nothing done.`, row `failed`.

**Refused in the log channels** (`shared.log_*`) and their threads: `Log channel.`

The message log posts each bulk delete as today: a purge of 500 is five transcripts. The mod log has
the purge's own post.

### 6. Slowmode

`/slowmode <delay> [channel]`, under the new `mod.channels`: 0 to 6h, whole seconds; on a forum it
limits new posts. One call, made in the interaction or request like a ban, not on the queue.
`Slowmode: 30s.` An archived thread is refused (`Archived.`).

### 7. Locks

`/lock [for] [reason] [channel]` and `/unlock [channel]`, under `mod.channels`; `for` is 1m to 28d.
Channels: text, announcement, forum, media, voice and stage chat, and threads; no categories.

```sql
CREATE TABLE mod_channel_locks (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id     BIGINT      NOT NULL,
    channel_id   BIGINT      NOT NULL,
    state        TEXT        NOT NULL CHECK (state IN ('applying', 'active', 'lifting', 'ended')),
    plan         JSONB,      -- NULL until read from Discord
    action_id    BIGINT      NOT NULL REFERENCES mod_channel_actions (id), -- what asked for the current work
    lockdown_id  BIGINT      REFERENCES mod_channel_actions (id),
    ends_at      TIMESTAMPTZ, -- NULL in a lockdown, which has its own
    attempts     INTEGER     NOT NULL DEFAULT 0,
    last_error   TEXT,
    next_try_at  TIMESTAMPTZ NOT NULL,
    unsure_until TIMESTAMPTZ, -- until when a change without a clear answer may still land
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX mod_channel_locks_one_idx ON mod_channel_locks (guild_id, channel_id) WHERE state <> 'ended';
```

**The four permissions**: Send Messages, Send Messages in Threads, Create Public Threads, Create
Private Threads. Locking changes, in this order:

1. **Exempt roles**, those of the new scope `mod.lock_exempt` (*Write in locked channels*, Staff by
   default): allowed those of the four that a member with only that role had before and those
   that anyone the lock is for had, whether or not the role itself can view the channel: staff who see
   it or write by a member role keep writing. For someone who can't see it the allow does nothing.
2. **The bot**, by a member overwrite, the same way.
3. **`@everyone`**: denied all four.
4. **Every other role** the channel allows any of the four: set to neutral.

Unlocking goes 4, 3, 1, then the bot's own overwrite last, so staff and the bot can write throughout.
Overwrites for single members stay. If nobody outside the exempt roles could write, nothing changes:
`Already locked.`

**The plan** holds, per overwrite, whether it existed and, per permission, its state before (allow,
deny or neutral) and the state set. It is stored before the first change. Then, per permission:

- *applying* sets those still at their state before;
- *lifting* puts back those still as the bot set them;
- one at neither was changed by someone and stays. The answer counts it: `Locked. 1 changed since:
  kept.`, `Unlocked. 1 changed since: kept.` If others than the exempt roles can still write then, by
  any role, the lock is `partial`: `Partly locked. 1 changed since: kept.`, and the channel isn't told.

**Locking again** an active lock plans anew, from the channel as an unlock would leave it now, and
stores that as the plan. It closes what a category's sync or a deleted overwrite opened, also
permissions that were denied before the lock and so weren't in its plan, and the unlock gives back the
same as before. A permission someone allowed since stays, unless it was allowed before the lock too;
one the old plan didn't change is left out of the new one, so that the unlock keeps it however it is
set by then.

So both can be repeated from any point. The channel is read again right before each `PUT` and every
other permission is sent back as just read; an edit of the same overwrite between that read and the
`PUT`, some 100 ms, is lost. An overwrite the bot created is deleted if it ends up empty. A deleted
role or overwrite is skipped.

**Threads**: the plan is the thread's own `locked` flag. An archived thread can't be locked; one
archived meanwhile is opened again by the unlock.

**States.** Every line is one transaction; work on Discord is done only by the queue's item.

| From → to | When | Condition | Crash before | Crash after |
|---|---|---|---|---|
| — → `applying` | `/lock`, lockdown | no lock on the channel | nothing happened | the feeder locks it |
| `applying`, plan stored | the item has read the channel | still `applying`, no plan | read again | the same plan is applied |
| `applying` → `active` | all changes made | still `applying` | applied again, nothing left to do | locked; `Locked.` in the channel may be missing |
| `applying` → `ended` | nothing to change, or channel gone | still `applying` | read again | done |
| `applying` → `lifting` | Discord **refused** a change | still `applying` | refused again | what was changed is put back |
| `applying` → `active` | the same, of a lock that was active before | still `applying` | refused again | locked as far as it was, with the new end, which the answer names; the row `failed` |
| `active` → `applying` | `/lock` | still `active` | locked as it was | closed again |
| `applying`, `active` → `lifting` | `/unlock`, lockdown end | in either | still locked | the feeder unlocks it |
| `applying`, `active` → `lifting` | the end has come | in either, `ends_at <= now` | the next sweep | the feeder unlocks it |
| `lifting` → `applying` | `/lock`, lockdown | still `lifting` | goes on unlocking | locked again with its original plan |
| `lifting` → `ended` | all put back, or channel gone | still `lifting` | lifted again, nothing left to do | done; `Unlocked.` may be missing |

- Every change of state clears `attempts` and makes the lock due now. One that a command asks for also
  moves `action_id` to its row; a `lock` or `unlock` row it replaces, if still `running`, becomes
  `interrupted`. Reaching `active` or `ended` finishes a `lock` or `unlock` row, a refusal ends it as
  `failed` (`Lock failed: missing permissions.`). A `lockdown` row is only finished by §8.
- **Only a refusal rolls back.** A rate limit, a server error or no answer stays `applying` and is
  tried again after 1, 2, 4 … 60 minutes, at its end at the latest. A failed lift, a rollback too, backs
  off the same way, without end: giving up would leave the channel closed. The running row holds the
  last cause. The third failure in a row is posted in the mod log with its cause (`Unlock failing:
  #general, missing permissions.`), and health shows how many keep failing, and why.
- An attempt that fails sets when the next comes only if no command did meanwhile, so `/unlock` during
  one is followed at once.
- An item still at work when the state turns finishes its changes; its own transition then fails and
  the next item, after it on the same channel, does the opposite.
- **A change without a clear answer may still land later**, even after the opposite one. So `active` and
  `ended` also need a read at least a minute after it (`unsure_until`); a start sets that on every
  `applying` and `lifting` lock with a plan, as the bot may have stopped during a write.
- An unlock with permissions changed by someone meanwhile is `done`: it
  left nothing undone. A lock with nothing to change is `failed`, cause `already`.

**The feeder** is the only code that queues lock work: at a command's signal, when an item finishes,
at start and every minute. It takes `applying` and `lifting` locks whose `next_try_at` has passed,
single locks before a lockdown's, skips those already queued or running, and keeps at most 16 in the
queue. Before that it turns locks whose end has come to `lifting` in one `UPDATE`, with an `unlock`
row (source `expiry`) each, and ends the `lock` row of one still `applying` as
replaced. So a timed lock ends up to a minute late. A lock is never `Busy`: it is `Queued.` and will
happen.

**Repeats.**

| | `applying` | `active` | `lifting` | none |
|---|---|---|---|---|
| `/lock` | changes the end (`for`, or none), if still so: `Lock end changed.` | closes it again, with the new end | locks again | locks |
| `/lock`, in a lockdown | `Lockdown running.` | `Lockdown running.` | locks again, alone | locks |
| `/unlock` | unlocks, and takes it out of a lockdown | the same | tries again now: `Unlocking.` | `No lock.` |

A single lock says so in the channel: `Locked.` or `Locked until <time>.`, and `Unlocked.`

### 8. Lockdown

`/lockdown start [for] [reason]` and `/lockdown end`, under the new `mod.lockdown`.

- **Which channels**: every text, announcement, forum, media, voice and stage channel where
  `@everyone` or any role outside `mod.lock_exempt` can both see and write. At most 500.
- **Start** shows `Lock 84 channels?` The press writes, in one transaction, the `lockdown` row
  (`running` while it lasts) and an `applying` lock per channel. Of channels already locked:
  - one being unlocked is locked again, by the lockdown;
  - one that would end before the lockdown becomes the lockdown's, so it doesn't open midway;
  - any other keeps its own lock.

  A crash before the commit: nothing happened. After it: the feeder continues.
- **The count**: once none of its locks is `applying`, one conditional `UPDATE` stores the numbers
  in the row, and whoever made it posts `Lockdown: 82 locked, 2 failed.` (failed: its locks rolled
  back by a refusal). Each item and each sweep tries it while the lockdown lasts, so a crash before
  it only delays it. The answer to the press is `Lockdown: 84 channels.`
- **End**, by command or, for `for`, by the feeder's sweep: one transaction finishes the `lockdown`
  row if still `running`, writes the `lockdown_end` row and turns its `applying` and `active` locks to
  `lifting`. The lockdown is over then: a channel that can't be unlocked keeps failing on its own and
  doesn't block the next lockdown, which takes it over.
- **One at a time**, by the unique index: `Lockdown running.`
- Answers and posts give numbers. The failed channels are on the dashboard's Active page, those the
  viewer can't see as a number only.
- Channels created during it aren't locked, and invites aren't paused.
- Health shows `Lockdown: 84 channels` while it lasts.
- *Amended (`mod-lockdown`):*
  - **A lock there before keeps its own end**, whenever that is, and only waits for the lockdown's: taken over,
    it would have been opened by the end though its moderator had asked for longer. Its
    `lockdown_id` is the lockdown's, its `action_id` its own.
  - **Which channels**: seeing and writing may come from two roles. Other bots' roles and
    single members' overwrites don't count, else a log channel another bot writes in would be locked.
    A channel the bot has no permission to lock isn't tried, but shown before and counted as failed.
  - **The press compares the channels, not their count** (`version`): one created and one deleted
    leave the count as it was.
  - **`lockdown_end` stays `running`** until its channels are unlocked, for its post to say how many.
  - `Unlock failing` is posted once per lockdown, not per channel, with how many fail.
  - **Refused without staff roles** (`No staff roles.`): no exempt role that exists, so staff would be
    silenced too. A starter without one is told, and may.
  - **A lock there before whose channel is open** by the rule above is made again (`relocked`) with its
    own action, plan and end, as `/lock` on it would, and counts as one of the lockdown's.
  - **A lock that ends open**, by what someone allowed meanwhile, stays `active` with the `failure` `open`, and
    counts as failed.
  - **An older version finishes the `lockdown` row** with the first of its locks. The feeder, a start and an
    end first set such a row, with locks still `applying` or `active`, back to `running`.
  - `/lockdown end` without a lockdown makes the locks an ended one is still lifting due at once.

### 9. Cases for native actions

A ban, unban, kick or timeout made outside the bot, by a person or another bot, opens a case.

- **What**: the audit entries `modlog` posts today, read by the same parser, moved to
  `internal/auditlog`:

  | Entry | Case |
  |---|---|
  | Member ban add, ban remove, kick | `ban`, `unban`, `kick` |
  | Member update setting a timeout end later than the entry | `timeout`, with that end; a changed end is a new case, as with `/timeout` |
  | Member update clearing the timeout | `untimeout` |

  A timeout that runs out writes no entry and opens no case. Another bot's softban is a ban and an
  unban. Prunes and AutoMod's own timeouts have entries of their own type and open none.
- **The case**: source `audit`, the entry's ID, its actor as the moderator (another bot counts like a
  person; an entry without an actor shows `Unknown`) and its reason. No DM. Embeds and the dashboard
  show the time in the entry's ID; `created_at` stays the insert, which the search's number bounds
  rely on. Anti-spam's strikes count only its own source, so these are never strikes.
- **Never the bot's own**: entries whose actor is the bot are skipped, since the command or anti-spam
  that acted opened the case. Until READY has given the bot's own ID, nothing is opened; the reading
  makes up for it.
- **Exactly once**, by the unique index on `audit_entry_id`. The numbering statement takes no number
  for an entry already recorded, so a replayed event or a second reading opens nothing. (`ON CONFLICT
  DO NOTHING` alone would use one up.) Of two at the same moment one hits the index and rolls back,
  number included: the handler takes that as recorded, a reading repeats its page.
- **From the event**: the handler inserts the case and wakes a pending unban (§3) in one transaction,
  within the handler's 2 s. No Discord call. A crash or a database error before the commit leaves the
  entry to the reading.
- **From the audit log**: table `mod_audit_cursors (guild_id, action_type, last_id)`. A job reads each
  of the four entry types forward from its cursor, 100 at a time: at start, after dropped events
  (`EventsDropped`) and every 15 minutes, which covers a gateway gap. Each page is one transaction of
  its cases and the cursor; a crash repeats at most a page. The event never moves the cursor. A
  reading starts one minute before the cursor, for entries that showed up late.
  - **Bounds**: 1,000 entries a minute (10 requests, the types in turn), the rest in the next; never
    further back than 7 days. If the cursor was older, one post: `Native actions before <date>: not
    recorded.`
  - *Amended (`mod-native-cases`):* only the start of a reading goes back the minute; the next pages, in the
    next minute too, go on after the last entry read. Starting each minute's pages a minute back, more
    than 1,000 entries in a minute would be read over and over. A reading of a type ends at an empty
    page and leaves its cursor 5 minutes before that page's request, or at its last entry if that is later: a
    quiet server's cursor would otherwise grow older than 7 days and announce a gap that isn't one. The
    5 minutes allow for a clock that runs ahead of Discord's.
  - The 7 days count from the start of a reading. One that keeps failing while the bot runs goes on where
    it was, so after more than 7 days of that, cases older than 7 days open and nothing is announced.
  - A failed request or page is tried again after 1 minute, then 2, 4, up to 15, and at once when View
    Audit Log is back; a failed handler has the log read at once, as dropped events do.
  - No cursor yet, or the module back from Off or Down (`Resume`): it starts at now. History isn't
    imported, and `modlog` has posted what happened meanwhile. A cursor set to now is written one
    minute ahead, so the overlap adds nothing older.
- **One post per action.** `modlog` and `mod` don't know each other. `main` hands `modlog` the
  consumer interface `core.NativeCases` (`Active() bool`): true while `mod` runs On with the setting
  on. Then `modlog` posts no ban, unban, kick or timeout, and `mod` posts the case. Otherwise `modlog`
  posts as today. `member_events` is `modlog`'s either way.
- **A raid by another bot**, hundreds of bans: every one gets its case. Per actor and action, the
  first 5 posts in a minute are the cases' own; the rest become one post at the end of that minute:
  `Ban: 240 cases, 101 to 340.` A case without a post of its own is one `cases` already allows. The
  groups are counters: at most 64, further actors share one per action. A normal stop posts them; a crash loses the
  open counts, not the cases.
- **With temporary bans**: a native unban opens its `unban` case and ends the temporary ban as
  `lifted`; a native ban after it opens its `ban` case and makes it `permanent` (§3's table).
- **The setting**: `mod.native_cases`, *Native cases*, on by default, in a new settings group `mod`
  with its page. While off, the cursors follow the clock once a minute, so turning it on starts from
  then. The entry that arrives as it is switched may be posted twice or not at all.
- **The limit**: a ban on a user already banned writes no entry, so it opens no case.
- Without View Audit Log neither events nor readings come: health is Degraded with `Native cases:
  missing View Audit Log`.

### 10. The dashboard

**Member actions** (ADR 0013 §11): `POST /api/m/mod/members/{user}/{action}` for warn, note, timeout,
untimeout, kick, ban, softban, tempban and unban. The *Actions* menu is on the member page and on a
case; an action the viewer may not take isn't listed. *Edit reason* is on the case. A call without a
clear answer is `502` `discord_no_answer`, and the page reads its lists again.
Every one carries its dialog's random ID and is done once per ID (kept in memory); a call without a
clear answer counts as done, so sending it again only repeats that answer. For another try the
moderator opens the dialog anew.

**The target** is always read from Discord (`GetMember`), never the cache, which a gateway gap can
leave stale. *Unknown Member* means not in the server; any other failure refuses (`503`
`discord_unavailable`). Unban needs no member.

**The actor** of an action about a person is read from Discord too (`GetMember` of the viewer), as a
command's interaction brings its member: a session up to 30 s old would let someone whose role was just
taken away still ban. The capability with its Discord permission, a timeout, the hierarchy,
`mod.protected` and "not for yourself" are checked on that member; unreadable is `503`. For a channel
action or a reason the actor is the session's member, refreshed within 30 s before every change (ADR
0018 §8). The refresh also
stores the member's timeout end: **while timed out, every change on the dashboard is refused** (`403`
`timed_out`), as Discord refuses their commands.

**Active** (`/m/mod/active`), under `mod.cases.view`:

| Route | What | Button |
|---|---|---|
| `GET /active/timeouts` | from the member cache, native ones included (ADR 0013 §9), at most 200; the newest timeout case with that end | *Untimeout* |
| `GET /active/bans` | pending unbans by `(run_at, id)`, keyset: member, case, end, the last failure's cause | *Unban* |
| `GET /active/channels` | locks not ended, at most 500: end, state, lockdown, last error | *Unlock* |

The buttons call the member and channel routes under their own capabilities. The member page gets an
*Active* panel.

**Channels** (`/m/mod/channels`): the channels the viewer can see, with delay and lock, and *Slowmode*,
*Lock*, *Unlock*, *Purge*; *Lockdown* on top; *History* below (`mod_channel_actions`, keyset, filters
channel, moderator, action). A purge links to the Messages page for its channel and time.

| Route | Needs |
|---|---|
| `GET /channels`, `GET /channel-actions` | `mod.cases.view` |
| `POST /channels/{id}/purge/preview` `{count?, member?, only?, contains?, before?, after?}` → `{token, count, from, to, kept}`; `…/purge` `{token}` | `mod.purge` |
| `POST /channels/{id}/slowmode` `{delay}`, `…/lock` `{for?, reason?}`, `…/unlock` | `mod.channels` |
| `POST /lockdown/preview`, `POST /lockdown` `{for?, reason?, version}`, `POST /lockdown/end` `{id?}` | `mod.lockdown` |

A lockdown whose channel count changed since the preview is `409`. Rows of a channel the viewer can't
see are left out of every list.

### 11. Capabilities and permissions

| Capability | Covers | Default | Discord permission | Flags |
|---|---|---|---|---|
| `mod.ban` | also `/tempban` and Active's *Unban* | as today | as today | as today |
| `mod.purge` | `/purge`, *Purge to here*, its buttons, Purge | Moderators + hand | Manage Messages, required | dangerous |
| `mod.channels` | `/slowmode`, `/lock`, `/unlock` | Moderators + hand | Manage Channels, required | |
| `mod.lockdown` | `/lockdown`, its button, Lockdown | Moderators + hand | Manage Channels, required | dangerous |

Moderators and whoever has Manage Channels may start a lockdown, so a raid doesn't wait for an admin.
The scope `mod.lock_exempt` is edited with `access.manage`; `access.Service` gains `Roles(scope)
[]snowflake.ID`, since a lock needs roles, not a member.

`mod` declares View Audit Log, View Channels, Read Message History, Manage Messages, Manage Channels,
Manage Roles, Manage Threads, Send Messages, Send Messages in Threads, Create Public Threads and
Create Private Threads, each with the slice that uses it. Discord lets a bot set in an overwrite only
permissions it holds. Connect is checked per channel, not declared.

### 12. Crashes and hard cases

§7's table covers locks; the other state changes:

| Stopped | What happens |
|---|---|
| `/tempban`, before the row | Nothing. |
| after the row, before the ban | The first look finds no ban: `cancelled`, no case. The DM may have gone out. |
| after the ban, before its case | The look finds the marker and opens the case. |
| at the end, before the unban | `started_at` is set, the ban still ours: lifted at the next look. |
| after the unban, before its record | No ban and `started_at` set: finished. |
| moving the end, making it permanent | One transaction: all or nothing. |
| `/ban`, after the ban, before its case | The ban stands without a case, as today. |
| `/softban`, between ban and unban | The user stays banned without a case, as today. |
| `/unban`, after the unban, before its record | The look closes a temporary ban as `lifted`; no `unban` case. |
| purge, before the first chunk or between two | `interrupted`; the row doesn't say how many. A normal stop ends at a chunk and does. |
| slowmode, before or after the call | `interrupted`; the channel shows the delay. |
| native action, before its case | Read from the audit log at start. |

| Case | What happens |
|---|---|
| Anti-spam bans on top of a tempban | Its `ban` case makes it permanent. If that case couldn't be opened, or isn't yet as the end comes, the ban is lifted. |
| Discord or the database down for hours | Looks and lifts back off to once an hour; health is Degraded. The same after losing Ban Members. `/tempban` does nothing without its row. |
| Hundreds of tempbans end together | One after another at the rate Discord allows. |
| Target has left | `/tempban` works by ID, DM off, no roles to compare, as `/ban` today. |
| Two purges of one channel | One after the other; messages already gone don't count as failures. |
| Raid during a purge or lockdown | Anti-spam has its own queue; 4 workers leave room under Discord's global limit. |
| Another bot locks the same channel | Each restores what it saw. Run one of them. |

**Memory**: the queue ≤ 1 MiB, previews < 1 MiB, ban locks and native counters < 100 KiB each. About
2 MiB with every bound full.

## Consequences

- The bot covers temporary bans, purges, slowmode, locks and lockdown, and holds the history of what
  is done outside it. Staff can do and undo all of it from the dashboard.
- A temporary ban ends late rather than never. The one ban lifted by mistake is one on top of it
  that the bot has no case of.
- `cases` gains `Close`, the source `expiry` and its first `audit` cases; `cases.active` gets a
  meaning for temporary bans.
- `mod` grows a settings group, a listener, jobs, a queue, a drainer and a health row.
- The ban list on Discord shows `Tempban <id>` in front of a temporary ban's reason.
- `architecture.md`'s *Scheduled actions* rules are replaced by §2 and §3 when `mod-tempban` lands,
  and its *Cases and the audit log* by §9 with `mod-native-cases`.

### Slices

ADR 0013's slices 8–10 and 24a–24c become 1 and 2; its voiding slices (21, 22) can start after 1.
Every slice ends with its docs, refusal tests per route and command, Vitest in `en-XA`, screenshots at
phone and desktop width, and its own permissions and capabilities (§11).

1. **`mod-core`**: `Actor`, `Prepared`, `Refusal`, `Outcome`; every command split into them; `mod`'s
   texts in the catalog. Dashboard: *Edit reason*, *Warn*, *Note*, the *Actions* menu, `GetMember` for
   targets, the refusal while timed out (migration of `dashboard_sessions`). *Tests*: the command tests
   unchanged; route and command giving the same case and post; the target lookup's outcomes; a
   timed-out actor.
2. **`mod-members-web`** (after 1): routes and dialogs for timeout, untimeout, kick, ban, softban and
   unban; the Active page with *Timeouts*; the member page's panel. *Tests*: the same call, case and
   post on both surfaces; a grant removed, a role removed within 30 s; definite and unanswered
   failures; 50,000 cached members with 300 timed out.
3. **`mod-tempban`** (after 1): the migration, the loop, `cases.Close`, `expiry`, the ban lock in
   every ban command, `/tempban` and its dialog, the audit listener for wake-ups (View Audit Log),
   health, `offNote`. *Tests*: every cell of §2's and §3's tables; every ban row of §12, a second
   ban landing between the check and ours, `/softban` waiting behind `/tempban`, with a stop
   injected between each two steps; anti-spam's case arriving at each point; backoff on a fake
   clock; the lost wake-up; the lock under `-race -count=200`; the seam test.
4. **`mod-purge`** (after 1): `mod_channel_actions`, the queue and drainer, channel permissions with
   threads, `/purge`, *Purge to here*, previews, `/slowmode`; the Channels page with *Purge*,
   *Slowmode* and *History*. *Tests*: each filter and combinations, pins, system messages, the 14-day
   edge, chunks for 1, 2, 100, 101 and 500, a failure in the middle, preview expiry, reuse and another
   member's token; a moderator denied View Channel or Manage Messages in the parent refused in its
   thread, and in a private thread without Manage Threads; drain; `running` rows at start.
5. **`mod-native-cases`** (after 3): `internal/auditlog`, the settings group, the handler, cursors and
   reading, `core.NativeCases` in `modlog`, the grouped posts. *Tests*: each entry kind; the bot's own
   and another bot's; the same entry by event, replay and reading, in every order and at once, one
   case and one number; a stop between pages; 7 days, 1,000 entries, the overlap; 500 bans in a
   minute; exactly one of `mod` and `modlog` posting for each mode and setting; a tempban lifted and
   replaced natively.
6. **`mod-locks`** (after 4, and after its live checks): `mod_channel_locks`, the feeder, `/lock`,
   `/unlock`, `mod.lock_exempt`, `Roles`; Active's *Channels* list. *Tests*: plan, apply and lift as
   pure functions, with a property test (random overwrites, random edits in between); every line of
   §7's table with a stop before and after it and each command arriving during the item's work; a rate
   limit against a refusal; threads, archived threads, forums; a role or channel deleted meanwhile;
   the feeder's bound and order.
7. **`mod-lockdown`** (after 6 passed live): `/lockdown`, preview, count, the Lockdown control.
   *Tests*: the channel choice; 500 channels; a restart halfway; an end while applying; channels
   already locked, timed and lifting; a failing channel not blocking the next lockdown.

2, 3 and 4 run side by side. The *Bans* list on Active goes with whichever of 2 and 3 lands second.

### To check on a test server

**For `mod-locks`**, checked on 2026-12-23 with a bot without Administrator; E3 stands:

- An overwrite carrying a permission the bot lacks is accepted with that one unchanged. Adding or
  dropping it, or deleting that overwrite, is refused (403, 50013).
- An overwrite of the server owner's and of the bot's own highest role is accepted. One of a role above
  the bot's is untried; if it is refused, the lock fails and is put back.
- Connect denied to the bot in a voice channel makes the change fail (403, 50001); allowed, it doesn't.
- Send Messages denied to the bot in the channel through `@everyone`, while it holds it server-wide:
  changing that permission, both ways, and deleting the bot's own overwrite are accepted.
- Members without Manage Threads can't write in a thread that is locked and not archived (403, 50001).

**With its slice**:

- `mod-tempban`: a ban, an end by the loop, an unban by hand, and an end after a restart.
- `mod-purge`: a bulk delete ignores IDs already gone; the time 500 deletes take.
- `mod-native-cases`: the entries of a ban, kick, unban, and a timeout set, changed and removed, by a
  person and by another bot; the audit log read with `after` comes oldest first; AutoMod's timeout
  and a prune have their own types.
- `mod-locks`: lock and unlock restore a channel's overwrites exactly.
- `mod-lockdown`: the time about 80 channels take.

### Risks

- **The marker is text on Discord's side.** If Discord changed how it stores reasons, temporary bans
  would become permanent. Each one posts `Temporary ban now permanent.`, so it wouldn't be silent.
- **A lock is several calls.** Between them a channel is half locked, for about a second.
- **A role allowed in the channel after the lock** can write there, also when a lock is taken up again
  with its original plan.
