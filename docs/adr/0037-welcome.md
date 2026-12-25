# 0037. Welcome

- Status: Accepted
- Date: 2026-12-25
- Deciders: the maintainer

## Context

Staff want a message for each new member, with an embed, their name and their avatar. Tags have all of that: an editor, a preview, the
placeholders and the limits. What is left is when to post, and a raid, where one post and one ping per join is the wrong answer.

## Options

| | Options | Chosen |
|---|---|---|
| **A.** The message | 1. a tag, read through `tagtext` ([ADR 0023](0023-auto-responses.md) `autoresp-tag`). 2. an embed of its own: a table, an API and pages for one message | 1 |
| **B.** Which tag | 1. its ID, with a picker. 2. its name or an alias, a text setting | 2: typed once, and readable in the form, the history and the CLI |
| **C.** When | 1. at the join. 2. once the member can write: at the join, or when they accept the server's rules | 2: most accounts of a raid never get there |
| **D.** A raid | 1. post all. 2. one post for many. 3. skip past a limit | 3 |

## Decision

- A module `welcome` with a mode and two settings, the channel and the tag. It needs the tags module running, in any mode; its health
  says when it isn't.
- **Who**: a join that isn't pending, or a member update from pending to not pending. An update whose old state wasn't cached welcomes
  nobody: better one too few than one for a member of two years. Never a bot.
- **At most 10 in 10 minutes**, from a list of the last ten in memory, which also answers "welcomed just now". The place is taken in the
  handler, so joins at the same moment can't pass it, and given back when nothing was sent. Skipped ones are counted and not sent later.
- Its own queue (one worker, 10 items, a minute at most), so it never holds up moderation. The settings, the tag, the channel's
  permissions and the member are read when the post is sent; for a member who left there is none.
- Allowed mentions hold the new member alone, and only if the text mentions them.
- Nothing is stored: missed joins are not made up for, and welcomes stay when their member leaves.

## Consequences

Whoever may edit tags may edit the welcome. Whoever may edit the settings of Welcome may name any tag, also one whose *Allowed roles* leave
them out, unlike in auto responses ([ADR 0023](0023-auto-responses.md)): both are Staff by default, and the settings form knows no tags. A renamed tag shows as missing until the setting is changed.
