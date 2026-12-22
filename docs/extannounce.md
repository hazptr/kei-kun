# Extension announcements

Package `internal/extannounce`, module `extannounce`
([ADR 0010](adr/0010-extension-repository-announcements.md),
[ADR 0017](adr/0017-extension-index-service.md) §5). It posts the [extension index](extensions.md)'s
changes: it hands the index's change log into its own outbox under its own cursor, then sends the
outbox to each repository's channel. It reads the index through its calls only (`Changes`,
`Repository`, `Filter`, `Head`), never its tables, and is off until an admin turns it on.

`extannounce.go` is the module, its `send` job, the handoff and its health; `send.go` sends the
outbox; `publish.go` holds a change set's changes in posting order and `render.go` builds the post
from them (both pure). `list.go` builds the [list](#the-list) (pure), `components.go` answers its
buttons and menu and `kept.go` keeps the posts opened last. `settings.go` has the settings;
`queries.sql` and `queries.go` own the tables.

## The send job

Every 30 s:

1. **Handoff.** In one transaction: read the cursor (none: 0), take the next 5 change sets after it
   (`extindex.Changes`), insert one outbox row per set while posts are on (none while off; a set
   already in the outbox is skipped, one row per change), and move the cursor to the last set
   read. The cursor and the rows commit together, so a crash leaves both
   as they were and the next run reads the same sets again. It repeats while it gets 5, for at most
   60 s. A row keeps the change's ID and time (`created_at`, the database's clock).
   - **Off**: the cursor moves on without rows.
   - **Expired**: when the index has purged change sets past the cursor (kept 7 days, so the module
     was away longer), it logs `changes expired before they were announced` at warn once and health
     is Degraded for an hour. The cursor moves past the purged IDs even when nothing newer is
     logged, so the expiry is reported once.
2. **Send** ([Sending](#sending)). While posts are off nothing is sent: the unsent posts are
   deleted instead (logged at info), so turning posts on again posts only what changes from then
   on. Until that run, health reads `Off, N unsent posts deleted at the next run`.
3. **Once a day**, sent posts older than 30 days are deleted, and of those whose list can still be
   opened (their `diff` kept) all but the newest 500.

While the module is Down (its settings invalid) the change log keeps filling; once it runs, the
backlog within 7 days is handed off and posted in order. After a time it didn't run at all (Off,
Down, or a first start), see [Modes](#modes).

## Modes

The module's mode (`modules` `extannounce`: Off, Shadow or On, applied at the next start;
[architecture.md](architecture.md#module-modes)):

- **Off**: nothing runs; the change log fills and the index purges it after 7 days.
- **Shadow**: the handoff runs as On (rows while `enabled` is on); the send step renders each due
  post, logs it at info as `would announce` (`url`, `post`, `channel`, `embeds`, `partial`), counts it in
  health (`Would announce`) and deletes it unsent. A post of a repository without a channel waits,
  as On. Nothing is posted.
- **On**: posts go out while `enabled` is on.

**Resume.** A start after the module didn't run (its last run Off or Down, or none) deletes the
outbox's unsent posts and moves the cursor to the change log's head (`extindex.Head`: the newest
change set, or the purge mark when that is newer), in one transaction, logging `resumed: older
changes skipped` at info with `unsent_deleted`. So turning the module on posts what changes from
then on, never the backlog of the time it was off.

## Repositories

Before sending, each repository with unsent posts is read from the index (`extindex.Repository`):

| State | Its posts |
|---|---|
| **Present** (configured, stored and seeded) | Posts created before the repository's seed (`created_at < seeded_at`: an earlier feed of the same URL, removed and re-added) are deleted unsent, logged at info (`repository re-added`); the rest are sent. |
| **Removed** (no longer configured, and a poll deleted its feed) | Deleted unsent, logged at info (`repository removed`). |
| **Unknown** (the `extensions` group invalid, not seeded yet, or removed but not yet polled) | Held, like a post without a channel; only the 7-day cut drops them. |

So a repository removed and re-added before the index polls keeps its feed and its posts post; one
removed, polled and re-added is a new feed, seeded silently, and its old posts are deleted.

## Sending

After the handoff, each run drops the posts unsent for 7 days (by the database's clock; logged at
warn with their change counts; health Degraded for an hour), resolves each repository with unsent
posts ([Repositories](#repositories)), then sends the due posts, at most 5 messages and 60 s per run; a
backlog drains over several runs.

- **Channel and order.** A post goes to its repository's route, else the default `channel`, as
  the settings are when it is sent; with neither it waits. Posts go out in the order they were
  written, per channel: a post waiting on its channel holds back that channel's later posts only.
- **The message**: rendered when sent, from the stored changes, the repository's name and link
  settings and the current `content` and `languages` filters (all from the index's calls)
  ([The post](#the-post)). A post whose every change the filters now drop is deleted unsent.
- **At least once.** Each message carries the nonce `extannounce-<id>` with `enforce_nonce` while it
  fits Discord's 25 characters (ids up to 13 digits), so a repeat inside Discord's nonce window (a
  few minutes) returns the message already created. A post is marked sent with its message ID; a crash after Discord's
  answer and before that resends on the next run and gets the same message. Past the window a
  repeat posts twice.

| Failure | Effect |
|---|---|
| Dropped connection, `5xx` (the message may exist) | On the first attempt sent again at once (the same attempt), then 30 s later, with the same nonce; then the channel's backoff. |
| Timeout (30 s per message, its rate-limit wait included) | As above, without the immediate retry: a rate-limit wait times out the same way. |
| The run's 60 s ending during a call | The run stops. The post is left as it was, unless it has already had a full call: then the cut call counts as a timeout. |
| Channel cached as something other than a text or announcement channel (a thread, a forum) | Not sent; the post waits. |
| Unknown channel (`10003`), Missing Access (`50001`), Missing Permissions (`50013`) | The post waits. An uncached channel is sent to and this decides. |
| Message refused as invalid (`50035`) | Sent once more in the minimal form (the count lines only); refused again, the post is dropped, logged at warn with its change count. |
| Other Discord errors (other `400`s included), a `429` past disgo's own waits | The post waits. |
| Database error | The run fails; the host restarts the job with its backoff. |

A waiting post is tried again after the channel's backoff: a minute, doubling per failed attempt,
at most an hour. The post keeps the channel that failed; when its repository now posts elsewhere it
is due at once there, its attempts starting over. A wait is logged at warn on the post's first
failure and when the kind of failure changes.

## The post

One embed per kind of change, in the order New, Renamed, Removed, Updated, each titled with its count
([ADR 0010](adr/0010-extension-repository-announcements.md), the 2026-12-22 amendment). It pings
nobody.

- **Up to 25 updates** are listed like the other kinds, a line each.
- **More** are their names, while all of them fit 1000 characters (about 60), else the number per
  language (`en 94 · pt-br 34 · es 29`, at most 15 languages, then `N more languages`).
- **The whole repository**: when every extension it had before was updated, the title is `All 1,300
  extensions updated`; from 90 %, `Nearly all extensions updated: 1,300`. No languages then. The
  share is taken before the filters, the number after them. It needs the change log's `listed`; a
  change set without it reads as an ordinary count.
- **Room**: the kinds with lines share what Discord's 6000 characters leave. One cut short ends with
  `and N more`, changes the log didn't store (`omitted`) included. A line too long for its room loses
  its link.

A post that doesn't show every change (the updates not listed, a kind cut short, or changes omitted)
is **partial** and gives a way to the rest, by its channel as cached when it is sent:

| Channel | The rest |
|---|---|
| Text | the button `All changes`, which opens [the list](#the-list) |
| Announcement, or not cached | `changes.md` attached, cut to 1 MiB. A button wouldn't work in the servers that follow the channel. |

## The list

`All changes` answers with every change of the post, privately, in the reader's language: 15 lines a
page, `First`, `Previous`, `Next` and `Last`, and a menu of languages with their counts (past 24, the
23 largest and `Other`). Anyone who sees the post may open it (`core.Public`): it shows what the index
publishes. The current filters, links and repository name apply, so its counts can differ from the
post's.

| Custom ID | Sent by |
|---|---|
| `/extannounce/open/{post}` | the post's button |
| `/extannounce/page/{post}/{lang}/{nav}/{page}` | the page buttons; `{lang}` is a language, `_` for all or `_other`; `{nav}` only keeps the four IDs of a message distinct |
| `/extannounce/lang/{post}` | the menu |

- They hold the list's whole state, so lists work across restarts, for as long as the post's row
  exists: 30 days, or less past 500 posts. After that, or once the repository is removed, the answer
  is `Expired.`
- While the repository is Unknown the list shows no links, the URL as its name and safe extensions only.
- `enabled` off leaves the buttons of sent posts working. In Shadow and Off the module's components
  aren't registered, and the host answers `Expired.`; nothing is purged while the module is Off.
- The posts opened last stay in memory, at most 4 and 4 MiB of stored JSON (at most about 14 MiB
  decoded), so many readers of one post cost one read. One post is read at a time; a press
  waits for its turn and the reads at most 2 s.

## Storage

| Table | Holds |
|---|---|
| `extannounce_posts` | the outbox: one row per handed-off change set (its `change_id`, unique per server, URL, `created_at` and changes as JSON with `omitted` and `listed`), its attempts, last failure, the channel that failed and next try, then its send time and message. The changes are kept after sending only when the message has the `All changes` button. No foreign key to the index: removal is handled at send. |
| `extannounce_cursor` | per server, the last change set handed off |

## Settings

Group `extannounce`, Settings → Extension announcements
([configuration.md](configuration.md#extension-announcements)): `enabled` (default off), `channel`
(the default), `routes` (per-repository channels). On needs `channel` or a route. A route for a URL
that is no repository is ignored and shown in health. The repositories, their links and the filters
are the `extensions` group's ([extensions.md](extensions.md#settings)).

## Health

Never Down.

- Off (`enabled` off): OK, `Off`.
- In Shadow: `Would announce`, the posts logged since the start, first.
- Each present repository whose posts have no channel (no route, no default): `<repository>: no
  channel`, Degraded.
- Each channel whose next post waits after a failed attempt: the channel that failed, its unsent
  posts, the reason, the attempt count when above one and the next try, in seconds under a minute
  (`<#123>: 2 pending, missing permissions (3×), next 4m`).
- Each route whose URL is no repository: `Route not used: <url>` (not Degraded).
- Unsent posts dropped in the last hour: `Outbox: 2 unsent posts dropped`, Degraded.
- Change sets expired before they were handed off, in the last hour: Degraded, `Changes expired
  before they were announced`.
- The fields, as `/status` joins them with the detail and the host's counters, stay within 1024
  characters: what doesn't fit is counted in `and N more` on the last one shown.
- **Degraded** also for a channel that is gone, the wrong type or missing access or permissions,
  and a post failing three attempts in a row; the detail counts them (`1 repository without a
  channel, 1 channel waiting`).

## Permissions

View Channels, Send Messages, Embed Links and Attach Files (`changes.md`), in the channels
posts go to (`extannounce.Permissions`).
