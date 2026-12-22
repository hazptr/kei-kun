# 0025. Moderation tools: temporary bans, purge, slowmode, locks, dashboard actions

- Status: Proposed
- Date: 2026-12-22
- Deciders: the maintainer

## Context

The bot warns, notes, times out, kicks, bans, softbans and unbans, by command only. To replace a
general moderation bot it lacks temporary bans, purge, slowmode, channel locks, and the same actions
from the dashboard.

### What the code does today

- `mod.runMember` holds the checks (target, reason, options, bot permission), then defers, then
  `act` calls Discord and opens the case. **The case comes after the Discord call**: a refused action
  has no case, and an action whose case fails stands without one. A deferral that fails (an expired
  interaction) returns before anything is done.
- `scheduled_actions` (migration 00003) has no code. `architecture.md` prescribes for it: the unban
  scheduled in the case's transaction, rows claimed with `FOR UPDATE SKIP LOCKED` and the row lock
  held across the Discord call, and a permanent ban committing its cancel before calling Discord.
- `cases.active` is written by nothing: every case is `true`. The case search's `Active` filter reads
  timeouts' `expires_at` instead.
- `/ban` looks the ban up and refuses a banned user (`Already banned.`).
- Every bulk delete gives one post with a transcript in the message log. A post with a file is never
  combined with others (`logpost`), so a purge of 500 messages would be five posts.
- The dashboard has read-only case pages and the member page. ADR 0013 already designs its actions
  (§9 Active, §11 the two-step core, slices 8, 9, 10, 24a–24c) and none of them is built. Its §1
  exclusion was lifted on 2026-12-13 ([ADR 0019](0019-dashboard-first.md)).
- A dashboard request has 15 s.

### Actions taken outside the bot

A native ban, unban, kick or timeout, or another bot's, **opens no case**. Only `mod` and `antispam`
call `cases.Service.Create`; the `audit` source exists as a constant and a `CHECK` value that nothing
writes. What happens, all in `modlog.onAudit` and only while `modlog` is On:

| Native action | Mod log post (with `shared.log_mod` set) | `member_events` row | Case |
|---|---|---|---|
| Ban, unban, kick | yes | yes | no |
| Timeout, timeout removed | yes | no | no |

This ADR doesn't change that (Open questions). It only has to cope with native actions that cross
its own.

## Options

**A. Knowing whose ban is about to be lifted**

1. *Cancel on events*: a manual unban or a new ban, seen in the audit log, cancels the pending unban.
   Wrong after an outage: unbanned and banned again while the bot was down, the member's new ban
   would be lifted.
2. *Ask Discord when it matters*: the ban's audit reason starts with a marker naming the scheduled
   row, and the runner reads the ban (`GET /bans/{user}`) before lifting it. Another ban has another
   reason. One extra call per unban; events only make the bot look sooner.

**B. The order of ban, case and schedule**

1. *Ban, then case and schedule in one transaction* (`architecture.md`): a crash or a database error
   between the two leaves a temporary ban nobody ends.
2. *Schedule first, then ban, then case*: a crash leaves a row whose ban can be checked.

**C. Running the schedule**

1. *`FOR UPDATE SKIP LOCKED`, the row lock held across the Discord call*: a pool connection and an
   open transaction for as long as a rate limit lasts, to protect against a second process the
   deployment never has.
2. *One runner goroutine and an in-memory lock per member*, shared with the commands and the
   dashboard; every write conditional on the row still being pending.

**D. Recording channel actions**

1. *Cases with a channel as the target*: numbers, reasons and `/case` for free, but every reader of
   `target_id` (posts, history, people, filters, voiding) treats it as a user.
2. *A table of their own*, listed on the dashboard and posted to the mod log.

**E. Locking a channel**

1. *Deny on `@everyone` only*: does nothing for a role the channel allows to write, and silences
   moderators who aren't Administrators.
2. *Replace the channel's whole overwrite list*: one call, but it overwrites edits made to other
   roles since it was read.
3. *Change only the bits a lock needs, one overwrite at a time, remembering each bit*: several calls,
   each repeatable; an edit in between survives.

**F. A server-wide lockdown**

1. *Take Send Messages from `@everyone`'s server role*: one call; roles and channels that allow
   writing ignore it.
2. *Lock every channel members can write in, through E3*, durably, one record per channel.
3. *None*.

**G. Purge from an interaction or a queue**

1. *In the interaction's goroutine*: a shutdown or a rate limit cuts it, and the dashboard has 15 s.
2. *On an `actionq` keyed by channel*, as [ADR 0014](0014-action-queue.md) §1 asks of a purge.

## Decision

A2, B2, C2, D2, E3, F2, G2. Everything below belongs to the `mod` module, except the scheduler's
store and loop (`internal/scheduler`, a shared package) and the message log's grouping (`modlog`).
Anti-spam isn't touched: its bans carry no marker, so no scheduled unban ever lifts one.

### 1. Shared rules

- **One core per action.** Every action is a `Prepare…`/`Run` pair (ADR 0013 §11). Collecting a
  purge is a `Prepare` that reads Discord, so it runs after the deferral. The slash
  command, the message command, the confirmation button and the dashboard route call the same pair.
- **Act only after a successful deferral.** A command that can't defer (the interaction expired, or
  Discord doesn't answer) does nothing. An answer that can't be delivered afterwards is logged; the
  case or the channel record says what was done.
- **Failures are classified** by `discorderr`: a *definite* one (`Definite()`) did nothing; any other
  may have taken effect and is never reported as "nothing done".
- **The ban lock.** `mod` keeps one mutex per user with a ban action in progress (`/ban`, `/softban`,
  `/tempban`, `/unban`, their routes, the runner), dropped when unused. It is held across the Discord
  calls and the bookkeeping; waiting for it ends with the caller's context. Whoever comes second
  reads the state the first one left. Kicks, timeouts and warnings don't take it: two of those at
  once give two cases, as today.
- **One clock**: the module's `now` writes and compares every scheduled time.

### 2. `/tempban`

`/tempban <user> <duration> [reason] [delete_messages] [dm]`, under `mod.ban`, with `/ban`'s target
rules. Duration: 1m to 365d. The dashboard has the same options.

**The marker.** The ban's audit reason is `Tempban <row id> · By <moderator>: <reason>`, cut to 512
characters. `Tempban <row id>` is the marker, stored with the row as sent. A ban is **ours** when its
reason is the marker or starts with the marker and a space.

`Run`, under the ban lock:

1. Read the ban and the member's pending `unban` row.
2. **Not banned**: end a leftover row (`cancelled`), insert the new row (`case_id` null, `run_at` =
   now + duration, the payload of §3, a first look in one minute), send the DM with an *Ends* field,
   then ban. Then:
   - *banned*: one transaction opens the `tempban` case (`expires_at` = `run_at`), sets the row's
     `case_id` and moves its look to `run_at`. Post, answer `Case 45: temporary ban, DM sent.` If the
     transaction fails, the look in a minute opens the case (§3); answer `Case not opened: temporary
     ban done.`
   - *definite refusal*: the row is `cancelled`; `Temporary ban failed: missing permissions.`
   - *anything else*: `No answer from Discord. Checking.` The look in a minute opens the case or
     cancels the row. A stop at any point after the insert ends the same way.
3. **Banned, with our pending row's marker**: the end changes. One transaction closes the old case,
   opens a new `tempban` case and points the row at it with the new `run_at`, its attempts and
   `started_at` cleared; the marker stays. No Discord call, no DM. `Case 46: temporary ban, end
   changed.`
4. **Banned otherwise**: `Already banned.`

If inserting the row fails, nothing is sent or banned.

**The other ban commands**, under the same lock:

- `/ban` on a user whose ban is ours makes it permanent: one transaction cancels the row, closes the
  `tempban` case and opens a `ban` case; no Discord call. `Case 47: ban, was temporary.`
  `delete_messages` has no effect then. Any other banned user is still `Already banned.` A new ban
  cancels a leftover row in its case's transaction.
- `/unban` calls Discord first, then cancels the row, closes the `tempban` case and opens the `unban`
  case in one transaction. If that fails, or Discord says the user isn't banned, the row is due for a
  look at once.

**Closing a case**: `cases.Service.Close(ctx, q, id)` sets `active = false`; the caller refreshes the
post, which then shows *Active: No*. Only `tempban` cases are ever closed; other actions keep
`active` as it is, and the search's `Active` filter stays timeouts only.

### 3. The scheduler

`internal/scheduler` holds the queries on `scheduled_actions` and the loop. A feature gives it one
function per action and lists its job; it knows no feature.

```go
// Item is a pending row as the runner hands it out.
type Item struct {
	ID       int64
	TargetID snowflake.ID
	CaseID   *int64
	RunAt    time.Time
	Attempts int
	Payload  json.RawMessage
}

// Look is called for a pending row whose wake_at has come:
// at or after RunAt to end it, before that to check it.
// It returns when to look again, or the zero time once it
// has finished the row (Finish, in its own transaction).
// An error is a failed look.
type Look func(ctx context.Context, it Item) (again time.Time, err error)
```

Migration (owner `scheduler`): `wake_at TIMESTAMPTZ NOT NULL` (backfilled from `run_at`), the due
index moved to `(wake_at) WHERE state = 'pending'`, `started_at TIMESTAMPTZ` (when the action was
first tried on Discord; kept apart from `attempts`, which counts failed reads too), and `slowmode`
added to the `action` `CHECK`.

- **The loop** is one goroutine. It takes the pending row of the bound server with the oldest
  `wake_at` at or before now, due rows (`run_at` passed) first, and calls its `Look` with 30 s. It
  then sleeps until the next `wake_at`, a wake signal, or one minute. While a global rate limit lasts
  (`restlimit`), it waits.
- **Start is the same query**: rows due during downtime run at once, oldest first.
- **No lost wake-ups**: after a look the row's `wake_at` is written only if it still has the value
  the look started from.
- **Finishing** is `UPDATE … WHERE id = $1 AND state = 'pending'`; no row back means someone else
  finished it, and the transaction rolls back.
- **A failed look** adds an attempt and comes back after 1, 2, 4 … 60 minutes, without end: a member
  must not stay banned because a permission was missing for a day. `failed` stays unused.

**The unban's `Look`**, under the ban lock (taken without waiting; if held, look again in 5 s). It
reads the row again, then the ban:

| Ban on Discord | Before `run_at` | At or after `run_at` |
|---|---|---|
| Ours | open the case if the row has none; wake at `run_at` | the same case rule; set `started_at` (committed), unban, then finish |
| Another | `cancelled`, close the case | the same, with a mod-log post (Risks) |
| None, `started_at` empty | `cancelled`, close the case: lifted by hand | the same |
| None, `started_at` set | can't happen: a new end clears it | finish: the bot lifted it and stopped before recording it |
| Can't be read | retry | retry |

*Finish*: one transaction marks the row `done`, closes the `tempban` case and opens an `unban` case
(moderator: the bot; reason `Temporary ban ended: case 45`; source `expiry`, a new value of the
`CHECK`). No DM: the member shares no server with the bot.

**Looking early.** `mod` becomes a `Listener`; its handlers set `wake_at = now` on pending unbans and
signal the loop, nothing more:

- an audit entry *ban added* or *ban removed* by anyone but the bot, for that user;
- `GuildReady`, for every pending unban: entries were missed while the session was gone.

A missed event only delays what the dashboard shows. What is lifted is decided by the look at
`run_at`.

**Seeing failures.** `mod` becomes a `Reporter`: Degraded with `Unban failing: <n>` once a row has
three failed attempts, and one mod-log post at the third (`Unban failing: <member>. Missing
permissions.`).

**Payload** of an unban: marker, reason, moderator ID, source. It lets a look open the case the
command couldn't.

**Module Off.** Nothing runs, so due unbans wait. `mod`'s `offNote` says `Temporary bans, locks and
slowmodes don't end while off.` Turned On again, what is overdue ends at once; there is no `Resume`.

### 4. Channel records and the channel queue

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
    details      JSONB       NOT NULL DEFAULT '{}'::jsonb,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at  TIMESTAMPTZ,
    CHECK ((state = 'running') = (finished_at IS NULL))
);
CREATE INDEX mod_channel_actions_guild_idx   ON mod_channel_actions (guild_id, id DESC);
CREATE INDEX mod_channel_actions_channel_idx ON mod_channel_actions (guild_id, channel_id, id DESC);
```

Each finished row is one mod-log post (channel, moderator, reason, result, `via dashboard`). A timed
end posts too. They have no case number and no reason edit.

**The queue**: one `actionq.Queue` in `mod`, keyed by channel, 4 workers, 600 items, 4 MiB, 2 minutes
an item. Purges, slowmodes, locks and unlocks run on it, so two on one channel never overlap. `mod`
becomes a `Drainer`. A command's item edits the deferred answer itself. A route waits up to 10 s for
its item, then answers `{running: true}` and the page polls the row. A full queue refuses the action
(`Busy. Nothing done.`) and its row is `failed`. At start, `purge` rows still `running` become
`interrupted`; the others resume (§6).

**Who may act where.** Besides the capability (whose permission is server-wide), the actor needs
View Channel and the action's permission **in that channel**, computed from the cache
(`MemberPermissionsInChannel` with the actor's roles): Manage Messages for a purge, Manage Channels
for slowmode and lock, Manage Threads for either in a thread. Refusal: `Missing here: Manage
Messages.` The bot's own permission there is checked the same way (`Bot lacks Manage Messages
here.`). The owner and Administrators pass.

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

Filters combine. Text, links and attachments are looked for in forwarded messages too.

**Purge to here**, a message command: the message and everything after it, no filters. More than 500
is refused (`Over 500 messages.`), since stopping short would leave the named message.

**Collecting** (`Prepare`) reads pages of 100 newest first, at most 1,000 messages, and stops at the
count, at `after`, or at 14 days less 15 minutes. It never picks pinned messages, a forum post's
opening message, or the system messages Discord refuses to delete (disgo's
`MessageType.Deleteable`). Messages sent later are never touched, because the IDs are fixed
here.

**Older than 14 days**: never deleted. One at a time they would take minutes and give a log post
each. The answer says `Older than 14 days: kept.`, and `Scanned: 1,000.` when that limit ended the
search.

**Confirming.** More than 50 messages, and every *Purge to here*, are shown first: `Delete 340
messages, 14:02 to 15:10?` with *Delete* and *Cancel*. The IDs wait in memory (50 previews, 10
minutes, usable by the member who made them, once). A restart or a late press gets `Expired.` and
deletes nothing. The press checks the capability and the channel permissions again.

**Deleting** (`Run`) is one queue item: chunks of 100, the last two evened out so none is a single
message; a lone message uses the single delete. It stops at the first failure. The row records asked,
deleted, scanned, filters, and the first and last message ID. `Purge: 340 deleted.` or `Purge: 200 of
340 deleted. Missing permissions.` (`partial`). A chunk without an answer counts as not confirmed:
`200 of 340 confirmed.`

**Refused in the log channels** (`shared.log_*`): `Log channel.` The records the bot keeps of staff
aren't purged through it.

**In the message log.** `modlog` keeps writing one row per deleted message. Its posts are grouped:
bulk deletes in one channel, each within 5 s of the last, become **one** post with one transcript,
posted 5 s after the last one or 30 s after the first. This is `modlog`'s own rule for every bulk
delete (a native ban's, anti-spam's, another bot's); it knows nothing of purges. An open group holds
at most 1 MiB of transcript text and counts the rest; at most 16 groups are open, a 17th posts at
once. At shutdown open groups post when the `settle` job ends, and later deletes post at once, as
parked bans do. The mod log has the purge's own post: who, where, how many, which filters.

### 6. Slowmode, lock and unlock

| Command | Effect |
|---|---|
| `/slowmode <delay> [for] [channel]` | Sets the delay: 0 to 6h, whole seconds. With `for`, the old delay returns afterwards. |
| `/lock [for] [reason] [channel]` | Members can't write or open threads. With `for`, unlocks itself. |
| `/unlock [channel]` | Undoes the bot's lock. |

`for` is 1m to 28d. Under the new `mod.channels`. Channels: text, announcement, forum, media, voice
and stage chat, and threads; no categories.

**A hold** is a change the bot will undo: every lock, and a slowmode with `for`.

```sql
CREATE TABLE mod_channel_holds (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id     BIGINT      NOT NULL,
    channel_id   BIGINT      NOT NULL,
    kind         TEXT        NOT NULL CHECK (kind IN ('lock', 'slowmode')),
    state        TEXT        NOT NULL CHECK (state IN ('applying', 'active', 'lifting', 'ended')),
    plan         JSONB,      -- NULL until read from Discord
    action_id    BIGINT      NOT NULL REFERENCES mod_channel_actions (id),
    lockdown_id  BIGINT      REFERENCES mod_channel_actions (id),
    ends_at      TIMESTAMPTZ,
    attempts     INTEGER     NOT NULL DEFAULT 0,
    last_error   TEXT,
    next_try_at  TIMESTAMPTZ NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX mod_channel_holds_one_idx ON mod_channel_holds (guild_id, channel_id, kind) WHERE state <> 'ended';
```

**Applying**: the row (`applying`) and, with an end, its `unlock` or `slowmode` row in
`scheduled_actions` are committed together. The queue item reads the channel from Discord, computes
the plan, stores it, **then** changes Discord, then marks the hold `active`. **Lifting**: the row
goes to `lifting`, and the item reads the channel again and undoes the plan. Both can be repeated at
any point. The scheduler's `Look` for `unlock` and `slowmode` only moves the hold to `lifting` and
finishes its own row in one transaction; an undo by hand moves it and cancels that row the same way.
A sweep at start and every minute puts `applying` and `lifting` holds whose `next_try_at` has passed
back on the queue, so a restart, a dropped item or a failure is picked up. Failed lifts back off as
§3's do, without end, and show in health (`Unlock failing: <n>`). A definite refusal while applying
turns the hold to `lifting`, which takes back what was changed: `Lock failed: missing permissions.`

**What a lock changes.** Four permissions: Send Messages, Send Messages in Threads, Create Public
Threads, Create Private Threads. In this order:

1. **Exempt roles**, those of the new scope `mod.lock_exempt` (*Write in locked channels*, Staff by
   default): allowed exactly those of the four that a member with only that role had in the channel
   before the lock. A role that couldn't write there still can't.
2. **The bot**, by a member overwrite, the same way.
3. **`@everyone`**: denied all four.
4. **Every other role** the channel allows any of the four: set to neutral, so the deny reaches it.

Overwrites for single members stay. If nobody outside the exempt roles could write, nothing is
changed: `Already locked.` A single lock says so in the channel, where it can hold messages:
`Locked.` or `Locked until <time>.`, and `Unlocked.` at the end.

**Restoring exactly.** The plan holds, per overwrite, whether it existed and, per permission it
changed, its state before (allow, deny or neutral) and the state set. Lifting reads the overwrite and
for each such permission:

- still as the bot set it: back to its state before;
- anything else: someone changed it since, and it stays.

A permission already back at its state before is done (a repeated lift) and isn't counted as changed.
Applying repeats the same way: it sets only permissions still at their state before.

Every other permission in the overwrite is sent back as it is now. An overwrite the bot created that
ends up empty is deleted; one that existed stays, even empty. A deleted role or overwrite is skipped.
The answer counts what was left: `Unlocked. 1 changed since: kept.`

**Threads and forum posts**: a lock sets the thread's own `locked` flag, and lifting clears it if it
is still set. A thread archived meanwhile is opened again by the unlock, since Discord edits no
archived thread; an archived one can't be locked (`Archived.`). A lock on the parent channel or forum
covers its threads. Slowmode works on both; on a forum it limits new posts.

**Repeats.**

- `/lock` on a channel the bot holds changes its end (`for`, or none) and nothing else.
- `/slowmode` over a timed one keeps the oldest delay to return to, if the current delay is still the
  bot's; else the current one. Without `for` it ends the hold and stays.
- A timed slowmode whose delay was changed by hand is not restored: it ends, `Changed since: kept.`
- `/unlock` without a hold: `No lock.` The bot can't know what a lock it didn't make replaced.
- A deleted channel ends its holds.

### 7. Lockdown

`/lockdown start [for] [reason]` and `/lockdown end`, under the new `mod.lockdown`.

- **Which channels**: every text, announcement, forum, media, voice and stage channel where
  `@everyone` or any role outside `mod.lock_exempt` can both see and write. Staff channels and
  read-only channels are left out by that rule. No setting. At most 500.
- **Start** shows `Lock 84 channels?` with a button. The press writes the `lockdown` row and one hold
  per channel in one transaction; the queue applies them, 4 at a time, and the answer shows the count
  (`Locked: 61 of 84.`), at most every 5 s. A channel already held keeps its own lock.
- **It is safe because each channel is a lock of §6**: known before it is changed, resumed after a
  restart, undone on its own. A channel that fails doesn't stop the others and is listed.
- **End** moves the lockdown's holds to `lifting`, those still `applying` included. A timed one ends
  the same way. `/unlock` takes one channel out early.
- **One at a time**: the `lockdown` row stays `running` until its last hold has ended, and a unique
  index allows one such row per server. `Lockdown running.` With `for`, each hold has its own
  scheduled unlock.
- Channels created during it aren't locked. It doesn't pause invites: Discord's own Security Actions
  do, and doing it from the bot needs Manage Server (Open questions).
- Health shows `Lockdown: 84 channels` while it lasts.

### 8. The dashboard

**Member actions** follow ADR 0013 §11 and slices 24a–24c with its amendment of today: one route per
action, `POST /api/m/mod/members/{user}/{action}`, for warn, note, timeout, untimeout, kick, ban,
softban, tempban and unban. The *Actions* menu is on the member page and on a case; an action the
viewer may not take isn't listed. *Edit reason* is on the case. A call without a clear answer from
Discord is `502` `discord_no_answer`, never "nothing done"; the page reads its lists again.

**The target on the dashboard.** A command gets its target's member from Discord with the
interaction; a route has the cache. A user missing from it may be staff the cache hasn't loaded, so a
miss asks Discord (`GetMember`): *Unknown Member* means not in the server, any other failure refuses
the action (`503` `discord_unavailable`). A route never treats "not cached" as "left".

**The actor** is the session's member, refreshed within 30 s before every change (ADR 0018 §8); the
capability, the hierarchy, `mod.protected` and "not for yourself" are checked on it, and it is the
case's moderator with source `dashboard`.

**Active** (`/m/mod/active`), three lists: *Timeouts* (ADR 0013 §9), *Bans* and *Channels*.

| Route | Needs | What |
|---|---|---|
| `GET /active/timeouts` | `mod.cases.view` | from the member cache, native ones included |
| `GET /active/bans` | `mod.cases.view` | pending unbans by `(run_at, id)`, a keyset page: member, case, end, `failing` with the last error |
| `GET /active/channels` | `mod.cases.view` | holds not ended, at most 500: kind, end, state, lockdown, `changed` (the cache no longer shows what the bot set) |

Their undo buttons are *Lift*, *Unban* and *Undo*: the member routes and the channel routes, each
shown and checked under its own capability. The member page gets an *Active* panel.

**Channels** (`/m/mod/channels`): the channels the viewer can see, each with its delay and lock, and
the actions *Slowmode*, *Lock*, *Unlock*, *Purge*; *Lockdown* on top; below, *History*
(`mod_channel_actions`, keyset, filters channel, moderator, action). A purge links to the Messages
page for its channel and time.

| Route | Needs |
|---|---|
| `GET /channels`, `GET /channel-actions` | `mod.cases.view` |
| `POST /channels/{id}/purge/preview` `{count?, member?, only?, contains?, before?, after?}` → `{token, count, from, to, kept}` | `mod.purge` |
| `POST /channels/{id}/purge` `{token}` | `mod.purge` |
| `POST /channels/{id}/slowmode` `{delay, for?}`, `…/lock` `{for?, reason?}`, `…/unlock`, `…/undo` `{hold}` | `mod.channels` |
| `POST /lockdown/preview`, `POST /lockdown` `{for?, reason?, count}`, `POST /lockdown/end` | `mod.lockdown` |

From the dashboard a purge always shows its preview. A lockdown whose channel count changed since the
preview is `409`. Rows of a channel the viewer can't see are left out of every list. Audit summaries:
`purge #<id>: 340`, `lock #<id>`, `lockdown: 84`.

### 9. Capabilities and permissions

| Capability | Covers | Default | Discord permission | Flags |
|---|---|---|---|---|
| `mod.ban` | also `/tempban`, *Unban* on Active | as today | as today | as today |
| `mod.purge` | `/purge`, *Purge to here*, its buttons, Purge | Moderators + hand | Manage Messages, required | dangerous |
| `mod.channels` | `/slowmode`, `/lock`, `/unlock`, Channels' actions | Moderators + hand | Manage Channels, required | |
| `mod.lockdown` | `/lockdown`, its button, Lockdown | Moderators + hand | Manage Channels, required | dangerous |

`cmdsync` hides each command from members without its permission, as it does for `/ban`. The scope
`mod.lock_exempt` is edited with `access.manage`. A lock needs the roles behind a scope, not a
member's: `access.Service` gains `Roles(scope) []snowflake.ID`.

The bot's required set (ADR 0009) gains Manage Channels, Manage Threads, Create Public Threads and
Create Private Threads, and `mod` declares what others already ask for: View Channels, Read Message
History, Manage Messages, Manage Roles, Send Messages, Send Messages in Threads. Discord lets a bot
set in an overwrite only permissions it holds, hence the two thread permissions. Each slice adds the
ones it uses. A server already running edits the bot's role; the permissions row names what is
missing.

### 10. Hard cases

| Case | What happens |
|---|---|
| Bot down when a tempban ends | Lifted at the next start, late. |
| Stopped between the row and the ban | The look finds no ban: `cancelled`, no case. |
| Stopped between the ban and its case | The look finds the marker and opens the case. |
| Stopped between the unban and its record | The next look finds no ban and `started_at` set: recorded as ended. |
| Unbanned by hand, bot running or not | Row `cancelled`, case closed, no second unban. |
| Unbanned and banned again by hand, or by anti-spam, while the bot was down | The reason isn't the marker: the new ban stays. |
| `/ban` during a tempban | Permanent; nothing lifts it. |
| Second `/tempban` | The end moves; two cases, the first closed. |
| `/tempban` and `/unban` at the same moment | The ban lock orders them; the second sees the first's result. |
| Two moderators ban at once | The second gets `Already banned.` |
| Discord down for hours | Looks fail and back off to once an hour; health is Degraded; the first good one lifts. |
| Database down | `/tempban` does nothing without its row. `/ban` stands without a case, as today; a leftover row can't lift it. |
| Bot loses Ban Members | Retried hourly, Degraded, one post; *Unban* on Active fails with the reason. |
| Hundreds of tempbans end together | One runner, one after another at the rate Discord allows; commands take their turn on the same route. |
| Interaction expired before the deferral | Nothing done. |
| Interaction expired after it | Done and recorded; the answer is lost and logged. |
| Target is staff | `Protected member.` on both surfaces; a dashboard cache miss asks Discord. |
| Target has left | `/tempban` works by ID, DM off. Someone who left has no roles to compare, so `mod.protected` and the hierarchy don't apply, as for `/ban` today. |
| Target rejoins during a tempban | Impossible while banned; after a hand unban the row is already or soon `cancelled`. |
| Two purges of one channel | The second runs after the first; messages already gone don't count as failures. |
| Restart during a purge | Drain finishes or stops at a chunk; the row says how many. After a crash: `interrupted`. |
| Messages arrive during a purge | Kept. |
| Raid during a purge or lockdown | Anti-spam has its own queue and workers; both share Discord's global limit, and 4 workers leave room. |
| Overwrite edited during a lock | Untouched permissions and changed ones are kept; the rest is restored. |
| Bot stopped halfway through a lockdown | `applying` holds continue at start. |
| Lockdown ended while still applying | Every hold lifts; those not yet changed have nothing to undo. |
| Another bot locks the same channel | Each restores what it saw. Run one of them. |

### 11. Memory

| Structure | Bound | Worst case (estimate) |
|---|---|---|
| `mod`: the channel queue | 600 items, 4 MiB | ≤ 4.5 MiB; ~0 normally |
| `mod`: purge previews | 50 × 500 IDs, 10 minutes | < 1 MiB |
| `mod`: ban locks | one per ban action in progress | < 100 KiB |
| `modlog`: open bulk-delete groups | 16 × 1 MiB of text | ≤ 16 MiB; ~0 normally |

About 22 MiB together, inside the 110 MiB or more left under `GOMEMLIMIT`.

## Consequences

- The bot covers temporary bans, purges, slowmode, locks and lockdown, and staff can do and undo all
  of it from the dashboard.
- A temporary ban ends late rather than never, and no ban but the bot's own temporary one is lifted.
- `cases.active` gets a meaning for temporary bans. `cases` gains `Close` and the source `expiry`.
- `mod` grows a listener, a job, a queue, a drainer and a health row; it was commands only.
- The ban list on Discord shows `Tempban <id>` in front of a temporary ban's reason. Editing a case's
  reason doesn't change it, as today.
- Message log posts for bulk deletes come up to 5 s later (30 s in a long series), and fewer.
- `architecture.md`'s *Scheduled actions* rules (claims, the row lock across the call, the case's
  transaction, cancel before ban) are replaced by §2 and §3 when slice 3 lands.

### Slices

ADR 0013's slices 8, 9, 10 and 24a–24c are regrouped into 1 and 2 here. Its voiding slices (21, 22)
stay as they are and can start after slice 1; 23 is already done by ADR 0018. Every slice ends with
its docs (`cases.md`, `commands.md`, `dashboard.md`, `access.md`, `setup.md` for permissions,
`architecture.md`), refusal tests per route and command, Vitest in `en-XA`, and screenshots at phone
and desktop width.

1. **`mod-core`**: `Actor`, `Prepared`, `Refusal`, `Outcome`; every existing command split into them;
   `mod`'s texts moved to the catalog, with `Refusal` a `core.Msg`, since routes render them in the
   viewer's language. Dashboard: *Edit reason*, *Warn*, *Note*, the *Actions* menu. *Tests*: the
   existing command tests unchanged; the route and the command giving the same case and post; the
   target lookup (cached, not cached, not a member, Discord failing). *Permissions*: none new.
2. **`mod-members-web`** (after 1): routes and dialogs for timeout, untimeout, kick, ban, softban and
   unban; the Active page with *Timeouts*; the member page's Active panel. *Tests*: per action, the
   same Discord call, case and post on both surfaces; each refusal on both; a grant removed refusing
   the next action, a role removed within 30 s; definite and unanswered failures; 50,000 cached
   members with 300 timed out. *Permissions*: none new.
3. **`mod-tempban`** (after 2): `internal/scheduler`, its migration, `cases.Close`, the source
   `expiry`, the ban lock, `/tempban`, the changed `/ban` and `/unban`, the listener, health, the
   `offNote`; the *Bans* list and the Tempban dialog. *Tests*: every cell of §3's table; every ban
   row of §10, with a stop injected between each two steps; the backoff on a fake clock; the lost
   wake-up; the lock under `-race -count=200`; the handlers' seam test. *Permissions*: none new.
4. **`mod-purge`** (after 1; beside 2 and 3): `mod_channel_actions`, the channel queue and drainer,
   `/purge`, *Purge to here*, the previews; `modlog`'s grouping; the Channels page with *Purge* and
   *History*. *Tests*: each filter and their combinations, pins, system messages, the 14-day edge,
   chunk sizes for 1, 2, 100, 101 and 500, a failure in the middle, preview expiry, reuse and another
   member's token; the grouping (one post for five deletes, two channels apart, the caps, shutdown);
   drain. *Permissions*: `mod.purge`; Manage Messages, Read Message History, View Channels.
5. **`mod-locks`** (after 3 and 4): `mod_channel_holds`, `/slowmode`, `/lock`, `/unlock`,
   `mod.lock_exempt`, `access.Service.Roles`; the *Channels* list on Active and the actions on the
   Channels page. *Tests*: plan and restore as pure functions, with a property test (apply then lift
   returns the overwrites, for random overwrites and random edits in between to other permissions); a
   stop between any two calls; threads, archived threads, forums; repeats; a role or channel deleted
   meanwhile. *Permissions*: `mod.channels`; Manage Channels, Manage Roles, Manage Threads, Create
   Public Threads, Create Private Threads, Send Messages, Send Messages in Threads.
6. **`mod-lockdown`** (after 5): `/lockdown`, its preview and progress, the Lockdown control.
   *Tests*: the channel choice (staff-only, read-only and role-gated channels); 500 channels; a
   restart halfway; an end while applying; one failing channel. *Permissions*: `mod.lockdown`.

Order: 1; then 2 → 3 beside 4; then 5; then 6.

### To check on the test server

The design relies on these and the code can't show them. Each belongs to the *Done* of the slice
named; a wrong one comes back to this ADR.

- `GetBan` returns the audit reason as it was sent, at least its start (slice 3).
- A bulk delete ignores IDs already deleted (slice 4).
- Setting an overwrite that carries permissions the bot lacks, unchanged, isn't refused; and an
  overwrite for a role above the bot's is accepted (slice 5).
- Members without Manage Threads can't write in a thread that is locked and not archived (slice 5).
- How long 500 deletes, and a lockdown of about 80 channels, take (slices 4 and 6).

### Risks

- **The marker is text on Discord's side.** If Discord changed how it stores reasons, every look
  would read "another ban", and temporary bans would silently become permanent. So a look at
  `run_at` that cancels a row because of the reason posts `Temporary ban kept: banned again.` to the
  mod log.
- **A lock is several calls.** Between them a channel is half locked, for about a second. The order
  in §6 keeps staff able to write throughout.
- **A role allowed in the channel after the lock** can write there. The `changed` mark compares only
  what the bot set, so it doesn't show it.

### Open questions

For the maintainer; the ADR works with the default given.

1. **Cases for native actions.** Default: none, as today. Recommended: yes, as a slice of its own
   after 3, since a bot that replaces another one is expected to hold the whole history: `mod` opens
   an `audit` case for a ban, unban, kick or timeout by anyone but the bot. The schema is ready.
   Undecided with it: whether other bots' actions count, and which of the two mod-log posts stays.
2. **Lockdown and invites.** Default: the bot doesn't pause invites. Doing so needs Manage Server on
   the bot, its widest permission yet.
3. **Who may start a lockdown.** Default: Moderators and whoever has Manage Channels, so a raid
   doesn't wait for an admin. The stricter choice is Admins only.
