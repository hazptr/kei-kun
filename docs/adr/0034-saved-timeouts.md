# 0034. Saved timeouts

- Status: Accepted
- Date: 2026-12-24
- Deciders: the maintainer

## Context

Staff want `!name @member` to time a member out with a saved length and reason, also for roles whose members hold no Moderate
Members. The `/timeout` core (`PrepareTimeout`, [ADR 0025](0025-moderation-tools.md) §1) has the refusals, the case, the DM, the
audit log line and the mod-log post. It doesn't check the caller's capability (the host's gate does, before it), and it sets
the new end even when the member is timed out for longer.

The prefixes are a setting of `tags`, whose step answers typed names. `mod` has no message step, and a module that is Off has
none at all ([ADR 0020](0020-module-modes.md)).

## Options

| | Options | Chosen |
|---|---|---|
| **A.** Storage | 1. a table with its own API, page and capability. 2. a list in the `mod` settings group | 2: form, API, history, restore and CLI exist, no migration, and it can be edited while Moderation is Off |
| **B.** Prefixes | 1. a second setting in `mod`: two values to keep equal, to be undone later. 2. move the setting to the shared ones: a migration and two history rows that change nothing for users. 3. `main` hands `mod` the value of `tags.prefix` | 3 |
| **C.** A tag of the same name | 1. chain order alone: with Moderation Off the tag answers and pings the member, as if they were timed out. 2. refuse the name at save: checks in both features, commands and import included. 3. the name is taken from typed tags in every mode | 3 |
| **D.** Who may add one | 1. `settings.mod`: Staff by default, who could give themselves timeouts. 2. a new capability. 3. a protected setting that also takes `mod.timeout` | 3 |

## Decision

### 1. The setting

`mod.saved_timeouts`, at most 25 records:

| Field | Label | Rule |
|---|---|---|
| `name` | Name | 1 to 32 characters, a tag name's rules, unique without case |
| `duration` | Length | 1m to 27d23h59m |
| `reason` | Reason | up to 512 characters, one line, may be empty |
| `roles` | Roles | at most 25; empty: only who may use `/timeout` |

### 2. Access

- **Who may use one**: a member with one of its roles, or who holds `mod.timeout`: they can do the same with `/timeout`. That
  covers the owner and Administrators. For the picked roles this is a second way to a timeout beside `mod.timeout`, which keeps
  requiring Moderate Members. `@everyone` opens nothing: Discord doesn't list it among a member's roles, the picker doesn't
  offer it.
- **Who may add, change or remove one** needs all of `settings.mod`, `settings.protected` (owner and Administrators by default)
  and `mod.timeout`, so Moderate Members too: nobody hands out a timeout they couldn't give. The settings API checks this on
  every save, a reset and a restore included, and names the capability that is missing; the form is read-only without it. New
  for it: `settings.Opts.Cap`, a capability a field takes besides its group's.
- **The CLI checks no capability** (`settings set`, `settings reset`): shell access is the owner's. What it writes applies at the
  next start and is validated like a save.
- **What caps it**: the saved length. A call sets the end from now and never adds to one. The caller chooses the member,
  nothing else.
- **Who is never a target**, whoever calls: the caller, bots, the owner, who isn't a member, `mod.protected` (Staff by default),
  a member whose highest role isn't below **the bot's**, and a member who may use this saved timeout themselves (one of its roles,
  or `mod.timeout`): `No mod actions on this member.`
- **The caller's own rank isn't compared.** Highest roles include cosmetic and level roles, so one above the picked role would
  make an ordinary member untouchable. `/timeout` and the dashboard keep both comparisons: inside `mod` the check has two
  halves, and only the typed form leaves the caller's out. No exported option turns it off.

### 3. The call

- `!name @member`, or a member's ID. Only the first word after the name is read as the member, and it wins over a replied-to
  message. If the next word is a mention or an ID too, the call is refused (`One member only.`); mentions later in the text are
  ignored, so "!name @a insulted @b" times out @a.
- `!name` alone, as a reply: the author of that message. A webhook or a bot is refused by the core.
- `No member given.`: with other text and no member first, so "!name is broken" in a reply times nobody out; alone and not a
  reply; a reply to a message that is gone.
- **Name and prefixes** are read as for tags. The parser moves from `tags` to `internal/reply`, for both.
- **The prefixes** are `tags.prefix`, read live from the group's stored values, whatever Tags' mode and even if another of its
  settings is invalid. Never saved: the default. Emptied: off. A value that doesn't read: no prefix, and Moderation's health says
  so. The setting's help says saved timeouts use them too.
- **The step** is `mod`'s, after anti-spam and before tags. It reads memory only, claims a call its author may make and queues
  it. Any other message passes. A member without the role gets no answer, as for a restricted tag.
- **The queue** is an `actionq` of its own (2 workers, 100 items, 15 s each, expiring after 1 minute), keyed by the member to
  time out. The purges' queue may be held for minutes. Its items list the timeout's route only: a channel the bot can't write in
  never pauses timeouts. The timeout is never retried.
- **An item** reads the member from Discord (`people.Find`), prepares the timeout as `/timeout` does with the caller as the actor,
  compares the running timeout, then runs it.

### 4. Never shorter, not twice at once

If the member's timeout ends later than one minute before the end the prepared timeout would set, nothing is done: `Already timed
out until <time>.` This one rule covers a longer timeout, a repeated command and two staff at once: calls about one member run one
after the other and each reads Discord first. A shorter timeout is replaced, with a case of its own; so a repeat after more than a
minute is a new timeout with its own case, on purpose.

A timeout set another way between that read and the write, a fraction of a second, can still be replaced: Discord has no
conditional write. `/timeout` keeps setting exactly what it is given.

### 5. The answer

In the channel, in the server's language, as a reply to the command, or without the reference if the command is gone. The reply
never pings the caller. It goes out on the queue's own time, since the timeout may have spent the item's.

| Case | Answer | Pings |
|---|---|---|
| Done | `<member> Timed out until <time>.`, the reason below | the member |
| Done, no case | the same and `Case not opened.` | the member |
| Timed out for as long already | `Already timed out until <time>.` | nobody |
| Not one member | `No member given.`, `One member only.` | nobody |
| Refused or failed | the core's text: `Not a member.`, `Role not below the bot's.`, `No answer from Discord. Check before trying again.` | nobody |
| Discord couldn't be read | `Discord unavailable. Nothing done.` | nobody |

- **The reason** shows as saved, channel mentions included; roles, `@everyone` and other members in it ping nobody.
- **The DM** goes out as for `/timeout`: it has the case number, and the member may not see the channel. Escaping breaks a channel
  mention (`<#…\>`), so a case's reason keeps `<#ID>` whole in DMs and case embeds, for every action.
- **The command stays**: it shows who did it. No setting for it.
- **No answer** means nothing was done, or the bot can't write there; the mod log tells. A call dropped by a full queue or
  expired is logged and counted in health.

### 6. A tag of the same name

- `main` hands `tags` the saved names, read live from the `mod` group's stored value whatever Moderation's mode, so a save while
  it is Off counts at once. They are read item by item: an invalid item, or another invalid setting, frees no other name.
- The tag step treats them as unknown names, compared as tag names are, aliases and two-word names included. `/tag` still posts
  the tag.
- **Tags' health** names the clash (`<name>: also a saved timeout`), linked to the setting, until one of the two is gone. So the
  Overview and the Tags page show it, whichever came first.
- **Moderation Off** (or down): `!name` gets no answer from Moderation or Tags, and nobody is timed out. Saying "Moderation is
  off" would take a step of a module that is Off.
- Auto responses don't know the names. With Moderation On they skip a claimed call; else a rule written for that text answers.

### 7. Dashboard, API, the rest

- **Page**: *Saved timeouts*, a section of Settings › Moderation, with *Add*.
  Read-only without the permissions of §2. The records form learns the `roles` kind, with the role picker it has.
- **API**: the settings routes, no new one. **Migration**: none; a missing key is an empty list.
- **Health** of `mod`: the queue; saved timeouts without a prefix (`Prefixes: not set`, linked to the setting).
- **Shadow**: `mod` has none.

## Turned down

- **An option of `/timeout`, or a slash command**: `/timeout` requires Moderate Members and has a length and a reason already.
- **A cooldown**: §4 stops repeats, and every use is a case with its moderator.
- **A refusal for callers without the role**: any member could make the bot post.
- **An import from Carl-bot**: a few entries, typed once.
- **Saved bans, kicks or warnings**: nobody asked.

## Consequences

- Access › *Check a member* shows `mod.timeout`, not who may use a saved timeout; the setting does.
- A picked role reaches ordinary members ranked above it.
- If the stored value isn't a list, which takes a hand edit of the database, its names are unknown and a tag of one answers.
  Moderation is down then and says so.
- An invalid saved timeout, possible only past the save's checks, keeps Moderation down, as any invalid setting of it.
- Anti-spam comes first: a caller it doesn't exempt who sends the same call in several channels can be taken for spam.
- Emptying the prefixes on the Tags page stops saved timeouts too; Moderation's health says so.

## Slices

One, `saved-timeouts`: all of the above. Of the settings form it changes only the records, and it adds no migration. *Done*, with
tests for:

- access: each picked role, `mod.timeout`, neither; a save, reset and restore without each of the three capabilities, with the
  right name for the one missing;
- each refusal of the core through the typed form, with a caller who lacks Moderate Members; a target with a cosmetic role above
  the caller's (done, and refused by `/timeout`), with the same picked role, with `mod.timeout`, protected, above the bot;
- mention, ID, reply, reply with text, two members, deleted or webhook message, two prefixes, a name in capitals;
- the prefixes never saved, emptied, set and unreadable, and another setting of Tags invalid;
- longer, equal and shorter running timeouts; ten calls at once from two callers: one timeout, one case (`-race`);
- a tag, an alias and a two-word tag of the name with Moderation On, Off and down, and Tags Off; an invalid item beside others;
- the answers' pings; a reason with a channel mention in the answer, the DM and the case; the command deleted; no permission to
  write; the queue full, expired and drained;
- the step makes no Discord call (`handlercheck`); the form (Vitest): add, edit, remove, roles, read-only, 390 px.

Docs: `commands.md`, `tags.md`, `access.md`, `configuration.md`, `dashboard.md`, `architecture.md`.
