# 0015. Levels: XP, role rewards, /rank and /leaderboard

- Status: Accepted (2026-12-13)
- Date: 2026-12-13
- Deciders: the maintainer

## Context

The bot replaces Amari (plan, *Levels*): members earn XP for chatting, reach levels, get roles at
chosen levels, and look up their rank and the leaderboard. Rollout step 4 imports Amari's XP and
then removes Amari. Nothing of levels is built. What exists:

- **The schema**, `00007_levels.sql` (owner `levels`): `xp (guild_id, user_id, xp, messages,
  last_award_at)` with `xp_leaderboard_idx (guild_id, xp DESC)`, and `level_roles (guild_id,
  role_id, level > 0)` keyed by role. The level is derived from `xp`, never stored. ADR 0013 §1
  lists both as "table only".
- **The module's shape**, ADR 0003 §1: a chain step, a `Worker` and a `Commander`. The chain is
  declared in `main` (today `antispam`, then `github`'s references); levels is last (§1). A `Drop`
  stops the chain, so spam that anti-spam acts on never reaches later steps; shadow mode never drops.
  Decided with the maintainer (ADR 0003): a tag-claimed message fires no auto response **but earns
  XP**.
- **Role rewards are records staff add and remove**, so they are feature data in `level_roles`
  with their own dashboard page, never settings (ADR 0004 §1).
- **Side effects go on a queue** (ADR 0014 §1): the chain step only decides, in memory or with
  statements under `db.Bound`; role changes are Discord calls and run on an `actionq` queue, under
  the global and per-route pauses (5a, G3) and `Drain`.
- **Text** is catalog messages (ADR 0007): `ForInteraction` for what only the invoker sees,
  `ForServer` for what others see; both exist on `main` (`internal/i18n/locales.go`).
- **The dashboard** shape (ADR 0013): `GET /api/m/levels/leaderboard`, keyset on `(xp DESC,
  user_id)`, the cursor carrying the last rank, staff only (§13); actions as two-step cores
  (§11); member panels (§8, the `member-page` branch in flight); the §15 requirements at scale.

**Scale.** The maintainer's numbers: 50,000 members, 100,000 messages a day (~1.2 a second, bursts
of tens a second, raids of a thousand). The container has 1536 MiB, `GOMEMLIMIT` 1200 MiB, and the
memory budget's rows already total ~998–1048 MiB (architecture.md, *Memory budget*), so levels gets
tens of MiB at most. The host's shutdown budget is fully allotted (22 s of compose's 25 s); a
`Drainer` works inside the host's 10 s.

**Product defaults** come from the plan (MEE6's model, which Amari users know): one award per member
per 60 s, 15–25 XP at random, the curve `5L² + 50L + 100`, no-XP channels and roles, rewards that
stack or replace, `/rank`, `/leaderboard`, `/xp` for staff. Those that are product choices are in
*Open questions*, decided by the operator on 2026-12-13.

## Options

**A. Where an award is written.**

1. **A database write per award**: an upsert per awarded message under `db.Bound`. Simple, nothing
   lost on a crash. One statement per award on the busiest path, and a stalled database stalls the
   chain's shards for 2 s per message (ADR 0014 §1 allows it, but every step after levels and every
   later message of the author waits).
2. **In memory, flushed in batches by a job** (chosen): the step updates a bounded map; a job writes
   every member's unsaved XP in one statement per 5,000 rows every 10 s. No statement per message;
   a stalled database stalls nothing. A crash loses the last ≤ 10 s.
3. **An external cache (Redis)**: a new service for one counter. No.

**B. How a level-up's roles are applied.**

1. **From the flush job directly**: the job calls Discord. Outside `actionq`, so no pauses, no
   `Drain`, a stuck route stalls the flush.
2. **An `actionq` queue only**: in memory; items dropped at shutdown, at a bound or at a long pause
   are lost, and the member waits for their next level-up.
3. **A durable outbox read into an `actionq` queue** (chosen): the flush writes one row per member
   due a sync in the same transaction as their XP; a job hands rows to the queue; an item deletes its
   row when it finishes. Drops, restarts and pauses lose nothing; the queue still brings the pauses,
   `Drain` and the bounds.

**C. How spam is kept from earning XP.** Features never import each other.

1. **The chain verdict** (chosen): anti-spam runs first and `Drop`s what it acts on, so levels never
   sees it. Copies posted before detection earn at most one award per cooldown (hard case 2).
2. **A new core seam**, anti-spam publishing "acted on member X" and levels revoking that member's
   recent XP: a new capability and an ADR for at most 25 XP per raider, which sits below level 1.
3. **Levels reading anti-spam's state**: forbidden (`features-independent`).

**D. Where staff XP edits are recorded.**

1. **Cases**: numbered moderation records shown in member history and counted by escalation. An XP
   edit is not moderation.
2. **`dashboard_audit`**: records dashboard requests only; `/xp` and the import are not requests.
3. **A table of the module's own, `xp_changes`** (chosen), plus a mod-log post for `/xp`.

Since [ADR 0019](0019-dashboard-first.md) the dashboard's *Adjust XP* and import are requests and
are also audited in `dashboard_audit`; `xp_changes` stays the record of every XP change.

**E. How Amari's XP maps to ours** (Q14, decided: 2).

1. **Raw XP, levels recomputed**: if Amari's curve differs from ours, members' levels change at
   cutover and their reward roles no longer match their level.
2. **Levels preserved**: each member keeps their Amari level and their progress through it, placed on
   our curve. Order is preserved (both curves increase). If the curves agree it equals 1.

**Do nothing**: Amari stays, with its XP outside our data and its own outages.

## Decision

A2, B3, C1, D3, E2. Each section below is what code is checked against.

### 1. The module (`internal/levels`)

One module, `levels`, with these capabilities. Its chain step is appended in `buildHost` after
`github`'s references step and `imagetext`'s ([ADR 0028](0028-text-in-images.md) §3), the last one there:
anti-spam runs first and drops what it acts on, and those two always pass, so levels sees every message anti-spam lets through, with or without a
reference reply.

| Capability | What |
|---|---|
| `Trigger` | `OnMessage`, last in `main`'s chain: decides an award in memory (§4), always `Pass` |
| `Listener` | `GuildMemberJoin` and `GuildMemberLeave`, keyed by user (§6, §7) |
| `Worker` | jobs `flush` (§5), `rolesync` and the role queue's `actions` (§7), `reconcile` (§6), the announcement queue's `actions` (§16) |
| `Commander` | `/rank`, `/leaderboard`, `/xp` (§8–§10) |
| `Interactive` | the leaderboard's page buttons, `/levels/lb/…` (§9) |
| `Drainer` | the last flush, the role queue's and the announcement queue's `Drain`, concurrently (§5, §7, §16) |
| `Reporter` | health (§5, §6, §7, §16) |
| `Permissioned` | Manage Roles (ADR 0009); the union and `setup.md` change with slice L3 |
| `webapi.Provider` | section `levels` (§11) |

It imports `core`, `settings`, `db`, `actionq`, `dropnote`, `discorderr`, `discordfmt`, `i18n`,
`logpost`, `memsize`, `webapi`, disgo, pgx; never another feature. Files follow the module layout
(development.md): `curve.go` and `award.go` pure, `buffer.go` the map, `flush.go`, `roles.go`,
`members.go`, `rank.go`, `leaderboard.go`, `xpcmd.go`, `announce.go`, `api.go`, `settings.go`,
`queries.sql` with `queries.go`; the CLI commands (§7, §12) in `cli.go`.

### 2. Settings (group `levels`)

| Key | Kind | Default | Rule |
|---|---|---|---|
| `enabled` | Bool | `false` | off: no XP counted, no syncs; the commands answer `Off.` |
| `shadow` | Shadow | `true` | role changes and announcements are logged, not made (§7, §16); XP is counted either way |
| `cooldown` | Duration | `60s` | 10 s to 1 h |
| `xp_min`, `xp_max` | Int | 15, 25 | 1 to 1000, `xp_min` ≤ `xp_max` |
| `exempt_channels` | Channels | empty | no-XP channels (text, announcement, forum, voice, stage); their threads inherit (§4) |
| `exempt_roles` | Roles | empty | no-XP roles (`core.CheckRoles`), the product stance's per-group `exempt_roles` |
| `reward_mode` | Enum `stack`, `replace` | `stack` | §7 |
| `announce` | Enum `off`, `here`, `channel` | `off` | level-up announcements (§16) |
| `announce_channel` | Channel | none | text or announcement channel; required when `announce` is `channel` |

The curve is code, not a setting: changing it would move every member's level and break the
import's mapping. Staff earn XP like anyone; `exempt_roles` is how a server opts a role out.

### 3. The curve

- XP to go from level `L` to `L + 1`: `need(L) = 5L² + 50L + 100`. Total for level `L`:
  `cum(L) = Σ_{k<L} need(k) = 5(L−1)L(2L−1)/6 + 25L(L−1) + 100L` (`cum(1) = 100`, `cum(2) = 255`,
  `cum(10) = 4,675`, `cum(100) = 1,899,250`).
- `Level(xp)` is the largest `L` with `cum(L) ≤ xp`, by binary search over `0…838`. XP is capped at
  **1,000,000,000** (level 838, `cum(838) = 996,664,825`) everywhere it is written (flush, `/xp`,
  import), so `Level` is total and every value fits `int64` arithmetic with room.
- Table tests at each boundary (`cum(L) − 1`, `cum(L)`), 0, the cap; a property test that `Level` is
  monotone and `cum(Level(x)) ≤ x < cum(Level(x)+1)`.

### 4. Earning XP (the chain step)

`OnMessage` returns `Pass` and makes no statement and no Discord call. In order:

1. `enabled` off → nothing.
2. Only a member's message: author not a bot, not a webhook, not a system message; message types
   default and reply (a thread starter or a forum post's first message counts, it is a default
   message). Edits never count (no subscription).
3. Claimed or not, it counts (ADR 0003: a tag-claimed message earns XP). Dropped messages never
   arrive (§C1).
4. **Channel**: the message's channel in `exempt_channels`, or a thread whose parent is. The parent
   comes from the channel cache; a thread missing from it **earns nothing** and is counted (`Parent
   unknown`), so a no-XP forum never leaks XP through a cache miss.
5. **Roles**: any of the message member's roles (from the event) in `exempt_roles` → nothing.
6. Under the buffer's mutex (§5): `messages += 1`; if `now − last ≥ cooldown`, add a uniform random
   integer in `[xp_min, xp_max]` (`math/rand/v2`, the module's own source, seeded per process) to
   the member's unsaved XP and set `last = now` and `ch` to the message's channel (§16).

Cost per message: a settings snapshot, at most two set lookups, one cache read for threads, one
mutex for a map write; well under 10 µs, no allocation for a member already in the map.

### 5. The buffer and the flush

**The buffer** is one `map[snowflake.ID]entry` behind a mutex, `entry{last int64 (unix ms); ch
snowflake.ID (the channel of the last award, for §16's `here`); xp, msgs int32}` (24 B). It holds a
member while they have unsaved counts or an award inside the cooldown.

- **Bound: 100,000 entries** (twice the server). Past it, a message from a member not already held
  counts nothing: the drop is counted, the module is Degraded for a minute, and the member is noted
  into a `dropnote` period (kind `xp not recorded`, §G5's mechanism), whose report goes to the mod
  log as an ordinary post (not `First`: lost XP is not protected moderation work). An entry is a
  distinct author, so the bound is reached only if more than 100,000 distinct members post before a
  flush succeeds: twice the server, so in practice only by a database outage spanning a stream of
  new accounts (hard case 3).
- **Memory**: Go's swiss-table maps at 32 B a slot plus control bytes and load factor, doubled while
  growing: ≤ ~10 MiB at the bound, measured in slice L1's scale test (its *Done*). Normally a few
  thousand entries, ~0.3 MiB.
- **Eviction** at each flush: entries with nothing unsaved and `last` older than the cooldown go.

**The flush** (job `flush`, `core.Every` 10 s):

The sequence: the process's first flush loads `seq` from the guild's `levels_flush` row, creating
it with `seq = 0` when missing (`INSERT … ON CONFLICT DO NOTHING`, then `SELECT`), and numbers its
batches from `seq + 1`. A restart so continues the stored sequence; a fresh database starts at 1.

1. Under the mutex, move every entry's unsaved `xp` and `msgs` (and its `last` and `ch`) into a batch
   (zeroing them in the map), assign the batch the next sequence number `N`, release the mutex. The
   batch is sorted by `user_id`, the order every multi-row writer locks `xp` rows in (§12). Batch:
   ≤ 100,000 rows of 40 B, ≤ 4 MiB.
2. One transaction, 15 s timeout: first `UPDATE levels_flush SET seq = N WHERE guild_id = $g AND seq
   = N − 1` (it locks the row, so flushes serialise); then per 5,000 rows one upsert through `unnest`
   (`xp = LEAST(xp.xp + d, cap)`, `messages = messages + m`, `last_award_at = GREATEST(…)`),
   `RETURNING user_id, xp`; the level-ups (`Level(new − d) < Level(new)` crossing a level that has a
   reward) upsert their `level_role_syncs` rows (§7). Commit. Batch `N` has **landed** when the row
   reads `seq = N`.
3. **On success** the batch is gone; the flush wakes `rolesync` if it queued a sync and hands its
   level-ups to the announcements (§16).
4. **On failure** the batch is kept aside (one at most; new awards keep merging into the map) and the
   next run first reads `levels_flush.seq`: `seq = N`, the commit happened (a timed-out commit may
   still land, ADR 0014 §1) and the kept batch is discarded (its announcements with it); `seq = N −
   1`, it is written again as in step 2; then the map's newer batch as `N + 1`. So an ambiguous commit
   never counts twice and a failed one never counts zero times. The conditional `UPDATE` matching no
   row (any other `seq`) means the sequence isn't this process's: one process per guild (ADR 0001)
   makes that a database restore or a second instance. The transaction rolls back, `flush sequence
   mismatch` is logged at error, the flush reloads `seq` and renumbers the batch on it, which
   counts it once in the database it now writes to.
5. Health: `Unsaved members`, `Last flush`, and Degraded `XP not saved for <age>` once a flush has
   failed for a minute; `flush failed` logged at warn once a minute with the count.

**Drain** (shutdown, after the host's shards, so no message arrives any more): the kept batch and a
final batch from the map are written as one flush with the `Drain` context (the host's deadline,
cut at `deadline − min(5 s, remaining/2)` like the queues). A kept batch goes through step 4's check
first: discarded when `seq = N`, else written with its `WHERE seq = N − 1` before the final batch
takes `N + 1`, both in the one transaction. Typically a few hundred rows: one statement, tens of
milliseconds. Level-ups found in `Drain` are not announced (the announcement queue is draining
beside it). If it fails or the cut passes, every member in the lost batches is noted into a
shutdown period (kind `xp lost at shutdown`) and its report posted to the mod log before `Drain`
returns, so `logpost.Close` sends it. No new shutdown budget.

**What a crash loses**: the unsaved XP of the last ≤ 10 s, at most one award (≤ 25 XP) per member
awarded in that window; during a database outage, everything since it began (hard case 3).
**What a restart costs**: the cooldowns are in memory, so a member can earn once more within the
cooldown after a restart (≤ 25 XP each, once per restart). Accepted: persisting cooldowns would read
50,000 rows at start for that.

### 6. Storage

`levels_flush (guild_id PRIMARY KEY, seq BIGINT NOT NULL)`, the flush's commit marker (§5), is
migration `00025_levels_engine.sql` (owner `levels`, slice L1).

`xp` keeps its shape and gains (migration `00026_levels_members.sql`, owner `levels`, slice L2):

- `left_at TIMESTAMPTZ` (NULL while in the server). `GuildMemberJoin` clears it, `GuildMemberLeave`
  sets it: one `UPDATE` by primary key each, under `db.Bound`, touching no row for a member who never
  earned. Rows are kept when members leave: XP comes back on rejoin, as with Amari.
- `xp_leaderboard_idx` replaced by `xp_rank_idx ON xp (guild_id, xp DESC, user_id) WHERE left_at
  IS NULL AND xp > 0`: the leaderboard's keyset (ADR 0013 §13's index, narrowed to the rows any list
  shows) and the rank counts (§8, §9).
- **Job `reconcile`**, hourly and 2 minutes after the member cache is chunked: walks `xp` by primary
  key in pages of 1,000 and corrects `left_at` against the member cache (leaves missed while the bot
  was down, and imported rows). 50 pages for 50,000 rows; skipped while the guild isn't cached.
  - **A partial cache skips the run**: when the cache holds fewer than **95%** of the guild's
    `MemberCount` (from the gateway's guild, kept current by joins and leaves), the run is skipped,
    logged at warn and shown in health (`Reconcile skipped: <cached>/<count> members cached`). The
    drift between the two is a handful of members; a cache that stopped chunking part-way is short by
    thousands, and walking it would mark them as left. 95% leaves room for the drift and refuses
    any gap of more than 2,500 at 50,000 members.
  - **Clearing `left_at`** for a member whose XP reaches the lowest rewarded level queues a full sync
    (§7) in the same statement, as the rejoin handler does, so a member who rejoined while the bot was
    down gets their rewards back (from slice L3, which brings the table).

`level_role_syncs` (migration `00027_levels_roles.sql`, slice L3): `(guild_id, user_id) PRIMARY KEY,
from_level INTEGER` (NULL: full sync), `next_at TIMESTAMPTZ NOT NULL`, `attempts INTEGER NOT NULL`,
`gen BIGINT NOT NULL DEFAULT 0`, index `(guild_id, next_at)`. At most one row per member; a merge
(an upsert onto an existing row) keeps the lower `from_level`, NULL winning, makes the row due now
(`next_at = now`, `attempts = 0`) and bumps `gen` by one.

`xp_changes` (slice L8's migration `levels_changes`, numbered as *Slices* says): `id BIGINT
GENERATED ALWAYS AS IDENTITY`, `guild_id`, `user_id`, `actor_id` (NULL: the CLI without `--by`),
`via TEXT CHECK (via IN ('command', 'cli', 'dashboard', 'import'))`, `old_xp`, `new_xp`, `reason
TEXT` (≤ 512 runes), `at`; index `(guild_id, user_id, id DESC)`. Kept, like the audits: a few rows a
day, plus at most one per member from the import.

`level_roles` stays as it is.

### 7. Role rewards

**What a member should hold**, for level `L`: in `stack`, every reward role whose level is ≤ `L`; in
`replace`, those of the highest rewarded level ≤ `L` (two roles on one level are both held).

**Two kinds of sync**, both run by the queue's worker from the member's current XP (stored plus
unsaved), not from the level the row was queued with:

- **Level-up** (`from_level` set, queued by the flush): adds the roles of rewarded levels in
  `(from_level, L]`; in `replace`, removes the reward roles of lower levels. Roles of earlier levels
  are not re-added, so **a reward role staff took away by hand stays away** until a full sync.
- **Full** (`from_level` NULL): makes the member's reward roles exactly the set above, adding and
  removing. Queued by a rejoin (one statement under `db.Bound` in the join handler: insert a row if
  the member's stored XP reaches the lowest rewarded level), by `reconcile` clearing `left_at` (§6),
  by `/xp` when the level changes, by `kei-kun levels resync`, and by nothing else. A member's level
  going down through `/xp` removes rewards above it.

**Resync** (the Rewards page's *Resync*, the member page's *Resync roles*, `POST
/api/m/levels/resync`, and `kei-kun levels resync [--member <id>]` for ops): one core that queues a
full sync for every member in the server (`left_at` NULL) whose stored XP reaches the lowest rewarded
level, or for the one member given, by merging rows into `level_role_syncs` in pages of 1,000 by
`user_id`, and answers the count. The running bot's `rolesync` takes them within 30 s. An item whose
member already holds the right roles makes no call, so a resync of 50,000 members costs Discord only
the changes. It is the back-fill: after the shadow period and the import at cutover (§12), and when
staff add a reward that members already passed (Q5).

**The path.** The flush or the handler writes the row. Job `rolesync` (every 30 s, woken by the
flush) reads up to 100 due rows (`next_at ≤ now`) not already queued (an in-memory set, bounded by
the queue) and enqueues one item per member, key the member, `Subject` the member. The item reads the
member from the cache (fetching through `GetMember`, 5 s, when absent; Unknown Member `10007` deletes
the row), computes the change, and calls `AddMemberRole`/`RemoveMemberRole` per role with the
audit-log reason `Level {level} reward` (server locale), each observed under route `roles`. Then, on
the bookkeeping context: done, or every remaining call refused → the row is deleted; a transient
failure → `attempts + 1`, `next_at` 1 minute doubling to 1 hour.

**The generation.** `rolesync` reads each row's `gen` with it and the item carries it. Every write the
item makes to its row is conditional on it: the delete is `DELETE … WHERE guild_id = $g AND user_id =
$u AND gen = $read`, the back-off `UPDATE` the same. A merge while the item ran (a level-up flushed,
`/xp`, a rejoin) bumped `gen`, so the write matches nothing and the merged row stays due; the next
`rolesync` runs it with the merged `from_level`. Without it, the item would delete a sync it never
ran.

**The queue** (`actionq`): 2 workers, 1,000 items, 1 MiB estimated (an item is ~200 B), timeout
30 s, `MaxAge` 0 (the row outlives any drop), `Global` from `main`, `Pause` on route `roles` with
anti-spam's numbers, no `Report` (a dropped item's row stays and is retried, so nothing is lost and
nothing is noted). `Drain` runs what waits until the cut; the rest stay in the table for the next
start.

**Hard cases of roles**:

- **A reward role above the bot's highest role**, or managed, or `@everyone`: the dashboard refuses
  to add it (§11); one that becomes so later is skipped at sync without a call (`core.RoleRank`
  against the bot's highest role, from the cache), the rest of the sync goes on, the module is
  Degraded `Reward role above the bot: <role>`. Discord refusing anyway (`50013`) is `Refused`: the
  row is deleted, logged at warn.
- **A deleted reward role**: absent from the role cache, skipped, Degraded `Reward role missing:
  <id>` until staff remove it on the Rewards page, which shows it as deleted. The row is not removed
  automatically: staff see what they configured.
- **Missing Manage Roles**: every call refused; ADR 0009's check already shows it missing.
- **Shadow mode**: the worker computes the change, logs `would sync roles` at info with the member and
  the roles, counts `Would sync` in health with the last 5, and deletes the row (under its `gen`).
  What shadow skipped is caught up by `levels resync` once shadow is off (§12's cutover). No
  mod-log post: a level-up is not moderation, and a post per level-up would bury the mod log (a deviation from
  architecture.md's grey-alert rule, stated here).
- **Rewards changed later** (a role added at level 10): members already past level 10 get it at their
  next full sync; staff run `levels resync` to give it to all of them now (Q5).
- **Level-up while `roles` is paused** (G3) or a global reset is pending: items wait in the queue,
  later rows wait in the table (`rolesync` stops taking rows while the queue holds 1,000); when the
  route closes they run in order. A shutdown during the pause drops the waiting items and keeps
  their rows.

### 8. `/rank [member]` and the renderer

```go
// RankView is what a rank answer shows.
type RankView struct {
	Member   snowflake.ID
	Name     string // display name, escaped by the renderer
	Avatar   string // CDN URL, "" for the default
	Level    int
	XP       int64 // total, stored plus unsaved
	Into     int64 // XP - cum(Level)
	Need     int64 // need(Level)
	Rank     int   // 0: not ranked (no stored XP, or left)
	Messages int64
}

// RankRenderer builds the answer; p is the printer of the answer's visibility (§13).
type RankRenderer interface {
	Render(ctx context.Context, p *i18n.Printer, v RankView) (discord.MessageCreate, error)
}
```

- `EmbedRenderer` now: the name and avatar, `Level {level}`, `Rank #{rank}`, `{into}/{need} XP` with
  a 20-cell text bar, total XP and messages, numbers through `{n, number}`. An `ImageRenderer` later
  is a new type and a setting then, nothing else changes.
- Options: `member` (default the invoker), `public` (Bool, default false: ephemeral). A bot target
  answers `Bots earn no XP.`; no row, `No XP yet.`
- One `db.Read` (2 s): the member's row and `count(*) + 1` over `xp_rank_idx` with `xp > $own`
  (an index-only range; at worst 50,000 entries, a few ms), then the answer, no defer. Unsaved XP is
  added to the shown XP; the rank is the stored one (≤ 10 s behind).
- Everyone may use it. Public answers share the channel limit of §9.

### 9. `/leaderboard`

- Ten rows a page: rank, member mention (pings nobody: `allowed_mentions` empty), level, XP. Option
  `public` (default false). The members are those in the server with XP > 0 (`xp_rank_idx`).
- **Ties**: equal XP, equal rank, standard competition ranking (1, 2, 2, 4); within a tie by user
  ID, so the order is stable.
- **Keyset, as ADR 0013 §3 and §13**: order `(xp DESC, user_id)`. The *Next* button's custom ID
  carries the last row's `(xp, user_id, rank, ordinal)`; the next page continues with `(xp, user_id)
  > cursor` in that order, and its ranks follow without counting (a row's ordinal is the previous
  plus one; its rank is the previous rank when the XP ties, else its ordinal). *Previous* carries the
  first row's `(xp, user_id)` and reads the ten before it in reverse; its first row's rank is
  `count(xp > x) + 1` and ordinal that plus `count(xp = x AND user_id < u)`: two index-only counts.
  The first page reads from the top.
- Custom IDs: `/levels/lb/<n|p>/<invoker>/<xp>/<user>/<rank>/<ordinal>`, base 36, ≤ 100 characters
  (Discord's limit; about 60 at the largest values).
  Only the invoker may page (others: `Not allowed.`, ephemeral, as `github`'s Dismiss); the press
  answers `UpdateMessage` after one `db.Read`. A page past the end shows the last page.
- XP changing between pages may skip or repeat a member: a cursor is a position (ADR 0013 §3).
- *Superseded 2026-12-23 by [ADR 0033](0033-post-here.md): a setting each and a button instead of `public`, here and in §8.*
- **Public answers** (`/rank` or `/leaderboard` with `public`): one per channel per 30 s, in memory
  (1,000 channels, oldest evicted); past it, the answer comes ephemerally with `Public answers:
  cooldown <t:…:R>`.

### 10. `/xp set|add|remove`

- `/xp set member amount [reason]`, `/xp add …`, `/xp remove …`: amount 0 to 1,000,000,000 (set) or
  1 to 1,000,000,000 (add, remove); the result clamped to `[0, cap]`. Staff only (`Shared.IsStaff`,
  refused `Not staff.`), visible to everyone in the picker like `/case`. A bot target is refused.
- Two steps as ADR 0013 §11 (`PrepareXP` with the checks, `Run`), called by `/xp` (`Actor.Via`
  `command`) and the dashboard's *Adjust XP* (§11, `dashboard`).
- `Run`, one transaction under the command's timeout: read the row `FOR UPDATE`, write the new XP,
  insert the `xp_changes` row, and on a level change queue a full sync. **Interplay with the
  buffer**: `set` first takes the member's unsaved XP out of the map (and puts it back if the
  transaction fails), so a set is exact; `add` and `remove` leave it, so awards in flight still count.
  A batch the flush already took out of the map and is committing is not in the map, so a `set` can be
  off by that batch's delta for the member, a window of milliseconds.
- Answer (ephemeral, `ForInteraction`): `XP: {old} → {new} (level {lold} → {lnew})`. Mod-log post
  (`ForServer`, through `logpost`): member, moderator, old and new XP and level, reason.

### 11. The dashboard

Section `levels`, title *Levels*, `nav` *Leaderboard*, *Rewards* and *Import*, a member panel; the
settings page is the generic one from the spec (ADR 0004 §10).

| Route | Kind | Who | What |
|---|---|---|---|
| `GET /api/m/levels/leaderboard` | read | staff | ADR 0013 §13: keyset on `(xp DESC, user_id)`, the cursor carrying `(xp, user_id, rank, ordinal)`, `limit` 1–100, rows `{rank, user, level, xp, messages}` with `people`. Forward only (*Load more*). |
| `GET /api/m/levels/rewards` | read | staff | `level_roles` by level, each with its state from the cache: `ok`, `above_bot`, `managed`, `deleted` |
| `POST /api/m/levels/rewards` | change | staff with **Manage Roles** | `{level, role}`; level 1–838; refused with field errors for `@everyone`, a managed role, one above the bot or the viewer's highest role, a role already rewarded; at most 100 rewards |
| `DELETE /api/m/levels/rewards/{role}` | change | staff with **Manage Roles** | removes the reward; members keep the role |
| `GET /api/m/levels/members/{id}` | read | staff | the member panel: XP, level, rank, messages, the last 10 `xp_changes` |
| `POST /api/m/levels/resync` | change | `levels.rewards` | `{member?}`; queues §7's full syncs, answers the count; audit `resync: 412 members` |
| `POST /api/m/levels/members/{id}/xp` | change | `levels.xp` | `{op: set\|add\|remove, amount, reason}` through `PrepareXP`/`Run` (§10), answering old and new XP and level |
| `POST /api/m/levels/import` | change | `levels.import` | `{dryRun, replace, map}` starts §12's import as a background job, one at a time (`409` while one runs) |
| `GET /api/m/levels/import` | read | `levels.import` | the job's state, pages fetched, and the last report (§12's dry-run fields) |

- Manage Roles is the permission a person needs to hand out roles by hand: ADR 0013 P1's rule,
  checked from the member cache at the request. Changes are audited in `dashboard_audit` with
  summaries `reward: level 10 <role>` and `reward removed: <role>`.
- XP edits and the import run from the dashboard as from the CLI and `/xp`: the same core, the
  same `xp_changes` rows and mod-log post (ADR 0019).
- §15's requirements: the leaderboard query's plans checked by shape at 250,000 `xp` rows under
  `make test-scale` (first page, the deepest cursor, a 10,000-row tie at one XP value).

### 12. The Amari import

One core, run from the dashboard's Import page (`/m/levels/import`, `levels.import`) as a background
job in the bot, and from `kei-kun levels import-amari` for ops (like `kei-kun settings`, ADR 0004:
reads `DATABASE_URL`, connects once, reads the binding, never migrates). Never a manual database
edit. **One import at a time, across processes**: the job holds `pg_try_advisory_lock(<levels-import
key>, guild)` for its whole run, on one connection taken from the pool and held until the job ends (the CLI likewise), and the route answers `409` while the lock is taken; the CLI takes
the same lock and exits 1 with `import running`. The job writes a `dashboard_audit` row `import
started` when it launches and one `import finished` (with the summary) when it ends; its last report
stays in memory until a restart. A started row with no finished row after it shows on the page as
"Interrupted by a restart; nothing written": the write is one transaction, so a restart before it
commits leaves nothing written.

- **Key**: `AMARI_API_KEY_FILE` (preferred) or `AMARI_API_KEY`, in the bot's env as in the CLI's;
  never a setting, an argument or a request field, never logged, printed or answered. The maintainer
  supplies it at cutover.
- **Fetch**: Amari's guild leaderboard for the bound server, page by page, one request at a time,
  honouring `429` and `Retry-After`, 30 s per request, at most 200,000 rows, bodies capped through
  `httpbody`. Endpoint, page size, fields and limits are **unverified** here (Amari's docs were down
  while this was written): slice L10a's first step reads the docs and one page with the key and
  records them in `docs/levels.md`. The importer needs per member the user ID, the XP and the level.
- **Curve check**: the importer carries Amari's curve as a function (from its docs) and refuses to
  write unless every row's level matches that curve at its XP; the mismatches are listed. If Amari's
  curve is MEE6's, E1 and E2 give the same result.
- **No documented curve**: the importer derives the thresholds from the fetched rows: `cumA(ℓ)` is
  the lowest XP among members at level `ℓ`, used only when the levels are consistent (every level's
  highest XP below the next level's lowest) and `ℓ + 1` is held by someone; a level without a next
  threshold (the top level, a gap) maps with progress 0. When the rows aren't consistent, every
  member maps with progress 0: `ours = cum(ℓ)`, their level kept, their progress through it dropped.
  L10a records in `docs/levels.md` which of the three held (documented curve, derived, progress 0).
- **Mapping** (E2): `ours = cum(ℓ) + ⌊(exp − cumA(ℓ)) × need(ℓ) / needA(ℓ)⌋`, ℓ the Amari level,
  clamped to the cap. `--map raw` gives E1.
- **Refused twice**: a writing run is refused while `xp_changes` holds rows with `via = 'import'`,
  unless `--replace` is given; the count is read inside the write transaction, after the lock is
  taken. The dry run prints that count.
- **Write**: one transaction; the rows to change are locked with `SELECT … FOR UPDATE` sorted by
  `user_id`, the order the flush writes its batch in (§5), so the two never deadlock; rows whose XP
  differs are upserted (`messages`, `left_at` untouched;
  new rows get `left_at` NULL and `reconcile` corrects them within the hour), one `xp_changes` row
  each (`via 'import'`, actor `--by`, reason `Amari import`). Members we hold that Amari lacks are left
  alone. No syncs are queued: Amari already granted the roles.
- **Idempotent**: a second run (with `--replace`) with the same data writes nothing. A flush
  committing between rows adds its delta on top of the imported value, which is right (those awards came after Amari's
  snapshot).
- **`--dry-run`**: the same in a `READ ONLY` transaction: rows fetched, to insert, to change,
  unchanged, curve mismatches (or which threshold source holds), the count of earlier imported rows,
  the level histogram before and after, the top 20 with old and new XP. Exit 0, nothing written.
- **Cutover**, in this order:
  1. rewards configured as Amari's; levels `enabled`, in shadow, counting beside Amari;
  2. shadow off, while Amari still runs, so a member is never without a bot granting roles; both
     grant the same roles for a few minutes (adding a held role is a no-op);
  3. stop Amari's leveling;
  4. dry run, then the import;
  5. *Resync* on the Rewards page: full syncs for every member, which catch up what shadow logged and
     skipped and match roles to the imported levels.

  XP kei-kun counted before the import is replaced (Amari counted the same messages); awards between
  stopping Amari and the import are lost (minutes, ≤ 25 XP a minute per active member). In `replace`
  mode, step 2's level-ups from kei-kun's own lower counts can add a lower reward for those minutes;
  step 5 takes it away.

### 13. i18n

- Namespace `levels` (`locales/en/levels.json`, accessors generated), in every slice from its first
  commit; `en-XA` leftover tests per slice.
- **Printers**: ephemeral answers, refusals and button updates of ephemeral pages: `ForInteraction`.
  Public answers (`public` true) and the updates of public pages: `ForServer`. Mod-log posts, drop
  notices and audit-log reasons: `ForServer` (stored text keeps its language).
- Numbers (XP, ranks, levels) through `{n, number}`; IDs as strings; times as Discord markup.
- Command and option descriptions and choice names localised; names never.
- Health field names are `core.Msg`; the dashboard's server text through `ForRequest`; the SPA's in
  `web-levels.json`. The CLI is English.

### 14. Hard cases

1. **Scale: 50,000 members, 100,000 messages a day** (~1.2 a second, bursts of 50). Per message:
   one mutex and one map write, no statement, no allocation for a held member. Per 10 s: one flush
   statement of at most the members active in those 10 s (~12 rows on average, a few hundred in a
   burst), 8,640 transactions a day. Memory ≤ ~18 MiB at the bound (§5, §15), ~0.3 MiB in practice.
   Awards ≤ messages, and with the cooldown at most one per member a minute.
2. **Raid: 1,000 joins, then spam.** Joins: 1,000 join handlers, each one `UPDATE` matching no row
   (new accounts) plus the rejoin check, ~1 ms each over the shards; no sync queued. Spam:
   anti-spam's honeypot `Drop`s each message; its duplicate check is cross-channel: a run passes its
   copies in the first two channels and drops from the third (30 s window), so a raider spreading
   copies earns **at most one award (≤ 25 XP)** before detection, and reaches level 1 (100 XP) only
   after four cooldowns of undetected posting. A flood in one channel is no duplicate run: only the
   cooldown limits it, one award per member per cooldown however many messages. 1,000 raiders add
   ≤ 1,000 map entries (~64 KiB) and ≤ 25,000 XP spread over rows that drop off the leaderboard when
   they are banned (`left_at`). In anti-spam's shadow mode nothing is dropped; the same arithmetic
   holds with the cooldown as the only limit.
3. **Outage: the database down for an hour.** Awards keep merging per member (the map is bounded by
   members, not messages: ~200–400 distinct posters an hour, ~25 KiB); the kept batch waits; health
   Degraded after a minute. When it returns, the kept batch is checked against `levels_flush.seq` and
   written once, then the rest. Commands answer the host's error reply (their reads fail); rank
   counts resume with the flush. Lost on a crash in the hour: the hour's XP (≤ 60 awards a member).
   Distinct posters saturate at the server's 50,000, so the bound (100,000 held) is not reached by
   members; past it (an outage plus 50,000 new accounts posting) new members' XP is dropped and
   noted (§5).
4. **Shutdown.** Gateway closed (5 s), the host's shards done, then `Drain`: one flush (normally one
   statement, tens of ms) beside the role queue's drain, inside the host's 10 s, cut at
   `deadline − min(5 s, remaining/2)`. Lost only if the database fails then: noted and posted.
5. **Level-ups while role grants are paused** (§7): rows and items wait, nothing lost; a restart
   keeps the rows.
6. **Leaderboard ties**: 10,000 members at 20 XP (one message each) are one rank and span 1,000
   pages; each page is a keyset read of 10 index entries; *Previous* inside the tie costs two
   index-only counts of at most the members above plus the tie (≤ 50,000 entries, a few ms).
7. **Restart**: the cooldowns are lost, so an active member may earn one extra award; ≤ 25 XP, once.
8. **A message storm from one member** (1,000 in a minute): one award, 1,000 `messages`, one entry.

### 15. Memory and shutdown rows

architecture.md's *Memory budget* gains (slices L1, L3, L5, L6):

| Structure | Bound | Worst case (estimate) |
|---|---|---|
| Levels: the buffer (cooldowns, unsaved XP, last channel), the kept batch and the new batch, which coexist while a failed flush is retried | 100,000 members; two batches of ≤ 100,000 rows | ≤ ~11 MiB measured (map 5.0 MiB, two batches of 3.05 MiB; slice L1's `TestScaleBufferMemory`); ~0.2 MiB normally |
| Levels: the role queue, running items included | 1,000 items and 1 MiB estimated | ≤ 1.2 MiB (estimate at 0.9×); ~0 normally |
| Levels: the drop periods (not recorded, lost at shutdown) | 10,000 subjects each | ≤ 1 MiB; ~0 normally |
| Levels: the public answers' channel limit | 1,000 channels | < 1 MiB |
| Levels: the announcement queue, running items included, its channel limit and paused channels | 200 items and 256 KiB estimated; 1,000 channels each | ≤ 0.5 MiB; ~0 normally |

About 15 MiB in all: the total becomes ~1013–1063 MiB, still under `GOMEMLIMIT` by ~137 MiB. The
shutdown table is unchanged (levels drains inside the host's step).

### 16. Level-up announcements

Setting `announce` (§2): `off` (the default), `here` (in the channel of the award that crossed the
level, `entry.ch`, a thread included) or `channel` (in `announce_channel`).

- **What is announced**: a level gained by earning, found by a flush that landed (§5, step 3): one
  announcement per member per flush, at their new level (a member crossing two levels in one flush
  gets one). `/xp`, the import and `resync` announce nothing: staff changed it, or the member already
  had the level. A kept batch discarded as landed (§5, step 4) loses its announcements: they are a
  courtesy, not owed, and never durable.
- **Text**: catalog message `levels.announce`, `ForServer` (everyone in the channel reads it):
  `{member} reached level {level, number}!`, plain content with the member's mention, so it renders
  and pings. Several members for one channel in one flush are one message, a line each, at most 10
  lines; the rest are dropped and counted.
- **Mentions**: `AllowedMentions{Users: [the members announced]}`, no roles, no `@everyone`, no
  replied user. The member is pinged, nobody else: the announcement is addressed to them, Amari and
  MEE6 ping them, and in `channel` mode the ping is how they learn of it. It pings at most once per
  level, rarer as levels grow (`need` rises), so it stays quiet; pinging nobody would make `channel`
  mode a list nobody notices.
- **Burst limit**: one message per channel per 10 s, in memory (1,000 channels, oldest evicted, as
  github's reply limit). With the flush every 10 s that is one message per channel per flush; a
  channel still over its limit drops the message and counts it (`Announcements dropped`). A
  thousand level-ups at once (none expected: the import announces nothing) cost one message per
  channel.
- **Posting**: on an `actionq` queue of its own, as `github`'s replies: they are messages in members'
  channels, not log posts, and `logpost` is for log channels (unbounded age, 16 MiB queues). 1
  worker, 200 items, 256 KiB estimated, timeout 10 s, `MaxAge` 1 minute (an announcement later than
  that is stale), key the channel, route `announce` paused as `github`'s replies (5 transient
  failures in a minute, 5 s doubling to a minute), `Global` from `main`, no `Report` (a dropped
  announcement is counted, not noted). `Drain` sends what waits until the cut.
- **Shadow**: the announcement is logged (`would announce`) and counted, not sent, so nothing doubles
  Amari's announcements during the shadow period.
- **Health**: `Announced` and `Announcements dropped` counts. Degraded with `Announcement channel
  missing` when `announce` is `channel` and the channel is absent from the cache or the send answers
  Unknown Channel (`10003`); and `<#channel>: missing permissions` for a channel whose send was
  refused for permissions (`discorderr.MissingPermissions`), which pauses announcements to that
  channel for an hour, as `github`'s replies do (`pauseFor`). A `here` channel with no permission
  so shows only while members level up in it.

## Consequences

- Levels runs beside Amari from shadow mode on, counting XP; the import replaces those counts at
  cutover, `levels resync` matches the roles, and Amari is removed (rollout step 4).
- The chain gains its last step, after `github`'s references; `main` registers the group, the
  module, the provider, and adds Manage Roles to the union (ADR 0009: `setup.md`, the invite link,
  `TestBuildHost`).
- `dropnote` gains two kinds (`xp not recorded`, `xp lost at shutdown`).
- A crash costs ≤ 10 s of XP; an outage's XP waits in memory, bounded by members.
- Reward roles stay correct across restarts and pauses (the table, its `gen`); a reward added later
  reaches existing members at their next full sync, or at once through `levels resync` (Q5).
- Resync and the import run from the dashboard; `kei-kun levels resync` and `kei-kun levels
  import-amari` stay for ops.

### Slices (one or two commits each)

Every slice: unit tests for the pure parts, integration tests against Postgres for its queries, its
catalog messages and `en-XA` test from the first commit, the seam test (ADR 0014 §2) for any handler
or chain step it adds, `docs/levels.md` grown with it, CI green, a review per slice. Migrations on
`main` today: `00001`–`00022`; `00023` (`member-page`) and `00024` (`tags`) are reserved. Levels
takes one migration per slice that needs one, from `00025` up: **`00025` (L1), `00026` (L2), `00027`
(L3)**; L8's `levels_changes` is numbered at merge, the next after `main`'s head, as every
migration is.

1. **L1 `levels-engine`** (migration `00025`: `levels_flush`): the package, settings and spec, the
   curve, the chain step, the buffer (its entry with `ch`), the flush with its sequence, `Drain`,
   health, the drop notices.
   *Done*: curve tests (§3); award tests (bots, webhooks, system messages, exempt channels and roles,
   a thread under an exempt parent, a thread missing from the cache, claimed messages, the cooldown
   at `cooldown − 1 ms` and `cooldown`, `enabled` off); the seam test (no REST, no statement in
   `OnMessage`); synctest: a flush per 10 s, a failed flush kept and written once, a timed-out commit
   that landed not written twice (a fake that commits then errors), a conditional `UPDATE` matching no
   row logged and renumbered, the bound refusing a new member and noting it, eviction; **restart**:
   a new process on a database whose row reads `seq = 41` numbers its first batch 42 and lands it,
   and on an empty database creates the row and lands batch 1; `Drain` checks the kept batch's `seq`
   (discarded when landed, else written before the final batch) and notes members when the database
   is down; a scale test of 100,000 held members measuring the map against the estimate, and 1,000
   messages a second for 10 s with no allocation for held members.
   *Docs*: `docs/levels.md` (earning XP, the curve, settings, failure behaviour, what a crash loses),
   architecture.md (package row, the memory row, the chain), configuration.md (the group).
   *As built* (2026-12-13):
   - **Memory, measured**: the map at 100,000 entries 5.0 MiB (memsize's estimate 5.0 MiB), a batch
     of 100,000 rows 3.05 MiB (a row is 32 B, not 40); ~11 MiB with the kept and final batches. §15
     is corrected; §5's and §14's estimates (≤ ~10 MiB map, ≤ ~18 MiB) are superseded by it.
   - **A kept batch is settled in its own transaction** before the next run takes the buffer's
     batch, rather than with it in one: a failed run so never leaves two batches of unknown fate
     (§5 step 4 doesn't say what is kept when the pair fails), and what comes meanwhile stays in the
     buffer, under its bound. `Drain` writes both in one transaction, as specified.
   - **The mismatch**: a batch whose conditional `UPDATE` matches nothing is renumbered on the
     reloaded seq and written again at once (once; a second mismatch keeps it); a kept batch whose
     settle reads a foreign seq is renumbered inside that transaction.
   - **Unnumbered batches**: the flush takes the buffer's batch before it loads the seq, so a
     message arriving mid-run is never numbered on a seq not yet loaded. A kept batch whose number
     isn't known to be right (the seq failed to load, the reload after a mismatch failed, or the
     rewrite mismatched again) is kept unnumbered: never judged landed against the stored seq, and
     numbered on the seq read in the transaction that writes it (its settle, or `Drain`'s).
   - **A monotonic clock**: cooldowns, eviction and health's ages run on the module's start plus
     the monotonic time since, so a wall-clock step (NTP) neither freezes awards nor holds entries;
     a row's `last_award_at` is converted back to the wall clock when its batch is taken.
   - **Health's `Unsaved members`** is approximate while a batch is kept: the larger of the kept
     batch's and the buffer's members, so no member counts twice (a lower bound). The buffer keeps
     its count in a counter rather than walking the map under its lock.
   - **Settings in L1**: `enabled`, `cooldown`, `xp_min`, `xp_max`, `exempt_channels`,
     `exempt_roles` (each list at most 25). `shadow` and `reward_mode` come with L3, whose role
     changes they govern; `announce` and `announce_channel` with L5. `exempt_roles` is a plain role
     list in the `exemptions` section, not `settings.ExemptRoles`, whose shared help says members
     are skipped like staff: staff earn here (§2).
   - **Channels**: with no `exempt_channels` the cache isn't read; with some, any channel the cache
     lacks counts as `Parent unknown` (in practice a thread: guild channels are always cached).
   - **Health field names** are literals, as every module's until `core.Health` takes messages
     (ADR 0007's slice 7b).
   - **The upsert** has no `RETURNING` yet: level-ups have no consumer before L3 and L5.
2. **L2 `levels-members`** (migration `00026`: `left_at`, `xp_rank_idx`), after L1: the join and
   leave handlers, `reconcile` with its partial-cache skip.
   *Done*: join and leave against Postgres (no row touched for a member who never earned);
   `reconcile` setting and clearing `left_at` across pages; skipped at 94% of `MemberCount` and run
   at 95%, health showing the skip; the seam test for both handlers.
   *Docs*: `levels.md` (*Leaving and rejoining*), architecture.md.
   *As built* (2026-12-13):
   - **When reconcile runs after start**: 2 minutes after each `GuildReady`, not after the member
     cache is chunked. A module can't see the chunking end (no host event for it, and the member
     request is `binding`'s); `GuildReady` is what starts it, and a cache still short at the run is
     skipped by the 95% rule and caught by the hourly run.
   - **Health**: the skip is a Degraded problem, `Reconcile skipped: <cached>/<count> members
     cached`, until a run goes through. A guild not cached (or a `MemberCount` of 0) skips quietly.
   - **Its own shard queues**: the listener gives the module shards of its own, limited to 4 MiB
     (512 KiB a shard, as `cmdsync`); architecture.md's memory budget gains that row (≤ 4.5 MiB),
     which §15 lacked.
   - **The handlers run whether or not `enabled` is on**, so `left_at` is right when levels is
     turned on. A repeated leave keeps the first `left_at` (`WHERE left_at IS NULL`).
   - **No sync is queued** when the join handler or reconcile clears `left_at`: `level_role_syncs`
     comes with L3, which adds it to those statements (§6, §7, L3's *Done*).
   - **Handlers win over reconcile**: the handlers stamp each member's event in memory, and a
     page's writes leave out members stamped since its cache reads (kept until the next run
     starts). A leave that finds no row (XP still in memory) is remembered and marked left after
     the next flush writes the row; a rejoin first forgets it. A skipped run is retried after 5
     minutes, and a run that finds the guild uncached clears the skip.
   - **Known limit**: disgo never evicts cached members on a re-identify, so a leave missed during
     an in-process reconnect stays missed until the bot restarts. The fix belongs in the host
     (drop the members a completed chunk didn't list, as `gwext` does for guilds on READY) and is
     a follow-up.
   - **For L6 and L7**: a rank count must repeat `left_at IS NULL AND xp > 0` in its own `WHERE`
     to use `xp_rank_idx` under a generic plan (a parameter can't prove the partial index's
     predicate). The leaderboard's keyset `(xp, user_id) > cursor` is two branches joined by
     `UNION ALL` (`xp = $xp AND user_id > $user`, then `xp < $xp`), not an `OR`, so the tie stays
     in the Index Cond.
3. **L3 `levels-roles`** (migration `00027`: `level_role_syncs`), after L2: the flush's level-up rows,
   `rolesync`, the queue on route `roles`, the two sync kinds, rejoin and `reconcile` queuing full
   syncs, `gen`, shadow, Manage Roles, `kei-kun levels resync`.
   *Done*: stack and replace tables (level-up from each level, two roles on one level, a removed
   lower role not re-added by a level-up and re-added by a full sync, level down); the worker skips a
   role above the bot, managed or deleted and goes on; `10007` deletes the row; a transient failure
   backs off; a merge while an item runs leaves the row due and the item's delete and back-off match
   nothing; a paused route holds items and `Drain` keeps their rows; shadow logs and calls nothing; a
   rejoin, and `reconcile` clearing `left_at`, queue a full sync only when a reward is reached;
   `resync` for all and for one member, an item for a member already right making no call;
   `TestBuildHost` and the permission pin.
   *Docs*: `levels.md` (*Role rewards*, `resync`), `setup.md` (Manage Roles, the bot's role above the
   reward roles), architecture.md (memory row).
   *As built* (2026-12-13):
   - **`shadow`** is L5's setting, covering the role changes too; Manage Roles joins L5's
     `Permissions` constant.
   - **The role queue's job is `role-actions`**: the announcement queue's is `actions`, and the host
     refuses two jobs of one name. Both get their level-ups from the one merged list `flush` returns.
   - **The threshold in SQL**: migration `00027` also creates `levels_cum(level)`, the curve's total,
     so the join handler, reconcile and `resync` compare a member's XP with the lowest reward in
     their one statement, without reading the rewards first. A second copy of the curve: a test
     pins it to `Cum` at every level from 0 to 838.
   - **A join queues a full sync whenever the member's XP reaches the lowest reward**, whether or not
     their row read as left (§7's wording): a member who rejoined while the bot missed both the leave
     and the join holds no roles either. Reconcile queues only for the rows it clears (§6).
   - **`rolesync` is also woken** by a join or reconcile that queued a sync and by the queue
     emptying after a sync that settled, so a resync of the server runs at the items' pace rather
     than 100 rows per 30 s; it still reads at most 100 rows a run.
   - **The member fetch** is observed under its own route, `member`, not listed in the items'
     routes (anti-spam's pattern), so a failing fetch holds no sync of a cached member. A fetch
     refused for anything but Unknown Member deletes the row too, logged at warn.
   - **Health** names the rewards the bot can't give from the rewards `rolesync` last read (every
     run), not only after a sync skipped one, and gives managed roles their own problem, `Reward
     role managed: <role>`; it adds `Roles changed`, `Role changes refused` and, in shadow mode,
     `Would sync roles` with the last 5 members. The role parts show only while `enabled`.
   - **The current XP** is the stored XP plus the buffer's unsaved XP; a kept batch's isn't
     counted, and its level-ups queue their syncs when it lands.
   - **`enabled` off**: `rolesync` reads nothing and an item already queued leaves its row as it is.
   - **`Drain`** logs the syncs the role queue dropped at its cut (their rows stay) rather than
     returning them as an error. The level-ups `Drain`'s flush finds queue their syncs in its
     transaction; they run at the next start.
   - **`resync --member`** queues that member whatever their XP and `left_at` (below the lowest
     reward the sync removes reward roles; a member not in the server is Unknown Member and the row
     goes).
   - **The rewards store** is read-only here (the item's read and health's); adding and removing
     rewards come with L4's routes.
   - **Rewards the bot can't give** (above it, managed, deleted, `@everyone`) are left out before
     the change is computed, not filtered from it: in `replace` the member keeps or gets the highest
     tier the bot can give, and no role is removed without its replacement added.
   - **A role taken away by hand can come back** in one narrow race, by design: a level-up sync
     merged into a row whose item was already running, or retried after a transient failure,
     computes from the member's roles as it then reads them, so a reward role removed between the
     level-up and that run is added again when its level lies above the row's `from_level`.
   - **Before the guild is cached** (after a start, until its GUILD_CREATE) `rolesync` reads the
     rewards but queues nothing, an item checks the cache before fetching its member, and health
     names no reward role; GuildReady wakes `rolesync`. A flush wakes it only when its level-ups
     queued a sync, and an item that panics is still taken off the queued set.
4. **L4 `levels-rewards`**, right after L3: the `webapi.Provider` (section `levels`, nav *Rewards*),
   the three rewards routes of §11 and the Rewards page, so rewards can be configured before the
   rest of the dashboard; the resync route, *Resync* on the Rewards page (a confirmation showing the
   count) and *Resync roles* on the member page. *Done*: the rewards routes with their permission
   and refusal tests (`@everyone`, managed, above the bot or the viewer, duplicate, the 100 cap),
   the states `ok`, `above_bot`, `managed`, `deleted`, the audit summaries; the resync route's count
   equal to the CLI's for all and for one member, and the confirmation's count from the same query;
   a resync of 50,000 members under `make test-scale` inside the route timeout; two concurrent
   resyncs merging, not doubling; Vitest for the page and both buttons in `en-XA`; screenshots.
   *Docs*: `levels.md` (*Dashboard*: rewards), `dashboard.md`.
   *As built* (2026-12-13):
   - **Gates** are ADR 0018's: the section's `Cap` is `dashboard.use` (the `GET`), `POST` and
     `DELETE` are `Need(levels.rewards)`, whose required Manage Roles replaces §11's "staff with
     Manage Roles" checked by hand.
   - **`GET` also carries the roles and the mode**: the server's roles from the cache (highest
     first, `@everyone` left out), each with the viewer's refusal (`managed`, `above_bot`,
     `above_you`, `rewarded` with its level), so the page's picker needs no other section's route
     (the settings section's role list is `settings.view`); and `mode`, `reward_mode` in force.
     The mode is changed on the generic Levels settings page, which the Rewards page links to for a
     viewer with the settings section; the Rewards page doesn't edit settings.
   - **Refusals** are `422` `validation` with one field problem whose message is the refusal:
     `level` (1 to 838), `role` (`@everyone`, a role not in the cache, managed, not below the bot's
     highest role, not below the viewer's, rewarded already at any level, named with its level),
     `""` past 100. The viewer's highest role is from the session member's roles in the cache (a role
     deleted since doesn't count); the server's owner has none to be above. Additions take a
     transaction-scoped advisory lock on the guild's rewards, so two racing for the last slot can't
     both land. Before the guild, its roles and the bot's member are cached every route answers
     `503` `discord_unavailable`. `@everyone` stored by other means shows as `above_bot`, as L3's
     sync treats it.
   - **`DELETE`** checks no hierarchy (staff remove a reward the bot can't give, or a deleted
     role's); a role without a reward, or a path that isn't an ID, is `404` `not_found`.
   - **Every change answers the rewards** as they now are. The page puts the answer in its cache;
     a `422` or `404` (the list moved under it: a role rewarded, a reward removed meanwhile) reloads
     the list beside the refusal. Removing asks first in a dialog.
   - **A change queues no sync**; it wakes `rolesync` so health's reward problems follow the
     change at once. The back-fill is the resync (Q5): `POST /resync` under `levels.rewards`, body
     `{}` for the server or `{member}` for one, calls L3's `Resync(…, member)` (the CLI's code, not
     a copy), wakes `rolesync` and answers the count and the outbox.
   - **The count** comes from `GET /resync` (`levels.rewards`; `?member=<id>` for one), which runs
     `ResyncCount`: for the server the resync's own pages counted, for one member `1`, as the CLI
     queues them whatever their XP. So both share one query, L3's `ResyncPage` (select and upsert in
     one statement) became `ResyncCandidates` (a page of members) and `QueueFullSyncs` (the page's
     upsert, in user order). The confirmations (*Resync* on the Rewards page, *Resync roles* on the
     member page) show it as `Members: N`, and disable the action for `0`.
   - **Two resyncs at once merge**, one row per member merged once (`TestResyncConcurrent`). At
     50,000 members (`make test-scale`, `TestScaleResync`) the count takes ~20 ms, the resync
     ~0.2 s and the count plus two concurrent resyncs ~0.3 s, far inside the 15 s request timeout.
   - **The Rewards page's *Role syncs* box** shows every viewer the outbox (`due`, `retrying`,
     carried by `GET /rewards`) and whether syncs run (`on`, `shadow`, `off`); it reloads every 3 s
     while syncs are due and not off. *Resync* is in it for `levels.rewards`.
   - **The member page's panel** is the section's `memberPanels` entry *Levels* (side, order 50)
     holding *Resync roles*. It shows only to `levels.rewards`, through a new optional `cap` on a
     member panel (the page skips a panel whose cap the viewer lacks); L9 adds the XP, level and
     rank to the same panel.
   - **Audit summaries** are catalog messages written in the server's language:
     `reward: level 10 @Regular (<id>)` and `reward removed: @Regular (<id>)`, a deleted role by
     its ID; `resync: 412 members` (§11's) and `resync: member <id>`.
   - **The SPA's text** is in `web/src/app/strings.ts`, as every section's today, not a
     `web-levels.json` (the web catalogs of ADR 0007 don't exist yet).
   - No migration: `level_roles` serves as it is.
5. **L5 `levels-announce`**, after L1: §16, the settings `announce` and `announce_channel`, the
   queue on route `announce`.
   *Done*: off sends nothing; `here` posts in the award's channel (a thread included), `channel` in
   the configured one; a member crossing two levels in one flush announced once at the new level;
   several members in one channel in one message, capped at 10 lines; the channel limit dropping and
   counting; `AllowedMentions` holding only the announced members; the message in the server locale
   (`en`, `en-XA`); shadow logging and sending nothing; `/xp`, import and `resync` announcing nothing;
   a missing configured channel and a permissions refusal shown in health, the refused channel paused;
   `MaxAge` expiring a late item.
   *Docs*: `levels.md` (*Announcements*), architecture.md (memory row), configuration.md.
   *As built* (2026-12-13):
   - **`shadow` comes with L5**, not L3: announcements are the first thing it governs. Its spec and
     default are §2's; L3 reuses it for role changes.
   - **`Permissioned` comes with L5** too, as View Channel, Send Messages and Send Messages in
     Threads (the announcements' needs; ADR 0003: levels doesn't lean on another module
     declaring them). The union is unchanged; L3 adds Manage Roles to the same constant.
   - **The level-up test** is §5's `Level(new − d) < Level(new)` on the returned XP. At the cap
     `new − d` is a lower bound of the XP before; it can't cross a level short of a delta of
     millions. `/xp`, the import and `resync` don't exist yet: nothing but the flush's run calls
     the announcer, and a test sets stored XP behind the buffer's back to show only the batch's own
     delta announces.
   - **A kept batch the next run writes** (its commit hadn't landed) announces its level-ups then;
     §5 step 4 only names the landed case, which loses them.
   - **Shadow takes the limits** (10 lines, the channel limit, paused channels) before logging, so
     `Would announce` counts what would have been sent.
   - **A configured channel missing from the cache** is not tried: its members count as dropped
     and health shows it missing. Unknown Channel from a send marks it missing until a send there
     succeeds. Health's announcement fields and problems show only while `enabled` and `announce`
     are on.
6. **L6 `levels-rank`**, after L2: `/rank`, `RankView`, `RankRenderer`, `EmbedRenderer`, the
   public channel limit.
   *Done*: renderer golden per locale (`en`, `en-XA`); unsaved XP shown; rank with ties; bot and
   no-row answers; ephemeral uses the interaction's locale, public the server's; the limit.
   *Docs*: `levels.md` (*Commands*).
   *As built* (2026-12-13):
   - **A public answer also needs the member to be able to send in the channel** (Send Messages,
     or Send Messages in Threads in a thread), as `/tag` and `/ext` do, so `/rank` can't post where
     the member can't. Otherwise it comes ephemerally under `Public answers: not allowed here.`,
     and takes no slot of the channel limit. A public answer that fails to post gives its slot back.
   - **`No XP yet.`** answers whenever the shown XP (stored plus unsaved) is 0: no row, or a row at
     0 XP. A member with unsaved XP and no row yet is shown, not ranked.
   - **A member who left** is shown with their kept XP, *Rank* `Not ranked` (`Rank` 0); a member
     option naming a user outside the server takes their user name and avatar.
   - **Messages** add the buffer's unsaved messages too, as XP does.
   - **The progress line** names the next level (`84/475 XP to level 6`); the bar is a placeholder
     of that catalog message, so translators place it. At the top level (838), which the cap ends inside,
     the answer shows a full bar and `Max level` instead.
   - **The rank count's plan**: `TestRankPlan` (in the ordinary database suite, at 50,000 members
     in the server and 10,000 who left) checks that both the custom and the generic plan use
     `xp_rank_idx` and never scan `xp`; the generic one is a bitmap scan of the index (the
     planner can't see the member's XP), still bounded by the members above.
   - **`enabled` off** answers `Off.` (§2).
7. **L7 `levels-leaderboard`**, after L6: `/leaderboard`, its buttons.
   *Done*: ranks across pages with a tie spanning a page boundary, *Previous* from inside a tie
   matching *Next*'s ranks, the last page, a non-invoker press refused, custom IDs ≤ 100 characters
   at the largest values, plans by shape at 250,000 rows.
   *Docs*: `levels.md`.
   *As built* (2026-12-13):
   - **Paging is keyset**, as §9 decides; no page number is shown (a position has none).
   - **The page is the message's text**, not an embed: Discord resolves mentions in the text from
     the message's own mention list, so every member shows by name whatever the reader's client
     has loaded, members not in the bot's cache or who left before `reconcile` marked them
     included; in an embed a member the client has not loaded may show unresolved. `allowed_mentions` stays
     empty. The renderer is an interface (`LeaderboardRenderer`, `TextLeaderboard`), as §8's.
   - **Stale cursors**: past the end shows the last page (§9); *Previous* with fewer than ten rows
     before its row (members above left since) shows the first page; a leaderboard emptied since
     says `No one has XP yet.` and drops its buttons. *Next* on a page *Previous* reached is always
     enabled (its cursor's row follows), and leads to the last page if that row has gone.
   - **The position counts** (*Previous*, the last page) use `xp_rank_idx` near the top; lower down
     Postgres plans each as one sequential scan of `xp` under the custom plan `db.Read` forces, as
     it is cheaper there (a third of the table or more above; at 60,000 rows ~540 buffers against
     ~660 through the index), so §9's and §14.6's "index-only counts" hold near the top only and the
     cost stays bounded by one pass over the table. The page reads themselves read the index and at
     most 22 entries under both plans, inside a 10,000-member tie too. `TestLeaderboardPlan` checks
     both at 50,000 and at 250,000 members in the ordinary suite (seeding takes under a second).
   - **A press's language** follows the message: a public page is updated with `ForServer`, an
     ephemeral one with `ForInteraction`, read from the message's ephemeral flag. The invoker check
     comes first, then `enabled` (`Off.`).
   - **The custom ID** is 75 characters at the largest values (two snowflakes of 2^64 − 1, `MaxXP`,
     ranks of 2^63 − 1), not about 60; within Discord's 100.
   - **An empty leaderboard** answers `No one has XP yet.` ephemerally and takes no public slot.
8. **L8 `levels-xp`** (migration `xp_changes`), after L4: `/xp`, the mod-log post, the XP route of
   §11 and *Adjust XP* on the member page (a dialog: set, add or remove, amount, reason; the
   answer's old → new XP and level).
   *Done*: set, add, remove with clamping; `set` taking unsaved XP and restoring it on failure; a
   level change queues a full sync, none otherwise; the `xp_changes` row; refusals for non-staff and
   bots; the post in the server locale; the dashboard path giving the same row, sync and post as
   `/xp` (`via` `dashboard`), its permission test; Vitest for the dialog; screenshots.
   *Docs*: `levels.md`, `dashboard.md`.
   *As built* (2026-12-23), with §10 as the amendment of that day changes it:
   - **The member panel came with it** (L9's `GET /members/{id}`): the dialog shows the XP it
     changes and sends the newest change it was opened on.
   - **Migration `00054_levels_change_request.sql`** adds only `request`: the table came with the import.
   - **Reading the target**: `people.Find`, shared with the moderation actions, asks Discord, so a
     bot is refused and someone not in the server gets a row marked left and no sync. A join or
     leave between that read and the write is corrected after it from the member events. The
     sync goes by the locked row as well as the lookup, so someone who rejoined in between gets it.
9. **L9 `levels-dashboard`**, after L4, L7, L8 and `member-page`: the leaderboard page and the member
   panel on L4's provider.
   *Done*: the leaderboard and member routes of §11 with their permission tests, the cursor's ranks
   continuing across *Load more*, Vitest for the pages in `en-XA`, the plans.
   *Docs*: `levels.md` (*Dashboard*), `dashboard.md`.
   *As built* (2026-12-23), the member panel being in L8:
   - **Search** (`?q=`), not in §11: by name against the member cache, as the member search
     (`people.MatchIDs`), or by ID. The matches are ranked by one window over `xp_rank_idx`, so
     each keeps their place among all. A name that matches all of 50,000 members takes under 0.1 s; the
     cost is one pass over the ranked members, whatever is searched.
   - **Messages** are `null` after an import, as on the rank card.
   - **The plans** are checked in the ordinary suite, as for L7, at 50,000 and 250,000 members;
     `TestScaleLeaderboard` times the route at 50,000.
10. **L10a `levels-import-dry-run`**, after L8: Amari's API verified and recorded; the fetch, the
    curve check and the mappings; the background job under the advisory lock; `GET
    /api/m/levels/import` and `POST` with `{dryRun: true}`; the Import page's *Dry run* with its
    report; the dangerous capability `levels.import` (owner and Administrators); `kei-kun levels
    import-amari --dry-run`.
    *Done*: against a fake Amari server: paging, `429` with `Retry-After`, the row and body caps, a
    curve mismatch reported, thresholds derived from consistent rows, progress 0 for inconsistent
    ones and for a level without a next threshold, both mappings, the dry run writing nothing and
    printing the earlier import count, the key never in output, logs, an answer or the audit; the
    routes: one job at a time (`409`), a CLI run and a job at once with one refused, the `import
    started`/`import finished` rows and the interrupted state, the permission tests; Vitest for the
    page; screenshots.
    *Docs*: `levels.md` (*Importing from Amari*, the threshold source used), configuration.md (the
    key), `dashboard.md`.
11. **L10b `levels-import-write`**, after L10a: the write transaction (rows locked in `user_id`
    order, `xp_changes` rows with `via 'import'`), refused twice under the lock, `replace`, the
    page's *Import* with §12's cutover steps linking Rewards, Settings and Resync, the CLI's writing
    run. *Done*: a curve mismatch refusing to write; a second writing run refused without
    `--replace` and writing nothing with it; the refused-twice count read after the lock; rows
    locked in `user_id` order; a CLI run and a job at once: one refused; Vitest for *Import* and the
    cutover steps; screenshots. *Docs*: `levels.md` (the cutover steps), `dashboard.md`.

L5 and L6 may run beside L3 and L4.

### Risks

- **Amari's API is unverified**: endpoint, paging, rate limits and curve. L10a's first step settles
  them; if Amari exposes no levels or XP for every member, the import shrinks to what it exposes;
  without a documented curve the thresholds are derived or progress is dropped (§12).
- **Gaming by chatting**: the cooldown caps XP at one award a minute; low-effort messages earn like
  any other, as with Amari and MEE6.
- **The buffer's estimate** is a guess until L1's scale test measures it.
- **A resync of every member** runs at Discord's role rate: minutes to hours when many members need
  a change, nothing when roles already match.

### Open questions (decided by the operator, 2026-12-13)

- **Q1. The award**: one per member per 60 s, 15–25 XP at random. Decided: the default.
- **Q2. The curve**: `5L² + 50L + 100` (MEE6). Decided: the default.
- **Q3. Threads inherit** their parent's no-XP status, and a thread missing from the cache earns
  nothing. Decided: the default.
- **Q4. Tag-claimed messages earn XP** (ADR 0003, as the plan says). Decided: the default.
- **Q5. Back-fill when a reward is added**: decided: resync (§7) is the back-fill, run by staff
  after adding a reward and at cutover, from the Rewards page's *Resync* (L4); the CLI stays for
  ops.
- **Q6. Reward mode**: decided: rewards stack (`stack`, the default).
- **Q7. Hand-removed reward roles stay removed** on level-ups, re-added by a full sync (rejoin,
  `/xp`, `resync`). Decided: the default.
- **Q8. Re-apply on rejoin**: yes. Decided: the default.
- **Q9. Answers**: decided: private (ephemeral) by default, with the `public` option; one public
  answer per channel per 30 s.
- **Q10. The leaderboard lists members in the server only**; XP kept on leave and back on rejoin.
  Decided: the default.
- **Q11. `/xp` for all staff** (the staff rule, no extra permission), each edit in `xp_changes` and
  the mod log. Decided: the default.
- **Q12. Levels off by default** (`enabled` false) for a new server. Decided: the default.
- **Q13. Level-up announcements**: decided: in scope (§16, slice L5), setting `announce` with three
  modes: `off` (the default), `here` (the channel where the level-up happened) or `channel` (a
  configured one).
- **Q14. Amari mapping**: decided: each member keeps their level (E2, the default); raw XP as `--map
  raw`.
- **Q15. Shadow mode posts nothing** to the mod log for skipped role changes (logged and counted
  instead). Decided: the default.

## Amendments

- 2026-12-13, [ADR 0019](0019-dashboard-first.md) (dashboard first): **resync, XP edits and the
  Amari import run from the dashboard.** L4 ships the resync route with *Resync* (Rewards page) and
  *Resync roles* (member page), and Q5 is reversed; L8 ships `POST /api/m/levels/members/{id}/xp`
  and *Adjust XP* on the member page and now follows L4 (`xp_changes.via` gains `dashboard`); L10
  splits into L10a `levels-import-dry-run` and L10b `levels-import-write`, the Import page running
  the import as a background job under a new dangerous `levels.import` and one advisory lock shared
  with the CLI, the key staying in `AMARI_API_KEY_FILE`. L9 is unchanged. The CLI commands stay for
  ops (D, §7, §11, §12, slices).
- 2026-12-13, ADR 0018 slice 2 (`access-lists`), §2 and §4 step 5: `exempt_roles` is gone; the
  scope `levels.no_xp` replaces it (default: no groups; editor `settings.levels`). Step 5 is
  `In(member, levels.no_xp)` on the member from the cache (`core.MemberFromCache`, so a group of
  Staff covers the owner and Administrators); a member the cache can't resolve earns XP, counted
  as `Scope cache misses` on the health row. The settings page shows the scope as a read-only line
  under Exemptions, beside `exempt_channels`; its groups are edited in the `access` group.
- 2026-12-22, slice `levels-import` (L10a and L10b in one): **the Amari import reads Amari's
  leaderboard export file, not Amari's API.** The server's admin exports the full leaderboard from
  Amari's website (no API key); kei-kun never calls Amari. §12 changes as follows; the rest of §12
  stands (E2 levels preserved with `--map raw` for E1, refused twice unless `--replace`, the
  count read under the lock, the write transaction locking rows in `user_id` order, one
  `xp_changes` row per changed member with `via 'import'`, members Amari lacks left alone, no syncs
  queued, the dry run in a `READ ONLY` transaction, the cutover order).
  - **Source**: a JSON file with the server (`guild`), the export time, Amari's rewards and role
    names, and `leaderboard.members` (`id` as a string, `exp`, `level`) with the export's paging
    record (`pages_read`, `pages_available`, `failed_pages`, `order_violations`). The key
    (`AMARI_API_KEY_FILE`, `AMARI_API_KEY`), the fetch, paging, `429` and the request caps are
    dropped. At most 200,000 rows; the file at most 20 MiB.
  - **Curve**: `cumA(0) = 0`, `cumA(L) = 35 + 20(L − 1)²` for `L ≥ 1`, checked against a full
    export (every row's level matched its XP). It stays a checked function: a row whose level
    isn't the curve's at its XP is listed and refuses the write. The derived-thresholds and
    progress-0 fallbacks are dropped: the curve is known.
  - **Refusals**: a file whose `guild` isn't the bound server, always (another server's XP never
    belongs here); a curve mismatch, always; an incomplete export (a failed page, fewer pages read
    than available, an order violation, no paging record (`total_count`, `pages_read` or
    `pages_available` missing), fewer members than `total_count`) unless `--allow-incomplete`
    (the page's checkbox), which
    turns it into a warning in the report; earlier imported rows unless `--replace`. The dry run
    reports each one it would hit.
  - **Synchronous, no background job**: the work is bounded by the file (seconds at 50,000 rows),
    and the job existed for a paged, rate-limited fetch. The page uploads the file to `POST
    /api/m/levels/import/dry-run` (multipart, a query: changes nothing, not audited) and `POST
    /api/m/levels/import` (multipart, a change, audited with the summary), both under
    `levels.import`, 20 MiB, 2 minutes, each answering the report; §11's `GET /import` and the job
    state, the `import started`/`import finished` rows and the interrupted state are dropped.
  - **One at a time**: `pg_try_advisory_xact_lock` taken first in the run's one transaction, in
    place of a session lock on a held connection (the run is that transaction, so the effect is
    the same and nothing outlives it). Taken: the route answers `409` `import_running`, the CLI
    exits 1 with `import running`; dry runs take it too. Before reading the upload the routes take
    the module's own try-flag, also `409` `import_running`, so parallel uploads never each hold a
    decoded file; the file's arrays decode capped (members, rewards, roles), and `failed_pages`
    and `order_violations` are counted without keeping their elements.
    A write then takes the flush's row lock (`levels_flush`, §5) before locking the members' rows,
    so a flush waits for the import and adds its delta on top, and the two never deadlock on a
    member row the flush inserts.
  - **Rewards** in the file are shown in the report beside the configured rewards (by role, the
    live role's name, else the file's); never written. `weekly_leaderboard` and `weeklyExp` are
    ignored.
  - **Reconcile after an import**: a written dashboard import wakes `reconcile` (§6), so imported
    members who have left are marked within minutes, before the cutover's Resync; the CLI can't
    reach the running bot, so after a CLI import Resync waits for the hourly run.
  - **`xp_changes`**: L8 hasn't landed, so this slice brings its migration with §6's shape; `/xp`,
    *Adjust XP* and the member panel stay with L8 and L9.
- 2026-12-22, slice `level-cards`: **`/rank` and `/leaderboard` answer with images** (§8, §9). The
  embed, the text page and their renderer interfaces are gone; one drawing path, no text variant.
  - **Drawing** in pure Go, no cgo and no browser: `go-text/typesetting` (BSD-3 or Unlicense; the
    maintained HarfBuzz port behind Gio and Fyne) shapes text and `golang.org/x/image` rasterises and scales.
    Nothing smaller shapes Arabic or the Indic scripts, and a canvas library on top would add
    its own font stack for the few shapes a card has. Typesetting is pinned at v0.3.3: v0.3.4 and
    v0.3.5 lose the joined forms of some Arabic letters (`TestArabicJoined` guards an upgrade).
  - **Fonts**: Inter for the cards, Noto subsets for the other scripts and Twemoji for emoji, 8.4 MiB
    embedded (5.1 of it Chinese, Japanese and Korean in one font, 1.1 emoji), each read on first use.
    Kept: every script with many Discord users. Left out: rare Han (planes 2 and 3), historic scripts and
    Tibetan, Ethiopic, Cherokee and the like, whose characters are left out of a name, the username
    standing in for a name with none left. Han has its Japanese forms; one font per region would add
    5 MiB each. OFL 1.1 and, for Twemoji, CC BY 4.0, the licences beside the files.
    The stripped binary grows by 10.8 MiB (amd64, 24.1 to 35.0) and 10.7 (arm64), fonts included.
  - **Avatars** from Discord's CDN through `outbound` (one host, PNG at the size drawn, capped before
    and after decoding), 1.5 s for a card's together, an initial for what is missing.
  - **Time**: both commands and the page buttons defer after the one read that decides who sees the
    answer, then edit the image in. Two cards are drawn at once; 9 ms and 26 ms each when measured.
  - **From a row to the member**: names are no longer mentions, so a menu under the page lists its
    members; picking one shows whoever picked that member's rank card under their mention,
    ephemerally. Chosen over mentions in the text, which would repeat the page in words and
    resolve badly for members the reader's app hasn't loaded. The menu is `core.Public`, as
    `/rank member:` is, and shows nothing more.
  - **Alt text** on every image, from the catalog, with every fact on the card.
  - **Reward role** on the rank card: the one of the highest level among those the member holds,
    not the one their level earns, so a card never claims a role Discord doesn't show.
    Reading the member's roles for it is display, not an access check (ADR 0018 §2; listed with
    the exceptions in `access_reads_test.go`).
  - **Announcements stay text** (§16). They are one message per channel for up to ten members, each
    a mention that must be text to ping; a card a member would fill a busy channel, repeat the
    line above it, and put 50 to 100 KiB uploads on a queue of 256 KiB with one worker.
  - **The look** is one row, `level_cards` (migration `00039`): the accent, one of five backgrounds
    drawn from it, or an uploaded image. Not a settings group: it holds a file, and its form is its
    preview. Its saves carry the version they were edited on, as a settings group's do, so two
    editors don't overwrite each other (409). New capability `levels.cards`, Staff by default like the levels settings. The accent is
    adjusted for contrast wherever text or bars use it, so no choice makes a card unreadable.
  - **Uploads**: PNG or JPEG told by signature, 4 MiB, 4 megapixels checked on the header, decoded
    within the request's 30 s (a small progressive JPEG can hold minutes of work), one at a time, stored only as a JPEG written anew at the cards' size. Darkened and put behind panels when
    drawn. The preview is drawn by the commands' renderer, one at a time, so an editor never holds
    both drawers.
- 2026-12-23, slice `levels-xp` (L8): **a change saves the buffer first instead of taking the
  member's unsaved XP out of it** (§10). `changeXP` holds the flush's lock, runs a flush, then makes
  the change in one transaction that takes the `levels_flush` row before the member's, as the flush
  and the import do. §10's window (a batch out of the map and committing while `set` runs) and its
  put-back on failure are gone, and `add` and `remove` clamp against all the member has earned.
  XP earned meanwhile waits in the buffer and lands on top. Level-ups in what it saves are
  announced by the flush job with its next, as a message of their own would use up the channel's
  limit (§16). The cost is a flush per change, a few
  a day; if the buffer can't be saved the change is refused, nothing changed. Also:
  - **Made once**: a change carries a request (the interaction, or an ID the dialog makes up),
    unique per actor in `xp_changes`. One without an answer from the database is tried once more
    and found if it had landed; the dashboard's retry likewise, which also makes the
    mod-log post if no try before had an answer (kept in memory).
  - **`set` from the dashboard carries the newest change it was made on** and is `409` when another
    came since: it would replace a change the moderator hasn't seen. XP the member earned since
    is no conflict. `add` and `remove` compose, and `/xp set` shows old and new at once.
  - **The reason is required**: the record is to say why. The database column stays nullable
    for the import.
  - **A change to the XP a member has already is refused** (`XP: no change.`) and not recorded.
  - **Members who left** can be changed, by ID; no sync is queued, as their rejoin queues one.
  - **One function, not `PrepareXP` and `Run`**: there is nothing to confirm between the two.
  - **Who sees what** on the member page: level, rank, XP and messages are every viewer's, as
    `/rank` shows them to everyone; the changes with their reasons need `levels.xp`.
- 2026-12-23, `levels-split`: **`shadow` is replaced by `reward_roles`** (Bool, default `false`), for the role changes
  alone (§2, §7); announcements follow `announce` alone (§16). Shadow is the module's mode
  ([ADR 0020](0020-module-modes.md)). The cutover's step 2 (§12) is the module On with `reward_roles` on.
