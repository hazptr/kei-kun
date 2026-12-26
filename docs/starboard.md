# Starboard

Package `internal/starboard` ([ADR 0042](adr/0042-starboard.md)). Messages that get enough ⭐ are shown in one channel. The
module is Off by default ([configuration.md](configuration.md#modules)).

## On the starboard

About 5 seconds after a message has enough stars, the bot posts in the starboard channel: the number of stars, the
message's channel and date, **Open** (a link to it), the author's name, the text, and up to 10 pictures and videos. Nobody is pinged. Other
files are named only. Text over 3,500 characters is cut.

The number follows within 30 seconds, for a post older than an hour within 10 minutes. An edit of the original shows
with the next change of the number.

## Which stars count

⭐ only, normal and super reactions; who gives both counts once. Not those of the author, of bots, of members who left, and of
members who joined less than 24 hours ago. So the starboard can show fewer than there are under the message. More than
1,000 read `1,000+`.

## Which messages

- **Members' messages** with a text, a picture or a video, replies too. Not: bots, webhooks, forwards, polls, Discord's notices, and messages that
  are only a sticker, a voice message or a file.
- **At most 30 days old.** What is up keeps its number however old it gets.
- **From text, announcement, forum, media, voice and stage channels**, and their threads and posts. Not from private threads, the starboard itself
  or an ignored channel, nor from threads under those.
- **A picture or video by link** (an image, a GIF) is shown; any other link stays a link.
- **Not with a picture Discord flagged** (explicit, gore, self-harm).
- **At most 10 an hour.** One held back is posted when it gets another star.

### Channels left out

A message is shown only if everyone who sees the starboard by their roles can read its channel: View Channel, Read Message
History, and Connect for a voice or stage channel. One role that sees the starboard and not the channel is enough to leave it out, and so are two roles
together. Not counted: permissions given to or taken from a single member, and bots' roles.

Also left out are age-restricted channels, unless the starboard is age-restricted too, and channels the bot can't read or doesn't see.

The settings page names them, under *Ignored channels*: `Channels left out: #staff, #archive`. A viewer sees only those they can see in
Discord.

### Spoilers

`||text||` and pictures sent as a spoiler stay covered. The whole post is a spoiler when its channel is one members opt in to see, and when
a text with `||` had to be cut. In a text with `||` no picture of a link is shown: the link may be what is hidden.

## Taking a post off

Delete the bot's post, like any message. Its original isn't posted again: the bot notices when the original's number
changes next.

The bot doesn't delete posts itself: one stays when its original is deleted, loses its stars, or its channel is closed.

## Setting up

1. Make a channel members can read and can't write in.
2. Set it as *Channel* on the dashboard's **Starboard** page, and check *Channels left out*.
3. Turn Starboard on and restart ([modes](dashboard.md#modes-and-the-restart)).

| Setting | |
|---|---|
| *Channel* | A text or announcement channel. Without one nothing is posted. In another one new messages are posted there, and the old posts stay |
| *Stars needed* | 1 to 50, 5 by default. For new posts |
| *Ignored channels* | At most 25; nothing from them, nor from their threads |

The bot needs View Channel, Send Messages and Read Message History, all in its invite. A voice channel also takes Connect: where the
bot may not join, it is left out.

## Modes

- **Off**: nothing is counted, and what is up stays. Messages that got their stars meanwhile aren't posted later, unless they get another one.
- **Shadow**: counts and checks as On does and posts nothing. The [shadow log](shadowlog.md) gets an entry a message, with its stars.

## Health

*On the starboard* is how many are up. Degraded:

| | |
|---|---|
| `No channel`, `Channel deleted` | Pick one |
| `Missing: Send Messages.` | What the bot lacks in the starboard channel |
| `Last post refused` | Discord refused it; the next one that works clears this |
| `Limit reached: 10 posts an hour` | Messages were held back within the hour |

Technical: *Stars skipped* are those on a message past the 2,000 that wait at once. They count with its next star.

Counting starts once 95% of the server's members are cached, or members would count as gone. After a restart, a star that was given
less than 5 seconds before it, or while the bot was away, counts with the message's next one.

A post whose answer was lost is looked for among the last 100 messages of the starboard before anything is posted, so there is no
second one.

## Privacy

- **Stored**: which messages are up, with their author, channel and number of stars, while they are; of one taken off, that it was, until the message is
  30 days old. Never who starred, the text, a name or a picture. Pictures are shown by their link.
- **[Delete data](dashboard.md#delete-data)** takes the author out of these rows, and their messages are never posted again. The posts that are up stay.
- The log has message and channel IDs, never text or members.
