# Levels

Package `internal/levels` ([ADR 0015](adr/0015-levels.md)). Members earn XP for chatting and reach
levels on a fixed curve. The package counts XP, gives reward roles, announces
level-ups, answers `/rank` and `/leaderboard`, and configures the rewards on the dashboard: the
chain step, the buffer of unsaved XP, the flush to the database, the last flush at shutdown, the
reward roles of the levels members reach (with the dashboard's resync and `kei-kun levels resync`), the level-up
announcements, the Rewards page, health and the notices of dropped XP; and it keeps track of
members who leave and rejoin; it imports Amari's XP from its leaderboard export; and staff change a
member's XP with `/xp` or on their page.

## Earning XP

The module is the message chain's last step, after anti-spam, `github`'s references and the image reader's: it sees
every message anti-spam lets through. Spam anti-spam acts on is dropped before it and earns
nothing; with anti-spam in Shadow nothing is dropped and the cooldown is the only limit. A
message another step claimed (a tag's answer) still earns XP. The step always passes, makes no
database statement and no Discord call.

A message counts when, in order:

1. it is a member's own message: not from a bot, a webhook or the system, of type default or
   reply (a thread's or forum post's first message is a default message). Edits never count;
2. its channel isn't in `exempt_channels`, nor a thread whose parent is. The parent comes from the
   channel cache: with `exempt_channels` set, a channel the cache lacks (in practice an uncached
   thread) earns nothing and is counted in health as *Thread channel unknown*, so a no-XP forum's threads
   never earn through a cache miss. With no exempt channels the cache isn't read;
3. the member isn't in the scope `levels.no_xp` ([access.md](access.md#catalog); no group by
   default, so staff earn like anyone; its groups changed with `settings.levels`). The member comes
   from the caches (the message's roles, the cached guild's owner and roles' permissions; no REST
   call); a guild or role the cache lacks reads as in no scope, so the message earns, counted in
   health as *Member roles unknown*.

A counted message adds one to the member's messages. If `cooldown` has passed since their last
award (or they have none since the bot started), it also awards a random whole number of XP from
`xp_min` to `xp_max`, both included, and remembers the message's channel. So a member earns at
most one award per cooldown, however many messages they post: 1,000 messages in a minute are one
award and 1,000 messages.

## The curve

The XP to go from level `L` to `L + 1` is `5L² + 50L + 100`. The total for level `L` is the sum of
those below it: level 1 at 100 XP, 2 at 255, 10 at 4,675, 100 at 1,899,250. A member's level is
the highest whose total their XP reaches; it is never stored. XP is capped at 1,000,000,000
(level 838, which starts at 996,664,825) wherever it is written. The curve is code, not a setting:
changing it would move every member's level.

## Modes

The module's mode (`modules` `levels`: Off, Shadow or On, applied at the next start;
[architecture.md](architecture.md#module-modes)):

- **Off**: nothing runs: no XP is counted, no role changes, no announcements, no leave tracking;
  `/rank`, `/leaderboard` and `/xp` aren't registered. Rows queued in `level_role_syncs` wait for the
  next start that runs it. The section works: rewards, cards and the [import](#importing-from-amari)
  can be prepared; marking the members who left and *Sync roles* wait. *Sync roles* isn't
  offered, and the member page has no Levels panel: *Adjust XP* would post to the mod log.
- **Shadow**: XP is counted and saved, leaves and rejoins are tracked, and role changes and
  announcements are logged and counted, never made or sent: role changes whatever `reward_roles` says,
  announcements unless `announce` is `off`, which gives them no channel. `/rank`,
  `/leaderboard` and `/xp` aren't registered. The section works; its **Sync roles** queues rows that the
  shadow sync logs as `would sync roles`. Each is in the dashboard's [shadow log](shadowlog.md).
- **On**: everything runs; role changes follow `reward_roles` and announcements `announce`, each on its own.

## Settings

The `levels` group, with every key, default and limit, is in [configuration.md](configuration.md#levels). *No XP for*, on the
same page of the dashboard, is the scope `levels.no_xp` ([access.md](access.md)).

## Saving XP

Awards go into an in-memory buffer, one entry per member (24 B): unsaved XP and messages, the time
of their last award and its channel. An entry is held while the member has unsaved counts or an
award inside the cooldown, and is evicted at the first flush after both end.

**This week's XP** is kept beside the XP in all: each row carries the week (from Monday 00:00 UTC, for every
server) the member last earned in, and the XP of that week. Nothing is reset when a week begins: a row of an earlier
week reads as none and starts over with the member's next award. A batch's XP counts for the week of the member's last
award in it, so some seconds' XP earned just before a week's turn, or an outage's, may count for the newer week; a failed
batch written after the member already earned in a newer week counts for none. The XP in all is the same either way.

**The flush** runs every 10 s. It moves every member's unsaved counts into a batch sorted by user,
and writes it in one transaction (15 s at most): per 5,000 rows one statement adding each member's
XP (capped, in all and this week's) and messages to their `xp` row. Nothing unsaved, no statement.

**The sequence.** Each batch has a number. The transaction that writes batch `N` first moves the
guild's `levels_flush.seq` from `N − 1` to `N`, so batch `N` has landed exactly when the row reads
`N`. The process's first flush reads the row (creating it with 0 when missing) and numbers its
batches on from it: a restart continues the stored sequence, a new database starts at 1.

- **A failed flush** keeps its batch aside. The next run settles it before taking anything new from
  the buffer: in one transaction it reads the row, drops the batch if the row reads `N` (the commit
  landed although it reported an error, as a timed-out commit may), writes it again if the row
  reads `N − 1`. So an ambiguous commit never counts twice and a failed one never counts zero times.
  Until it is settled, new awards keep merging into the buffer.
- **A sequence that isn't the process's** (the row reads anything else: a database restore, or a
  second instance against the same guild) fails the conditional update. The transaction rolls back,
  `flush sequence mismatch` is logged at error, the flush reads the row again and renumbers the
  batch on it, which counts it once in the database it now writes to. A batch kept after a failed flush is the
  exception: when a second instance has written its number meanwhile, it reads as landed and its XP is lost. Run one instance per server.
- **A batch whose number isn't known** (the row couldn't be read, or the rewrite failed the same
  way) is kept without a number: it is never taken for landed, and the transaction that writes it
  numbers it on the row it reads.

Cooldowns and eviction run on a monotonic clock, so a step of the system clock changes neither.

**The bound.** The buffer holds at most 100,000 members, twice the size of server it is designed
for. Past it a message from a member not already held counts nothing (held members still earn):
the drop is counted, health is Degraded for a minute, and the member is noted for a notice. The
bound is reached only if more than 100,000 distinct members post while flushes fail.

**At shutdown**, after the gateway is closed and the last messages handled, `Drain` writes the kept
batch (settled first, as above) and a final batch from the buffer in one transaction, cut at
`deadline − min(5 s, remaining/2)` of the host's shutdown budget. Typically one statement of a few
hundred rows.

## Announcements

With `announce` on, a member whose level rises through XP they earned is announced: `{member}
reached level {level}!`, in the server's language, with the member's mention.

- **What is announced**: the level-ups a flush that landed finds. The flush's statement returns each
  member's XP after it; a member is announced when that XP less the batch's own award is at a lower
  level, once per flush at the level reached (crossing two levels in one flush is one line). Only
  the batch's delta counts, so XP set by another writer (`/xp`, the import) and full syncs
  (`resync`) never announce. Level-ups in the XP that [`/xp`](#xp) saves first are announced with the
  next flush's. Level-ups found by the last flush at shutdown are not announced, nor
  those of a failed batch that turns out to have landed (a courtesy, not owed); a failed batch the
  next run writes announces then.
- **Where**: `here` posts in the channel of the member's last award in the flushed batch, a thread
  included (not necessarily the award that crossed the level); `channel` posts in
  `announce_channel`. Members for one channel in one flush are one message, a line each, at most 10
  lines; the rest are dropped and counted. A flush that also writes a failed earlier batch
  announces both at once, each member once at the higher level. An announcement still queued when
  levels is disabled, the mode changes or `announce_channel` changes is dropped and counted.
- **Pings**: only the members announced (`allowed_mentions` lists them as users: no `@everyone`,
  no roles, no replied user).
- **Limits**: one message per channel per 10 s, in memory (1,000 channels, the oldest evicted);
  a message over it is dropped and counted. Messages go out on their own action queue (route
  `announce`; 1 worker, 200 items, 256 KiB, 10 s each), paused by the global rate limit and after 5
  transient failures in a minute (5 s, doubling to a minute). An announcement waiting over a minute
  is stale and dropped. At shutdown the queue sends what waits until its cut, beside the last
  flush.
- **In Shadow** the module logs `would announce` with the channel and
  the members, counts them and sends nothing; with `announce` `off` it logs none. The limits apply as if sent, so the count is what would have gone out.
- **Failures**: a send refused for missing access or permissions pauses that channel for an hour
  (logged at warn, shown in health); level-ups there meanwhile are dropped. In `channel` mode a
  channel missing from the cache sends nothing, and one Discord answers Unknown Channel shows as
  missing until a send there succeeds. Every dropped member is counted, never retried.

## What a crash or an outage loses

- **A crash** loses the unsaved XP of the last 10 s at most: at most one award per member awarded
  in that window.
- **A restart** forgets the cooldowns, which are kept in memory only: a member can earn once more
  within the cooldown after a restart (one award each, once per restart).
- **A database outage** keeps everything counted since it began in memory (the buffer is bounded by
  members, not messages); health is Degraded after a minute and the batch is written once the
  database answers. A crash during the outage loses all of it.
- **A failed last flush** (the database down at shutdown, or the cut passing) loses the members'
  XP since the last flush; they are noted and posted.

## Drop notices

Members whose XP was dropped are posted to the mod log channel (`shared` `logs.mod`, none: logged
only), in the server's language, their IDs in a code block, pinging nobody, as ordinary posts
(lost XP is not moderation work, so they don't jump the mod log's queue):

- **XP not recorded**: members refused at the bound, once per period of refusals (a minute after
  the last, or 10 minutes after the first, at most every 10 minutes);
- **XP lost**: members whose XP the last flush couldn't write, posted before `Drain` returns.

At shutdown both are posted together, one embed each. Each also logs a warning `members with xp
dropped` with the members.

## Leaving and rejoining

A member's XP is kept when they leave and comes back when they rejoin. Their `xp` row is marked
with `left_at` while they are away, and lists of members (the leaderboard, ranks) show only rows
in the server with XP above 0.

- **A leave** sets `left_at`, **a join** clears it: one statement by the member's key each, on the
  member's events in gateway order. A member who never earned has no row, and none is made. A
  repeated leave keeps the first time. These run in Shadow too.
- **Reconcile** corrects `left_at` against the member cache: every hour, and 2 minutes after each
  `GuildReady` (each new gateway session, after which the bot requests the server's members). It
  reads `xp` by member in pages of 1,000 (50 pages at 50,000 members): a row of a member the cache
  lacks is marked left, a row marked left of a cached member is cleared. That catches joins and
  leaves while the bot was down. A member whose join or leave is handled after a page's cache
  reads is left out of that page's writes, so reconcile never writes over the handler; the handlers
  remember each member's last event until the next run starts.
- **A member who leaves before their first row is written** (their XP still in memory) is
  remembered, and the next flush (or the shutdown flush) marks the row it wrote left. A rejoin
  before it forgets them.
- **A partial cache skips the run.** When the cache holds fewer than 95% of the server's member
  count (from the gateway, kept current by joins and leaves), walking it would mark the members it
  lacks as left. The run is skipped, `reconcile skipped: member cache partial` is logged at warn
  with both counts, and health is Degraded with `Members who left not checked:
  94 of 100 members known` until a run goes through. A skipped run is retried 5 minutes later instead of in an hour.
  At 50,000 members that refuses any gap over 2,500, while the small drift between the cache and
  the count passes. A run while the server isn't cached is skipped quietly and clears an earlier
  skip from health. A failed page ends the run, logged `reconcile failed` at warn; the next run
  starts over.

## Role rewards

A reward is a role given at a level, a row of `level_roles` (a role has one level; one level may have
several roles), configured on the dashboard's [Rewards page](#dashboard). What a member at level `L`
should hold:

- **`stack`** (the default): every reward role whose level is at most `L`;
- **`replace`**: the roles of the highest rewarded level at most `L` (two roles on that level are
  both held); lower reward roles are removed.

**Two kinds of sync**, both computed from the member's current XP (stored plus unsaved), not from
the level the sync was queued with:

- **Level-up**, queued by the flush that wrote a member's XP past a rewarded level, in the same
  transaction: adds the reward roles of the levels above the one the member came from, up to
  theirs; in `replace` removes the reward roles of lower levels. Roles of earlier levels aren't
  added again, so **a reward role staff took away by hand stays away** until a full sync.
- **Full**: makes the member's reward roles exactly the set above, adding and removing; a level
  gone down loses the rewards above it. Queued by a join (a member whose stored XP reaches the
  lowest rewarded level, whether or not their row was marked left: a member who rejoins holds no
  roles), by reconcile clearing a member's `left_at` (the same rule), and by `kei-kun levels
  resync`.

**The outbox.** A member due a sync has one row in `level_role_syncs`, written in the transaction
that made them due, so nothing is lost to a crash, a restart, a pause or a full queue. A second
sync for a member already due merges into their row: the lower starting level, a full sync winning;
due at once; its generation (`gen`) bumped.

**The path.** Job `rolesync` runs every 30 s, at once when a flush, a join or reconcile queued a
sync, and when the queue empties after a sync: it reads up to 100 due rows whose member isn't
queued already and queues one item per member on the role queue. Until the server is in the
gateway cache after a start it queues nothing (the rows wait) and health names no reward role. The item reads the rewards and
the member's XP, takes the member from the cache (fetching it, 5 s at most, when the cache lacks
it), computes the change and makes it, one `AddMemberRole` or `RemoveMemberRole` per role with the
audit-log reason `Level {level} reward` in the server's language. Then:

- done, or every remaining call refused (a 4xx, logged `role change refused` at warn): the row is
  deleted;
- the member isn't in the server (Unknown Member) or their fetch is refused: the row is deleted;
- a transient failure (a 5xx, a rate limit, a timeout, a lost connection): the sync stops and the
  row is retried after a minute, doubling per attempt up to an hour.

Every write the item makes to its row (the delete, the retry) applies only under the generation it
read, so a sync merged while the item ran (a level-up, a join) keeps its row, due, and the next
`rolesync` runs it. A member who already holds the right roles costs no Discord call.

**Roles the bot can't give** are left out of the change, without a call, while the rest of the
sync goes on (in `replace` the member holds the highest tier the bot can give, so a tier above the
bot never costs them the one below), and named in health: a role at or above the bot's highest role or `@everyone` (`Above the bot's
role`), one managed by an integration (`Managed by an integration`), and one deleted
(`Role deleted`, until staff remove the reward). Place the bot's role above the reward
roles ([setup.md](setup.md#role-order)). Without Manage Roles every call is refused; the
permissions check shows it missing.

**With `reward_roles` off** (the default) in a module On, no role is given or taken and `rolesync`
deletes the rows waiting, those backed off after a failure included; the few already handed to the
role queue finish there without a change. Turning it on therefore changes roles from then on: members
who have the level already get theirs from a [resync](#resync). Only a level-up within 30 s before a
quick off and on, not deleted yet, still gives its role.

**In Shadow**, whatever `reward_roles` says, the module computes each change, logs `would sync roles` at
info with the member, the level and the roles, counts it in health with the last 5 members, makes
no call and deletes the row. Nothing is posted to the mod log. What it skipped is caught up by
`levels resync` once the module runs On with `reward_roles` on.

**The queue**: 2 workers, 1,000 items, 30 s per item, never expiring, paused while a global rate
limit reset is pending and on route `roles` after 5 transient failures within a minute (5 s,
doubling up to a minute). While paused, items wait in the queue and further rows in the table
(`rolesync` takes no more while it holds 1,000). A dropped item keeps its row. At shutdown the queue
runs what waits beside the last flush, inside the host's budget; the rest keep their rows for the
next start.

**Rewards added later** reach the members already past their level at their next full sync; a
resync (the Rewards page's **Sync roles**, or `levels resync`) gives them to everyone now.

### Resync

The Rewards page's **Sync roles**, the member page's **Sync roles** for one member ([Dashboard](#dashboard),
`levels.rewards`) and the command

```sh
docker compose exec kei-kun /kei-kun levels resync [--member USER_ID]
```

queue the same rows. The command queues a full sync for every member in the bound server (`left_at` unset) whose stored XP reaches
the lowest rewarded level, in pages of 1,000 by member, or for the one member given whatever their
XP (below the lowest reward it removes reward roles), merging into syncs already queued, and prints
`levels resync: <n> members queued`. It reads `DATABASE_URL` (one attempt) and the binding, never
migrates, and calls nothing on Discord: the running bot's `rolesync` takes the rows within 30 s.
Members already right cost no call, so a resync of the whole server costs Discord only the
changes. Run it after adding a reward that members already passed, and after
turning on `reward_roles`.

While `reward_roles` is off (except in Shadow) a resync is refused and queues nothing: the dashboard's
confirmation says *Give reward roles: off*, and the command prints `levels.reward_roles is off,
nothing queued` and exits 1. While the module is Off the dashboard has no *Sync roles*. The command reads the stored settings, which a running bot follows only
when they were saved on the dashboard: after `settings set levels reward_roles true`, restart the bot
before the resync, or it deletes the rows.

## Importing from Amari

Members' XP comes over from Amari once, at cutover, from Amari's **leaderboard export**: the JSON
file the server's admin saves from Amari's website. kei-kun never calls Amari. The dashboard's
**Import** page (`levels.import`) and the command

```sh
docker compose exec kei-kun /kei-kun levels import-amari [--dry-run] [--replace] [--allow-incomplete] [--map levels|raw] [--by USER_ID] FILE
```

run the same import (the command reads `DATABASE_URL` and the binding, never migrates; the file is
inside the container, for example in a mounted directory).

**The file**: at most 20 MiB and 200,000 members. Read: `guild` (the server), `guild_name`,
`taken_at`, `rewards` (`roleID`, `level`), `roles` (`name`, `color`), and `leaderboard`: `members`
(`id` as a string, `exp`, `level`) and the export's own paging record, `total_count`,
`pages_read`, `pages_available`, `failed_pages` and `order_violations`. `weekly_leaderboard`,
`weeklyExp` and anything else are ignored. A file that isn't such an object, a member without an
ID, XP or level, a negative or huge value, a member listed twice, or more than 1,000 rewards or
roles is refused as a whole. `failed_pages` and `order_violations` are only counted.

**Amari's curve**: level `L` from `35 + 20(L − 1)²` XP (level 1 at 35, 2 at 55, 10 at 1,655), level
0 below 35. Every row's level is checked against it at the row's XP.

**The mapping** (`--map levels`, the default): each member keeps their Amari level and their
progress through it, as a share of our level's need: Amari level 10 at 1,845 XP (half way to 11) is
our level 10 half way, 5,225 XP. Order is kept. `--map raw` takes Amari's XP as it is, so levels
change with the curve. Both are capped at 1,000,000,000.

**Refusals**: nothing is written when

- the file is another server's (`guild` isn't the bound server);
- a row's level isn't the curve's at its XP (the mismatches are listed);
- the export is incomplete: no paging record (`total_count`, `pages_read` or `pages_available`
  missing), a failed page, fewer pages read than available, rows out of order, or fewer members
  than `total_count`. `--allow-incomplete` (the page's *Allow incomplete export*) imports it anyway, with a
  warning;
- an earlier import wrote XP (`xp_changes` rows `via 'import'`), unless `--replace`.

**The run** is one transaction. It takes the import lock first: a second import while one runs,
from the dashboard or the command, is refused (`409` `import_running`; the command exits 1 with
`import running`). The dashboard also reads one upload at a time: another upload while one is read
is `409` `import_running` too. A write then takes the flush's lock, so a flush waits and adds its XP on top, and
locks the members' rows in user order. Every member whose XP differs from the mapping's gets it
(a member without a row gets one, in the server until reconcile says otherwise; messages, this week's XP and
`left_at` of a held row are kept; a written dashboard import runs reconcile at once, the command's
waits for the hourly run, and one while the module is Off for the next start in Shadow or On), with one `xp_changes` row each (`via 'import'`, the actor:
the dashboard's viewer or `--by`, reason `Amari import`). Members kept here that the file lacks are
left alone. No role sync is queued and nothing is announced. A second run with `--replace` and the
same file writes nothing. Once the file is read, a dashboard import runs on when its page is closed;
a shutdown of the bot ends it, with nothing written.

**Its state** (`GET /import`) stays on the page, also after leaving it: that an import runs, else when the
last one was written, by either way, and what it added and changed; then, until reconcile ran through,
*Marking members who left*; then *Sync roles*, until every member's sync was queued since, or a link to
*Rewards* while *Give reward roles* is off. While the module is Off it says *Not synced: Levels is Off* in place of these, until every sync was queued.

**The report** (the dry run's, and the import's): the file's server, export time and pages; the
refusals and warnings; members to add, to change and unchanged; earlier imported changes; curve
mismatches (the first 100 listed); members per level at Amari, after the mapping and here now;
the 20 members with the most Amari XP with their XP before and after; and Amari's rewards beside
the configured ones (by role: Amari's level, ours, and whether they match). Rewards are never
written: configure them on the Rewards page. The dry run runs in a `READ ONLY` transaction and
exits 0 whatever it would refuse; a refused import exits 1. The command prints the report; the
page shows it, and the dashboard's import is in the audit trail (`Amari import: 12,000 members,
9,000 added, 2,500 changed`, or `Amari import refused: imported`).

### Cutover

In this order:

1. rewards configured as Amari's (the report lists Amari's); the module in Shadow, counting beside
   Amari;
2. the module On with `reward_roles` on, while Amari still runs, so a member is never without a bot
   giving roles (both give the same roles for a few minutes);
3. Amari's levelling stopped;
4. the leaderboard exported, then a dry run and the import;
5. reconcile run, so imported members who have left are marked left: a minute or two after a
   dashboard import (it runs reconcile at once), up to an hour after the command's; of one while the
   module is Off, about 2 minutes after the next start in Shadow or On;
6. **Sync roles** on the Rewards page: every member's roles matched to their imported level.

XP kei-kun counted before the import is replaced (Amari counted the same messages); XP earned
between stopping Amari and the import is lost (minutes). The Import page lists these steps with
links to Rewards, Modules and Settings.

## Commands

The module declares the capabilities `levels.xp` (changing XP) and `levels.rewards` (managing role
rewards, Manage Roles required), Staff by default, `levels.import` (the Amari import; dangerous, the
owner and Administrators only; [access.md](access.md#catalog)), and the scope `levels.no_xp`.
`levels.cards` (the cards' look, Staff by default) gates the [Level cards page](#dashboard),
`levels.rewards` the [dashboard's](#dashboard) reward changes and resyncs, `levels.import` the
Import page, `levels.xp` [`/xp`](#xp) and *Adjust XP*.

### /rank

`/rank [member]`, for everyone (`core.Public`): a member's level, rank and XP. `member` defaults to the
member who ran it.

The answer is an image, the member's [card](#cards): their avatar and display name (server ones
first), `Level <level>`, their place (`#<rank>`, gold, silver or bronze for the first three), a bar
of their progress through the level with `<into> / <need> XP` (at the top level, 838, a full bar and
`Max level`), all their XP, [this week's](#saving-xp) (`1,240 XP this week`, left out when there is none), the reward role of the highest level among those they hold now, with
its colour, and their [badges](#badges). Its description (alt text) says the same in words. Numbers are in the reader's language. Under it is the
button [*Style*](#style).

- **XP**, in all and this week's, is the stored count plus what the buffer holds unsaved, so a message's award
  shows at once. **The rank** is by stored XP, up to 10 s behind: one plus the number of members in
  the server with more stored XP, so equal XP is an equal rank (1, 2, 2, 4). Members who left and
  members with no XP are not counted.
- **Not ranked**: a member who left (their XP is kept and shown), and one whose XP is all unsaved
  yet.
- **Refusals**, ephemeral: a bot `Bots earn no XP.`; a member with no XP, stored or unsaved, `No XP
  yet.`
- **Private by default**: ephemeral, in the member's Discord language, with [*Post here*](commands.md#post-here). With
  `rank_answers` `public` it is posted in the channel, in the server's language, when the member and the bot may write
  there and the cooldown has ended; otherwise it comes privately with the button. A public answer that fails before
  anything is posted gives the cooldown back; one whose card fails later shows an error in the channel, which counts.
- It pings nobody (`allowed_mentions` empty). One database read (2 s at most) finds the member's XP;
  then it defers, and the card follows, usually well within a second and in 15 s at most.

### Badges

A row of pills under the card, each an icon, a number and a word. They are worked out when a card is drawn, never awarded or
stored: nothing is announced, and one that no longer holds is gone from the next card. There is no setting for them.

| Badge | From | Counts |
|---|---|---|
| `2 years` | 1 | full years in the server since the member last joined |

- **Without a badge** the card has no row and is 144 units high instead of 178.
- **The date** is the one Discord gives for the member: with the press for `/rank` and *Style*, from the member cache for a
  member picked under a [leaderboard](#leaderboard). Who leaves and returns starts again. No badge without a date, as for a
  member who left or isn't in the cache.
- **After a lost gateway session** the cache still has the members who left meanwhile. Picked under a leaderboard, one who
  stayed away keeps the badge until the bot restarts, and one who returned has their old years until the bot has read the
  member list again.
- A year is full on the anniversary, to the second, in UTC; that of February 29 is on March 1 in other years.
- **A row too wide for the card** has the numbers alone in every pill. The description of the image always has the words.

### Style

The button *Style* under every rank card, a posted one too, is for everyone (`core.Public`) and answers whoever presses it,
ephemerally, with **their own** card and two menus, the background and the color of it. A menu lists what the member has at
their level, the one in use selected; above the card is what comes next (`Next: Dots at level 10`). A pick is saved at once
and the card drawn again, one at a time for each member: after two quick picks it shows both.

| Level | Background | Color |
|---|---|---|
| 0 | Server background, Plain, Glow | Server color, Blue, Green, Red |
| 1 | Waves | Teal |
| 2 | | Pink |
| 3 | Rings | Violet |
| 5 | Aurora | Lime |
| 10 | Dots | |
| 15 | | Blossom |
| 20 | Lines | |

- **Where it shows**: on the member's rank card, whoever opens it. The leaderboard keeps the server's look, and a card
  posted before keeps the one it was drawn in.
- **Server**, the default, is the look staff set on the [Cards page](#dashboard), a later change included. Each menu has its
  own: a color of one's own on the server's background draws an uploaded image with that color for the level, the bar and
  the ring.
- **The level is checked when picking and when drawing.** After `/xp` lowers it, a look above it is drawn as the server's
  and is back with the level. A menu opened before refuses it and comes back without it.
- **XP isn't touched.** A member whose first XP isn't saved yet gets their row with the pick, without XP, and the next save
  adds to it.
- Someone without XP gets `No XP yet.`
- There is no setting for it, and no gold, silver or orange, which are the first three places'.

### /leaderboard

`/leaderboard`, for everyone (`core.Public`, its buttons and menu too): the members in the server with XP, most first, ten a page.

The answer is an image, a [card](#cards): the heading *Leaderboard*, then a row per member with their
place, avatar, display name (server ones first), level, XP and progress through the level. Under it
are the buttons *Previous* and *Next*, each disabled when there is no page that way, *This week*, and the menu
*Member*. The image's description (alt text) has a line per member, `#<rank> <name>: Level <level>,
<xp> XP`. It pings nobody (`allowed_mentions` empty). Numbers are in the reader's language.

- **Who is listed**: members in the server with stored XP, by stored XP (up to 10 s behind; unsaved
  XP isn't counted, as for `/rank`'s rank). Members who left and rows at 0 XP are not listed. Equal
  XP is an equal rank (1, 2, 2, 4), and a tie is ordered by user ID, so the order is stable.
- **This week** turns the same message to the members by the XP they earned this week, headed *This week*: their place
  and XP are the week's, their level and progress those of all their XP. Everything else is as on the leaderboard of all time, to
  which *All time*, in the button's place, goes back. The week is the one of [Saving XP](#saving-xp); XP from staff or the
  import isn't in it. A week without XP yet says `No one has XP this week.`, with *All time*. A page of a week that has
  ended turns to the first page of the new one.
- **Paging** is by position, not page number: *Next* continues after the page's last member,
  *Previous* shows the ten before its first. XP changing between presses may skip or repeat a
  member. Past the end (members left or lost XP since) a press shows the last page; with fewer than
  ten members above it now, *Previous* shows the first page; with no member left on the leaderboard
  the message says `No one has XP yet.` and loses its image and controls.
- **From a row to the member**: names in an image can't be tapped, so the menu under it, *Member*,
  lists the page's ten. Whoever picks one, not only the member who ran the command, gets that
  member's rank card ephemerally under their mention, their profile one tap away. That mention alone
  is allowed (`allowed_mentions` names the member), so that Discord sends the user along with it;
  an ephemeral edit pings nobody.
- **Only the member who ran it** may press its buttons; anyone else gets `Not allowed.`
  ephemerally. The buttons keep working after a restart: everything a press needs is in the button.
- **Refusals**, ephemeral: no member with XP, `No one has XP yet.` (to the command and to a
  press).
- **Private by default**, in the member's language, with [*Post here*](commands.md#post-here), which posts the page
  shown. `leaderboard_answers` `public` posts it at once as for `/rank`, in the server's language. The buttons of a
  posted page stay with the member who asked, the menu is for everyone, and turned pages are in the server's language.
- One database read (2 s at most) for the command and for each press, which defer and then edit in
  the image. A page reads at
  most 22 entries of `xp_rank_idx` (this week's of `xp_week_idx`), inside a tie of thousands too; *Previous* and the last page also
  count the members above (the index near the top, at worst one pass over `xp` lower down).

### /xp

`/xp set|add|remove <member> <amount> <reason>`, for `levels.xp`: sets a member's XP, gives them XP or
takes it. *Adjust XP* on the [member page](#dashboard) makes the same change. The answer, ephemeral,
is what it did: `XP: 1,500 → 1,600 (level 5)`.

- **Amount**: 0 to 1,000,000,000 to set, from 1 to add or remove. The result stays within 0 and
  1,000,000,000: removing more than there is leaves 0. **This week's XP** goes down by as much as the XP does, to 0 at
  the least, and never up: what staff give isn't earned this week. **Reason**: required, at most 512 characters.
- **Whose**: any user but a bot, members who left included (by ID). They keep the change for
  when they rejoin.
- **What the member has earned counts.** A change first saves everything unsaved, then works on the
  member's stored XP, so `set` is exact and `remove` takes from what they have now. XP they earn
  while it runs is added on top. Changes, the import and saves follow each other, so two moderators
  adding 100 at once give 200.
- **Roles follow the level.** A change to another level queues a full [role sync](#role-rewards) in
  the same transaction, up or down, which starts at once; one within the level queues none, nor does
  one for a member who left (their rejoin syncs them). No level-up is announced.
- **Recorded**: every change is a row of `xp_changes` (who, when, why, from what to what, and
  whether by command or dashboard) and a post in the mod log (`logs.mod`): member, moderator, XP and
  level before and after, reason; from the dashboard its footer says `via dashboard`, and the
  [audit trail](dashboard.md#audit-trail) has it too.
- **Made once**: a change whose commit got no answer is tried once more, and finds itself made if it
  was. The dashboard sends a failed change again under the same ID, so a retry never counts twice.
- **Refusals**, ephemeral: a bot, `Bots earn no XP.`; an amount or reason out of bounds; the XP being
  that already, `XP: no change.`; the database down, `XP can't be saved right now. Nothing changed.`
  When it failed while saving, and the second try too: `The database gave no answer. Check the
  member's XP before trying again.`

`/xp` isn't registered in Shadow. *Adjust XP* works there, as XP counts in Shadow: the row is
written, its role sync only logged and its mod-log post not sent.

## Cards

`/rank` and `/leaderboard` answer with PNG images the bot draws itself (`cards.go`,
`internal/levels/internal/card`), 840 pixels wide for the ~400 Discord gives an image on a phone,
where the smallest text is 12 pixels. They are dark cards that read on both of Discord's themes,
in shades of one accent color, which is lightened or darkened where it wouldn't be legible. The
leaderboard gives the first three places a larger row in gold, silver and bronze, and marks the row
of the member who ran the command.

- **Description**: every image carries its facts as text (the attachment's description, read by
  screen readers), in the language of the image.
- **Names**: Latin, Cyrillic, Greek, Arabic, Hebrew, Chinese, Japanese, Korean, Thai, Lao, the main
  Indic scripts, Burmese, Khmer, Georgian and Armenian, emoji in colour, maths letters and common
  symbols are drawn with embedded fonts, right to left where the script is. Han characters have
  their Japanese forms. A character no font has is drawn in its plain form (a circled letter as the
  letter) or left out; a name of which nothing is left is drawn as the username. Stacked accents
  are cut to three, and a name too long for its place ends in `…`.
- **Avatars** come from `cdn.discordapp.com` (443, no redirects) as PNGs, the first frame of an
  animated one: at most 512 KiB and 512 px each, 8 at once, kept decoded for an hour within 8 MiB.
  A card waits 1.5 s for all of its avatars; one that is missing, fails or is late is drawn as the
  name's first letter on a colour of the member's own, and one that failed isn't asked for again
  for a minute. Cards needing the same avatar at once share one download. A member without an avatar gets the letter too.
- **Limits**: two cards are drawn at once, the others wait; the whole answer has 15 s, after which
  it says it failed. Measured on a desktop processor (Ryzen 7 5800XT): 9 ms and 1.6 MB allocated for
  a rank card (with badges 1.5 ms more), 26 ms and 6 MB for a full page; files of 50 to 180 KiB (a photo behind a page may
  make it 500). A rank card on a background not drawn lately takes 12 to 25 ms more (Plain 1); nine to eleven are kept (with and without
  [badges](#badges) counts as two), 11 MiB at most with the leaderboard's.
- **Contrast**: a built-in background is darkened, softly, wherever it is brighter than the texts allow, whatever the color:
  names, badges and the small grey texts have at least 4.5:1 on every pixel, the large level and the badges' icons 3:1 (WCAG AA), which a test holds. On an
  uploaded image a rank card has a dark panel for the same.
- **The look** is the server's, set on the dashboard's [Cards page](#dashboard), and on a rank card what its member
  [picked](#style) instead. An uploaded
  background is decoded within its limits, cut to the cards' shape, darkened under the text when
  drawn, and stored as a new JPEG: nothing else of the file is kept.

The fonts (Inter, Noto and Twemoji, 8.4 MiB) are in the binary, with their licences and sources in
`internal/levels/internal/card/fonts`; `scripts/card-fonts.py` builds them.

Level-up announcements stay text ([ADR 0015](adr/0015-levels.md) §16): one line
per member in one message per channel, which an image each would drown out.

## Dashboard

The Levels [page](dashboard.md#feature-pages)'s tabs besides Settings, under `dashboard.use`. There while the module runs (not while it is down for invalid settings).

- **Leaderboard** (`/m/levels/leaderboard`): the members `/leaderboard` lists, in its order and with
  its ranks: place, name (opening the member page), level, XP and, on a wide screen, messages (none
  for a member whose XP an import set). 50 at a time with *Load more*. **Search members** finds by
  username, display name, server name or ID, and keeps everyone's place on the whole leaderboard.
  For every viewer: `/leaderboard` shows the same to anyone in the server.
- **Rewards** (`/m/levels/rewards`): the rewards by level, each with its role (colour and name;
  "Deleted role <id>" for one gone from the server) and, when the bot can't give it, its state:
  *Above the bot*, *Managed* or *Deleted* (skipped at sync, as [Role rewards](#role-rewards) says).
  Above them the reward settings (`reward_mode` and the others about rewards), which change here and not on the
  Settings tab; a viewer without `settings.view` reads the mode in force ("Reward roles kept: All
  reached" or "Highest only"). The list has the count against the limit (`5 / 100`).
- Holders of `levels.rewards` also get **Add reward** (a level and a role) and a *Remove* button
  per reward, which asks first. The role picker lists the server's roles highest first; those the
  viewer can't add are listed disabled with the reason: *managed*, *above the bot*, *above your
  role*, or *level N* for one rewarded already. A refusal shows under the form; when it comes from
  the list having changed meanwhile (another member added that role, or removed the reward) the
  list reloads beside it.

- **Cards** (`/m/levels/cards`, `levels.cards`): how the [cards](#cards) look: the accent color, the
  background (*Glow*, *Aurora*, *Waves*, *Rings*, *Plain*, or *Image*, the uploaded one), and
  **Upload**, **Replace** and **Remove** for that image. Beside the form both cards as the bot would
  draw them in the look being edited, redrawn as it changes: the viewer's own rank card with made-up
  numbers, and a page of made-up members around them. **Save** puts the look in use from the next
  card on; an uploaded image is kept at once and picked in the form, and replaces the one in use if
  *Image* already was. Members pick [their own](#style) for their rank card. Cards posted before keep their look. A look someone else saved since the edit
  began isn't overwritten: the page says [Changed elsewhere](dashboard.md#changed-elsewhere), and
  **Reload** takes it with the edits made here kept over it.

- **Import** (`/m/levels/import`, `levels.import`): the last import and what is left to do after it; the export
  file (refused over 20 MiB before sending), *XP* (*Levels kept* or *Raw XP*), *Replace earlier
  import* and *Allow incomplete export*; **Preview**, which shows the report; **Import**, enabled
  after a dry run without refusals of the same file and choices, which asks first with the
  counts, and the rewards that differ, and sends the file again. Changing the file or a choice drops
  the report. The cutover steps follow with their links.
- **The member page's Levels panel** (left out while the module is Off): the member's level, rank (*Not ranked* for one who left or has
  no stored XP), XP, this week's XP, messages and progress to the next level, for every viewer. Holders of
  `levels.xp` also see the last 10 changes to their XP and **Adjust XP**: *Add*, *Remove* or *Set*,
  an amount and a reason, as [`/xp`](#xp). Setting XP that someone else changed since the panel was
  loaded is held back and shows their change; adding and removing go on top of it. Holders of
  `levels.rewards` see **Sync roles**.

Reading needs `dashboard.use`; adding, removing and resyncing need `levels.rewards`, which also
requires Manage Roles: the permission a person needs to give roles by hand. The cards' look needs
`levels.cards`, the import `levels.import`, changing XP and reading its changes `levels.xp`.

| Route | What |
|---|---|
| `GET /api/m/levels/rewards` | `{"rewards": [reward…], "roles": [role…], "mode"}`. A reward is `role`, `level`, `name` and `color` (from the cache; `""` and `0` when deleted) and `state`: `ok`, `above_bot` (at or above the bot's highest role), `managed`, `deleted`; by level, then role ID. A role is `id`, `name`, `color`, `refusal` (`""`, or why the viewer can't add it: `managed`, `above_bot`, `above_you`, `rewarded`) and `level` (the level it is the reward of, `0` none), highest first, `@everyone` left out. `mode` is `stack` or `replace`. `syncs` is whether role syncs make their changes: `on`, `off` (`reward_roles` off: dropped), `shadow` (logged, no role changed: the module in Shadow) or `feature_off` (none made: the module Off). `outbox` is the syncs waiting: `due` (for their turn) and `retrying` (backing off after a transient failure). |
| `POST /api/m/levels/rewards` | Adds a reward (`{"level", "role"}`) and answers the rewards as `GET` does. |
| `DELETE /api/m/levels/rewards/{role}` | Removes the role's reward and answers the rewards. Members keep the role. `404` `not_found` when the role has none, or `{role}` isn't an ID. |
| `GET /api/m/levels/resync` | `{"members", "syncs"}`: how many members a resync would queue now (`syncs` as in the rewards), counted page by page through the resync's own query; `?member=<id>`: `1`, the one member, as the CLI's `--member` counts. Another parameter, or a `member` that isn't an ID, is `400` `bad_request`. |
| `POST /api/m/levels/resync` | Queues a full role sync for every member in the server whose XP reaches the lowest reward, as `levels resync` does ([Resync](#resync)), body `{}`; or, body `{"member": "<id>"}`, for that member alone whatever their XP, as `--member` does. Answers `{"queued", "outbox"}`. Allowed while syncs are `shadow`, where the rows are logged; `422` `validation`, nothing queued, while they are `off` or `feature_off`. |
| `GET /api/m/levels/leaderboard` | `{"items": [row…], "next", "people"}`: the members in the server with saved XP, most first, ties by ID. A row is `rank` (equal XP, equal rank), `user`, `level`, `xp` and `messages` (`null` after an import); `people` names them. `?limit=` 1 to 100 (50), `?before=` the last page's `next`, `?q=` only members whose name contains it or whose ID (or mention) it is, still at their place among all. The cursor carries the last row's place, so the next page doesn't count. A page reads its own rows through `xp_rank_idx`; a search passes over the ranked members once (50,000 members, a name matching all: under 0.1 s). |
| `GET /api/m/levels/members/{user}` | `{"xp", "week", "level", "into", "need", "rank", "messages", "changes", "people"}`: XP, `week` (this week's) and messages with what is unsaved, `into` of `need` XP through the level, `rank` as `/rank`'s (`0`: not ranked), `messages` `null` after an import. All zero for someone without XP. `changes`, only for `levels.xp`: the newest 10, each `id`, `actor` (`null`: nobody named), `via` (`command`, `dashboard`, `import`, `cli`), `oldXp`, `newXp`, `reason`, `at`; `people` names their actors. `404` when `{user}` isn't an ID. |
| `POST /api/m/levels/members/{user}/xp` | Changes the member's XP for `levels.xp`: `{"op", "amount", "reason", "once", "base"}`, `op` `set`, `add` or `remove`, `once` an ID made up per change (at most 64 characters; the same one again changes nothing more), `base` for `set` the `id` of the newest change shown (`0` none). Answers `{"oldXp", "newXp", "oldLevel", "newLevel"}`. `422` `validation` for `amount`, `reason`, a bot or a `once` used for another change, and while the module is Off; `409` `conflict` for a `set` when a newer change exists; `404` for an ID no account has; `503` `discord_unavailable`, or `xp_unsaved` when the database takes no writes (nothing changed). Audited. |
| `GET /api/m/levels/cards` | `{"accent", "background", "version", "hasImage", "imageRev"}`: the accent as `#rrggbb`, the background's name (`plain`, `glow`, `aurora`, `waves`, `rings`, `custom`), how often these two were saved, whether an image is uploaded, and a number that changes with it. |
| `POST /api/m/levels/cards` | Saves `{"baseVersion", "accent", "background"}` and answers the look. `422` `validation` for `accent` (not `#RRGGBB`) or `background` (unknown, or `custom` with no image), `409` `conflict`, its `data` the look as it is now, when it isn't at `baseVersion` any more. Audited. |
| `POST /api/m/levels/cards/image` | Uploads the custom background, body `multipart/form-data` with one `file`, and answers the look: a PNG or JPEG of at most 4 MiB, each side 200 to 8192 px and at most 4 megapixels (2²² pixels) in all. `422` `validation` for `file` when it isn't one, `409` `upload_running` while another is read, `413` `too_large`, `503` `timeout` past 30 s, decoding included. Audited. |
| `DELETE /api/m/levels/cards/image` | Removes it and answers the look; cards using it go back to *Glow*. `404` `not_found` without one. Audited. |
| `GET /api/m/levels/cards/preview` | A card as an `image/png`: `?card=` `rank` or `leaderboard`, `?accent=`, `?background=`. One is drawn at a time. |
| `POST /api/m/levels/import/dry-run` | The report of [Importing from Amari](#importing-from-amari), nothing written. Body `multipart/form-data`: `file` (the export, at most 20 MiB), and optionally `map` (`levels`, `raw`), `replace` and `allowIncomplete` (`true`, `false`). Not audited. |
| `POST /api/m/levels/import` | The import, the same body, answering the report: `written` is `false`, with `refusals`, when it wrote nothing. Audited. `400` `bad_request` for another field, a value out of range or a file that isn't an export (the message says why), `409` `import_running` while another import runs, `413` `too_large` past the limit. |

Errors on a change:

- `403` `missing_capability`: the viewer doesn't hold `levels.rewards` (Manage Roles included).
  Besides it and a database failure, `POST /resync` fails only with `422` while `reward_roles` or the module is off.
- `422` `validation`, with one field problem whose message is the reason: `level` outside 1 to
  838 (the curve's last level); `role` for `@everyone`, a role not in the server, a managed role,
  one at or above the bot's highest role, one at or above the viewer's highest role (the server's
  owner has none), or one rewarded already (at any level); `""` once the server has 100 rewards.
  Additions run one at a time, so the limit holds.
- `503` `discord_unavailable`: the server, its roles or the bot's member aren't cached yet (after
  a start); nothing is changed.

Adding or removing a reward queues no role sync: members who reach a new reward's level later get
it with their level-up; those already past it get it at their next full sync, and a resync gives it
to them all now. The page's **Role syncs** box shows the outbox and whether syncs run, and, for
`levels.rewards`, **Sync roles**, which asks first, naming how many members it would queue
(`GET /resync`); two resyncs at once merge (one row per member). A resync of 50,000 members
answers in well under a second; while syncs are due and not off the page asks again every 3 s, so
the counts fall as `rolesync` works through them. The member page's **Sync roles** is for that
member, with the same confirmation (`Members: 1`). Every change is in the [audit trail](dashboard.md#audit-trail), in the server's
language: `reward: level 10 @Regular (<id>)`, `reward removed: @Regular (<id>)` (a deleted role by
its ID alone), `role sync: 412 members`, `role sync: member <id>`, `XP of <id>: 1,500 → 1,600`, `level cards: #6d7cff, glow`,
`level cards: background uploaded`, `level cards: background removed`.

## Health

*Last save* (the last run that left nothing unwritten) and, once nonzero, *Not recorded*; under
*Technical*, also once nonzero, *Unsaved members* (held with unsaved counts, a kept batch's included; while a
batch is kept, the larger of the two, so approximate), *Thread channel unknown* and *Member roles unknown*. The group *Since start* has *Roles changed*,
and *Announced* with `announce` on; *Role changes refused* and *Announcements dropped* show once
nonzero. In Shadow the group *Shadow* has *Would change roles* (with the last 5 members) and *Would
announce*. Its queues are *Role changes* and, with `announce` on, *Announcements*.

Never Down. Degraded with:

- `XP not saved for <age>` once flushes have failed for a minute (each failure logs `flush failed` at
  warn, at most once a minute with the count since the last);
- `Too much unsaved XP: some was lost` for a minute after the bound refused a message;
- `Members who left not checked` while the last reconcile was skipped for a partial member cache;
- each reward role the bot can't give ([Role rewards](#role-rewards));
- `Announcement channel deleted` (`channel` mode: the channel absent from the cache, or answered
  Unknown Channel), leading to `announce_channel`;
- `Missing permissions` for each channel paused for permissions where announcements still go (in
  `here` mode it so shows only while members level up there), with when it is tried again;
- a queue's backlog or pause.

## Storage

`levels_flush (guild_id, seq)`, migration `00025_levels_engine.sql`: the flush's commit marker.
XP goes to `xp` (`00007_levels.sql`), which the module owns. Migration `00026_levels_members.sql`
adds `xp.left_at` and replaces the leaderboard index with `xp_rank_idx (guild_id, xp DESC, user_id)
WHERE left_at IS NULL AND xp > 0`: the rows any list shows, in the leaderboard's order. Migration
`00027_levels_roles.sql` adds `level_role_syncs (guild_id, user_id, from_level, next_at, attempts,
gen)`, the role syncs' outbox (`from_level` NULL: a full sync), indexed by `(guild_id, next_at)`,
and the function `levels_cum(level)`, the curve's total for a level, against which the statements
that queue full syncs compare a member's XP. The rewards are `level_roles` (`00007_levels.sql`).
Migration `00037_levels_changes.sql` adds `xp_changes (id, guild_id, user_id, actor_id, via, old_xp,
new_xp, reason, at)`, every XP change staff or an import make (`via` `command`, `cli`, `dashboard`
or `import`; nothing writes `cli` yet), indexed by `(guild_id, user_id, id DESC)`. Migration
`00054_levels_change_request.sql` adds its `request`, the interaction or dialog that asked, unique
per actor (NULL for the import). Changes are kept.
Migration `00039_level_cards.sql` adds `level_cards (guild_id, accent, background, image, image_rev,
version)`, the [cards'](#cards) look, the uploaded background in it; no row while the look is the default.
Migration `00066_levels_imports.sql` adds `levels_imports (guild_id, imported_at, inserted, changed, marked_at,
synced_at)`, the last import and whether members who left were marked, and all roles synced, since (by
a sync that began after it).
Migration `00080_levels_week.sql` adds `xp.week_start` (a Monday, NULL before the member's first award since) and `xp.week_xp`, and
`xp_week_idx (guild_id, week_start, week_xp DESC, user_id) WHERE left_at IS NULL AND week_xp > 0`.
Migration `00081_levels_styles.sql` adds `xp.background` and `xp.color`, the names of what the member picked for their card
(NULL: the server's).

## Permissions

View Channel, Send Messages and Send Messages in Threads, for the announcements;
Embed Links and Attach Files too, for posted cards ([Post here](commands.md#post-here)).

## Memory

What levels keeps in memory, and the limits, are in the [memory budget](architecture.md#memory-budget). With a few
thousand members the XP not yet saved is about 0.2 MiB. The cards' fonts are read when first needed: about 2 MiB for
Latin and Cyrillic, 22 MiB with all of them.
