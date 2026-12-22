# 0021. Honeypot notice

- Status: Accepted
- Date: 2026-12-21
- Deciders: the maintainer

## Context

The maintainer, 2026-12-21: the honeypot channel should carry a notice, posted by the bot, saying
what the channel is: a trap for spam bots, anyone who posts there is banned automatically, people
should ignore it. A feature of the bot, configured like everything else. One such message exists
today on the live deployment (a text channel), posted by hand through the bot's token.

What is there, at `b020fd1`:

- `antispam` (`internal/antispam`) owns `honeypot_channel` (text or forum), `honeypot_action`
  (`ban`, `softban`) and the action queue (`actionq`, 4 workers, routes `ban`, `timeout`,
  `messages`, `member`, transient pause, drain at shutdown; ADR 0014). It is a chain step, a
  `Worker`, a `Drainer` and a `Reporter`; not a `Listener`, `DropObserver` or `webapi.Provider`.
- The honeypot skips bots: `Author.Skipped` (`decide.go`) is true for a bot author, and `sender`
  keeps the author for a message without interaction metadata, which a REST post never has. The
  bot's own post in the channel is never a hit. Edits aren't checked at all.
- The bot posts other plain-looking messages into arbitrary channels: `github` reference replies
  (`internal/github/references.go` `send`) are resent **without** their `MessageReference` when the
  referenced message is gone, which is exactly a deleted spammer's `#123` in the honeypot. Such a
  message is a default-type bot message with a rich embed.
- Module modes (ADR 0020): Off builds nothing; Shadow gets `modes.ShadowREST`, which refuses every
  request but GET and HEAD, and `ShadowPoster`, which passes only mod-log posts. A mode change
  applies at the next start.
- Settings are read per use (`core.Source.Current`); a dashboard save installs the new snapshot in
  the process at once; the module gets no change callback. A CLI write applies at the next start.
  `checkString` refuses a string with white space at either end (`ErrPadded`).
- `logpost` posts to log channels: no reads, no deletes, no retries, its failures count in its own
  health. The generic settings page has no multi-line text input and no placeholder.
- A module's health fields (`core.Health.Fields`) show on `/status`, the dashboard's Overview and
  the Modules page.
- Permissions are server-wide (ADR 0009); per-channel checks are the follow-up `perms-channels`.
  `logpost` already declares View Channels, Read Message History and Send Messages, so they are in
  every deployment's union. Pinning needs Pin Messages, which Discord split from Manage Messages and
  which no module declares.
- The word *notice* is also ADR 0008 §5's warning notice (`warn_notice`, not built). This one is
  always the **honeypot notice**, keys `honeypot_notice*`.

Scale: 50,000 members, 100,000 messages a day, 512 MiB. The notice is one message and one row.

## Options

**A. Where the Discord work runs.**
1. **An item on anti-spam's action queue**, low priority, on a route of its own: the queue gives
   the global-reset pause, the route pause, short budgets, bookkeeping time and the drain.
2. Its own goroutine calling REST: a second copy of what `actionq` does.
3. `logpost`: built for log channels; no GET or DELETE, no retry, and its health would count the
   notice's failures as the log's.

**B. Remembering the message.**
1. **A row** (`honeypot_notice`: channel, message): one GET by ID at start.
2. A setting the bot writes: settings are the operator's, with an audit trail of their changes.
3. Nothing stored: scan the channel at every start. Misses a notice pushed past the scan by
   spam that stays up (Shadow, a softban, `honeypot_delete_messages` 0) and posts a second one.

**C. Seeing a change.**
1. **Compare the settings snapshot every 5 s** in memory, plus the delete, ready and dropped-event
   signals: no Discord call unless something differs.
2. A change callback on settings groups: a core change for one consumer.
3. GET the message periodically: Discord calls for nothing, deletions seen late.

**D. Pin.** Pinning keeps the notice findable when spam stays up, but needs Pin Messages (a new
permission in every deployment's union and an edit of the bot's role), adds a "pinned a message"
system line to the channel, and isn't needed to find the message again (B1).

**E. The old notice** when the channel changes or the notice is turned off: delete it, or leave
it. Left, a message promising a ban sits in a channel where posting is now fine.

**F. Going Off.** (1) Anti-spam's drain deletes the notice when the stored mode it restarts into is
Off: the running process doesn't see a CLI mode change, the drain's 10 s are the queue's, and a
failed DELETE at shutdown has no retry. (2) **A note on the Off choice** of anti-spam's mode
control: exact and costs nothing at shutdown.

**G. The dashboard.** (1) A panel on the settings page with a live preview and a status route. (2)
**The settings form and the health row**: the default texts as the text field's placeholder, the
status as anti-spam's health field, which the dashboard already shows. G2 meets ADR 0019 (every
setting editable, the status visible) without a new route, slot or poll.

**Do nothing**: the hand-posted message stays, unmanaged: wrong after an action or channel change,
gone for good once deleted.

## Decision

A1, B1, C1, D: no pin, E: delete, F2, G2.

### 1. Settings

Group `antispam`, section `honeypot`, after `honeypot_delete_messages`:

| Key | Kind | Default | Label, help |
|---|---|---|---|
| `honeypot_notice` | bool | `true` | "Notice"; "Post a notice in the honeypot channel." |
| `honeypot_notice_text` | string, optional, `MaxLen` 2000, multi-line, placeholder | `""` | "Notice text"; "Empty: the default text for the action, in the server language." |

- **The text in use**: `honeypot_notice_text` when it isn't empty, else the catalog message
  `antispam.honeypot_notice` rendered in `shared.locale` with `action` (`ban`, `softban`), `x-max`
  2000. English:
  - ban: `This channel is a trap for spam bots. Anyone who posts here is banned automatically.
    Don't post in this channel.`
  - softban: `This channel is a trap for spam bots. Anyone who posts here is removed from the
    server automatically and their recent messages are deleted. Don't post in this channel.`
- An operator's text is used as written (no placeholders in it) and doesn't follow the action:
  changing `honeypot_action` changes only the default.
- **Wanted**: a notice in `honeypot_channel` when the module runs, `honeypot_notice` is on and the
  channel is set; otherwise none.
- No environment variable: nothing about it is bootstrap (ADR 0019 §1). `kei-kun settings set`
  works as for any key.
- **New in `settings`**, both checked by `CheckSpec` (String only):
  - `Opts.Multiline`, served as the field's `multiline`: the form renders a textarea and trims the
    value when it sends it, so a trailing newline isn't refused as padded (`checkString` allows
    inner newlines already).
  - `Opts.Placeholder`: the message `<group>.settings.<key>.placeholder`, rendered like the label
    in the request's language, served as `placeholder` and shown in the empty input. For
    `honeypot_notice_text` it is both default texts, one per action (`Ban: …`, `Softban: …`), the
    same catalog text the notice renders (only English ships, so the request's and the server's
    language agree; the help says the post uses the server's).

### 2. The message

Plain content, no embeds; every POST and PATCH sends `AllowedMentions` empty (an `@everyone` in
the text pings nobody) and the flag `SUPPRESS_EMBEDS` (no link previews). Not pinned. Text channels
only: for a forum honeypot the notice isn't posted (`unsupported`, §5); a forum post with its
archive and adoption rules is a follow-up if a server asks.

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

A job `notice` (`core.Worker`, beside `actions`), a `Listener` and a `DropObserver`, in
`internal/antispam/notice.go`.

- **Wanted state**: enabled, channel, whether the channel is in the cache (guild available), and
  the text's inputs (override, action, locale). **Applied state**, in memory: channel, message,
  text, and **settled**: the wanted state the last item finished on, with its outcome.
- **The job** wakes on a 1-buffered channel and every 5 s. It enqueues one **notice item** only
  when the wanted state differs from the one settled, or nothing is settled (start; or something
  marked the notice unverified, which clears it), and no item is queued, and the retry time
  (below) has come. A settled state makes no call however long it lasts: Shadow's would-dos,
  `unsupported`, `log_channel`, `channel_not_found` and `posted` all settle. The only repeat is
  `failed`'s 10-minute retry (a fixed permission sends no event). Before the bot's user ID is
  known (`self.ID()` 0, before READY) it waits.
- **Unverified**: the listener's `GuildMessageDelete` and `GuildMessageDeleteBulk` naming the
  applied message (one ID compare; up to 100 for a bulk delete) and `GuildReady` (a new session
  may have missed deletes), and `EventsDropped` naming `GuildMessageDelete`,
  `GuildMessageDeleteBulk` or `GuildReady` (the host dropped a delete it may have meant), each
  clear the settled marker and wake the job. No Discord call in a handler or the observer.
- **The item**: `actionq.Item{Key: guild ID, Name: "notice", Low: true, Routes: [notice], Drop:
  func() int { clear queued; return 0 }}`. The guild ID can't be a member's, so the item never
  queues behind a member's actions, and every notice item runs one at a time, in order: the only
  writer of the notice and its row. `Drop` gives up 0 units: a refused notice is no member's
  action and isn't counted in `Dropped actions`; the job enqueues it again.
- **Route `notice`**, its own (ADR 0014 G3: a route groups calls that fail together): the notice's
  success never resumes a paused `messages` route, and its failures never count in the deletes'
  streak, nor theirs in its.
- **Short calls**: each of the item's calls has 5 s (`noticeCallTimeout`, like
  `memberFetchTimeout`), at most 4 calls, so in a raid it holds the worker the bans leave free for
  seconds, not the action's minute.
- **The item's run** reads the settings when it runs (ADR 0014 §4, as every action does):
  1. Row from memory, else the database.
  2. A row for another channel, or nothing wanted: DELETE that message. `10008` Unknown Message or
     `10003` Unknown Channel counts as deleted. Another 4xx: logged at warn (`honeypot notice: old
     message not deleted`, `channel`, `message`, `err`), shown as *Old notice* in health (with
     the message's link) until a restart, and given up. Transient: the item fails (retry below).
     Then the row is deleted. **In Shadow**: `would delete`; the row is kept, so going On deletes
     the old channel's notice.
  3. Nothing wanted: settles `off`.
  4. The wanted channel isn't in the cache while the guild is available: GET the row's message (or
     nothing without a row); `10003` deletes the row; settles `channel_not_found`. The wanted
     channel is a `shared.log_*` channel: settles `log_channel`, nothing sent.
  5. A row for the wanted channel, not settled since the last unverify: GET it. `10008`: the row is
     deleted, go to 6. Found: PATCH it when its content (trimmed) differs from the text, it has
     embeds, or it lacks `SUPPRESS_EMBEDS`. Settled and only the text changed: PATCH without the
     GET. A PATCH answering `10008` (deleted while its delete event was missed) is the GET's
     `10008`: the row is deleted, go to 6.
  6. No message: **adopt before posting**. GET the channel's last 100 messages; the newest **plain
     bot message** is adopted: author the bot, type default, no rich embed (a link preview is
     fine), no components, no attachments, no message reference. So a `github` reference reply
     resent without its reference (rich embed) is never taken. Adopted: row upserted, then 5's
     comparison. Other plain bot messages there are left alone and counted in an info log. None
     found: `honeypot notice: scan found no notice` (info), then POST and upsert the row. A
     hand-posted notice with more than 100 newer messages after it isn't found, and a second one
     is posted (documented in `antispam.md`: delete the old one by hand).
  7. The row's write runs on the queue's bookkeeping context (5 s), so a cut POST is still
     recorded. A failed write leaves the ID in memory and the item failed: the next item writes it.
- **Shadow writes a row only by adopting** (step 6, and only with no row at all, since the table
  holds one row per server and a kept row in step 2 must stay); never for a would-post or
  would-delete. With a row kept for another channel, Shadow skips step 6's scan (it couldn't
  adopt anyway) and settles on would-post.
- **Retry**, the notice's own: after a transient failure (5xx, network, time, 429 after disgo's
  retries) the job enqueues again no sooner than 1 minute after; after a definite one (another
  4xx) 10 minutes; a wanted-state change or an unverify goes at once. These floors are the
  notice's backoff: an item stops at its first transient failure and retries are at least a
  minute apart, so the queue's route pause (5 failures, each within a minute of the last) never
  triggers on `notice`. The route keeps the notice's calls out of the deletes' `messages` streak
  and under the global-reset pause.

### 4. Modes (ADR 0020)

- **Off**: the module isn't built: nothing runs and a posted notice stays, promising a ban nothing
  enforces. Anti-spam's mode control (Modules page and its settings page) shows under Off: "Off
  leaves the honeypot notice posted." (`staticModules()` entry `OffNote`, a catalog message; F2).
  To remove it, turn `honeypot_notice` off while the module runs, then switch the module Off.
- **Shadow**: the job, listener and item run; reads (GET) go through `ShadowREST`; nothing is
  written to Discord. The item does steps 1–7 with every DELETE, PATCH and POST replaced by a
  would-do (`would delete`, `would edit`, `would post`), logged at info once per settled state
  (`honeypot notice: would post`, `channel`). It writes a row only by adopting (§3), so the
  hand-posted message is adopted in Shadow and going On is an edit, not a second message. A
  message deleted in Shadow is `would post`. `ShadowREST` stays the guard: the item never calls a
  write in Shadow, and a test fails if it does. Once settled, Shadow makes no further calls.
- **On**: as §3.

### 5. Status and health

The item keeps one status in memory: `off`, `pending` (wanted, not yet settled, or waiting for
READY), `posted`, `retrying` (next try, Discord's message), `failed` (`missing_permissions`,
`refused`), `channel_not_found`, `log_channel`, `unsupported` (forum); in Shadow a would-do (`post`,
`edit`, `delete`, or none when the message matches). On `50001` or `50013` the missing permissions
are named from the caches (View Channel, Send Messages, Read Message History in the channel,
`MemberPermissionsInChannel` for the bot); unknown, the reason stands alone.

- **Health** (`antispam` row, shown on `/status`, the Overview and the Modules page): a field
  `Honeypot notice` (`Off`, `Pending`, `Posted: <link>`, `Retrying at <time>`, `Failed: missing
  Send Messages`, `Not posted: forum channel`; Shadow `Would post`, `Would edit`, `Would delete`,
  `Up to date`), and `Old notice: <link>` while one couldn't be deleted. The module is **Degraded**
  for `failed`, `channel_not_found` and `log_channel` (`honeypot notice: missing Send Messages`,
  `honeypot notice: channel not found`, `honeypot notice: channel is a log channel`, `honeypot
  notice: <Discord's message>`) when nothing else already made it so. `retrying` alone isn't
  Degraded: a tripped route already is.
- **Dashboard**: the two settings on the Anti-spam settings page (switch; textarea with the default
  texts as placeholder), the status in the health row. No route, panel or polling of its own;
  anti-spam stays without a `webapi.Provider` until ADR 0013 slice 17.

### 6. Permissions

`antispam.Permissions` gains Send Messages and Read Message History (ADR 0009's per-module rule:
the GETs need history). The union doesn't change (`logpost` declares both). Pin Messages isn't
needed. In the honeypot channel the bot needs View Channel, Send Messages and Read Message History;
a channel overwrite denying one shows as `failed` until `perms-channels` checks the channel itself.

### 7. Hard cases

- **Outage, REST failing**: the item fails; the next try is at least a minute away (the
  notice's own backoff, §3 Retry). Status `retrying`.
  Nothing is lost: the wanted state is the settings. The deletes' `messages` route is untouched.
- **Global rate limit**: the queue's pause; the item waits like any other.
- **Restart or shutdown mid-post**: queued at shutdown, the item runs in the drain or is dropped
  (0 units); cut while posting, the POST may have landed with no row. The next start's item finds
  no row (or a row whose message is gone), scans before posting (§3 step 6) and adopts it: no
  second message. A crash between POST and row write is the same case.
- **Raid in the channel while the notice is (re)posted**: the raiders' messages go to the honeypot
  check, the notice's create is skipped (bot author). Bans take at most 3 of the 4 workers; the
  notice's calls hold the fourth 5 s each at most. Once 500 actions wait, the low share refuses the
  notice item; it comes back when the backlog drops. Bans' deleted history and the repeat deletes
  name only the raiders' messages; the delete listener's compare skips them without a call. A
  shard dropping deletes in the raid unverifies the notice (one GET once the item runs).
- **Dashboard save against a restart**: a save is one settings transaction; the new process reads
  what committed and starts unsettled, so its first item GETs the message and corrects whatever
  the old process's last edit left. Two saves within 5 s: one PATCH with the latter. A save while
  an item runs: the next item, after it.
- **Two processes**: one per deployment (ADR 0012); no cross-process lock. If two ever overlapped,
  each adopts the newest plain bot message; a duplicate is left (never deleted by guess) and
  logged.
- **Channel deleted**: no message event comes; the channel leaving the cache changes the wanted
  state, so the job enqueues one item: step 4 deletes the row (Discord answers `10003`) and settles
  `channel_not_found`, Degraded. Settings are never changed by the bot; a new channel set on the
  dashboard gets a new notice.
- **Notice deleted by hand**: reposted at once. To keep the channel without it, turn the setting
  off.
- **Scale**: one row, one status struct, one ID compare per delete event (≤100 per bulk delete),
  an in-memory compare every 5 s; Discord calls only when the wanted state changes, at start, per
  new session, after dropped deletes and every 10 minutes while `failed`. No memory grows with
  members or messages.

## Consequences

- The notice follows the settings: action, language, channel and text changes edit or move it,
  and the hand-posted message is adopted on the first run, in Shadow or On.
- Anti-spam becomes a `Listener` and a `DropObserver`, and its queue gains the route `notice`.
- Generic additions: `settings.Opts.Multiline` and `Opts.Placeholder` (fields `multiline`,
  `placeholder`), and `OffNote` on `staticModules()` entries for the mode control.
- A module Off leaves a posted notice in place, said at the Off choice (§4).
- Follow-ups: a forum honeypot's notice (a forum post); an optional pin
  (`honeypot_notice_pin`, Pin Messages) if spam left up hides the notice; `perms-channels` checking
  the honeypot channel; a live preview, if the placeholder proves too little.

### Slice

**`honeypot-notice`**, one branch. Architecture check: needs ADR 0021.

- **Go**: `internal/antispam` `settings.go` (two keys), `notice.go` (job, listener, drop observer,
  item, status), `antispam.go` (`Jobs`, `Listen`, `EventsDropped`, `Health`, `Permissions`, `New`
  taking the guild ID and the locales), `queue.go` (route `notice`, `noticeCallTimeout`),
  `queries.sql` (+ generated); the `discordREST` interface gains `CreateMessage`,
  `UpdateMessage`, `GetMessage`, `GetMessages`, the cache interface `Channel` and
  `MemberPermissionsInChannel`; `internal/db/migrations/00034_honeypot_notice.sql`;
  `internal/settings` (`Opts.Multiline`, `Opts.Placeholder`, `CheckSpec`) and
  `internal/settingsapi` (`multiline`, `placeholder`); `internal/discordtest` (`GetMessage`,
  `GetMessages`); `cmd/kei-kun` (`staticModules()` `OffNote`, antispam's new arguments, the
  Modules API carrying the note); `locales/en/antispam.json` (the notice, labels, help,
  placeholder, the Off note).
- **Web**: `src/sections/settings/fields.tsx` (textarea for `multiline`, trimmed when sent;
  `placeholder`), `modes.tsx` (the Off note), strings.
- **Done**:
  - Unit (synctest, `discordtest.Rest`): the text in use (default per action and locale, override,
    trimmed compare); each step of §3: post and row, nothing to do, edit, deleted then reposted,
    channel change (old deleted, then posted), old delete `10008`/`10003` and `403` (*Old notice*
    with its link), notice off, channel unset; `50013` naming the missing permissions; every POST
    and PATCH with empty `AllowedMentions`.
  - Must-fix 1, settling: Shadow, `unsupported`, `log_channel`, `channel_not_found` and `posted`
    make no further call after settling, over simulated hours; an unverify or a wanted-state change
    makes exactly one item; `failed` retries at 10 minutes.
  - Must-fix 2: Shadow with a row in another channel keeps the row on `would delete`; going On
    (a second run, On) deletes the old notice; Shadow writes a row only by adopting with no row.
  - Must-fix 3: adoption takes the newest plain bot message and skips a `github` references
    fallback reply (rich embed, no reference) newer than it, and messages with components,
    attachments or a reference; a link preview doesn't stop adoption; `scan found no notice`
    logged.
  - Must-fix 4: the item lists route `notice`; notice failures neither count in nor pause
    `messages`, and a notice success doesn't resume a paused `messages`.
  - PATCH answering `10008`: row deleted, scan, POST.
  - Short calls: a hung GET is cut at 5 s and the worker is free well before the action timeout.
  - Shadow: every case above with no write on the fake (and through `buildHost` in
    `cmd/kei-kun/shadow_test.go`), the would-do states.
  - Events: the applied message's delete and a bulk delete containing it repost; other deletes
    make no call; `GuildReady` and `EventsDropped` naming a delete re-verify with one GET.
  - The notice's own create isn't a honeypot hit.
  - Queue: a notice item refused past the low share isn't counted and comes back; bans unaffected.
    Shutdown: dropped at the drain's end, then the next start adopts the message a cut POST left
    (no second POST).
  - Two settings changes inside 5 s make one PATCH; a change during a running item makes a second
    item after it. The channel leaving the cache makes one item that deletes the row.
  - Database (`internal/testdb`): the queries; the migration's owner and table lists in
    `internal/db`.
  - Settings: `CheckSpec` accepts `Multiline` and `Placeholder` on String only; `make i18n-check`.
  - Vitest in `en-XA`: the textarea (placeholder shown when empty, a trailing newline trimmed on
    send and not refused), the Off note on anti-spam's mode control only.
  - Phone and desktop screenshots of the Anti-spam settings page (textarea with placeholder) and the
    Overview's anti-spam row in `Posted`, Shadow `Would edit` and `Failed`.
  - Docs: `antispam.md` (Honeypot notice: what, modes, adoption and its 100-message window, failure
    behaviour, permissions table), `configuration.md` (the two keys), `dashboard.md` (multi-line
    strings and placeholders, the Off note), `setup.md` (permissions table), `architecture.md`
    (migration row, antispam's files and seams), this ADR's index row.

## Amendment (2026-12-22): the notice is a card with a ban counter

- Status: Accepted
- Date: 2026-12-22
- Deciders: the maintainer

The maintainer, 2026-12-22: the plain text should look good: a heading, a short text, a picture of
a honeypot and a live count of the bans, all editable on the dashboard with a live preview. This
supersedes §1's default texts, §2's "plain content" and "no content is stored", §3 where it deletes
the row (it now only forgets the message), steps 5 and 6 where they compare or adopt a message, and
§5's "no route, panel". Detection, the punishment, the
queue's priorities, §3's job and retries, the modes and the statuses stay.

### Options

1. **Layout**: (a) an embed: thumbnail and text, but the counter can only be a field or footer; (b)
   **Discord's component layout**: a container with an accent color, a section with the picture
   beside heading and text, and a button that can't be pressed as the counter.
2. **A plain notice** (posted before this amendment, or by hand): (a) **edit it into a card**, in one
   request that also empties its `content`: Discord refuses the edit without that and takes it with
   `""`; (b) post the card, then delete the plain one: a stop in between leaves two; (c) delete, then
   post: a stop in between, or a refused post, leaves none.
3. **Knowing what the message shows**: (a) compare what Discord returns: it rewrites component IDs
   and media links, so every version of Discord's rendering would have to be undone; (b) **a hash
   of what was sent, in the row**.
4. **The count**: (a) a counter in memory or in a column, kept beside the hits; (b) **counted from
   `honeypot_hits`**, which has every hit and is never pruned.
5. **When to edit**: (a) per ban: an edit per raider; (b) at a fixed clock time, bans or not; (c)
   **a fixed wait after the first ban the card doesn't show**.
6. **The preview's texts**: (a) copies in the dashboard's strings, in the viewer's language; (b) **a
   section route** with the server's texts and count.

### Decision: 1b, 2a, 3b, 4b, 5c, 6b

**Settings**, after `honeypot_notice`, none with an environment variable:

| Key | Kind | Default | Rule |
|---|---|---|---|
| `honeypot_notice_heading` | string, optional, placeholder | `""` | up to 200 characters; empty: the catalog's, in the server language |
| `honeypot_notice_text` | unchanged | `""` | a text already set is kept as written; empty: the default for the action, now shorter |
| `honeypot_notice_image` | string, optional | `""` | an https link whose host has a dot inside (Discord refuses others); empty: the bot's own picture |
| `honeypot_notice_color` | string, optional | `""` | `#rrggbb`; empty: no accent |
| `honeypot_notice_counter` | bool | `true` | show the counter |
| `honeypot_notice_count_start` | int | `0` | 0 to 1,000,000,000, added to the count |

**The card** (`card.go`): the container has the fixed component ID 21001, by which a scan knows a
card. The bot's picture (`honeypot.svg`, rendered to `honeypot.png` at 320 px, 17 KB, embedded in
the binary) is uploaded with the post and again with each edit, replacing the earlier upload, so an
edit never depends on a link that expired. Black is sent as `#000001`: Discord reads 0 as none.
There is one layout; a refused card is a failed notice, never a plain text instead. It pings nobody.

**The row** gains `card` (migration `00040_honeypot_card.sql`): a hash of the components and the
picture sent, `''` for unknown. A message with the component flag and the wanted hash is left alone;
another hash is an edit. The hash is cleared before an edit and written after it, so an edit that
was cut, and may have landed, is made again. The row outlives its message: when the message is
deleted, by hand or because the notice is off or moved, the row stays with `message_id` 0, so it says
whether the server has ever had a notice.

**A plain message**, from the row or adopted, is edited into the card in place, so nothing is deleted
to be posted again. An edit Discord refuses leaves the plain notice standing, `failed`, and is tried
again as any other.

**Adoption** takes the newest card. Only on a server that never had a notice, so without a row, it
takes the newest plain message instead when there is no card: the hand-posted notice. After that a
plain message is something else the bot said (a tag, an auto response) and is never touched.

**Deletes in the channel** unverify the notice (§3) only when they name its message, or when no
message is known while an item is queued or running. So a raid's deletes cause no reads while the
counter's item runs.

**The counter** is `honeypot_notice_count_start` plus the server's hits that were banned: not
shadow, and no error or a case (a softban whose unban failed has both, and the member is banned). A
hit whose row couldn't be written isn't counted. A partial index serves the count. The module
marks a count due 5 minutes (`noticeCountEvery`) after a ban, unless one is already due; the job
then queues the notice item as always (low priority, route `notice`). So the card is at most about 5
minutes behind and edited at most once per 5 minutes for the count. A changed setting takes the
count now; an item that only re-reads the message keeps the count it has.

**The dashboard**: anti-spam gets a section, `antispam.Page`, a `webapi.Provider` separate from the
module and registered whatever its mode, since the notice is set up before anti-spam is switched on:
`GET /notice` (the default texts in the server language and the bans) and `GET /notice/picture`,
both `dashboard.use`: everything in them is public in the channel. The settings form shows the
preview under the Notice switch, following unsaved changes. A picture from another site than
Discord's CDN shows as its link: the page's policy loads nothing else (ADR 0016's embed preview does
the same).

**Permissions**: `antispam.Permissions` gains Attach Files; the union is unchanged (`logpost`
declares it). In the honeypot channel it is needed only for the bot's own picture.

### Hard cases

- **A raid of hundreds of hits**: each ban sets a time in memory at most, never a call. The card is
  edited once per 5 minutes while it lasts, and once within 5 minutes of its end with the whole
  count. Bans go first; past 500 waiting actions the low share refuses the notice item, whose count
  stays due, and the job queues it again every 5 s until it is let in.
- **Discord down**: the edit is retried a minute after each failure (ten after a refusal), with the
  count last read, read again once a newer one is due: at most about 5 minutes old when it gets
  through, and followed by the rest. No post, no delete. The message shows the old number meanwhile.
- **Database down**: no count, so nothing is sent; status `retrying`, tried again a minute later.
  Hits whose rows fail to write in the outage are never counted.
- **Restart**: a count due is forgotten with the process, but the start counts and reads the message
  anyway, and edits only if the hash differs: the number is right after any restart, at the cost of
  one read.
- **A notice of the version before**: its row's hash is `''` and its message is plain, so the first
  run On edits it into the card, the same message. In Shadow it is `would edit` and stays.
- **Stopped during that edit**: it landed or not; the next start reads the message and edits it again.
- **Discord refuses the card** (a picture link it doesn't like, a missing permission): a notice that
  is up, plain or card, stays as it was; with none up, none is posted. The status says why; retried
  every ten minutes, or at once when a setting changes. Each try leaves the bot's other messages
  alone. A dead link, or one that is no picture, isn't refused: the card shows no picture.
- **The notice deleted by hand, or turned off and on**: only a card is looked for, then one is
  posted. A plain notice posted by hand after the server's first notice isn't adopted.
- **The honeypot channel changes**: the old channel's notice is deleted first, since it is no longer
  true there, then the new one posted, as in §3.
- **Shadow**: hits don't count, nothing is written, and the counter makes no work.
- **Going back to the version before**: it reads a card as an edited notice (its text differs) and
  its edit is refused by Discord; delete the card by hand and it posts its own. The migration's Down
  drops rows without a message, which that version doesn't know.

### Consequences

- Anti-spam has a dashboard section now, without a page of its own; ADR 0013 slice 17's hits page
  can add its routes there.
- `core.ErrNotColor` is new, for any setting holding a color.
- The settings page has a small map of previews by setting; another setting's preview is one entry.
