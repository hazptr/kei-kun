# 0021. Honeypot notice

- Status: Proposed
- Date: 2026-12-21
- Deciders: the maintainer

## Context

The maintainer, 2026-12-21: the honeypot channel should carry a notice, posted by the bot, saying
what the channel is: a trap for spam bots, anyone who posts there is banned automatically, people
should ignore it. A feature of the bot, configured like everything else. One such message exists
today on the live deployment, posted by hand through the bot's token.

What is there, at `b020fd1`:

- `antispam` (`internal/antispam`) owns `honeypot_channel` (text or forum), `honeypot_action`
  (`ban`, `softban`) and the action queue (`actionq`, 4 workers, routes `ban`, `timeout`,
  `messages`, `member`, transient pause, drain at shutdown; ADR 0014). It is a chain step, a
  `Worker`, a `Drainer` and a `Reporter`; it isn't a `Listener` or a `webapi.Provider` yet (ADR
  0013 slice 17 `honeypot-hits` plans the provider).
- The honeypot skips bots: `Author.Skipped` (`decide.go`) is true for a bot author, and `sender`
  keeps the author for a message without interaction metadata, which a REST post never has. The
  bot's own post in the channel is never a hit. Edits aren't checked at all.
- Module modes (ADR 0020): Off builds nothing; Shadow gets `modes.ShadowREST`, which refuses every
  request but GET and HEAD, and `ShadowPoster`, which passes only mod-log posts.
- Settings are read per use (`core.Source.Current`); a dashboard save installs the new snapshot in
  the process at once; the module gets no change callback. A CLI write applies at the next start.
- `logpost` posts to log channels: no reads, no deletes, no retries, its failures count in its own
  health. The generic settings page (`web/src/sections/settings`) has no per-group content and no
  multi-line text input; sections contribute panels only to the member page (`memberPanels`).
- Permissions are server-wide (ADR 0009); per-channel checks are the follow-up `perms-channels`.
  `logpost` already declares View Channels, Read Message History and Send Messages, so they are in
  every deployment's union. Pinning needs Pin Messages, which Discord split from Manage Messages and
  which no module declares.
- The word *notice* is also ADR 0008 §5's warning notice (`warn_notice`, not built). This one is
  always the **honeypot notice**, keys `honeypot_notice*`.

Scale: 50,000 members, 100,000 messages a day, 512 MiB. The notice is one message and one row.

## Options

**A. Where the Discord work runs.**
1. **An item on anti-spam's action queue**, low priority, route `messages`, one key: the queue
   gives the transient pause and probes, the global-reset pause, the one-minute budget,
   bookkeeping time and the drain, all already tested.
2. Its own goroutine calling REST with its own backoff: a second copy of what `actionq` does.
3. `logpost`: built for log channels; no GET or DELETE, no retry, and its health would count the
   notice's failures as the log's.

**B. Remembering the message.**
1. **A row** (`honeypot_notice`: channel, message): one GET by ID at start.
2. A setting the bot writes: settings are the operator's, with an audit trail of their changes.
3. Nothing stored: scan the channel at every start. Misses a notice pushed past the scan by
   spam that stays up (Shadow, a softban, `honeypot_delete_messages` 0) and posts a second one.

**C. Seeing a change.**
1. **Compare the settings snapshot every 5 s** in memory, plus the delete and ready events: no
   Discord call unless something differs.
2. A change callback on settings groups: a core change for one consumer.
3. GET the message periodically: Discord calls for nothing, deletions seen late.

**D. Pin.** Pinning keeps the notice findable when spam stays up, but needs Pin Messages (a new
permission in every deployment's union and an edit of the bot's role), adds a "pinned a message"
system line to the channel, and isn't needed to find the message again (B1).

**E. The old notice** when the channel changes or the notice is turned off: delete it, or leave
it. Left, a message promising a ban sits in a channel where posting is now fine.

**F. The dashboard.** A panel on the Anti-spam settings page (a new `settingsPanels` contribution,
like `memberPanels`), or a page of its own: text edited on one page and previewed on another.

**Do nothing**: the hand-posted message stays, unmanaged: wrong after an action or channel change,
gone for good once deleted.

## Decision

A1, B1, C1, D: no pin, E: delete, F: a settings panel.

### 1. Settings

Group `antispam`, section `honeypot`, after `honeypot_delete_messages`:

| Key | Kind | Default | Label, help |
|---|---|---|---|
| `honeypot_notice` | bool | `true` | "Notice"; "Post a notice in the honeypot channel." |
| `honeypot_notice_text` | string, optional, `MaxLen` 2000, multi-line | `""` | "Notice text"; "Empty: the default text for the action, in the server language." |

- **The text in use**: `honeypot_notice_text` when it isn't empty, else the catalog message
  `antispam.honeypot_notice` rendered in `shared.locale` with `action` (`ban`, `softban`), `x-max`
  2000. English:
  - ban: `This channel is a trap for spam bots. Anyone who posts here is banned automatically.
    Don't post in this channel.`
  - softban: `This channel is a trap for spam bots. Anyone who posts here is removed from the
    server automatically and their recent messages are deleted. Don't post in this channel.`
- An operator's text is used as written (no placeholders) and doesn't follow the action: changing
  `honeypot_action` changes only the default.
- **Wanted**: a notice in `honeypot_channel` when the module runs, `honeypot_notice` is on and the
  channel is set; otherwise none.
- No environment variable: nothing about it is bootstrap (ADR 0019 §1). `kei-kun settings set`
  works as for any key.
- **New in `settings`**: `Opts.Multiline` (String only, `CheckSpec`), served as the field's
  `multiline`; the form renders a textarea (newlines are already allowed by `checkString`).

### 2. The message

Plain content, no embeds: `AllowedMentions` empty (an `@everyone` in the text pings nobody), flag
`SUPPRESS_EMBEDS` (no link previews), so Discord shows what the preview shows. Not pinned. Text
channels only: for a forum honeypot the notice isn't posted (`unsupported`, §5); a forum post with
its archive and adoption rules is a follow-up if a server asks.

Table `honeypot_notice` (owner `antispam`, migration `00034_honeypot_notice.sql`):

```sql
CREATE TABLE honeypot_notice (
    guild_id   BIGINT      PRIMARY KEY,
    channel_id BIGINT      NOT NULL,
    message_id BIGINT      NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

Queries: get, upsert, delete (`WHERE guild_id = $1 AND message_id = $2`). No content is stored: at
start the message itself is read.

### 3. The reconciler

A job `notice` (`core.Worker`, beside `actions`) and a `Listener`, in `internal/antispam/notice.go`.

- **The job** wakes on a 1-buffered channel and every 5 s. It compares the **wanted state**
  (enabled, channel, the text's inputs: override, action, locale) with the **applied state** in
  memory (channel, message, text, verified). Equal and verified: nothing. Otherwise, unless an item
  is already queued or the retry time (below) hasn't come, it enqueues one **notice item**. Before
  the bot's user ID is known (`self.ID()` 0, before READY) it waits.
- **The listener**: `GuildMessageDelete` and `GuildMessageDeleteBulk` naming the applied message,
  and `GuildReady` (a new session may have missed deletes), mark the applied state unverified and
  wake the job. Each is one ID compare (a bulk delete up to 100); no Discord call in a handler.
- **The item**: `actionq.Item{Key: guild ID, Name: "notice", Low: true, Routes: [messages], Drop:
  func() int { clear queued; return 0 }}`. The guild ID can't be a member's, so the item never
  queues behind a member's actions, and every notice item runs one at a time, in order: the only
  writer of the notice and its row. `Drop` gives up 0 units: a refused notice is no member's
  action and isn't counted in `Dropped actions`; the job enqueues it again.
- **The item's run** reads the settings when it runs (ADR 0014 §4, as every action does):
  1. Row from memory, else the database.
  2. A row for another channel, or nothing wanted: DELETE that message. `10008` Unknown Message or
     `10003` Unknown Channel counts as deleted. Another 4xx: logged at warn (`honeypot notice: old
     message not deleted`, `channel`, `message`, `err`), shown as *Old notice* in health until a
     restart, and given up. Transient: the item fails (retry below). Then the row is deleted.
  3. Nothing wanted: done (`off`).
  4. The wanted channel is a `shared.log_*` channel: refused (`log_channel`), nothing sent. That
     configuration would let 5 adopt an alert.
  5. A row for the wanted channel, unverified: GET it. `10008`: the row is deleted, go to 6. Found:
     PATCH it when its content (trimmed) differs from the text, it has embeds, or it lacks
     `SUPPRESS_EMBEDS`. Verified and only the text changed: PATCH without the GET.
  6. No message: **adopt before posting**. GET the channel's last 100 messages; the newest whose
     author is the bot, type default, is adopted: row upserted, then 5's comparison. Other bot
     messages there are left alone and counted in an info log. None: POST, then upsert the row.
  7. The row's write runs on the queue's bookkeeping context (5 s), so a POST that used the
     minute is still recorded. A failed write leaves the ID in memory and the item failed: the next
     item writes it.
- **Retry**: after a transient failure (5xx, network, time, 429 after disgo's retries) the job
  enqueues again no sooner than 1 minute after; after a definite one (another 4xx) 10 minutes; a
  settings change or a wake goes at once. Every call is observed under `messages`, so a Discord
  outage pauses the route and holds the item with the others (probes at 5, 10, 20, 40 s, then
  every minute): no backoff of its own.

### 4. Modes (ADR 0020)

- **Off**: the module isn't built: nothing runs and a notice already posted stays. The settings
  panel isn't shown (the section isn't registered). To remove the notice, turn `honeypot_notice`
  off while the module runs, then switch the module Off.
- **Shadow**: the job, listener and item run; reads (GET) go through `ShadowREST`; nothing is
  written to Discord. The item does steps 1–7 with every DELETE, PATCH and POST replaced by a
  would-do: `would delete`, `would edit`, `would post`, logged at info once per change of the
  wanted state (`honeypot notice: would post`, `channel`). Adoption's row write is a database
  write and runs (ADR 0020: Shadow records its own rows), so the hand-posted message is adopted in
  Shadow and going On is an edit, not a second message. A message deleted in Shadow is `would
  post`. `ShadowREST` stays the guard: the item never calls a write in Shadow, and a test fails if
  it does.
- **On**: as §3.

### 5. Status, health and the dashboard

The item keeps one status in memory: `off`, `pending` (wanted, not yet applied, or waiting for
READY), `posted`, `retrying` (with the next try and Discord's message), `failed` (with a reason:
`missing_permissions`, `channel_not_found`, `log_channel`, `refused`), `unsupported` (forum); in
Shadow, `would` (`post`, `edit`, `delete`, or none when the message matches). On `50001` or
`50013` the missing permissions are named from the caches (View Channel, Send Messages, Read
Message History in the channel, `MemberPermissionsInChannel` for the bot); unknown, the reason
stands alone. A channel absent from the cache while the guild is available reads
`channel_not_found` without a call.

- **Health** (`antispam` row): a field `Honeypot notice` (`Off`, `Pending`, `Posted`, `Retrying at
  <time>`, `Failed: missing Send Messages`, `Not posted: forum channel`; Shadow `Would post`,
  `Would edit`, `Would delete`, `Up to date`), and `Old notice` while one couldn't be deleted. The
  module is **Degraded** for `failed` (`honeypot notice: missing Send Messages`, `honeypot notice:
  channel not found`, `honeypot notice: channel is a log channel`, `honeypot notice: <Discord's
  message>`) when nothing else already made it so. `retrying` alone isn't Degraded: a tripped route
  already is.
- **Route** `GET /api/m/antispam/notice`, Need `settings.view`: `{"state", "would", "reason",
  "missing", "error", "channelId", "messageId", "url", "nextTry", "defaults": {"ban", "softban"}}`;
  `defaults` rendered in the server language (what the bot would post), `url` the message's
  Discord link. Antispam becomes a `webapi.Provider` here: name `antispam`, title "Anti-spam",
  `Cap()` `dashboard.use`, each route its own Need (slice 17's hits routes add `antispam.hits`).
  Wire types in `internal/antispam/api.go`, listed in `tygo.yaml`. It joins `TestEveryRouteGated`.
- **Settings panel**: `Section.settingsPanels` (`web/src/app/sections.ts`): `{id, group, section,
  cap?, component}`, rendered at the end of that section's card on the group's page, given the
  form's draft values (`value(key)`), for viewers whose `/api/me` lists the providing section. The
  antispam web section (`web/src/sections/antispam/`) adds one, `honeypot` in `antispam`: a
  **preview** of the text the draft would post (the draft text, else `defaults` for the draft
  action; *Off* when the draft turns it off or clears the channel; marked *Unsaved* when it
  differs from what is saved), as plain text with line breaks kept; and the **status** line from
  the route ("Posted" with *Open in Discord*, "Shadow: would edit", "Failed: missing Send
  Messages", "Retrying at 14:05", "Not posted: forum channel"). It refetches after a save and every
  5 s while `pending`. A section with no routes gets no navigation entry (`shell.tsx`), so the
  antispam section adds none until slice 17.

### 6. Permissions

`antispam.Permissions` gains Send Messages and Read Message History (ADR 0009's per-module rule:
the GETs need history). The union doesn't change (`logpost` declares both). Pin Messages isn't
needed. In the honeypot channel the bot needs View Channel, Send Messages and Read Message History;
a channel overwrite denying one shows as `failed` above until `perms-channels` checks the channel
itself.

### 7. Hard cases

- **Outage, REST failing**: the item fails, its calls count on `messages`; 5 in a row pause the
  route, the item is held with the deletes and probed; the job's next try is at least a minute
  away. Status `retrying`; health Degraded through the route. Nothing is lost: the wanted state is
  the settings.
- **Global rate limit**: the queue's pause; the item waits like any other.
- **Restart or shutdown mid-post**: queued at shutdown, the item runs in the drain or is dropped
  (0 units); cut while posting, the POST may have landed with no row. The next start's item finds
  no row (or a row whose message is gone), scans before posting (§3 step 6) and adopts it: no
  second message. A crash between POST and row write is the same case.
- **Raid in the channel while the notice is (re)posted**: the raiders' messages go to the honeypot
  check, the notice's create is skipped (bot author). Bans take at most 3 of the 4 workers, so one
  stays free for timeouts, deletes and the notice. Once 500 actions wait, the low share refuses the
  notice item; it comes back when the backlog drops. Bans' deleted history and the repeat deletes name only the
  raiders' messages; the delete listener's compare skips them without a call.
- **Dashboard save against a restart**: a save is one settings transaction; the new process reads
  what committed and starts unverified, so its first item GETs the message and corrects whatever
  the old process's last edit left. Two saves within 5 s: one PATCH with the latter. A save while
  an item runs: the next item, after it.
- **Two processes**: one per deployment (ADR 0012); no cross-process lock. If two ever overlapped,
  each adopts the newest bot message; a duplicate is left (never deleted by guess) and logged.
- **Channel deleted**: no message event comes; the status reads `channel_not_found` from the
  cache, Degraded. The row is deleted by the next item (GET or DELETE answers `10003`). Settings
  are never changed by the bot; a new channel set on the dashboard gets a new notice.
- **Notice deleted by hand**: reposted at once. To keep the channel without it, turn the setting
  off.
- **Scale**: one row, one status struct, one ID compare per delete event (≤100 per bulk delete),
  an in-memory compare every 5 s; Discord calls only on change, at start and per new session.
  No memory grows with members or messages.

## Consequences

- The notice follows the settings: action, language, channel and text changes edit or move it,
  and the hand-posted message is adopted on the first run, in Shadow or On.
- Anti-spam becomes a `Listener` and a `webapi.Provider` now rather than in slice 17; slice 17 adds
  its hits routes and page to the same provider.
- Generic additions: `settings.Opts.Multiline` (field `multiline`), the web's `settingsPanels`,
  and the navigation skipping sections without routes.
- A module Off leaves a posted notice in place (§4).
- Follow-ups: a forum honeypot's notice (a forum post); an optional pin
  (`honeypot_notice_pin`, Pin Messages) if spam left up hides the notice; `perms-channels` checking
  the honeypot channel.

### Slice

**`honeypot-notice`**, one branch. Architecture check: needs ADR 0021.

- **Go**: `internal/antispam` `settings.go` (two keys), `notice.go` (job, listener, item, status),
  `antispam.go` (`Jobs`, `Listen`, `Health`, `Permissions`, `New` taking the guild ID and the
  locales), `api.go` and `section.go` (provider, route, wire types), `queries.sql` (+ generated);
  the `discordREST` interface gains `CreateMessage`, `UpdateMessage`, `GetMessage`, `GetMessages`,
  the cache interface `Channel` and `MemberPermissionsInChannel`; `internal/db/migrations/
  00034_honeypot_notice.sql`; `internal/settings` (`Opts.Multiline`, `CheckSpec`) and
  `internal/settingsapi` (`multiline`); `internal/discordtest` (`GetMessage`, `GetMessages`);
  `cmd/kei-kun/main.go` (antispam as a provider, its new arguments); `tygo.yaml`;
  `locales/en/antispam.json` (the notice, labels and help, section title).
- **Web**: `src/app/sections.ts` (`SettingsPanel`), `src/sections/settings/page.tsx` (render the
  panels), `fields.tsx` (textarea for `multiline`), `src/app/shell.tsx` (no entry without routes),
  `src/sections/antispam/` (`routes.tsx`, the panel), strings.
- **Done**:
  - Unit (synctest, `discordtest.Rest`): the text in use (default per action and locale, override,
    trimmed compare); each step of §3: post and row, nothing to do, edit, deleted then reposted,
    adopt instead of post (newest own message, others untouched, embeds cleared), channel change
    (old deleted, then posted), old delete `10008`/`10003` and `403`, notice off, channel unset;
    log channel refused; forum not posted, no call; `50013` naming the missing permissions;
    transient failure observed on `messages`, next try a minute later; definite 10 minutes.
  - Shadow: every case above with no write on the fake (and through `buildHost` in
    `cmd/kei-kun/shadow_test.go`), the `would` states, adoption's row written.
  - Events: the applied message's delete and a bulk delete containing it repost; other deletes
    make no call; `GuildReady` re-verifies with one GET.
  - The notice's own create isn't a honeypot hit.
  - Queue: a notice item refused past the low share isn't counted and comes back; bans unaffected.
    Shutdown: dropped at the drain's end, then the next start adopts the message a cut POST left
    (no second POST).
  - Two settings changes inside 5 s make one PATCH; a change during a running item makes a second
    item after it.
  - Database (`internal/testdb`): the queries; the migration's owner and table lists in
    `internal/db`.
  - Settings: `CheckSpec` accepts `Multiline` on String only; `make i18n-check`.
  - Dashboard: the route per state, `defaults` in the server language, refused without
    `settings.view`; `TestEveryRouteGated`.
  - Vitest in `en-XA`: the panel on the right section, absent without the antispam section, the
    preview following the draft (text, action, off, cleared channel, *Unsaved*), each status line,
    the textarea, the navigation without an antispam entry.
  - Phone and desktop screenshots of the Anti-spam settings page: posted, Shadow would edit,
    failed for a permission.
  - Docs: `antispam.md` (Honeypot notice: what, modes, failure behaviour, permissions table),
    `configuration.md` (the two keys), `dashboard.md` (settings panels, the antispam route,
    multi-line strings), `setup.md` (permissions table), `architecture.md` (migration row, antispam's
    files and seams), this ADR's index row.
