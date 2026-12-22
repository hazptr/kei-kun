# 0027. Fixed replies and follows

- Status: Proposed
- Date: 2026-12-22
- Deciders: the maintainer

## Context

Members ask "any update on this?" about problems that are GitHub issues. Two features answer before
they ask:

1. **Fixed replies**: an issue that came up in a channel is closed as fixed and the updated extension is
   published. The bot says so in that channel, with the version.
2. **Follows**: a member follows an extension or an issue and gets a DM.

An issue closes when the change merges. Users get the build later, so both wait for the version in the
extension index.

### What the code has

- `github` indexes issues and pull requests every 2 minutes (`github_items`: title, one form answer,
  state, `state_reason`, `merged`, `closed_at`). It answers `#123` in `reference_channels`, but skips
  links, and shows open issues as hints. What it answered is in memory for 10 minutes only.
- The shared service `extindex` polls the extension repositories every 5 minutes and logs each publish's
  changes for 7 days. Consumers pull them by ID.
- `extmatch` finds extension names in a text.
- `cases.SendDM` is the bot's one DM sender: a shared bucket of 10 that refills one every 5 s, and a
  10-minute stop after Discord's error 40003.
- `/ext` belongs to `extlookup`, issues to `github`. A feature may not use another's data
  ([ADR 0017](0017-extension-index-service.md) §1).

### Measured on a real repository

About 1,700 extensions in one repository. The last 500 closed issues, 833 pull requests merged in the
same 47 days, and 130 publishes over 68 days, matched with `extmatch`:

| Question | Result |
|---|---|
| Issues closed as completed | 385: 362 by a merged pull request or commit, **23 by hand** |
| Of the 362, what followed within 3 days | 305 a new version or a new extension, 28 the extension's removal, 28 name no extension, 1 no publish. **92 % can be tied** |
| Tied to the wrong extension | about 3 of 222 checked against the changed files. The files are no better source: folders and package names often differ |
| Time from closing to publish | median 18 minutes, 95 % within 2 hours, longest 44 hours |
| Closed by hand, then updated for another reason within 3 days | 7 of 23. Calling these fixed would be wrong |
| Publishes that update more than 25 extensions | 33 of 130, holding **89 % of all updates**: shared code rebuilt |
| Fixes published inside such a publish | **half**, so it can't simply be ignored |
| Updates in such a publish named by a merged pull request's title (last 42 days) | 264 of 2,819 |
| Issues closed as completed within 30, 90 and 180 days of opening | 80 %, 86 %, 91 % |

The publish times are the repository's own. The bot sees a publish up to one poll later.

### GitHub and Discord

- GitHub's REST API doesn't say what closed an issue: for a pull request, the `closed` event's
  `commit_id` is null. GraphQL does (`ClosedEvent.closer`).
- Discord on opening DMs: "You should not use this endpoint to DM everyone in a server about something.
  DMs should generally be initiated by a user action. If you open a significant amount of DMs too
  quickly, your bot may be rate limited or blocked from opening new ones." It gives no number.
- Sending in an archived thread unarchives it. A locked one needs Manage Threads.
- The host drops interactions from DMs, so a DM can't have working buttons.

## Options

**A. Tying an issue to an extension.** (1) The files of the closing pull request: needs a rule per
repository layout, and folders differ from packages. (2) **The names in the form answer and title,
looked up among what a publish changed.** (3) A label or text the maintainers add: work for them.

**B. Knowing that it was fixed.** (1) `state_reason` alone: wrong for 7 of 340 announcements.
(2) **`closer` from GraphQL**, one request for a batch of closed issues.

**C. Modules.** (1) One module for both: it needs the issue index, which is `github`'s. (2) Everything in
`github`: then `/ext`'s button needs `github`, and following an extension needs a GitHub token.
(3) **Fixed replies in `github`; follows as their own module over a small shared service.** (4) First
make the issue index a shared service (ADR 0017's follow-up): the largest change, and neither feature
needs it.

**D. Large publishes.** (1) Tell every follower: per followed extension, a rebuild without a
change about every three weeks. (2) Ignore them: half the fixes are lost. (3) **Count an update in a large publish only when a
merged change names the extension.**

**Do nothing**: people keep asking.

## Decision

A2, B2, C3, D3, in two slices. **Fixed replies are useful alone** and come first: they need no member to
do anything and send no DMs.

### 1. When something is fixed

The `github` job `fixes` runs every 30 s and keeps one row per closed issue or pull request that someone
waits for, in `github_fixes`.

**Start.** An item gets a row when it closed in the last 3 days, its repository's rows are in use, and

- a channel is waiting for it (§2) and the repository has `match` on, or
- a member follows it (§4), or
- it is a merged pull request, `match` is on and follows are offered (§5).

| Closed as | Row |
|---|---|
| pull request merged | `waiting`; `closed`, `completed` when `match` is off |
| pull request not merged | `closed`, `not_merged` |
| issue `not_planned` or `duplicate` | `closed` with that reason |
| issue completed, `closer` is a merged pull request or a commit | `waiting`; `closed`, `completed` when `match` is off |
| issue completed, no `closer` | `closed`, `by_hand` |

`closer` comes from one GraphQL request per repository and run, for at most 20 issues, through the
module's client (one request at a time, `Sync`). GraphQL has its own rate limit: `do` reads the
`graphql` resource with the same reserve of 500, and treats an error of type `RATE_LIMITED` in a `200`
like a `403` with that limit. The answer's `databaseId` must be the stored repository ID. A failed
request leaves the issue for the next run. An issue missing from the answer gets no row.

**Waiting for the version.** The row stores the change log's position when the item closed
(`extindex.HeadAt(closed_at)`, new). Each run reads the change sets after the lowest position among the
waiting rows, 5 at a time, and checks each set against the rows it is new to:

1. A matcher is built from the catalog (`Extensions`, read again now, so new extensions are in it), the
   packages the set removed, and `hint_ignore`.
2. The item's names: the form answer's when it names exactly one extension, else the title's when it
   names one to three. Pull requests have only the title. Otherwise none.
3. If the set changed any of these, the row is `published` with each one's package, name, version and
   kind. Added, re-added, updated and renamed packages give `fixed`; if all were removed, `removed`.

The first such set decides. As the change was merged before, every later version contains it.

**No version after 3 days**: `closed`, `no_version`. The bot never says "fixed" without a version it saw.

**Reopened** while waiting: the row is deleted. Closed again: the row starts over with the new
`closed_at`. So a fix that didn't hold is announced again with its new version.

**Limits of this**, accepted: a publish made just before the merge but seen after it can be taken for the
fix if it also changed that extension (at most one poll, 5 minutes). Two extensions with similar names
can be confused. Changes past the change log's 2 MiB per publish aren't seen.

### 2. Where someone waits

`github_mentions` holds one row per item and channel; a thread is its own channel.

| Counts | |
|---|---|
| `#123`, `owner/name#123`, `alias#123` | read as references are today, whether or not one is answered |
| a link to an issue or pull request of a configured repository | new; other skipped text stays skipped |
| a hint the bot posted | each issue shown, for the member it answered; deleted again when dismissed |

- **Only in `fixed_channels`** and threads under them. Staff chat isn't watched unless it is chosen.
- **Only from then on.** Older messages aren't searched. A mention is kept for **90 days**.
- Members' own messages only, as for references. At most 10 mentions a member in 10 minutes, and 10,000
  rows per server, the oldest dropped.
- The item must exist (index, else the live lookup) and be open or closed within 3 days. So a question
  asked between the merge and the publish is answered too.
- The write is queued on the reply queue, with no route, so a paused send doesn't hold it. The chain
  step does nothing new but read the message.

**Mentioned again** in the same channel: the row takes the newest message and asker. The answer appears
where people last talked about it.

**The asker**, whom the reply may ping, is the first of these that applies:

1. in a thread, its owner;
2. when a member of the scope `github.fixed_no_ping` (Staff) replied to someone, that person;
3. the message's author.

Someone in that scope, or a bot, is never the asker. The row then has none.

### 3. The reply

A row is due when its item is `published`, decided within 24 hours, and the channel wasn't told about this
`closed_at`.

- **One message per channel and run**, and at most one per channel in 10 minutes, with all that is due
  there, up to 10 lines. So one publish that fixes six known issues is one message.
- With one item it is a reply to the mention. With several it is a plain message.
- It pings the askers, at most 5, when `fixed_ping` is on, and nobody else. Link previews are off.
- At most 5 messages a run, sent by the job. A failed send is tried again after a minute, doubling,
  until the 24 hours end. The nonce is a hash of the channel and its items.

| At sending | Result |
|---|---|
| busy channel | sent as a reply; the age of the mention doesn't matter |
| archived thread | sent, which unarchives it |
| locked thread | `locked`, not sent, even if the bot could. An uncached thread is read from Discord first |
| channel or thread gone, or no longer in `fixed_channels` | `gone` |
| the only mention's message is deleted | `gone`; the reply isn't sent without it |
| missing permissions | `no_permission`; the channel pauses as for references |

**Nothing is said** in a channel for an item closed as not planned, as a duplicate, by hand, or without a
known version. The dashboard shows them. Announcing a refusal in a help channel starts the discussion
this feature is meant to save, and an issue's state is on the reference the bot already gives.

**Settings** (group `github`, section *Fixed replies*, live):

| Key | Default | |
|---|---|---|
| `fixed` | `off` | `off`, `trial`, `on` |
| `fixed_channels` | none | text, announcement and forum channels, at most 25; needed unless `off` |
| `fixed_ping` | `true` | ping the asker |

`trial`, and the module in Shadow, do everything but send: the log says `would reply fixed` and the
channel counts as told, so switching to `on` posts nothing old. `off` records no mentions and deletes
those stored. With `github` Off nothing runs; afterwards, what closed more than 3 days ago is skipped.

### 4. Following

New module `follow`, modes Off and On. There is no Shadow: nobody can follow while it isn't On, so there
would be nothing to show.

| Where | |
|---|---|
| *Follow* on `/ext`'s answer for one listed extension, private or posted | follows that package in that repository |
| *Follow #123* on a reference reply, for each open item | follows it |
| `/follows`, private | the member's list, a menu to stop some, *Stop all* |

- **At most 25 per member** (one menu holds them) and 20,000 per server: `Full: 25 follows.`
- Pressing again: `Already following.` with *Stop*.
- **The first follow sends a DM** (`You follow **Example Scans**.`), at most once a day per member. If
  Discord refuses it, nothing is stored: `Your DMs are closed for this server.` It takes a token of the
  shared bucket as an automatic DM does; without one the follow is stored untested.
- An issue's follow ends with its DM. An extension's stays until stopped, or until the extension is
  removed.

### 5. What is told

| Event | From | DM line |
|---|---|---|
| Update in a publish of **at most 25** updates | `follow`, from the change log | versions |
| Update named by a merged change, in **any** publish | `github`, a `published` row | versions, and the change's link and title |
| Extension removed | `follow` | removed; the follow ends |
| Extension renamed | `follow` | new name; the follow moves to the new package |
| Followed item `published` | `github` | fixed or removed, with the version |
| Followed item `closed` | `github` | `Closed as not planned`, `Closed as duplicate`, `Closed as completed` (also by hand or without a version), `Closed, not merged` |

**Does a bump without a real change notify?** Not in a large publish: 25 is where announcements also stop
listing versions. In a small one it does, as the index can't tell. With `github` Off or `match` off,
large publishes notify nobody.

**One line per thing.** A second notice for the same extension or item before the DM goes out replaces
the version and keeps the first "from" version and any title. A version already told isn't told again.
So the two sources can't double.

### 6. DMs

- **One DM per member with everything waiting**, once the oldest notice is 10 minutes old (a publish's
  updates and fixes arrive together) and the last DM is at least `every` ago, 12 hours by default. The
  first news is prompt; more in the same half day comes together. However many extensions a publish
  touches, a member gets one DM.
- **Pace**: one follow DM every 10 seconds for the whole server, 360 an hour, and only while the shared
  bucket holds at least 6 of its 10 tokens, so moderation DMs go first. A 40003 stops all DMs for 10
  minutes, as today. 1,000 followers told by one publish take 2.8 hours. Longest waiting first.
- A notice unsent for 3 days is dropped.
- **Refused** (closed DMs, no shared server): the member is paused and their notices dropped. `/follows`
  shows `DMs closed.` with *Try again*. After 30 days paused, their follows are deleted. Other failures
  are tried again at the next turn.
- **Leaving or a ban** deletes the member's follows at once. A leave the bot missed ends in the pause.
- At most 10 lines each for extensions and items, then `and N more`. The last line names `/follows`.

**Settings** (group `follow`, live): `dms` (default on; off drops what waits and tells nothing) stops
everything without a restart; `every` (12h; 1h to 24h).

After Off, `Resume` moves the cursor to the change log's head and deletes waiting notices.

### 7. Who owns what

| Data | Owner | Kind |
|---|---|---|
| issues, pull requests, mentions, fixes | `github` | feature |
| versions, change log, catalog | `extindex` | shared service |
| name matching | `extmatch` | shared package |
| follows, notices, DM state, the cursor | **`followstore`**, new | shared service |
| the DM bucket and sender | **`memberdm`**, new, out of `cases` | shared service |

- **`internal/followstore`** knows subjects, a kind and a key, and no feature:
  `extension` (`<repository URL>|<package>`) and `item` (`<GitHub repository ID>#<number>`, which
  survives a rename). `Offered()`, `Follow`, `Stop`, `List`, `Keys(kind)`, `Notify(q, subject,
  notice)`, `Due`, `Told`. `main` builds it with whether `follow` is On; otherwise `Offered` is
  false, no button is drawn, a stale one answers `Unavailable.` and `Notify` stores nothing. It is not
  a module and has no job.
- **`follow`** has `/follows`, the DM job, the change log job, the leave listener, its page and health.
- `extlookup` and `github` draw and answer their own buttons (`/extlookup/follow/<row id>`,
  `/github/follow/<repository ID>/<number>`) through `followstore`. None of the three imports another,
  and none reads another's data.
- **`internal/memberdm`** takes `SendDM`, `DMClass`, the result and `dmlimit.go` from `cases` unchanged,
  and gains the class `DMFollow` with §6's pace. `cases` keeps `DMEmbed`. A follow DM isn't a case, and
  a second sender would break the one limit. Filing's DMs (ADR 0026) use it too.

### 8. Storage

```sql
-- owner: github
CREATE TABLE github_mentions (
    guild_id     BIGINT      NOT NULL,
    repo         TEXT        NOT NULL,
    number       INT         NOT NULL,
    channel_id   BIGINT      NOT NULL,
    message_id   BIGINT      NOT NULL,
    asker_id     BIGINT,                -- NULL: nobody to ping
    mentioned_at TIMESTAMPTZ NOT NULL,
    told_closing TIMESTAMPTZ,           -- the closed_at this channel was told about
    result       TEXT        CHECK (result IN ('sent', 'trial', 'gone', 'locked', 'no_permission', 'expired')),
    attempts     INT         NOT NULL DEFAULT 0,
    next_at      TIMESTAMPTZ,
    PRIMARY KEY (guild_id, repo, number, channel_id),
    FOREIGN KEY (guild_id, repo) REFERENCES github_repos ON DELETE CASCADE ON UPDATE CASCADE
);
CREATE TABLE github_fixes (
    guild_id     BIGINT      NOT NULL,
    repo         TEXT        NOT NULL,
    number       INT         NOT NULL,
    closed_at    TIMESTAMPTZ NOT NULL,
    state        TEXT        NOT NULL CHECK (state IN ('waiting', 'published', 'closed')),
    reason       TEXT        NOT NULL DEFAULT '',   -- fixed, removed; completed, by_hand, not_planned, duplicate, not_merged, no_version
    packages     JSONB       NOT NULL DEFAULT '[]', -- url, pkg, name, old and new version, kind
    after_change BIGINT      NOT NULL,              -- the last change set checked
    decided_at   TIMESTAMPTZ,
    PRIMARY KEY (guild_id, repo, number),
    FOREIGN KEY (guild_id, repo) REFERENCES github_repos ON DELETE CASCADE ON UPDATE CASCADE
);

-- owner: followstore
CREATE TABLE follows (
    guild_id     BIGINT      NOT NULL,
    user_id      BIGINT      NOT NULL,
    kind         TEXT        NOT NULL CHECK (kind IN ('extension', 'item')),
    key          TEXT        NOT NULL,
    label        TEXT        NOT NULL,
    told_version TEXT        NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (guild_id, user_id, kind, key)
);
CREATE INDEX follows_key ON follows (guild_id, kind, key);
CREATE TABLE follow_notices (
    guild_id   BIGINT      NOT NULL,
    user_id    BIGINT      NOT NULL,
    kind       TEXT        NOT NULL,
    key        TEXT        NOT NULL,
    notice     JSONB       NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (guild_id, user_id, kind, key),
    FOREIGN KEY (guild_id, user_id, kind, key) REFERENCES follows ON DELETE CASCADE ON UPDATE CASCADE
);
CREATE TABLE follow_members (
    guild_id   BIGINT      NOT NULL,
    user_id    BIGINT      NOT NULL,
    checked_at TIMESTAMPTZ NOT NULL,   -- last test DM
    last_dm_at TIMESTAMPTZ,
    closed_at  TIMESTAMPTZ,            -- DMs refused since
    PRIMARY KEY (guild_id, user_id)
);
CREATE TABLE follow_cursor (
    guild_id    BIGINT PRIMARY KEY,
    last_change BIGINT NOT NULL
);
```

- **A follow that ends with its own DM** (item, removed extension) is deleted when the DM is recorded, not
  when the notice is written, as its notice hangs on it.
- A decision and its notices commit together, as do the cursor and the notices of a change set. A DM sent
  but not recorded before a crash may be sent twice; its nonce covers the first minutes.
- **What is stored about whom.** For fixed replies: channel, message and asker, 90 days, never the text.
  For follows: what a member chose to follow, until they stop or leave, and when they last got a DM. A
  member's row in `follow_members` goes a day after their last follow. `github_fixes` keeps 90 days.
- Follows of a repository that `extindex` reports as removed are deleted once a day.
- In memory: one matcher while a change set is checked, at most 26 MiB at the catalog's bound. It is
  built only when a row waits and a set is new.

### 9. Dashboard

| Page | Shows | Route, capability |
|---|---|---|
| *GitHub → Fixes* | per item: state, reason, extension and version, closed, published, and its channels with their result; filter by state | `GET /api/m/github/fixes`, `settings.view` |
| *Follows* | number of followers and follows, the most followed extensions and items with counts, DMs sent in 24 hours, waiting, paused | `GET /api/m/follow/summary`, `settings.view` |

- Both settings sections are on the generated settings pages: `settings.github`, and `settings.follow`,
  Staff by default. `trial` shows as `Fixed replies: trial`.
- *Fixes* lists what `trial` would have said. This is how the maintainer judges the matching before
  switching on. A wrong name is corrected with `hint_ignore`.
- **Staff don't see who follows what**, on either page or the member page. It is a private choice, and
  some extensions are adult ones. The page shows counts only.
- No new capability. The buttons and `/follows` are public. New scope `github.fixed_no_ping` (Staff,
  edited with `settings.github`).
- Section `github` is made by whichever of this and ADR 0026 is built first.

**Health.** `github`: `Fixes waiting: 3`, `Fixed replies: 12` since the start; Degraded with `Fixed replies:
no extension repositories` when none is configured, and for a channel paused for permissions. `follow`:
`Followers`, `DMs waiting: 40, oldest 25m`; Degraded when DMs are stopped by a 40003 or the oldest is over
6 hours past due.

### 10. Messages

One fix, as a reply:

```
@asker Fixed in **Example Scans 1.6.9**: [#123](…) Reader shows no pages
Update the extension.
```

Several:

```
@asker @other Fixed. Update the extensions.
**Example Scans 1.6.9**: [#123](…) Reader shows no pages
**Sample Comics 1.6.4**: [#130](…) Covers don't load
```

Added and removed:

```
@asker Added in **Example Toons 1.6.1**: [#140](…) Source request: Example Toons
```

```
@asker **Example Scans** was removed: [#150](…) Site shut down
```

A DM, one embed titled `Follows · <server>`:

```
**Example Scans** 1.6.7 → 1.6.9
[#123](…) Reader shows no pages
**Sample Comics** was removed.
[example-org/ext#160](…) Add a filter: closed as not planned.
Stop: /follows in the server
```

Titles are GitHub's text: cut to 100 characters, on one line, escaped, unable to ping or link.

## Consequences

- A channel hears once when what it asked about can be installed. About 8 issues a day are fixed in the
  measured repository, and only those that came up are announced.
- About 8 % of fixes stay silent, since no extension can be tied to them.
- The GitHub client learns one GraphQL query, read-only, with the existing token.
- Follow DMs carry a risk that pacing lowers and can't remove: Discord may restrict a bot for DMs, and the
  same bot moderates. The app also shows extension updates by itself. Hence the second slice, its own
  module and the `dms` switch.
- Amendments, recorded in each ADR by the slice that builds them: 0011 (§4 GraphQL, §6 links count as
  mentions and fixed replies may ping the asker, §11 the page), 0017 (`HeadAt`), 0018 (the scope), 0003 and
  0008 (`followstore`, `memberdm`), 0020 (`follow`: Off and On; `github`'s Shadow).

### Slices

Each has its dashboard half, docs, Vitest and screenshots.

1. **`fixed-replies`**: §1 to §3, `github`'s two tables, `extindex.HeadAt`, the settings, *Fixes*. Rows for
   followed items and all merged pull requests come with slice 2. *Done*: every row of §1's and §3's
   tables; a set logged before the closing was indexed still counts; a restart between decision and
   send; reopened and closed again tells the channel again, mentioned twice doesn't; a new extension
   tied to its request; a removed one; six fixes in one channel are one message; at most one asker per
   mention and never staff; `trial`, Shadow and `off` send nothing, and turning on sends nothing old;
   GraphQL's rate limit, a missing issue and another repository's ID. By hand: the query with a
   fine-grained read-only token.
2. **`follow`**: `memberdm` (its own commit, no change in behaviour), `followstore`, §4 to §6, the two
   buttons, *Follows*. *Done*: a publish of 1,400 updates gives a follower of 25 extensions at most one
   DM, and none if no change names theirs; both sources in either order give one line; 5,000 followers
   keep the pace on a fake clock while a moderator's DM goes first; a 40003; closed DMs at follow and
   later; leave, rename, removal; a crash between each two steps; Off then On sends nothing old; no
   route returns a follower's ID.

### Not in this version

Following from `/issue search` or a hint, notices for comments or labels, other channels than DM, moving a
mention from a duplicate to the original issue, a manual "fixed" button for staff.
