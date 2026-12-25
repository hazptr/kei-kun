# 0027. Fixed replies

- Status: Accepted
- Date: 2026-12-22
- Deciders: the maintainer

## Context

Members ask "any update on this?" about problems that are GitHub issues. The bot should answer before they ask: once an issue
that came up in a channel is done and the updated extension is out, it says so there. An issue closes when its change is
merged, but users get the new version later, so the reply waits for the extension index
([ADR 0017](0017-extension-index-service.md)).

Measured on a real repository, 500 closed issues against 130 publishes over 68 days:

- 385 were closed as completed, 23 of them by hand. Of the rest, 92 % could be tied to a publish by the names in the issue.
  About 3 of 222 checked were tied to the wrong extension.
- From closing to publish took 18 minutes at the median, and 44 hours at most.
- 7 of the 23 closed by hand had an update for another reason within three days.
- **Half of the fixes** came in a publish with more than 25 updates, where shared code was rebuilt.

GitHub's REST API doesn't say what closed an issue when it was a pull request. GraphQL does.

How it works in detail is in [github.md](../github.md#fixed-replies).

## Options

- **Tying an issue to an extension**: the changed files need a rule for each repository's layout, and a label is work for the
  maintainers. Chosen: the names in the issue, looked up among what a publish changed.
- **Knowing that it was fixed**: "closed as completed" alone is wrong for what was closed by hand. Chosen: what closed it,
  from GraphQL.
- **Large publishes**: ignoring them loses half the fixes. Always counting them lets a later rebuild "fix" whatever still
  waits. Chosen: they count only as the first publish after the closing.

## Decision

When in doubt the bot says nothing. A wrong "it's out" costs more than a missing one.

### 1. When something is out

The bot follows a closed issue only when a channel waits for it (§2).

| Closed as | What happens |
|---|---|
| completed, by a merged pull request or a commit | it waits for a publish |
| completed any other way, not planned, or a duplicate | nothing is said, and the dashboard shows why |

**Which extension** an issue is about comes from its form answer if that names exactly one, else from the one to three its
title names.

**A publish ties it** when it changed such an extension and can hold the change: it began after the closing, was logged an
hour or more after it, or spans only a few polls of the index. After downtime one set may hold weeks of updates, so a long
span proves nothing. A publish with more than 25 updates ties only as the first one after the closing.

These don't count, because they are signs of a broken or restored index, or leave open what is meant: a downgrade, a version
seen before, more than 25 removals or re-adds at once, and an extension that several repositories list. A removal counts only
when no repository lists the extension any more.

**An issue that is reopened starts over.** So a fix that didn't hold is announced again with its new version. An issue that
waits three days without a publish is given up.

### 2. Where someone waits

A channel waits for an issue when a member names it there by reference or link, or when the bot showed it as a hint in a
thread. Only channels picked for it count, and only from then on. A mention lasts 30 days.

- **Whom the reply may ping**, the first that applies: the owner of the forum post; the person a staff member answered with
  the issue; the author of the message. Never staff, a bot, or someone who only got a hint.
- **Naming an issue whose fix is out already** announces nothing.
- The step in the message chain only queues the mention. What is stored is the channel, the message and the person, never the
  text.

### 3. The reply

- **One message per channel** with everything that is due there, and one per channel in ten minutes. A publish that fixes six
  issues is one message.
- **Everything is checked again before the send**: that the issue is still closed as it was, that the extension is still
  listed at that version, and that the messages which asked still exist and still name the issue. Reading them again also
  covers what happened while the bot was down, which following Discord's events wouldn't.
- **A withdrawn version isn't the end**: the issue waits three more days for a newer one.
- **A ping is for one person once per closing**, at most five in a message, and only for who asked in the last 14 days and is
  still in the server. After a start the replies wait until the members are known.
- **A send isn't repeated**: the message's nonce is stored before it is sent, so after a crash the same message goes out with
  the same nonce, and Discord drops the second.
- **The text says that it is out, and never "fixed"**: many issues are requests.

| At sending | Result |
|---|---|
| sent, also in an archived thread | `sent` |
| Shadow, or the switch on Shadow | `trial` |
| the thread is locked, even where the bot could write | `locked` |
| the channel, or every message that asked, is gone | `gone` |
| missing permissions | `no_permission`, and the channel pauses |
| another refusal | `failed` |
| no clear answer | tried again, `expired` after 24 hours |

### 4. The switch

`github.fixed` is Off, Shadow or On, apart from the module's mode, because the matching has to be judged on a server's own
issues before it speaks. Shadow does everything but send and marks each reply as made, so turning it on sends nothing old. Off
records nothing and deletes what is stored.

### 5. Storage

- **`github`** keeps who waits, which messages asked and what became of each closed issue. Who asked is forgotten after 30
  days, though others keep naming the issue.
- **`extindex`** stores with each change set since when the index was known to be current, and the highest version it ever saw
  of an extension. Without the first nobody can say whether a publish could hold a change; without the second a restored index
  looks like a publish.

### 6. The page

*GitHub → Fixes* lists every closed issue that a channel waited for, with its state, the version and what became of each
channel. Staff judge the matching there and correct a wrong name with the ignored names. A channel the viewer can't see on
Discord isn't named.

## Consequences

- A channel hears once when what it asked about can be installed. What nobody asked about isn't announced.
- About 8 % of the fixes stay silent, since no extension can be tied to them.
- **Known limits**: an update published just before the merge can be taken for the fix. A version built from an older state
  can lack it. Extensions with similar names can be confused. A change that is reverted while its issue stays closed isn't
  noticed.
- The GitHub client has one GraphQL query, read-only, with the token it has.
