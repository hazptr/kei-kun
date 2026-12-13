# Levels

Package `internal/levels` ([ADR 0015](adr/0015-levels.md)). Members earn XP for chatting and reach
levels on a fixed curve. This version (slice L1) counts XP: the chain step, the buffer of unsaved
XP, the flush to the database, the last flush at shutdown, health and the notices of dropped XP.
Leaving and rejoining, role rewards, announcements, `/rank`, `/leaderboard`, `/xp`, the dashboard
pages and the Amari import come in later slices.

## Earning XP

The module is the message chain's last step, after anti-spam and `github`'s references: it sees
every message anti-spam lets through. Spam anti-spam acts on is dropped before it and earns
nothing; in anti-spam's shadow mode nothing is dropped and the cooldown is the only limit. A
message another step claimed (a tag's answer) still earns XP. The step always passes, makes no
database statement and no Discord call.

A message counts when, in order:

1. `enabled` is on;
2. it is a member's own message: not from a bot, a webhook or the system, of type default or
   reply (a thread's or forum post's first message is a default message). Edits never count;
3. its channel isn't in `exempt_channels`, nor a thread whose parent is. The parent comes from the
   channel cache: with `exempt_channels` set, a channel the cache lacks (in practice an uncached
   thread) earns nothing and is counted in health as `Parent unknown`, so a no-XP forum's threads
   never earn through a cache miss. With no exempt channels the cache isn't read;
4. none of the member's roles (from the message) is in `exempt_roles`. Staff earn like anyone.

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

## Settings

The `levels` group ([configuration.md](configuration.md#levels)):

| Key | Default | Meaning |
|---|---|---|
| `enabled` | `false` | Count XP. Off: nothing is counted; what is already counted is still saved. |
| `cooldown` | `1m` | Least time between two awards to one member, 10 s to 1 h. |
| `xp_min`, `xp_max` | 15, 25 | An award's range, each 1 to 1000, `xp_min` ≤ `xp_max`. |
| `exempt_channels` | empty | No-XP channels (text, announcement, forum, voice, stage), at most 25; their threads too. |
| `exempt_roles` | empty | No-XP roles, at most 25. |

## Saving XP

Awards go into an in-memory buffer, one entry per member (24 B): unsaved XP and messages, the time
of their last award and its channel. An entry is held while the member has unsaved counts or an
award inside the cooldown, and is evicted at the first flush after both end.

**The flush** runs every 10 s. It moves every member's unsaved counts into a batch sorted by user,
and writes it in one transaction (15 s at most): per 5,000 rows one statement adding each member's
XP (capped), messages and last award to their `xp` row. Nothing unsaved, no statement.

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
  batch on it, which counts it once in the database it now writes to.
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

## Health

`Unsaved members` (held with unsaved counts, a kept batch's included; while a batch is kept, the
larger of the two, so approximate), `Last flush` (the last run
that left nothing unwritten), `Parent unknown` and `Not recorded` counts once nonzero. Degraded with
`XP not saved for <age>` once flushes have failed for a minute (each failure logs `flush failed`
at warn, at most once a minute with the count since the last), and `Buffer full` for a minute after
the bound refused a message. `Off` while `enabled` is off. Never Down.

## Storage

`levels_flush (guild_id, seq)`, migration `00025_levels_engine.sql`: the flush's commit marker.
XP goes to `xp` (`00007_levels.sql`), which the module owns.

## Memory

Measured at the bound (`TestScaleBufferMemory`): the buffer at 100,000 members 5.0 MiB, a batch of
100,000 rows 3.05 MiB; a kept batch and the final one coexist only in `Drain`, ~11 MiB in all. A few
thousand members normally, ~0.2 MiB. A message from a held member allocates nothing
(`TestScaleNoAllocHeld`, ~130 ns each).
