# 0035. Saved commands and saved reasons

- Status: Accepted
- Date: 2026-12-24
- Deciders: the maintainer

## Context

[ADR 0034](0034-saved-timeouts.md) lets `!name @member` give a saved timeout. Staff want the same for warnings and kicks, and
reasons they don't type each time.

- A warning can't be seen on a member as a timeout can, so comparing with what is running can't stop a second one.
- A kick can't be taken back.
- Discord suggests at most 25 choices for an option, each with a value of up to 100 characters. A reason has up to 512.

What isn't said here is as in ADR 0034. How it looks to staff is in [commands.md](../commands.md#saved-commands).

## Options

- **Kicks by picked roles**: without them a saved kick is only a shorter `/kick`. Chosen: allowed, with stricter rules than a
  timeout (§3).
- **Who may edit the list**: the capability of each changed item would need a comparison item by item. Chosen: all three
  capabilities for the whole list, which owners and Administrators hold by default.
- **What a suggested reason sends**: the text cut at 100 characters loses the rest. Its name alone would replace the reason
  someone typed as "spam". Chosen: a marked name, `saved:<name>`.
- **Bans** aren't offered: one mistyped name could ban the wrong member, who can't come back until someone notices.
- **Commands inside tags** are refused: Staff edit tags and could give themselves actions.
- **A button to confirm a kick** would be pressed unread. §3 stops the likely mistake.

## Decision

### 1. The setting

`mod.saved_commands` is one list for warnings, timeouts and kicks, with a name that is unique whatever the command does. A
warning needs a reason, as in `/warn`. A length stays stored when a timeout becomes a warning, unused.

### 2. Access

- **The capability is that of the item's own command**: who may warn doesn't get a saved kick by it.
- **Changing the list** takes `settings.mod`, `settings.protected` and the capabilities of all three commands. So nobody turns
  a saved warning into a kick they couldn't give.

### 3. A kick is named, never replied

A picked role may kick members it couldn't kick on Discord. That is the point, so a kick is kept from the wrong member:

- **The member stands in the message.** A reply goes to whoever wrote that message, easily not the one meant.
- **The caller's highest role must be above the member's.** A timeout given too high up ends by itself, a kick doesn't.

### 4. Not twice

A member with a case of the same action from the last minute gets no other from a saved command, whoever opened it. Calls about
one member run one after the other and each reads the cases first. So two staff at once give one warning, also under two
names. A second warning that is meant is a `/warn`.

If the cases can't be read, nothing is done. After an unclear answer from Discord a kick isn't sent again.

### 6. Saved reasons

- **Edited with `settings.mod`**, Staff's by default: a reason gives nobody an action, only words.
- **Only the slash commands read the marker**, and only as the option's whole value. Any other text is a reason as it stands,
  a saved name included. The full text is put in before the command's checks.
- **A reason removed in the meantime refuses the command.** Nothing is done with half a reason.
- **At most 25**, so that an empty field suggests them all.
- A later edit changes no case, and no saved command: those keep their own reason, because changing a shared one would change
  what a command does.

### 7. The dashboard

The dialogs offer the saved reasons beside the Reason field and send plain text. Their route needs only the right to see
cases: who holds it reads the reasons of all cases already.

### 8. The older list

The list was `mod.saved_timeouts` before. It got a new key instead of a new field, because an older version drops a field it
doesn't know and would run a saved kick as a timeout. How to go back to an older version is in
[operations.md](../operations.md#rolling-back).

## Consequences

- A role picked for a kick is a second way to a kick. The Access page's check of a member doesn't show it.
- A `/warn` in the moment between the read and the write still makes a second warning.
- A reason typed as `saved:<name>` is read as a saved one, and refused if there is none.
- Saved reasons are in one language.
