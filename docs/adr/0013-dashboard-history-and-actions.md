# 0013. Dashboard history and actions

- Status: Accepted (2026-12-12)
- Date: 2026-12-12
- Deciders: the maintainer

## Context

The maintainer (2026-12-12): "the dashboard lets you configure it - it should probably also let you
interact with it. reading through log history, etc." Decisions from him the same day:

- **Deleted and edited messages are visible to every staff member**, as a first-class screen that
  reads like a Discord chat history: search by member, channel, text, date and kind, edits shown as
  before and after with the change highlighted, the author's name and avatar, attachments, a jump
  link.
- **A per-member history page**: joins and leaves with dates, how a member left (leave, kick, ban)
  with the case, their cases, scheduled actions, deleted and edited messages and hits; for people
  who have left too, found by ID or last-known name. Discord's Members page stays the place for
  browsing current members.
- **Don't duplicate Discord**: no screens for what Discord shows natively (Option I).
- **Actions need the Discord permission as well as the staff list**, on commands and the dashboard
  alike, "only if it's easy to check" (it is: §11).
- **Keep copies of attachments** in logged channels, fetched when the message arrives (Discord's
  files go soon after a delete), within a per-file cap and a disk budget (§16).
- **Admins can void a case**: it stays on record, stops counting as a strike, and can be un-voided
  (§17).
- **Scale**: one server of about 50,000 members; assume 100,000+ messages a day and thousands of
  edits and deletes a day. The bot runs in 512 MB and Postgres on a mini PC.

Today the dashboard has the overview (ADR 0006) and the settings pages (D2). Everything else the bot
records is readable only through Discord (`/case`, `/history`, the log channels), the CLI
(`kei-kun settings history`) or `psql`.

### What is recorded

| Table | Owner | Built | Holds | Read today |
|---|---|---|---|---|
| `cases`, `case_counters` | `cases` | yes | every case: action, target, moderator, reason, source, created, expiry, mod-log post, last reason edit, DM fate, `active`, `extra` | `/case`, `/history` (one member, `OFFSET` pages of 10) |
| `scheduled_actions` | `scheduler` | table only | pending `unban`/`unlock` rows | nothing; the package and `/tempban` are plan slice 3 |
| `guild_settings_audit` | `settings` | yes | every revision of each group's document, actor, `via` | CLI `settings history`; ADR 0006 §8's `GET …/history` not built |
| `dashboard_audit` | `dashboard` | yes | every dashboard change, sign-in, sign-out, refusal | nothing ("reading them is a later page", ADR 0006 §4) |
| `honeypot_hits` | `antispam` | yes | every honeypot message acted on: member, channel, content, attachments, action, shadow, error, case | nothing |
| `message_cache` | `modlog` | yes | every message sent in a logged channel, for the delete and edit logs | the delete/edit log posts only |
| `binding_log` | `binding` | yes | every bind, adoption, unbind | nothing |
| (none) | `modlog` | posts only | joins, leaves, nickname changes: posted to the members and member-update log channels, stored nowhere | the log channels |
| `xp`, `level_roles` | `levels` | table only | XP per member, roles per level | nothing |
| `tags`, `tag_names`, `autoresponses`, `stickies` | `tags`, `autoresp`, `sticky` | table only | content | nothing |
| `extrepo_*` | `extrepos` | yes | feeds, packages, the announcement outbox | its settings page |

### Facts from the code that shape this

- **Cases are never removed.** No command deletes one (`docs/cases.md`: "cases are never removed");
  `/reason` is the only edit. `active` is never set false today. Case numbers are unique per guild.
- **The member actions live inside interaction handlers.** `mod.runMember` takes the
  `*handler.CommandEvent` and does the staff rule, the target's refusals (which read the
  interaction's resolved member), the reason check, the bot's permission, the deferral, the DM, the
  Discord call, the case, the post and the answer in one flow. All refusals are checked before the
  deferral, inside Discord's 3 s. A dashboard can't call it. The refusal texts are English constants
  in `mod/messages.go`, waiting to move to message IDs.
- **`message_cache` is a cache, not a log.** `onCreate` upserts one row per message (per-channel
  shards, one statement each). `onEdit` reads the row (`CachedMessage`) and upserts the new one: two
  statements, no transaction. `onDelete` and `onBulkDelete` *take* rows (`DELETE … RETURNING`, one
  statement). So after a delete or edit the only record of the old text is the log channel's post.
  The cache keeps the author's username but no display name or avatar. Attachment URLs are Discord
  CDN links signed to expire (the `ex` parameter); the files aren't kept. The hourly `purge` job
  deletes rows older than `message_cache_ttl` (7 days) in one `DELETE`.
- **When an edit or delete is logged** (`docs/logging.md`, `modlog.go`): the channel is *logged*
  (not one of the log channels, not in `modlog.ignored_channels`; `messageLogged` compares the
  event's channel ID only, so a thread under an ignored channel is logged today), and the author passes the
  *author rule* (not a bot or webhook, not the bot itself; for a delete the author is known only
  when cached, so an uncached delete passes). An edit is logged when the cached text differs (since
  `attachments` also when a file was taken off, see the amendments), or,
  uncached, when Discord's edit time is within a minute (`freshEdit`). Whether a log channel is set
  decides only whether a post goes out. Bulk deletes follow the channel rule; their transcript lists
  every author, bots included.
- **ADR 0006 §2 already decides how a section plugs in**: a `webapi.Provider` with endpoints under
  `/api/m/<name>/` and pages under `/m/<name>/`, which "a module with pages implements beside its
  `core` capabilities"; `main` lists providers; the dashboard never imports a feature. Data is read
  and written "through the package that owns the data", with the viewer as author. The settings
  section's `nav` slot (amendment `d2b-settings-ui`) lists sub-pages under a section's entry.
- **The access check reads the viewer's member and the guild** through REST on every recheck (ADR
  0006 §7): at most 5 minutes old for reads, 30 s for changes. The session keeps the admin flag,
  name and avatar from it, not the roles or permissions.
- **Permissions are at hand on both surfaces**: an interaction's member carries the permissions
  Discord resolved for it; for anyone else disgo's `caches.MemberPermissions` computes them from the
  cached member, its roles and `@everyone` (the member actions' permissions are server-wide, which
  channel overwrites don't change). `core.BotCanAct` already does this for the bot.
- **Strikes** (ADR 0008 §7) are `cases.CountRecent` over `source = 'antispam'` cases in the window;
  "pardons are deferred … until then a strike can't be voided".
- **Joins and leaves are posted, not stored.** `modlog`'s `onJoin`, `onLeave` and `onMemberUpdate`
  (keyed by user, so in order per member) build embeds from the event and enqueue them; nothing is
  written, and nothing at all happens beyond the post. `GUILD_MEMBER_ADD` carries the member's
  `joined_at`, `pending` and `flags` (`DID_REJOIN`, `BYPASSES_VERIFICATION`, onboarding), not the
  invite or join method; `GUILD_MEMBER_REMOVE` carries only the user, not whether it was a leave,
  kick or ban. Kicks and bans arrive separately as audit log entries (`onAudit`, unordered), the
  bot's own included.
- **Members are cached**: intents include Guild Members and `cache.FlagMembers` with chunking for the
  bound server, so all ~50,000 members are in memory already (an existing cost).

### Sizing (the maintainer's numbers, rounded up)

| | Per day | Row (with indexes) | At retention |
|---|---|---|---|
| `message_cache` writes | 100,000–150,000 messages (avg 1.2–1.7/s, bursts of 50–100/s) | ~280 B (text averages ~70 B; IDs, times, name, avatar, `'[]'` attachments; two b-trees) | 7 days: 0.7–1.05 M rows, **0.2–0.3 GB** |
| `message_log` (§6) | ~8,000 (5,000 edits, 3,000 deletes) plus bulk deletes in raids | ~0.6 KB (two texts on an edit; six b-trees, no text index) | 30 days: ~240,000 rows, **~0.15 GB**; 90 days: ~0.45 GB |
| cases | 50–300 | ~0.5 KB (seven b-trees, a trigram GIN on the reason) | 100,000 a year, ~50 MB |
| `member_events` (§7) | ~650 at 50,000 members with normal churn (300 joins, 250 leaves, 100 name changes; raids add joins) | ~250 B (names, IDs, flags; four b-trees, a trigram GIN on names) | 240,000 rows a year, **~60 MB a year**; 3 years ~180 MB |
| attachment copies (§16) | ~6,000 files (5% of 100,000 messages carry files, ~1.2 each), ~0.7 MB average under the 8 MB cap: **~4 GB** | file on the volume, ~150 B row | all kept while cached (7 days) would be ~28 GB; the **20 GB default budget** holds ~5 days, and deleted or edited messages' copies (~3–5% of files, ~0.2 GB a day) are kept first: ~6 GB at 30 days |
| `honeypot_hits`, `dashboard_audit`, `guild_settings_audit`, `binding_log` | tens to hundreds | small | under 50 MB a year together |

### Measured: text search without an index

A seeded `message_log` of 240,000 rows (30 days at 8,000 a day, texts of 4 to 53 words with CJK
mixed in), Postgres 17.12 from compose, `shared_buffers` 128 MB, on a Ryzen 7 5800XT. The date
bound becomes an `id` bound through the `at` index (under 1 ms), then the primary key is scanned
backwards with `ILIKE` as a filter:

| Query | Rows scanned | Time |
|---|---|---|
| 7 days, a term that matches nothing (worst case) | 56,000 | 73 ms |
| 7 days, a common term (stops at 50 hits) | 60 | under 1 ms |
| 7 days, one CJK character | 59 | under 1 ms |
| 30 days, a term that matches nothing | 240,000 | 307 ms |

A mini PC is assumed three to four times slower: about 0.3 s for 7 days, about 1.2 s for 30 days,
inside the 2 s statement timeout (§3). So `message_log` needs no text index as long as a text search
is bounded to 31 days (§6, D4).

## Options

**A. Where the history endpoints live**

1. **The dashboard reads the tables.** Breaks `TestTableOwners` and the layer rule; every new screen
   edits `internal/dashboard`.
2. **A new `core.Historian` capability** returning generic rows (columns, cells) that one generic
   page renders, like the settings form. Every history is a different shape (a chat log, a case
   with actions, a diff of revisions); a generic table renders none of them well and the contract
   grows a column-type DSL.
3. **Each owning package implements `webapi.Provider`** (ADR 0006 §2) with typed endpoints and typed
   pages; shared conventions (cursors, bounded reads, names, member search, rate limits) go into
   `webapi`, `db`, a small `people` package and the dashboard once. No new capability.

**B. How a dashboard action reaches Discord**

1. **The provider does it itself.** A second implementation of each action.
2. **One core per action, in the module, with no interaction in it**, in two steps: *prepare* (every
   refusal, cache reads only, fast) returns a prepared action or a refusal; *run* does the Discord
   call, the case and the post. The command prepares, answers a refusal or defers, then runs; the
   provider prepares and runs in one request.
3. **A one-step core.** The command could no longer refuse before deferring (the refusal would be
   an edit of a deferred answer, not an ephemeral reply) and couldn't keep its 3 s guarantee.
4. **Synthesise an interaction.** Fakes Discord's payload; the answer has nowhere to go.

**C. Where deleted and edited messages are kept**

1. **Read `message_cache` as it is.** It has no deleted messages and no old text.
2. **Stop taking rows on delete; mark them.** The cache's 7-day TTL would bound the view; the
   cache's purge, its `CachedMessage` lookups and the bulk-delete path all change meaning; every
   message (not just the logged events) becomes searchable text for staff.
3. **An append-only `message_log`**, one row per logged delete or edit, written by the statement
   that already reads or takes the cache row, under the logging rules, with its own retention. The
   cache stays a cache.

**D. Text search**

1. **`ILIKE` on a bounded scan**: fine where the rows are bounded by a date range (measured above);
   unbounded on tables that only grow.
2. **Full-text search** (`tsvector`, GIN): word-based with a text-search configuration per language.
   The server is generic and multilingual; `simple` gives whole words only (no "spam" in "spammer",
   nothing for CJK without spaces).
3. **`pg_trgm` GIN** for `ILIKE '%…%'`: substring match, needs the `pg_trgm` extension (in the
   official image's contrib, trusted since Postgres 13: the database owner can create it). Three
   characters or more to use the index. Which characters count as word characters (so get
   trigrams) and how `ILIKE` folds case follow the database's `LC_CTYPE`: the compose image's
   `en_US.utf8` handles every script; a `C`-locale database folds ASCII only and gives non-ASCII
   letters no trigrams.
4. **Per table**: D1 for `message_log` (bounded by date, measured), D3 for case reasons and
   last-known names (tables that only grow, searched without a date).

**E. Pruning**

1. **One `DELETE … WHERE at < cutoff`** (today's `purge`): after downtime, one statement deleting
   hundreds of thousands of rows, a long transaction and a WAL burst.
2. **Batched deletes** by primary key, each batch its own short transaction.
3. **Time partitions** dropped whole. Cheapest delete, but the partition key joins every unique
   key, partitions have to be created ahead (a job or goose migration per period), and every query
   plans across them. Worth it at tens of millions of rows; this is under one million.

**F. Pagination**: `OFFSET` (cost grows with the page number) or **keyset** on an indexed key.

**G. Taking a case back**: delete (breaks numbering, the strike count, the mod-log trail); a
**void** mark (kept, excluded from strikes, post edited, reversible); or neither (as today). The
maintainer chose void (§17).

**H. Names of people**: store names on every row (stale, wrong after renames, not on cases), or
**resolve at read time** from the member cache, the row's stored name where it has one, then
Discord.

**I. What Discord already shows.** Server Settings → Members lists *current* members with join date,
account age, join method and invite, roles, search and filters; the audit log has bans, kicks,
timeouts, role and channel changes, and moderators' deletes of others' messages (without content).
Discord doesn't show leaves, anything about people who have left, the content of deletes and
edits, self-deletes, the bot's cases and reasons, scheduled actions, honeypot hits or settings
history.

1. **Mirror it**: a member browser, a join log and an audit-log view. A staler copy of Discord's own
   screens, more tables and writes, nothing staff can't already search there.
2. **Nothing per member**: staff piece a member's story together from Discord's screens and ours.
3. **A member history page**: one page per person, members and people who left alike, built from
   what Discord lacks (joins and leaves over time, how they left, names they used, the bot's cases,
   deleted and edited messages, hits) and linking to Discord for the rest. No browsing list.

**J. Where attachment copies live**

1. **In Postgres** (`bytea`): one store and transactional, but gigabytes of blobs bloat the
   database, its vacuum and the nightly backup, and every read goes through the pool.
2. **Content-addressed files on a volume** (`<dir>/ab/<sha256>`), a row per attachment in Postgres:
   identical files (a spam wave's image) stored once, written atomically (temp file, rename),
   served with `http.ServeContent` (ranges for video), kept out of the database backup.
3. **None**: deleted images can't be shown once Discord drops them.

**Do nothing**: staff keep reading history one member at a time in Discord, and the deleted-message
view the maintainer asked for has no data behind it.

## Decision

A3, B2, C3, D4, E2, F keyset, G void, H resolve at read time, I3, J2.

### Product decisions

The maintainer's answers (2026-12-12), and the one still open. A pending line is the recommended
answer, in force until he decides; flipping it changes only the places it names.

- **P1. Required Discord permission for actions: decided, both surfaces.** An action needs the
  staff list **and** the permission a person needs to do it by hand (Moderate Members to lift a
  timeout, Ban Members to unban), checked at the moment of the action: the command from the
  interaction's resolved permissions, the dashboard from the member cache (§4, §11). No stored
  permissions.
- **P2. Command picker visibility: decided, hidden** (operator, 2026-12-13). `/timeout`,
  `/untimeout`, `/kick`, `/ban`, `/softban`, `/unban` set `default_member_permissions` to their
  required permission, so Discord's picker shows them only to members who have it (server admins
  can widen it under Integrations); `/case`, `/history`, `/reason`, `/note`, `/warn` stay as they
  are. P1's check still refuses whoever lacks the permission. Its own slice (23), after 9.
- **P3. Attachment copies: decided, yes** (§16).
- **P4. Voiding cases: decided, Admins may void and un-void** (§17).

### 1. Scope

| Screen | Path | Provider | Phase |
|---|---|---|---|
| Cases: list and search | `/m/mod/cases` | `mod` | 1 |
| Case detail | `/m/mod/cases/<n>` | `mod` | 1 |
| Deleted and edited messages (recording) | (none) | `modlog` | 1, so the log accrues from the first deployment |
| Member history (recording) | (none) | `modlog` | 1, likewise |
| Attachment copies (recording) | (none) | `modlog` | 1, likewise |
| Attachment previews and downloads | Messages, member page | `modlog` | 2 |
| Void and un-void a case | `/m/mod/cases/<n>` | `mod` | 2 |
| Reason edit | `/m/mod/cases/<n>` | `mod` | 2 |
| Active: timeouts now, lift | `/m/mod/active` | `mod` | 2 |
| Member actions: warn, note, timeout, kick, ban, softban, unban | `/members/<id>`, `/m/mod/cases/<n>` | `mod` | 2 (slices 24a–24c) |
| Messages: deleted and edited | `/m/modlog/messages` | `modlog` | 2 |
| Member page | `/members/<id>` | shell, with panels from each section | 2 |
| Audit: dashboard, settings, binding | `/audit` | `dashboard`, `settingsapi` | 3 |
| Honeypot hits | `/m/antispam/hits` | `antispam` | 3 |
| Active: scheduled unbans | `/m/mod/active` | `mod` | with the scheduler (plan slice 3) |
| Leaderboard | `/m/levels` | `levels` | with levels (plan slices 10–11) |
| Tags, auto responses, stickies | their sections | `tags`, `autoresp`, `sticky` | with those modules |

Out of scope, because Discord shows it natively (I3): a browser of current members (Server Settings →
Members: join method, invite, roles, filters), a mirror of the audit log, and the ban list (Server
Settings → Bans). The member page is history, not a member browser: it opens from a search or a
name, never as a list of the server. A case page may later show Discord audit-log context for its
action (the entry's actor and reason, read on demand); Discord has no link to an audit-log entry, so
until then there is none.

Opening actions from the dashboard is in (slices 24a–24c, [ADR 0019](0019-dashboard-first.md)). Out
of scope: deleting cases (voiding is in, §17), the extension outbox, and any export of this ADR's
records (tags export is ADR 0016's).

### 2. Sections and their owners

The `Provider.Name` comment ("a module's `Name()`") holds: each section is named after the module
that provides it, and lists its pages through the `nav` slot.

| Section | Title | `nav` entries | Data through |
|---|---|---|---|
| `mod` | Moderation | Cases, Active | `cases.Service` (gains `Search`), `mod`'s action cores (§11), later the scheduler's consumer interface |
| `modlog` | Messages | (none) | its own `message_log` (§6) and `member_events` (§7) |
| `antispam` | Anti-spam | Hits | its own `honeypot_hits` |
| `settings` (`settingsapi`) | Settings | groups (as now) | `settings.Group.History` (ADR 0006 §8) |

The dashboard's own routes (not a section) serve the audit page and the member search (§3). What
they need from features reaches them through consumer interfaces in `Deps`, satisfied in `main`:
`BindingLog` (`binding.Store`) and `Departed` (`modlog`'s store, last-known names of people who
left, §7). The dashboard imports no feature, as today.

A module replaced by `settings.Unavailable` isn't listed (ADR 0006 §2), so its pages and member
panels are absent while it is down; the data stays. Its recording stops with it.

### 3. Shared conventions

**Lists** (`webapi`):

```go
// Page is one page of a list, newest first unless the
// endpoint says otherwise. Next is the cursor of the
// following page, "" on the last.
type Page[T any] struct {
	Items []T    `json:"items"`
	Next  string `json:"next"`
}

// Cursor encodes a position (the last row's sort key) as
// base64url JSON; DecodeCursor refuses anything else
// with 400 bad_cursor. A cursor is a position only: every
// filter is applied again, so an edited one shows another
// page of the same rows, never more.
func Cursor(key any) string
func DecodeCursor(s string, key any) error

// Limit reads ?limit=: default 50, 1 to 100, else 400.
func Limit(r *http.Request) (int, error)

// ErrTooBroad is 422 too_broad, "Too broad. Narrow the
// search.": what a statement timeout in db.Read becomes.
var ErrTooBroad *Error
```

- **Keyset only.** Every list orders by a unique indexed key (a case number, an identity column, or
  a time with the identity as tie-break) and continues with `WHERE key < $cursor`. No `OFFSET` in
  any dashboard query; no totals but those an index answers cheaply. The SPA shows **Load more**,
  not page numbers.
- **Filters are query parameters on `GET`** (a filter changes nothing, ADR 0006 §11), repeated for
  sets (`action=ban&action=kick`), times as RFC 3339 `from` (inclusive) and `to` (exclusive), text as
  `q`: trimmed, 1 to 100 characters, `%`, `_` and `\` escaped before `ILIKE`. Each list states what
  a short `q` needs (§5, §6, member search). An unknown parameter is `400` `bad_request`.
- **Bounded reads** (`db`): `db.Read(ctx, pool, fn)` runs `fn` in a `READ ONLY` transaction with
  `SET LOCAL statement_timeout = '2s'`. Every history query runs inside it. A statement timeout
  (SQLSTATE `57014` while the request's context is still live) becomes `ErrTooBroad`, logged at
  info. `too_broad` is its own code, apart from the request deadline's `503` `timeout`.
- **Guild-keyed**: every query filters by the bound server (the `guild-reads` rule of ADR 0012).
- **Reads aren't audited** (ADR 0006 §4: only changes are), message content and attachment
  downloads included. Accepted:
  reading history is staff's job, and an audit row per page view would outgrow everything it
  records (Risks).

**People** (`internal/people`, a new shared package, built in `main` and given to the providers and
the dashboard):

```go
// Person is how the dashboard names a user.
type Person struct {
	ID     snowflake.ID `json:"id"`
	Name   string       `json:"name"`   // nickname, global name, username; "" if unknown
	Avatar string       `json:"avatar"` // CDN path; "" for the default
	Left   bool         `json:"left"`   // not in the member cache
}

// Resolve names ids: the member cache first, then hints
// (a name a row recorded), then the cache of earlier
// lookups, then GET /users/{id} for what is left.
func (r *Resolver) Resolve(ctx context.Context, ids []snowflake.ID, hints map[snowflake.ID]Person) map[snowflake.ID]Person
```

- **Bounds on Discord lookups**: at most 10 a call, at most 2 in flight across all calls (a
  semaphore), one in flight per ID (singleflight), and a 1 s budget per call; what is still unknown
  comes back with `Name` "" and the SPA shows the ID.
- **Cache**: an LRU of 5,000 users, found ones for an hour, Unknown User (`10013`) for an hour as a
  negative entry, other failures for a minute. About 1 MB.

List responses carry IDs on rows and one `people` map for the page, so a page of 50 cases names its
targets and moderators in one pass.

**Member search** (dashboard route `GET /api/members?q=`, all staff): never a full list; 50,000
members never reach the browser. At most 25 results, each a `Person`, in this order:

- **an ID**: a snowflake in `q` matches that person directly (cache, `Departed`, `people`, or a bare
  ID), so anyone a case names can be opened;
- **in the server**: the member cache scanned in Go (case-insensitive prefix matches first, then
  substring, over username, global name and nickname; about 50,000 comparisons, a few
  milliseconds; any `q` length);
- **left**: `Departed.Search(ctx, q, limit)` over last-known names (§7) when `q` has three or more
  characters (the trigram index's minimum), people in the cache dropped.

Every member filter (cases, messages, hits) and the header's member search use it. The Messages
page's channel filter lists every logged channel (`GET /api/m/modlog/channels`: the guild's text,
announcement and forum channels from the cache, minus log and ignored channels), since every staff
member sees every logged channel (§4).

**Rate limits** (dashboard middleware, per signed-in user, in memory on the injected clock): 240
reads (`GET`, `HEAD`, `Query`) and 30 changes a minute, fixed one-minute windows; over either,
`429` `rate_limited` with `Retry-After`. At most 1,024 users are counted per window; past that,
further users share one overflow counter with the same limits until the window ends (staff lists
are far smaller, so only an abuse pattern reaches it). Sign-in and the public routes keep their own
limits (ADR 0006 amendments).

**Audit of changes**: every change is a `Post`, `Patch` or `Delete`, so it gets its
`dashboard_audit` row (ADR 0006 §4); each handler sets the summary (`case 42: reason`, `case 51:
untimeout <id>`). Where the data has its own trail it records the viewer too: a reason edit sets
`reason_edited_by`, a dashboard action's case has the viewer as moderator and `source =
'dashboard'` (§11), and its mod-log post is the command's.

### 4. Permissions

One staff list (ADR 0006 §7): every page is for staff. On top of that:

| What | Who |
|---|---|
| Cases, active timeouts, honeypot hits and their content, settings history, dashboard audit, member pages | all staff |
| Deleted and edited messages of every logged channel | all staff (the maintainer, 2026-12-12) |
| Binding log | Admin (owner or Administrator) |
| Edit a case reason | all staff (as `/reason`) |
| Lift a timeout | staff with **Moderate Members** (P1) |
| Unban (scheduled unbans, later) | staff with **Ban Members** (P1) |
| Void and un-void a case | Admin (§17) |
| Attachment copies (view, download) | all staff, as the messages they belong to |

- **No narrowing by channel.** Every staff member sees the log of every logged channel, private
  channels included. The control is what gets logged: `modlog.ignored_channels` (admin-only) keeps a
  channel out of the cache, the log channel and the dashboard alike. This is wider than a log
  channel restricted to some of the staff (Risks).
- **Required permissions for actions** (P1) follow ADR 0009's pattern: each action declares the
  server permission a person needs to do it by hand in Discord, as a constant in its package,
  pinned by a test, and checked **at the moment of the action**, never from a stored value:
  - *commands*: the interaction member's `Permissions`, which Discord resolves for the interaction;
  - *dashboard*: the viewer's member from the gateway's member cache and
    `caches.MemberPermissions` (its roles, `@everyone`, all bits for the owner and Administrators).
    The member actions' permissions are server-wide, so channel overwrites don't enter. A viewer the
    cache doesn't hold is `503` `member_unknown` (the staff check by REST let them in, but nothing
    is acted on without the cached member; chunking fills the cache at start).
  Lacking it is `403` `missing_permission` naming it ("Missing: Moderate Members"). The SPA hides
  the button using the `actions` a case or active entry lists for the viewer, computed the same way
  when the page loads; the server checks again at the action. No session column, no migration.
- **Message content is sensitive.** It (and its attachment copies) is shown only on the Messages
  page, the member page's messages panel, the Hits page and the member page's hits panel; never in list summaries of other sections, audit summaries or
  logs. Kept for `message_log_ttl` (§6), a honeypot hit's without end; not exported, not copied anywhere else.

### 5. Cases

**`cases.Service.Search`**:

```go
type Filter struct {
	Targets    []snowflake.ID // member
	Moderators []snowflake.ID
	Actions    []string
	Sources    []string
	Active     bool       // timeouts whose expires_at is still ahead
	Voided     *bool      // nil: all; §17
	From, To   *time.Time
	Text       string     // reason contains, 1–100 characters
	Before     int        // cursor: case number; 0 for the newest
	Limit      int
}
func (s *Service) Search(ctx context.Context, q db.DBTX, guildID snowflake.ID, f Filter) ([]Case, error)
```

- Ordered by `number DESC` (unique per guild, so no ties), continuing below `Before`.
- **Dates become number bounds first**: two index lookups on a new `(guild_id, created_at)` index
  find the first number created at or after `From` and the last before `To`; the scan then stays on
  the number order. (Numbers follow creation time; two transactions committing out of order can
  swap neighbours by milliseconds, which a date filter can't see.)
- **Text**: three or more characters use the trigram index on `reason`; one or two (a short CJK
  word) are allowed only with a member filter or a date range of at most 90 days, else `400`
  `query_short`.
- **Active**: `action = 'timeout' AND expires_at > now()`, on the action index.
- **Indexes** (migration `NNNNN_cases_search.sql`, owner `cases`; numbers are assigned at merge):
  `(guild_id, moderator_id, number DESC)`, `(guild_id, action, number DESC)`, `(guild_id,
  created_at)`, and `USING gin (reason public.gin_trgm_ops)`; with the existing `(guild_id, number)`
  unique and `(guild_id, target_id, number DESC)`. The migration first runs `CREATE EXTENSION IF
  NOT EXISTS pg_trgm WITH SCHEMA public` (below) and widens the `source` `CHECK` (§11).
- `/history` keeps its `OFFSET` pages (one member, a handful of rows); not changed here.

**`pg_trgm`** (D3), for every migration that builds a trigram index:

- the migration ensures the extension itself (`CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA
  public`), so migrations can merge in any order; the opclass is always written
  `public.gin_trgm_ops`, so it resolves under any `search_path` (each database test runs in its own
  schema);
- no `Down` drops the extension (another owner's index may use it);
- `testdb` creates it once per test database before any schema is made;
- `operations.md` names it and the `LC_CTYPE` caveat (D3); a test in `db` checks the database's
  `LC_CTYPE` is a UTF-8 locale and fails with that explanation if not.

**Endpoints** (section `mod`):

| Route | Access | What |
|---|---|---|
| `GET /api/m/mod/cases` | staff | `Page[CaseRow]` and `people`. Filters: `member`, `moderator`, `action`, `source`, `active`, `voided`, `from`, `to`, `q`, `before`, `limit`. |
| `GET /api/m/mod/cases/{n}` | staff | The case in full: every column but `log_extra`'s raw JSON, the post's jump link, DM fate, last reason edit (who, when), and `actions`: what this viewer may do with it now (`reason`, `untimeout`, `void`, `unvoid`). `404` without one. |
| `PATCH /api/m/mod/cases/{n}/reason` | staff | `{reason}`; §11. `200` with the case. |
| `POST /api/m/mod/cases/{n}/untimeout` | Moderate Members (P1) | `{reason?}`; §11. |

`CaseRow` is number, action, target, moderator, source, created, expiry, reason (first 200
characters, one line), DM fate, voided. A case's page links to the member page, the member's other cases
(the list filtered by `member`), their deleted and edited messages, and the honeypot hit that opened
it (`GET /api/m/antispam/hits?case=<number>`, §12).

### 6. Deleted and edited messages

**Table** (migration `NNNNN_message_log.sql`, owner `modlog`):

```sql
-- One row per edit or delete that passes the logging rules, kept for message_log_ttl.
CREATE TABLE message_log (
    id            BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id      BIGINT      NOT NULL,
    kind          TEXT        NOT NULL CHECK (kind IN ('deleted', 'edited')),
    message_id    BIGINT      NOT NULL,
    channel_id    BIGINT      NOT NULL,
    parent_id     BIGINT,               -- the thread's or forum post's parent channel; NULL otherwise
    author_id     BIGINT,               -- NULL: a delete of a message not cached
    author_name   TEXT        NOT NULL DEFAULT '',
    author_avatar TEXT,                 -- CDN path of the avatar at the time; NULL: the default
    cached        BOOLEAN     NOT NULL, -- false: the old text is unknown
    bulk          BOOLEAN     NOT NULL DEFAULT false,
    content       TEXT        NOT NULL DEFAULT '', -- deleted: the last text; edited: before
    after         TEXT,                 -- edited: after; NULL for deleted
    attachments   JSONB       NOT NULL DEFAULT '[]'::jsonb, -- as content
    after_attachments JSONB,            -- edited only
    sent_at       TIMESTAMPTZ NOT NULL, -- from the message ID
    at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK ((kind = 'edited') = (after IS NOT NULL)),
    CHECK ((kind = 'edited') = (after_attachments IS NOT NULL))
);
CREATE INDEX message_log_guild_idx   ON message_log (guild_id, id DESC);
CREATE INDEX message_log_author_idx  ON message_log (guild_id, author_id, id DESC);
CREATE INDEX message_log_channel_idx ON message_log (guild_id, (coalesce(parent_id, channel_id)), id DESC);
CREATE INDEX message_log_at_idx      ON message_log (at);
CREATE INDEX message_log_message_idx ON message_log (message_id);
```

No text index (D4, the measurement in Context). `message_log_at_idx` is not redundant with the
primary key: it turns a date (a filter's `from`/`to`, the purge's cutoff) into an `id` bound with
one index lookup; every scan then runs on `id`.

The same migration adds to `message_cache` `author_name TEXT NOT NULL DEFAULT ''` (display name at
send: nickname, global name, username), `author_avatar TEXT` (the member's guild avatar, else the
user's, as a CDN path without host or extension, `guilds/{guild}/users/{user}/avatars/{hash}` or
`avatars/{user}/{hash}`: a bare hash can't tell the two apart) and `parent_id BIGINT` (from the
channel cache at write time: a thread's parent); `onCreate` and `onEdit` fill them, so a delete
carries them. It also drops `message_cache_created_idx`: the purge goes by `message_id` (below), so
nothing reads `created_at` through an index.

**The recording rule** is the logging rule of Context, stated once in `modlog` and used by both the
post and the row, with one fix: a **logged channel** is judged on `coalesce(parent, channel)` (the
thread's parent from the channel cache; a thread whose channel isn't in the cache is **not
recorded**, failing closed, and posted as today), so a thread or forum post under an ignored or log channel
is neither posted nor recorded. **This changes the log channel's behaviour too**: threads of
ignored channels stop being posted (a test pins it; `logging.md` says so). Then the **author
rule**, and for an edit a changed text (or,
uncached, a fresh edit). It doesn't depend on whether a log channel is set: with the messages log
channel unset nothing is posted, but rows are still written. Bulk deletes follow the same author rule
(cached bot, webhook and own messages get no row; the transcript post keeps listing them), so a
message's row never depends on how it was deleted. Uncached messages in a bulk delete get rows, as an
uncached single delete does.

**Writes: one statement each**, replacing today's statements, so no new transaction and no extra round
trip. Per-channel shards order a message's events, so nothing races inside one message.

- **Delete** (replaces `TakeMessage`), `$log` the channel rule from Go, `$self` the bot's ID:

  ```sql
  WITH gone AS (DELETE FROM message_cache WHERE message_id = $1 RETURNING *),
  logged AS (
      INSERT INTO message_log (guild_id, kind, message_id, channel_id, parent_id, author_id,
                               author_name, author_avatar, cached, content, attachments, sent_at)
      SELECT guild_id, 'deleted', message_id, channel_id, parent_id, author_id, author_name,
             author_avatar, true, content, attachments, created_at
      FROM gone WHERE $log AND NOT author_bot AND author_id <> $self
      UNION ALL
      SELECT $2, 'deleted', $1, $3, $4, NULL, '', NULL, false, '', '[]', $5
      WHERE $log AND NOT EXISTS (SELECT 1 FROM gone))
  SELECT * FROM gone;
  ```

- **Bulk delete** (replaces `TakeMessages`): the same shape over `message_id = ANY($ids)`, the
  uncached part as `SELECT … FROM unnest($ids) AS id WHERE id NOT IN (SELECT message_id FROM gone)`,
  every row `bulk = true`. One statement however many messages.
- **Edit** (replaces `CachedMessage` + `UpsertMessage`), `$log` the channel and author rules from Go
  (the author is on the event), `$fresh` the uncached-edit rule:

  ```sql
  WITH old AS (SELECT * FROM message_cache WHERE message_id = $1),
  up AS (INSERT INTO message_cache (…) VALUES (…) ON CONFLICT (message_id) DO UPDATE SET …),
  logged AS (
      INSERT INTO message_log (…, kind, cached, content, attachments, after, after_attachments, …)
      SELECT …, 'edited', true, old.content, old.attachments, $content, $attachments, … FROM old
      WHERE $log AND old.content <> $content
      UNION ALL
      SELECT …, 'edited', false, '', '[]', $content, $attachments, …
      WHERE $log AND $fresh AND NOT EXISTS (SELECT 1 FROM old))
  SELECT * FROM old;
  ```

  The `old` CTE reads the snapshot before the upsert, as the separate read did. Every logged edit is a
  row, so a message edited three times has three, and the first row's `content` is the original
  text: the full edit history, though the cache keeps only the last version.
- The Go side still decides the post from the returned old row, as today. A failed statement fails
  the handler as a failed cache write does today (logged, counted); the post goes out with what the
  event alone gives, as an uncached one.

The gateway path stays one statement per message for the 100,000+ messages a day (§15.5); edits and
deletes stay one statement each, now writing their row too. No batching is needed at 50–100 messages
a second; if `modlog`'s queue drops under a raid it already shows Degraded (ADR 0003).

**Retention**: `modlog.message_log_ttl`, a duration, default 30 days, 1 to 90 days, **admin-only**
(as `modlog.ignored_channels`: it decides how long logged content is kept). About 0.15 GB at 30 days,
0.45 GB at 90 (Context).

**Pruning** (E2): `modlog`'s `purge` job runs hourly as now. For each table it finds the cutoff `id`
once (`SELECT id FROM message_log WHERE at >= $cutoff ORDER BY at, id LIMIT 1`, on the `at` index), then
deletes below it by primary key in batches:

```sql
DELETE FROM message_log WHERE id = ANY(ARRAY(
    SELECT id FROM message_log WHERE id < $1 ORDER BY id LIMIT 5000))
```

(`= ANY(ARRAY(…))`, not `IN (…)`: once many rows are past the cutoff, `IN` plans as a hash semi join
over a sequential scan of the whole table; the array keeps the delete to primary key lookups.)

each batch its own transaction, a pause between batches (100 ms, injected so tests don't wait),
until a batch deletes fewer than 5,000 rows or the job's context ends. `message_cache`'s purge moves
to the same loop (by `message_id`, a snowflake, so the cutoff is a snowflake of the cutoff time and
needs no lookup, and `message_cache_created_idx` goes), so the backlog after a day of downtime
(150,000 rows) is 30 short transactions instead of one long one. Partitions (E3) are left for a volume ten times this.

**Attachments**: shown from the metadata the cache keeps (name, size, type, URL). The API adds
`expiresAt`, read from the signed URL's `ex` parameter (hex seconds; `null` without one), as a hint.
The SPA previews images from the `url` on `cdn.discordapp.com` (which the CSP's `img-src` allows;
never the `proxy_url` on `media.discordapp.net`) and links files, unless `expiresAt` has passed; an
image that fails to load (Discord expired or removed it early) switches to the same state as a past
`expiresAt`: name, size and **Expired**. A copy (§16), when there is one, is shown instead of
Discord's link.

**Endpoints** (section `modlog`, all staff):

| Route | What |
|---|---|
| `GET /api/m/modlog/messages` | `Page[MessageEntry]` and `people`. Filters below. |
| `GET /api/m/modlog/channels` | the logged channels for the filter (§3) |

| Parameter | Filter |
|---|---|
| `author` (repeatable) | the author; a person from the member search or a pasted ID |
| `channel` (repeatable) | `coalesce(parent_id, channel_id)`: a channel or forum includes its threads and posts |
| `kind` | `deleted`, `edited`; both when absent |
| `from`, `to` | `at`; **default: the last 7 days**; at most the retention, and at most **31 days with `q`** (`400` `range_too_long`) |
| `q` | text in `content` or `after`, 1–100 characters (no minimum: the range bounds the scan) |
| `message` | one message's rows (its edit history), any date |
| `before`, `limit` | cursor (`id`), page size |

An entry is id, kind, message, channel, parent, author (with the row's name and avatar as `people`
hints), `cached`, `bulk`, `content`, `after`, attachments with `expiresAt`, `sentAt`, `at`, and
`jump` (the message link for an edit, the channel link for a delete). Text is returned whole
(Discord's 4,000-character limit bounds it); the SPA collapses long text.

**Query plans** (§15.4): newest page, `message_log_guild_idx` backward; by author or channel, its
index; by text, the date turned into an `id` bound on `message_log_at_idx` and the primary key
scanned backward with the `ILIKE` filter, at most the range's rows; by message,
`message_log_message_idx`. Kind is a filter on the row.

### 7. Member history

**Table** (migration `NNNNN_member_events.sql`, owner `modlog`):

```sql
-- A person's joins, leaves, kicks, bans and name changes, kept for member_events_ttl.
CREATE TABLE member_events (
    id          BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id    BIGINT      NOT NULL,
    user_id     BIGINT      NOT NULL,
    kind        TEXT        NOT NULL CHECK (kind IN ('joined', 'left', 'kicked', 'banned', 'unbanned', 'renamed')),
    -- the names at the time: after the change for renamed
    username    TEXT        NOT NULL DEFAULT '',
    global_name TEXT,
    nick        TEXT,
    avatar      TEXT,
    flags       INTEGER,    -- joined: the member's flags (DID_REJOIN, BYPASSES_VERIFICATION, …)
    pending     BOOLEAN,    -- joined: membership screening pending
    moderator_id   BIGINT,  -- kicked, banned, unbanned: from the audit entry
    audit_entry_id BIGINT,  -- kicked, banned, unbanned
    reason      TEXT,       -- kicked, banned, unbanned: the audit entry's
    before      JSONB,      -- renamed: {"username", "global_name", "nick"} before
    -- when it happened: the audit entry ID's time for kicked, banned, unbanned; arrival otherwise
    event_at    TIMESTAMPTZ NOT NULL,
    at          TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX member_events_user_idx  ON member_events (guild_id, user_id, event_at DESC, id DESC);
CREATE INDEX member_events_at_idx    ON member_events (at);
CREATE UNIQUE INDEX member_events_audit_idx ON member_events (audit_entry_id) WHERE audit_entry_id IS NOT NULL;
CREATE INDEX member_events_names_idx ON member_events
    USING gin ((username || ' ' || coalesce(global_name, '') || ' ' || coalesce(nick, '')) public.gin_trgm_ops);
```

The migration ensures `pg_trgm` as §5 says.

**Writes**, one `INSERT` each in the handlers that already run for these events (keyed by user, so
in order per person), **whether or not the members, member-update or mod log channels are set**:

- `onJoin`: `joined`, with names, avatar, `flags` and `pending` from the event.
- `onLeave`: `left`, with names from the event's user and the cached member.
- `onMemberUpdate`: `renamed` when the nickname, username or global name differs from the cached
  member (nothing when the old member isn't cached, as the post does); roles and avatars aren't
  recorded (Discord's audit log has roles).
- `onAudit`: `kicked`, `banned`, `unbanned` from the entry, **the bot's own entries included**
  (recorded before the existing skip, which still keeps them out of the log channel), `event_at`
  from the entry ID's snowflake time. The unique `audit_entry_id` makes a replayed entry a no-op
  (`ON CONFLICT DO NOTHING`). Not other audit entries: Discord has them.

**How someone left**: a kick or ban produces a `left` (the remove event) and a `kicked` or `banned`
(the audit entry), in either order and possibly seconds apart. The read merges them **in SQL, per
row**, so a page boundary can't split a pair: the timeline query returns each `left` with a
`LATERAL` lookup of a `kicked` or `banned` of the same person whose `event_at` is within 60 s of the
`left`'s, and drops a `kicked` or `banned` that such a `left` claims (`NOT EXISTS` with the same
window). The pair shows once, as **Kicked** or **Banned**, at the audit entry's time, with its
moderator and reason, and the bot's case for it if there is one (a `kick`, `ban`, `softban` or
`tempban` case of that target created within 60 s, on the target index). A softban shows as Banned
then Unbanned, with the softban case.

**Limitation** (slice 7): Discord's remove event carries no time, so a `left` row's `event_at` is
when the handler ran: the bot's clock, plus any wait in the gateway or the handler queue. The 60 s
window is measured between that and the audit entry's ID time (Discord's clock), so it needs the
host's clock synchronised (NTP, `operations.md`) and fails to pair a leave delayed past it (a long
outage or reconnect backlog), which then shows as a Left and a separate Kicked or Banned. `joined`
uses the event's `joined_at` (Discord's), arrival only when the event lacks it.

**Join method**: the gateway gives no invite or join source, so none is recorded; the timeline marks
a rejoin (`DID_REJOIN`) and a screening bypass, and links to Discord, where the Members page shows a
current member's invite. Invite tracking (diffing invite uses on every join) needs Manage Server,
races with simultaneous joins and misses vanity and discovery joins; left for later.

**Retention**: `modlog.member_events_ttl`, default 3 years, 30 days to 10 years, admin-only; pruned
by §6's batched loop. About 60 MB a year at 50,000 members (Context).

**Before the bot**: people who joined before the first deployment have no `joined` row; their first
leave or rename records them. The page shows Discord's `joined_at` for current members from the
cache.

**`Departed`** (`modlog`'s store, given to the dashboard as a consumer interface, §2/§3):
`Search(ctx, q, limit)` over the names index, one row per person (`DISTINCT ON (user_id)`, newest
first), and `Last(ctx, id)`, a person's newest names. Both skip rows with `username = ''` (slice 7
note): a kick, ban or unban row takes its names from the member cache, else from the recently left
users (`modlog`'s `auditTarget`, the one source), and has none when neither holds the target, as
when the entry arrives before the leave of a member the cache didn't hold; the `left` row carries
them then.

**Endpoint**: `GET /api/m/modlog/people/{id}` (all staff): the `Person` (cache, else the newest
row, else `people`), `inServer`, `joinedAt` (cache), account created (from the ID), and `events`:
`Page[MemberEvent]` newest first by `(event_at, id)`, merged as above, each with its case number if
any.

### 8. The member page

`/members/<id>`, a shell page (not a section): one person's history, members and people who left
alike. Opened from the header's member search and from every person's name in cases, messages,
hits, active timeouts and the audit. Its parts come from the sections, through one new optional
export of a section's `routes.tsx`, `memberPanels` (a slot like `nav`, amendment
`d2b-settings-ui`): components given the user ID, each calling its own section's endpoints with the
member filter. A section that isn't in `/api/me` contributes nothing.

| Panel | From | Calls |
|---|---|---|
| Header: avatar, name, ID (copy), **In server** or **Left**, joined (Discord's date), account created, **Open in Discord** | `modlog` | `GET /people/{id}` |
| Timeline: joined, left, kicked, banned, unbanned, renamed (before → after), each with date, moderator, reason, case | `modlog` | `GET /people/{id}` (`events`) |
| Cases | `mod` | `GET /cases?member=` (first 10, **All cases** opens the filtered list) |
| Active: timeout now, scheduled unban later | `mod` | `GET /active?member=` |
| Deleted and edited messages | `modlog` | `GET /messages?author=` (first 10 of the last 7 days, chat layout, **All messages**) |
| Hits | `antispam` | `GET /hits?member=` |

Each panel loads on its own (one failing shows its error, the rest stay). On desktop the header and
timeline sit in a left column and the panels in a right one; on phones everything stacks, header
first, then tabs (Timeline, Cases, Messages, Hits). Actions on the page are those of the panels
(Lift timeout).

### 9. Active actions

Discord's member list marks who is timed out; this page adds what it lacks: the case and reason
behind each timeout, the bot's scheduled actions, and the lift from the same place.

**Phase 2: timeouts.** Discord is the truth: a member is timed out while their
`communication_disabled_until` is in the future, whoever set it. `GET /api/m/mod/active` scans the
member cache for those (50,000 comparisons, a few milliseconds; the list is small), sorted by end,
each with its latest `timeout` case if there is one (one query, `target_id = ANY(…)` on the target
index; `?member=` narrows it to one person), and `people`. No pagination: a list longer than 200 is
cut at 200 with `truncated: true` (a raid's timeouts are the most it could hold). **Lift**
(`POST /api/m/mod/active/{user}/untimeout`, Moderate Members, `{reason?}`) runs §11's untimeout, as on
a case page.

**With the scheduler** (plan slice 3, its own amendment here): pending `scheduled_actions` rows join
the page (unban at, unlock at, the case), read through a consumer interface over the scheduler
package, keyset on `(run_at, id)`. The one action is **Unban now** (Ban Members, P1): the `/unban`
core, which cancels the pending row as the schema requires. No "cancel the unban" button: no command
does that, and a permanent `/ban` already cancels it.

### 10. Audit page

One page, `/audit`, three tabs:

| Tab | Route | Access | Rows |
|---|---|---|---|
| Dashboard | `GET /api/audit` (dashboard) | staff | `dashboard_audit`: who, when, what (summary, else method and route), section, status. Filters `user`, `section`, `failed` (status ≥ 400), `from`, `to`. Keyset on `id`. |
| Settings | `GET /api/m/settings/history` (settingsapi) | staff | `guild_settings_audit` across groups, newest first: group, revision, who, `via`, when, and per changed key its label with old and new text (the previous revision's row, `FormatText`). Filters `group`, `user`, `from`, `to`. Keyset on `(at, grp, version)`. Admin-only fields are shown as on the settings page (read-only to staff). |
| Binding | `GET /api/binding` (dashboard, `BindingLog`) | Admin | `binding_log`, newest first. |

Indexes: `dashboard_audit (guild_id, id DESC)` and `(guild_id, user_id, id DESC)` (migration
`NNNNN_dashboard_audit_idx.sql`, owner `dashboard`); `guild_settings_audit` is small and keyed
already. Rows of both audits are kept (ADR 0006 §4); a few hundred a day at most.

ADR 0006 §8's `GET /api/m/settings/groups/{group}/history` is built here as the Settings tab's
filter by group; its `before`/`limit` become this ADR's cursor and limit.

### 11. Actions: one code path, two steps

`mod` splits each command into the interaction (parse options, answer) and a **core** with no
interaction in it, in two steps, which both the slash handler and the provider call:

```go
// Actor is who acts, as either surface knows them at the
// moment of the action.
type Actor struct {
	ID          snowflake.ID
	Username    string              // for the audit-log reason, "By <username>: …"
	Member      core.Member         // roles, for the staff rule and the hierarchy
	Permissions discord.Permissions // server-wide, for P1
	Via         string              // cases.SourceBot or cases.SourceDashboard
}

// Prepared is an action whose checks passed; Run carries it out.
type Prepared struct{ /* unexported */ }

// Refusal is the command's refusal text ("Not timed out."),
// "" when none. A string until mod's texts move to the catalog
// (ADR 0007), then a core.Msg: that move changes the type and
// both callers in one commit.
type Refusal string

// Outcome is what Run did.
type Outcome struct {
	Case int      // the case opened or edited; 0 if it couldn't be recorded
	DM   cases.DM
	Done bool     // the Discord action happened
}

func (m *Module) PrepareReason(ctx context.Context, a Actor, number int, reason string) (Prepared, Refusal, error)
func (m *Module) PrepareUntimeout(ctx context.Context, a Actor, target snowflake.ID, reason string) (Prepared, Refusal, error)
func (m *Module) PrepareVoid(ctx context.Context, a Actor, number int, reason string) (Prepared, Refusal, error)   // §17
func (m *Module) PrepareUnvoid(ctx context.Context, a Actor, number int) (Prepared, Refusal, error)              // §17
// slices 24a-24c: PrepareWarn, PrepareNote, PrepareTimeout, PrepareKick,
// PrepareBan, PrepareSoftban, PrepareUnban, each with its command's options
func (p Prepared) Run(ctx context.Context) (Outcome, error)
```

- **Prepare** holds every check, in the command's order: the staff rule, the target's refusals,
  the reason, the required permission (P1), the bot's permission. Its `ctx` bounds the one database
  read some checks need (a case's existence, its void state). It reads the caches and the
  database only (one bounded read where the command has one today), never Discord, so the command
  still refuses ephemerally inside 3 s and defers only after it passes. The target member comes
  from the member cache; the command passes the interaction's resolved member as the fresher copy.
- **Run** makes the Discord call with the audit-log reason `By <Username>: <reason>`, opens the case,
  records the DM, posts through `cases.Post` (or `RefreshPost` for a reason), all as the commands do
  today; bookkeeping after the action runs on its own 5 s context, as now.
- **Where the actor comes from** (P1: no stored permissions): the command, from the interaction's member (its roles and the
  permissions Discord resolved) and user, as today; the dashboard, from the gateway's member cache
  at the moment of the request (`core.MemberFromCache`, `caches.MemberPermissions`) and the
  viewer's user from it. Both are read inside prepare, so a role taken away a second ago counts. (Superseded: the dashboard actor is the session member refreshed by the 30 s write recheck, ADR 0018 §8.)
- **The extraction is behaviour-preserving**: the existing command tests stay unchanged and pass
  before the provider uses the core.
- **Cases opened from the dashboard** carry `source = 'dashboard'`: the cases migration widens the
  `CHECK`, and `cases.SourceDashboard` joins the constants. It counts as a staff action wherever
  `bot` does (`CountRecent` counts only `antispam`, so strikes are unaffected); the post's footer
  says `via dashboard`.
- **HTTP results**:

  | Outcome | Response |
  |---|---|
  | Refused by prepare | `409` `refused`, the refusal text as the message |
  | Missing the required permission | `403` `missing_permission` |
  | Done, case recorded | `200` `{case, dm}` |
  | Done, case not recorded (the Discord action happened, the insert failed) | `200` `{case: null, dm, problem: "case_not_recorded"}`; the SPA shows "Done. Case not recorded."; logged at error as the command logs it; the audit summary ends `; case not recorded` |
  | Discord refused or failed, nothing done | `502` `discord_failed` with Discord's message |

  A second click finds the state changed and gets the command's refusal ("Not timed out.").

### 12. Honeypot hits

`GET /api/m/antispam/hits`: staff, keyset on `id`, filters `member`, `from`, `to`, `shadow`,
`failed` (`error` set), and `case` (a **case number**, the identifier every page shows; the handler
looks up its ID). Rows: member, when, action, shadow, error, case number. Content and attachment metadata on
`GET /api/m/antispam/hits/{id}`, for all staff (§4); the files come from `modlog`'s file route by
attachment ID (§16; the honeypot message is deleted, so it has a `message_log` row). Index `(guild_id, id DESC)` with the next
`antispam` migration. A page under Anti-spam, and a member panel.

### 13. Leaderboard and content sections (shape only)

- **Leaderboard** (`levels`, when built): `GET /api/m/levels/leaderboard`, keyset on `(xp DESC,
  user_id)` with the index changed to `(guild_id, xp DESC, user_id)`; the cursor carries the last
  rank so ranks continue without counting; level derived from XP; `people` for names. Staff only
  (the public `/rank` is the module's).
- **Tags, auto responses, stickies**: their modules' sections, built with them. They follow §3, and
  §11's rule: the dashboard's create, edit and delete call the same two-step cores as the commands,
  with `Actor.Via` set, and post what the commands post.

### 14. The app

- **Navigation** (desktop sidebar, phone sheet), in `main`'s provider order: Overview; Moderation
  (Cases, Active); Messages; Anti-spam (Hits) and Settings as today; Audit last. Titles from
  `Title()`; sub-entries from each section's `nav`.
- **Filters live in the URL** (`/m/mod/cases?member=…&action=ban`): shareable, the back button
  works, and they are the React Query key. A search field on top (`q`); **Filters** opens a sheet on
  phones and an inline row on desktop; active filters show as removable chips; **Clear**.
- **Every person's name is a link** to their member page; a search field in the header (`/` focuses
  it) finds people through the member search, in the server or not.
- **Phone first**: lists are cards on phones (one case or entry per card, the key facts on two
  lines) and a table from `md` up for cases and the dashboard audit. Messages are a chat log on
  both. **Load more** at the end of a list; no infinite scroll (keyboard and screen readers keep
  their place).
- **The member page** (§8) is a header, a timeline and panels; on phones the panels are tabs.
- **Messages read like Discord**: avatar, name, time, channel chip, text; consecutive entries of one
  author within 7 minutes group under one header; a day divider between dates. A deleted entry has
  a red **Deleted** marker; an edited one shows **Edited** with the before and after text as one
  word-level diff (removed words struck through in red, added words in green), with **Before** and
  **After** toggles to read either whole. Several edits of one message link to its history
  (`message=`). Bulk deletes carry **Bulk**. Each entry has **Jump** (message or channel, new tab),
  **Member** (the member page) and **Cases** (the member's cases).
- **Diff** is computed in the SPA, word-level (Myers over word tokens), in a small module of our own
  (no new dependency), capped at 4,000 characters a side.
- **Text** follows ADR 0007 (web catalogs, `Intl` for times and numbers, relative times with the
  full time in a tooltip and on tap) and the code standard's *Web* rules: one-to-three-word labels,
  no explainer lines. Labels used: Cases, Active, Messages, Hits, Audit, Search, Filters, Clear,
  Member, Moderator, Action, Source, Channel, Kind, Deleted, Edited, Both, From, To, Load more,
  Jump, Before, After, Expired, Not cached, Bulk, Edit reason, Save, Cancel, Lift timeout, Unban
  now, Ends, Reason, DM, Via dashboard, Timeline, Joined, Left, Kicked, Banned, Unbanned, Renamed,
  Rejoin, In server, Open in Discord, All cases, All messages, Find member, No results, Too broad.
- **Empty and error states**: "No results."; `422` `too_broad` shows the server's "Too broad.
  Narrow the search."; `429` "Too many requests." with the wait; a done action without a case "Done.
  Case not recorded."

### 15. Requirements at scale

Every slice that adds a list or a write is checked against these; its *Done* names them.

1. **Keyset pagination only**; no `OFFSET`, no `COUNT(*)` over a filtered history.
2. **Every list query has an index** for each filter it takes alone (member, moderator, channel,
   action, time); text through a trigram GIN on tables that only grow, through a date-bounded scan
   on `message_log` (31 days at most with `q`, 7 by default).
3. **Bounded**: `db.Read`'s 2 s statement timeout; at most 100 rows a page; text whole but capped by
   Discord's limits; `people` at most 10 Discord lookups, 2 in flight and 1 s per response.
4. **Plans checked by shape, not by clock**: each list's queries (newest, each single filter, text,
   text with a date range, the deepest cursor) run under `EXPLAIN (ANALYZE, FORMAT JSON)` against a
   seeded table at the Context's sizes (1 M `message_log` rows, 250,000 cases, 750,000
   `member_events` rows). The test asserts the plan's shape (the named index, no `Seq Scan` on the
   history table) and a row bound (rows read, from the plan's actual rows and `Rows Removed by
   Filter`, at most the page plus the range's rows for a bounded scan), never elapsed time (code
   standard, *Tests*). The seeding is slow, so these run under `make test-scale`
   (`KEIKUN_TEST_SCALE=1`), not `make test-db`; each slice's branch description carries the plans.
5. **The gateway write path stays one statement per message** (the `onCreate` upsert, unchanged);
   an edit, a delete and a bulk delete stay one statement each, now writing their `message_log`
   rows inside it (§6); joins, leaves, renames and kick or ban entries add one `member_events`
   `INSERT` each.
6. **Pruning in batches** of 5,000 by primary key, each its own transaction.
7. **Memory**: no endpoint holds more than a page and its `people`; the member search scans the
   cache without copying it; the `people` LRU holds at most 5,000 entries; the rate limiter at most
   1,024 users plus the overflow counter. Nothing loads every member, case or message into the
   browser.
8. **Attachment downloads stay off the gateway path**: `onCreate` only enqueues; 3 workers, a queue
   of 2,000, 200 MB a minute, 50 MB an hour per author, streaming to disk with no file in memory, a
   budget counted by distinct file and a 2 GB floor (§16).

### 16. Attachment copies

As built, with what differs from this section: amendments `attachments`, `files-in-db` and `log-files`, 2026-12-24. The second replaces
the directory (*Storage*, *The store*) with the database.

Discord's attachment files go from the CDN soon after their message is deleted, and every link
expires within about a day, so a copy has to be taken when the message arrives.

**What is copied**: the attachments of messages that `onCreate` caches and that pass the recording
rule (§6: a logged channel, judged on the parent for threads, and the author rule), when copies are
on. Not embeds, stickers or forwarded messages' files.

**What is served**: only copies whose message has a `message_log` row, i.e. was deleted or edited.
A live message's files are Discord's to show; its copy exists only so it survives a delete.

**Storage** (J2): content-addressed files under `MODLOG_ATTACHMENT_DIR` (bootstrap configuration,
**no default**: copies stay off unless it is set; the compose file sets `/data/attachments`, a
volume `attachments` owned by the image's nonroot user, uid 65532; set but missing or not a
directory is off too, shown on the health row), as `<dir>/<2 hex>/<64 hex>` (the SHA-256), and a row per
attachment (migration `NNNNN_attachment_copies.sql`, owner `modlog`):

```sql
CREATE TABLE attachment_copies (
    attachment_id   BIGINT      PRIMARY KEY,
    guild_id        BIGINT      NOT NULL,
    message_id      BIGINT      NOT NULL,
    author_id       BIGINT      NOT NULL,
    filename        TEXT        NOT NULL,
    state           TEXT        NOT NULL CHECK (state IN
                        ('stored', 'too_large', 'skipped', 'failed', 'gone', 'removed')),
    sha256          BYTEA       CHECK (octet_length(sha256) = 32),
    size            BIGINT,
    content_type    TEXT,       -- sniffed from the bytes, never Discord's
    -- set when the message gets a message_log row: that row's at + message_log_ttl
    protected_until TIMESTAMPTZ,
    fetched_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK ((state IN ('stored', 'removed')) = (sha256 IS NOT NULL))
);
CREATE INDEX attachment_copies_message_idx ON attachment_copies (message_id);
CREATE INDEX attachment_copies_sha_idx     ON attachment_copies (sha256) WHERE sha256 IS NOT NULL;
CREATE INDEX attachment_copies_age_idx     ON attachment_copies (protected_until NULLS FIRST, attachment_id)
    WHERE state = 'stored';

-- Files an Admin removed: never stored again, whoever posts them.
CREATE TABLE attachment_removed (
    sha256     BYTEA       PRIMARY KEY CHECK (octet_length(sha256) = 32),
    guild_id   BIGINT      NOT NULL,
    removed_by BIGINT      NOT NULL,
    removed_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

**The store** (`modlog`, one type) owns the directory:

- **Write**: stream into `<dir>/<2 hex>/.tmp-<16 hex>` while hashing, `fsync`, then, under the
  hash's lock, refuse a hash in `attachment_removed` (the temp file goes, the row is `removed`),
  rename onto the final name unless it exists (dedupe), insert the row. **Unlink** happens under the
  same lock, only after the hash's last `stored` row has gone in that locked section. The lock is
  one of 256 mutexes picked by the hash's first byte, so a link and an unlink of one file never
  interleave.
- **Marker**: the store writes `<dir>/.kei-kun-attachments` when it first finds the directory
  empty (`lost+found` ignored, so a fresh filesystem root counts as empty). A non-empty directory without the marker is refused: copies stay off, nothing is deleted,
  the health row says why. So a wrong mount never loses someone else's files.
- **Start sweep**, run to the end **before any worker starts**: it walks only entries whose names
  match `^[0-9a-f]{2}/[0-9a-f]{64}$` or the temp pattern `^[0-9a-f]{2}/\.tmp-[0-9a-f]{16}$`, and
  leaves anything else alone (logged once). Temp files are deleted (leftovers of a crash). A final
  name no `stored` row names is deleted; a `stored` row whose file is missing becomes `failed`. It
  sets the **in-memory totals** (distinct files and their bytes) from what it found.
- **Totals** move under the hash's lock: up when a new file is linked, down when one is unlinked.
  Rows sharing a hash count once, so the budget is real disk use.

**Settings** (`modlog`, admin-only): `attachment_copies` (on by default once the directory is set),
`attachment_max_size` (default 8 MB, 1 to 25 MB: Discord's free upload limit is 10 MB; larger files
are recorded `too_large` from the metadata's size, without a download), `attachment_budget`
(default 20 GB, 1 to 500 GB). The volume also keeps 2 GB free whatever the budget: below that,
downloads pause and the row turns Degraded.

**Downloads, off the gateway shards**:

- `onCreate` only enqueues (attachment ID, URL, size, name, author) after its cache upsert; a
  `modlog` job runs **3 workers** over an in-memory queue of **2,000 jobs**. A full queue drops the
  job (counted; the row Degraded while it drops).
- **Caps**: all downloads together at most **200 MB a minute** (a byte bucket on the injected clock;
  workers wait for it), and **50 MB an hour per author** (an in-memory counter, at most 10,000
  authors, oldest forgotten first); over the author quota the row is `skipped`. A raid posting the
  same file is still one download per message, but its files dedupe on disk.
- Each download streams to the temp file, never buffering it in memory, with a 30 s deadline. A
  transient failure (timeout, connection reset, `5xx`, `429`) is retried **once** after 5 s; then
  `failed`. A `404` is `gone`.
- At start, after the sweep, attachments of messages cached in the last hour without a row are
  enqueued again (their links still work).

**The fetch is SSRF-safe**: the URL comes from Discord's payload but is checked anyway: `https`, host
exactly `cdn.discordapp.com` or `media.discordapp.net`, default port, no user info. The workers use
their own `http.Client`: no proxy from the environment, redirects refused, TLS verification on, and a
dialer whose `Control` refuses any address that isn't public unicast: loopback, unspecified,
private, link-local, CGNAT, multicast, broadcast, ULA, documentation and benchmarking ranges, and
the forms that embed an IPv4 address (NAT64 `64:ff9b::/96` and `64:ff9b:1::/48`, 6to4
`2002::/16`, Teredo `2001::/32`). An IPv4-mapped answer from the resolver is unmapped and judged
as the IPv4 address it is (that is what gets dialled); a mapped address at the socket is refused. A `Content-Length` over the cap stops before the body; the body is
read through a limit of cap + 1 bytes and a longer one is discarded as `too_large`.

**Lifecycle** (rows are deleted, and a file unlinked when its hash has no `stored` row left):

- **Kept while cached**: a copy whose message is in `message_cache` stays (budget allowing).
- **Protected when deleted or edited**: the one-statement delete and edit writes (§6) gain a CTE that
  sets `protected_until = now() + message_log_ttl` on the message's copies when they write its
  `message_log` row. A download finishing after the delete looks for the message's `message_log` row
  and protects itself the same way.
- **Dropped with the cache**: every purge run deletes unprotected copies whose **attachment
  snowflake** is older than `message_cache_ttl`, whether or not the cache row is still there, so a
  copy never outlives the cache by accident.
- **Dropped with the log**: copies whose `protected_until` has passed go in the `message_log` purge.
- **Budget**, by file, not by row: when the totals exceed the budget, one eviction pass removes
  whole hashes until the totals are down to **95%** of it (a low-water mark, so eviction doesn't run
  on every download). First hashes none of whose rows is protected, oldest first by their newest
  attachment snowflake; only if protected files alone exceed it, protected hashes, oldest first.
  Eviction deletes all the hash's `stored` rows and unlinks the file under its lock. New downloads
  continue: the newest files matter most. **In practice, at the default 20 GB on a busy server
  (sizing above), unprotected copies live about 5 days**, not the full cache lifetime; deleted and
  edited messages' copies are protected and live with the log.

**Remove file** (Admin): `POST /api/m/modlog/files/{attachment}/remove`, on the section's
`r.Admin()` router, acts on the attachment's
hash: under the hash's lock it inserts the hash into `attachment_removed`, moves every row with that
hash to `removed`, unlinks the file and lowers the totals. The audit summary is `file <attachment>:
removed (<n> copies)`. A later message posting the same file is downloaded, hashed, found removed and
discarded; the row says `removed`. For illegal or harmful files a staff member shouldn't have to see
again.

**Serving**: `GET /api/m/modlog/files/{attachment}` (a `Raw` GET, all staff), the one route for
copies, used by the message log, the member page and honeypot hit details (§12), by attachment ID:

- `404` unless the row is `stored` **and** its message has a `message_log` row (above).
- `http.ServeContent` (ranges for video). `RawOpts.Timeout` 5 minutes, so a large file on a slow
  phone isn't cut at the 30 s write timeout.
- `Content-Type` from the sniffed type (`http.DetectContentType`), inline only for an allowlist it
  detects reliably: `image/png`, `image/jpeg`, `image/gif`, `image/webp`, `video/mp4`, `video/webm`.
  Everything else, audio (it reports Ogg as `application/ogg` and MP3 only with an ID3 tag), HTML,
  SVG, XML and PDF included, is `application/octet-stream` with `Content-Disposition: attachment`.
  The filename goes in `Content-Disposition` RFC 6266-encoded, control characters and path
  separators stripped.
- `X-Content-Type-Options: nosniff`, `Content-Security-Policy: default-src 'none'; sandbox`,
  `Cross-Origin-Resource-Policy: same-origin`, and `Cache-Control: private, max-age=86400,
  immutable` (the bytes behind an attachment ID never change; a removed file can stay in one
  browser's cache for up to a day, accepted). This is the one `/api` route that overrides the
  dashboard's `no-store`, through a `RawOpts` field (amendment below).
- **Its own rate-limit bucket**: 600 file requests a minute per user, apart from the 240 reads, so
  a page of images doesn't starve the API calls.

**In the app**: images load lazily (`loading="lazy"`) as thumbnails, full size on tap; an image over
2 MB shows **Tap to load** with its size instead; video and audio files show a play or download
link, never autoplay. No blur: it's a staff tool. `MessageEntry` attachments gain `copy: {state,
size, type}` (absent without a row): `stored` shows the copy; `removed` shows **Removed**;
otherwise Discord's link while it lives (§6), then **Expired**, or **Too large**. Admins get
**Remove file** on each copy, behind a confirmation.

**Amendment to ADR 0006** (CSP, §11): `media-src 'self'` joins the policy, so copied video plays; and
`RawOpts` gains `CacheControl`, which only a `Raw` GET may set, replacing `no-store` for that route.

**Health**: `modlog`'s row gains `Attachments: 12.3 GB / 20 GB` (the totals) and the queue drops;
Degraded while the disk floor pauses downloads, while the queue drops, when the directory isn't
writable or lacks its marker.

### 17. Voiding cases

An Admin may **void** a case (a wrong strike, a mistaken warning) and **un-void** it. The case stays
on record with its number.

- **Columns** (cases migration of slice 21): `voided_at TIMESTAMPTZ`, `voided_by BIGINT`,
  `void_reason TEXT`, all set or all `NULL` (a `CHECK`). Un-void clears them; the history of voids
  and un-voids is in `dashboard_audit` and the case's mod-log post edits.
- **Effects**: `CountRecent` adds `AND voided_at IS NULL`, so a voided anti-spam case is no strike
  and the ladder (ADR 0008 §7) steps back accordingly at the next offence. Voiding changes nothing
  in Discord: a voided timeout or ban stays until lifted (Lift timeout, `/unban`). Lists show
  **Voided** on the case and filter by it (`voided=true|false`, all by default); `/case` and
  `/history` show it through the case embed and a `(voided)` mark.
- **The post** is edited through `RefreshPost`: grey, a *Voided* field `By <name>: <reason>`;
  un-void restores it.
- **The core** is §11's: `PrepareVoid` (Admin: owner or Administrator from the cached member,
  reason 1 to 512 characters, refused when already voided) and `PrepareUnvoid` (refused when not
  voided); `Run` writes the columns and refreshes the post.
- **Routes**: `POST /api/m/mod/cases/{n}/void` (`{reason}`) and `POST /api/m/mod/cases/{n}/unvoid`
  on the section's `r.Admin()` router; audit summaries `case 42: void: <reason>` (the reason cut to 200 characters) and `case 42:
  unvoid`. No
  command for now; one would call the same cores.

### Amendment to ADR 0008

§7 "Pardons are deferred": a voided case doesn't count as a strike (§17). This is the pardon; a
voided `antispam` case leaves the count, nothing else changes in the ladder.

## Consequences

- Staff read cases, timeouts, deleted and edited messages, hits, member histories and the audit
  trail in the dashboard, search across members instead of one at a time, and lift a timeout or fix
  a reason without going back to Discord.
- **Threads of ignored channels stop being logged** (§6), in the log channel as well as here.
- **People who left stay findable**: by ID or last-known name, with their joins, leaves, kicks,
  bans and names, for `member_events_ttl` (3 years, about 180 MB).
- **A deleted message is now readable for 30 days by every staff member**, in every logged
  channel, where before it sat in a log channel only. The table grows to about 0.15 GB at 30 days
  on the stated volume; `message_cache` grows by a name, an avatar path and a parent ID per row, and loses its
  `created_at` index.
- **Attachment copies take disk**: up to the budget (20 GB by default) in the database, outside its
  backup (amendment `files-in-db`); deleted files stay viewable for the message log's retention, budget allowing.
- **A wrong strike can be voided** by an Admin, and un-voided; ADR 0008's deferred pardons are this.
- Recording starts in phase 1, before any page reads it, so the pages have history when they land.
- `pg_trgm` becomes a database dependency (case reasons, names); a database without it, or with a
  non-UTF-8 `LC_CTYPE`, fails its migration or its check. The compose image has both.
- `mod`'s handlers get thinner: the two-step cores are where the rules live, and a third surface (a
  context menu, say) is one more caller.
- Commands gain the required-permission check (P1), and the member-action commands are hidden in the picker from members without the permission (P2).
- The dashboard gains per-user rate limits for everyone, not only the new pages.
- `webapi` gains `Page`, `Cursor`, `Limit` and `ErrTooBroad`; `db` gains `Read`; a new shared package `people`; the dashboard `Deps` gains `BindingLog` and
  `Departed`.
- Docs on acceptance: `architecture.md` (the sections, `people`, the tables and indexes, the purge,
  `pg_trgm`), `dashboard.md` (pages, permissions, limits, rate limits),
  `logging.md` (the recording rule, the message log, member events, retention, pruning),
  `cases.md` (the dashboard source, the required permissions), `commands.md` (the permission
  refusal, the picker), `configuration.md` (`message_log_ttl`, `member_events_ttl`, the attachment settings,
  `MODLOG_ATTACHMENT_DIR`), `operations.md` (`pg_trgm`, `LC_CTYPE`, the attachment volume, its
  size and that it isn't backed up), `compose.yaml` and `.env.example` (the volume), `code-standard.md` (keyset and `db.Read` for dashboard
  lists), `development.md` (`make test-scale`).

### Tests

- **Unit**: cursors (round trip, tampered, wrong shape), `Limit`, filter parsing (each parameter,
  unknown ones, `q` length rules, escaping, the 31-day rule), `people` (cache, hint, negative entry,
  the 10-lookup cap, 2 in flight, the budget on a fake clock and a blocked fake, LRU eviction), the
  member search (ID first, prefix before substring, 25 cap, departed only from three characters),
  the rate limiter (both windows, the overflow counter past 1,024), the `ex` parsing, the diff.
- **Database** (`testdb`): `Search` per filter and combined, date-to-number bounds, the keyset
  across pages; the recording rule per statement (§6: logged and ignored channels, log channel set
  and unset, bots, webhooks, the bot, unchanged text, uncached fresh and stale edits, uncached
  deletes, bulk with bots and uncached IDs), the edit chain; `member_events` per handler (join
  flags, rename only on a change, the bot's own audit entries recorded, a replayed entry ignored,
  log channels unset) and the merge of a leave with its kick or ban in either order, within and past
  60 s, and across a page boundary; batched pruning (a backlog of three batches, a context ending
  mid-loop, the pause injected); the `LC_CTYPE` check.
- **Attachments**: URL checks (host, scheme, port, user info), the dialer refusing each range of
  §16 (NAT64, 6to4 and Teredo included) through a fake resolver, redirects refused, the size cap by
  header and by body, one retry on a transient failure and none on `404`, the byte bucket and the
  author quota on a fake clock, the sniffed type and the inline allowlist (HTML, SVG and audio as
  downloads), the filename encoding, dedupe by hash, the atomic write, concurrent link and unlink of
  one hash under `-race`, the marker (a foreign non-empty directory left untouched), the sweep (only
  matching names, temp leftovers, totals set, finished before workers), protection by a delete and
  by a late download, drop by attachment age, the budget by distinct file (two rows of one hash
  counted once, evicting a shared hash only when none of its rows is protected), the disk floor (an
  injected free-space function), the queue dropping when full, Remove file (rows `removed`, file
  gone, the hash refused later); serving: `404` for a live message's copy, headers per type, CORP,
  the cache header, ranges, the file bucket.
- **Threads**: a thread under an ignored channel neither posted nor recorded; a thread whose channel
  is missing from the cache not recorded.
- **Inline allowlist**: a test pins each allowlisted type against `http.DetectContentType` on sample
  bytes (PNG, JPEG, GIF, WebP, MP4, WebM), and that Ogg, MP3, SVG and HTML samples come out outside
  it.
- **Attachment directory**: unset, missing and not-a-directory all leave copies off with the health
  row saying why.
- **Void**: `CountRecent` skipping voided cases, a ladder stepping back after a void, the post
  edited and restored, Admin-only, refusals (already voided, not voided).
- **Scale** (`make test-scale`): the plans of §15.4.
- **Handlers**: each endpoint through `webapi.WithViewer`: staff vs Admin, missing permission,
  refusals, a viewer missing from the member cache (`member_unknown`), `ErrTooBroad` on a forced statement
  timeout, every HTTP result of §11.
- **Actions**: the command tests unchanged across the extraction; a refusal answered before any
  deferral; the dashboard path producing the same Discord calls, case and post as the command
  (recorded by `discordtest.Rest`, compared).
- **Web** (Vitest): each page with a fake client (filters to URL and back, Load more, empty, error,
  `429`, `too_broad`), inline previews from copies, the chat grouping and day dividers, the diff rendering, an image error
  turning into Expired, actions hidden without permission, member panels absent with their section;
  screenshots of each page at phone and desktop width in the branch description.

### Branches (one or two commits each)

Every slice's *Done* includes its part of the docs above, `make fmt lint test-db` and the web
targets clean, and CI green. Migration numbers are the next free ones when the slice merges.

**Phase 1: case history, and recording from day one.**

- **1. `hist-lists`** (done 2026-12-12, branch `adr13-lists`; Amendments): `webapi.Page`, `Cursor`,
  `Limit`, `ErrTooBroad`; `db.Read`; `make test-scale` and its seeding helpers in `testdb`; `pg_trgm`
  in `testdb` and the `LC_CTYPE` check. *Done*: the unit tests for these parts; a statement timeout
  through `db.Read` giving `ErrTooBroad`.
- **2. `hist-people`** (done 2026-12-13, branch `adr13-people`; Amendments), after 1: `internal/people`; `GET /api/members` (ID and member cache; the
  `Departed` interface with a no-op until 9). *Done*: the `people` and member-search unit tests; a
  search over a 50,000-member fake cache returning at most 25 (a benchmark recorded, not asserted).
- **3. `dash-ratelimit`** (done 2026-12-13, branch `adr13-ratelimit`; Amendments), in parallel
  with 1: the per-user limits. *Done*: the rate-limiter tests; existing dashboard tests green.
- **4. `cases-search`**, after 1 and 2: the cases migration (indexes, `pg_trgm`, the `source`
  `CHECK`), `cases.Search` with `Active`, `SourceDashboard`, the `mod` provider's `GET /cases` and
  `GET /cases/{n}`, wire types in `mod/api.go`, `tygo.yaml`. *Done*: `Search` database tests; the
  §15.4 plans on 250,000 seeded cases (newest, member, moderator, action, active, date range, text,
  short text with a member, text with dates, a cursor 200 pages deep) under `make test-scale`;
  handler tests; `TestTableOwners`. **Implemented** (branch `adr13-cases-search`; Amendments).
- **5. `cases-web`**, after 4: the Moderation section folder, Cases list (filters in the URL, member
  and moderator pickers on `/api/members`, chips, Load more, cards and table), case detail
  (read-only). *Done*: Vitest for the list, filters and detail; phone and desktop screenshots; no CSP
  violation; `dashboard.md` pages. **Implemented** (branch `adr13-cases-web`; Amendments).
- **6. `message-log`**, in parallel with 1–5: the message-log migration (`message_log`, the
  `message_cache` columns), the three one-statement writes of §6 under the recording rule,
  `message_log_ttl` (admin-only), the batched purge of both tables. *Done*: `testdb` tests per rule
  of §6, each asserting which rows exist after the event (one per logged edit or delete, none for an
  ignored channel, a bot, a webhook or the bot, none for an unchanged text, rows with the log channel
  unset, bulk rows for cached humans and uncached IDs only); the edit chain; pruning a seeded backlog
  in batches with the pause injected; a test that the posts are unchanged for every case the
  existing `modlog` tests cover; `logging.md`. **Implemented** (branch `adr13-message-log`).
- **6b. `attachment-store`**, after 6: the migration (both tables), `MODLOG_ATTACHMENT_DIR`, the
  compose volume and its ownership, the settings, the store (write, dedupe, per-hash locks, marker,
  totals) and the SSRF-safe client with its retry. *Done*: the store and client tests of §Tests;
  `operations.md` (the volume, uid 65532, not backed up), `configuration.md`. **Implemented** (branch
  `adr13-attach-store`; Amendments).
- **6c. `attachment-fetch`**, after 6b: the workers, the queue, the byte bucket and author quota,
  `onCreate`'s enqueue, protection in the delete and edit statements and for late downloads, the
  re-enqueue at start. *Done*: a raid of 2,000 messages with files through `onCreate` leaving the
  gateway path one statement per message and the queue bounded; protection tests; quota tests.
- **6d. `attachment-retention`**, after 6c: the start sweep (before the workers), drop by attachment
  age with the cache purge, protected expiry with the log purge, the budget by distinct file, the
  disk floor, health. *Done*: the sweep, retention and budget tests on a seeded store.
- **7. `member-events`**, in parallel with 1–6: the member-events migration, the writes in `onJoin`,
  `onLeave`, `onMemberUpdate` and `onAudit`, `member_events_ttl` (admin-only) in the batched purge.
  *Done*: `testdb` tests per handler and kind, with log channels set and unset; the bot's own kick
  recorded while still kept out of the log channel; a replayed audit entry writing nothing; the
  posts unchanged; `logging.md`. **Implemented** (branch `adr13-member-events`).

**Phase 1 ends when slices 1–5 are merged**: the case history is in the dashboard. Slices 6, 6b–6d
and 7 should merge in phase 1 as well, so the message log, the attachment copies and member history
accrue before their pages.

**Phase 2: actions, messages and the member page.**

- **8. `cases-reason`**, after 5: `mod.PrepareReason`/`Run` extracted from `/reason`, `PATCH
  /cases/{n}/reason`, the Edit reason dialog. *Done*: `/reason` tests unchanged; the dashboard path's
  update and post refresh equal the command's; audit summary; Vitest for the dialog.
- **9. `mod-core`**, after 8: `Actor`, `Prepared`, `Refusal`, `Outcome` and the untimeout core
  extracted from `runMember`; the dashboard actor from the session member, refreshed by the 30 s
  write recheck ([ADR 0018](0018-access-control.md) §8, §11; no separate member-cache read and no
  `member_unknown`); the required-permission check (P1) on both surfaces. *Done*: every existing
  `mod` test unchanged and green except the new permission refusals, each listed; a refusal answered
  before the deferral on the command path; a test per refusal through both surfaces; a grant removed
  refusing the next dashboard action at once, a role removed in Discord refusing it after the
  recheck (≤ 30 s).
- **10. `active-timeouts`**, after 9: `GET /active`, `POST /active/{user}/untimeout` and the case
  page's Lift timeout; the Active page. *Done*: a cache of 50,000 members with 300 timed out giving
  200 and `truncated`; the dashboard untimeout's Discord call, case (`source = 'dashboard'`) and post
  equal `/untimeout`'s; Moderate Members enforced; every HTTP result of §11 including
  `case_not_recorded`; Vitest; screenshots.
- **11. `messages-api`**, after 1, 2 and 6: the `modlog` provider's `GET /messages` and `GET
  /channels`, `expiresAt`. *Done*: the §15.4 plans on 1 M seeded `message_log` rows (newest, author,
  channel with threads, kind, text over 7 and 31 days, message, a deep cursor) under `make
  test-scale`; the 31-day rule; threads found under their parent; handler tests. **Implemented**
  (branch `adr13-messages-api`; Amendments).
- **12. `messages-web`**, after 11: the Messages page (chat layout, grouping, day dividers, the
  diff, Before/After, attachments with load errors, Jump, Member, Cases, filters). *Done*: Vitest for
  grouping, diff, an image error and filters; phone and desktop screenshots; no CSP violation (CDN
  images only from `cdn.discordapp.com`). **Implemented** (branch
  `adr13-messages-web`; Amendments).
- **12b. `attachment-serve`**, after 6d and 12: `GET /files/{attachment}` with its headers, timeout,
  cache override and rate-limit bucket, and the ADR 0006 amendment (`media-src`,
  `RawOpts.CacheControl`). *Done*: the serving tests (`404` for a live message's copy, headers per
  type, CORP, the cache header, ranges, the file bucket) and the inline allowlist test; the CSP
  change in ADR 0006's text.
- **12c. `attachment-remove`**, after 12b: Remove file on `r.Admin()`, `attachment_removed` honoured
  by the store's write. *Done*: the Remove file tests (rows `removed`, file gone, the hash refused
  later, audit entry, staff refused).
- **12d. `attachment-web`**, after 12c: `copy` on entries; in the app lazy thumbnails, Tap to load,
  video, downloads, the states (loaded, tap to load, expired, removed, too large) and Remove file
  with its confirmation for Admins. *Done*: Vitest for each state and the confirmation; no CSP
  violation; screenshots.
- **13. `member-api`**, after 2 and 7: `Departed` (search, last names) wired into `/api/members`,
  `GET /api/m/modlog/people/{id}` with the merge and the case links. *Done*: the §15.4 plans on
  750,000 seeded `member_events` rows (by person, by name, a deep cursor) under `make test-scale`;
  search tests (in server, left, ID, unknown ID, under three characters, 25 cap); the merge in both
  orders, past 60 s and across a page boundary; rows with no username skipped by `Search` and `Last`.
  Re-measure the table and index size (Sizing) with realistic names (lengths, display names,
  nicknames) on the seeded rows and correct the per-row estimate. **Implemented** (branch
  `member-page`; Amendments).
- **14. `member-web`**, after 5, 10, 12 and 13: the shell's `memberPanels` slot and the
  `/members/<id>` route; the header, timeline, and the `mod` and `modlog` panels; names linked
  everywhere; the header's member search. *Done*: Vitest for the page, a missing section's panel
  absent, one panel failing alone; phone and desktop screenshots. **Implemented** (branch
  `member-page`, with 13; Amendments).

- **21. `case-void-api`**, after 9: the void columns migration, `CountRecent`'s filter, the ADR
  0008 amendment, `PrepareVoid`/`PrepareUnvoid`, the routes, the post's *Voided* field, `/case` and
  `/history` marks, the `voided` filter. *Done*: the void tests of §Tests; anti-spam's ladder tests
  with a voided strike; `cases.md`, `antispam.md`.
- **22. `case-void-web`**, after 21 and 5: Void (with its reason) and Un-void on the case page for
  Admins, the Voided badge and filter in the list. *Done*: Vitest (hidden for staff, the dialog, the
  badge); screenshots.
- **24a, 24b, 24c: member actions from the dashboard.** Each part extracts its commands' cores as
  §11 extracts untimeout and adds `POST /api/m/mod/members/{user}/<action>` `{reason, duration?,
  deleteMessages?, dm?}` under the command's capability and `Required` permission, an entry in the
  *Actions* menu on the member page header and on a case page (its member; the first part to merge
  adds the menu), and a dialog with the
  command's options. **The actor** is the session member refreshed by the 30 s write recheck
  ([ADR 0018](0018-access-control.md) §8, §11), not a separate member-cache read. **Prepare follows
  §11's order**: the staff rule and the capability; the target's refusals, `mod.protected` and the
  hierarchy (the actor's highest role above the target's) included; the reason; the `Required`
  permission; `core.BotCanAct`. Run records the case (`source = 'dashboard'`) and posts it as the
  command does. Each part's *Done*: its command tests unchanged; per action, the dashboard path
  giving the same Discord call, case and post as the command; each refusal (protected, hierarchy,
  missing permission, bot below the target) through both surfaces; a grant removed refusing the next
  action at once, a role removed in Discord refusing it after the recheck (≤ 30 s); §11's HTTP
  results; Vitest for its dialog; screenshots; `cases.md`, `dashboard.md`.
  - **24a. `mod-warn-web`**, after 9: warn and note (`PrepareWarn`, `PrepareNote`, `mod.warn`).
  - **24b. `mod-timeout-web`**, after 10: timeout (`PrepareTimeout`, `mod.timeout`, Moderate
    Members); the menu's untimeout entry uses slice 10's route.
  - **24c. `mod-remove-web`**, after 24a: kick, ban, softban and unban (`PrepareKick`, `PrepareBan`,
    `PrepareSoftban`, `PrepareUnban`; `mod.kick`, `mod.ban`); ban and unban for people who left,
    from their member page.
- **23. `command-visibility`**, after 9 (P2 decided: hidden):
  `default_member_permissions` on the six member-action commands and `commands.md`. *Done*: the
  registration test pinning the field per command; a note in the release that server admins can
  widen it under Integrations.

**Phase 3: audit and hits.**

- **15. `audit-dashboard`** (done 2026-12-13, branch `adr13-audit`; Amendments), after 1: `GET /api/audit`, `GET /api/binding` (`BindingLog`), the audit
  index migration, the Audit page with its Dashboard and Binding tabs. *Done*: database tests of
  both lists and their keysets; Binding refused to staff (`403` `admin_only`); Vitest; screenshots.
- **16. `audit-settings`** (done 2026-12-23, branch `settings-history`; Amendments), after 15: `GET /api/m/settings/history?group=&user=&from=&to=` and
  `GET /api/m/settings/groups/{group}/history` (ADR 0006 §8's route, on this ADR's cursor), both
  under `settings.view` with `access` excluded; the Settings tab and a *History* link in each
  settings page's header opening it filtered to the group. *Done*: per-key old and new text across
  revisions, keyset across groups, `access` absent; Vitest; screenshots.
- **17. `honeypot-hits`** (done 2026-12-23, branch `honeypot-hits`; Amendments), after 1 and 14: the `antispam` provider, its index migration, the Hits
  page and its member panel. *Done*: list and detail tests, `case` by number; Vitest; screenshots.

Order: 1, 3, 6 and 7 start together; 6b after 6, 6c after 6b, 6d after 6c; 12b after 6d and 12, 12c after 12b, 12d after 12c;
21 after 9; 22 after 21 and 5; 23 after 9; 24a after 9; 24b after 10; 24c after 24a; 2 after 1; 4 after 1 and 2; 5 after 4; 8 after 5; 9 after 8;
10 after 9; 11 after 1, 2 and 6; 12 after 11; 13 after 2 and 7; 14 after 5, 10, 12 and 13; 15 after
1; 16 after 15; 17 after 1 and 14. The scheduled unbans (§9), the leaderboard and the content
sections (§13) are amendments with their modules.

### Risks

- **Message content to more eyes than the log channel.** A log channel can be restricted to some of
  the staff; the dashboard shows every logged channel's deletes and edits to every staff member,
  private channels included (the maintainer's decision). The controls are `modlog.ignored_channels`
  and `message_log_ttl` (both admin-only), staff-only access and no export.
- **Reads aren't audited.** Who looked at which deleted message isn't recorded (§3); accepted, as a
  log channel's readers aren't either.
- **A broad text search on a busy month**: a scan of up to 31 days of `message_log`, bounded by the
  range rule and the 2 s statement timeout, which returns `too_broad`; a raid month with many more
  rows than the stated volume hits that sooner.
- **`pg_trgm` or a UTF-8 `LC_CTYPE` missing** on a non-standard Postgres: the migration or the check
  fails at start with the reason; `operations.md` names both.
- **The required-permission check** may refuse staff who use commands today without the matching
  Discord permission (P1); the six member-action commands are also hidden from members without it (P2).
- **No join method**: the gateway gives none; the member page links to Discord for a current
  member's invite, and invite tracking stays a later choice.
- **Attachment copies**: a disk the budget outgrows (the 2 GB floor pauses downloads), a raid's
  files crowding out older copies (per-author quota, the byte cap, the budget dropping unprotected
  files first), a harmful file kept (Remove file, and its hash refused afterwards), a wrong mount
  (the marker), a file served from our
  origin (sniffed types, an inline allowlist, `nosniff`, a sandboxing CSP), a download aimed
  elsewhere (host allowlist, public-address dialer, no redirects). Files deleted before a worker
  reaches them, or over the cap, have no copy and show Discord's link while it lives.
- **A void hides a strike**: Admin-only, reversible, audited, and the post says who and why.
- **The member cache** must be complete for member search and active timeouts; chunking at start
  fills it, and a member missing from it is still reachable by pasted ID.

## Amendments

- 2026-12-12, `hist-lists` (slice 1, where the code adds to the text above):
  - **`db.ErrReadTimeout`**: `db` imports no `webapi`, so `db.Read` returns its own sentinel for a
    statement Postgres cancels (SQLSTATE `57014` with the context still live: the timeout, or an
    operator's `pg_cancel_backend`; the wrapped error, which the log carries, says which). When the
    context has ended by then, the error wraps `ctx.Err()` and its cause instead, whatever Postgres
    said: pgx's default deadline watcher answers a context ending mid-query by closing the
    connection, not with a `57014`. The dashboard's error answer turns `ErrReadTimeout` into
    `webapi.ErrTooBroad`, logged at info (`api request too broad`); a handler may also return
    `webapi.ErrTooBroad` itself. `db.ReadTimeout` is the 2 s. `fn` gets the transaction as a
    `db.DBTX`; `READ ONLY` guards against a query that writes by mistake, not against `fn`.
  - **Cursors** are accepted only in `webapi.Cursor`'s own encoding: `DecodeCursor` decodes, then
    re-encodes and compares, so a missing, unknown, reordered or null member, padding or spacing is
    `bad_cursor`, as is a cursor over 512 characters. `Cursor` panics on a key that doesn't encode
    (a string key that isn't valid UTF-8, a time outside years 0 to 9999) or encodes over 512
    characters, and `DecodeCursor` on a key that isn't a non-nil pointer: bugs in the endpoint,
    which the recover middleware answers `500`.
  - **`Limit`**: `webapi.DefaultLimit` (50) and `webapi.MaxLimit` (100); plain digits, given once.
  - **Scale helpers** in `testdb`: `Scale` (skips unless `KEIKUN_TEST_SCALE`), `Seed` (`COPY` from a
    row function, then `ANALYZE`), `Explain` (`EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)`) and
    `ExplainGeneric` (the generic plan: the query prepared, `plan_cache_mode =
    force_generic_plan`, `EXECUTE` explained with the arguments as literals; inside a transaction).
    A `Plan` has `UsesIndex`, `SeqScans`, `RowsRead` (returned rows plus those removed by filter and
    index recheck, times loops), `Buffers` (shared hit and read blocks at the root) and the plan's
    JSON. `RowsRead` doesn't see index entries a scan walks past without fetching their rows (an
    index condition on a later column, checked inside the index); `Buffers` does, so a scale test
    bounds both. `make test-scale`
    runs the tests named `TestScale…`, one package at a time (`-p 1`: the server's tmpfs is RAM).
  - **Custom plans** (added with slice 11): `db.Read` also sets `plan_cache_mode =
    force_custom_plan` for its transaction, beside the statement timeout and in the same round
    trip (`set_config(…, true)` for both). pgx prepares every statement, and after five runs
    Postgres may switch it to a generic plan, which can't see a list's range or pattern: the
    31-day text scan ran serially at 800 ms as a generic plan against about 320 ms as a parallel
    custom one; the case search's generic plan read every match of a common word (52,942 rows)
    where the custom one read 232 (slice 4). History reads are few, so planning each costs
    little. Scale tests check the custom plan, which is what production runs; those that
    already checked the generic plan too keep doing so.
  - **`LC_CTYPE` check**: `TestDatabaseLocale` in `db` (the database's `datctype` is a UTF-8 locale
    and its encoding UTF8), not a check at start.
- 2026-12-13, `dash-ratelimit` (slice 3, where the code adds to the text above):
  - **One window for everyone**: a fixed minute that starts at the first counted request after the
    last one ended (or after the clock stepped back), as the public routes' counts; every user's
    counts and the overflow's go with it. `Retry-After` is the rest of that window, at least 1 s.
  - **In the gate, after CSRF**: `signedIn` counts the request once its session passed CSRF and
    before `seen_at`, the access recheck and naming the user for the audit row. A forged request
    isn't counted against its victim; a refused one asks Discord nothing and writes no
    `dashboard_audit` row, so the limit bounds the audit writes too (ADR 0006 §4's "refusals
    audited" excepts the `429`). It is logged instead, at info (`api request rate limited`:
    user, bucket, route), at most once per user (or the overflow), bucket and window. A request
    the limit let through counts though a later check (access, admin-only) refuses it.
  - **CSRF log throttle**: the failed CSRF check's info record is written at most once per user
    and window, on the limiter's counts, so a flood of forged requests can't flood the log. Sign-out (`sessionOnly`) isn't limited, so nothing keeps anyone
    signed in; a test gate (`SetGate`) isn't either.
  - **The file bucket's switch**: `webapi.RawOpts.Files` (copied to `Endpoint.Files`) moves a `Raw`
    `GET`, and the `HEAD` it answers, from the reads to the file bucket; on any other method the
    registration fails. Slice 12b sets it on `GET /files/{attachment}`.
  - **The overflow** counts all three buckets, like a user; a user first seen once 1,024 are counted
    stays on it until the window ends.
- 2026-12-13, `audit-dashboard` (slice 15):
  - **`Deps.Read`**: the dashboard's `DB` is a `db.DBTX`, and `db.Read` takes the pool, so `Deps`
    gains `Read func(ctx, fn func(q db.DBTX) error) error`, which `main` fills with `db.Read` on the
    pool; every dashboard list runs its queries inside it. `BindingLog` is a consumer interface
    (`BindingLog(ctx, guild, before, limit) ([]BindingEntry, error)`) that `main` fills from
    `binding.Store.Log` (its own `db.Read`), since nothing outside `main` imports `binding`.
  - **`GET /api/audit`**'s filters are each given at most once: `user` (one ID), `section` (a
    section's name), `failed` (`true` or `false`), `from`, `to`. The page's search field of the
    mockup isn't built: the audit has no `q` (§10).
  - **Dates become id bounds** before the scan, as cases' do (§5): the earliest and latest rows of
    the range through `(guild_id, at)`; the upper bound joins the cursor and rows below the lower
    one end the page, so the list query keeps a single bound on `id`. A second bound makes the
    generic plan pgx's cached statement can get expect a few rows and sort them, reading the whole
    table (seen at 400,000 rows). The guild is matched with `= ANY` of one element so it stays in
    the sort order: with `guild_id = $1` the planner walks the primary key and, past the bound
    server's oldest rows, reads every row of a server bound before. Plans under `make
    test-scale` (`TestScaleAuditList`, the bound server after another's rows and with few rows
    amid another's): every page through `dashboard_audit_id_idx` or `dashboard_audit_user_idx`
    reading at most the page, custom and generic. `section` and `failed` have no index of their
    own: a hit walks `dashboard_audit_id_idx` until a page is found (the page over the filter's
    share of rows); a section that matches nothing reads every row of the bound server, or the
    whole table in one sequential scan when the planner expects no match, bounded by `db.Read`.
  - **`binding_log` is read by guild** like every dashboard list (§3): `BindingLog(ctx, guild,
    before, limit)`, the dashboard passing the bound server, so a server bound before keeps its
    rows unread (ADR 0012). The table has no index on `guild_id`: a row per bind, adoption and
    unbind.
  - **No names yet**: rows carry user IDs; `people` (slice 2) adds names and member links. Until
    then a row's member ID filters the list by that member.
  - **`ApiError.retryAfter`** in the app carries a `429`'s `Retry-After`, for "Too many requests."
    with the wait counting down and Retry once it has passed. A failed refetch keeps the rows
    it had, under the failure.
- 2026-12-13, `hist-people` (slice 2, where the code adds to the text above):
  - **`people.Resolver`**: `New(people.Deps{Log, Now, GuildID, Members, REST})` over the client's
    `Caches` and `Rest`; `Member(id)` (one member from the cache), `Resolve` and `Members(q,
    limit)`. A hint without a name is no hint; a hint or a lookup's answer is `Left`. The 10
    lookups are the first 10 IDs left after the cache, hints and the LRU, in the order given;
    the rest come back unnamed and uncached, so the next call asks. The LRU's negative and
    failure entries are a `Person` with `Name` "".
  - **Detached lookups**: each lookup runs on a context detached from its callers
    (`WithoutCancel` plus its own 10 s, the wait for a slot and for disgo's bucket included), as
    the dashboard's access recheck does, and caches its answer; callers joining it (one
    lookup per user at a time) each stop waiting at their own 1 s budget. So a lookup a budget cut off isn't
    wasted: the next call finds it in the cache. A lookup that panics is logged at error and
    caches nothing. The budget is a context deadline started through an injected constructor
    (`context.WithTimeout` in production); its tests end that context themselves, and the
    injected clock dates the cache entries and the backoff only.
  - **The real bound on Discord lookups**: disgo serialises every `GET /users/{id}` on one
    rate-limit bucket (its lock is held for the request), so one lookup sends at a time (a
    semaphore of one, not §3's "2 in flight": a second slot would only wait at disgo's lock,
    where it can't see the backoff; one waiting at the semaphore checks it just before it
    sends). At most 32 lookups are in progress at once (waiting for the slot or sending); past
    that a call starts no goroutine and returns those people unnamed at once. A burst of
    unknown people is named a few per second, the rest on later calls from the cache.
  - **Discord saying stop**: a 429 disgo gave up on (a global 429 carries no bucket header, so
    disgo retries it back to back up to its 10 retries, then returns a `rest.Error`), or disgo's
    limiter returning `context.DeadlineExceeded` at once, with the context still live, because
    the bucket resets after the lookup's deadline (a full bucket, or a lookup that already
    spent most of its 10 s waiting for the slot). Either starts a 5 s backoff (no lookup
    starts; `Resolve` returns the rest unnamed), logged at info (`user lookups backing off`)
    once per backoff, so again every 5 s while demand continues; no warning per ID, nothing
    cached. ADR 0014 §3a's `restlimit` will cover global 429s for every caller; this backoff
    only stops the dashboard adding to one.
  - **Not on the gateway path**: `Resolve` may wait up to its budget, so it is never called
    from a gateway handler or chain step (ADR 0014 §1); its doc comment says so.
  - **`Person.Avatar`** is the CDN path without the extension: `avatars/<user>/<hash>`, or
    `guilds/<guild>/users/<user>/avatars/<hash>` for a server avatar, which wins; the app adds the
    format and size.
  - **Member search matching** reuses `extmatch.Normalize` (ADR 0011 §8) on both sides: format
    characters dropped, NFKC, case folded, Latin, Greek and Cyrillic accents stripped, words of
    letters and digits joined by single spaces; prefix and substring are tested on the
    normalised strings. No confusable mapping: a Cyrillic look-alike stays Cyrillic. A `q` with
    no letters or digits matches no member (the ID tier still applies). ASCII names are
    normalised in place into a reused buffer (the same result as `Normalize`, pinned by a test)
    and skipped when the normalised `q` isn't ASCII; non-ASCII names are normalised once by an
    `extmatch.Normalizer` (the same result as `Normalize`, pinned by a test, into reused
    buffers, without allocating) and remembered in a store bounded by bytes: 8 MiB counting
    key, value and 64 bytes of overhead per entry, a name whose key and value pass 512 bytes
    never stored. A full store takes nothing more and is never emptied mid-scan; it is
    emptied before a search that finds it has been full for an hour, so departed members'
    names age out. A search over more names than the store holds normalises the rest every
    time, without allocating. Nothing in the scan allocates but a stored name and a new entry
    in the best 25.
  - **Member search order**: within the prefix and the substring tiers, the shorter normalised
    name (in characters) first, then that name, then the ID, so an exact match leads.
  - **Search cost**, measured over disgo's own member cache (`BenchmarkMembers`, 50,000 members,
    every one matching, Ryzen 7 5800XT on a shared host at load average 26 to 36, so these run
    high; recorded, not asserted): all ASCII names about 54 ms and 65 KB a search; one member
    in five with non-ASCII names about 55 ms and 63 KB once their names are stored; a non-ASCII
    `q` over that cache about 48 ms and 54 KB; every member with three non-ASCII names (150,000
    names, 88,097 of them stored, the store full) 175 to 210 ms and 10 KB, 38 allocations. At
    a lower load on the same host the first three measured 5.5 to 10 ms. Most of it is disgo's
    map-of-maps iteration copying each `discord.Member`. **Lock hold**: disgo's member cache
    holds its read lock for the whole scan, so that time is how long a search holds the lock
    that the gateway's member writes (joins, updates, leaves) wait on; the dashboard's
    per-user rate limit (slice 3) bounds how often.
  - **Memory**: the LRU (5,000 people, about 1 MB) and the normalised-name store (8 MiB) are
    rows in ADR 0014 §7's memory picture. Its constraint (no new module or queue adding a row
    before G9 and G9b) was judged not to apply: `people` is neither a host module nor a queue,
    and both rows are bounded in count or bytes.
  - **The departed tier folds differently**: `Departed.Search` (slice 13) matching with `ILIKE`
    folds case by the database's `LC_CTYPE`, without NFKC, accent stripping or the word split,
    so `cafe` wouldn't find a departed `Café` that the in-server tier finds. Slice 13 should
    store `extmatch.Normalize` of each name in its own column when it writes the row (Go
    computes it once, at write time), index that column with the trigram GIN, and search it with
    `Normalize(q)` (`ILIKE`-escaped), so both tiers match alike; the three-character rule then
    counts characters of the normalised `q`.
  - **An ID in `q`** is 17 to 19 ASCII digits without a leading zero and at most `math.MaxInt64`
    (IDs are `BIGINT` in the database), bare or as a pasted mention `<@id>` or `<@!id>`. Such a
    `q` is searched as a name too, and each person shows once. The ID's person is the member
    cache's, else `Departed.Last` as a hint to `Resolve` (so the LRU, then Discord), else unnamed:
    an ID nobody knows still gives a row (name "", `left`), so a pasted ID can always be opened.
  - **`Departed`** (the slice line's "no-op until 9" is slice 13, `member-api`, which wires it) in
    `dashboard.Deps` is `Search(ctx, q, limit) ([]people.Person, error)` and
    `Last(ctx, id) (people.Person, bool, error)`; nil is the no-op until slice 13 wires `modlog`'s
    store. `Search` is asked for 25 only while members left room, and its results are cut to what
    is left after anyone in the member cache is dropped. Its errors fail the request (`500`, or
    `422` `too_broad` for `db.ErrReadTimeout`). `People` is required in `Deps`.
  - **`q`**: `webapi.Text` (trimmed, valid UTF-8, no control characters (NUL included), 1 to
    `webapi.MaxText` (100) characters, given once, else `400` "Search must be 1 to 100
    characters.") and `webapi.Params` (an unknown parameter is `400` "Unknown parameter:
    <name>."), for every list to come; a missing `q` on `/api/members` is `400` "Search
    required.". `Members` is `{"items": [Person]}`, not a `Page`; the route is a read for the
    per-user rate limit (slice 3). `Person`'s TypeScript is `web/src/api/gen/people.ts`.
- 2026-12-13, `attachment-store` (slice 6b):
  - **`addrfilter`**: extrepos' dial address filter moved to a shared leaf package, as the code
    standard asks of code two features need; `RefuseMapped` refuses IPv4-mapped addresses outright
    for §16, extrepos keeps judging them as IPv4. Nothing else in extrepos changes.
  - **The store** is `modlog.AttachmentStore`: `OpenAttachmentStore` refuses with a sentinel each
    (`ErrAttachDirUnset`, `…Missing`, `…NotDir`, `…Foreign`, `…NotWritable`), probing at open with a
    temp file so a read-only or foreign-owned volume is found at start; `Create` gives a `TempFile`
    (`Write`, `Reset` for the retry, `Commit`, `Discard`); `Record` writes `too_large`, `skipped`,
    `failed` and `gone` rows; `evict` deletes a hash's stored rows, then its file, under its lock. A temp
    file lives in the subdirectory its own random name picks (the hash isn't known while it is
    written) and is renamed across. Every open goes through an `os.Root` on the directory, so a
    planted symlink can't lead outside it; directories `0700`, files `0600`. The content type is
    sniffed by the store at commit, from the first 512 bytes.
  - **Commit outcomes**: an attachment that already has a row is `ErrCopyExists`, nothing changed (a
    file the commit had just linked is unlinked again). An insert that fails after the link keeps
    the file: the insert may have committed (a connection lost after `COMMIT`), and a file no row
    names is the start sweep's to delete, where a stored row without its file would be shown.
  - **Totals** are the files on disk the store linked and hasn't unlinked: counted at the link,
    whatever the insert returns, lowered at the unlink, so a failed insert followed by a dedupe and
    an eviction can't leave them off.
  - **The directory**: a read-only filesystem counts as not writable, like a permission error. A full
    one (`ENOSPC` from the open's write probe) still opens: eviction and serving have to work on a
    full disk, and 6c keeps them working there while the disk floor (6d) pauses downloads. The
    root is synced after every subdirectory check, not only after a create, since another worker
    may have created it and not synced it yet.
  - **Bounded locked section**: the statements under a hash's lock run under the store's own 5 s
    deadline, started once the lock is held (the wait for it grows with every commit of one file
    queued ahead, as in a raid, and isn't the database's time) (`db.Bound`, ADR 0014, isn't on main yet; the store moves to it when it lands). No
    caller may hold a transaction across a store call or call it from a gateway handler (the type's
    doc says so).
  - **The per-hash locks** are held across the database and the filesystem, as §16 decides: an
    exception to the code standard's rule for state mutexes, which they aren't.
  - **Settings** are whole numbers: `attachment_max_size` in MB, `attachment_budget` in GB.
  - **The fetch**: the URL's host must be exactly one of the two, with no port written (`:443`
    included); the dialer resolves the host itself and checks each address before dialling it (an
    IPv4-mapped answer, as the resolver gives for a hosts-file entry, is unmapped first, so the
    address dialled and checked is the IPv4 one), IPv4 answers before IPv6, each dial limited to
    5 s so an unreachable IPv6 route doesn't use up the attempt, and the socket's `Control` checks
    it again with the port (443 only), refusing any IPv4-mapped address. A refused address is the
    error only when no address passed the filter; otherwise the connect failures are, so a reset
    is retried. Compression is off and a
    response with a `Content-Encoding` is refused, so the bytes stored are the file's. Transient,
    retried once: the attempt's 30 s deadline, a reset connection, any read failure after a `200`
    (a cut body, an HTTP/2 stream error), `429`, `5xx`; `404` is
    `ErrAttachGone`; anything else, a refused address, a TLS failure or the disk failing while
    writing, is not retried.
  - **Wiring**: `MODLOG_ATTACHMENT_DIR` is read (an absolute path); the store is opened and the
    client built in 6c, with the workers, and 6d puts the sweep before them.
- 2026-12-13, `messages-api` (slice 11, where the code adds to the text above):
  - **Both id bounds in the query, the guild matched with `=`**: a list's range becomes id
    bounds first, both ends through `MessageLogCutoff` (the purge's own query: the first id
    recorded at or after a time, on `message_log_at_idx`; `max(id) + 1` past every row), not
    per guild: ids are one sequence. The lower bound stays in the statement (`id >= from_id`),
    since kind and text are row filters and a text that matches nothing must stop at the range's
    start; the audit's single bound would scan to the table's start. With two bounds the audit's
    `guild_id = ANY` and `ORDER BY guild_id, id` make the generic plan sort the whole range, so the
    guild is matched with `=` and the order is `id DESC` alone: the newest page, a kind and a text
    search walk `message_log_pkey` backward (§6 names `message_log_guild_idx` for the newest page;
    with one server's rows the planner prefers the primary key, both in id order), at most a page
    for a page and the range's rows for a text search. A server bound before costs at most its rows
    inside the range, and its rows age out with `message_log_ttl`.
  - **Repeatable `author` and `channel`**: at most 25 each (`MaxFilterIDs`, the member search's
    page), `400` past it; repeats dropped. Each author's (or channel's) newest rows come from
    its index under `LATERAL`, at most a page each, then the newest page of those, so a page
    reads at most a page per value. Author and channel together go through the author index with
    the channels checked on each row; `message` uses its index with every other filter on the row.
  - **The range rules**: without `from` the range is the 7 days (`DefaultRangeDays`) before `to`,
    or before now without it, shortened to the retention if that is shorter, so a 1-day
    `message_log_ttl` still has a default; `message` has no default (any date) but honours an
    explicit range. The length is `to` (or now) minus `from`: more than `message_log_ttl`, or
    with `q` more than 31 days (`MaxTextRangeDays`), is `400` `range_too_long` ("Date range too
    long: at most N days."). `from` must be before `to`. `kind`, `from`, `to`, `q`, `message`,
    `before` and `limit` are each given once.
  - **Wire types** (`modlog/api.go`, `web/src/api/gen/modlog.ts`): `Messages` is `items`,
    `next` and `people` (a `webapi.Page` can't carry the map, so the three are spelled out);
    `MessageFile` is the cached attachment without `proxy_url` (the app never uses it, §6) plus
    `expiresAt`, from the `ex` parameter as hex Unix seconds, `null` without one or when it
    doesn't parse. `afterAttachments` is `null` for a delete (a pointer: the API's encoder writes
    a nil slice as `[]`). `GET /channels` answers `{"channels": [...]}` in the settings channel
    picker's shape (`id`, `name`, `type`, `position`, `parentId`), by position, ignored and log
    channels out by the channel rule, no viewer filter.
  - **Hidden channels** (the maintainer's call: `ignored_channels` is the privacy control): every
    list leaves out the rows of the channels the channel rule refuses as the settings are now
    (`modlog.ignored_channels` and the four log channels), so rows recorded before a channel was
    ignored or made a log channel are hidden while it stays so, and shown again once it isn't. In
    SQL on all four queries, `channel_id <> ALL($hidden) AND coalesce(parent_id, channel_id) <>
    ALL($hidden)`: a thread is hidden by its own ID and by its parent's (a `NOT (… OR parent_id =
    ANY …)` form would drop every row without a parent, its `NULL` making the whole test `NULL`),
    and the set is sent as an empty array, never `NULL` (`<> ALL(NULL)` hides every row). A
    hidden ID in `channel` is dropped in Go; asking only for hidden channels answers an empty
    page without a query. Cost: a page reads at most a page plus the hidden rows inside its
    range; with every channel hidden, the range's rows (a sequential scan in the custom plan).
  - **Retention on every path**: every list starts no earlier than now minus
    `message_log_ttl`, `message` and explicit ranges included, so rows the hourly purge hasn't
    reached are never read.
  - **Smaller rules**: `expiresAt` is `null` more than a year ahead (a far-future `ex` such as
    `ffffffffff`, year 36812, would fail the page's encoding); a cursor at or below id 0 is `400`
    `bad_cursor`; an ID parameter given more than 100 times, repeats included, is refused before
    deduplication; `channel` with a thread's own ID matches nothing (threads are found under
    their channel). `GET /channels` lists every channel type that holds recorded messages: text,
    announcement, forum, media, voice and stage (their text chat).
  - **The 31-day text range, measured** (`TestScaleMessagesList`, 1,000,000 rows at 11,000 a day,
    texts averaging about 185 bytes with one in a hundred at 3,000 characters, Ryzen 7 5800XT at
    load 7 to 12): a text that matches nothing over 31 days reads 343,386 rows in 300 to 340 ms
    as a custom plan (two parallel workers), 800 to 850 ms as a serial generic plan; over 7 days
    80 to 100 ms and 185 to 205 ms. With db.Read now forcing custom plans (slice 1 amendment),
    a mini PC three to four times slower takes about 0.9 to 1.4 s for 31 days, inside the 2 s
    timeout, so `MaxTextRangeDays` stays 31. If parallel workers aren't free the scan runs
    serially (about 2.4 to 3.4 s there) and answers `too_broad`.
  - **Wiring**: `modlog.New` takes `Pages` (the bound server, `db.Read` on the pool, the `people`
    resolver); `main` builds the resolver before the modules, whether or not the dashboard is
    on (it asks Discord nothing until a page needs a name), and lists `modlog` as a section when
    it is built, before Settings in the navigation (§2's order). The app lists it once slice 12
    adds its page (slice 4: the shell lists only sections it has pages for). Follow-up: `modlog.New` has ten
    parameters; a `Deps` struct, as `dashboard` and `people` take, would read better.
- 2026-12-13, `cases-web` (slice 5, where the code adds to the text above):
  - **Shared list parts**: `src/app/list.tsx` holds what every list page uses: `FilterBar` (the
    search and Filters on one row, then the chips and Clear, the form inline or in a sheet),
    `Field`, `DayInput`, `isId`, the day helpers, and `ListState`'s `lineText` (the page's words
    for a code in `lines`). `src/app/people.tsx` holds how people show (`PersonName`,
    `PersonAvatar` with the initial when the image fails, `useNames`, `usePeopleCache`) and the
    one `MemberPicker` (a `max`), which the Messages page's author filter uses too; the avatar
    URL is `personAvatarUrl` in `avatar.ts`. Messages, Cases and Audit share the bar, so their
    chips sit on a row below the search.
  - **The search** is its own field before Filters, sent on Enter; it isn't a chip, so Clear keeps
    it. A short search (no run of 3 letters or digits, no member, not both days at most 90 days
    apart) isn't sent: the page says "Short search: add a member or a range of 90 days at most.",
    the same line for the server's `query_short` (through `lineText`).
  - **People filters are bounded**: `member` and `moderator` take at most 25 people each
    (`mod.MaxFilterIDs`, as the Messages page's authors), past it `400` `bad_request`; the app keeps
    the first 25 of a link and its picker says "Max: 25" once full.
  - **Chip names** come from the people of every page loaded (each kept in the query cache under
    `["person", id]`, as a picked person is), else, once the list has answered, from the member
    search with the ID as `q` for the first 5 unnamed chips only; the rest show their ID.
  - **Dates** apply once a valid day has stayed for 400 ms (`DayInput`), on the audit page too.
  - **Names link to the list**, filtered by that member or moderator, until the member page
    (slice 13) exists; the case page's member name is plain, with **All cases** beside **Jump**.
    The case page's back link returns to the list with the filters it was opened from (router
    state, so a shared link to a case goes back to the unfiltered list).
  - **Labels**: sources read Command, Anti-spam, Audit log and Dashboard; an expiring case shows
    "Ends in …" or "Expired" under its action; running timeouts' chip is "Timeout: Active".
- 2026-12-13, `cases-search` (slice 4, where the code adds to the text above):
  - **Wiring**: `mod.New` takes a `mod.Section` (`GuildID`, `People`, `Read`: `main`'s `db.Read` on
    the pool), and the module is listed as a section while it runs, after Messages and before
    Settings; `API` refuses a zero `Section` (the dashboard fails to start). The app lists only
    sections it has pages for, so Moderation stays out of the navigation until slice 5 (a general
    rule of the shell: no "Unavailable" entries).
  - **One query per walked index**, chosen in this order: members (`cases_target_idx`), a text that
    isn't short (the trigram index), moderators, actions (`Active` is `action = 'timeout'` there),
    else the `(guild_id, number)` key; every other filter is checked on each row. A set (members,
    moderators, actions) is walked one value at a time (`unnest` with a `LATERAL` subquery, each
    stopping at a page) and merged. Sets aren't capped: the dashboard's 16 KiB header limit bounds
    them (700 members read 2,800 rows, 21 moderators 462). Both number bounds of a date range stay in
    the query, and the range's times are checked on each row too, so no case opened outside it is
    returned. The guild is matched with `=`, since every index here leads with it.
  - **Active's window**: the walk starts at the first case opened in the last 29 days (database
    clock, through `cases_created_idx`), folded into the lower number bound with a date range's, so
    every query has it; no case in the window is an empty page. Discord ends a timeout within 28
    days; the extra day covers the skew between the bot's clock (expiry) and the database's. The
    bound assumes `Active` covers timeouts only and must go if it ever covers temporary bans. No
    `CHECK` enforces the 28 days.
  - **Short text**: a text without a run of 3 letters or digits (`ab`, `---`, `a b`; pg_trgm makes
    trigrams only from such words, so the index has nothing to look up) needs a member, or both
    `from` and `to` at most 90 days apart (`from` alone is refused, so the rule needs no clock).
    `Filter.Check` refuses it before any transaction opens: `400` `query_short`.
  - **Wire types** (`mod/api.go`, `web/src/api/gen/mod.ts`): `Cases` is `items`, `next` and
    `people`; `CaseRow`'s reason is its first 200 characters (a base character and its combining
    marks count as one) with line breaks, tabs and other control spacing as spaces and `…` right
    after a cut; `Case` carries `jumpUrl` (`""` without a post), nullable `reasonEditedBy`,
    `reasonEditedAt`, `auditEntryId`, and `extra` as recorded; the `id` and `guild_id` columns stay
    internal. `active` is left out until something keeps the column up to date (it is never set
    false). `actions` is `[]` until the action slices (8, 10, 21) add theirs. `voided` (filter, row
    and detail) waits for slice 21's columns: until then it is an unknown parameter.
  - **`SourceDashboard`**: the constant, `cases.Sources()` and the widened `CHECK`; the post's
    `via dashboard` footer comes with the first dashboard action (slice 10). The deployed database
    had no case violating the new `CHECK` (its `cases_source_check` held only `bot`, `audit`,
    `antispam`).
  - **Plans** (`TestScaleCaseSearch`, 250,000 cases after a former server's 50,000; custom plans,
    inside `db.Read`; rows read): newest, a cursor 200 pages deep, a date range, a moderator and an
    action 51 each; a member 5, and 5 with a short text, `---` or `a b`; the bounds' lookups 2 each;
    running timeouts 52, the page past the oldest running timeout 183, the bot's running timeouts
    105; a rare text 60; a common text (one reason in five) 232; a text with a month's range 60;
    `source=dashboard` 2,546 (one case in fifty); 9 actions 405; 21 moderators 462; 700 members
    2,800; `---` over 90 days with no match 27,000 (every case of the range).
- 2026-12-13, `messages-web` (slice 12, where the code adds to the text above):
  - **Member and Cases wait**: neither the member page (slice 14) nor the cases list (slice 5)
    exists yet, so entries have no Member or Cases link; an author's name filters the list by
    them until slice 14 makes it the member link. Slices 5 and 14 add the two links.
  - **Grouping** runs over the loaded pages in order: one author's consecutive entries share a
    header while each is within 7 minutes of the one before and on the same local day; an
    entry without an author (an uncached delete) always stands alone, since it may be anyone's.
    Times are the row's `at`, which can run out of step with `id` (a bulk delete across
    midnight), so a day may get a second divider; days and groups are keyed by their first
    entry's `id`. Each entry's view (Diff, Before, After; a text expanded) is kept by entry while
    the log is shown, so it survives the groups being rebuilt around it.
  - **The diff** tokenizes with `Intl.Segmenter`: words as it finds them (CJK and Thai by word),
    whitespace runs, and everything else grapheme by grapheme, so ZWJ, skin-tone and flag emoji
    stay whole. It trims the common prefix and suffix and runs Myers on the rest up to 500
    edits; past that the changed middle shows as removed and added whole. Over 4,000 characters
    a side there is no diff and the entry opens on After. Added text is underlined as well as
    green, both sides carry a screen-reader "removed" or "added", and a whitespace-only change
    shows ↵, · or →.
  - **Attachments in an edit's diff view**: the files after, plus the files before that the
    edit dropped, struck through.
  - **History** (the maintainer, 2026-12-13): every entry, deletes included, links to
    `?message=`, which shows that message's rows alone.
  - **Search matches** are marked in the shown text, case-insensitively as `ILIKE` matches
    (JavaScript's simple case folding); a long text with a match starts expanded. The server
    searches the stored text, so a mention matches as `<@id>`, not as the name shown.
  - **The 31-day rule in the app**: a search whose From (to To's end, or now) spans more than
    `MaxTextRangeDays` isn't sent; the page says "Search: at most 31 days.". Both sides measure
    the range in hours between the same instants (the app sends local midnights), so they
    agree; a range across a clock change is an hour off 31 × 24 h, the documented edge. The
    server's `range_too_long` (the retention) shows its message. `ListState` takes the codes
    whose server message is shown as one line without Retry.
  - **`from` and `threads` on `Messages`** (an addition to slice 11's wire type): `from` is the
    range's start the list used, so the app labels the default range from it ("Last 7 days", or
    the retention when shorter; hidden when To or `message` is set); `threads` names the page's
    threads and forum posts the channel cache holds, shown beside their channel (an archived
    thread the cache lacks shows the channel alone).
  - **Mentions** (`<@id>`, `<#id>`, custom emoji) read as Discord shows them when the page can
    name them (the page's `people`, the logged channels); others stay as written.
  - **Rendering**: entries and groups are memoized on the page's rows, names and filter string,
    so opening Filters or typing doesn't rerender the log; avatars load lazily. Attachments carry
    no width or height (the message cache doesn't keep them), so image previews reserve no box.
  - **Refetching**: the list isn't refetched on window focus (an infinite query refetches
    every loaded page); `useList` takes that switch. Date fields, here and on the audit page,
    commit 0.4 s after the last change and replace the history entry.
  - **Shared helpers**: `useList` takes the page type (`Messages` carries `people` beside
    `items` and `next`), and the audit page's day helpers, the date field (`DayInput`) and
    `isId` (an ID the API takes: no leading zero, at most 2⁶³−1) moved to `list.tsx`.
- 2026-12-13, `member-api` and `member-web` (slices 13 and 14, one branch):
  - **`names_folded`** (migration 00023, owner `modlog`): §7's name index on the raw names would
    let the two tiers of the member search disagree (the in-server tier folds with
    `extmatch.Normalize`), so each row stores its names folded by that function when written, and
    the trigram index moves onto the column. `Search` folds `q` the same way and needs a run of 3
    letters or digits after folding (as the case search's text). Older rows are backfilled in Go
    with the same function, as extrepos fills its search columns after migration 00022: the
    column is NULL until written, a partial index holds the rows left, and the hourly purge job
    writes them in batches of 5,000 until none are; the old name index is dropped before any row is
    written. A search of people who left past the read timeout drops that tier and returns the
    members found.
  - **Left**: the header says **Left** only when a row other than a ban or unban records the
    person; else **Not in server**. A member the cache hasn't loaded yet reads as not in the
    server: the client gives no signal that the member request has finished.
  - **Measured** (`TestScaleMemberEvents`, 750,000 rows of the bound server plus 50,000 of another,
    realistic name lengths, a display name for 60 % and a nickname for one in seven): rows read on
    `member_events_user_idx` 74 for a person with 5,100 rows (newest page of 51), 73 at a deep
    cursor, 9 for an ordinary person, 1 for the newest names, 2 for whether they were a member; 0
    on `member_events_unfolded_idx` once the backfill is done; on `member_events_names_idx` 6 for a
    rare name, 0 for no match, and 252,735 (186 ms) for `kai`, contained in 236,848 rows' names:
    `DISTINCT ON` a person must read every match. Under the 2 s timeout at this size; a busier
    server's common 3-letter search becomes `too_broad`. **Sizing corrected**: 266 B a row (table
    129, the user index 50, the name index 42, the time index and primary key 22 each), 203 MB at
    800,000 rows, against the ~250 B estimated.
  - **The merge** is one query (`MemberTimeline`), inverted from §7's sketch: `kicked` and
    `banned` rows are returned as themselves, and a `left` row is dropped (`NOT EXISTS`) only when
    it is the leave nearest to a `kicked` or `banned` of the person within 60 s. Each audit row
    hides at most one leave, so a kick and a later ban near one leave both show, a second leave
    after a rejoin stays, and the order, the keyset cursor and the time shown are all the row's
    own `(event_at, id)` (a softban's ban, unban and leave within a second stay in order). Decided
    per row, so a page boundary never splits a pair.
  - **Case links**: one `cases.Service.Search` a page (`Targets` the person, `From`/`To` the page's
    span widened by 60 s), not a query per event on the target index; each event takes the nearest
    case within 60 s whose action matches (`kicked`: `kick`; `banned`: `ban`, `tempban`, `softban`;
    `unbanned`: `unban`, `softban`). `modlog` imports `cases` (a shared service) for its types;
    `Pages.Cases` is a consumer interface `main` fills with the service.
  - **`/api/audit`** answers `Audit` (`items`, `next`, `people`) instead of a bare page, so the
    audit names its members and links them to the member page like every other list.
  - **`memberPanels`**: `{id, title, place, order, component}`, `place` `header`, `side` (desktop
    left column) or `main` (right), `order` default 100 then section name; the component gets
    `userId` and `hasSection(name)` (a section module importing the shell's session would be an
    import cycle, and the timeline needs it to link cases only when Moderation is listed). A later
    section (levels, notes) adds an entry and nothing in the page changes. The page wraps each
    panel in its own error boundary; without a header panel the title is the person's name.
  - **Names link, no longer filter**: a person's name in the case list, a case, the Messages log
    and the audit opens the member page (where All cases and All messages filter); the lists'
    Filters keep the member filters.
  - **Not built here**: the Active and Hits panels (§8's table). Slice 10 (`/active`) isn't built,
    and anti-spam has no hits list endpoint with a member filter; both plug into `memberPanels`
    when they land.
  - **Phones**: `useIsMobile` starts from the window's width instead of false, so a phone mounts
    the tabs directly instead of mounting the desktop columns (and every panel's fetch) first.
- 2026-12-13, `access-core` ([ADR 0018](0018-access-control.md) slice 1): **`missing_capability`
  replaces `admin_only`.** A section's `Cap` is required on every route of the section, and
  `/api/me` lists `caps` and each section's `cap` instead of `adminOnly`; the Admin-only routes name
  capabilities instead (Binding `dashboard.setup`; void `mod.cases.void`, Remove file under
  `modlog.messages`, when they land), and the separate member-cache read with its `503
  member_unknown` goes: permissions are checked on the session's member.
- 2026-12-13, [ADR 0019](0019-dashboard-first.md) (dashboard first): **staff open mod actions from
  the dashboard.** §1's exclusion is lifted; slices 24a `mod-warn-web`, 24b `mod-timeout-web` and
  24c `mod-remove-web` add warn, note, timeout, kick, ban, softban and unban to the member page and
  the case page on slice 9's core, the actor being the session member and Prepare following §11's
  order, each recording a case. Slice 9's dashboard actor is the session member too, not a
  member-cache read.
  Slice 16 also serves the per-group history route and a *History* link on each settings page.
- 2026-12-22, [ADR 0025](0025-moderation-tools.md): the actions, regrouped, with temporary bans,
  channels and native cases.
  - **Slices**: ADR 0025 slice 1 `mod-core` replaces 8, 9 and 24a; its slice 2 `mod-members-web`
    replaces 10, 24b and 24c. 21 and 22 follow slice 1. 23 is done: `cmdsync` derives the picker's
    visibility from the capability (ADR 0018 §6).
  - **§5, §9, routes**: one route per member action, `POST /members/{user}/{action}`. `POST
    /cases/{n}/untimeout` and `POST /active/{user}/untimeout` aren't built; a case page calls the
    member route.
  - **§9**: `GET /active` becomes `GET /active/timeouts`, `/active/bans` and `/active/channels`.
    Pending unbans have *Unban*, which is the member route; locks have *Unlock*.
  - **§11, Prepare**: "never Discord" gets two exceptions. On the dashboard the target is always
    fetched (`GetMember`), never read from the cache, which can be stale or incomplete; and a purge collects its messages in `Prepare`, after the deferral. "The staff
    rule" in the order of checks is the capability (ADR 0018).
  - **§11, results**: `502` `discord_failed` ("nothing done") only for a definite refusal
    (`discorderr`); a call without a clear answer is `502` `discord_no_answer`. Channel actions may
    answer `200` `{running: true}`.
  - **`active`** of a case is kept up to date for `tempban` cases only. The `active` list filter still
    means running timeouts, so its 29-day window stands.
  - **Source `audit`** gets its writer: native bans, unbans, kicks and timeouts open cases (ADR 0025
    §9), shown with the time of their audit entry. New source `expiry`: a temporary ban's end.
- 2026-12-22, [ADR 0029](0029-live-dashboard.md) (live dashboard): **lists are live** (§3, §14) from slice `live-lists`. A
  newest-first list refetches its first page only; new rows go in when nobody is reading, else a
  "3 new" button offers them. *Load more* and keyset pages are unchanged.
- 2026-12-23, slice 17 `honeypot-hits` (§12):
  - **One route**: `GET /hits` has the text and the files on its rows, so there is no `GET
    /hits/{id}`: a list of tens to hundreds is read by its text. Its people come as in every list.
  - **Filters** `member`, `case`, `from` and `to`; `shadow` and `failed` are badges on the row, not
    filters.
  - **Files** show as the message log shows them, from Discord's link until it runs out. Attachment copies (§16, ADR
    0018 §8) aren't built, so neither is a hit's file route. A hit now stores each file's type,
    which decides whether an image previews; `LinkExpiry` moves from `modlog` to `cdnfetch`, and the
    app's message text and files to `web/src/app/message.tsx`, for both pages.
  - **The case page links** to its hit (`/m/antispam/hits?case=<n>`), when `extra` names a honeypot
    message and the viewer holds `antispam.hits`.
  - **The section's capability** stays `dashboard.use`, for the notice preview of the settings page,
    and the hits route needs `antispam.hits`. The app's `Section.cap` hides the entry and the pages
    from anyone without it. The section is listed in every mode of anti-spam, before Settings.
  - **The member panel** has the 5 latest hits and asks every 30 s, not 10: the member page reads
    close to its limit of 48 a minute.
  - **Content** (§4) shows in the list and the member panel, not on a detail page, and hits don't
    expire: `message_log_ttl` doesn't reach them.
  - **Indexes**: no `(guild_id, id DESC)`: with one server to a database the list reads the primary
    key. `(guild_id, user_id, id DESC)` replaces `(guild_id, user_id)`: a member with 3,000 old hits
    of 100,000 took 97,051 rows a page, now 51. From and To have none.
  - **App messages**: a hit keeps the user-installed app and a failed delete of its message (not in
    `error`, which the ban counter reads), and the page shows both as the alert does.
- 2026-12-23, `audit-settings` (slice 16), with restore:
  - **One route**, `GET /api/m/settings/history?group=`: the per-group `GET …/groups/{group}/history` of
    ADR 0006 §8 isn't built, since the *History* links open the tab filtered to the group. Rows name
    their groups, settings and people; `via` is `seed`, `cli` or `dashboard`, the ways a group is written.
  - **Who** (§4, §10's "staff"): `settings.view`, as the settings pages. The tab belongs to the settings
    section (`Section.auditTab`, like `memberPanels`), so it shows with the section, also to a viewer
    without `dashboard.audit`.
  - **Values are worded**, not `FormatText`'s text: labels, names, and for a list the entries that went
    and came. A channel the viewer can't see is its ID, as on the settings pages. A revision's
    predecessor is the row before it, whatever its number. Removed groups, settings and choices show as stored.
  - **No index**: rows are picked by the primary key's guild prefix and sorted by `(at, grp, version)`;
    a few thousand revisions at most.
  - **Live** ([ADR 0029](0029-live-dashboard.md) §4): a `useList`, its rows told apart by group and
    revision and ordered as the server orders them.
  - **Restore**: no ADR described going back to a revision; the operator asked for it on 2026-12-12.
    There is no restore route. *Restore* opens the group's form with the revision's values as unsaved
    changes (`GET /groups/{group}/revisions/{revision}`), and *Save* is the ordinary `PATCH`: its
    validation, version check, capabilities and new revision. The form marks each change, so it is the
    preview. A value no longer valid is filled in as it was and refused on save; settings that are gone, of
    another kind now or read-only for the viewer keep their value and are named. A *Reload* onto a newer
    revision works out the restore again, without what was taken back by hand. Offered with
    `settings.<group>`; not for `modules` and `filing`, which other forms edit.
  - **Secrets**: no setting holds one (they are environment variables or tables of their own), and the
    history shows only what the settings pages show.
- 2026-12-24, `attachments` (slices 6c, 6d), the copies themselves:
  - **Off by default**, not on once the directory is set: compose sets the directory for everyone, so an
    upgrade would have begun to keep members' files unasked. Migration 00065 turns a stored `true`, the
    old default, off.
  - **No `protected_until`** (dropped by migration 00064). A copy is kept exactly while a `message_cache` or
    `message_log` row of its message lists its file; the hourly purge asks that of every copy, after it
    has purged both tables. So the delete and edit writes stay as they are, a download that ends after
    the delete needs no second look, a changed `message_log_ttl` moves copies and rows alike, and a file
    is never kept without a message to show it on. Cost: one pass over the copies an hour, by primary key
    in batches (some 45,000 rows at 7 days).
  - **Eviction** takes the files of no logged message first, then the oldest by newest attachment, as before.
  - **Nothing is copied without a dashboard**: nothing could show it.
  - **The switch and the channel** are read again when a file's turn comes, and after its wait for the byte
    bucket: turning copies off or ignoring a channel also stops what is queued.
  - **A file taken off a message is an edit** (§6): it gets a row and a post, with the text as it was too, so
    its copy is kept as long as a deleted message's. Told by the attachments' IDs: the signed URLs differ from
    event to event. Without this, taking the file off was the way round the copies.
  - **Deletes that fail half-way** (the rows gone, the file not) are noted in memory by hash, and every
    purge deletes those no stored row names; a crash is the start sweep's. A file that can't be deleted stops
    neither the purge nor eviction, and eviction doesn't count it: on a disk gone read-only it would drop every row. An entry the sweep can't delete is
    logged and passed over, and a sweep that fails shows on the health row.
  - **The start's re-enqueue** looks no further back than when the copies were switched on, by the settings'
    history: files posted while they were off are never fetched.
  - **Only the files a message is sent with**: Discord lets an edit take files away, not add them.
  - **`forwarded`** marks a forwarded message's files in `message_cache`, so the start's re-enqueue leaves
    them out as `onCreate` does.
  - **Logging Off** runs no purge, for copies as for the cache and the log.
- 2026-12-24, `attachments` (slices 12b to 12d), showing them:
  - **Served** only while the message list would show an entry that lists the file: a `message_log` row alone
    isn't enough. So the retention and the hidden channels (§4) hold for files too, at once.
  - **`no-store` stays**, not `max-age=86400`, and `RawOpts` gains no `CacheControl`: a file removed, or whose
    channel was hidden, must not open from a browser's cache. Cost: the bytes again on every visit.
  - **`copy`** is `{state, url, size, kind}`: `kind` (`image`, `video`, `other`) instead of the type, so that the
    list of types shown in the page is the server's alone.
  - **Remove file** is the capability `modlog.files.remove`, not `r.Admin()` ([ADR 0018](0018-access-control.md)),
    Administrators by default. The next purge finishes one cut
    short between the rows and the file.
  - **The delete post** has a *Copies* link to the message's page when a copy is stored, read in the delete's own
    statement; so has the post of an edit that took a file off. No upload again, and nothing on bulk deletes, whose post has no message to link.
  - **A file taken off** by an edit is marked *Taken off* in the diff view, besides being struck through.
  - **A copy the browser can't show** (a codec it lacks, a failed load) stays a download, not *Expired*: the bot
    has the file.
  - **Left out**: copies on the honeypot hits page (§12, ADR 0018 §8): a hit's message is deleted, so Messages shows
    its files.
- 2026-12-24, `delete-member-data`: **Delete data** on the member page (§8), as [dashboard.md](../dashboard.md#delete-data) lists it.
  - **One transaction** over all tables, in the request: no job, no request to keep. Each package has a
    `DeleteMember` for its own tables, a function and not a module's method, as an Off module isn't built.
    Rows of every server the database holds go.
  - **Its own capability**, `dashboard.member_data`, Administrators by default: it deletes what staff work with.
  - **Memory first**: Levels and the shadow log write what waits before the transaction, so nothing old is written after it.
    Levels failing to refuses the deletion.
  - **Files after**: a hash is dropped once no stored row names it, as the purge does. Only the member's: the
    directory is never swept from here, which would mark everyone's copies failed while its volume is missing. A file left over
    is a problem in the answer and the audit row, not a failure: the rows are gone for good.
  - **The moderation history** is a tick, off: cases, kicks, bans and hits are the server's record of what was done and why.
    Without it the timeline's kicks, bans and unbans stay, without the names in them: with native cases off no case says the same.
  - **A temporary ban in force** keeps its schedule and its case even then: without the case the end would open a new one.
    Their bans' cases stay as long: a later one says that the ban became permanent.
  - **Filed issues** keep their row without the member: by it the bot tells its own issues, and won't file one twice.
  - **The audit trail** loses their ID from summaries and their sign-ins, no other row. The deletion's own row keeps the ID:
    it is the record that it was done.
- 2026-12-24, `files-in-db`: the copies are in Postgres, not in a directory (§16, J2):
  - **Why**: whoever runs the bot had a second store to mount, own, watch, keep in step and clean up. In the database a file and
    its row go in one transaction, so the marker, the sweep, the totals in memory, the noted half-deleted files and **Delete
    data**'s files left over are gone. The setting is the only switch; `MODLOG_ATTACHMENT_DIR` only logs at start that it is unused.
  - **`attachment_files`** (migration 00069) holds each distinct file once, by the SHA-256 of what is stored, in one row:
    `STORAGE EXTERNAL`, as images don't compress and a part of the value can then be read without the rest. Not large objects
    (deleting a row leaves them behind) and not a row per part (25 MB don't need it). No foreign key:
    the dump leaves the contents out, and its restore has rows without a file.
    A start marks those `failed`, as it does the old directory's; nothing is taken over from there.
  - **One advisory lock** for whoever stores a file or deletes those no stored row names, so that both see each other's
    rows. It comes before any row of the copies: *Remove file* and **Delete data** deadlocked the other way round. Three workers download at once and store one after another, 60 to 230 ms each.
  - **The size bound stays at 25 MB.** Measured with 1 GB for Postgres 17: storing 8 MB takes 65 ms, 25 MB
    220 ms; three at once hold 70 and 220 MB of the bot's memory. Serving them in parts of 1 MiB takes 16 and 50 ms, the last 100 kB of either 1 ms.
  - **The message path**: message writes share no lock with the files. With three workers storing without pause,
    30 times the downloads' limit of 200 MB a minute, a create and a delete together took 5 ms at the median and 35 ms at p99
    (0.5 and 0.9 ms idle), the slowest 1.1 s, within their 2 s; at the limit itself 0.8 and 15 ms. **Delete data** deletes the files
    before the cached messages: deleting 1.6 GB took 4.8 s, and a bulk delete waiting for one of the member's messages ran out of
    its 2 s and lost everyone's.
  - **The free space is checked before each download**, not when a write fails: on a full disk Postgres couldn't write its log
    any more, stopped, and in one of two tries didn't start again. Under 2 GB (twice `max_wal_size`) copies
    pause. SQL has no function for it, so `COPY FROM PROGRAM` runs `stat` on the server, on the data directory and `pg_wal`; that needs a
    superuser, as compose's is. Elsewhere files are copied with the budget as the only bound, and health says that the free space is
    unknown: the right to run any program on the server is too much to ask for one number.
  - **The budget** counts the files' bytes from the table, without reading them (6 ms for 60,000 files). Deleted files' room
    is free again only after a vacuum, so the table is larger: with a 2 GB budget and 5 GB more in and out at 200 MB a minute it
    stopped growing at 2.6 GB, with autovacuum on the contents at 5% dead rows instead of 20%.
  - **Still PNGs as WebP**, from Discord's media proxy: the attachment's `proxy_url` with `format=webp`. `proxy_url`
    is documented, only as "a proxied url", and **`format=webp` on it isn't**. So its answer, asked for once, is kept only when it is a
    WebP, smaller than the upload and of the same width and height, else the upload is downloaded: a change on Discord's side costs
    room, not files. Ten PNGs came to 29% of their size. Everything else stays as uploaded: an animated PNG (Discord's flag) would stand
    still, and three JPEG photos came to 93%, one of them larger, for a second loss of quality.
  - **Name, type, size and hash are those of what is stored**; `attachment_max_size` and the authors' quota count the upload.
    *Remove file* therefore refuses what was stored: the same image uploaded in another file is another hash, as before. For a
    PNG that is the WebP's hash, so a removal ends when Discord encodes differently or the upload is kept, and one from before 00069 doesn't
    hold; hashing the upload too would download every PNG twice.
- 2026-12-24, `log-files`: the post of a deleted message, or of files taken off one, shows the copies as uploaded files (§16;
  replaces "No upload again" of `attachments`):
  - **An edit adds them** to the post, which goes out first as before. Sent with the post, a slow or refused upload would hold up the
    channel's queue, and after a timeout nobody knows whether a second try posts it twice. The edit is Logging's own job's, not
    in the queue. Edits have a rate limit of their own at Discord, by channel: where messages and the mod log share one, a case post's edit
    waits for an upload, and the posts behind it too, 20 seconds at most.
  - **Every file has its entry in `attachments`**: Discord's Edit Message page says files are appended anyway, its reference only those
    listed. The entry also carries the spoiler flag, which the name needn't show.
  - **A message deleted before its files are stored** needs nothing special then: the edit waits until each file has a row, at most until a minute
    after the message was sent.
  - **Limits**: 10 files and 20 MiB together. Discord takes 20 MiB a file in any server and 25 MiB a request, so
    one bound keeps to both, whatever the server's boost level: the larger files a boosted one takes stay a line.
  - **A post with files needs a message of its own**, ten times the messages of posts that share one. So with more than 10 waiting they
    share all the same, those that do without files: a burst of deletes loses no post for them.
  - **Bulk deletes** keep the transcript only: a raid's files would flood the channel.
  - **No setting**: *Attachment copies* covers it. Whoever reads the log channel sees the files, without `modlog.messages`, as they do the text.
