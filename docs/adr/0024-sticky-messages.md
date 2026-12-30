# 0024. Sticky messages

- Status: Accepted (2026-12-22)
- Date: 2026-12-22
- Deciders: the maintainer

## Context

A sticky is a message the bot keeps at the bottom of a channel: after new messages it posts a new
copy and deletes the old one. Migration `00006` created `stickies` and nothing uses it. ADR 0003
plans the module as a `Listener` keyed by channel with a job.

Fixed by the maintainer: a sticky is an embed by default, plain text is the other choice, both
through the embed code tags already have; the module is Off by default and managed on the dashboard
only (ADR 0019).

Scale to design for: 50,000 members, 100,000 messages a day, at most 50 stickies.

## Options

1. **When to post again**: after every message (a post and a delete each: noise, and the rate
   limit); after a quiet time only (a busy channel never gets it); after a message count only (a
   slow channel gets it late); or **quiet time or message count, whichever comes first**.
2. **Order**: delete then post (a failed post leaves none), or **post then delete** (a failed
   delete leaves two, both known).
3. **Knowing a post landed**: trust the nonce alone (Discord keeps it for minutes, a restart may
   take longer), or **write the open post down first** and look for it in the channel.
4. **Seeing messages**: a chain step (misses what anti-spam drops and must run before the
   claimers), or **a listener beside the chain**.
5. **Failures**: `scheduled_actions` or a retry table, or **the sticky's own state**: what is posted
   against what should be, compared every second in memory.

## Decision

### §1 When

Each sticky has a **quiet time** (default 30 s, 5 s to 10 min) and a **message count** (default 10,
1 to 100). It is posted again once the channel has been quiet for the quiet time since a member's
last message, or once that many member messages followed it.

- **Upper bound**: a channel that never goes quiet has a message at least each quiet time, so the
  wait is at most quiet time × message count (5 min at the defaults).
- **Lower bound**: never within 10 s of the last post in that channel, also across a restart
  (`posted_at`). That is at most six posts and six deletes a minute, about a tenth of Discord's
  per-channel limits.
- **What counts**: members' messages, and Discord's notices of a member (a join, a boost, a pin),
  which are that member's messages: a welcome channel's joins would bury the sticky otherwise. A
  bot's and a webhook's never move a sticky, so the bot's own copy starts no loop and two sticky
  bots in one channel don't chase each other: both move once per member activity. The last one to
  post is then the last message; that is accepted.
- **The bot's own messages in an announcement channel** count as a member's do (amended 2026-12-30,
  [0044](0044-status-updates.md)), heard or read after a start alike: a sticky there would stay above every
  new announcement otherwise. Its stickies don't count; they are told by being silent (§4), so also a copy
  whose ID isn't known yet. Edits and publishing post no message and don't count.
- **Claimed and dropped messages count.** The module is a `Listener`: it sees what anti-spam drops
  and what tags or auto responses answer. Those answers push the sticky up as well, and a deleted
  spam message costs at most one needless repost.
- **Raid**: a message costs a map lookup under a mutex. The 10 s floor holds whatever the rate.

### §2 The Discord work

One action queue (ADR 0014) keyed by channel: 2 workers, 100 items, at most one item per channel. A
job looks every second, in memory, for stickies whose channel differs from what it should be and
queues each. An item reads the state when it runs and does, in order:

1. write down what an earlier item couldn't;
2. stop when the caches say a permission is missing;
3. look for an **open post**;
4. delete the **old copy**;
5. take the copy down, when the sticky is off or deleted;
6. read what followed the copy, when events may have been missed (§3);
7. edit the copy, when its body is outdated and nothing followed it;
8. post, when §1 says so, then delete the old copy.

**Order of a repost.** The row gets the open post (`posting_after`, `posting_match`), then the
message is posted, then the row gets its ID and the old one's, then the old one is deleted and
cleared. Nothing is posted while an old copy is left, so a channel has at most two copies, both
recorded, and one of them is always up.

**At least once.** A post cut by a crash, a timeout or a 5xx stays open. The next item reads up to
100 messages after `posting_after` and takes the bot's first silent message with the same body as
the copy: only stickies are posted silent, so another feature's message with that text isn't taken.
The body is compared by a hash of what Discord returns: a text's content alone, as its links'
previews come back as embeds; an embed's texts and image paths. Not found, it is posted again under
the same nonce with `enforce_nonce`, so Discord also drops a duplicate that was still on its way. A
4xx or 429 closes the open post: it certainly didn't land.

**Many due at once** (a restart): two channels at a time; disgo waits out each channel's bucket.

**Failures**: a transient one is tried again after 10 s, doubling to 10 min; a refusal after 10 min;
missing permissions, looked up in the caches without a call, after 1 min. A change on the dashboard
is tried at once. The queue pauses on repeated transient failures and on the global limit.

### §3 What can happen to a copy

| Case | Result |
|---|---|
| Deleted by a moderator or another bot | It comes back after the quiet time. Each further copy in a row deleted within 10 min of its post doubles that wait, up to 1 h; one that stays until the next post resets it. Removing it for good is done on the dashboard. |
| Deleted before the bot knows its ID | Deletes heard while an item runs are kept and compared with the new ID. |
| Offline, a new session, dropped deletes | One read of up to 100 messages from the copy on: whether it is still there, how many messages that count (§1) followed and when the last came. A quiet time that ran out meanwhile posts at once. |
| Channel deleted | No calls. The row stays, so the text isn't lost; health and the page name it; staff delete it. |
| Channel renamed | Nothing: names come from the cache. |
| Permission missing | No calls; health and the page name channel and permission. |
| Edited on the dashboard | Edited in place while it is the last message of anyone; else posted again, within the 10 s floor. |
| Switched off | The copy is deleted, the row stays. |
| Deleted on the dashboard | The row is marked deleted, dropped once its copies are gone (also after a restart). A new sticky in that channel takes the row and its copy over. |

### §4 The message

- No mention pings: empty allowed mentions on the post and on every edit. Posts are silent
  (`SUPPRESS_NOTIFICATIONS`).
- No placeholders: a sticky answers nobody. A text has at most 2,000 UTF-16 units, an embed
  Discord's limits, checked as a tag's.
- **Channels**: text and announcement channels. An announcement channel's copy isn't published.
  Threads (they archive), forums and voice channels are refused.

### §5 Modes

- **Shadow** makes no Discord call and doesn't touch the posted state. It starts as if nothing were
  posted and logs `would post sticky` whenever a post or an edit is due. The dashboard works: its
  changes are stored. Copies an earlier run On left stay, and the next run On takes them over.
- **Off** builds nothing, so posted copies stay. The mode control says so (`offNote`, as ADR 0021
  §4). To remove them, switch the stickies off before the module.

### §6 Dashboard and access

`sticky.manage` (Staff, and by hand Manage Messages) creates, edits, switches and deletes;
`dashboard.use` views. A viewer sees the stickies of the channels they can see, by the rule of the
channel picker; others are 404. A deleted channel's sticky shows to `sticky.manage`, which can
delete it. A channel missing from the caches counts as deleted only when the server is cached whole;
before READY and in an outage it may be a hidden one, and the answer is 503.

### §7 Shared code

- `internal/reply` gets the checks and encoding of a stored embed and text, moved from `tags`
  without a change in behaviour; its refusals are catalog messages, so it now imports `core`.
- `internal/pickers`: the channel picker's answer and "may this viewer see the channel", moved from
  `autoresp`.
- `web/src/components`: the embed editor and preview and the form parts, moved from the tags and
  auto responses sections.

## Consequences

- Up to one read per sticky at each new gateway session.
- A repost costs three row updates: the intent, the new ID, the cleared old one. At the floor that
  is 18 a minute per channel.
- A member who writes between the post and its delete sees two copies for a moment.
- Anti-spam's honeypot notice (ADR 0021) stays separate: it is posted once and kept, not moved. The
  two share no code beyond the queue.
