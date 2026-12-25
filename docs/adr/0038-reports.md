# 0038. Reports

- Status: Accepted
- Date: 2026-12-25
- Deciders: the maintainer

## Context

Members need a way to tell staff about a message or a person without others seeing it. Such reports are
few, and staff read and handle them in Discord.

## Decision

1. **A module of its own**, Off or On. Its commands are public and registered at start, so inside Moderation every
   server with Moderation On would show them. It needs nothing of Moderation.
2. **The post is the record**: no table. The bot finds a message's post by its *Message* button among the channel's
   last 100 messages and reads the reporters back from it, so a restart loses nothing. The post must also show the text and files the
   message has now: otherwise its author could wait for *Done* on a harmless text, edit it, and never be reported again. A changed message
   gets a post of its own. Names, embeds and the files' signatures are left out, since they change by themselves. *Done* is the button's absence. Every
   change of a post runs under one lock and reads the post first.
3. **The message is copied when the command is picked**, from what Discord sends with it, and kept in memory
   until the form comes back. Editing or deleting it meanwhile hides nothing.
4. **Who can read the channel can't be reported through it**: they would see who did it. It goes by the
   channel's permissions, not a list of staff roles. For the same reason nothing is sent while @everyone can read it, and
   the channel is a protected setting. This is checked last, right before the post, for a report may have waited.
5. **Only *Done* and links**: a timeout or a ban needs a length or a reason, its checks and an answer when it
   fails. The member's page and the commands have them.

## Turned down

- **A typed command**: everyone would see the report and who made it.
- **A list on the dashboard**: it needs the table, for posts staff read in Discord anyway.
- **Copying files**: Logging does it where it is wanted.

## Consequences

- An edit past what the post shows (2,800 characters, 5 files) isn't noticed.
- Past 100 newer messages, another report of a message makes a second post.
- Deleting the post deletes the report. *Delete data* doesn't reach the posts.
- A member is counted before Discord is asked about anyone, so opening a form counts as a report.
- The limits and waiting copies are gone after a restart.

No core architecture change.
