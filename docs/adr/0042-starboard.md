# 0042. Starboard

- Status: Accepted
- Date: 2026-12-26
- Deciders: the maintainer

## Context

A channel with the messages members liked best is a common wish. It repeats what someone wrote in another channel, so it
must not carry a message to people who can't read it where it is, or keep up what its author or a moderator took down.

## Decision

1. **Discord is asked for the stars each time.** The reaction events only say that a message is due for a look: the message, and who gave ⭐,
   read from Discord. Who starred is never stored. One look answers any number of stars, a lost event is made good by the
   next, and the author's own, bots' and new members' stars are left out on the spot. The members' cache says who is new or gone, so
   nothing is counted before it is filled, nor when an outage empties it during a look.

   **With any emoji** (a setting; ⭐ alone is the default) a star is a member who reacted, with whatever and however often. Discord gives a number for each
   emoji and none of the people, so the lists of who gave each are read, merged, and forgotten. The numbers bound the people: at most their
   sum, at least the highest. A list is read only while the outcome is open between the two, or the number shown is. A checksum of the numbers is
   kept with a post: the same numbers need no new count, so a restart costs a request a post. Each post keeps the rule it was posted by, as it
   does the stars it needed.

   **The bot's quotes** ([0040](0040-quotes.md)) are the only messages of a bot that go up (amended 2026-12-29). A quote is counted by its own reactions, age and channel, but it is
   the quoted member's: their star on it doesn't count, that of who made it does, and the post has their name. Which message a quote is of is asked through a function `main` hands over, only
   for one of the bot's own messages and only at a look, never at a reaction. Who wrote that message is what Discord says of it, so a quote whose original is gone isn't posted.
2. **Whoever sees the starboard by their roles can read the original.** The check compares the two channels' overwrites for every role, alone and with each
   role the source denies something. Two are enough: a role's allow beats every deny, and a deny only takes away what is given
   server-wide. It reads the gateway caches, asks nothing, and a test holds it to disgo's own calculation on random servers.
   It is the one feature that reads roles to decide what it does. It doesn't decide what a member may do, which stays with
   [access](0018-access-control.md). Overwrites of single members don't count: one member shut out of a channel by name would end the starboard for everyone.
   An age-restricted channel needs an age-restricted starboard.
3. **The post links to the pictures and copies none of them.** It is a container with a gallery, as a bot can't put a video in an embed. A CDN link without its
   parameters is renewed by Discord itself: tried on posts whose links had run out, also after an edit. It takes no Embed Links. What is a spoiler
   stays one; where a cut or a link could uncover it, the whole post is, or the picture is left out. What Discord flagged isn't posted.
   Nobody is pinged, said on edits too.

   **Custom emoji are copied** (amended 2026-12-29), to the bot's application. Discord turns an emoji the bot can't use into its name, and a picture or a link isn't in the line.
   An emoji of the application is, under any name and without a permission. Only those the bot can't use get a copy: not in its server, not available, or for some roles only.
   Discord's list of the application's emoji is the record, and there is no table: a copy is named after the emoji's ID, so one whose upload had no answer is found again and not made twice. When a copy was
   last used is only in memory; after a restart its age stands in, and at worst a popular one is made again. An application holds 2,000 emoji, so from 1,900 on one copy goes for each new one, never
   one used within the time a look has. The other 100 are for votes ([0022](0022-emoji.md)) and for the owner. A copy that can't be made holds up a post for 30 seconds at most and never
   the queue: the post goes out with the name.

   **With any emoji the head is the one given most**, by Discord's numbers, at no request. The one shown stays while it is tied for first, or two emoji would take turns at an edit each.
4. **The row comes before the post.** After a crash or an answer that never came, the bot looks for its link to the original in the 100 messages that followed
   there: found, the post is taken over; else it is sent again with the same nonce, which is in the row and which Discord takes once. Each posting has a nonce
   of its own: one of the original alone would, right after a deletion, get the deleted post back instead of a new one. For the same reason a post lost with
   a deleted starboard gets a new nonce. Only Discord says that the starboard is deleted, never the cache.
   **A message and its quote are never both up** (amended 2026-12-29): the row of a quote has its original's ID, and a unique index over that, or else the message's own, lets one of the two in, also when both are
   looked at at once. The other can go up at its next star once the first is off. A row that says *never again* holds for both, so a post staff deleted doesn't come back as a picture.
5. **A post goes with its original**, its stars (under half of those it needed, or it would come and go at the limit) and its channel, on a sure
   answer only: an event, or what Discord says. The stars are those under the message, not those that count: members leave all the time, and that takes no star back.
   **With any emoji** the same half is of the people under the message, whoever they are, and what decides is how many there are *at most*: those in the lists read, and one more for each reaction
   Discord counts that no list read accounts for. A post goes when even that is under half. The sum alone would keep one up on five emoji of one person; the
   people found alone would take one down whose list failed, was refused, came short or wasn't read. So a request that fails, an emoji Discord refuses to list and a number without its list all
   count for the post. The lists are read one after the other, and two who swap their emoji between two reads could be missed in both: a look during which the message got or lost a reaction decides
   nothing, the one after it does; nor is its number taken for settled. In doubt at most 40 lists of under 25 are read, all a message can have, so a doubt always ends.
   The row says that ⭐ needs none of such a post, and has the real number in a column of its own: a version that knows ⭐ alone would delete it after a rollback.
   A message answered with nothing in it is no answer: the bot gets that without the Message Content intent. The posts that are up are held in memory, where each edit and deletion is looked up.
   An event only decides there; the job stores the mark *to be deleted*, and then the queue deletes, on a worker looks don't use. So a crash or an
   outage of Discord loses nothing, and a deletion without the mark is staff's: *never again*. What was missed while away is made good by
   reading the originals again, the newest first and the rest slowly.
   **A quote's post goes with the quote** (amended 2026-12-29), and Quotes deletes that with its original: the two features don't call each other. A look asks for the original besides, for one that went while Quotes was Off or more than a year after the quote.
   The original's ID stays in the row, as Quotes forgets its own after a year and the post doesn't go for that.
   A closed channel is judged by who the starboard is open to, not by every role as in 2: a *not in #general* role would empty the board.
   Nor may one slip in the permissions: its posts go only after 10 minutes, with a warning in Health from the start. One the bot can't see
   waits 24 hours, as that says nothing of the members. Since when it is closed is stored, or a bot
   restarted every day would never get there. A restart, a new session or a gap in the caches says nothing: after it the channel must be found closed for 10 minutes again,
   and only finding it open ends the wait.
   An edit is told by a checksum of what the post shows, which keeps no text and spares the edits that change nothing.
   It is of the original text, never of the copies, so that a new copy is no edit. The head and a mark for custom emoji are in it only where there are any: the posts of the version before that
   lacked them are edited once, and no others. While a copy is missing that may still be made, the checksum says which. A later look tries again, and edits only for a copy the post lacked.
6. **Limits instead of rules against farming.** At most 10 new posts an hour, messages of the last 30 days, one look in 30 seconds a message, 2,000 messages
   waiting. With any emoji every reaction in the server makes its message due, so besides: 20 lists for a number, and a longer rest after many. Posts are looked at first and have places
   of their own, so none that must go waits for new messages. There is no budget of requests: two looks run at a time and each asks one thing after the other, which reaches the 50 a second Discord allows a bot only if an answer took 40 ms. Stars give no XP, role or ranking, so there is nothing to win.
7. **Staff take a post off by deleting it.** No command, no capability of its own.

## Turned down

- **Discord's forward as the post**: it names no author, holds no number, and can't be changed when the original is.
- **Uploading the pictures**: a copy would outlive its original. The links work.
- **A shared service or a table for copied emoji**: one feature uses them, and a table could only differ from Discord's list.
- **Counting the events in the database**: a row for each star with who gave it, and wrong after every outage.
- **Only what @everyone can read**: fails on servers that open after a check, and misses a role a channel is closed to.
- **New quotes while Quotes is Off**: their *Remove* and *Don't quote me* do nothing then, so the starboard would spread a picture its author can't take back. Those that are up stay.
- **A second table or a shared package for quotes**: the starboard needs one ID of a quote, and only when it looks at one.
- **Several boards, a list of emoji that count, a ranking, random posts**: nobody asked for them.
- **Counting people from the events**: they say who reacted, but not to what was there before the bot started or while it was away.
- **The sum of the reactions as the number**, with any emoji: three friends with five emoji each would fill the board.

## Consequences

- The number can be lower than the one under the message.
- Stars given while the bot is away count with the message's next star.
- Stars cost requests: 2,000 on a busy day are under 10,000 of them, one every 9 seconds. With any emoji an estimate is 3,900 reads in a busy hour, 65 a minute, against 340 with ⭐ alone:
  for an invented hour with reactions on 800 messages (`TestBusyHour`), not a measured one.
- What an old post shows whose copy was deleted isn't documented by Discord. It gets a new copy when it is next edited.
- A new post waits up to 30 seconds for its emoji. When the bot stops meanwhile, it isn't made, and the message waits for its next star.
- A copy somebody deletes in the Developer Portal is missed after a restart, or once the list is read again.
- With any emoji the number can be too low where hundreds gave many emoji, and one swap that leaves all of Discord's numbers as they were isn't counted until they change.
- A post whose original is deleted while the bot is away stays up until the bot is back and has come to it: seconds for the newest, hours for the oldest.
- When a private starboard is opened, or a channel is closed, the posts from there can be read for 10 minutes more, or a day where the bot has no access of its own.

No core architecture change. Emoji use brought the reaction events and their intent ([0022](0022-emoji.md)).
