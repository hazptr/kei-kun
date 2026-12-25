# 0021. Honeypot notice

- Status: Accepted
- Date: 2026-12-21
- Deciders: the maintainer

## Context

The honeypot channel should say what it is: a trap for spam bots, where anyone who posts is banned. The bot keeps that notice
itself, so that it follows the settings and comes back when it is deleted. It should look good, be editable on the dashboard,
and count the bans.

- The channel is where raids happen, so work for the notice must never hold up a ban.
- Settings give no signal when they change ([ADR 0004](0004-settings-in-database.md)).
- A bot can't be hit by its own honeypot: messages of bots are skipped.

How it behaves is in [antispam.md](../antispam.md#honeypot-notice).

## Options

- **Where the work runs**: a goroutine of its own is a second copy of the action queue, and `logpost` is for log channels and
  neither reads nor deletes. Chosen: an item of low priority on anti-spam's queue.
- **Knowing the message again**: a scan of the channel at each start misses a notice that spam has pushed away. Chosen: a row
  with its ID.
- **Seeing a change**: a callback on settings would change core for one consumer. Reading the message again and again calls
  Discord for nothing. Chosen: compare the settings in memory every five seconds.
- **Layout**: in an embed the counter can only be a field or the footer. Chosen: Discord's component layout, with the counter
  as a button that can't be pressed.
- **Knowing what the message shows**: Discord rewrites IDs and media links, so what it returns can't be compared. Chosen: a
  hash of what was sent, in the row.
- **The count**: a counter kept beside the hits can differ from them. Chosen: counted from the hits, which are never pruned.
- **When to edit for the count**: an edit for each ban is one per raider. Chosen: a fixed wait after the first ban the card
  doesn't show.
- **Pinning** needs one more permission everywhere and posts a line of its own. Not needed, since the row finds the message.

## Decision

### 1. Settings

They belong to `antispam`: the switch, heading, text, picture, color, counter and where the count starts. An empty heading or
text means the default for the current action, in the server's language. A text someone wrote is used as written and doesn't
follow the action.

### 2. The card

One layout, and it pings nobody. The bot's own picture is uploaded with every post and edit, so no edit depends on a link that
expired. A card Discord refuses is a failed notice, never a plain text instead.

It has a fixed component ID, by which a scan knows it. Only text channels get one; a forum honeypot has none.

### 3. The reconciler

A job compares what is wanted with what was last settled, and queues **one item at a time** when they differ. The item is the
only writer of the message and its row.

- **A settled state makes no call**, however long it lasts. The message is read again only when it may have changed: its
  deletion, a new session of the gateway, or events the host dropped.
- **It has a route of its own on the queue**, so its failures never pause the deletes and its success never resumes them. Each
  of its calls has a few seconds only. Refused by a full queue, it comes back later and isn't counted as a dropped action.
- **It adopts before it posts.** A stop in the middle of a post may leave a message the bot has no row for. So without a row
  the item first looks for a card in the channel's newest messages.
- On a server that never had a notice, it also takes the bot's newest plain message there: a notice posted by hand. After
  that, a plain message is something else the bot said and is never touched. So the row stays when its message is gone.
- **A plain notice is edited into the card**, not replaced: two messages, or none, could be left by a stop in between.
- **The hash is cleared before an edit and written after it**, so an edit that was cut is made again.
- When the channel changes, the old notice is deleted first: it would promise a ban where there is none.
- **Retries are the notice's own**: a minute after a failure that may pass, ten after a refusal, at once when a setting
  changes.

### 4. Modes

- **Off** leaves a posted notice in place, and the mode control says so. Deleting it while the bot stops has no second try,
  and the running bot doesn't see a mode set by the CLI.
- **Shadow** changes nothing on Discord; it reads, and shows what it would do. It writes a row only for a message it adopts, so
  going On edits that one instead of posting a second.

### 5. Status

The notice's state is part of anti-spam's health, with the missing permissions by name where they are known. A refusal, a
deleted channel or a log channel as the honeypot degrades the module. A retry alone doesn't, and a forum only shows as
unsupported.

### 6. Permissions

`antispam` declares what the notice needs, whatever other modules declare: Send Messages, Read Message History and Attach
Files.

### 7. The counter

The number is a start value plus the server's hits whose ban went through. Shadow hits and failed bans don't count; a hit
whose row couldn't be written is missing for good.

**At most one edit in five minutes for the count.** A ban sets a time in memory and makes no call. So the card is about five
minutes behind, also in a raid of hundreds, and has the whole count at its end. After a restart the count is read anew.

### 8. The dashboard

The settings page shows the card as it is edited, with the default texts and the count from the server. Anti-spam's section is
separate from its module and there in every mode, because the notice is set up before anti-spam is switched on. A picture from
another site shows as its link: the page loads images from Discord only.

## Consequences

- The notice follows every setting without anyone touching it. Deleted by hand it comes back; to be rid of it, turn it off.
- A notice posted by hand with more than 100 newer messages after it isn't found, and a second one is posted.
- With Discord or the database down nothing is lost: what is wanted is in the settings.
