# 0044. Status updates

- Status: Accepted
- Date: 2026-12-30
- Deciders: the maintainer

## Context

Servers that support an app keep a channel with what is known to be broken and what to do about it. Written by hand, it is a small
set of posts that stay true until they are deleted, edited in place and linked to each other. On one server, 13 posts in nine months:

- 8 are about extensions, 1 to 16 each; 8 were edited later; all of the staff's were published to following servers; the longest has 1,939 characters.
- **Members don't see them.** 17 people named an extension with such a post in five days of support.
- **Typed versions go stale**: both posts that name one were wrong. **Typed names too**: one post misspells the extension it is about.

Members already get [issue hints](0011-github-issues-and-references.md) when they name an extension, but only if it has an issue.

## Options

- **Who writes in the channel**
  1. Staff, and the bot reads their posts: names in a text are unreliable, and a long post has no short answer.
  2. The bot, from the dashboard or a command. Chosen.
- **Where it lives**
  1. Bot messages ([ADR 0041](0041-bot-messages.md)) with extensions added: publishing, ending and a line of the bot's own on a form for any message.
  2. A module of its own. Chosen.
- **Who answers in support**
  1. A chain step of its own: two cards for one question, and a second set of limits and image reading.
  2. A module `hints` taken out of `github`: hints also feed [fixed replies](0027-fixed-replies.md), so it is a larger move that nothing needs yet.
  3. The issue hints, which read the updates from a shared service. Chosen.

## Decision

### 1. An update

Module `updates`, Off or On. No Shadow: a post goes out when a person presses a button, and hints have a Shadow of their own.

| Field | |
|---|---|
| Title | 1 to 100 characters |
| Text | with the title and the last line at most 2,000 UTF-16 units |
| Extensions | 0 to 30, picked from the extension index |
| Other names | 0 to 10, typed, for what isn't listed. A listed extension's name, or one too short to match, is refused |
| Short answer | required with an extension or a name, at most 300 characters |
| Publish | to following servers, in an announcement channel only; on by default |

- **States**: draft, up, ended. At most 50 up and 50 drafts; a draft stays until it is posted or discarded, as texts may be prepared long before.
- **Editing** changes the post in place, so links to it hold. It tells nobody anew.
- **Ending** stops the hints first, then deletes the post; the text stays. *Post again* makes a new message. When another update
  links to the post, *End* names it first.
- **Nothing ends by itself.** A new version doesn't prove a fix: most are rebuilds of everything ([ADR 0030](0030-follows.md)).

### 2. The post

Text, not an embed: `## <title>`, the text, and a last line of the bot's: `-# Updated <date> · <extension> <version>`. It pings nobody.

- **The last line** has the versions of up to 3 extensions. Room for longer versions is reserved. A version is shown once all repositories list
  the same one; until they agree again after a publish, the one shown stays. A new version is no change of the update: it doesn't move the date or
  cause a conflict. Nor is a new name of an extension.
- **The row is what should be, the post what is.** A change is stored first, then the post is brought in line. The row keeps the body as last sent: of a
  new post it is stored before the call, so that the look finds it, of an edit only once Discord confirmed it. One job
  compares the two and does what is left: an edit, a publish, a delete. So a crash between the two steps is finished after the start, and an old text
  never comes back over a new one. Requests and the job take turns, for each post and not for a batch.
- **Sending** follows [ADR 0041](0041-bot-messages.md) §3 and §4, with three differences:
  - After a clear refusal the update is a draft again, or ended, with its text. A refused *Send if missing* leaves it *Not confirmed*, with the reason: the first
    try may still arrive.
  - Each *Post* and *Post again* has a nonce of its own, stored first; sending a *Not confirmed* post again keeps it. With one per update, Discord could answer *Post again* with the deleted message.
  - The look for an unconfirmed post compares with the body as sent, not with one made anew.
- **Ending** keeps the message's ID until the delete is confirmed. Until then the page shows *Removing* and *Post again* is refused. A *Not confirmed* post is looked
  for first.
- **Publishing** is a second call. Discord takes 10 an hour in a channel: past that it is tried again, and the update shows *Not published yet*. "Already
  published" (40033) counts as published.
- **Rate limits**: publishing and the job's edits use the client that doesn't retry, and wait as long as Discord says, 30046 (edits of old messages) included.
- **Post gone**: a delete event of a post's ID or its channel's, and after a start, a new session or dropped events a look for each post by its ID. Only Unknown
  Message and Unknown Channel mean gone; missing permissions or an outage don't. Then hints stop and *Post again* is offered.
- **Another channel in the settings** is for new posts. Those that are up stay and can be edited.
- **Off**: nothing is sent, edited or deleted. Posts stay. Drafts can be written, all else on the page is refused and left out.

### 3. Writing one

- **`/update new`** takes up to 3 extensions, completed while typing, then opens a modal: title, text, short answer, and the extensions as a preselected list. A
  custom ID has no room for them, and a row made before the modal would stay for each one dismissed. The modal makes a draft and shows it privately, with *Post*, *Edit* and *Discard*.
- **`/update edit`** opens the modal filled in and saves at once. It takes up to 3 extensions as `/update new` does (amended 2026-12-30; before, the modal
  could only take extensions out). They are chosen in the list after the update's own, and what comes back chosen that the update doesn't have is
  added at the end. The list holds 25: what doesn't fit, or makes more than 30, is refused before the modal opens, so nothing typed is lost.
- **The preview** of a draft with a short answer and nothing it is about says that nobody is told (amended 2026-12-30). It can still be posted: an update
  may be about no extension.
- **A refused modal** of either gives the typed text back as a file in the private answer.
- **`/update end`** asks first.
- **The page *Status updates*** has every field, and the lists *Up*, *Drafts* and *Ended*.
- An edit carries the version it started from; a stale one is refused.
- One capability, `updates.manage`, Staff by default, for the page and the commands. It reaches the one channel.

### 4. In support

Where, when and to whom is ADR 0011 §9, unchanged. The snapshot of §5 is a second source of what a hint says.

- **One card**: the update's short answer, a link and its date, then the issues as before. An extension with an update and no issue gets a hint.
- **One update per extension**: the one about the fewest extensions, then the newest. An update shared by both named extensions shows once.
- **Names**: listed extensions, then the updates' names (typed ones, and those of picked extensions no longer listed), then removed extensions. A
  typed name inside a longer listed one isn't meant, as for removed extensions. One that is listed by now is marked on the page: the listed extension is meant from then on.
- **Ignored names** stay `github`'s: it leaves them out when it reads. Where a picked extension can't be found by its name, the page can't tell.
- **Limits**: an update counts as `update:<id>`, issues per extension as before. So an update posted after a hint about the same extension is still told. The
  update of an extension is chosen before the limits, so a held one isn't replaced by a broader one. Each held part drops out alone, and only
  what was sent counts. An update counts as an open issue does.
- **Read again before sending**: an ended or gone update isn't linked.
- A message with a link into the status channel gets no update.

**Auto responses** run first and keep the text they match, in their cooldown too; its image is still open to the hint
([ADR 0028](0028-text-in-images.md), amendment `hint-image`). So a response to a text or image that names one
extension with an update ends with its short answer and link, whether or not the rule has *Show extension*. In its cooldown a rule leaves such a message
to the hint, unless its member was told lately. A log's names are never read. Staff's response is never cut for the update: without room the ending
is left out.

**Told once**: who was told of an update by either isn't told it again by a hint within `hint_wait_member_extension`, nor by an auto response within
6 hours, a constant, as the setting is `github`'s. `extstatus` keeps who was told what last, in memory; Shadow writes nothing there.

### 5. Packages

| Package | |
|---|---|
| `internal/updates` | the feature: tables, page, commands, posts |
| `internal/extstatus` | shared, in memory: the updates that are up and confirmed, by package and by name, one immutable snapshot swapped whole. `updates` publishes it, `github` and `autoresp` read it, as they do `extissues`. Readers report whether hints are answering, which `updates` shows in its health; neither side knows the other. It also keeps who was told of which update last (§4) |
| `internal/ownpost` | shared, stateless: the parts of `botmsg`'s sending that know no table. Each module keeps its rows |

Extensions, names and versions come from `extindex`. Off, `updates` publishes nothing; its page works, so texts can be prepared.

### 6. Storage

- `status_updates`: the texts, state, channel, message, body as sent, nonce of the attempt, whether to publish and published, who wrote, changed and ended it, and when.
- `status_update_names`: per update a package or a typed name, and the name to show.
- `github_hint_threads.repo` may be NULL, for a row about an update, whose key is `update:<id>`. Such a row isn't joined with the repositories.
- About people: the staff who wrote, changed or ended an update.

## Consequences

- The channel's texts reach the members they are about, and its versions are right.
- Hints about updates need what issue hints need: `github` On with a token and a repository, and hint channels. Without that the health says so.
- A post is the bot's: staff's own earlier posts have to be written anew.
- **[ADR 0024](0024-sticky-messages.md) §1 changes**: in an announcement channel the bot's own messages, stickies aside, move a sticky, in the listener and in the read after a start
  alike. Stickies are told by being silent. Else a note at the
  bottom would stay above every new update.
- [ADR 0011](0011-github-issues-and-references.md) §9 and [ADR 0023](0023-auto-responses.md) (the step) change with §4.

### Not in this version

Pictures, role pings, updates that end at a date, updates in `/ext`, telling members again after an edit, and telling members who asked before an
update was posted: that would store who named which extension.
