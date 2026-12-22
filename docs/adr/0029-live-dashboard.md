# 0029. Live dashboard

- Status: Proposed
- Date: 2026-12-22
- Deciders: the maintainer

## Context

The maintainer: "can we also fix the dashboard design so that you dont have to refresh it manually?"
Most pages load once. Someone watching cases, the message log, a sticky or a settings page doesn't
see what other staff and the bot do until they reload.

What the code does today:

- Only the overview (30 s), the rewards page while role syncs wait (3 s), a restart under way (2 s) and
  the signed-out screens poll. Other queries refetch when their page opens or the window regains
  focus; the large lists and the auto response form switch even that off.
- `GET /api/m/settings/groups`, `/api/access` and `/api/modules` answer from the settings registry's
  **snapshot in memory**, not from the table. A `kei-kun settings set` in another process is invisible
  to them until a restart, so refetching alone would never show it.
- Two saves read their base revision from the query cache **at the moment of saving**
  (`useSaveAccess`, `useSaveModes`). Once the cache refreshes under an open edit, such a save carries
  the new revision and silently overwrites the other person's change.
- `PATCH /api/m/tags/tags/{id}` has no base at all: the last save wins.
- The tag, rewards and emoji pages replace themselves with an error when a refetch fails
  (`query.isError` before `query.data`), which would drop an open edit.
- Relative times ("2 minutes ago") are computed at render and stand still on an idle page.
- Every request moves the session's `seen_at`, so the overview's poll already keeps an unattended tab
  signed in for the full 7 days.

Scale: a handful of staff at once; 50,000 members, 100,000 messages a day, 512 MiB.

## Options

**A. How a page learns of a change**

1. **Every query polls.** `refetchInterval` on each query. Smallest change, no server work. It repeats
   each page's real queries whether or not anything changed: the member page has about six, and a text
   search over 31 days of messages may read for up to 2 s each time. Six queries every 3 s is 120
   requests a minute, half of a person's limit, for one tab.
2. **A server-sent event stream per tab carrying topic names**; the page refetches through the API.
   A change shows in well under a second, and a quiet tab costs almost nothing.
3. **A poll of one small route that answers topic names** (the *change feed*); the page then refetches
   what changed. The page's side is that of option 2; the transport is an ordinary request.

**B. How the server learns of a change**

1. **Each store announces after its commit.** Easy to forget, and silent for the CLI and for hand edits.
2. **Triggers with `NOTIFY`**, one `LISTEN` connection in the bot.
3. **A revision table bumped by triggers.** Writers of one topic wait for each other's whole
   transaction on one row. A sequence avoids that but moves before the commit, so a page can refetch
   too early and miss the change.

**Do nothing**: staff keep reloading.

### Stream or feed

| | Stream (A2) | Feed (A3) |
|---|---|---|
| Delay | under 1 s | up to 3 s, 1.5 s on average |
| Idle cost per visible tab | a heartbeat every 20 s | 20 requests a minute, each one session lookup by primary key |
| 30 s write timeout | write deadline moved before every write (without it the stream dies at 30 s, tried) | nothing |
| Proxies | must not buffer; Cloudflare's Quick Tunnels don't support SSE at all | nothing |
| Connections per host | one held per tab, 6 on HTTP/1.1 | none held |
| Caps | per person and in total, with a rule for who is dropped | a rate-limit bucket |
| Sign-out, revocation, changed roles | a second check beside the gate, on a timer and on signals | the normal gate, every 3 s |
| Shutdown | streams ended by hand, or `Shutdown` waits out its 5 s | nothing |
| Missed changes after a gap | a resume rule, or refetch everything | the cursor |
| Tests | long-lived connections, timing | request and answer |

Both need the same triggers, topics, list behaviour and form rules, which are most of the work. The
stream buys about a second and a half and costs every row above. With few staff online the feed's load
is negligible: ten visible tabs are 3.3 small requests a second.

## Decision

**A3 with B2.** One mechanism for every signed-in page; no stream, and no poll of real data beside it
except the sampled queries of §7, whose values have no moment of change.

Revisit if a page needs changes within a second, or if visible tabs reach the hundreds. §1 to §3 and
§6 to §9 would stay; only §4's route and §5's timer would change.

### 1. Topics and the change service

- `core` gains `type Topic string` (`[a-z0-9-]`, at most 40 characters) and

  ```go
  // Announcer is told that what a topic covers changed.
  // It never blocks: it may be called from handlers.
  type Announcer interface{ Changed(t Topic) }
  ```

- A topic names **state with one owner**, not a page: `cases`, not `mod-list`. The owning package
  declares the constant in its `api.go` (new for `cases` and `settings`), so tygo exports it. Whoever
  may read the data may name its topic; ADR 0003's rule that features don't read each other's data is
  unchanged, and no feature learns who listens.
- New core service **`internal/changes`** (a module: job `listen`, health row `changes`), always built.
  It holds, under one mutex, a random `epoch` made at start, a counter, and per topic the counter's
  value at its last change. `Changed` increments the counter and stores it: no queue, no goroutine,
  nothing per viewer. A thousand changes are a thousand map writes and one name in the next answer.
- `Since(cursor)` returns the topics changed after `cursor` and the new cursor, `<epoch>-<counter>`.
  A missing, malformed or foreign-epoch cursor answers `all`.

### 2. Stored state: triggers

A migration (owner `changes`) creates three functions:

```sql
CREATE FUNCTION announce_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  IF EXISTS (SELECT FROM changed) THEN
    PERFORM pg_notify('kei_kun_changes',
      TG_TABLE_SCHEMA || '.' || TG_ARGV[0]);
  END IF;
  RETURN NULL;
END $$;
-- announce_changes(tbl regclass, topic text,
--   VARIADIC events text[] DEFAULT
--   '{insert,update,delete}')
-- stop_announcing(tbl regclass)
```

`announce_changes` creates one `AFTER … FOR EACH STATEMENT` trigger per event, with the transition table
(`NEW`, or `OLD` for a delete) named `changed`. A statement that touches no row announces nothing, and
Postgres merges equal notifications of one transaction. Both were checked on Postgres 17.12, as was
that a cascaded delete announces its own table.

**A new table joins with one line in its migration**: `SELECT announce_changes('stickies', 'sticky');`.
No Go code announces stored state. So the bot, the CLI, an import and `psql` are all covered, and a
notification can't precede its commit.

Existing tables, one migration per owner (the owner check stays as it is):

| Owner | Table (events) | Topic |
|---|---|---|
| `settings` | `guild_settings` (insert, update) | `settings` |
| `cases` | `cases` | `cases` |
| `modlog` | `message_log` (insert) | `messages` |
| `modlog` | `member_events` (insert) | `members` |
| `tags` | `tags`, `tag_names` | `tags` |
| `autoresp` | `autoresponses` | `autoresp` |
| `levels` | `level_roles`, `level_role_syncs` | `levels` |
| `dashboard` | `dashboard_audit` (insert) | `audit` |
| `binding` | `binding_log` (insert) | `binding` |

- **Not announced**: `message_cache` and `xp`, written per message and shown on no page;
  `dashboard_sessions`; index and poll tables. Purges of `message_log` and `member_events` aren't
  either: old rows leaving need no refresh, and their deletes would copy 5,000 rows for nothing.
- **Cost**: Postgres serialises the commits of transactions that notify, so they gain nothing from each
  other's WAL flush. Measured on 17.12 in a container on a fast disk, single-row inserts of 300 bytes,
  5 s runs, each twice:

  | Clients | Plain table | Announced table |
  |---|---|---|
  | 1 | 9,800 to 10,900 commits/s | 8,800 to 8,900 |
  | 8 | 48,000 to 50,000 | 17,000 |
  | 16 | 68,000 to 70,000 | 18,000 |

  A slow disk sets a lower ceiling: at 5 ms a flush, about 200 notifying commits a second (reckoned, not
  measured). 100,000 messages a day are 1.2 a second, and only their deletes and edits are announced.
- **The listener** uses a connection of its own, outside the pool of 16, opened from the pool's
  configuration (`db.Listen`). It must be a real session, as the migrations' advisory lock already
  requires. It ignores other schemas. After 30 s without a notification it runs `SELECT 1` with a 5 s
  limit, so a dead connection is found.
- **While it isn't listening every topic counts as changed**, so pages refetch at §5's floor. It
  reconnects after 1 s, doubling to 30 s; then it runs `LISTEN`, then §3's reload, then marks every
  topic changed. The health row is Degraded meanwhile (`Change notifications: disconnected`), never
  Down.

### 3. Settings from another process

`changes` takes from `main` one function per topic to run **before** the topic is marked. Only
`settings` has one: `settings.Registry.Sync(ctx)`. It reads each group's stored version. For a group
whose version differs from the snapshot it takes the group's lock, reads the row, stores the snapshot
and installs the value if it is valid.

- A CLI change therefore **applies to the running bot within seconds**. Today it waits for a restart, or
  for a conflicting save on the dashboard, which already installs it. A module that has been down since
  start and a stored mode still wait for a restart. An invalid document shows its problems on the page
  and leaves the live value alone.
- `Set` commits before it installs. `Sync` waits for the group's lock, so a page that hears `settings`
  never reads the old snapshot.
- A failed `Sync` drops the listener's connection: the reconnect path is the only recovery path.

### 4. The feed

`GET /api/changes?since=<cursor>`, one of the dashboard's own routes, under `dashboard.use`:

```go
type Changes struct {
	Cursor string   `json:"cursor"`
	All    bool     `json:"all"`    // refetch everything
	Topics []string `json:"topics"` // sorted; [] none
	Me     string   `json:"me"`     // the viewer's capabilities, hashed
	App    string   `json:"app"`    // the built app, "" if not built
}
```

- **Who hears what** comes from the routes. `webapi.Router` gains `On(topics...)` and `Unwatched()`,
  used beside `Need`: `webapi.Get(r.Need(CapViewCases).On(cases.Topic), "/cases", …)`. A viewer hears a
  topic if they hold the section's and the route's capability of at least one `GET` on it, under the
  access document in force now. **A `GET` with neither fails `dashboard.New`**, so a new page can't
  forget to choose; a sampled one (§7) with no topic is `Unwatched`. The dashboard's own routes and the
  Access page set the same on `webapi.Endpoint`.
- A topic's name is all that is said. Where a route filters rows by viewer (a sticky in a hidden
  channel), someone may learn that some row changed, never which.
- The handler reads memory only; the gate before it does the session lookup. It passes the normal gate,
  so sign-out elsewhere, revocation and expiry show at the next poll, and the 5-minute access recheck
  runs as for any read. A role changed in Discord takes up to those 5 minutes, as today (ADR 0006 §7).
- It counts in its own rate-limit bucket, 120 a minute per person: six visible tabs. Polling never uses
  up the reads.
- `/api/me` carries the first `cursor` and `app`. Every other query starts after it, so nothing falls
  between a page's first load and its first poll.
- `App` is a hash of `index.html`, which names every asset by its content hash. The file is about a
  kilobyte and is read per request, as when it is served.

**Idle expiry.** A request moves `seen_at` only if it is a change or carries `X-Active: 1`. The API
client sends that header when there was input (pointer, key, touch, scroll) or a page load since the last
successful request that carried it; an automatic reload (§10) doesn't count as a load. So an open tab
left alone for 24 hours is signed out, which also ends what the overview does today. Without the header
a session only ends sooner. The absolute 7 days are unchanged.

### 5. The page's loop

One loop in `AuthGate`, `web/src/app/live.ts`. No component has a timer of its own for data.

- Each query says what it depends on, in `meta`: `{ topics: [TopicCases] }`, `{ every: 15_000 }` for a
  sampled one, both, or `{ still: true }`. In development and tests the query client throws for a query
  with none of them.
- **A round** runs every 3 s while the tab is visible, the next one 3 s after the last finished:
  1. ask the feed, with a 10 s limit;
  2. mark the queries of the answered topics stale, mounted or not; sampled ones when their time is up;
  3. refetch every mounted stale query whose floor has passed. One that isn't due stays stale and goes
     in a later round, so the last change of a burst is always fetched.
- **Floor**: 6 s from a query's last fetch, or ten times that fetch's duration if longer, or 30 s after
  a failure. The first change after a quiet spell shows in the next round. A running fetch that
  started before the change is restarted, except *Load more*, which is left to finish first.
- `me` changed: refetch `/api/me`, then mark everything stale. `all`: mark everything, `/api/me` too.
- **Hidden**: no rounds. **Visible again, back online, restored from the back-forward cache**: a round
  at once, with the old cursor. A phone that slept for a night gets exactly what changed; one that
  slept through a restart gets `all`.
- **Failures**: the next round after 6 s, doubling to 30 s, with 20 % jitter. After the second failure
  the header shows **Offline** (or **Discord unavailable** for that code) in a polite live region, and
  what is on screen stays. A `401` shows the sign-in screen, as any call's does.
- Refetch on focus and on reconnect goes: the loop covers both. The page's own changes update the cache
  as now; the feed names them too, which costs one more fetch.

At the floor, the member page's six queries make 60 requests a minute: a person can watch four such
tabs through a raid inside the 240 reads.

### 6. State held only in memory

A module whose page shows something it doesn't store takes a `core.Announcer` in its `Deps` and calls
`Changed(topic)` after the state moved. `main` passes the change service. It is for memory only; stored
state always comes from §2. The first user is the sticky page (a failed or retrying post). No page on
`main` needs it.

### 7. Every page

| Page | Queries | Hears | What changes it |
|---|---|---|---|
| Shell, navigation | `/api/me` | the feed's `me` | grants, roles, sections |
| Brand | `/api/brand` | every 5 min | the bot's name; no cheap signal |
| Overview | `/api/status` | every 15 s | counters, latency, health: values with no moment of change |
| | access document | `settings` | the Moderators notice |
| Audit, Dashboard tab | list | `audit` | every change, sign-in and refusal |
| Audit, Binding tab | list | `binding` | bind, unbind |
| Access | document | `settings`, every 60 s | saves, the CLI; role names |
| | history | `settings` | saves |
| | member check | `settings`, every 60 s | grants; the member's roles |
| Settings, all groups | groups | `settings` | saves, the CLI |
| | channels, roles | every 60 s | Discord; read from the bot's cache |
| Modules, a group's mode | `/api/modules` | `settings`, every 15 s | saved modes; health |
| Cases | list | `cases`; with *Active*, also every 60 s | commands, anti-spam, audit entries, edits; the clock ends a ban |
| A case | case | `cases` | reason, void, DM result |
| Messages | list | `messages` | deletes and edits |
| | channels | every 60 s | Discord, log settings |
| Member: header, timeline | profile | `members`, `cases` | joins, leaves, renames; case links |
| Member: cases, messages | first page of each | `cases`; `messages` | as their lists |
| Member: levels | none (a button) | | |
| Tags: list, a tag | list, tag | `tags` | edits, imports, uses |
| Auto responses: list, a rule | list, rule | `autoresp` | edits, imports, uses |
| Rewards | rewards | `levels`, `settings`, every 60 s | rewards, syncs draining, the mode; role names |
| | resync count | still | asked when the dialog opens |
| Emoji | list | `settings`, every 60 s | Discord; the server's own 1-minute cache bounds the calls |
| | search, resolve, previews | still | a search is a question, not a state |
| Role and channel pickers | roles, channels | every 60 s | Discord |
| People's names, member search | | still | names come with each list |
| Imports, exports, tests | | still | one-off |
| Sign-in, setup | `/api/setup`, `/api/brand` | keep their polls | no session, so no feed |

Channel, role and emoji changes could be topics through gateway events, but the host doesn't support
those events, and a new channel showing in a picker within a minute is enough.

**Going**: the overview's *Refresh* button and 30 s interval, the rewards' 3 s and the restart's 2 s
polls, brand's interval while signed in. A restart under way is over when the feed's `epoch` differs from
the one before it; the loop doesn't back off meanwhile. **Staying**: *Retry* on a failed load, and
*Reload* on a conflict, which is a decision about one's own edit.

### 8. Lists

A live list must show new rows and never move what someone is reading. `useList` takes the row's key
and its order, and refreshes in one of two ways:

- **Newest first** (cases, messages, audit, binding, timeline, access history): only the **first page** is
  fetched, however many are loaded.
- **By name or type** (tags, auto responses): every loaded page, since a change can be anywhere. These
  change by hand, a few times a day, apart from use counts.

The answer is compared with what is on screen:

1. **Same rows, new content**: applied in place.
2. **Rows added or gone, nobody reading**: applied. For a newest-first list the fresh first page then
   replaces the loaded pages, and *Load more* continues from it; what goes is below the fold.
3. **Rows added or gone, someone reading**: rows on both sides get their new content, no row is added
   or removed, and a button appears, stuck under the header: **"3 new"**, **"50+ new"** when the
   first page has no row in common with the list, or **"Changed"** when rows only left or moved. It
   applies the answer, scrolls to the top and moves focus to the list. Scrolling back to the top
   applies it too.

**Reading** means: the marker above the first row is out of view, or the list holds the focus, a text
selection or an open menu. The button is announced politely, once per appearance, not per count. Inserting
above the view and correcting the scroll position was rejected: the browser's own anchoring isn't
everywhere, and doing it by script fights a phone's momentum scrolling.

**Known limit**: in a newest-first list, rows past the first page keep their content while someone
reads there. A case voided meanwhile shows so once opened, or once the list is back at the top.

A raid of 400 cases is, for a watcher, one 50-row query every 6 s and a rising count. A search that takes
1.5 s repeats at most every 15 s.

`When` and the case's *Ends* take the time from one shared 30 s clock, so "2 minutes ago" moves and a ban
reads *Expired* without a fetch.

### 9. Forms

**A form edits a base: the version it started from. Refetches never change the base of a form with edits.**
The base is held by the form, never read from the cache at save time. `web/src/app/form-base.ts` gives
every form the same three answers:

| The stored version moved and the form | The person sees |
|---|---|
| has no edits | the new values, in place; the focus stays |
| has edits | the edits untouched, and at once the notice a refused save shows today: the revision, who or what and when, and *Reload*. Save is off until then |
| has edits and the record is gone | the edits untouched, "Deleted", Save off |

The notice comes earlier than the `409`, but the `409` stays the authority: a save that races a change
is refused as now. While the form's own save is in flight a new version raises nothing.

| Form | Today | Changes to |
|---|---|---|
| Settings group | base held in the draft | the notice also from a refetch; *Reload* rebases, as now |
| Modes | base read at save | base held; it advances by itself while the edited modules' stored modes are the same |
| Access: group, grant, scope | base read at save | the same, per record: another record's change is no conflict |
| Auto response | base sent; the form is keyed by `updatedAt`, so a refetch would wipe it | keyed by ID, base held; the button reads *Discard and reload* |
| Tag | no base | `EditTag` gains `baseUpdatedAt`; `409` `conflict` when it moved; then as auto responses |
| New, add and import forms | no base | nothing to conflict with; refused saves as now |

- Pages render their data whenever they have some; an error replaces a page only when it has none.
- A confirmation dialog whose record is gone closes with the server's `404` line, as now.
- Every form reports unsaved edits to one place, which the leave guard and §10 read.

### 10. A new version of the app

`app` in an answer differs from the one `/api/me` gave: the tab runs old code against a new server, whose
answers may have another shape. From then on the loop asks the feed but refetches nothing, and a banner
says **New version** with *Reload*. The tab reloads by itself when no form has edits and either nobody
touched it for 60 s or it just became visible. The address holds page and filters, so only the scroll
position is lost. An unattended screen therefore updates itself and an edit is never lost.

### 11. Joining

**A new module**: one `announce_changes` line per table in its migration, the topic constant in `api.go`,
`On(topic)` or `Unwatched()` on each `GET`, `meta` on each query, and the form rules of §9. A test
compares the topics the triggers name with those the routes name, so a typo fails.

**Branches in flight**: whichever merges second does the joining.

- **Sticky messages** (ADR 0024): topic `sticky` on `stickies`; `Changed` when an item ends or is due for a
  retry (`problem` and `retryAt` are in memory); `pollFor` and its 3 s interval go. The form already
  holds its base; it takes the shared notice. The channel's name: every 60 s.
- **Honeypot card** (ADR 0021): the settings are the `antispam` group, so the form is live already and the
  preview draws the draft. The count needs `announce_changes('honeypot_hits', 'honeypot', 'insert',
  'update')` and `On` on the route that serves it.
- **Issue filing** (ADR 0026): topic `github-filings` on `github_filings` and `github_filing_blocks`; topic
  `github-setup` on `github_filing_account`, `github_filing_targets` and `github_forms`. The *Waiting* tab
  is a newest-first list whose rows leave when decided: *Changed* covers that. Approve and reject on a
  filing already decided answer `409`, and the page shows the filing as it is. `github_drafts` isn't
  announced.
- **Moderation tools** ([ADR 0025](0025-moderation-tools.md)): cases arrive through `cases`. A topic
  `mod-active` covers its pending unbans, `mod_channel_locks` and `mod_channel_actions`, for the Active
  and Channels pages and the member page's panel. The page that waits for a running purge hears it
  instead of polling the row. Timeouts and channel delays come from the caches: every 15 s.
- **Fixed replies** ([ADR 0027](0027-fixed-replies.md)): topic `github-fixes` on `github_fixes`.
- **Follows** ([ADR 0030](0030-follows.md), Proposed): its summary is counts, so every 15 s, and no topic: a
  hint of each follow would tell staff who presses what.

## Consequences

- A change by anyone, from anywhere, shows within about 3 s on every visible tab; sampled values within
  15 or 60 s.
- One more Postgres connection, one core service and a health row. No new dependency.
- Each visible tab makes 20 small requests a minute. Hidden tabs make none.
- CLI settings changes apply without a restart; `configuration.md`, `operations.md`, `setup.md` and
  `access.md` lose that step.
- An unattended tab is signed out after 24 hours.
- Two latent lost updates are closed (access and modes; tags), and they must be closed **before or with**
  the first refetching page.
- Rollback: an older binary ignores the notifications; the triggers can stay.
- Accepted ADRs change: dated entries in [0003](0003-module-architecture.md),
  [0004](0004-settings-in-database.md), [0006](0006-dashboard-web-foundation.md),
  [0013](0013-dashboard-history-and-actions.md), [0018](0018-access-control.md),
  [0019](0019-dashboard-first.md) and [0020](0020-module-modes.md).

### Slices

1. **`live-core`**: `core.Topic` and `Announcer`, `internal/changes`, `db.Listen`, the migrations,
   `Registry.Sync`, `On`/`Unwatched`, the feed, `X-Active`, the loop, §7 for everything but the
   `useList` pages and the timeline, §9, §10, the removals. *Done*:
   - DB tests: each table announces on each of its events, not on an empty statement nor before the
     commit; a cascade; two schemas; a cut connection marks everything and recovers; a second
     process's `settings set` reaches the live value and the page's answer; `Sync` against a `Set`
     held between commit and install; trigger topics equal route topics;
   - route tests: each topic with and without its capability, foreign and malformed cursors, the
     bucket, an unchanged `seen_at` without `X-Active`, a session idle for 24 h ending under a polling tab;
   - Vitest on fake timers: the floor, the last change of a burst, hidden and visible, `all`, back-off
     and *Offline*, a new version with and without edits, and for every form of §9 a refetch during an
     edit, a race with its own save, and a deleted record;
   - race runs of `internal/changes`, screenshots of the notices, the feature docs.
2. **`live-lists`**: §8 on every list and the timeline, the shared clock. Until it lands these lists
   behave as today. *Done*: Vitest for the three cases, reading by scroll, focus, selection and menu,
   the counts, *Load more* during a refresh, several loaded pages; a scripted raid of 400 cases against
   a running bot, watched on a desktop and at 390 px while scrolled; screenshots.

### Risks

- **A forgotten or wrong topic** makes a page quietly stale. The registration failure and the query
  client's check catch a missing one; a wrong one is for review.
- **A table with very frequent writes** announced by mistake slows every notifying commit. The table in
  §2 says what isn't announced and why; a table written per message must not be.
