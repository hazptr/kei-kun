# 0035. Saved commands and saved reasons

- Status: Accepted
- Date: 2026-12-24
- Deciders: the maintainer

## Context

[ADR 0034](0034-saved-timeouts.md) lets `!name @member` give a saved timeout. Staff want the same for warnings and kicks, and
reasons they don't type each time, in the slash commands and the dashboard's dialogs.

- A warning isn't seen on the member as a timeout is, so ADR 0034 §4 (compare the running timeout) can't stop a second one. A
  kick can't be taken back.
- Discord's suggestions hold 25 choices, each with a name and a value of at most 100 characters. A reason has up to 512.
- `settings.Opts.Cap` names one capability per setting.

What isn't named here stays as in ADR 0034: names and prefixes, the step, the queue, silence for who may not use one, a tag of
the same name, Moderation Off.

## Options

| | Options | Chosen |
|---|---|---|
| **A.** The list | 1. `saved_timeouts` with a new field. 2. a new key, `saved_commands`, and a migration | 2: an older version drops a field it doesn't know: it would run a saved kick as a timeout, or go down over its missing length |
| **B.** Who may edit it | 1. the capability of each item changed: the settings API would compare lists item by item. 2. all three for the list | 2: by default only the owner and Administrators edit it, and they hold all three |
| **C.** Kicks by picked roles | 1. none: then a saved kick is only a shorter `/kick`. 2. as for timeouts. 3. with stricter rules | 3 |
| **D.** A suggestion's value | 1. the reason, cut at 100. 2. the name alone: typing "spam" would send the saved text. 3. a marked name, `saved:<name>` | 3 |

## Decision

### 1. Saved commands

`mod.saved_commands`, at most 25 records:

| Field | Label | Rule |
|---|---|---|
| `name` | Name | as now; unique in the list, whatever the command |
| `command` | Command | Warn, Timeout or Kick |
| `duration` | Length | 1m to 27d23h59m; shown and checked only for Timeout |
| `roles` | Roles | as now |
| `reason` | Reason | up to 512 characters, one line; required for Warn, as in `/warn` |

A stored length stays with a Warn or Kick, unused: `Opts.When` hides it in the form, and `Validate` asks `command` before it checks
the length. A length that doesn't read as one is refused whatever the command.

### 2. Access

| Command | Used by its roles and by who holds | Core | Caller's rank |
|---|---|---|---|
| Warn | `mod.warn` | `PrepareWarn` | not compared, as in `/warn` |
| Timeout | `mod.timeout` | `PrepareTimeout` | not compared (ADR 0034 §2) |
| Kick | `mod.kick` | `PrepareKick` | **compared**, as in `/kick` |

- **The capability is the item's own command's**: `mod.warn` doesn't open a saved kick.
- **Never a target**: as now for all three, a member who may use this saved command included. The bot's rank counts for Timeout
  and Kick; a warning does nothing on Discord.
- **Add, change, remove, reset, restore**: `settings.mod`, `settings.protected` and all of `mod.warn`, `mod.timeout` and
  `mod.kick`, the last two with their Discord permission. So nobody hands out what they couldn't do, nor turns a saved warning
  into a kick. `Opts.Cap` becomes `Opts.Caps`; the refusal names the first one missing.

### 3. A kick is named, never replied

A picked role may kick members it couldn't kick in Discord, which is the point, so a kick is kept from the wrong member:

- **The member is in the message**, a mention or an ID. `!name` alone as a reply is refused (`No member given.`), for moderators
  too: a reply goes to whoever wrote that message, easily not the one meant.
- **The caller's highest role must be above the member's.** A timeout given too high up ends by itself, a kick doesn't. A
  member with a cosmetic role above the caller's is left to a moderator: `Role not below yours.`

### 4. Not twice

- **Warn and Kick**: if the member has a case of the same action opened in the last minute, from any source, nothing is done:
  `Already warned <time>.`, `Already kicked <time>.` Calls about one member run one after the other and each reads the cases
  first, so two staff at once give one warning, also under two names. A second one meant is a `/warn`, or a minute later.
- **The read** is one query for both: the time of the newest such case, the minute by the database's clock, which dates the cases.
  It comes after the core's checks, so a refusal is the answer first, and before the DM.
- **A kick's second call** mostly finds `Not a member.`; the case stops it for who is back within the minute. A kick Discord
  didn't answer clearly has no case, so there only `Not a member.` stops the next call.
- **The cases can't be read**: `Database unavailable. Nothing done.`
- **Timeout**: ADR 0034 §4.
- **Tried once.** After an unclear answer from Discord a kick isn't sent again: `No answer from Discord. Check before trying
  again.` A warning whose case can't be opened sends no DM and isn't tried again.
- A `/warn` between the read and the write, a fraction of a second, still makes a second warning.

### 5. The answer

As in ADR 0034 §5, with:

| Case | Answer | Pings |
|---|---|---|
| Warned | `<member> Warned.`, the reason below | the member |
| Kicked | `Kicked: <name>.`, the reason below | nobody: they are gone |
| Kicked, no case | the same and `Case not opened.` | nobody |
| Warning not recorded | `Case not opened.` | nobody |

`<name>` is escaped. The reason shows whenever the command was carried out, pinging someone or not.

The DMs are the cores': a warning's after its case, a kick's before the kick. The queue gets a route for kicks, so a pause of
one action doesn't hold the others for other members; one member's calls stay in order (§4).

### 6. Saved reasons

`mod.saved_reasons`, at most 25 records, so an empty field suggests them all:

| Field | Label | Rule |
|---|---|---|
| `name` | Name | 1 to 32 characters, spaces allowed, unique without case |
| `reason` | Reason | 1 to 512 characters, one line |

- **Edited with `settings.mod`** (Staff): it gives nobody an action, only words.
- **In Discord**: the `reason` of `/warn`, `/timeout`, `/untimeout`, `/kick`, `/ban`, `/tempban`, `/softban`, `/unban` and
  `/reason`. Not for `/note`, whose text is no reason, nor for locks, which aren't about a member.
- **The suggestions**: those whose name or text holds what was typed, names that start with it first, else the list's order.
  Shown as `<name>: <reason>`, cut at 100 UTF-16 units (Discord's count), a channel mention as `#name`. Read from memory, nothing from Discord or
  the database.
- **Picked**, the value is `saved:<name>`, and the command puts in the full reason before its checks. The marker is the
  option's whole value: `saved:` followed at once by 1 to 32 characters that don't start with a space. The name is looked up without
  case; one renamed or removed meanwhile: `Saved reason not found.`, and nothing is done.
- **Anything else is one's own text**, a saved name included, and so are "saved: see the log" and any longer sentence.
- **Only the slash commands read the marker**, before the core's Prepare. The dashboard, saved commands, `/note`, the locks and the
  lockdown keep `saved:x` as plain text.
- **A picked one edited afterwards** is taken by the same rule, whatever the client sends. Should it send the shown text, a cut
  `<name>: <reason>…` would reach the member, so `commands.md` says: pick it as it is, or type your own; `/reason` corrects a case.
- **"spam" typed, then Enter**: if the client takes the first suggestion then, the typed text itself is offered first, name and
  value as typed, when it has 1 to 100 characters and something matches, with 24 saved ones after it. If the client sends what
  was typed, nothing is added. Checked live, see *Slices*.
- **The case and the DM** get the full text, the audit log as much as fits: Discord takes 512 characters, `By <username>: `
  included. No link to the list: a later edit changes no case.
- **Seen by** who may run the command: the host refuses suggestions to anyone else.
- **Languages**: sent as written, in one language. Another language is another entry.
- **Saved commands keep their own reason**: a changed saved reason would change what a `!name` does.

### 7. Dashboard and API

- **Place** (ADR 0032): Moderation › *Settings*, sections *Saved commands* (in place of *Saved
  timeouts*) and *Saved reasons*, each with *Add*. Read-only without the capabilities above. A new command starts as Warn, the mildest.
- **The Reason field**, in both lists: a text area over the row's whole width, below the other fields, three lines high and
  growing. `#` completes channels and `:` emoji, as in the dialogs (`PostText`). Enter and a pasted line break become a space.
  The form picks the field by its key, as for the profile's texts: record fields take no `Opts.Multiline`, which would mean
  several lines.
- **The dialogs** (Warn, Timeout, Kick, the bans, the removals, *Edit reason*):
  - *Saved reasons*, a button at the Reason field when there are any: a list of them, at most 25. A pick replaces the field's text, one
    undo brings it back, and it can be edited. The server gets plain text, as now.
  - `#` completes channels there too, from Moderation's own channel list, so without `settings.view` as well.
- **Everywhere the web app shows a reason** (case list and page, member, active) a channel mention is `#name`, by one shared piece;
  a channel the viewer can't see stays an ID, and a mention cut by a list row's 200 characters stays text.
- **API**: the settings routes, and `GET /api/m/mod/reasons` (names and texts, from memory) under `mod.cases.view`, the
  section's capability: who holds it reads the reasons of all cases already.
- **Health**: the queue and the missing prefix as now, named *Saved commands*; Tags' clash says `<name>: also a saved command`.

### 8. Migration

One, the next free number. Each direction writes a new version of the `mod` group with a history row, `via` `upgrade`, and leaves
the constraint on `via` alone. The key makes it repeatable: `Up` does nothing without `saved_timeouts` or with `saved_commands`
there already, `Down` nothing without `saved_commands`.

| | What |
|---|---|
| Up | `saved_timeouts` becomes `saved_commands`, order kept, each object with `command` `timeout`, any other item as it is. A value that isn't a list moves as it is |
| Down | the other way: the items whose `command` is `timeout`, without that key; the rest goes. A value that isn't a list moves back as it is |

- **History** stays as written. Where `Up` moved a list, restoring a version from before leaves the saved commands as they are and
  names `saved_timeouts` as gone. Else both lists, like any setting that version didn't hold, are filled in as empty, to save or
  take back.
- **Rolling back**: Down first, with the bot stopped, by the block in `docs/operations.md`, which also deletes the
  `goose_db_version` rows of what it takes back. Without it the older version has no saved timeouts: nobody is timed out, but a tag of the same name
  answers again, and timeouts saved in the older version aren't taken over by a later upgrade, since this migration counts as
  applied.
- **A rollback past `00063`** takes back all of them in that one block, the newest first. With only `00063` taken back its version row is missing below a
  later one, and goose refuses the next upgrade ("missing (out-of-order) migration"): the bot wouldn't start.
- **After a rollback** `saved_reasons` stays stored and unused, and is back after the next upgrade. Warnings and kicks come back
  by restoring the version before the rollback.

## Turned down

- **Bans**: one mistyped name could ban the wrong member, who can't come back until someone notices.
- **Commands in tags**: Staff edit tags by default and could give themselves actions.
- **A button to confirm a kick**: a second step for every right one, pressed unread; §3 stops the likely mistake.
- **A limit of kicks per caller**: each is a case with its moderator, and taking the role away stops them.
- **A saved command that names a saved reason**: Staff could change what a protected setting sends.
- **More than 25 saved reasons**: some would only show after typing.
- **Saved reasons in a table with their own page**: the settings form, its history and the CLI exist.

## Consequences

- Who could edit saved timeouts with `settings.protected` and `mod.timeout` alone now needs `mod.warn` and `mod.kick` too.
- A role picked for a kick is a second way to a kick beside `mod.kick`. Access › *Check a member* doesn't show it, as for timeouts.
- `kei-kun settings set mod saved_timeouts …` fails as an unknown setting.
- Whoever types `saved:<name>` as a reason gets the saved one, and one like "saved:ok" that names none is refused.
- ADR 0034 §1, the capability in its §2, and "Saved bans, kicks or warnings" under *Turned down* are replaced by this one.

No core architecture change: one settings option takes a list, the rest is `mod` and the settings form.

## Slices

**1. `saved-commands`**: §1 to §5 and §8, and of §7 the section, the Reason field, `#` in the dialogs and `#name` in cases.
*Done*, with tests for:

- access: per command a picked role, its capability, another command's capability, neither; a save, reset and restore without each
  of the five capabilities, naming the one missing; warn changed to kick without `mod.kick`;
- each refusal per command; a target above the caller by a cosmetic role (warned, timed out, not kicked), above the bot, with the
  same picked role, protected; the owner as caller;
- a kick by mention, by ID, by reply (refused, no Discord call), with two members;
- ten calls at once from two callers and under two names: one warning, one kick, one DM (`-race`); a member back within the
  minute; a `/warn` just before; a minute later; a warning, then a timeout: both;
- a kick without a clear answer: one request; the case not opened; the cases unreadable; the queue expired;
- the answers' pings; a paused kick route doesn't hold a warning;
- the migration: stored, empty, missing and unreadable values, items that are no objects, both directions, each twice, Up after
  Down; the rollback block's text; an old version restored where `Up` moved a list and where it didn't; tags leave the names alone
  after it;
- a warning without a reason, a hidden length that is out of range; the form (Vitest): Length by command, `#` in Reason, Enter
  and a pasted line break, read-only, 390 px.

**2. `saved-reasons`**: §6, the section, *Saved reasons* in the dialogs and its route. *Done*, with tests for:

- the suggestions: empty, by name, by text, none, 25 of them, a name and reason over 100 characters, emoji and a mention at the
  cut; none for who may not run the command;
- picked: the full 512 characters in the case and the DM, what fits in the audit log, for each of the nine commands; removed
  meanwhile; a saved name typed by hand stays as typed;
- the marker: "saved: see the log" and a longer sentence go through; the dashboard, a saved command, `/note`, a lock and the
  lockdown keep `saved:x`;
- the suggestions make no Discord or database call;
- the dialogs (Vitest): pick, undo, edit, no button without reasons or for a note, without `settings.view`; 390 px.

To check live on desktop and phone, since Discord's documents don't say: what a client sends when a picked suggestion is edited,
and for "spam" typed and Enter pressed (§6 has what follows from either).

Docs: `commands.md`, `cases.md`, `access.md`, `configuration.md`, `dashboard.md`, `tags.md`, `architecture.md`, `operations.md`.
