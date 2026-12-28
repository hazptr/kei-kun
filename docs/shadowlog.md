# Shadow log

What features in Shadow would have done, on the dashboard, so staff can judge one before turning it On
([ADR 0031](adr/0031-shadow-log.md)). It is always there and has no settings.

## What is stored

An entry is written each time a feature would have acted:

| Feature | When | Kinds |
|---|---|---|
| Anti-spam | Shadow | `ban`, `softban`, `timeout`, `delete`, `notice_post`, `notice_edit`, `notice_delete` |
| Tags | Shadow | `tag` |
| Auto responses | Shadow | `auto_response` |
| Sticky messages | Shadow | `sticky` |
| Welcome | Shadow | `welcome` |
| Starboard | Shadow | `starboard` |
| Levels | Shadow | `level_up`, `roles` |
| GitHub | Shadow (references, hints, fixed replies), or On with *Issue hints: Shadow* or *Fix notices: Shadow* | `reference`, `hint`, `fixed` |
| Extension announcements | Shadow | `announcement` |

Nothing else a feature that is On does is stored. An entry holds:

- the feature, the kind, the time and the channel;
- the message that led to it: its ID, its author and its **first 300 characters**;
- what would have been sent or done: the tag, rule or repository, the first 300 characters of the
  answer, the issues with their links, the roles given and taken, the levels reached, a timeout's
  length, how many messages would have been deleted, the stars of a message. An auto response to an image or a log
  keeps the placeholders of what was read there as written (`{1}`).

**In a channel @everyone can't read** (View Channel, Read Message History, and Connect in a voice or
stage channel), neither the message's text nor the answer's is stored; the entry
reads *Private channel*. Texts the bot writes on its own (a sticky message, an announcement) are kept.
Attachments are never stored, and no text is in the bot's own log.

**For how long.** 14 days, and at most the newest 5,000 entries of each feature, trimmed every 10
minutes; entries of a server the bot was bound to before go by age too.

**When a message is deleted in Discord**, alone or with its thread, forum post or channel, its entries lose its text and the answer's within seconds and
read *Message deleted*. Not for a message deleted while the bot is offline, nor in a thread
whose channel was deleted (only the owner and Administrators still see that entry): that text stays
until the entry is trimmed.

## Where it differs from On

Tags and auto responses are recorded only where On would answer: not in a cooldown (counted from the
last entry as from an answer), in a paused channel, or with nothing to send. What still differs:

- **Tags** let the message pass on, so an auto response or an issue reference may be recorded for it too.
- **Nothing is sent**, so no send fails: no channel gets paused because the bot may not write there, and
  a failed answer doesn't give its cooldown back.
- **GitHub** doesn't look the references up (On says nothing when none is found), and hints have no limit
  per thread.
- **Extension announcements** include posts On would filter out, can't read, or has no text channel for.
- **Anti-spam** records more repeats and late copies: the member isn't banned or timed out and goes on
  writing.

## The page

**Shadow log** (`/m/shadowlog`), for holders of `shadowlog.view` (Staff by default,
[access.md](access.md)): newest first, live, filtered by feature, member and dates. The channel's name opens
the message in Discord, or the channel without one; a member's name their [member page](dashboard.md#member-page); the
feature's name its settings, for viewers with `settings.view`. The page of a feature in Shadow, or with a
part in Shadow, has its entries as a tab, **Shadow log** (`/m/<module>/shadowlog`), which the Overview
links to.

A viewer sees only entries of channels they can read in Discord, by the same permissions. A thread counts by its channel, a
private thread needs Manage Threads there, and entries of a channel the bot doesn't hold (deleted, or
hidden from it) are for the owner and Administrators. Entries about no channel (role changes) are for
everyone with the capability.

## API

`GET /api/m/shadowlog/entries`, newest first, keyset on the row's `id`, never cached:
`{"items": [entry…], "next", "people": {id: person}, "channels": {id: name}, "roles": {id: name},
"features": [{"name", "label", "group"}]}`. `channels` and `roles` name those the bot's cache holds;
`features` are those with a Shadow mode, whatever mode they are in.

An entry is `id`, `at`, `module`, `kind`, `label` (the kind's name), `channelId` (`null` for none),
`url` (the message, else the channel; `""` for neither), `users`, `content` and `detail`: `name`,
`text`, `links` (`text`, `url`), `add`, `remove`, `levels` (in `users`' order), `deletes`, `messages`,
`duration`, `image` or `log` (the message's image or log file led to it), `deleted` (the message is gone, `url` leads to the
channel) and `private` (the texts weren't kept), each
left out when it doesn't apply.

Filters, each at most once: `module`, `member` (a user ID), `from` (inclusive) and `to` (exclusive) as
RFC 3339 times, `before` and `limit`. An unknown one or a value that doesn't parse is `400`
`bad_request`, a bad cursor `400` `bad_cursor`.

## Limits and health

Entries wait in memory, at most 500 of each feature, and are written in batches of 250, every 2
seconds or once 50 wait. A write that fails is tried again; the entries wait. At shutdown what waits
is written, for a second at most.

Deleted messages wait in memory too, at most 10,000, and as many threads and channels, to be blanked with the next write; each is
remembered for 5 minutes for entries recorded after it.

The health row *Shadow log* has the queues *Entries* and *Deleted messages* and, by feature, what was dropped since the start.
It is Degraded while writing fails and for a minute after a drop. Drops are logged once a minute
(`shadow log entries dropped`).
