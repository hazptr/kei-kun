# 0015. Levels: XP, role rewards, /rank and /leaderboard

- Status: Proposed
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
  declared in `main` (today `antispam`, then `github`'s references); levels is last. A `Drop`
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
*Open questions* with the default in force until the maintainer decides.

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

**E. How Amari's XP maps to ours** (an open question, 2 recommended).

1. **Raw XP, levels recomputed**: if Amari's curve differs from ours, members' levels change at
   cutover and their reward roles no longer match their level.
2. **Levels preserved**: each member keeps their Amari level and their progress through it, placed on
   our curve. Order is preserved (both curves increase). If the curves agree it equals 1.

**Do nothing**: Amari stays, with its XP outside our data and its own outages.

## Decision

A2, B3, C1, D3, E2 (pending the maintainer). Each section below is what code is checked against.

### 1. The module (`internal/levels`)

One module, `levels`, with these capabilities:

| Capability | What |
|---|---|
| `Trigger` | `OnMessage`, last in `main`'s chain: decides an award in memory (§4), always `Pass` |
| `Listener` | `GuildMemberJoin` and `GuildMemberLeave`, keyed by user (§6, §7) |
| `Worker` | jobs `flush` (§5), `rolesync` and the role queue's `actions` (§7), `reconcile` (§6) |
| `Commander` | `/rank`, `/leaderboard`, `/xp` (§8–§10) |
| `Interactive` | the leaderboard's page buttons, `/levels/lb/…` (§9) |
| `Drainer` | the last flush and the role queue's `Drain`, concurrently (§5, §7) |
| `Reporter` | health (§5, §7) |
| `Permissioned` | Manage Roles (ADR 0009); the union and `setup.md` change with slice L2 |
| `webapi.Provider` | section `levels` (§11) |

It imports `core`, `settings`, `db`, `actionq`, `dropnote`, `discorderr`, `discordfmt`, `i18n`,
`logpost`, `memsize`, `webapi`, disgo, pgx; never another feature. Files follow the module layout
(development.md): `curve.go` and `award.go` pure, `buffer.go` the map, `flush.go`, `roles.go`,
`rank.go`, `leaderboard.go`, `xpcmd.go`, `api.go`, `settings.go`, `queries.sql` with `queries.go`.

### 2. Settings (group `levels`)

| Key | Kind | Default | Rule |
|---|---|---|---|
| `enabled` | Bool | `false` | off: no XP counted, no syncs; the commands answer `Off.` |
| `shadow` | Shadow | `true` | role changes are logged, not made (§7); XP is counted either way |
| `cooldown` | Duration | `60s` | 10 s to 1 h |
| `xp_min`, `xp_max` | Int | 15, 25 | 1 to 1000, `xp_min` ≤ `xp_max` |
| `exempt_channels` | Channels | empty | no-XP channels (text, announcement, forum, voice, stage); their threads inherit (§4) |
| `exempt_roles` | Roles | empty | no-XP roles (`core.CheckRoles`), the product stance's per-group `exempt_roles` |
| `reward_mode` | Enum `stack`, `replace` | `stack` | §7 |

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
   the member's unsaved XP and set `last = now`.

Cost per message: a settings snapshot, at most two set lookups, one cache read for threads, one
mutex for a map write; well under 10 µs, no allocation for a member already in the map.

### 5. The buffer and the flush

**The buffer** is one `map[snowflake.ID]entry` behind a mutex, `entry{last int64 (unix ms); xp, msgs
int32}` (16 B). It holds a member while they have unsaved counts or an award inside the cooldown.

- **Bound: 100,000 entries** (twice the server). Past it, a message from a member not already held
  counts nothing: the drop is counted, the module is Degraded for a minute, and the member is noted
  into a `dropnote` period (kind `xp not recorded`, §G5's mechanism), whose report goes to the mod
  log as an ordinary post (not `First`: lost XP is not protected moderation work). An entry is a
  distinct author, so the bound is reached only if more than 100,000 distinct members post before a
  flush succeeds: twice the server, so in practice only by a database outage spanning a stream of
  new accounts (hard case 3).
- **Memory**: Go's swiss-table maps at 24 B a slot plus control bytes and load factor, doubled while
  growing: ≤ ~8 MiB at the bound, measured in slice L1's scale test (its *Done*). Normally a few
  thousand entries, ~0.3 MiB.
- **Eviction** at each flush: entries with nothing unsaved and `last` older than the cooldown go.

**The flush** (job `flush`, `core.Every` 10 s):

1. Under the mutex, move every entry's unsaved `xp` and `msgs` into a batch (zeroing them in the map),
   assign the batch the next sequence number, release the mutex. Batch: ≤ 100,000 rows of 32 B,
   ≤ 3.2 MiB.
2. One transaction, 15 s timeout: per 5,000 rows one upsert through `unnest` (`xp = LEAST(xp.xp +
   d, cap)`, `messages = messages + m`, `last_award_at = GREATEST(…)`), `RETURNING user_id, xp`; the
   level-ups (`Level(new − d) < Level(new)` crossing a level that has a reward) upsert their
   `level_role_syncs` rows (§7); `UPDATE levels_flush SET seq = $batch`. Commit.
3. **On success** the batch is gone and the flush wakes `rolesync` if it queued a sync.
4. **On failure** the batch is kept aside (one at most; new awards keep merging into the map) and the
   next run first reads `levels_flush.seq`: at or past the batch's number, the commit happened (a
   timed-out commit may still land, ADR 0014 §1) and the batch is discarded; else it is written again,
   then the map's newer batch. So an ambiguous commit never counts twice and a failed one never
   counts zero times.
5. Health: `Unsaved members`, `Last flush`, and Degraded `XP not saved for <age>` once a flush has
   failed for a minute; `flush failed` logged at warn once a minute with the count.

**Drain** (shutdown, after the host's shards, so no message arrives any more): the kept batch and a
final batch from the map are written as one flush with the `Drain` context (the host's deadline,
cut at `deadline − min(5 s, remaining/2)` like the queues). Typically a few hundred rows: one
statement, tens of milliseconds. If it fails or the cut passes, every member in the lost batches is
noted into a shutdown period (kind `xp lost at shutdown`) and its report posted to the mod log before
`Drain` returns, so `logpost.Close` sends it. No new shutdown budget.

**What a crash loses**: the unsaved XP of the last ≤ 10 s, at most one award (≤ 25 XP) per member
awarded in that window; during a database outage, everything since it began (hard case 3).
**What a restart costs**: the cooldowns are in memory, so a member can earn once more within the
cooldown after a restart (≤ 25 XP each, once per restart). Accepted: persisting cooldowns would read
50,000 rows at start for that.

### 6. Storage

`xp` keeps its shape and gains (migration `00025_levels_engine.sql`, owner `levels`, slice L1):

- `left_at TIMESTAMPTZ` (NULL while in the server). `GuildMemberJoin` clears it, `GuildMemberLeave`
  sets it: one `UPDATE` by primary key each, under `db.Bound`, touching no row for a member who never
  earned. Rows are kept when members leave: XP comes back on rejoin, as with Amari.
- `xp_leaderboard_idx` replaced by `xp_rank_idx ON xp (guild_id, xp DESC, user_id) WHERE left_at
  IS NULL AND xp > 0`: the leaderboard's keyset (ADR 0013 §13's index, narrowed to the rows any list
  shows) and the rank counts (§8, §9).
- `levels_flush (guild_id PRIMARY KEY, seq BIGINT NOT NULL)`, the flush's commit marker (§5).
- **Job `reconcile`**, hourly and 2 minutes after the member cache is chunked: walks `xp` by primary
  key in pages of 1,000 and corrects `left_at` against the member cache (leaves missed while the bot
  was down, and imported rows). 50 pages for 50,000 rows; skipped while the guild isn't cached.

`level_role_syncs` (migration `00026_levels_roles.sql`, slice L2): `(guild_id, user_id) PRIMARY KEY,
from_level INTEGER` (NULL: full sync), `next_at TIMESTAMPTZ NOT NULL`, `attempts INTEGER NOT NULL`,
index `(guild_id, next_at)`. At most one row per member; merging keeps the lower `from_level`, NULL
winning.

`xp_changes` (migration `00027_levels_changes.sql`, slice L5): `id BIGINT GENERATED ALWAYS AS
IDENTITY`, `guild_id`, `user_id`, `actor_id` (NULL: the CLI without `--by`), `via TEXT CHECK (via IN
('command', 'cli', 'import'))`, `old_xp`, `new_xp`, `reason TEXT` (≤ 512 runes), `at`; index
`(guild_id, user_id, id DESC)`. Kept, like the audits: a few rows a day, plus at most one per member
from the import.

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
  the member's stored XP reaches the lowest rewarded level), by `/xp` when the level changes, and by
  nothing else. A member's level going down through `/xp` removes rewards above it.

**The path.** The flush or the handler writes the row. Job `rolesync` (every 30 s, woken by the
flush) reads up to 100 due rows (`next_at ≤ now`) not already queued (an in-memory set, bounded by
the queue) and enqueues one item per member, key the member, `Subject` the member. The item reads the
member from the cache (fetching through `GetMember`, 5 s, when absent; Unknown Member `10007` deletes
the row), computes the change, and calls `AddMemberRole`/`RemoveMemberRole` per role with the
audit-log reason `Level {level} reward` (server locale), each observed under route `roles`. Then, on
the bookkeeping context: done, or every remaining call refused → the row is deleted; a transient
failure → `attempts + 1`, `next_at` 1 minute doubling to 1 hour.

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
  the roles, counts `Would sync` in health with the last 5, and deletes the row. No mod-log post: a
  level-up is not moderation, and a post per level-up would bury the mod log (a deviation from
  architecture.md's grey-alert rule, stated here).
- **Rewards changed later** (a role added at level 10): members already past level 10 get it at their
  next full sync only. No back-fill (*Open questions*, Q5).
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
- Custom IDs: `/levels/lb/<n|p>/<invoker>/<xp>/<user>/<rank>/<ordinal>`, base 36, ≤ 80 characters.
  Only the invoker may page (others: `Not allowed.`, ephemeral, as `github`'s Dismiss); the press
  answers `UpdateMessage` after one `db.Read`. A page past the end shows the last page.
- XP changing between pages may skip or repeat a member: a cursor is a position (ADR 0013 §3).
- **Public answers** (`/rank` or `/leaderboard` with `public`): one per channel per 30 s, in memory
  (1,000 channels, oldest evicted); past it, the answer comes ephemerally with `Public answers:
  cooldown <t:…:R>`.

### 10. `/xp set|add|remove`

- `/xp set member amount [reason]`, `/xp add …`, `/xp remove …`: amount 0 to 1,000,000,000 (set) or
  1 to 1,000,000,000 (add, remove); the result clamped to `[0, cap]`. Staff only (`Shared.IsStaff`,
  refused `Not staff.`), visible to everyone in the picker like `/case`. A bot target is refused.
- Two steps as ADR 0013 §11 (`PrepareXP` with the checks, `Run`), so a dashboard editor can reuse
  them later; `Actor.Via` is `command`.
- `Run`, one transaction under the command's timeout: read the row `FOR UPDATE`, write the new XP,
  insert the `xp_changes` row, and on a level change queue a full sync. **Interplay with the
  buffer**: `set` first takes the member's unsaved XP out of the map (and puts it back if the
  transaction fails), so a set is exact; `add` and `remove` leave it, so awards in flight still count.
- Answer (ephemeral, `ForInteraction`): `XP: {old} → {new} (level {lold} → {lnew})`. Mod-log post
  (`ForServer`, through `logpost`): member, moderator, old and new XP and level, reason.

### 11. The dashboard

Section `levels`, title *Levels*, `nav` *Leaderboard* and *Rewards*, a member panel; the settings
page is the generic one from the spec (ADR 0004 §10).

| Route | Kind | Who | What |
|---|---|---|---|
| `GET /api/m/levels/leaderboard` | read | staff | ADR 0013 §13: keyset on `(xp DESC, user_id)`, the cursor carrying `(xp, user_id, rank, ordinal)`, `limit` 1–100, rows `{rank, user, level, xp, messages}` with `people`. Forward only (*Load more*). |
| `GET /api/m/levels/rewards` | read | staff | `level_roles` by level, each with its state from the cache: `ok`, `above_bot`, `managed`, `deleted` |
| `POST /api/m/levels/rewards` | change | staff with **Manage Roles** | `{level, role}`; level 1–838; refused with field errors for `@everyone`, a managed role, one above the bot or the viewer's highest role, a role already rewarded; at most 100 rewards |
| `DELETE /api/m/levels/rewards/{role}` | change | staff with **Manage Roles** | removes the reward; members keep the role |
| `GET /api/m/levels/members/{id}` | read | staff | the member panel: XP, level, rank, messages, the last 10 `xp_changes` |

- Manage Roles is the permission a person needs to hand out roles by hand: ADR 0013 P1's rule,
  checked from the member cache at the request. Changes are audited in `dashboard_audit` with
  summaries `reward: level 10 <role>` and `reward removed: <role>`.
- No XP editing and no import on the dashboard (§10 keeps the door open).
- §15's requirements: the leaderboard query's plans checked by shape at 250,000 `xp` rows under
  `make test-scale` (first page, the deepest cursor, a 10,000-row tie at one XP value).

### 12. The Amari import

A one-time admin CLI command, `kei-kun levels import-amari`, like `kei-kun settings` (ADR 0004): it
reads `DATABASE_URL`, connects once, reads the binding, never migrates. Never a manual database
edit.

- **Key**: `AMARI_API_KEY_FILE` (preferred) or `AMARI_API_KEY`; never an argument, never logged or
  printed. The maintainer supplies it at cutover.
- **Fetch**: Amari's guild leaderboard for the bound server, page by page, one request at a time,
  honouring `429` and `Retry-After`, 30 s per request, at most 200,000 rows, bodies capped through
  `httpbody`. Endpoint, page size, fields and limits are **unverified** here (Amari's docs were down
  while this was written): slice L7's first step reads the docs and one page with the key and records
  them in `docs/levels.md`. The importer needs per member the user ID, the XP and the level.
- **Curve check**: the importer carries Amari's curve as a function (from its docs) and refuses to
  write unless every row's level matches that curve at its XP; the mismatches are listed. If Amari's
  curve is MEE6's, E1 and E2 give the same result.
- **Mapping** (E2): `ours = cum(ℓ) + ⌊(exp − cumA(ℓ)) × need(ℓ) / needA(ℓ)⌋`, ℓ the Amari level,
  clamped to the cap. `--map raw` gives E1.
- **Write**: one transaction; rows whose XP differs are upserted (`messages`, `left_at` untouched;
  new rows get `left_at` NULL and `reconcile` corrects them within the hour), one `xp_changes` row
  each (`via 'import'`, actor `--by`, reason `Amari import`). Members we hold that Amari lacks are left
  alone. No syncs are queued: Amari already granted the roles.
- **Idempotent**: a second run with the same data writes nothing. A flush committing between rows
  adds its delta on top of the imported value, which is right (those awards came after Amari's
  snapshot).
- **`--dry-run`**: the same in a `READ ONLY` transaction: rows fetched, to insert, to change,
  unchanged, curve mismatches, the level histogram before and after, the top 20 with old and new XP.
  Exit 0, nothing written.
- **Cutover**: rewards configured as Amari's, levels `enabled` and in shadow; stop Amari's leveling;
  dry run; import; shadow off. XP kei-kun counted before the import is replaced (Amari counted the
  same messages); awards between stopping Amari and the import are lost (minutes, ≤ 25 XP a minute
  per active member).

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
   burst), 8,640 transactions a day. Memory ≤ ~11 MiB at the bound (§5), ~0.3 MiB in practice.
   Awards ≤ messages, and with the cooldown at most one per member a minute.
2. **Raid: 1,000 joins, then spam.** Joins: 1,000 join handlers, each one `UPDATE` matching no row
   (new accounts) plus the rejoin check, ~1 ms each over the shards; no sync queued. Spam:
   anti-spam's honeypot `Drop`s each message; a duplicate run passes its first two copies and drops
   from the third (30 s window), so a raider earns **at most one award (≤ 25 XP)** before detection,
   and reaches level 1 (100 XP) only after four cooldowns of undetected posting. 1,000 raiders add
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

architecture.md's *Memory budget* gains (slices L1, L2, L4):

| Structure | Bound | Worst case (estimate) |
|---|---|---|
| Levels: the buffer (cooldowns, unsaved XP) and one kept batch | 100,000 members; a batch of ≤ 100,000 rows | ≤ ~11 MiB (map ≤ ~8 MiB, batch 3.2 MiB); ~0.3 MiB normally |
| Levels: the role queue, running items included | 1,000 items and 1 MiB estimated | ≤ 1.2 MiB (estimate at 0.9×); ~0 normally |
| Levels: the drop periods (not recorded, lost at shutdown) | 10,000 subjects each | ≤ 1 MiB; ~0 normally |
| Levels: the public answers' channel limit | 1,000 channels | < 1 MiB |

About 14 MiB in all: the total becomes ~1012–1062 MiB, still under `GOMEMLIMIT` by ~138 MiB. The
shutdown table is unchanged (levels drains inside the host's step).

## Consequences

- Levels runs beside Amari from shadow mode on, counting XP; the import replaces those counts at
  cutover and Amari is removed (rollout step 4).
- The chain gains its last step; `main` registers the group, the module, the provider, and adds
  Manage Roles to the union (ADR 0009: `setup.md`, the invite link, `TestBuildHost`).
- `dropnote` gains two kinds (`xp not recorded`, `xp lost at shutdown`).
- A crash costs ≤ 10 s of XP; an outage's XP waits in memory, bounded by members.
- Reward roles stay correct across restarts and pauses (the table), but a reward added later reaches
  existing members only at their next full sync (Q5).

### Slices (one or two commits each)

Every slice: unit tests for the pure parts, integration tests against Postgres for its queries, its
catalog messages and `en-XA` test from the first commit, the seam test (ADR 0014 §2) for any handler
or chain step it adds, `docs/levels.md` grown with it, CI green, a review per slice. Migrations on
`main` today: `00001`–`00022`; `00023` (`member-page`) and `00024` (`tags`) are reserved; levels
takes **`00025`–`00027`**, renumbered at merge if another branch lands first.

1. **L1 `levels-engine`** (migration `00025`): the package, settings and spec, the curve, the chain
   step, the buffer, the flush with its sequence, `Drain`, the join and leave handlers, `reconcile`,
   health, the drop notices.
   *Done*: curve tests (§3); award tests (bots, webhooks, system messages, exempt channels and roles,
   a thread under an exempt parent, a thread missing from the cache, claimed messages, the cooldown
   at `cooldown − 1 ms` and `cooldown`, `enabled` off); the seam test (no REST, no statement in
   `OnMessage`); synctest: a flush per 10 s, a failed flush kept and written once, a timed-out commit
   that landed not written twice (a fake that commits then errors), the bound refusing a new member
   and noting it, eviction; `Drain` writes the last batch and notes members when the database is
   down; a scale test of 100,000 held members measuring the map against the estimate, and 1,000
   messages a second for 10 s with no allocation for held members; join/leave and `reconcile`
   against Postgres.
   *Docs*: `docs/levels.md` (earning XP, the curve, settings, failure behaviour, what a crash loses),
   architecture.md (package row, the memory row, the chain), configuration.md (the group).
2. **L2 `levels-roles`** (migration `00026`), after L1: `level_role_syncs`, the flush's level-up rows,
   `rolesync`, the queue on route `roles`, the two sync kinds, rejoin, shadow, Manage Roles.
   *Done*: stack and replace tables (level-up from each level, two roles on one level, a removed
   lower role not re-added by a level-up and re-added by a full sync, level down); the worker skips a
   role above the bot, managed or deleted and goes on; `10007` deletes the row; a transient failure
   backs off; a paused route holds items and `Drain` keeps their rows; shadow logs and calls nothing;
   a rejoin queues a full sync only when a reward is reached; `TestBuildHost` and the permission pin.
   *Docs*: `levels.md` (*Role rewards*), `setup.md` (Manage Roles, the bot's role above the reward
   roles), architecture.md (memory row).
3. **L3 `levels-rank`**, after L1: `/rank`, `RankView`, `RankRenderer`, `EmbedRenderer`, the
   public channel limit.
   *Done*: renderer golden per locale (`en`, `en-XA`); unsaved XP shown; rank with ties; bot and
   no-row answers; ephemeral uses the interaction's locale, public the server's; the limit.
   *Docs*: `levels.md` (*Commands*).
4. **L4 `levels-leaderboard`**, after L3: `/leaderboard`, its buttons.
   *Done*: ranks across pages with a tie spanning a page boundary, *Previous* from inside a tie
   matching *Next*'s ranks, the last page, a non-invoker press refused, custom IDs ≤ 100 characters
   at the largest values, plans by shape at 250,000 rows.
   *Docs*: `levels.md`.
5. **L5 `levels-xp`** (migration `00027`), after L2: `/xp`, `xp_changes`, the mod-log post.
   *Done*: set, add, remove with clamping; `set` taking unsaved XP and restoring it on failure; a
   level change queues a full sync, none otherwise; the `xp_changes` row; refusals for non-staff and
   bots; the post in the server locale.
   *Docs*: `levels.md`.
6. **L6 `levels-dashboard`**, after L4, L5 and `member-page`: the provider, the leaderboard page,
   the Rewards page, the member panel.
   *Done*: the §11 table's routes with their permission and refusal tests, the cursor's ranks
   continuing across *Load more*, the audit summaries, Vitest for the pages in `en-XA`, the plans.
   *Docs*: `levels.md` (*Dashboard*), `dashboard.md`.
7. **L7 `levels-import`**, after L5: Amari's API verified and recorded, the CLI command.
   *Done*: against a fake Amari server: paging, `429` with `Retry-After`, the row and body caps, a
   curve mismatch refusing to write, both mappings, idempotency (a second run writes nothing), the dry
   run writing nothing, the key never in output or logs.
   *Docs*: `levels.md` (*Importing from Amari*, the cutover steps), configuration.md (the key).

L3 may run beside L2.

### Risks

- **Amari's API is unverified**: endpoint, paging, rate limits and curve. L7's first step settles
  them; if Amari exposes no levels or XP for every member, the import shrinks to what it exposes.
- **Gaming by chatting**: the cooldown caps XP at one award a minute; low-effort messages earn like
  any other, as with Amari and MEE6.
- **The buffer's estimate** is a guess until L1's scale test measures it.
- **Late rewards**: a reward added after members passed its level isn't granted until Q5 is decided.

### Open questions (Default, operator to confirm)

- **Q1. The award**: one per member per 60 s, 15–25 XP at random. Default, operator to confirm.
- **Q2. The curve**: `5L² + 50L + 100` (MEE6). Default, operator to confirm.
- **Q3. Threads inherit** their parent's no-XP status, and a thread missing from the cache earns
  nothing. Default, operator to confirm.
- **Q4. Tag-claimed messages earn XP** (ADR 0003, as the plan says). Default, operator to confirm.
- **Q5. Back-fill when a reward is added**: none; members get it at their next full sync. A later
  "Apply to members" button would queue full syncs for every member at or past the level (at
  Discord's role rate, minutes to hours). Recommended: none now. Default, operator to confirm.
- **Q6. Reward mode** default `stack`. Default, operator to confirm.
- **Q7. Hand-removed reward roles stay removed** on level-ups, re-added by a full sync (rejoin,
  `/xp`). Default, operator to confirm.
- **Q8. Re-apply on rejoin**: yes. Default, operator to confirm.
- **Q9. Answers ephemeral by default**, `public` option, one public answer per channel per 30 s.
  Default, operator to confirm.
- **Q10. The leaderboard lists members in the server only**; XP kept on leave and back on rejoin.
  Default, operator to confirm.
- **Q11. `/xp` for all staff** (the staff rule, no extra permission), each edit in `xp_changes` and
  the mod log. Default, operator to confirm.
- **Q12. Levels off by default** (`enabled` false) for a new server. Default, operator to confirm.
- **Q13. No level-up announcements** in this ADR (Amari's "you reached level N"); a later amendment
  with a channel setting, off by default. Default, operator to confirm.
- **Q14. Amari mapping**: preserve levels (E2), so members keep their level and reward roles match;
  raw XP as `--map raw`. Recommended: E2. Default, operator to confirm.
- **Q15. Shadow mode posts nothing** to the mod log for skipped role changes (logged and counted
  instead). Default, operator to confirm.

## Amendments
