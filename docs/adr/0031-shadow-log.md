# 0031. Shadow log

- Status: Accepted (2026-12-23)
- Date: 2026-12-23
- Deciders: the maintainer

## Context

A module in Shadow ([ADR 0020](0020-module-modes.md)) does everything but the Discord write and says
what it would have done in a log line. Staff decide by those lines whether to turn it On, and they are
hard to get at: they are in the container's log, throttled to one a minute, and gone at a redeploy.
Health shows counts, and the last five hints until a restart.

## Decision

1. **One shared service**, `internal/shadowlog`, stores what a feature would have done. It is a core
   service like `logpost`: no mode, no settings. `main` hands each feature a recorder bound to its name,
   behind an interface the feature declares. Features stay independent of each other.
2. **An entry is written wherever a would-line is logged**: in Shadow, and in a module On whose inner
   switch keeps it silent. Nothing else a module On does is stored. The log lines stay, with
   their throttles; the throttles don't apply to entries. **It shows what On would do**: tags and auto
   responses record nothing in a cooldown, counted as On counts it, in a paused channel or for an empty
   answer. What still differs is listed in [shadowlog.md](../shadowlog.md#where-it-differs-from-on).
3. **An entry holds** the feature, a kind (a stable code; its label is a catalog message), the time, the
   channel, the message that led to it, the members, the first 300 characters of that message and what
   would have been sent or done.
4. **A member's words are kept only where @everyone can read them.** Elsewhere an entry led to by a
   message keeps neither the message's text nor the answer's, which may repeat it. Issue links stay:
   they name issues, not what was said, and only who reads the channel sees them. Texts of the bot's
   own (a sticky message, an announcement) are kept. **Reading** takes View Channel and Read Message
   History, and Connect in a voice or stage channel: one rule, when an entry is recorded and when it is
   listed.
5. **A deleted message's words go too.** When a message is deleted in Discord, alone, in bulk or with
   its thread, forum post or channel (Discord sends no delete per message then), its entries lose its
   text and the answer's, those still waiting included, and say so; the rows stay. A turn's deletes are
   one statement on an index of the message ID, and one on an index of the channel ID. **Deletes the bot
   doesn't get** (while it is offline, or dropped by a full event queue) aren't caught up on: Discord doesn't list
   them, and asking for every message would be thousands of requests. Those texts stay until the entry
   is trimmed. So do those of threads whose channel was deleted: no delete names the threads, and only the
   owner and Administrators still see their entries.
6. **Bounds.** 14 days, whatever server an entry is of, and the newest 5,000 of each feature. 500 of
   each feature may wait to be written, so a role sync of every member fills its own share only; past
   that an entry is dropped and counted in health.
7. **Off the event path.** Recording takes memory and the gateway cache only. A job writes batches of
   250, every 2 seconds or once 50 wait. At shutdown the rest is written after the host stopped, within
   1 of `logpost`'s 5 seconds ([ADR 0014](0014-action-queue.md) §6).
8. **Access.** `shadowlog.view`, Staff by default. An entry in a channel the viewer can't read in Discord
   is left out by the query: a thread counts by its parent, a private thread needs Manage Threads there,
   and a channel the bot's cache doesn't hold is for the owner and Administrators. An entry about no
   channel (a role change) is for every holder.

## Alternatives

- **Each feature's own table and page**: seven copies of one list, and no view across features.
- **Reading the container's log**: throttled, lost at a redeploy, and without the message's text.
- **Looking up a thread's parent when the list is read** instead of storing it: an archived thread
  leaves the cache, and its entries would vanish for staff.

## Consequences

- Members' text is stored for up to 14 days while a feature is in Shadow. What and for how long is in
  [shadowlog.md](../shadowlog.md).
- Row IDs and cursors come from one sequence, so a gap tells a viewer that entries they can't see exist,
  not of which channel or person. Accepted: viewers are staff.
- A batch whose commit succeeded but whose answer was lost is written twice. Accepted: a list to
  judge by, not a record.
- A feature added later records its would-dos through the same interface; its Shadow isn't finished
  without them.
