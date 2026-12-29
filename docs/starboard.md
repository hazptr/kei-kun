# Starboard

Package `internal/starboard` ([ADR 0042](adr/0042-starboard.md)). Messages that get enough ⭐, or enough
reactions with any emoji, are shown in one channel. The
module is Off by default ([configuration.md](configuration.md#modules)).

## On the starboard

About 5 seconds after a message has enough stars, the bot posts in the starboard channel: the number of stars, the
message's channel and date, **Open** (a link to it), the author's name, the text, and up to 10 pictures and videos. Nobody is pinged. Other
files are named only. Text over 3,500 characters is cut.

Custom emoji in the text show as they do in the original, animated ones too, wherever they are from. One the bot can't use itself, because it is from another server
or only for some roles, is shown by a copy the bot makes among the emoji of its own application:

- **At most 20 different ones a post**, the emoji before the number included. The others show as `:name:`.
- **One that can't be copied** (deleted, too large, Discord fails) shows as `:name:` too. If that may pass, a later look at the post tries again, and edits it once it has the copy. One that fails three times while
  others work is left until the next restart.
- **Copies are shared by all posts.** Discord allows an application 2,000 emoji. From 1,900 on, those of [votes](emoji.md) and your own included, the copy used longest ago is deleted for each
  new one. Emoji others added to the application are never touched. A post whose copy was deleted gets a new one when it is next edited. What it shows until then is up to Discord.

The number follows within 30 seconds, for a post older than an hour within 10 minutes, and with many emoji under the message more slowly ([below](#any-emoji)). An edit of the original shows after about
5 seconds, with the same limits.

## Which stars count

⭐ only, normal and super reactions; who gives both counts once. With *Reactions* on *Any emoji* every emoji counts, custom ones of other servers too, and
**a member counts once**, however many they give. The number is then the number of members, whatever they gave, and before it
is the emoji given most instead of ⭐.

Not those of the author, of bots, of members who left before, and of
members who joined less than 24 hours ago. The number on a post doesn't fall when somebody leaves. So the starboard can show fewer than there are under the message. More than
1,000 read `1,000+`.

### Any emoji

Discord says how often each emoji was given, not by how many people; who gave one is a request for each 100. So the bot asks only where it matters:

- **Too few reactions** for *Stars needed*, all emoji together: nobody is looked up.
- **A new message**: until enough members are found, or the reactions left can't make it enough. Then on, for the number.
- **The number** is of what 20 requests say, the most given emoji first. A normal and a super one are two, and more than 100 people on one take more than one. Where that isn't enough the
  post can show somewhat fewer. It doesn't fall for that.
- **After** a look with more than 3 such requests the message rests 10 seconds for each: 200 for 20.
- **Two messages at a time**, those that are up first, then the others in turn. One that waits for more than 10 minutes shows in [Health](#health).
- **An emoji Discord refuses to list** is left out of the number. It still counts for a post that is up, so that doesn't go for it.

The **emoji before the number** goes by Discord's numbers, normal and super reactions together, those of bots and the author too. It changes when another one is given more often, not in a tie. A new
post takes ⭐ in a tie, else the one that was there first. A custom one that can't be copied is ⭐.

## Which messages

- **Members' messages** with a text, a picture or a video, replies too, and the bot's [quotes](#quotes). Not: other messages of bots, webhooks, forwards, polls, Discord's notices, and messages that
  are only a sticker, a voice message or a file.
- **At most 30 days old.** What is up keeps its number however old it gets.
- **From text, announcement, forum, media, voice and stage channels**, and their threads and posts. Not from private threads, the starboard itself
  or an ignored channel, nor from threads under those.
- **A picture or video by link** (an image, a GIF) is shown; any other link stays a link.
- **Not with a picture Discord flagged** (explicit, gore, self-harm).
- **At most 10 an hour.** One held back is posted when it gets another star.

### Quotes

A [quote](quotes.md) the bot made is starred like a message of its own, with its own reactions, date and 30 days, and the rules for channels are for the channel it is in. The post shows the picture under
the name of the **quoted member**, and **Open** leads to the quote. The quoted member's reactions don't count; those of who made the quote do.

- **A message or its quote, never both**: the first one up stays. The other can go up at its next star once that post is gone, but not when staff deleted it.
- **Only while Quotes is On** does a new quote go up. Those that are up stay and keep their number.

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

Delete the bot's post, like any message. Its original is never posted again, nor a quote of it, and there is no undo. For a quote it is the same the other way round.

## When a post goes by itself

| | | More stars post it again |
|---|---|---|
| Its stars were taken back or cleared | When the message has fewer than half of the stars it needed when it was posted: of 5, at 2. With any emoji: when fewer than half as many people have a reaction there | yes |
| Its original is deleted, by anyone, or with its thread or channel | At once | – |
| It is a quote, and that goes: *Remove*, *Don't quote me*, or the quoted message is deleted | Once Quotes has deleted the quote, within seconds. While Quotes is Off, or a year after the quote, the bot finds a deleted original when it next looks at the post | – |
| Its original is edited until nothing can be shown, or Discord flags a picture in it | After about 5 seconds | yes, once it can be shown |
| Discord flags a picture in the post itself | At once | no |
| Its channel is closed to people who see the starboard | See below | yes, once it is open |
| The author's data is deleted (*Delete data*), for a quote the quoted member's | Within a minute; while Starboard is Off, when it next runs | no |

With any emoji people are counted whoever they are: who left, and bots, keep a post up as their ⭐ does. Where the bot can't read who gave an emoji, or the reactions change while it
reads, it takes them for more people, and the post stays until a look is sure.

A post stays when its author or those who gave the stars leave, and when its channel becomes an ignored one. When the starboard itself is deleted, its
posts are gone, and their messages can be posted in the next one.

**Closed channels.** Once a minute the channels of the posts are compared with the starboard. If @everyone sees the starboard and can't read
a post's channel any more, it is closed. For a starboard not everyone sees, it is each role that sees it. A channel that became age-restricted
while the starboard isn't is closed too. A role that is only kept out of a channel stops new posts from it; the old ones stay.

New posts from a closed channel stop at once. Those that are up go when it has been closed for **10 minutes**, the newest first, one a
second, until none is left or the channel is open again. A channel the bot can't see itself says nothing about the members: there it takes **24 hours**. That
is also so for a channel closed to everyone that the bot has no access to of its own.
Meanwhile Health says how many posts go and when, and opening the channel, or letting the bot see it, undoes it: found open once, a channel waits from the start when it is closed again. The wait goes
on over restarts and outages, but after each the channel must be seen closed for 10 minutes before a post goes. Nothing goes while the bot isn't connected. While a channel is closed its posts aren't updated; when it opens they are.

**Not on a guess.** A post goes only after an event or an answer of Discord that says so, never because a channel, a member or the original
couldn't be read, nor because Discord answers a message without its content (the Message Content intent is off). So a message
edited down to a sticker keeps its post. A deletion Discord fails is tried until it is done.

**After a restart** the originals of the newest 500 posts of the last 30 days are read again, one a second, for what happened
meanwhile; then all others, one every 5 seconds, so 7,000 posts take ten hours. The same follows a lost connection to Discord that missed events. The
older ones then go on where they were.

A post staff delete while the bot is away is noticed when the bot next changes or deletes it. Its original isn't posted again either. In a flood of messages an
edit can be missed: the post shows it at the next star, edit or restart.

## Setting up

1. Make a channel members can read and can't write in.
2. Set it as *Channel* on the dashboard's **Starboard** page, and check *Channels left out*.
3. Turn Starboard on and restart ([modes](dashboard.md#modes-and-the-restart)).

| Setting | |
|---|---|
| *Channel* | A text or announcement channel. Without one nothing is posted. In another one new messages are posted there, and the old posts stay |
| *Reactions* | *Only ⭐* (default) or *Any emoji*, each member once. For new posts: one that is up keeps counting as it was posted |
| *Stars needed* | 1 to 50, 5 by default: how many members. For new posts |
| *Ignored channels* | At most 25; nothing from them, nor from their threads |

The bot needs View Channel, Send Messages and Read Message History, all in its invite. Pictures don't need Embed Links, nor custom emoji Use External Emojis. A voice channel also takes Connect: where the
bot may not join, it is left out.

## Modes

- **Off**: nothing is counted, and what is up stays. On again, the bot reads the originals as after a restart. Messages that got their stars meanwhile aren't posted later, unless they get another one.
- **Shadow**: counts and checks as On does, posts nothing, and leaves the posts of an earlier run as they are. The [shadow log](shadowlog.md) gets an entry a message, with its stars; a message and its quote get one together, and a quote's is the quoted member's.

## Health

*On the starboard* is how many are up. Degraded:

| | |
|---|---|
| `No channel`, `Channel deleted` | Pick one |
| `Missing: Send Messages.` | What the bot lacks in the starboard channel |
| `Last post refused` | Discord refused it; the next one that works clears this |
| `Limit reached: 10 posts an hour` | Messages were held back within the hour |
| `1,200 messages wait to be counted` | For more than 10 minutes: more messages get reactions than the bot looks up. They are counted later |
| `Channel closed: 30 posts go in 10 min` | Members who see the starboard can't read that channel any more. Open it to keep the posts, see [above](#when-a-post-goes-by-itself) |
| `Channel hidden from the bot: 30 posts go in 1 d` | Give the bot View Channel there to keep them |
| `Deleting 30 posts of closed channels` | The wait is over |
| `Posts not removed` | One has waited 15 minutes to be deleted, for example because the bot can't see the starboard it is in |

Technical: *Reactions skipped* are those on a message past the 2,000 that wait at once. They count with its next one. Posts have 500 places of their own.

Counting starts once 95% of the server's members are cached, or members would count as gone. After a restart, a star that was given
less than 5 seconds before it, or while the bot was away, counts with the message's next one.

A post whose answer was lost is looked for among the 100 messages that followed in the starboard before anything is posted, so there is no
second one.

## Privacy

- **Stored**: which messages are up, with their author, channel, number of stars a checksum of what is shown (to tell an edit) and, with any emoji, one of how often each emoji was given (to tell a change), while they are; of a quote also which message it is of; of one taken off, only that it was, until the message is
  30 days old. Never who reacted or with what, the text, a name or a picture. Pictures are shown by their link.
- **Copied**: custom emoji the bot can't use itself, to its application, under the name `star_` and the emoji's ID. Nothing says who used one, or where.
- **Read** and not kept: which messages get reactions, and who gave them.
- **[Delete data](dashboard.md#delete-data)** takes the author out of these rows and their posts off the starboard. Their messages that were on it are never posted again. Quotes of them count as theirs, also with Quotes Off or after the year it knows its quotes for.
- The log has message and channel IDs, never text or members.
