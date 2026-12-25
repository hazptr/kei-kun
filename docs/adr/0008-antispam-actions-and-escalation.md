# 0008. Anti-spam actions, member DMs and lists of records in settings

- Status: Accepted
- Date: 2026-12-12
- Deciders: the maintainer

## Context

Anti-spam has two rules ([antispam.md](../antispam.md)): a message in the honeypot channel, and the same message in several
channels or several times in any.

- A spammer sends many messages at once. They should get one action, one case and one alert.
- All bans of a server share one Discord rate limit. In a raid they take minutes, and may hold up nothing else.
- A DM tells a member of an action. Discord stops a bot that opens DMs too fast, and then nobody gets one.
- Some settings are short lists of small records, which a flat list of values can't hold.

**Not built**: the escalation ladder with its strikes, a choice of action for every rule, a DM about
anti-spam's timeouts, warnings and channel notices, and their templates.

## Options

- **A list of records**: a kind of setting. Rejected: a table: leaves the group's version and validation, and needs its own
  API, history, conflicts, CLI and form. Fixed slots (`step1_…`): a fixed maximum, gaps, empty rows. A text syntax read by
  the module: no form, no error per record.
- **Where actions run**: a bounded queue, in order per member. Rejected: in the chain: a ban waiting on the rate limit holds
  up everyone's messages. A database transaction per member across the Discord calls: a wave of spam pins a connection each.
- **The member DM**: in `cases`, which has the case and the DM's outcome. Rejected: a package for one builder and one sender.
  A copy in each feature: they drift apart and can't share a limit.

## Decision

### 1. Actions

| Rule | Action | Case |
|---|---|---|
| Honeypot | ban or softban (ban, then lift it), deleting `honeypot_delete_messages` of history | `ban` or `softban` |
| Duplicates | time out for `duplicate_timeout`, delete every copy | `timeout` |

- **The chain step only decides**, without a Discord call, and queues the action. The message is `Drop` from then on, also
  when the action fails or is dropped: it is spam either way.
- **The queue** is an `actionq.Queue` ([ADR 0014](0014-action-queue.md) §4). One member's actions run in order, one at a
  time; for a message of an app a member installed for themselves, the member is who installed it. Everything that acts on a
  member or opens an `antispam` case goes through it.
- **Four workers, at most three on bans**, so one always serves the members who aren't being banned.
- **An action reads the settings when it runs**: exemptions, the honeypot's channel and action, the timeout, the log channel.
  What no longer applies isn't done.
- **An app's owner who isn't cached** is fetched by the action, not the chain step. Not in the server: neither staff nor
  exempt, so the honeypot bans by ID and duplicates only deletes. Any other failure: it does nothing, since it can't tell
  staff apart.
- **Actions don't expire**: a ban held through an outage is as right when Discord is back.
- **Deletes of late messages** join the member's waiting batch, up to 100, so one member's flood takes one place in the
  queue. They have low priority: a full queue costs them first.
- The server's owner, Administrators, bots and the scope `antispam.exempt` are skipped. Shadow does none of this and posts
  what it would have done.

### 2. Bursts

A **claim** on the member (honeypot) or on the member and the message (duplicates) keeps one action, case and alert per
burst. Further messages are only deleted.

- It is taken before the action is queued and holds while the action waits, however long, so a slow queue lets no second one
  in.
- It then lasts **a minute** from the outcome: after success, and after a definite refusal by Discord (a 4xx but 429),
  which would only be refused again. Not longer: a member unbanned or let out of a timeout by hand is acted on again.
- **One action per member**: while the claim of a ban, or of a duplicate run that acted, holds, the member's other runs only
  delete their copies. A run whose turn comes while a honeypot action waits goes behind it, once. A failed or refused ban holds
  back no run.
- **After a honeypot ban**, while its claim holds, any message of the member is deleted, but for what they write after joining
  again. What was sent before it and no delete event has named is deleted when the claim ends. Both only as far back as the
  ban's deleted history; with none, nothing. Rejected: Discord's message search: a request per ban, on an index that
  is late just then.
- Any other outcome gives it back: a rate limit, a timeout, a 5xx, a drop, an action that found nothing to do. The next
  message then acts again.
- Claims are in memory: a restart forgets them, and past 16,384 finished ones the oldest go first.

### 4. Lists of records in settings

`settings.Records` is one setting whose value is **a bounded list of records with no identity of their own**, read and
written as a whole. Anything unbounded, edited one entry at a time, or with an identity the bot gives it (tags, auto
responses) is feature data in its own table. One field may be the records' **natural key**
([ADR 0010](0010-extension-repository-announcements.md) §2): unique, and the only thing feature state may be keyed by.

- The document holds a JSON array of objects, each with every field. A key no field knows is dropped and logged: the list is
  always written whole, so it couldn't be kept.
- A problem names its place, `<key>.<n>.<field>` with `n` from 1, so a form shows it at the field.
- The text form, for the CLI: records separated by `;`, the first field bare, the others `field=value`, quoted where needed.
  An enum's values in a record therefore have no `;`, `=` or white space.
- `MaxItems` is required, 128 at most: the access group's grants, one per capability, need the most.

### 5. The DM and its limit

`cases.DMEmbed` builds a DM about a moderation action and `cases.SendDM` sends it. All member DMs share one limit, in memory:

- **A shared bucket** of 10 DMs, and **a reserve** of 5 for moderators' commands, each getting one back every 5 s. A
  moderator's DM (`DMModerator`) takes from the reserve first, then the shared one; a feature's own (`DMAutomatic`) only from
  the shared one. So a feature can't use up the moderators' share.
- **Discord's 40003** (opening DMs too fast) stops all DMs for ten minutes, the reserve's too. Both buckets are empty after
  it, so DMs come back at the slow rate, not in a burst right after Discord said "too fast".
- A DM over the limit isn't sent and is `skipped`. `SendDM` tries nothing again; the action stands without its DM. The case
  shows what became of it.
- A refusal by the member (closed DMs, no shared server) is logged at info, any other failure at warn.
- A DM pings nobody. `DMEmbed` escapes the server's name; the caller escapes the rest.

Moderation commands use the reserve. The automatic class is used by the DM about a filed issue and by the
honeypot's, sent before its ban and given 2 s, so it never holds the ban up for longer.

### 6. Placeholders in a setting's text

A placeholder is `{` lower-case letters or `_` `}`. An unknown one is refused when the setting is saved, so a typo doesn't
reach a post. Every other brace is literal text (`{User}`, `{1}`). It is plain substitution, not ICU or a template language:
their quoting rules surprise people who write plain text. `page_url` of the extension repositories follows this.

### 8. The mod-log post

- One message per action. With a case it is the case's post: the case, then the alert
  ([ADR 0003](0003-module-architecture.md) §4). In Shadow, or when the ban or timeout failed, there is no case and the alert
  goes alone.
- An alert with a case quotes at most 2,400 characters of the message: both embeds share Discord's 6,000, and the case's
  reason may be edited to its full length later.
- `alert_role` is pinged on every live duplicate alert, never by the honeypot.

### 10. Failures

| What fails | Then |
|---|---|
| The ban or timeout | No case; the alert says why. Copies and an app's message are still deleted |
| Lifting a softban | The member stays banned: the case and the hit say `ban` |
| Opening the case | The action stands; the alert goes alone and says so. The error is logged |
| The action's time (1 min) or a shutdown | The hit row, the case and the alert still get 5 s of their own |
| The queue is full, or the bot stops | The action is dropped, its claim given back, and a mod-log notice lists the members |

While a Discord route keeps failing, the actions that need it wait with their claims instead of failing one by one
(ADR 0014).

## Consequences

- A raid's bans queue up while the chain, timeouts and deletes go on. The verdict no longer tells whether the action worked.
- About a timeout anti-spam sends the member nothing: they see only Discord's own.
- When moderators act on many members at once, some get no DM; the case says so.
- Every list of records has the same form, history, CLI and errors.
