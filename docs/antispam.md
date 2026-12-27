# Anti-spam

Package `internal/antispam`. Two independent checks run on every new message in
the bound server: the **honeypot channel** and the **duplicate detector**. Decision logic is in
`decide.go` (pure, unit-tested); Discord and database side effects are in `antispam.go`.

Anti-spam is the first step of the message chain ([architecture.md](architecture.md#the-module-host)).
A message it acts on (live mode) is dropped from the chain, so later steps never answer or count spam;
in shadow mode it always passes the message on. The chain step only decides: what a check then does
on Discord and in the database runs on the [action queue](#action-queue). Its `/status` row shows
the [honeypot notice](#honeypot-notice)'s status; the dashboard adds *Old notice* while one couldn't be
deleted, the queue *Actions*, and under *Technical*, when nonzero, *Messages remembered*, *Messages forgotten
early* and *Spammers forgotten early* ([below](#duplicate-messages)).

## Who is checked

Anti-spam looks only at message creates (not edits). A message counts as its author's, with two
exceptions:

- **User-installed apps**: a message an app posts under the authority of a member who installed it on
  their own account (not the server) counts as that member's, even when someone else clicked the button
  that made the app post it. The checks and actions apply to the installing member; the app's message is
  what gets deleted, and alerts add a *Via app* field. The duplicate check leaves out an answer to someone
  else's click: only what the installing member triggered counts as repeated by them. The member's roles come from the member cache (as
  they are when the message is handled). When the cache lacks them (they left, or the bot has just
  started and the server's members aren't all loaded yet), the message is checked as the server owner's
  if they own the server, else as a member without roles, and its action, if it triggers one, reads the
  cache again when it runs and otherwise fetches the member from Discord (within 5 s), then applies the
  exemption to them. Discord answering that they **aren't in the server** (404,
  code 10007) means they aren't exempt, so the action goes ahead: the honeypot bans them
  by ID (and lifts it for a softban) and deletes the app's message, and a duplicate run deletes the
  copies without a timeout (a non-member can't be timed out), titled `Duplicate spam: copies deleted (not
  in the server)`, with no case and no *Timeout* field. The alert then names them by mention and ID, with a
  username only if they clicked themselves; the hit's `user_tag` is empty. Any other failed fetch
  (another 404, a 5xx, a network error, the 5 s) leaves them unknown: the action does nothing, gives its
  claim back and logs a warning ([failure behaviour](#failure-behaviour)), since anti-spam can't tell
  whether they are exempt. Apps installed on the server stay exempt like any bot.

  An app reply that is deferred (posted empty while the app is "thinking", its text added by an edit)
  carries no text when it is created, so the duplicate detector doesn't see that text; the honeypot,
  which doesn't need the text, still catches it.
- **Forwarded messages**: the text and files of the forwarded message count as the message's own, for
  both checks, the `honeypot_hits` row and the alert; its cards count for the [duplicate check](#duplicate-messages)
  when it comes from another server.

It skips a message entirely, with neither check, when the sender is:

- a bot, a webhook, or Discord's system user, or the message is a system message (joins, boosts, pins…);
- **exempt**: the server owner (from the guild cache), a member whose server-wide permissions (from
  the cached roles) include Administrator, or a member in the scope `antispam.exempt`
  ([access.md](access.md#catalog); Staff by default, its groups changed with `access.manage`;
  members who aren't staff, such as trusted regulars, go in the list by a role or a custom group).
  The owner and Administrators are skipped whatever the scope holds. Moderator permissions alone
  (Manage Server, Ban, Kick or Moderate Members, Manage Messages) don't put a member in a group, so
  anti-spam acts on a moderator outside the scope like on anyone else.

If the guild or one of the sender's roles isn't in the cache, anti-spam can't resolve the sender:
the message is not checked and a warning is logged (`sender's roles not cached, not checked`). Bots,
webhooks and system messages are skipped before that. While the stored
[access settings](access.md#the-access-settings-group) are invalid at start, nobody would be exempt but the owner and
Administrators, so anti-spam is Down until they are repaired and the bot restarted.

A message in the honeypot channel goes only to the honeypot check, never to the duplicate detector.

## Honeypot channel

Set `honeypot_channel` to a channel no real member has a reason to post in. Any checked message there,
or in a thread or forum post under it, triggers `honeypot_action`. Threads are recognised from the
channel cache, which Discord fills as threads are created, unarchived or listed on connect: a message in
an archived thread the bot hasn't seen since it connected counts as the thread's own channel, not the
honeypot, unless the thread was unarchived before the message arrived.

| Step | Live | Shadow |
|---|---|---|
| 0 | With `honeypot_dm`: [DM the author](#the-dm). | nothing |
| 1 | Ban the author, deleting `honeypot_delete_messages` of their history. Audit-log reason: `Honeypot: message in honeypot channel`. | nothing |
| 2 | `softban` only: lift the ban straight away (reason `Honeypot: softban, ban lifted`). A user banned already keeps that ban: nothing is done but deleting the message. | nothing |
| 2a | Message posted through a user-installed app: delete it (same reason), since the ban's deleted history covers only the member's own messages. | nothing |
| 3 | If the ban succeeded: open a case (action `ban`/`softban`, source `antispam`, moderator = the bot, `extra.honeypot_message_id`). If a softban's unban failed, the member stays banned and the case says `ban`. | nothing |
| 4 | Record the hit in `honeypot_hits` (content, attachments with name, size, type and links, action, shadow flag, error text, case ID; for an app's message the app and a failed delete, in columns of their own). The action is `ban` when a softban's unban failed, as in the case. | same, with `shadow = true` |
| 5 | Post an alert to the mod log channel. With a case open, the alert is the case's post: one message with the case embed first ([cases.md](cases.md#mod-log-posts)). | same, titled `… skipped (Shadow)` |

The alert shows the sender (mention, username with Markdown escaped, ID), the channel, the message text in a code block (up
to 3500 characters, 2400 when the alert carries a case, so the message stays within Discord's 6000
characters even after a reason edit) and an *Attachments* field with each file name and URL.

| Outcome | Alert title | Colour |
|---|---|---|
| Live, success | `Honeypot: banned` / `Honeypot: softbanned` | red |
| Live, ban failed (nothing done) | `Honeypot: ban failed` / `Honeypot: softban failed`, with an *Error* field | red |
| Live, softban's unban failed (member still banned) | `Honeypot: banned, unban failed`, with an *Error* field `lift ban: …` | red |
| Live, softban of a user banned already (nothing done to the ban) | `Honeypot: softban skipped`, with an *Error* field `already banned` | red |
| Shadow | `Honeypot: ban skipped (Shadow)` / `Honeypot: softban skipped (Shadow)` | grey |

A failed delete of an app's message adds a `delete <id>: …` line to the *Error* field without changing
the title.

### The DM

With `honeypot_dm`, on by default, the member is sent a DM just before the ban or softban; afterwards they share no server with
the bot. It is in the server language, titled like every DM about an action ([cases.md](cases.md#member-dms)):

> You wrote in a channel that only spam bots use, so you were banned. If you didn't write there, someone else may be using your
> account: change your password, turn on two-factor authentication and remove apps you don't know under Authorized Apps.

After a softban it says "removed from the server" and "You can join again."

- It has 2 s in all; then the ban goes ahead, whatever became of it.
- It is an automatic DM: 10, then one every 5 s. In a raid the others are skipped without waiting.
- The case records it: `sent`, `failed` or `skipped`; none with the setting off.
- Someone who isn't in the server, or whose softban is skipped because they are banned already, gets none.
- For a member the bot can't ban, as it lacks Ban Members or their highest role isn't below its own, or as far as the
  cache can't tell, the DM is skipped. The ban is tried all the same.
- It is sent before the ban's outcome is known: a member whose ban then fails for the moment was told all the same, and is
  told again when a later message makes the bot try again. One whose softban can't be lifted was told they can join again.

### After the ban

Discord's ban deletes the member's messages, but sometimes leaves the latest ones up or lets one arrive after it.
After a ban or softban that worked, one confirmed only by reading it back included, anti-spam deletes those (`leftovers.go`):

- **Messages from before the ban.** From the honeypot message on it notes which messages of the member it knows: the honeypot
  message, those the [duplicate detector](#duplicate-messages) holds and those that arrive while the ban waits, at most the
  latest 100. A delete event, bulk or single, takes its messages off the list. A minute after the ban's action, what is
  still on it is deleted, in bulk per channel; usually that is nothing, and no request is made. A message deleted before
  the honeypot message came, or whose delete event overtook it, stays on the list and is asked for in vain.
- **Messages that arrive in that minute**, in any channel, are deleted at once and dropped from the message chain.
- Only as far back as `honeypot_delete_messages` said at the ban and says when they are deleted; with `0`, none.
- A member who joins again, after a softban or an unban by hand, keeps what they write from then on. So does one
  who is exempt by the time of the delete.
- What an app posts for the member counts as theirs, as [above](#who-is-checked); its answers to someone else's click don't.
- Audit-log reason: `Honeypot: message in honeypot channel`. There is no case or alert for it, the process log has
  `messages left after the ban` and `message after the ban`. A message that is gone already is no failure.

A ban that failed, that Discord refused or that was skipped (`already banned`) deletes nothing more, and neither does
Shadow. Not covered: messages older than `duplicate_window` when the honeypot message came, those a duplicate run
cleared from the detector, and lists still waiting at a restart. The deletes are low priority: in a large raid's backlog the
[queue](#action-queue) refuses them.

### Hits on the dashboard

**Anti-spam → Honeypot hits** (`/m/antispam/hits`), for holders of `antispam.hits`, lists the hits newest first in every
mode, Off too: when, the member (opening their [member page](dashboard.md#member-page)), the message and
its files, the action and the case. The action has a badge:

| Badge | Meaning |
|---|---|
| Ban, Softban | done; a softban whose ban couldn't be lifted reads Ban, with the error |
| Shadow | a trial: nothing was done |
| Failed | the ban was refused or not confirmed, or a softban's user was banned already, with the error |

- The message is a stranger's: shown as plain text, links not clickable, a long one behind **More**.
- **Via app: …** names the user-installed app that posted the message for the member; a failed delete of
  its message is a line of the error, as in the alert. Hits recorded before this was stored say nothing.
- An error is the alert's text, cut after 6 lines; hovering shows all of it.
- Files show as in the [message log](dashboard.md#the-app): an image on Discord's CDN previews from it,
  other files link, and once Discord's link has run out, or the image fails to load, **Expired**. The ban
  deletes the message, so a preview can be gone long before that. Hits recorded before the type was
  stored link their images without a preview.
- **Filters**: member, From and To (local days), all in the address. `?case=<n>` narrows the list to the
  hit that opened a case: the case page's **Honeypot hit** leads there.
- The member page has a panel **Honeypot hits** with the person's 5 latest and **All hits**.

`GET /api/m/antispam/hits`: `{"items": [hit…], "next", "people": {id: person}}`, newest first, keyset on
the row's `id`. A hit is `id`, `userId`, `at`, `content`, `files` (each `id`, `filename`, `url`, `size`,
`contentType`, `expiresAt`, as in the [Messages API](dashboard.md#messages-api)), `action` (`ban`,
`softban`), `shadow`, `failed`, `error` (at most 1,024 characters), `appId` (else `null`; named in `people`) and `case` (the case's number, else `null`). Filters, each at most once:
`member` (an ID), `case` (a number; one that doesn't exist gives an empty page), `from` (inclusive) and
`to` (exclusive) as RFC 3339 times, `before` and `limit`. Hits don't expire. The list, `member` and `case`
read only the rows they answer (`TestScaleHoneypotHits`, 100,000 hits). `from` and `to` have no index:
they read the hits newer than the page, 10 ms or less for all 100,000.

## Honeypot notice

The bot keeps one message in the honeypot channel saying what the channel is ([ADR
0021](adr/0021-honeypot-notice.md), `notice.go`, `card.go`). It is on by default (`honeypot_notice`)
and posted once a honeypot channel is set. It is a card in Discord's component layout: a heading, a
text, a picture beside them and the number of bans. Each part has a setting:

- **Heading** (`honeypot_notice_heading`), empty: "DO NOT SEND MESSAGES IN THIS CHANNEL".
- **Text** (`honeypot_notice_text`), as written, or, empty, the default for the action:
  - `ban`: "This channel is a trap for spam bots. Any message sent here results in **an immediate
    ban**."
  - `softban`: "This channel is a trap for spam bots. Anyone who posts here is **removed from the
    server** and their recent messages are deleted."
- **Picture** (`honeypot_notice_image`), an https link, empty: the bot's own honeypot. A dead link
  shows no picture.
- **Color** (`honeypot_notice_color`), the bar on the left edge, empty: none.
- **Counter** (`honeypot_notice_counter`, on): "Bans: 123", [below](#the-ban-counter).

The defaults are in the server language. Discord's markdown works in heading and text. The message
pings nobody. It follows the settings: a change to any of them, the action or the server language
edits it; a new channel deletes the old one and posts in the new; turning the notice off, or
unsetting the channel, deletes it. The `honeypot_notice` table keeps its ID and a hash of the card it
shows, one row per server; the row stays, with message ID 0, when the message is gone. The bot's own message is never a honeypot hit. The dashboard's anti-spam
settings show the card as you edit it.

**How it is kept.** A job compares the wanted state with the one last applied every 5 s and on a
wake, and queues a `notice` item on the [action queue](#action-queue) when they differ: low priority,
keyed by the server, on its own route `notice`, so its failures never pause the deletes and a raid's
bans go first. A refused or shutdown-dropped notice item isn't counted in `Dropped actions`; the job
queues it again. The item reads the settings when it runs and, with 5 s per Discord call:

1. deletes a notice left in another channel, or one no longer wanted (Unknown Message or Unknown
   Channel counts as deleted);
2. reads the stored message and edits it when the row says it shows another card; settled and only
   the settings or the count changed, it edits without reading. A **plain message** (a notice of
   before the card, or one posted by hand) is edited into the card in place. An edit Discord refuses
   leaves the message as it was and the status says why;
3. with no message, **adopts** before posting: among the channel's last 100 messages the newest card
   is taken and brought up to date. On a server that never had a notice (no row), with no card there,
   the newest plain message of the bot's is taken (default type, no rich embed, components,
   attachments or reply, not through a webhook or for an interaction). Other such messages are left
   alone and counted in an info line. None found (`honeypot notice: scan found no notice`), it posts
   one.

So a notice of the version before, or one posted by hand through the bot's token before the first
run, needs nothing: it becomes the card on the first run On. Once the server has had a notice, the
bot's plain messages in the channel are never touched. A notice without a row and with more than 100
newer messages after it isn't found and a second one is posted; delete the old one by hand.

Once applied, nothing is read again until something may have changed it: a delete or bulk delete
naming the message, any delete in the honeypot channel while a notice item is queued or running and
no message is recorded (it may be the one just posted or found), a new gateway session (`GuildReady`), or
the host dropping such an event. Each makes the next item read the message again, and repost it if
it is gone.

**Modes.** In Shadow the item reads but writes nothing to Discord: each delete, edit or post is a
would-do, logged once per state (`honeypot notice: would post`, `would edit`, `would delete`) and
shown in health. It stores a row only by adopting, so a hand-posted notice is adopted in Shadow and
going On edits it rather than posting a second; a row left for another channel is kept for On to
delete. Off, anti-spam isn't built and a posted notice stays up, promising a ban nothing enforces:
the mode control says so at Off. To remove the notice, turn `honeypot_notice` off while anti-spam
runs, then switch the module Off.

**Status** (the *Honeypot notice* in health): `Off`, `Not posted yet`, `Posted` (a link to it),
`Not posted`, or `Trying again` with *Notice error* and *Notice next try*; in Shadow `Would post`,
`Would edit`, `Would delete` or `Up to date`. *Old notice* links one the bot couldn't delete, until a
restart. Anti-spam is **Degraded** while the notice failed (with Discord's reason), its channel was
deleted, is a log channel (the mod log's, one of Logging's or the reports': never used) or a forum (forum honeypots aren't
supported yet); the problem leads to `honeypot_channel`.

**Failures.** A failure is logged at warn (`honeypot notice failed`) and shown in the status; it
isn't counted in `Failed actions`, which stays about members' actions. A transient failure (5xx, network, timeout, 429 after retries) retries no sooner than
a minute later; a refusal (another 4xx) ten minutes later, with Missing Permissions or Missing Access
naming what the bot lacks in the channel when the caches can tell. A settings change or a delete
event goes at once. An old notice whose delete is refused is warned about (`honeypot notice: old
message not deleted`), shown as *Old notice* and given up. A failed row write keeps the message's ID
in memory for the next item, which writes it without posting again. A picture link Discord refuses
fails the notice, and one that is up stays as it was; it never falls back to another layout.

### The ban counter

The number is `honeypot_notice_count_start` (bans made before, by another bot say) plus the server's
rows in `honeypot_hits` whose ban went through. Shadow hits, failed bans and hits whose row couldn't
be written don't count; a softban whose unban failed does.

- **When it changes.** The first ban the card doesn't show makes an edit due 5 minutes later, by the
  same low-priority `notice` item: at most one edit per 5 minutes for the count. A settings change
  edits at once, with the count then.
- **In a raid** of hundreds the bans go first and the card follows every 5 minutes, the last time
  with the whole count. While the queue has no room for low-priority work the edit waits.
- **In an outage** of Discord it is retried as any notice failure, with a count read at most about 5
  minutes before it gets through; with the database down nothing is sent.
- **After a restart** the bans are counted and the message read once, and edited only if the number
  or anything else differs.

## Duplicate messages

Every checked message outside the honeypot is reduced to a set of **keys**:

- **Text**: the content normalised (Unicode NFKC, lower case, invisible characters such as
  zero-width spaces, direction marks and variation selectors removed, runs of whitespace and of blank-looking
  characters collapsed to one space, trimmed).
  Counted only if at least `duplicate_min_text_length` characters long. An emoji, a channel
  mention and a command mention are one character there, though over 20 in Discord's code; a user or role
  mention, which notifies, counts as its code (`<@…>`).
  Normalising stops at 1024 characters: a longer text is keyed by those and a hash of the rest of the
  original content, so past that point copies match only if byte-identical, and it always counts.
- **Attachments**, one key each, always counted. Images are fingerprinted by size, dimensions and
  Discord's thumbhash placeholder (so a re-upload under another name matches); other files by size,
  content type and lower-cased file name. Files are never downloaded.
- **Cards**, a key of their own, apart from the text's: a poll's question and answers, and what a user-installed app shows
  in embeds (title, description, fields) and text components. Normalised as text is, and counted only if that text has
  `duplicate_min_text_length` characters. The message's text and files, links, pictures, buttons, menus and an embed's
  author and footer are in the key too, so cards that differ there aren't copies, but don't add to the length. An uploaded
  picture without a thumbhash is never a copy of another. Link previews never count, since Discord adds them
  to one copy and not to another: any embed of a member's own message, any whose type isn't `rich`, and one with a link of
  its own when the message's text has a link. A forwarded message doesn't say who wrote it, so its cards are read as an app's;
  they count only if Discord says it comes from another server, so that passing on this one's announcements isn't spam.

The detector keeps, per user and in memory, the keys of their posts from the last `duplicate_window`
(by message timestamp, inclusive at the edge; events arriving out of order are handled). A message without a key
(a short text, a sticker) is held too, for a [honeypot ban](#after-the-ban), but is never a copy. When any one
key has been posted within the window in `duplicate_channels` or more distinct channels, or
`duplicate_copies` times in any channels (not for cards: an app may answer the same again and again), the run
**triggers** and the user's tracked history is cleared, so the same copies don't trigger again.

While the run's action is queued or running, and for a minute after it (on the bot's clock), any
further message from the user carrying the key that triggered is a **late copy**, usually one already
on its way when the timeout landed: it is
deleted (reason as for the run) and nothing else happens (no timeout, case or alert; in shadow mode only
the process log notes it). Other messages are checked as usual, and after the minute copies start
a new run.

On a trigger:

| Step | Live | Shadow |
|---|---|---|
| 1 | Time the author out for `duplicate_timeout`, unless a timeout of theirs ends later. Reason: `Duplicate spam: same message in N channels within W`, or, below that many channels, `Duplicate spam: same message N times within W`. | nothing |
| 2 | If the timeout succeeded: open a `timeout` case (source `antispam`, `expires_at` set). | nothing |
| 3 | Delete every tracked copy carrying the key (including repeats in the same channel), whether or not the timeout worked. | nothing |
| 4 | Post an alert to the mod log channel, pinging `alert_role` if set. With a case open, the alert is the case's post, as for the honeypot. | same, titled `… skipped (Shadow)`, no ping |

**One spammer, one action, one alert.** A run whose member the honeypot banned, or another run acted on,
less than a minute ago only deletes its copies, later ones too until that minute is over: no timeout, case
or alert (a copy that is gone already is no failure). A run that starts while the member's honeypot
action is queued goes behind it, once: at its next turn it acts even if another ban waits by then. Text and
picture of one burst, or a burst through the honeypot too, are thus one ban or timeout. A ban that failed or
that Discord refused holds back no run: the timeout follows, with its own alert. So does the ban, when the
honeypot message comes after a finished timeout. In Shadow the same holds: one alert, the other runs'
deletes in the shadow log.

The alert shows the sender (name escaped), the triggering message's text or, without any, its cards' (up to 3000 characters, 2400 with a case), the
channels, the number of copies, the timeout length and, if any step failed, an *Errors* field listing
each failure. Live title `Duplicate spam: timed out` (orange), or `Duplicate spam: timeout failed` when the
timeout failed, or `Duplicate spam: copies deleted (not in the server)` for an app's owner Discord says
isn't in the server (no timeout, case or *Timeout* field; [who is checked](#who-is-checked)), or `Duplicate spam: copies
deleted (already timed out)` when the author's own timeout ends later (no case; *Timeout* says until when); shadow title
`Duplicate spam: timeout and deletes skipped (Shadow)` (grey).

The ping only notifies if Discord lets the bot mention the role: the role must be mentionable (Server
Settings → Roles → *Allow anyone to @mention this role*), or the bot needs Mention Everyone. Otherwise
the alert is posted without a notification.

Duplicate runs are not stored in the database apart from the case. The detector's memory is lost on
restart.

The detector holds at most 100 000 posts (keys stored as 64-bit hashes; ~22 MiB at the bound). Past
that it forgets the oldest post whoever sent it, so under a flood the effective window is shorter
than `duplicate_window` (about 33 s at 3000 posts a second). Each post forgotten while still inside
the window is counted (*Messages forgotten early*), warned about at most once a minute (`duplicate detector
full, oldest posts forgotten`) and makes health Degraded for a minute (`Too many messages: duplicates
checked over 33 s only`). The burst claims (late copies, honeypot repeats) keep at most 16 384 settled claims (~6 MiB); past
that the earliest settled is forgotten (*Spammers forgotten early*, `Too many spammers at once: some may be
counted twice`, Degraded for a minute), and a later copy from that member starts a new run. Claims whose action is still queued
or running are never forgotten. Health also shows *Messages remembered*, the posts held; the 100 000 counts
places in arrival order, including those of runs a trigger cleared until they age out, so the
detector can be full with fewer posts tracked.

## Action queue

The chain step decides (staff and exemptions, the honeypot, the duplicate detector, the burst
claims below) and queues the rest as one **action**: a honeypot hit's ban, case, hit row and alert; a
duplicate run's timeout, case, deletes and alert; the deletes of honeypot repeats, late copies and [what a ban left up](#after-the-ban).
A message is dropped from the chain once anti-spam decides to act, whatever then happens to the
action (dropped by the queue included). So a ban waiting on Discord's rate limit (all bans in a
server share one bucket) holds up neither the chain nor anyone else's timeout or deletes. The chain
step makes no Discord call: the member behind a user-installed app's message, when the member cache
lacks them, is fetched by the action ([who is checked](#who-is-checked)). The queue is the shared `actionq` ([ADR 0014](adr/0014-action-queue.md)
§4, [architecture.md](architecture.md)), keyed by member and configured with the sizes below.

- **Order** (a duplicate run goes [behind a waiting honeypot action](#duplicate-messages)): each member's actions (for a user-installed app's message, the installing member's) run
  **in the order they were queued, one at a time**: a member's honeypot action and duplicate action
  never run at once, even when the app's message and the member's own reached the chain on different
  shards. Actions of different members run in no set order.
- **The verdict for an app's message**: for an app owner the cache lacks, the step returns `Drop` (live
  mode) once it queues an action, before the action finds out whether they are staff or exempt; for one
  who is, the action then does nothing. No later chain step reads bot-authored messages today, so this
  changes nothing; a future step that reads app messages must not treat anti-spam's `Pass` or `Drop` as
  final for them.
- **Workers**: 4, taking members in turn. At most 3 run bans at once, so in a raid one worker always
  stays free for timeouts, deletes and members who aren't being banned.
- **Settings at run time**: an action reads the settings when it runs, not when it was queued: a
  member made exempt or staff since (their roles from the member cache, else as the
  message carried them, else, for an app's owner the cache lacked, fetched from Discord), or a
  honeypot action or channel changed, applies; the timeout length, the
  alert ping and the mod log channel are the current ones. An action that finds nothing left to do
  gives its burst claim back, so the member's next message is checked afresh. A run's timeout, case,
  deletes and late copies all use the reason taken when the run triggered.
- **Budget**: each action gets one minute for its Discord calls, from when a worker picks it up; time
  spent queued costs none. Fetching an app's owner takes at most 5 s of it, so a stalled member route
  holds a worker (and, for a honeypot action, one of the 3 ban slots) 5 s, not the minute. Its hit row, case and alert then get 5 s of their own, so a ban that used up
  the minute, or was cancelled at shutdown, is still recorded and alerted.
- **Deletes**: a member's repeat and late-copy deletes join the member's batch while it is still
  queued, up to 100 per batch, so a flood from one member while their ban waits takes one queue slot
  per 100 messages. A batch runs at its place in the member's order, so a delete that joins it may run
  before an action the member queued after the batch. When it runs it re-checks each message like an
  action (shadow mode, exemption, still in the honeypot for a repeat, still covered by the ban for a leftover; an app's owner the cache lacks is
  fetched once for the whole batch, and if that fails only their app messages are skipped), then deletes per channel and
  reason in bulk, each message once, up to 100 a call; a message alone in its group is deleted singly.
  A bulk delete Discord refuses with a 4xx (one message it won't take fails the whole call) is redone
  as single deletes; one cut short by a 429, a 5xx or the action's time is logged as failed and not
  retried, and its messages stay up. Bulk deletes show in the message log as `Messages bulk deleted`
  posts with a transcript ([logging.md](logging.md)), not as single deletes. Discord refuses to bulk
  delete messages older than 14 days; repeats and late copies are minutes old, but one older than 14
  days less an hour is deleted singly.
- **Bound**: 1000 queued actions in all, and 512 MiB of estimated memory over the queued and running
  ones ([ADR 0014](adr/0014-action-queue.md) G9c). Each action closes over the whole message it acts
  on, so it is sized when queued (the message, the sender, a duplicate run's verdict, plus 512 B), and
  a delete joining a batch is charged as it joins (its message plus its share of the batch). Bans,
  softbans and duplicate runs are **protected**: they may use every slot and byte. Delete batches are
  **low priority**: a new batch, or a delete joining one, is admitted only while fewer than 500
  actions wait and the queued memory stays within 256 MiB, counting the protected actions too, so
  during a large raid's backlog every delete is refused. A queue full by count, by memory or for its
  low share **drops** the new action, never a queued one: nothing is done for that message (no ban,
  case, hit or alert; the message stays up), its burst claim (or delete batch) is released so the
  member's next message acts again, what it gave up is counted (`Dropped actions`: one per offence,
  one per delete in a batch or refused from one; `Dropped protected actions`: those of bans,
  softbans and duplicate runs) and logged at warn at most once a minute (`actions dropped`, with the
  counts and the reasons: `dropped`, `protected` (the protected units among them), `reason` (the
  last drop's: `queue full`, `queue bytes full`, `low-priority share full` or `shutdown`) and, when
  `protected` is nonzero, `protected_reason` (the last protected drop's, never the low share), and
  the module reports Degraded for a minute (`Actions: Full: important items dropped`
  after a protected drop). A dropped ban leaves the raider in the
  server until they post again; a dropped duplicate run leaves the spam up; a dropped delete leaves
  that message up, though for a honeypot repeat the ban usually removes it with the member's last
  hour of messages (not after a failed ban or a softban, with `honeypot_delete_messages` at 0, or for
  a user-installed app's message).
- **Notice of dropped actions** ([ADR 0014](adr/0014-action-queue.md) G5, G17): staff get a mod-log
  post naming the members whose ban, softban or duplicate run the queue dropped (deletes aren't
  listed). Drops at the bound (`queue full`, `queue bytes full`) are collected into a period that
  closes a minute after the last drop, or 10 minutes after the first, whichever is earlier; the
  post comes then, at least 10 minutes after the previous one (at most 6 an hour), and not while a
  global rate limit pauses the queue (it waits for the reset). A member whose later offence was
  queued before the period closed is taken off the list. Drops at shutdown get one post at the
  end of the drain. The post is titled `Actions dropped for <n> members`, with one embed per kind
  (`Anti-spam's queue was full from <time> to <time>.` or `The bot shut down with these actions
  waiting.`, then `An action for each member below was dropped; they may still be in the
  server.`), the members' IDs as text in a code block, at most 100 (`…and <n> more`, or `…and more
  than <n> more` past 10 000 members), and pings nobody. It goes ahead of the mod log's waiting
  alerts. The process log keeps every list at warn (`members with dropped actions`,
  [logging.md](logging.md#failure-behaviour)), the record when the post is lost: no mod log
  channel, the channel unwritable or REST down (the send fails), a global rate limit at shutdown
  outlasting the 5 s the bot has left to post, or the process killed without a shutdown (then
  neither). Each process reports only its own drops, so a restart loop posts once per restart.
- **Backlog**: the dashboard shows what waits, its size (the estimate, running actions included) and
  the oldest; the module reports Degraded while 500 or more are queued, the oldest has waited 2
  minutes or 256 MiB is queued.
- **Global rate limit**: while Discord or Cloudflare has the bot wait out a global 429
  ([operations.md](operations.md#discord-rate-limits)), the workers start no action: the queue keeps
  its actions, their claims and their order, and the module is Degraded, with when the wait ends. Actions already running are not
  stopped: their calls wait for the reset, or, when it ends after their minute, fail at once unsent
  and give back their claims, so a reset costs at most the four running actions. When it passes, the
  workers go on in the queue's order. New actions are still queued, and dropped at the bound as usual.
- **Discord failing** ([ADR 0014](adr/0014-action-queue.md) G3): each Discord call an action makes
  counts under one of four **routes**: `ban` (bans, and lifting a softban's ban), `timeout`,
  `messages` (single and bulk deletes) and `member` (fetching an app's owner). A 5xx, a failed
  connection or a timed-out call is a failure; any answer (a success, a 4xx, a 429 after disgo's
  retries) resets the count, except to reading a ban, which says nothing about whether bans go through. **5 failures in a row** on a route, each within a minute of the one
  before, **pause** it: a queued action that depends on the route (a honeypot action on `ban`, a
  duplicate run on `timeout`, a delete batch on `messages`, and each of them on `member` when its
  app owner is to be fetched) is **held**: it keeps its place in the member's order, its burst
  claim and its memory, so the member's further honeypot messages are repeats, batched behind it,
  not new actions, and no failed alerts pile up. Actions on other routes run on (in a member-fetch
  stall the cached raiders' bans go on at the ban bucket's rate); a delete inside a honeypot action
  or a duplicate run counts on `messages` without holding it. At most 8 actions fail per route
  before it pauses (5 to trip it, up to 3 already running). After 5 s one held action runs as the
  route's **probe**: if Discord answers, the route resumes and the held actions run in order;
  if it fails, the next probe comes 10, 20, 40 s later, then every minute, so the backlog runs
  within a minute of Discord's return, and a probe costs one action, ~62 an hour per route in a
  long outage. Held actions never expire, however long the pause. They still take the queue's
  slots and memory, so a long outage during a raid fills the queue and new actions are dropped at
  the bound, including those of routes that work (a duplicate run while `ban` is paused). `/status`
  shows `Paused routes` (`none`, or `ban until <time>`, `member probing`) and the module is Degraded
  (`paused: ban failing, <n> held, next try <time>`); the process log has `actions paused:
  transient failures` (warn) and `actions pause extended`, `actions resumed` (info)
  ([logging.md](logging.md)). The notice of dropped actions waits while a route is paused with
  actions held on it or its probe runs, at most 10 minutes after the route paused; a route whose
  pause has ended with nothing waiting for it holds nothing. In shadow mode actions are held too and
  their shadow alerts come once the pause ends. A restart starts with every route working.
- **Failures**: an action's errors are logged together at error level (`action failed`, with the
  action and the member as `key`) and counted (`Failed actions`); a panic is logged (`action
  panicked`) and counted the same way, and the worker goes on.
- **Shutdown**: the workers outlive the job (`actions`), so actions queued while the host drains
  the chain still run. Once the chain's shards have returned, the host drains the queue (anti-spam is
  a `core.Drainer`) within what is left of its 10 s: it runs what is queued, then stops. If the drain
  runs out first, the running actions are cancelled and what is still queued is dropped (counted,
  logged with the reason `shutdown`, and part of the host's `shut down host` error as `drain
  antispam: …`); anything queued after the drain began is dropped too. If the shards used the whole
  10 s, the drain has no time: what waits is dropped at once. With a global rate limit pending when
  the drain begins (or recorded during it), what waits is dropped at once the same way, reason
  `shutdown` (`drain antispam: global rate limit; <n> actions dropped`), rather than run against the
  reset; the running actions finish as usual. Actions held by a paused route are dropped at once
  too, wherever they stand in the member's order (`drain antispam: routes paused (ban); <n>
  actions dropped`, joined with the global cause when both), and listed in the shutdown notice;
  the member's later actions that need no paused route (a delete batch behind a held ban) still
  run. A route probing when the drain begins runs its probe, and the rest if the probe succeeds. The running actions are cancelled 5 s
  before the drain ends (at most half of what is left), so their hit rows, cases and alerts fit
  before it; what is still unwritten at the drain's end is cut, and the drain returns within the
  host's 10 s. The bans and duplicate runs dropped at shutdown are listed in one notice (above),
  queued before the drain returns and sent first when the bot posts what is left. The actions the
  cut cancelled are not listed: they ran, so they count as `Failed actions` with their own alert
  (a ban or timeout cut) or `action failed` error (an action cut while fetching an app's owner).

## Shadow mode

Anti-spam's shadow mode is its **module mode** Shadow ([ADR 0020](adr/0020-module-modes.md); the
`modules` group's `antispam` key, Off by default, set on its page on the dashboard and applied at
the next start). In Shadow anti-spam takes **no action on Discord**: no ban,
unban, timeout or delete, no case, no role ping. Everything else still happens: detection, the
`honeypot_hits` row (with `shadow = true`), the process log line and the grey `… skipped (Shadow)` alert. Repeats
are handled as in live mode (one alert per burst, late copies only logged), so the alerts match what
live mode would do. Its Discord REST client refuses every write but reads, and its poster passes
only posts to the mod log, so a missed check can't act either. A mode is fixed for a run: switching
between Shadow and On takes a restart, and nothing queued in one mode runs in the other. Going live:
[setup.md](setup.md#going-live). Event logging ([logging.md](logging.md)) is not affected by
anti-spam's mode. Off: anti-spam isn't built, checks nothing and its row reads Off; a posted
[honeypot notice](#honeypot-notice) stays up. The notice's would-dos in Shadow:
[above](#honeypot-notice). Each skipped action is also in the dashboard's [shadow log](shadowlog.md).

## Access

Declared ([access.md](access.md#catalog)): the scope `antispam.exempt` (skipped by every rule;
Staff by default, edited with `access.manage`) and the capability `antispam.hits` (reading
honeypot hits, [above](#hits-on-the-dashboard); Staff, sensitive). The settings page
has the list under Exceptions; it is stored in the `access` group. The honeypot's channel, action and
deleted messages and the duplicate check's five settings are protected (`settings.protected`): with them
and the list, whoever has only `settings.antispam` could have the bot ban or time out anyone.

## Configuration

The `antispam` settings group; alerts go to the mod log (`shared.log_mod`), and `antispam.exempt` in the
`access` group says who is skipped (Staff by default). Keys, defaults and limits:
[configuration.md](configuration.md).

## Required permissions

| Permission | For |
|---|---|
| Ban Members | honeypot ban and softban |
| Moderate Members | duplicate-spam timeout |
| Manage Messages | deleting duplicate copies, honeypot repeats and app messages in the honeypot |
| View Channel in the honeypot channel and every watched channel | receiving the messages |
| Send Messages and Read Message History in the honeypot channel | the [honeypot notice](#honeypot-notice): posting it, and reading the channel to find it |
| Attach Files in the honeypot channel | the notice's own picture; not needed with `honeypot_notice_image` set |
| View Channel, Send Messages, Embed Links in the mod log channel | alerts |
| Mention Everyone, or a mentionable alert role | the alert ping; without either, Discord sends the alert without pinging |

Gateway intents: Guild Messages, Message Content (privileged), Guild Members (privileged, for the member
cache used to resolve senders). Role hierarchy: Discord refuses to ban or time out anyone whose highest
role is at or above the bot's.

## Failure behaviour

- Messages are checked per author in arrival order, one at a time; their actions run on the
  [action queue](#action-queue), per member in order, with a one-minute budget for each action's
  Discord calls (from when a worker picks it up) and 5 s more for a softban's unban, and for its hit row, case and alert.
- A ban, softban's unban or timeout **without a clear answer** (a timeout, a lost connection, a server error) is
  read back once, 2 seconds later: found done, it counts as answered, with its case. Otherwise it failed.
- A failed ban is recorded in the hit (`error`), logged at error level and shown in the alert; no case is
  opened. A softban whose unban fails leaves the member banned: the case records a ban, the hit and the
  alert say the unban failed, and it is logged at error level. The ban has to be lifted by hand; nothing
  is retried.
- A failed timeout or delete (late copies included) is logged at error level and, for a run, listed in
  the alert's *Errors* field. Nothing is retried.
- A failed case insert or `honeypot_hits` insert is logged at error level; the action and the alert still
  go ahead (the alert on its own, with no case; `case not stored` in its *Error* field). All failures of one message are logged together, once.
  Recording the post on the case, and later edits of it, are the `cases` service's
  ([cases.md](cases.md#failure-behaviour)).
- A ban, softban or duplicate run the action queue drops (a full queue or shutdown, a paused
  route's held action included) is named in a
  mod-log notice and in the process log ([action queue](#action-queue)); nothing retries it, and
  the member is acted on only if they offend again.
- Alerts are queued for the mod log channel and posted in order (see
  [logging.md](logging.md#posting)). With no mod log channel configured, actions still happen and only the
  process log records them. A failed alert post is logged at error level.
- A burst of honeypot messages from one user gets one ban attempt, case, hit and alert: while the
  action is queued or running and for a minute after it acted (or tried to) on a user, their further
  honeypot messages get no new action, case, hit or alert. The claim is taken when the action is
  queued, so messages arriving while it waits or runs are repeats too, however long it waits. In
  live mode each is deleted, in a batch queued after the member's action, since a softban, a failed
  ban or an app's message would leave it up; one that is gone already counts as deleted, and any other
  failed delete is logged at error level. In shadow mode they are only logged. The minute runs on
  the bot's clock and is lost on restart, like the detector's memory.
- **A claim is kept while its action is held** by a paused route (Discord failing, [action
  queue](#action-queue)): the member's further messages are repeats until the action runs, however
  long the pause; dropped at shutdown, it is released.
- **A claim is kept only when Discord definitely refused** the ban or timeout: a 4xx answer other
  than 429 (missing permission, the member above the bot, the member gone). A refused ban's claim stops only
  further honeypot messages, not a duplicate run's timeout. On anything else (429
  after disgo's retries, the call out of time or cancelled at shutdown, a reset connection, a 5xx)
  the claim is released, and the next honeypot message, or the next duplicate run (the detector
  starts counting afresh after a trigger), acts again with its own hit, case and alert. A dropped
  action, or one that does nothing because the settings changed while it waited, releases its claim
  too.
- **An app's owner the member cache lacks** is fetched by the action. If the fetch fails for any reason
  but Discord saying they aren't in the server (10007), the action does nothing and releases its claim,
  so their next message acts again, and the warning `app message sender unknown, not checked` is logged
  with `action` (`honeypot`, `duplicates` or `deletes`), `message`, `user` and `err`; a delete batch
  logs one for the fetch, naming the first message it skipped and how many (`skipped`), while the
  batch's other deletes still run. It is not counted in `Failed actions`, except a fetch cut because
  the action ran out of time or was cancelled at shutdown: that is the action's failure, logged
  (`action failed`) and counted like any cancelled action, the claim released.
