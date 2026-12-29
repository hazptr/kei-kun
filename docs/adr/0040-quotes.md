# 0040. Quotes

- Status: Accepted
- Date: 2026-12-25
- Deciders: the maintainer

## Context

Members like to post what someone wrote as a picture. That puts one member's words in public under their name, so the
member needs a say in it, and what a moderator deletes must not live on in a picture.

## Decision

1. **A quote goes where its message is**, never elsewhere, so nobody sees a message from a channel closed to them.
   What a picture would give away that Discord hides stays hidden: covered spoilers, and names of channels
   not everyone can see.

   **The starboard may show a quote** (amended 2026-12-29), as it may the message itself: only where whoever sees the starboard can read the quote's channel, under the
   author's name, and only for as long as the quote is there ([0042](0042-starboard.md) §1, §5).
2. **The author decides, afterwards.** They can remove any quote of them, and refuse others' quotes for good. Nobody
   can override that. Who tries to quote them gets the answer of any message that can't be quoted, not that they refused.
3. **A quote goes when its original does.** Every quote has a row. A deletion is stored first and then done until it
   works. After a new session, dropped events or a failed write, the bot asks Discord for the originals of the newest 100
   quotes, one a second. What is deleted during a gap is mostly recent, and the cost stays the same however many quotes there are.
4. **One quote a message**, by a unique row claimed before the public answer. The answer's ID is in the row before the picture is
   in the answer, so there is no moment at which a crash leaves a picture the bot doesn't know. A claim that isn't confirmed
   within a minute is taken back, quote and all.
5. **A module of its own**, Off or On. It draws with the shared cards ([cards.md](../cards.md#quotes)) in the server's look.
6. **Rows are kept for a year.** The button holds the IDs it needs, so removing works after that too.
7. ***Delete data* deletes the quotes of a member** and who they quoted, but not their refusal: without it others
   could quote them again.

## Turned down

- **Asking the author first**: the moment is over by the time they answer. Removing and refusing give the same say.
- **Only members who agreed**: nearly nobody could be quoted.
- **Everything in the button, no table**: a quote would outlive its original, and a message could be quoted over and over.
- **A cooldown or role setting**: Discord's Integrations page takes a command from members, roles and channels.

## Consequences

- *Remove* and *Don't quote me* take a quote off the starboard too. The starboard hears of the deletion as of any message's.
- A picture saved and posted again is out of reach, as a screenshot is.
- An edited original leaves its quote as it was; the author can remove it.
- After a year a quote no longer follows its original, and the message can be quoted again.
- A deletion missed for an older quote isn't noticed. Remove works.
- While the feature is Off nothing is deleted, not even the originals' quotes. On again, deletions that waited are done, and the newest 100 originals looked for.

No core architecture change.
