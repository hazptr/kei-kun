# 0034. Saved timeouts

- Status: Accepted
- Date: 2026-12-24
- Deciders: the maintainer

## Context

Staff want `!name @member` to time a member out with a saved length and reason. Members of roles they pick should be able to do
so too, though they don't hold Moderate Members.

This record says how such a command is called, who may use and save one, and what the timeout does. Warnings and kicks work the
same way, with rules of their own in [ADR 0035](0035-saved-commands.md), which also defines the setting. How it looks to
staff is in [commands.md](../commands.md#saved-commands).

## Options

- **Storage**: a table needs its own API, page and capability. Chosen: a list in the `mod` settings, which has a form, history
  and a command line, and can be edited while Moderation is Off.
- **The prefixes**: a second setting must be kept equal to the tags' one, and moving that one is a migration nobody sees.
  Chosen: the prefixes of `tags`, handed over by `main`.
- **A tag of the same name**: with the order of the chain alone, the tag would answer and ping the member while Moderation is
  Off, as if they were timed out. Refusing the name on save needs checks in both features. Chosen: the name is taken from
  typed tags, whatever Moderation's mode.
- **Who may save one**: whoever may edit Moderation's settings is Staff by default, who could give themselves timeouts.
  Chosen: a protected setting that also takes the capabilities [ADR 0035](0035-saved-commands.md) §2 names.
- **An option of `/timeout`** wouldn't help, since that command requires Moderate Members.

## Decision

### 2. Access

- **Who may use one**: the roles picked for it, and whoever holds the action's capability, as they could do the same with the
  slash command. The picked roles are a second way to the action, on purpose.
- **Who may add, change or remove one** needs the protected settings and the capabilities [ADR 0035](0035-saved-commands.md)
  §2 names, with their Discord permissions. Nobody hands out what they couldn't do. A reset and a restore are checked as
  well. The command line checks no capability: shell access is the owner's.
- **What caps it** is the saved length. The caller chooses the member and nothing else.
- **Who is never a target**: whoever the slash command refuses, and a member who may use the same command.
- **The caller's own highest role isn't compared** for a timeout. Highest roles include cosmetic ones, so a color role above
  the picked role would make an ordinary member untouchable.

### 3. The call

- **The member is the first word** after the name, as a mention or an ID, or else the author of the message replied to.
  Mentions further on are text: "!name @a insulted @b" is about the first.
- **Doubt does nothing**: two members in a row, or other text without a member, are refused. "!name is broken" in a reply must
  not time anyone out.
- **The step comes after anti-spam and before tags.** It reads only memory, claims the call and queues it. A member who may
  not use it gets no answer, as with a restricted tag.
- **The queue is its own** ([ADR 0014](0014-action-queue.md)), since a purge can hold the other for minutes, and works on one
  call about a member at a time. No action is ever tried twice. A call it drops (the queue is full, or the call waited over a
  minute) is said to be not done in its channel. A message over a minute old, replayed after a lost connection, is only answered.
- **The action goes through the slash command's own code**, with the caller as the moderator. So the case, the DM and the
  refusals are the same.

### 4. Never shorter

If the member is already timed out until about the same time or later, nothing is done. This one rule covers a longer timeout,
a repeated call and two staff at once, since each call reads the member from Discord first. A shorter timeout is replaced and
gets a case of its own.

A timeout set another way in the moment between that read and the write can still be replaced: Discord has no conditional
write.

### 5. The answer

It goes to the channel as a reply to the command, in the server's language, and pings the member the action was about, nobody
else. The command stays, since it shows who acted. Where the bot can't write, the action still happens, and the mod log has it.

### 6. A tag of the same name

Tags leave a saved name alone in every mode of Moderation, also when Moderation's settings are invalid: the names are read one
by one from the stored value. `/tag` still posts the tag. The health of Tags names the clash until one of the two is renamed.

With Moderation Off the call gets no answer from anyone. Saying so would take a step of a module that is Off.

## Consequences

- A picked role reaches ordinary members ranked above it.
- The Access page's check of a member shows the capability, not who may use a saved command. The setting does.
- Clearing the prefixes on the Tags page stops saved commands too; Moderation's health says so.
- A caller who sends the same call in several channels can be taken for spam.
- Moderation has no Shadow, so there is no trial of these commands.
