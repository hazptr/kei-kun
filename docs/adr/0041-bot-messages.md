# 0041. Bot messages

- Status: Accepted
- Date: 2026-12-26
- Deciders: the maintainer

## Context

Staff want to post an announcement or a set of rules as the bot, once, in a channel of their choice, and change it later.
Stickies move, and tags need a caller.

## Decision

1. **A module of its own**, `botmsg`, Off or On, with one page on the dashboard. A message is a text, an embed or both.
2. **Nobody reaches further through the bot than themselves.** Its capability opens the page, and Discord decides the channels:
   those where the sender has View Channels and Send Messages. The same holds for the list, edits and deletions.
   One function decides it.
3. **The row comes first.** The form makes the ID, the row is stored, Discord is asked with a nonce made from the ID, and the message's ID goes into
   the row. The same press twice is one message; one changed in between is refused, not dropped. A clear refusal takes the row out.
4. **No answer is said, not guessed.** Such a message is *Not confirmed*. Nothing sends it again by itself; a person does, and
   the bot first looks whether it is there.
5. **Nothing pings by accident.** A mention in the text or the embed pings nobody. One role can be picked, by who could ping it there
   themselves, and the dashboard asks before each sending. @everyone and @here can't be, and an edit never pings.
6. **A row lives as long as its message.** Deleted on the dashboard or in Discord, both go. When a channel is deleted the rows
   stay, so the texts can be copied: by who sent them, the owner and Administrators, as the channel may have been private.

## Turned down

- **A command**: a modal has no preview and no room for an embed's parts.
- **Everyone with the capability writes everywhere**: a helper could post in a channel closed to them, in the server's name.
- **The action queue**: the sender waits for the answer anyway, and wants the refusal in the form.
- **Webhooks with another name and picture**: members couldn't tell who speaks.
- **Threads and forum posts**: left out until someone needs them.

## Consequences

- One change at a time in the whole bot: a slow Discord call holds the next sender up, for at most 12 seconds.
- *Send if missing* reads the first 100 messages from the attempt on. Only where that many come within seconds is one missed, and
  then posted twice.
- Deletions missed while the bot was away are noticed at the next edit or deletion.

No core architecture change.
