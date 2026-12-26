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
2. **Whoever sees the starboard by their roles can read the original.** The check compares the two channels' overwrites for every role, alone and with each
   role the source denies something. Two are enough: a role's allow beats every deny, and a deny only takes away what is given
   server-wide. It reads the gateway caches, asks nothing, and a test holds it to disgo's own calculation on random servers.
   It is the one feature that reads roles to decide what it does. It doesn't decide what a member may do, which stays with
   [access](0018-access-control.md). Overwrites of single members don't count: one member shut out of a channel by name would end the starboard for everyone.
   An age-restricted channel needs an age-restricted starboard.
3. **The post links to the pictures and copies none.** It is a container with a gallery, as a bot can't put a video in an embed. A CDN link without its
   parameters is renewed by Discord itself: tried on posts whose links had run out, also after an edit. What is a spoiler
   stays one; where a cut or a link could uncover it, the whole post is, or the picture is left out. What Discord flagged isn't posted.
   Nobody is pinged, said on edits too.
4. **The row comes before the post.** After a crash or an answer that never came, the bot looks for its link to the original in the starboard's last 100
   messages: found, the post is taken over; else it is sent again with the same nonce, which is in the row and which Discord takes once. Each posting has a nonce
   of its own: one of the original alone would, right after a deletion, get the deleted post back instead of a new one. Only Discord says that the starboard
   is deleted, never the cache.
5. **A post goes with its original.** The table holds what that takes: the original's channel and its parent, the stars it needed, and the marks
   *to be deleted* and *never again*. The deletions are a change of their own; until it is in, the feature isn't meant to be On in production.
6. **Limits instead of rules against farming.** At most 10 new posts an hour, messages of the last 30 days, one look in 30 seconds a message, 2,000 messages
   waiting. Stars give no XP, role or ranking, so there is nothing to win.
7. **Staff take a post off by deleting it.** No command, no capability of its own.

## Turned down

- **Discord's forward as the post**: it names no author, holds no number, and can't be changed when the original is.
- **Uploading the pictures**: a copy would outlive its original. The links work.
- **Counting the events in the database**: a row for each star with who gave it, and wrong after every outage.
- **Only what @everyone can read**: fails on servers that open after a check, and misses a role a channel is closed to.
- **Other emoji, several boards, a ranking, random posts**: nobody asked for them.

## Consequences

- The number can be lower than the one under the message.
- Stars given while the bot is away count with the message's next star.
- Stars cost requests: 2,000 on a busy day are under 10,000 of them, one every 9 seconds.

No core architecture change. Emoji use brought the reaction events and their intent ([0022](0022-emoji.md)).
