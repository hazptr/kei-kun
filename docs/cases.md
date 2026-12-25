# Cases

Packages `internal/cases` (the store, the mod-log posts and the DMs to members, a shared service) and `internal/mod` (the
`/case`, `/history`, `/reason`, `/note` and `/warn` commands, and the member actions `/timeout`,
`/untimeout`, `/kick`, `/ban`, `/tempban`, `/softban` and `/unban`). A case records one moderation action on a
member: what was done, by whom, why, and when it ends. Anti-spam opens one for each ban, softban and
timeout it carries out; the commands and [saved commands](commands.md#saved-commands) open theirs the same way. Every command: [commands.md](commands.md).

## What a case holds

| Field | Meaning |
|---|---|
| Number | Sequential per guild, from 1. Never reused: a case is never deleted. |
| Action | `warn`, `note`, `timeout`, `untimeout`, `kick`, `ban`, `tempban`, `unban`, `softban`. Shown as `warning`, `note`, `timeout`, `timeout removed`, `kick`, `ban`, `temporary ban`, `unban`, `softban`. |
| Member, moderator | User IDs. For anti-spam's cases the moderator is the bot; for a command's or the dashboard's, the staff member who acted. |
| Reason | Free text, up to 512 characters; none is allowed. |
| Source | `bot` (a command), `antispam`, `audit` (an action taken outside the bot, read from [the audit log](#cases-and-the-audit-log)), `dashboard` (a staff action from the dashboard, [Moderation](dashboard.md#moderation)), or `expiry` (the bot's own unban at the end of a temporary ban). |
| Opened, expires | When it was opened; when a timeout or temporary ban ends. |
| Active | False once the action was undone or ran out. Set for temporary bans only, so far. |
| Ended | How a temporary ban ended, with the number of the case that ended it if there is one: `over` (the bot lifted it at its end), `lifted` (someone did before), `changed` (its end was moved) or `permanent` (another ban replaced it). |
| Mod-log post | The channel and message of its post, once sent. |
| Reason edit | Who last changed the reason, and when. |
| DM | What became of the DM the action sends the member: `pending` (not sent yet), `sent`, `failed` (any send error: closed DMs, no shared server, a block, Discord failing, out of time), `off` (the moderator chose none) or `skipped` (not sent: the DM rate limit, [Member DMs](#member-dms)). Actions that send none have none. It doesn't depend on the action: warnings, timeouts, kicks, bans and softbans given by command, and the honeypot's bans and softbans ([antispam.md](antispam.md#the-dm)), DM today; anti-spam's timeouts don't. |

## Numbering

Each guild has a counter row (`case_counters`). Opening a case increments it and inserts the case in
one statement, so:

- concurrent cases get distinct, consecutive numbers: the counter row stays locked until the
  transaction that took a number ends, and the next one waits for it;
- a case that is rejected, or whose transaction rolls back, gives its number back: the next case takes
  it, so the numbers have no gaps.

A feature can open a case inside its own transaction (a temporary ban commits its case and its
scheduled unban together); the service never begins one.

## Counting recent cases

`CountRecent(ctx, q, guild, member, source, window)` counts a member's cases of one source
(one of `cases.Sources()`; any other is an error) that end within `window` before now: a case ends when it expires, or when it was
opened if it doesn't expire. A timeout counts for the window after it ends, not after it starts.
Undone cases count too. The window is at least a microsecond. Now is the database's `now()`: the
start of the transaction the count runs in (of the statement, outside one), the clock a case's
opening time is written with; expiry times are written by the acting module from its own clock, so a skew between the
two shifts a timeout's window by the skew.

Tests move cases in time with `casestest.Age` (`internal/cases/casestest`, test-only), which sets a
case's opening and expiry relative to the database's `now()`, the start of the transaction; inside
one transaction that is the instant `CountRecent` compares with.

## Searching cases

`Search(ctx, q, guild, filter)` is the dashboard's case list ([dashboard.md](dashboard.md#moderation)):
a guild's cases, newest first by number, at most `Limit` (101: a page of 100 and the case that tells
whether another follows), numbered below `Before` (the cursor; 0 for the newest). Every filter given
must match; within a set any value does:

| Filter | Matches |
|---|---|
| `Targets`, `Moderators` | Cases about any of these members, or by any of these moderators. |
| `Actions`, `Sources` | Any of these actions (`cases.Actions()`) or sources (`cases.Sources()`); another is an error. |
| `Active` | Timeouts whose expiry is still ahead of the database's `now()`, among the cases opened in the last 29 days (`ActiveWindow`: Discord ends a timeout within 28 days, plus a day for clock skew). The window assumes timeouts only; it goes if `Active` ever covers temporary bans. |
| `From`, `To` | Opened at or after `From`, before `To`. |
| `Text` | The reason contains it, case-insensitively (`%`, `_` and `\` are literal): 1 to 100 characters. A text without 3 letters or digits in a row (`ab`, `---`, `a b`: the trigram index has nothing to look up) needs `Targets` or both `From` and `To` at most 90 days apart, else `ErrTextShort`. |

`Filter.Check` refuses a filter before anything is read. A date range, and `Active`'s window, become
number bounds first, through the `(guild_id, created_at)` index: the numbers of the earliest case
opened at or after `From` (or in the window) and the latest opened before `To`. The range's times are
also checked on each case, so none opened outside it is returned; numbers follow opening times, but
two cases committed out of order can swap neighbours by milliseconds, and the bounds may then leave
out the one just past them. Then one index is walked in number order, the other filters checked on
each case: the members' if `Targets` is set, else the trigram index on the reason for a text that
isn't short, else the moderators', else the actions' (`Active` walks the timeouts), else the number
itself. Each member, moderator and action of a set is walked on its own, each walk stopping at a
page; the sets come from a request URL, which the dashboard's 16 KiB header limit bounds. A query
reads at most a page from its index, except where the filters it checks on each case skip most of
them (a source; a short text, within its member's cases or its 90 days; running timeouts, within the
window) and for a text through the trigram index, which reads every matching case when the planner
expects few (it walks the numbers instead when it expects a page soon; `db.Read` plans every
statement for its values, so a common word isn't read whole). Run it inside `db.Read`, whose
statement timeout bounds it. The plans are checked on 250,000 seeded cases by `TestScaleCaseSearch`
(`make test-scale`).

## Mod-log posts

Every new case is posted to the mod log channel (`shared.log_mod`) as an embed:

- title `Case <number>: <action>`, coloured by action (red for bans, orange for kicks and timeouts,
  yellow for warnings, green for lifting one, grey for notes);
- *Member* and *Moderator* (mention and ID); *Source* for anti-spam and audit-log cases; `via dashboard` in the footer of a dashboard case; *Expires* (date
  and relative time) when set; *Ended* instead of it once a temporary ban ended (`Permanent, case 47`); *Active: No* once undone; *DM* (`Pending`, `Sent`, `Failed`,
  `Off` or `Skipped`) for an action that DMs;
- *Reason* (Markdown escaped, `None` without one), and *Reason edited* with who and when after an
  edit;
- the time it was opened; for an audit case, the time of its entry.

The feature that opened the case posts it with `Post(ctx, caseID, post)`, where `post` is the feature's
own alert (or nothing). The case's embed goes first and the alert's embeds follow, in one message: the
case post is the alert, so each action shows once in the mod log, the case saying what was done and the
alert what was detected. The alert's embeds are stored on the case (`log_extra`), so a reason edit and
`/case` show them too.

`Post` reads the case again on the database pool, outside the caller's transaction, so posting before
the commit can't happen: a case that isn't committed (rolled back, or not yet visible) is not posted,
its alert goes out alone and a warning is logged. With the mod log off (`log_mod` unset) nothing is
posted and the case has no post. The post goes through the shared log queue
([logging.md](logging.md#posting)) and never shares a message with other posts. Once it is sent, its
channel, message and alert embeds are stored on the case.

Editing a reason edits the case's post in the channel it was posted to, even if the mod log has moved
since, keeping the alert's embeds. The edit is built from the case as it is when the edit is sent, so
the post always ends up showing the latest reason. A reason edited while the post is still queued is
caught when the post is sent: recording the post returns the case as it is then, and the post is edited
if it differs. That catch-up edit is sent even when the bot is shutting down, as long as the log queue's
shutdown budget lasts.

## Commands

All are guild commands that everyone in the server sees, each gated on a capability
([access.md](access.md#catalog)): `/case` and `/history` on `mod.cases.view` and `/reason` on
`mod.cases.edit` (Staff by default), `/warn` and `/note` on `mod.warn` (Moderators by default), the
member actions on `mod.timeout`, `mod.kick` and `mod.ban` ([commands.md](commands.md)). Anyone else
gets `Not allowed.` Answers are ephemeral: only the member who ran the command sees them, in their own
language; the DMs, the mod log and Discord's audit log use the server's ([translating.md](translating.md)).

The dashboard gives staff the same edit of a reason and the same actions about a person ([dashboard.md](dashboard.md#moderation)).
Both run one core per action (`Prepare…` and its `Run`, [commands.md](commands.md#moderation-actions)),
so the refusals below, the case, the DM and the post are the same on both.

| Command | Answer |
|---|---|
| `/case <number>` | The case's post as it stands in the mod log (the case embed, then the alert's embeds if any), or `Case <number>: not found.` |
| `/history <member>` | The member's cases, newest first, ten per page: title `History: <n> cases`, the member, then a line per case (`Case 42: warning`, the date, the reason up to 100 characters), and `Page <p> of <total>`. With more than one page, *Previous* and *Next* buttons turn the page (disabled at either end). |
| `/reason <case> <reason>` | Sets the case's reason, recording who and when, and edits its post: `Case 42: reason updated.`, or `Case 42: not found.` It doesn't resend or edit a warning's DM. |
| `/note <member> <text>` | Opens a note with the text as its reason and posts it: `Case 43: note.` The member is told nothing. |
| `/warn <member> <reason> [dm]` | Opens a warning, DMs the member unless `dm` is false, and posts the case with the DM's fate: `Case 44: warning, DM sent.` (or `DM failed.`, `DM off.`, `DM skipped.`; `DM sent, result not recorded.` when the DM's fate couldn't be stored). |
| `/timeout`, `/untimeout`, `/kick`, `/ban`, `/tempban`, `/softban`, `/unban` | Act on the member through Discord, then open the action's case and post it: `Case 45: kick, DM sent.` Details: [commands.md](commands.md#member-actions). |

Reasons (and a note's text) are trimmed of leading and trailing spaces and capped at 512 characters,
which Discord's client enforces too. One that is empty after trimming (`Reason: empty.`, `Note: empty.`)
or longer (`Reason: over 512 characters.`, `Note: over 512 characters.`) is refused and nothing is
written; `/reason` never clears a reason. The reasons of `/warn` and `/reason` can be [saved ones](commands.md#saved-reasons), a note's text can't. The cap keeps the escaped reason (escaping at most doubles it) within an embed field's 1024
characters, in the case post and the DM alike, and it is the most Discord keeps of an audit-log reason.

`/warn` refuses, before anything is written or sent: the moderator themselves (`Not for yourself.`),
bots (`Not for bots.`), the server owner (`Not for the server owner.`), users who aren't members of
the server (`Not a member.`) and members in the `mod.protected` scope (`No mod actions on this member.`; Staff
by default, changed with `access.manage`). The member actions
refuse the same targets and also apply the role hierarchy ([commands.md](commands.md#refusals)).
`/note` takes anyone, a user who has left included.

The warning DM is one embed: title `Warning · <server>`, the reason as the description and `Case
<number>` in the footer, the server's name and the reason Markdown-escaped. It mentions nobody.
`cases` builds and sends every DM to a member about an action (`DMEmbed`, `SendDM`), so all share the
layout: title `<action> · <server>` (the server's name escaped by `cases`), the caller's body (escaped
by the caller), the caller's fields, and a footer of `Case <number>` and the caller's footer text,
joined by ` · `. A warning's or timeout's DM goes out after the case is opened, so it carries
the number: the case is opened with its DM `pending` (or `off`), and the DM's fate is recorded on it
before the case is posted, so the post shows it from the start. A kick's, ban's, temporary ban's or softban's DM goes
out before the action, since afterwards the member shares no server with the bot; it has 5 s (2 s for the honeypot's), so that a slow one leaves the action its time, and carries no case
number, and the case is opened with the DM's fate already known.

A channel mention (`<#ID>`) in a reason works in the DM and in the case's embed; the rest is escaped.

Reasons in the history are shown on one line: runs of spaces and line breaks become one space before the
reason is cut to 100 characters.

The page buttons check `mod.cases.view` again on each press: the ephemeral page stays on the screen
of a member who has since lost it, and its buttons would otherwise keep working for them. A page past the last
(only a crafted ID, since cases are never removed) shows the last page.

## Member DMs

Every DM to a member about an action goes through `SendDM`, the bot's one DM sender, with a class
(`DMClass`): `DMAutomatic` (the zero value) for a feature acting on its own, such as anti-spam, and
`DMModerator` for a moderator's action (`/warn`, `/timeout`, `/kick`, `/ban`, `/tempban`, `/softban`, and the dashboard's). It is
rate limited:

- an automatic DM takes a token from the shared bucket: 10 tokens, one back every 5 s;
- a moderator's DM takes a token from its reserved bucket (5 tokens, one back every 5 s), then from
  the shared one. Automatic DMs never take from the reserve, so a raid can't use up the moderators'
  DMs;
- without a token nothing is sent and the DM is `skipped`;
- Discord's 40003 refusal (opening DMs too fast) is a `failed` DM, logged at warn, and starts a
  ten-minute cool-off, shared by both classes, in which every DM is `skipped`. **The moderator
  reserve doesn't bypass the cool-off**: its tokens wait until the cool-off ends. Another 40003
  restarts it. Both buckets come out of a cool-off empty and refill from its end, one token every
  5 s each, so DMs don't resume with a burst of 15.

A DM whose request has already ended (the interaction's deadline) is `failed` and spends no token.
Nothing is retried. The limits are internal constants, not settings. A restart refills the buckets
and ends a cool-off. A skipped DM is logged at debug with its class (`automatic`, `moderator`) and
why (`no_token`, `cool_off`).

## Cases and the audit log

Discord writes an audit log entry for every ban, unban, kick and timeout, the bot's own included.
The bot's own entries (executor: the bot) are skipped by `modlog` and by native cases, so an action
taken by a command, the dashboard or by anti-spam has one case and one mod-log post: the one its module opens. An unban the bot makes at the end of a
temporary ban opens a case too, with the source `expiry` and the bot as its moderator.

**Cases from Discord.** A ban, unban, kick or timeout done outside the bot, by a person or another bot, opens
a case by itself, with the source `audit`, the entry's ID, its reason, and its actor as the moderator
(`Unknown` when the entry names nobody). It sends no DM and is never an anti-spam strike.

| Audit entry | Case |
|---|---|
| Member ban add, ban remove, kick | `ban`, `unban`, `kick` |
| Member update setting a timeout end later than the entry | `timeout`, with that end; a changed end is a new case |
| Member update clearing the timeout | `untimeout` |

A timeout that runs out, and a ban of someone already banned, write no entry. Prunes and AutoMod's
timeouts have entries of their own and open no case.

- An entry has one case and one number, however often the bot sees it. Its event opens the case at once; the
  bot also reads the audit log at start, after missed events and every 15 minutes, for the entries whose
  event never came. What was done while the bot was down gets its cases at the next start, up to 7
  days back; if it was down longer, the mod log says `Actions in Discord before <date>: no cases.` A bot that ran but
  couldn't read the log for longer than that opens the older cases too. It
  reads at most 1,000 entries a minute, one kind after another, so those cases aren't numbered in the
  order of what happened.
- The post and the dashboard show the entry's time. The date filters go by when the case was opened.
- Of one moderator's cases of one action, the first 5 in a minute have a post each; the rest are one line at
  its end, `Ban: 240 cases, 101 to 340.` Editing the reason of a case without a post edits nothing.
- With native cases, `modlog` posts no bans, unbans, kicks and timeouts of its own; its
  [member history](logging.md#member-history) goes on.
- An unban by hand ends a temporary ban as *Lifted*, a new ban by hand after it as *Permanent*
  ([/tempban](commands.md)).
- `mod.native_cases` turns it off. What happens while it, or the module, is off has no case, then or later.

## Configuration

`shared.log_mod` is the channel for the posts, and `mod.native_cases` (*Cases from Discord*, on by default) opens cases for
what is done outside the bot ([configuration.md](configuration.md#moderation)); who may use the commands and who they can't target is the `access` group ([access.md](access.md)). The `mod` module is down while the shared or the
`mod` group is invalid; temporary bans, channel locks and lockdowns then don't end until the first start after it is fixed.

## Required permissions

In the mod log channel: View Channel, Send Messages and Embed Links, as for every log. Editing its own
posts needs nothing more. A DM to a member needs no permission. The member actions need Moderate
Members (`/timeout`, `/untimeout`), Kick Members (`/kick`) and Ban Members (`/ban`, `/tempban`,
`/softban`, `/unban`, and the end of a temporary ban), and the bot's highest role above the member's. Cases from Discord need View Audit
Log.

## Failure behaviour

- A failed case insert is the opening feature's error (anti-spam logs it and carries on with its alert).
- Without View Audit Log no such case is opened, and `/status` says `Cases from Discord: missing View Audit Log`. When
  the audit log can't be read three times in a row, it says `Cases from Discord: audit log not read`; the bot keeps
  trying, after 1 minute, 2, 4, up to 15, at once when the permission is back, and goes on where it was.
- A post or edit that fails is logged at error level by the log queue and counted in its `/status` row;
  it is not retried. A post that never went out leaves the case without a post, so later reason edits
  edit nothing.
- A post whose message can't be recorded on the case is logged at error level; the post stays, and
  later reason edits don't reach it.
- An edit of a post deleted by hand gets Discord's *Unknown Message*: the case forgets its post (channel,
  message and alert embeds), a warning is logged, and it doesn't count as a failure in `/status`.
  Later reason edits edit nothing.
- A case whose post was queued but never sent (dropped from a full queue, or left at shutdown) has no
  post.
- If `Post` can't read the case, it logs an error and posts the alert alone; the case has no post.
- `/case`, `/history`, `/reason` and `/note` answer within Discord's three seconds with no deferral:
  `/case` reads the case once, `/history` counts the member's cases and then reads one page, `/reason`
  writes once and queues the edit, `/note` writes once and reads the case to post it. `/warn` defers
  (ephemerally) once its checks pass, since the DM is two Discord calls, and then edits its answer in.
  A failed read or write, or a member (the caller, or `/warn`'s target) the cache can't resolve, gets
  the bot's generic error reply.
- A warning DM that fails, for any reason, is recorded as `failed` and the warning stands. Closed DMs
  and no shared server are logged at info level, other failures at warn. A 40003 also starts the DM
  cool-off ([Member DMs](#member-dms)).
- A DM the rate limit holds back is recorded as `skipped`; the action stands.
- Recording the DM's fate, posting the case and the answer each have a 5 s deadline of their own that
  starts after the DM, so a slow one costs the case neither. If the fate can't be recorded, an error is logged, the case stays
  `pending` (its post shows *DM: Pending*) and the answer says the result wasn't recorded.
- A bot stopped or crashed while sending leaves the case `pending` in `/case` and, if it was posted,
  in its post: whether the member got the DM is unknown.
- A warning whose case can't be opened after the deferral gets the generic error reply, as an edit of
  the deferred answer; no DM is sent.
- The member actions' failures (an action Discord refuses, a case that can't be opened after the
  action): [commands.md](commands.md#failure-behaviour).
- `/reason` on a case whose post was deleted by hand still sets the reason; the edit finds the post
  gone and the case forgets it (as above).

## Shadow mode

Cases record actions that happened, so shadow mode never opens one: anti-spam in shadow mode opens no
case, and its alert goes out on its own (as does the alert of an action that failed). The commands
ignore it: a warning, note, timeout, kick or ban given with the commands is carried out and recorded as usual.

## In the code

- **One case per action.** The module that takes an action opens its case and posts it after its transaction commits.
  The case post is the alert too, so there is one message per action.
- **Actions from Discord** (`internal/mod/native.go`, [ADR 0025](adr/0025-moderation-tools.md) §9) come by their event
  and by the job `native`, which reads the audit log from the cursors in `mod_audit_cursors`. A page's cases and its
  cursor are one transaction. `cases.CreateAudit` numbers an entry once: one already recorded takes no number. When two
  transactions meet at the same entry, the second gets `ErrRecordedMeanwhile`. A handler is done then; the job
  records its page again.
- **Lock order.** A transaction that opens a case and touches `scheduled_actions` takes the case's number first.
- **One poster.** `main` hands `modlog` the `core.NativeCases` of `mod`. While it is `Active`, `mod` posts these actions
  and `modlog` doesn't.
