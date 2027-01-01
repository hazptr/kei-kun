# Commands

Every slash command the bot registers, as guild commands, and its message commands (*Purge to here*,
*Add emoji*, *Report to staff* and *Quote*, under right-click → Apps). Discord's
picker shows a command only to members who may use it, as far as a Discord permission can say so
([access.md](access.md#discords-command-permissions)). Server admins can widen or narrow that under Server Settings →
Integrations; widening grants nothing, the bot still checks the capability. A command that can do nothing with the settings
in force [isn't there](#commands-that-are-off).

Each is gated on a capability ([access.md](access.md)), checked before it runs, or is public:
`/issue search`, `/ext`, `/tag`, `/tags info`, `/tags list`, `/rank`, `/leaderboard`, `/emojis`, `/report`, *Report to staff*, `/quotes` and *Quote* answer everyone. A member
without the capability gets `Not allowed.`, or `Missing: <permission>.` when they hold it but lack
its required Discord permission (`Missing: Ban Members.`). Answers are ephemeral: only the member
who ran the command sees them, except `/tag` and an answer
set to be public or posted with [*Post here*](#post-here).

| Command | What it does | Capability | Docs |
|---|---|---|---|
| `/case <number>` | Shows one case. | `mod.cases.view` | [cases.md](cases.md#commands) |
| `/history <member>` | Lists a member's cases, ten per page. | `mod.cases.view` | [cases.md](cases.md#commands) |
| `/reason <case> <reason>` | Sets a case's reason and edits its post. | `mod.cases.edit` | [cases.md](cases.md#commands) |
| `/note <member> <text>` | Records a note about a member. | `mod.warn` | [cases.md](cases.md#commands) |
| `/warn <member> <reason> [dm]` | Warns a member and DMs them. | `mod.warn` | [cases.md](cases.md#commands) |
| `/timeout <member> <duration> [reason] [dm]` | Times a member out. | `mod.timeout` | [below](#member-actions) |
| `/untimeout <member> [reason]` | Removes a member's timeout. | `mod.timeout` | [below](#member-actions) |
| `/kick <member> [reason] [dm]` | Kicks a member. | `mod.kick` | [below](#member-actions) |
| `/ban <user> [reason] [delete_messages] [dm]` | Bans a user, member or not. | `mod.ban` | [below](#member-actions) |
| `/tempban <user> <duration> [reason] [delete_messages] [dm]` | Bans a user for a time, or moves the end. | `mod.ban` | [below](#temporary-bans) |
| `/softban <member> [reason] [delete_messages] [dm]` | Bans and unbans a member, deleting their messages. | `mod.ban` | [below](#member-actions) |
| `/unban <user> [reason]` | Lifts a user's ban. | `mod.ban` | [below](#member-actions) |
| `/purge [count] [member] [only] [contains] [before] [after]` | Deletes messages of this channel. | `mod.purge` | [channels.md](channels.md#purge) |
| *Purge to here* (message) | Deletes a message and everything after it. | `mod.purge` | [channels.md](channels.md#purge) |
| `/slowmode <delay> [channel]` | Sets a channel's slowmode. | `mod.channels` | [channels.md](channels.md#slowmode) |
| `/lock [duration] [reason] [channel]` | Locks a channel: only staff can write. | `mod.channels` | [channels.md](channels.md#locks) |
| `/unlock [channel]` | Unlocks a channel the bot locked. | `mod.channels` | [channels.md](channels.md#locks) |
| `/lockdown start [duration] [reason]` | Locks all open channels, after a preview. | `mod.lockdown` | [channels.md](channels.md#lockdown) |
| `/lockdown end` | Unlocks the channels the lockdown locked. | `mod.lockdown` | [channels.md](channels.md#lockdown) |
| `/status` | Uptime, gateway latency and each module's health, in the member's Discord language. | `status.view` | [operations.md](operations.md#status) |
| `/issue search <query> [repo] [state]` | Searches the GitHub index's issues and pull requests. | public | [github.md](github.md#search) |
| `/issue new [form] [extension]` | Files a GitHub issue (autocomplete). | public | [filing.md](filing.md#filing-an-issue) |
| `/issue mine` | Lists the member's last ten issues. | public | [filing.md](filing.md#drafts) |
| `/ext <name>` | Looks up an extension in the stored extension repositories; its *Recent changes* button lists what changed lately. | public | [extensions.md](extensions.md#ext) |
| `/tag <name>` | Posts a tag in the channel (ephemerally when the member can't post there or the channel is cooling down). | public | [tags.md](tags.md#using-a-tag) |
| `/tags create\|edit\|delete\|alias\|export` | Manages tags. | `tags.manage` | [tags.md](tags.md#managing-tags) |
| `/tags info\|list` | Shows a tag, lists tags. | public | [tags.md](tags.md#managing-tags) |
| `/update new [extension] [extension2] [extension3]` | Opens the form of a status update and shows its draft privately, with *Post*, *Edit* and *Discard* (autocomplete). | `updates.manage` | [updates.md](updates.md#update) |
| `/update edit <update> [extension] [extension2] [extension3]` | Opens the form of an update that is up or a draft, with the extensions given added; its post follows (autocomplete). | `updates.manage` | [updates.md](updates.md#update) |
| `/update end <update>` | Ends an update and deletes its post, after an End button (autocomplete). | `updates.manage` | [updates.md](updates.md#update) |
| `/rank [member]` | Shows a member's level, rank and XP; its *Style* button changes the look of one's own card. | public | [levels.md](levels.md#rank) |
| `/leaderboard` | Lists the members by XP, in all or this week, ten per page with page buttons. | public | [levels.md](levels.md#leaderboard) |
| `/xp set\|add\|remove <member> <amount> <reason>` | Changes a member's XP. | `levels.xp` | [levels.md](levels.md#xp) |
| `/emoji add <emoji> [name]` | Adds up to 10 custom emoji, or one emoji link (Discord, 7TV, BTTV), to the server. | `emoji.add` | [emoji.md](emoji.md#adding) |
| `/emoji upload <file> <name>` | Adds an image file (≤ 256 KiB) as an emoji. | `emoji.add` | [emoji.md](emoji.md#adding) |
| `/emoji 7tv <emote> [name]` | Searches 7TV (autocomplete) and previews an emote with an Add button. | `emoji.add` | [emoji.md](emoji.md#adding) |
| *Add emoji* (message) | Adds custom emoji of the message: one, or up to 10 picked. | `emoji.add` | [emoji.md](emoji.md#adding) |
| `/emoji-manage rename <emoji> <name>` | Renames one of the server's emoji (autocomplete). | `emoji.manage` | [emoji.md](emoji.md#managing) |
| `/emoji-manage delete <emoji>` | Deletes one of the server's emoji after a Delete button. | `emoji.manage` | [emoji.md](emoji.md#managing) |
| `/suggest-emoji [emoji] [file] [name]` | Suggests an emoji to staff: a custom emoji, an emoji link or an image file. | public | [emoji.md](emoji.md#suggestions) |
| `/emojis` | Lists the server's 15 most used emoji. | public | [emoji.md](emoji.md#most-used) |
| `/report <member> <reason>` | Reports a member to staff. | public | [reports.md](reports.md#reporting) |
| *Report to staff* (message) | Reports a message to staff, with a copy of it. | public | [reports.md](reports.md#reporting) |
| *Quote* (message) | Posts a message as a picture, in its channel. | public | [quotes.md](quotes.md#quoting) |
| `/quotes` | Whether others can quote you, with the button to change it. | public | [quotes.md](quotes.md#refusing) |

## Commands that are off

While a setting leaves a command nothing to do, Discord doesn't list it. It comes back within about 10 seconds of the
setting's change, without a restart. A member whose list is old gets the answer in the last column.

| Command | Isn't listed while | Answer |
|---|---|---|
| `/suggest-emoji` | `emoji` `vote_channel` is unset | `Off.` |
| `/emoji 7tv` | `emoji` `seventv` is off | `Off.` |
| `/report`, *Report to staff* | `reports` `channel` is unset | `Not sent. Try later.` |
| `/update` | `updates` `channel` is unset | `/update new`: `No channel set.` The others work |
| `/ext` | `extensions` `repositories` is empty | `Not found.` |
| `/issue search` | `github` `search` is off, `repositories` is empty, or there is no GitHub token | `Off.` |
| `/issue new` | `filing` `mode` is off, or `forms` is empty | `Nobody can send reports right now. Try again later.` or `This kind of report isn't available any more. Please ask the staff.` |
| `/issue mine` | `filing` `forms` is empty | the member's last ten |

Without any of its subcommands `/issue` is gone too. Discord forgets what was set for a removed command under Server
Settings → Integrations. A failure that passes, a deleted channel or a permission the bot lacks
leaves a command listed. The commands of a module that is Off or in Shadow aren't registered
([ADR 0020](adr/0020-module-modes.md)).

## Post here

A private answer that others may see has the button *Post here* ([ADR 0033](adr/0033-post-here.md), package
`internal/posthere`): the bot posts the answer as it was shown, under `Asked by <name>`, pinging nobody. A posted
leaderboard keeps its page buttons and menu.

| Command | Setting | The button |
|---|---|---|
| `/rank` | `levels` `rank_answers` | on the card, the one from a leaderboard's *Member* menu too |
| `/leaderboard` | `levels` `leaderboard_answers` | posts the page shown |
| `/issue search` | `github` `search_answers` | on an item or a list |
| `/ext` | `extlookup` `answers` | on an extension or a list |
| `/tags info` | always private | not for a tag with allowed roles |
| `/tags list` | always private | posts the tags everyone may use, whoever presses |
| `/emojis` | always private | on a list |
| `/tag` | posted when it can be | when it couldn't be posted; not for a tag with allowed roles |

- **The setting**, *Answers*: `private` (default) or `public`, used from the next command on. A public answer is posted at
  once, without the button. Where that isn't possible, the answer comes privately with the button.
- **Who and where**: only the member who asked may press, anyone else gets `Not allowed.` They and the bot must be able to
  write in the channel at that moment, in a locked thread too, the bot with embeds and files when the answer has some;
  otherwise `Can't post here.`
- **A tag** limited to roles since its answer was shown gets `Not allowed.`, a deleted one `Expired.`
- **Cooldown**: one post per 3 seconds in a channel and one per 15 seconds by a member, public answers and presses of
  all commands together; a thread is its own channel. A press before that gets `Too soon. Try again <time>.` `/tag`'s
  button is also under the tags' own cooldown.
- **After the press** the button reads *Posted* and is off. A refused or failed press leaves it usable. Once Discord no longer
  gives out the answer's image, a press gets `Expired.` and the button is off.
- **Restarts and storage**: nothing of an answer is stored. Discord sends the message with the press, so the button works
  after a restart, for as long as Discord shows the message. Once the feature is off, it answers `Expired.`

Refusals, empty answers, errors, moderation and staff answers never have the button.

## Member actions

Package `internal/mod`. Each acts on the member through Discord, then opens the action's
[case](cases.md) (source `bot`, the moderator the member who ran the command) and posts it to the mod
log.

| Command | Discord call | Case | DM |
|---|---|---|---|
| `/timeout <member> <duration>` | timeout ending `duration` from now: 1s to 27d23h59m (a minute under Discord's 28 days, `duration.MaxTimeout`) | `timeout`, expiring then | after the action, with the case number and an *Ends* field |
| `/untimeout <member>` | timeout cleared | `untimeout` | none |
| `/kick <member>` | kick | `kick` | before the action |
| `/ban <user>` | ban, deleting `delete_messages` of their messages: 0 to 1w, default 0 | `ban` | before the action; none (`off`) for a user who isn't a member |
| `/tempban <user> <duration>` | ban, as `/ban`; lifted `duration` later: 1m to 365d ([below](#temporary-bans)) | `tempban`, expiring then | before the action, with an *Ends* field; none for a user who isn't a member |
| `/softban <member>` | ban deleting `delete_messages` of their messages (1s to 1w, default 1d), then the ban lifted | `softban`; `ban` if the lift fails | before the action |
| `/unban <user>` | ban lifted | `unban` | none |

Durations use the bot's duration text: `90s`, `10m`, `1h30m`, `1d`, `1w`; ranges are shown in the
same text, in the option descriptions and the refusals alike. `delete_messages` is whole seconds,
since Discord deletes whole seconds of history.

**Reason.** Optional, trimmed, at most 512 characters; one that is blank after trimming is none. It is
the case's reason and the DM's text, and it goes to Discord's audit log as `By <moderator>: <reason>`
(`By <moderator>` without one), cut to the 512 characters Discord keeps; the case keeps it whole.
The [saved reasons](#saved-reasons) are suggested there.

**DM.** `dm` is on unless set to false. The DM has the layout of every DM about a case
([cases.md](cases.md#commands)): title `<action> · <server>`, the reason as its text, and `Case
<number>` in the footer when the case exists. A kick, ban or softban DMs first, since afterwards the
member shares no server with the bot, so its DM has no case number; a timeout DMs after its case is
opened, so it has. A user who isn't a member shares no server with the bot, so `/ban` sends them
none and records it `off`. The case records the DM's fate (`sent`, `failed`, `off`, `skipped`): a timeout's case is opened
with its DM `pending` and updated before it is posted; a kick's, ban's or softban's is opened with the
fate already known.

**Answer.** The case and the DM's fate: `Case 45: timeout, DM sent.` (`DM failed.`, `DM off.`, `DM skipped.`),
`Case 46: unban.` for an action without a DM, `Case 47: ban, unban failed, DM sent.` for a softban
whose ban couldn't be lifted (`unban not confirmed` when Discord gave the lift no clear answer), and `…, result not recorded.` when a timeout DM's fate couldn't be
stored.

A channel mention in the reason stays one in the DM and the case; other markup shows as typed.

**Audit log.** The bot is the executor of the audit log entry each action makes. `modlog` and native cases
skip entries by the bot, so each action has one case and one mod-log post
([cases.md](cases.md#cases-and-the-audit-log)).

### Refusals

Checked before anything is deferred, sent or written, in this order (after the capability), by the
action's `Prepare` ([below](#moderation-actions)), which the dashboard's
actions run too:

| Target | Answer |
|---|---|
| The moderator themselves | `Not for yourself.` |
| A bot or system user | `Not for bots.` |
| The server owner | `Not for the server owner.` |
| A user who isn't a member (all but `/ban`, `/tempban` and `/unban`) | `Not a member.` |
| A member in the `mod.protected` scope (Staff by default) | `No mod actions on this member.` |
| A member whose highest role is at or above the bot's | `Role not below the bot's.` |
| A member whose highest role is at or above the moderator's (not checked for the server owner) | `Role not below yours.` |

A target the member cache can't resolve for the scope is an error (the bot's generic error
reply), never acted on. `/ban` or `/tempban` of a user who isn't a member checks only the first three. `/unban` checks none: its user isn't
a member. Then the options: a reason over 512 characters (`Reason: over 512 characters.`) or with a NUL
(`Invalid character.`), a
duration that isn't one (`Duration: invalid.`) or out of range (`Duration: 1s to 27d23h59m.`, `Duration: 1m to 365d.` for a temporary ban), a
`delete_messages` that isn't a duration (`Delete messages: invalid.`), out of range (`Delete
messages: 0 to 1w.`, `Delete messages: 1s to 1w.` for a softban) or not whole seconds (`Delete
messages: whole seconds.`), and for `/untimeout` a member who isn't timed out (`Not timed out.`).
Last, the bot's own permission for the command, from its cached roles (Administrator grants all):
`Bot lacks Moderate Members.`, `Bot lacks Kick Members.`, `Bot lacks Ban Members.`

`/ban`, `/tempban`, `/softban` and `/unban` then defer and look the user's ban up. If Discord can't say, the
answer is `Discord unavailable. Nothing done.` Two of them on one user run one after the other.

| Command | Not banned | Temporarily banned | Banned otherwise |
|---|---|---|---|
| `/ban` | bans | makes it permanent | `Already banned.` |
| `/tempban` | bans | moves the end | `Already banned.` |
| `/softban` | bans and unbans | `Already banned.` | `Already banned.` |
| `/unban` | `Not banned.` | lifts it | lifts it |

"Temporarily banned" is a ban `/tempban` placed, whose end is still to come.

The role hierarchy is read from the gateway cache (role positions, the bot's own member). Discord
orders roles by position, and roles at the same position by ID, the older (lower) ID above; a member
without roles is below every role. A role or the bot's member missing from the cache gives the bot's
generic error reply, and nothing is done.

### Saved commands

`!name @member` in a message warns, times out or kicks the member with a reason, and a length for a timeout, saved under that
name ([ADR 0035](adr/0035-saved-commands.md)). Saved in Moderation › *Settings*, *Saved commands*
([configuration.md](configuration.md#moderation)); the prefixes are those of [tags](tags.md#settings).

| Command | Who may use it | Whom it is for | The caller's highest role |
|---|---|---|---|
| Warn | its roles, and who may use `/warn` | a mention, an ID or the message replied to | not compared, as in `/warn` |
| Timeout | its roles, and who may use `/timeout` | the same | not compared: a role that may use one is often below cosmetic roles |
| Kick | its roles, and who may use `/kick` | a mention or an ID, never a reply | must be above the member's, as in `/kick` |

- **Who may use one** depends on what it does: `mod.warn` doesn't open a saved kick. For anyone else the message is an ordinary
  one: no answer.
- **Whom it is for**: the first word after the name. Without any text, as a reply: the author of the message replied to, but not
  to kick, which is too easily the wrong member. Mentions further on are only text; two members in a row are refused.
- **What it does**: what the slash command does with that length and reason, the DM included, the moderator the one who wrote the
  message. Anti-spam comes first, and nothing further on answers the message (no tag, no auto response).
- **Who is refused**: as [above](#refusals), but for the caller's highest role. A member who may use the same saved command is
  refused too.
- **Not twice**: a member with a warning (a kick) opened in the last minute, by whomever and wherever, gets no other from a saved
  command. So two staff at once make one case, also under two names. A second one that is meant is a `/warn`.
- **Never shorter**: a member timed out until then or later (less a minute) stays as they are.

The answer replies to the message, in the server's language; the message stays.

| Case | Answer |
|---|---|
| Warned | `@member Warned.`, the reason below; pings the member |
| Timed out | `@member Timed out until <time>.`, the reason below; pings the member |
| Kicked | `Kicked: <name>.`, the reason below; pings nobody |
| Timed out or kicked, but no case | `Case not opened.` after it |
| Warning not recorded | `Case not opened.`: nothing was done, no DM sent |
| Not again | `Already warned <time>.`, `Already timed out until <time>.`, `Already kicked <time>.` |
| No member, text that doesn't start with one, or a kick as a reply | `No member given.` |
| Two members | `One member only.` |
| The message is over a minute old (the bot was disconnected) | `Message too old. Nothing done.` |
| Refused or failed | as for the slash command: `Not a member.`, `Role not below yours.`, `Role not below the bot's.`, `No answer from Discord. Check before trying again.` |
| Discord couldn't be read | `Discord unavailable. Nothing done.` |
| The member's cases couldn't be read | `Database unavailable. Nothing done.` |

Nothing in the reason pings.

- **The queue**: 2 workers, 100 calls, one member's one after the other. A call that finds the
  queue full or waits over a minute isn't done, and the channel gets `Not done, too busy: <name> for @member.`; the queue
  *Saved commands* counts it in health. None is tried twice. After several kicks in a row without a
  clear answer from Discord, kicks pause; warnings and timeouts of other members go on.
- **Where the bot can't write** the command is still carried out, without an answer; the mod log has it.
- **Moderation Off**: nothing happens, and a tag of that name [doesn't answer](tags.md#using-a-tag).
- **Health** of Moderation is Degraded while there are saved commands and no prefix: `Prefixes: not set`, or `Prefixes: not
  readable`.

### Saved reasons

At most 25 reasons to pick by name ([ADR 0035](adr/0035-saved-commands.md)), saved in Moderation › *Settings*, *Saved reasons*
([configuration.md](configuration.md#moderation)).

- **Where**: suggested at the `reason` of `/warn`, `/timeout`, `/untimeout`, `/kick`, `/ban`, `/tempban`, `/softban`, `/unban` and
  `/reason`, to who may run the command; in the dashboard, a button in [the dialogs](dashboard.md#moderation).
- **Finding one**: type part of its name or text. Names that start with it come first, else they stay in the list's order.
  Each shows as `<name>: <reason>`, cut at 100 characters.
- **Pick it as it is, or type your own reason.** The case and the DM get the saved text in full, the audit log as much as fits. Anything typed is a reason
  as it stands, a saved name too: `/warn` with the reason `spam` warns for "spam". `/reason` corrects a case.
- **Changed since**: one renamed or removed before the command was sent answers `Saved reason not found.`, and nothing is done.
  A later change alters no case.
- **What the client sends** for a picked one is `saved:<name>`, read by these commands only. `saved: see the log`, with a space, is an
  ordinary reason.
- **One language**: sent as written. For another language, save another.

### Temporary bans

`/tempban` bans like `/ban` and lifts the ban after the duration, counted from the command: `Case 45: temporary ban,
DM sent.`

- **Changing it**: `/tempban` again moves the end (`Case 46: temporary ban, end changed.`), counted
  from now; `/ban` makes it permanent (`Case 47: ban, was temporary.`), whatever its `delete_messages`
  says. Both only change what the bot does at the end: no DM, nothing deleted, and the reason
  Discord shows for the ban stays the first one.
- **At the end** the bot unbans, opens an `unban` case (source Expiry, reason `Temporary ban ended: case
  45`) and shows on the first case how it ended. No DM.
- **Unbanned by hand**, with `/unban` or in Discord: the case says *Lifted*, and nothing happens at the end.
- **Banned again since** (unbanned and banned in Discord, or banned by anti-spam): the ban is
  permanent, and the mod log says so (`Temporary ban now permanent.`).
- **The reason in Discord** starts with `Tempban <number>`. That is how the bot knows the ban as its
  own; the number isn't the case's.
- **Banning someone in Discord who is temporarily banned does nothing**: Discord keeps the first ban
  and tells nobody. The ban still ends. To make it permanent, use `/ban`.
- **The bot was down, or `mod` was Off or [its settings invalid](cases.md#configuration)**, when a ban was due: it
  ends at the next start with `mod` running.

When something stops a `/tempban` halfway:

- Discord doesn't answer: `No answer from Discord. Checking.` The bot looks at the ban within a minute and opens
  the case if it is there.
  Until then every ban command for this user answers `Checking an earlier ban. Try again in a minute.`
- The case can't be opened: `Case not opened: temporary ban done.` The same look opens it. The ban ends
  on time either way.
- Someone else's ban came first: `Already banned.`, with `DM sent.` if it was. That ban stays.

An unban that fails is tried again after 1, 2, 4 … 60 minutes, without end. From the third failure
in a row `/status` shows *Moderation* as Degraded (`1 temporary ban couldn't be ended`), and the mod log gets one post with the
reason.

### Failure behaviour

- Each command defers (ephemerally) once its checks pass and edits its answer in.
- **Discord refuses the action** (permissions, hierarchy, a member gone, a user not banned): no case
  and no post; the answer names it: `Kick failed: missing permissions.`, `Timeout removal failed: not
  a member.`, `Unban failed: not banned.`, `Ban failed: unknown user.`, or `Ban failed.` otherwise.
  Logged at warn. A kick's, ban's or softban's DM was already sent then, and the answer adds `DM
  already sent.`
- **Discord gives no clear answer** (a timeout, a lost connection, a server error): the action may have
  happened. The bot waits 2 seconds, then reads the member or their ban once: is the action there (the ban with
  the bot's reason or its end, the timeout with its end or without one, the member gone), it goes on as if answered,
  with case, post and a softban's lift. A member who left, or a timeout or ban that ended, in that moment counts too. Else, or when that isn't answered either (logged at error), no case, no post; the answer is `No answer from Discord. Check before trying again.`, with
  `DM already sent.` if it was. A `/softban` whose ban got none may leave the member banned, as nothing
  is lifted: `No answer from Discord. Check for a ban before trying again.` Logged at warn.
- **The softban's lift fails**: the member stays banned; the case is a `ban`, the lift's failure is
  logged at error. A lift without a clear answer is read back the same way; if it isn't found done, the case is a
  `ban` too, and the answer says `unban not confirmed`.
- **The case can't be opened** after the action: the action stands, nothing is posted, a timeout's DM
  (which needs the case number) isn't sent; the answer is `Case not opened: kick done.`, and an error
  is logged.
- Each step after the Discord action has a 5 s deadline of its own, apart from the interaction's,
  which a rate-limited call may have spent, and from the steps before it: a softban's lift, opening the case, a timeout's DM and
  recording its fate, the post and the answer (a failure's answer too).
- A DM that fails is recorded as `failed`; the action stands. A timeout DM whose fate can't be stored
  leaves the case `pending`, as for `/warn` ([cases.md](cases.md#failure-behaviour)).

### Required permissions

Moderate Members (`/timeout`, `/untimeout`), Kick Members (`/kick`), Ban Members (`/ban`, `/tempban`,
`/softban`, `/unban`, and the end of a temporary ban), View Audit Log (cases for what is done outside the bot, and noticing a temporary ban changed in Discord;
without it that shows only at the ban's end), and the bot's highest role above every role it acts on ([setup.md](setup.md#role-order)).
They are part of the bot's required set, which the `kei-kun invite` link grants on first invite and the `permissions` row of
`/status` checks ([setup.md](setup.md#permissions)).

## In the code

### Moderation actions

Every action of `mod` has one path, shared by its command and its dashboard route
([ADR 0025](adr/0025-moderation-tools.md) §1):

- **`Prepare…`** makes every check but the capability, in the order of [Refusals](#refusals), and changes nothing. It
  answers a `Prepared`, or the refusal the moderator reads.
- **`Prepared.Run`** carries it out: Discord's call, the DM, the case, its post. It answers an `Outcome`, or a refusal only
  Discord or the database can give. `Outcome.Unanswered` means the action may have happened; it is never told
  as a failure.
- **`Actor`** is who acts and **`Target`** who is acted on, never from the member cache. For an action about a person both are
  read for this action. For a channel, a lockdown or a reason the dashboard takes the session's member, read at most 30 s
  before.

| | Command (`actions.go`) | Dashboard (`sectionactions.go`) |
|---|---|---|
| Capability | the host's gate | the dashboard's gate; for an action about a person again, on the member as read from Discord |
| Refusal | the private answer | `409` `refused` |
| Outcome | `Outcome.Answer()` | `ActionResult`, or `502` |
| Discord can't be read | `Discord unavailable. Nothing done.` | `503` `discord_unavailable` |
| Sent twice | – | done once (`once.go`), for actions about a person |

**To add one**, write its `Prepare…` with the signature `prepareFunc`. The command is `runAction` with it. One without a
target, or whose `Prepare…` reads Discord, defers itself and then calls `runDeferred`. The route is
`actOnce` with it: its path and types go in `api.go`, its name in `memberActions`, its capability in `memberCap`. On the web
it is an entry in `web/src/sections/mod/actions.tsx`. `TestSameOnBothSurfaces` gets a row. No permission or hierarchy
check goes in a command handler or a route.

**About a channel**, the target is a `place` (`place.go`): the channel, and the one whose overwrites count, which for a
thread is its parent. `placeRefusal` holds every permission check, the moderator's and the bot's. `begin` and `finish` keep
the action's row in the history. A purge has two steps: `preparePurge` picks the messages, `prepareDelete` checks
again and deletes those and no others. The route is `actInChannel`. On the
web it is an entry in `actions` in `web/src/sections/mod/channels.tsx`, and its name goes in `channelActionLabels`
(`channels-model.ts`), for the filter and the label in *History*.

### Temporary bans in the code

[ADR 0025](adr/0025-moderation-tools.md) §2 and §3. A row in `scheduled_actions` is `pending` until it ends as `done` or
`cancelled`. A user has at most one pending row, so an old one never lifts a later ban.

- **The ban lock** (`banlock.go`) is one mutex per user, held from the read of the ban to the last record of the change.
  Everything in `mod` that bans or unbans runs inside `withBan`, or under `tryLock` in the loop.
- **The row comes first.** It is committed before the DM and the ban, so whatever stops the bot, something looks at
  the ban later. `settle` reads the ban and brings the row in line, for the commands and the loop alike.
- **The marker.** The ban's reason starts with `Tempban <row id>`, never translated. Only a ban with the pending row's
  marker, and no later `ban` or `softban` case by the bot, is ever lifted.
- **`started_at`** is written before the unban, and cleared when Discord refuses it. So a ban found gone was lifted by
  the bot if it is set, by someone else if not.
- **`wake_at`** is when the loop looks next. After a look it is written only if nobody changed it meanwhile, so a wake-up
  during a look isn't lost.
- **The loop** is the job `unban`: one goroutine, the oldest due row first. It pauses while Discord's global rate
  limit lasts.

`TestStops` stops the bot between every two steps. A new step gets a point there.
