# 0027. Fixed replies

- Status: Accepted (2026-12-22)
- Date: 2026-12-22
- Deciders: the maintainer

## Context

Members ask "any update on this?" about problems that are GitHub issues. The bot should answer before
they ask: when an issue that came up in a channel is done and the updated extension is published, it says
so there, with the version. An issue closes when the change merges. Users get the build later, so the
reply waits for the version in the extension index.

### What the code has

- `github` indexes issues every 2 minutes (`github_items`: title, one form answer, state, `state_reason`,
  `closed_at`). It answers `#123` in `reference_channels`, skipping links, and shows open issues as hints.
  What it answered is in memory for 10 minutes only.
- The shared service `extindex` polls the extension repositories (`interval`, 5 minutes by default) and
  logs each publish's changes for 7 days: per package its kind and its old and new name and version, not
  its sources. It holds a downgrade for one poll and applies any other change as it comes, a mass removal
  too.
- `extmatch` finds extension names in a text.

### Measured on a real repository

About 1,700 extensions. The last 500 closed issues against 130 publishes over 68 days:

| Question | Result |
|---|---|
| Issues closed as completed | 385: 362 by a merged pull request or commit, **23 by hand** |
| Of the 362, what followed within 3 days | 305 a new version or extension, 28 the extension's removal, 28 name no extension, 1 no publish. **92 % can be tied** |
| Tied to the wrong extension | about 3 of 222 checked against the changed files |
| Closing to publish | median 18 minutes, 95 % within 2 hours, longest 44 hours |
| Closed by hand, then updated for another reason within 3 days | 7 of 23 |
| Publishes with more than 25 updates (shared code rebuilt) | 33 of 130. **Half of the fixes** are in one |
| Completed within 30 days of opening | 80 % |

A replay of 57 later publishes tied 218 of 234 issues, 216 of them in the first publish after the closing.
The most removals in one publish was 7.

### GitHub and Discord

- GitHub's REST API doesn't say what closed an issue: for a pull request, the `closed` event's
  `commit_id` is null. GraphQL does (`ClosedEvent.closer`), at 1 point a request.
- Sending in an archived thread unarchives it. A locked one needs Manage Threads.

## Options

| Question | Options | Chosen |
|---|---|---|
| **A.** Tying an issue to an extension | 1. the changed files: needs a rule per repository layout, and folders differ from packages. 2. the names in the form answer and title, looked up among what a publish changed. 3. a label the maintainers add: work for them. | 2 |
| **B.** Knowing that it was fixed | 1. `state_reason` alone: wrong for what was closed by hand. 2. `closer` from GraphQL. | 2 |
| **C.** Large publishes | 1. ignore them: half the fixes are lost. 2. always count them: a later rebuild "fixes" whatever is still waiting. 3. count one only as the first publish after the closing. | 3 |

## Decision

A2, B2, C3, in the `github` module.

### 1. When something is out

The job `fixes` runs every 30 s and keeps one row in `github_fixes` per closed issue a channel waits for
(§2). An issue gets one when it closed in the last 3 days, its repository's rows are in use and the
repository has `match` on. Pull requests get none.

| Closed as | Row |
|---|---|
| completed, `closer` a merged pull request or a commit | `waiting` |
| completed, any other `closer`, none, or the issue is missing from the answer | `closed`, `by_hand` |
| `not_planned`, `duplicate` | `closed`, with that reason |

`closer` comes from one GraphQL request per repository and run, for at most 20 issues, through the
module's client (kind `Sync`). `do` learns `POST` and checks the `graphql` resource with the same reserve
of 500. An error of type `RATE_LIMITED` in a `200` counts as a `403` with that limit; `NOT_FOUND` is a
missing issue. The answer's `databaseId` must be the stored repository ID. An event more than a minute
from the stored `closed_at`, or a failed request, leaves the issue for the next run.

**Each run**, in this order:

1. **Check the rows.** A row goes when its issue is open, gone or closed at another time; a `waiting` or
   `published` one also when it is no longer completed. Closed again, the issue starts over, so a fix that
   didn't hold is announced again with its new version. A row still waiting 3 days after the closing becomes
   `closed`, `no_version`.
2. **Read the change log** after the lowest position among the waiting rows, 5 sets at a time. A row starts
   at the position of its closing (`extindex.HeadAt(closed_at)`, new), so a set logged before the bot saw
   the closing still counts.
3. **Match each set** against the rows it is new to. The first set that ties decides: `published`, with each
   package's name, version and kind.

**What a set changes.** Updates, additions, re-adds and renames are `out`; if all of an issue's packages
were removed, it is `removed`. Downgrades don't count. **More than 25 removals in one set are
ignored, and so are more than 25 re-adds**: that is a broken index and its repair.

**The names.** The matcher is built from the catalog (`Extensions`, read now), the old and new names of
everything the set changed, and `hint_ignore`. So an issue ties under an extension's former name. The
issue names what its form answer names if that is exactly one extension, else the one to three its title
names, else nothing.

**Whether the set can hold the change.** A set is what changed since the index was last known to be
current. That is usually one poll, but longer after downtime, failures or a held downgrade. `extindex`
stores this start with the set (`ChangeSet.Since`, new). The first line that applies:

| The set | For the row |
|---|---|
| starts after the closing, or is logged at least an hour after it | can tie; it is **a publish after the closing** |
| starts before the closing, and spans at most three polls (or 15 minutes, if longer) | can tie |
| starts before the closing, and spans more | is skipped |

**A set with more than 25 updates** ties only while the row has seen no publish after the closing from that
extension repository. A row its first publish didn't tie was about something else, and the next rebuild
would fit it by accident.

**Limits of this**, accepted:

- An update made before the merge but in the same span as the closing can be taken for the fix: normally
  5 minutes, at most three polls. After a longer gap, one made before the merge can too, when the closing
  is over an hour old.
- A fix that is in a skipped set stays silent, unless a later publish updates the extension again.
- A repository that finishes an older build after a new merge can publish a version without the fix.
- A change that is reverted while its issue stays closed isn't noticed: the next version of that extension is
  announced.
- Extensions with similar names can be confused. Former names of an extension's sources, and changes past
  the log's 2 MiB per set, aren't seen.

### 2. Where someone waits

`github_mentions` holds one row per issue and channel; a thread is its own channel.

| Counts | |
|---|---|
| `#123`, `owner/name#123`, `alias#123` | read as references are, whether or not one is answered |
| a link to an issue of a configured repository | outside code, quotes and spoilers |
| a hint the bot posted **in a thread** | each issue shown. It pings nobody |

- **Only in `fixed_channels`** and threads under them, and only from then on.
- Members' own messages, as for references. At most 10 mentions a member in 10 minutes, and 10,000 rows per
  server, the oldest dropped.
- The item must be an issue (index, else the live lookup) that is open or closed within 3 days. If its
  answer is out already, the row is stored as told: only a later closing is announced.
- The write is an item on the reply queue, keyed by the message and without a route, so a paused send
  doesn't hold it. A newer message wins. The chain step only reads the message.
- **A mention lasts 30 days**, or as long as its issue's row. A repeat in the channel renews it.

**The asker**, whom the reply may ping, is the first of these that applies:

1. in a forum post, the post's owner;
2. when a member of the scope `github.fixed_no_ping` (Staff) replied to someone, that person;
3. the message's author.

Someone in that scope, or a bot, is never the asker. A repeat replaces the message, and the asker only if
it has one: staff writing "same as #123" doesn't erase the member who asked.

**Hints.** A hint adds a row only where the channel has none for that issue, and keeps the hint's message
ID. A later mention makes the row an ordinary one. *Dismiss* deletes the rows of that hint alone.

### 3. The reply

A mention is due when its issue is `published`, decided within 24 hours, and the channel wasn't told about
this `closed_at`.

- **One message per channel and run**, and one per channel in 10 minutes, with all that is due there, up to
  10 lines and 2,000 characters. The rest waits for the next. So six issues in one publish are one message.
- With one issue it is a reply to the mention, with several a plain message.
- It pings the askers who asked within **14 days**, at most 5, when `fixed_ping` is on, and nobody else.
  Link previews are off.
- At most 5 messages a run, sent by the job, longest waiting first. The nonce is a hash of the channel, its
  issues and their closings, so a message sent but not recorded isn't repeated within Discord's nonce
  window.

**Checked again before the send**: the issue as in §1 step 1, and each package: still listed, or for a
removal still not (`extindex.Listed`, new). A package that isn't is left out. With none left the row is
`closed`, `withdrawn`.

| At sending | Result |
|---|---|
| sent, also in an archived thread, which unarchives it | `sent` |
| locked thread, even if the bot could send. An uncached thread is read from Discord first | `locked` |
| channel or thread gone, or no longer under `fixed_channels` | `gone` |
| the message to reply to is deleted | `gone`; it isn't sent without the reply |
| missing permissions | `no_permission`; the channel pauses as for references |
| any other definite refusal | `failed` |
| rate limit, server error, timeout | none; tried again each run |
| 24 hours over | `expired` |

**Nothing is said** for an issue closed as not planned, as a duplicate, by hand or without a known version.
The dashboard shows them. Announcing a refusal starts the discussion this feature is meant to save.

**Texts.** One issue:

```
@asker Out now in **Example Scans 1.6.9**: [#123](…) Reader shows no pages
Update the extension.
```

Several, removals last:

```
@asker @other Out now:
**Example Scans 1.6.9**: [#123](…) Reader shows no pages
**Sample Comics 1.6.4**: [#130](…) Add a language filter
Update the extensions.
**Old Example** was removed: [#150](…) Site shut down
```

One removal: `@asker **Old Example** was removed: [#150](…) Site shut down`. The `Update` line is left out
when nothing was updated, as for a new extension. Many issues are requests, so the text never says
"fixed". Titles are GitHub's text: cut to 100 characters, on one line, escaped, unable to ping or link.

### 4. Settings and modes

Group `github`, section *Fixed replies*, live:

| Key | Default | |
|---|---|---|
| `fixed` | `off` | `off`, `trial`, `on` |
| `fixed_channels` | none | text, announcement and forum channels, at most 25; required unless `off` |
| `fixed_ping` | `true` | ping the asker |

- **`trial`**, and the module in Shadow, do everything but send: the log says `would reply fixed` and the
  mention's result is `trial`, so turning on sends nothing old.
- **`off`** records nothing and deletes the mentions stored.
- With `github` Off nothing runs. Afterwards, what closed more than 3 days ago is skipped.
- Without a token the job isn't registered.
- New scope `github.fixed_no_ping`, Staff by default, edited with `settings.github`. No new capability.

### 5. Storage

Two migrations, one per owner.

```sql
-- owner: extindex
ALTER TABLE extindex_feeds ADD COLUMN current_at TIMESTAMPTZ;  -- last check that found or made the stored packages current
ALTER TABLE extindex_changes ADD COLUMN since TIMESTAMPTZ;     -- current_at before this set; NULL: unknown, a span over the limit

-- owner: github
CREATE TABLE github_mentions (
    guild_id     BIGINT      NOT NULL,
    repo         TEXT        NOT NULL,
    number       INT         NOT NULL,
    channel_id   BIGINT      NOT NULL,
    message_id   BIGINT      NOT NULL,
    hint_id      BIGINT,                -- the hint that made the row; NULL: someone named the issue
    asker_id     BIGINT,                -- NULL: nobody to ping
    asked_at     TIMESTAMPTZ,           -- the asker's mention
    mentioned_at TIMESTAMPTZ NOT NULL,
    told_closing TIMESTAMPTZ,           -- the closed_at this channel is done with
    told_at      TIMESTAMPTZ,
    result       TEXT        CHECK (result IN ('sent', 'trial', 'gone', 'locked', 'no_permission', 'failed', 'expired')),
    PRIMARY KEY (guild_id, repo, number, channel_id),
    FOREIGN KEY (guild_id, repo) REFERENCES github_repos ON DELETE CASCADE ON UPDATE CASCADE
);
CREATE TABLE github_fixes (
    guild_id     BIGINT      NOT NULL,
    repo         TEXT        NOT NULL,
    number       INT         NOT NULL,
    closed_at    TIMESTAMPTZ NOT NULL,
    state        TEXT        NOT NULL CHECK (state IN ('waiting', 'published', 'closed')),
    reason       TEXT        NOT NULL DEFAULT '',   -- out, removed; by_hand, not_planned, duplicate, no_version, withdrawn
    packages     JSONB       NOT NULL DEFAULT '[]', -- url, pkg, name, version, kind
    after_change BIGINT      NOT NULL,              -- the last change set checked
    passed       TEXT[]      NOT NULL DEFAULT '{}', -- extension repositories with a publish after the closing
    decided_at   TIMESTAMPTZ,
    PRIMARY KEY (guild_id, repo, number),
    FOREIGN KEY (guild_id, repo) REFERENCES github_repos ON DELETE CASCADE ON UPDATE CASCADE
);
```

- `current_at` moves on an unchanged valid index, the seed and an applied one. It doesn't on a failure, an
  invalid body or a held downgrade. Both columns use the database's clock.
- `github_fixes` rows go 30 days after the closing. Both tables' rows go with a repository's hint rows when
  its index is dropped.
- What is stored about members: channel, message and asker, never the text.
- In memory: one matcher while a set is checked, at most 26 MiB at the catalog's bound, built only when a
  row waits and a set is new to it.

### 6. Dashboard and health

*GitHub → Fixes*, `GET /api/m/github/fixes` (`settings.view`), newest closing first, 50 a page: issue, state,
extension and version, closed, published, and each channel with its result. Filter by state: *Waiting*,
*Out*, *Removed*, *By hand*, *Not planned*, *Duplicate*, *No version*, *Withdrawn*. In `trial` it lists what
would have been said, which is how the maintainer judges the matching before turning on. A wrong name is
corrected with `hint_ignore`.

The settings are on the generated page. The section `github` is made by whichever of this and
ADR 0026 (filing issues from Discord) is built first.

**Health**, in the `github` row, unless `off`: `Fixes waiting: 3`, `Fixed replies: 12` since the start, and
`trial` as a silent setting. Degraded:

- `Fixed replies: no extension repositories`, or the extension settings are invalid;
- `Fixed replies: no repository to match`, when none has `match` on;
- `Fixed replies: GitHub query failing`, after the third failure in a row;
- a channel paused for permissions.

## Consequences

- A channel hears once when what it asked about can be installed. About 8 issues a day are closed by a
  change in the measured repository, and only those that came up are announced.
- About 8 % stay silent, since no extension can be tied to them. When in doubt the bot says nothing.
- The GitHub client learns one GraphQL query, read-only, with the existing token.
- Amendments, recorded in each ADR by the slice: 0011 (§4 GraphQL, §6 links count as mentions and these
  replies may ping, §9 *Dismiss*, §11 the page), 0017 (`HeadAt`, `Listed`, `Since`), 0018 (the scope), 0020
  (`github`'s Shadow).

### Slice

**`fixed-replies`**: all of the above, with docs, Vitest and screenshots. *Done*:

- **§1**: every row of its tables; a set logged before the closing was indexed; a rebuild after an unrelated
  first publish doesn't tie, as the first publish it does, and another extension repository's publish
  changes neither; 26 removals and their re-adds say nothing; a former name; a downgrade; downtime with the
  closing 10 minutes and 2 hours before the set; an interval of 1 hour.
- **GraphQL**: the rate limit in a `200`, a missing issue, another repository's ID, a stale closing.
- **§2**: B asking in A's text thread pings B; staff's mention keeps the asker; a hint outside a thread
  stores nothing, in one it pings nobody; *Dismiss* leaves an explicit mention; a pull request isn't
  stored; naming an issue whose answer is out announces nothing.
- **§3**: every row of the result table; reopened between decision and send says nothing; reopened and closed
  again tells the channel again, mentioned twice doesn't; a removed package listed again; six issues in one
  channel are one message; an asker of 15 days ago isn't pinged, nor staff ever; a crash between send and
  record.
- **§4**: `trial`, Shadow and `off` send nothing, and turning on sends nothing old.
- **Live**: the query with a fine-grained read-only token; a reply in an archived, a locked and a forum
  thread; the pings; the nonce.

### Not in this version

Pull requests, notices for comments or labels, moving a mention from a duplicate to the original issue, a
manual button for staff. Direct messages to members who follow an extension or issue are
[ADR 0030](0030-follows.md).

## Amendments

- 2026-12-23, slice `fixed-replies`, where the code differs from the text above:
  - **`skip_labels`** (newer than this ADR) count here too: an issue with one of its repository's skipped
    labels gets no row, and one that gets a label later loses its row before anything is said (§1).
  - **When a channel began to wait is stored** (`github_mentions.created_at`), and so is when the deciding
    set was logged (`github_fixes.published_at`). A mention is due only when it is older than the publish.
    This replaces "stored as told" in §2: naming an issue whose answer is out still says nothing, and
    naming it once more just before the reply doesn't lose the reply.
  - **The message being sent is stored** (`github_mentions.nonce`) before it is sent. After a crash the same
    issues go out with the same nonce, though another one became due meanwhile. Without it the hash of §3
    would differ and Discord would post twice.
  - **One ping per person and closing** (`github_mentions.pinged_id`): someone who asked in two channels is
    pinged in one, and both are told.
  - **A row that waits is matched before it is given up** (§1), if it closed at most 4 days ago: a publish
    during downtime isn't lost. Older ones are old news.
  - **A package back at a lower version** counts as no longer there (§3): `extindex.Listed` gives its version code.
  - **A removal counts only when no repository lists the package** (§1): it can still be installed.
  - **A message an earlier step answered** still counts as a mention (§2): the member asked.
  - **Links** also count by the repository's name on GitHub when it was renamed (§2).
  - **Migrations** `00052_extindex_since.sql` and `00053_github_fixes.sql`. `github_fixes` has an `id`, for the
    page's order.
  - **The page** lists the first 20 channels of an issue and counts the rest (§6).
- 2026-12-23, after its review:
  - **Who asked is read again before the send** (§3). The newest messages naming an issue are kept per channel
    (`github_asks`, 3 with an asker and 3 without, replacing `message_id`, `hint_id`, `asker_id` and `asked_at` in
    §5). The job reads them from Discord: one deleted, or edited so that it no longer names the issue, is
    forgotten, and the one before it counts. With none left the result is `gone`. This also covers what happened while
    the bot was down, which following delete and edit events wouldn't, and calls nothing on the event path. An
    unedited message's text isn't read again, since a changed default repository or alias would change its meaning.
  - **Who left isn't pinged** (§3): anyone the member cache doesn't hold; the newest asker who is still there is
    pinged instead. After a start, and whenever the cache is filled anew, the job waits until it holds 95 % of the
    members, at most 10 minutes.
  - **Who asked, and who was pinged, is forgotten after 30 days** (§5), though others keep naming the issue.
  - **A package more than one extension repository lists** says nothing (§1): which of them the issue is about
    isn't known. The page says *In several repositories* (`several`), and the row waits on as a withdrawn one does.
  - **A version already seen is no publish** (§1), but for a withdrawn fix's: an index restored after a rollback, or a package listed again
    as it was (`extindex_packages.top_code`, `Change.Seen`). A set with nothing new isn't a publish after the closing
    either, so it doesn't use up the first one.
  - **`withdrawn` isn't final** (§3): the row waits 3 more days for a newer version of the same packages, even in
    a set with over 25 updates. The withdrawn version coming back, or a later one seen before, is announced too: a
    single bad index would otherwise lose the fix.
  - **Channels whose last try failed go last** (§3), so a few that keep failing don't hold up the others.
  - **Failed queries count per repository** (§6), while it has closings to ask about.
  - **The page names only what the viewer may see** (§6), by the settings pages' rule for channels and threads, now in
    `pickers.Sees`.
