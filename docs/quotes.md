# Quotes

Package `internal/quotes` ([ADR 0040](adr/0040-quotes.md)). A member posts a message as a picture, in its
own channel. The module is Off by default and has no Shadow mode ([configuration.md](configuration.md#modules)).

## Quoting

Right-click or long-press a message → Apps → *Quote*. Open to everyone. The picture has the text, name, avatar and
`@username` of the author ([cards.md](cards.md#quotes) has what is drawn and how), and two buttons, **Original** and
**Remove**. Nobody is pinged. Its description for screen readers is the text, with `[spoiler]` for what is covered.

Refusals are private:

| Answer | When |
|---|---|
| `Already quoted.` | Once a message, for a year, also when the quote was removed. **Show** leads to a quote that is up |
| `Too soon. Try again <time>.` | One quote a minute by a member and one per 15 seconds in a channel, besides the cooldown of [Post here](commands.md#post-here). Refusals the bot can't tell at once count too: already quoted, the author refuses, or found while drawing. A failure doesn't |
| `Can't quote this.` | The author refuses quotes or left the server; a bot, a webhook or a notice of Discord's; the message was just deleted |
| `No text to quote.` | Only files, stickers, a poll, spoilers or a forwarded message |
| `Can't draw this text.` | A letter, digit or sign no font has: without it the text would say something else |
| `Not in this channel.` | An ignored channel, or the member or the bot can't write there |
| `Failed. Try again.` | Discord or the bot failed; nothing stays in the channel |

- **Threads, forum posts, voice chats, private and age-restricted channels** work: the quote stays where the message is.
- **A mentioned channel** is `#unknown` unless everyone can see it.
- **A reply** is quoted without the message it answers.

## On the starboard

A quote with enough stars goes on the [starboard](starboard.md#quotes), under the author's name, if it is On and shows messages of that channel. The post goes with the quote, so *Remove*, *Don't quote me*
and deleting the original take it off too. A year after the quote the bot finds a deleted original only when it next looks at the post.

## Removing

**Remove** works for the author and for who made the quote; others get `Not allowed.` Staff delete a quote like any message.
Either way the message can't be quoted again.

**A quote goes when its original does**: deleted by anyone, purged, or by a ban that deletes messages. A ban that leaves the messages leaves
their quotes. An edit changes nothing. After a restart, a lost session or a database failure the bot asks Discord for the
originals of the newest 100 quotes, one a second, and deletes the quotes of those that are gone. A deletion it missed for an older quote
isn't noticed; Remove works.

A deletion Discord fails is tried again each minute; one it refuses, because the bot can't see the channel, each hour.
Health shows them as *Quotes to remove*, and is Degraded once one waited for 15 minutes.

## Refusing

**Don't quote me**, under the answer to Remove and in `/quotes`, stops others from quoting the member and removes the
quotes others made of them. Quoting oneself still works. **Allow quotes** in `/quotes` takes it back; the
removed quotes don't return.

To stop a member from quoting others, switch *Quote* off for them or a role under Server Settings → Integrations → the bot.

## Setting up

Turn Quotes on and restart ([modes](dashboard.md#modes-and-the-restart)). *Ignored channels* (`quotes.exempt_channels`)
takes up to 25 channels in which nothing is quoted, nor in their threads. The colour and background are the
[cards'](cards.md#appearance).

The bot needs View Channel, Send Messages, Send Messages in Threads, Attach Files and Read Message History, all in its invite.

While Quotes is Off the quotes stay up, their buttons do nothing, and no quote is removed. No new one goes on the starboard. Turned on again, the bot
deletes what waited and looks for the originals of the newest 100.

## Privacy

- **Shown**: the picture, in the message's channel and, with enough stars, on the [starboard](starboard.md#privacy).
- **Stored**: which message was quoted, its channel, its author, who quoted it and the ID of the quote, for a year; and who refuses quotes,
  until they allow them again. Never the text, a name or the picture.
- After the year a quote stays up and Remove still works, but it no longer goes with its original. *Don't quote me* and *Delete data* reach the quotes
  of the last year only; an older one goes with its Remove button.
- **[Delete data](dashboard.md#delete-data)** deletes the quotes of the member from Discord, when Quotes is Off as soon as it is on
  again. For quotes they made of others the bot forgets who made them; Discord still shows it above the picture, and *Remove* still works for them. That they refuse quotes stays.
- The log has channel, message and quote IDs, never text or members.
