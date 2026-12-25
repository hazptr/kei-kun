# 0013. Dashboard history and actions

- Status: Accepted
- Date: 2026-12-12
- Deciders: the maintainer

## Context

The dashboard should show what the bot records and let staff act on it, not only configure it.

- **Deleted and edited messages** read like a Discord chat: search by member, channel, text, date and kind, an edit as
  before and after with the change marked, attachments included.
- **One page per person**: joins, leaves, how they left, cases, messages, hits. Also for people who have left.
- **Nothing Discord already shows**: no list of current members, no copy of its audit log or ban list.
- **Scale**: one server of about 50,000 members, 100,000 and more messages a day, thousands of edits and deletes a day, on a
  small machine.

What Discord doesn't show is leaves, people who have left, the text of deletes and edits, the bot's cases and reasons,
temporary bans, honeypot hits and the history of the settings.

### Sizing

| | Per day | At retention |
|---|---|---|
| `message_cache` | 100,000 to 150,000 messages, bursts of 50 to 100 a second | 7 days: up to 1 million rows, 0.2 to 0.3 GB |
| `message_log` | about 8,000 edits and deletes, more in a raid | 30 days: 240,000 rows, about 0.15 GB |
| `member_events` | about 650 | 3 years: 750,000 rows, about 200 MB |
| `cases` | 50 to 300 | kept: about 50 MB a year |
| attachment copies | about 6,000 files, 4 GB | the budget, 20 GB by default |

## Options

- **Where the endpoints live.** The dashboard reads the tables: breaks table ownership, and every screen edits
  `internal/dashboard`. A generic "history" capability with rows and columns: a chat log, a case and a settings diff have
  nothing in common. **Chosen: each owning package is a `webapi.Provider`** with typed endpoints and pages; paging, bounded
  reads, names and rate limits are shared.
- **How an action reaches Discord.** The provider does it itself: a second implementation of every action. A one-step core:
  the command could no longer refuse before it defers. **Chosen: one core per action, prepare then run**, called by both.
- **Where deleted messages are kept.** Marking rows of `message_cache`: its seven days would bound the log, and every
  message would be searchable text. **Chosen: an append-only `message_log`**, written by the statement that already changes
  the cache.
- **Text search.** Full-text search is word-based: no "spam" in "spammer", nothing for CJK. **Chosen: `ILIKE`**, over a
  bounded date range in `message_log` (31 days of a table with nothing found took about 0.3 s), and with a `pg_trgm` index
  on tables that only grow.
- **Pruning.** One `DELETE` after a day down is a long transaction. Partitions pay off at tens of millions of rows.
  **Chosen: batches by primary key.**
- **Where attachment copies live.** Files on a volume: a second store to mount, own, watch, clean up and keep in step with
  the rows. Not at all: a deleted image is gone. **Chosen: the database**, the contents left out of its backup.

## Decision

### 1. Scope

| Page | Path | Section |
|---|---|---|
| Cases, a case | `/m/mod/cases`, `/m/mod/cases/<n>` | `mod` |
| Active: timeouts, temporary bans, locked channels | `/m/mod/active` | `mod` |
| Messages | `/m/modlog/messages` | `modlog` |
| Honeypot hits | `/m/antispam/hits` | `antispam` |
| Member page | `/members/<id>` | the shell, with panels of every section |
| Audit | `/audit` | the shell, `settings` |

**Out of scope**, as Discord shows it: a browser of current members, the audit log, the ban list. Also out: deleting single
cases, and exporting these records. Voiding a case isn't built.

### 2. Sections and their owners

- A section is named after the module that provides it and reads through the package that owns the data. The dashboard
  imports no feature: what it needs of one (the binding log, the names of people who left) is an interface in `Deps` that
  `main` fills.
- A module that isn't running has no section, unless it says otherwise (anti-spam's is listed in every mode). Its data
  stays.

### 3. Shared conventions

**Lists**

- **Keyset pages only**, newest first by a unique indexed key. No `OFFSET`, no page numbers, no totals an index can't answer
  cheaply. A cursor is a position, not a permission: every filter is applied again, so an altered one shows nothing more.
- **Filters are query parameters**. An unknown one is `400`, so a typo doesn't show the whole list. Text is 1 to 100
  characters.
- **Bounded reads**: every history query runs in `db.Read`, a read-only transaction with a 2 s timeout, answered
  `too_broad`. It forces custom plans: a generic plan can't see a list's range, and took 0.8 s where the custom one took 0.3
  s.
- **Every query filters by the bound server** ([ADR 0012](0012-server-binding.md)).
- **Reads aren't audited**: reading is staff's job, and a row per page view would outgrow what it records.

**People** (`internal/people`)

- A name comes from the member cache, then the name the row recorded, then a cache of earlier lookups, then Discord.
- **Lookups are bounded**: 10 a page, one at a time (disgo has one rate limit bucket for them), at most 1 s of a request.
  Who is still unknown shows as an ID, and a lookup that outlives its request still fills the cache for the next one. After
  a rate limit none starts for 5 s.
- Lists carry IDs on their rows and one map of people a page.

**Member search**, never a full list, at most 25: a pasted ID, then members of the server from the cache, then people who
left by their recorded names (from three letters or digits). Both kinds of names are folded by the same function, so `cafe`
finds `Café` in either. A search over 50,000 members holds the cache's read lock for up to some tens of milliseconds, which
the rate limit bounds.

**Rate limits**, per signed-in member and minute: 240 reads, 30 changes, 600 files. They count after the CSRF check, so a
forged request isn't charged to its victim, and before anything asks Discord or writes an audit row.

**Changes are audited** by the dashboard ([ADR 0006](0006-dashboard-web-foundation.md) §4). Where the data has its own
trail, that names the viewer too.

### 4. Permissions

- **Every page and action has a capability** ([ADR 0018](0018-access-control.md)). Reading is for Staff by default:
  `mod.cases.view`, `modlog.messages`, `antispam.hits`, `dashboard.audit`. The binding log (`dashboard.setup`), removing a
  file and deleting a member's data are for Administrators.
- **An action also needs the Discord permission** a person needs to do it by hand, such as Ban Members, on commands and
  dashboard alike, checked at the moment of the action. The bot is no way around Discord's own permissions. Commands whose
  capability has such a permission are hidden in the picker from members without it ([ADR 0018](0018-access-control.md) §6).
- **Who may read messages reads them of every logged channel**, private ones included. The control is what gets logged:
  `modlog.ignored_channels`, which is protected. A list leaves out the channels that are ignored now, so a channel ignored
  today hides its old rows too.
- **Message text is sensitive**: only the Messages page, the hits and the member page show it, no audit line or log record.

### 5. Cases

- `cases.Service.Search` lists by case number, newest first. Filters: member, moderator, action, source, running timeouts,
  dates, text of the reason.
- **One query per index**: the narrowest filter given picks the index, the others are checked on each row.
- **Dates become number bounds first**, so the scan stays in number order. Numbers follow creation to within a transaction.
- **Running timeouts** start at the cases of the last 29 days, since Discord ends a timeout within 28. That holds for
  timeouts only, not for temporary bans.
- **Text without three letters or digits in a row** can't use the trigram index. It needs a member or a range of at most 90
  days, else `400` `query_short`.
- **`pg_trgm`**: each migration with a trigram index creates the extension itself, in `public`, and writes
  `public.gin_trgm_ops`, so it works under any `search_path`. No `Down` drops it. The database's `LC_CTYPE` has to be UTF-8,
  or non-ASCII letters get no trigrams.

### 6. Deleted and edited messages

**What is recorded** is one rule for the row in `message_log` and the post in the log channel:

- The channel is logged: no log channel, not ignored, judged on a thread's parent. A thread whose channel isn't in the cache
  isn't recorded, since it may belong to an ignored one.
- The author is no bot or webhook. A delete of a message that wasn't cached is recorded without text and author.
- An edit changed the text or took a file off. Without the latter, taking a file off would be the way around the log.
- It doesn't matter whether a log channel is set, nor whether a delete was a bulk delete.

**One statement per event.** The statement that takes a message from the cache, or refreshes it, also writes the row. So
there is no extra round trip and no moment with one but not the other. Every edit is a row, which makes the full history of
a message. An event of one channel is handled after the one before it.

**Retention** is `modlog.message_log_ttl`, 1 to 90 days and 30 by default, protected. No list reads past it, also when the
hourly purge hasn't come by. The purge deletes 5,000 rows a transaction, with a pause between.

**The list**

- A date range becomes a range of ids, then the scan stays on `id`. Hence no text index and no index per filter combination.
- **The default range is 7 days**, and at most 31 with a text, which has to read the whole range in the worst case. Beyond
  that is `400` `range_too_long`.
- A channel includes its threads and posts.
- Attachments come with when their Discord link expires. A copy (§16) is shown instead when there is one.

### 7. Member history

- **`member_events`** holds joins, leaves, kicks, bans, unbans and name changes, with the names at the time. They are
  recorded whether or not a log channel is set. Not roles or avatars: Discord's audit log has roles.
- **Kicks, bans and unbans come from the audit log**, the bot's own included, once per entry.
- **How someone left**: a kick or ban also makes a leave event, in either order. The list drops the leave nearest to a kick
  or ban within 60 s and shows the latter at its own time. It is decided row by row in SQL, so a page's end can't split a
  pair. A leave event has no time of its own, only when it arrived, so after a long outage both may show.
- **The case** of a kick, ban or unban is the nearest within 60 s whose action fits.
- **No join method**: the gateway doesn't give one. Comparing invite counts on every join needs Manage Server and is wrong
  for simultaneous joins.
- **Retention** is `modlog.member_events_ttl`, 30 days to 10 years and 3 years by default, protected.
- **People who joined before the bot** have no join event. The page shows Discord's date for current members.
- Names are stored folded in their own column with a trigram index, for the search over people who left.

### 8. The member page

- `/members/<id>` belongs to no section. It opens from the search and from every name, never as a list.
- **Its panels come from the sections**: `memberPanels` of a section's `routes.tsx`, each asking its own endpoints. A new
  section adds a panel without a change to the page, and a section the viewer doesn't have adds nothing.
- Each panel loads and fails on its own. On phones they are tabs, and only the open one loads.

### 9. Active actions

- **Timeouts come from the member cache**, not from cases: Discord is the truth, whoever set them. Each shows its case when
  one fits. At most 200 are listed.
- Temporary bans and locked channels come from their own tables ([ADR 0025](0025-moderation-tools.md)).
- **Lifting one runs the ordinary action** of §11. There is no "forget this unban": a permanent ban does that.

### 10. Audit page

| Tab | Shows | Capability |
|---|---|---|
| Dashboard | every change, sign-in and refusal: who, when, what, status | `dashboard.audit` |
| Settings | every revision of every group: who, how, and each change in words | `settings.view` |
| Binding | when the bot was bound to a server and released | `dashboard.setup` |

- Both audits are kept.
- **Restoring a revision has no route of its own**: it opens the group's form with the old values as unsaved changes, and
  *Save* is the ordinary one, with its checks, its version and its own revision. So the form is the preview.

### 11. Actions: one code path, two steps

- **Prepare** holds every check about the target, the reason and the bot, and returns a prepared action or a refusal. It
  sends nothing, so a command can still refuse to the moderator alone before it defers. The capability is checked before it,
  by the host for a command and by the route for the dashboard.
- **Run** makes the Discord call, opens the case, sends the DM and posts to the mod log.
- **On the dashboard the target is fetched from Discord**, never read from the cache, which can be stale after a gateway
  gap. So is the viewer for an action on a person.
- **Cases from the dashboard** have the source `dashboard` and the viewer as moderator, and count as a staff action like a
  command's.
- **Answers**: a refusal is `409` `refused` with the command's words. `502` `discord_failed` means nothing was done;
  `discord_no_answer` means nobody knows, so the dialog can't be sent again. An action done whose case couldn't be stored is
  a `200` that says so.
- [ADR 0025](0025-moderation-tools.md) has the actions themselves.

### 12. Honeypot hits

- One list, newest first, with the text and the files on its rows, filtered by member, case and dates. There are tens to
  hundreds, and they are read by their text.
- It needs `antispam.hits`. A case the honeypot opened links to its hit.
- Hits don't expire: `message_log_ttl` doesn't reach them. Their files show Discord's link while it lives; the copies are on
  the Messages page.

### 13. Leaderboard and content sections

Levels, tags, auto responses and stickies have sections of their own, by the same rules: §3 for lists, and for changes one
core for the command and the dashboard, as §11.

### 14. The app

- **Filters live in the URL**: a link to a list shows the same list, and Back works. Active filters are chips.
- **Every person's name opens their member page**, and the search in the header finds people from anywhere.
- **Load more, no infinite scroll**: keyboard and screen readers keep their place. New rows appear by themselves when nobody
  is reading, else behind a button ([ADR 0029](0029-live-dashboard.md)).
- **Phones first**: cards on phones, a table from `md` up.
- **Messages read like Discord**: one header per run of an author's messages within 7 minutes, a divider per day, markers
  for deleted and edited.
- **The diff is word by word** in a small module of our own, split with `Intl.Segmenter`, so CJK works by word and emoji
  stay whole. Past 4,000 characters a side there is none.

### 15. Requirements at scale

1. **Keyset only** (§3).
2. **An index for every filter a list takes alone**. Text goes through a trigram index on tables that only grow, through a
   bounded range on `message_log`. A filter that is rare and only narrows (an audit row's status) may go without.
3. **Bounded**: 2 s, 100 rows a page, 10 name lookups.
4. **Plans are checked by shape, not by time**: `make test-scale` seeds tables to size (1 million `message_log` rows,
   250,000 cases, 750,000 `member_events` rows) and checks the index used and the rows read.
5. **The gateway writes one statement an event**, whatever the dashboard needs.
6. **Pruning in batches** of 5,000.
7. **Memory**: no endpoint holds more than a page and its people. The caches of names are bounded in count or bytes.
8. **Downloads stay off the gateway's path** (§16).

### 16. Attachment copies

Discord deletes a file soon after its message, and its links expire within about a day. So a copy has to be taken when the
message arrives.

- **Off by default**: `modlog.attachment_copies`. Keeping members' files is a server's choice. Nothing is copied without a
  dashboard either, since nothing could show it.
- **Copied**: the files of messages that §6 would record. Not embeds, stickers or a forwarded message's files.
- **Stored** in `attachment_files`, each distinct file once by its SHA-256, with a row an attachment in `attachment_copies`.
  A file and its row go in one transaction. The dump leaves the contents out; after a restore those copies read as failed.
- **Still PNGs are kept as WebP** when Discord's media proxy gives a smaller one of the same size in pixels: ten came to
  29%. That answer isn't documented, so anything else falls back to the upload. JPEGs aren't converted: 93%, for a second
  loss of quality.

**Downloads**

- `onCreate` only queues. Three workers take the files, at most 2,000 wait, and one more is dropped and shows on the health
  row.
- **Limits**: 200 MB a minute in all, 50 MB an hour an author, `attachment_max_size` a file (8 MB, up to 25). A raid can't
  fill the disk or push everyone else's files out at once.
- **The settings are read again when a file's turn comes**, so ignoring a channel also stops what is queued.
- **The fetch trusts no URL**: `https`, one of Discord's two CDN hosts, no redirects, no proxy, and only public addresses,
  checked after the lookup and again at the socket. The size is capped while streaming.

**How long**

- A copy is kept exactly while a `message_cache` or `message_log` row of its message lists the file. So a file is never kept
  without a message to show it on, and a changed retention moves both.
- **Budget** (`attachment_budget`, 20 GB by default): over it, whole files go until 95%, those of no logged message first,
  then the oldest.
- **2 GB stay free on the database's disk**, checked before each download: a Postgres that can't write its log stops, and
  may not start again. Reading the free space needs a superuser, as the compose file's is. Elsewhere the budget is the only
  bound, and the health row says so.
- **One advisory lock** for whoever stores a file or deletes unused ones, taken before any row. In the other order removing
  a file and deleting a member's data deadlocked.

**Serving**

- `GET /api/m/modlog/files/{attachment}`, only while the message list would show an entry with the file. A live message's
  file, an ignored channel's and one past the retention are `404`.
- **Only sniffed types a browser shows safely are inline**: PNG, JPEG, GIF, WebP, MP4 and WebM. Everything else is a
  download, with `nosniff` and a sandboxing CSP: members' files come from our own origin.
- `no-store`, so a removed file doesn't open from a browser's cache.
- **Remove file** (`modlog.files.remove`) deletes the file wherever it was posted and refuses its hash from then on. It is
  the hash of what is stored: the same picture saved anew is another file.

**In the log channel**, only with `modlog.attachment_uploads`, Off by default: neither *Remove file* nor a retention
reaches a file there. The post of a deleted message goes out first, and an edit adds the files. A slow or refused upload
then holds up no post and loses none. At most 10 files and 20 MiB, which Discord takes in any server. Bulk deletes stay a
transcript (in the post when it is short), since a raid's files would flood the channel.

### 18. Deleting a member's data

`dashboard.member_data`, on the member page ([dashboard.md](../dashboard.md#delete-data)).

- **One transaction in the request** over every table, for every server the database holds. Each package has a
  `DeleteMember` for its own tables. It is a function, since a module that is Off isn't built.
- **What waits in memory is written first** (Levels, the shadow log), so nothing old is written afterwards.
- **The moderation history is a choice, off at first**: cases, kicks, bans and hits are the server's record of what was done
  and why.
- **A temporary ban in force keeps its schedule and its case**, or its end would open a new one. A filed issue keeps its row
  without the member, so it isn't filed twice.
- The deletion's own audit row keeps the ID: it is the record that it was done.

## Consequences

- **Deleted messages of every logged channel are readable for 30 days** by everyone with `modlog.messages`, private channels
  included. Who read what isn't recorded.
- **Threads of ignored channels are neither posted nor recorded.**
- **People who left can be found** by ID or a name they used, for three years.
- **Copies make the database larger** by up to the budget, and somewhat more, as deleted files' room is only free again
  after a vacuum.
- **`pg_trgm` and a UTF-8 `LC_CTYPE`** are needed. Without the extension the migration fails;
  [operations.md](../operations.md) names both.
- **A text search over a busy month** may answer `too_broad`, on a slow machine or after a raid.
- **The member cache has to be complete** for the search and for active timeouts. Right after a start it may not be; a
  pasted ID always opens.
