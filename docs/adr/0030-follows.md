# 0030. Follows

- Status: Proposed
- Date: 2026-12-22
- Deciders: the maintainer

## Context

A member follows an extension or an issue and gets a DM when it is updated or done. [ADR 0027](0027-fixed-replies.md)
answers in the channel where an issue came up; a follow is for who wants to hear it personally. It is to
be decided, and built, after fixed replies have run for a few weeks.

### What the code has

- ADR 0027's `github_fixes`: which closed issue is out in which version, once a channel waits for it.
- `extindex`'s change log, pulled by ID.
- `cases.SendDM`, the bot's one DM sender: a shared bucket of 10 that refills one every 5 s, a reserve of 5
  for moderators, and a 10-minute stop of every class after Discord's error 40003, which empties both. It
  opens the DM channel for each message, sets no nonce, and returns `DMFailed` for closed DMs and for an
  outage alike.
- `/ext` belongs to `extlookup`, issues to `github`. A feature may not use another's data
  ([ADR 0017](0017-extension-index-service.md) §1).

### Measured on a real repository

About 1,700 extensions, 130 publishes over 68 days:

| Question | Result |
|---|---|
| Publishes with more than 25 updates | 33 of 130, holding **89 % of all updates**: shared code rebuilt |
| Updates in such a publish named by a merged pull request's title (42 days) | 264 of 2,819 |
| Most removals in one publish | 7 |

### Discord

- On opening DMs: "You should not use this endpoint to DM everyone in a server about something. DMs should
  generally be initiated by a user action. If you open a significant amount of DMs too quickly, your bot may
  be rate limited or blocked from opening new ones." It gives no number.
- The host drops interactions from DMs, so a DM can't have working buttons.

## Options

| Question | Options | Chosen |
|---|---|---|
| **A.** Modules | 1. all in `github`: then `/ext`'s button needs `github`, and following an extension a GitHub token. 2. a module of its own over a small shared service. 3. first make the issue index a shared service: the largest change, and nothing needs it. | 2 |
| **B.** Large publishes | 1. tell every follower: a rebuild without a change about every three weeks per extension. 2. tell nobody: half the fixes are lost. 3. count an update only when a merged change names the extension. | 3 |
| **C.** Doing nothing | the app shows extension updates by itself, and ADR 0027 covers what came up in a channel. | open until 0027 has run |

## Decision

A2, B3.

### 1. Following

New module `follow`, modes Off and On. There is no Shadow: nobody can follow while it isn't On.

| Where | |
|---|---|
| *Follow* on `/ext`'s answer for one listed extension, private or posted | follows that package in that repository |
| *Follow #123* on a reference reply, for each open issue | follows it |
| `/follows`, private | the member's list, a menu to stop some, *Stop all* |

- At most 25 per member (one menu holds them) and 20,000 per server: `Full: 25 follows.`
- Pressing again: `Already following.` with *Stop*.
- **The first follow sends a DM** (`You follow **Example Scans**.`), and its channel ID is stored. If Discord
  refuses it, nothing is stored: `Your DMs are closed for this server.` It is of class `DMFollow` (§4), so a
  busy button can't use up the shared bucket. Without a token the follow is stored untested, and its first
  notice opens the channel.
- An issue's follow ends with its DM, an extension's when it is stopped or the extension is removed.
- **Leaving or a ban** deletes the member's follows.

### 2. What is told

| Event | From | DM line |
|---|---|---|
| Update in a publish of at most 25 updates | `follow`, from the change log | versions |
| Update named by a merged change, in any publish | `github`, a `published` row | versions |
| Extension removed | `follow` | removed; the follow ends |
| Extension renamed | `follow` | new name; the follow moves to the new package |
| Followed issue `published` | `github` | out or removed, with the version |
| Followed issue `closed` | `github` | `Closed as not planned`, `Closed as duplicate`, or `Closed` (by hand, without a version, withdrawn) |

- `github_fixes` also gets a row for each followed issue, and for each merged pull request while follows are
  offered and `match` is on. A pull request's names come from its title; the rest is ADR 0027 §1. With
  `match` off a followed issue is `closed` at once. With `github` Off or `match` off, large publishes tell
  nobody.
- **A broken index**: more than 25 removals, or more than 25 re-adds, in one set are ignored. A removal is told, and
  its follow deleted, only if the package is still unlisted when the DM goes out.
- **Reopened before the DM**: `github` withdraws the notice when it deletes the row.
- **One line per thing.** A second notice for the same subject before the DM replaces the version and keeps
  the first "from" version. A version already told isn't told again, so the two sources can't double.
- **A repository no longer configured**: its follows move to the configured repository that lists the same
  package, if exactly one does, so correcting a URL loses nothing. The rest are deleted after 30 days.

### 3. The DM

**One DM per member with everything waiting**, once the oldest notice is 10 minutes old and the last DM at
least 12 hours ago. However many extensions a publish touches, a member gets one. One embed, titled
`Follows · <server>`, at most 10 lines each for extensions and issues, then `and N more`:

```
**Example Scans** 1.6.7 → 1.6.9
**Old Example** was removed.
[#123](…) Reader shows no pages: out in **Example Scans 1.6.9**
[#160](…) Add a filter: closed as not planned.
Stop: /follows in the server
```

Titles are cut and escaped as in ADR 0027 §3. A notice unsent for 3 days is dropped.

### 4. Not at moderation's cost

- **Pace**: one follow DM every 10 seconds for the whole server, and only while the shared bucket holds at
  least 6 of its 10 tokens. 1,000 followers told by one publish take 2.8 hours. Longest waiting first.
- **No channel is opened twice**: Discord limits opening DMs, so notices go to the stored channel. An unknown
  channel is forgotten and opened again at the next turn.
- **A 40003**, whoever caused it, stops follow DMs, test DMs included, for **24 hours**. A second within 30
  days stops them until someone presses *Resume* on the page. Moderation resumes after 10 minutes as today,
  with nothing of this competing.
- **Refused** (closed DMs, no shared server): the member's follows are deleted. Following again is one press.
  An outage deletes nothing: other failures are tried again at the next turn.

**Setting** (group `follow`, live): `dms`, on by default. Off drops what waits and tells nothing. After the
module was Off, `Resume` moves the cursor to the change log's head and deletes waiting notices.

### 5. Who owns what

| Data | Owner | Kind |
|---|---|---|
| issues, fixes | `github` | feature |
| versions, change log | `extindex` | shared service |
| follows, notices, DM channels, the cursor | **`followstore`**, new | shared service |
| the DM limit and sender | **`memberdm`**, new, out of `cases` | shared service |

- **`internal/followstore`** knows subjects, a kind and a key, and no feature: `extension`
  (`<repository URL>|<package>`) and `issue` (`<GitHub repository ID>#<number>`, which survives a rename).
  `Offered()`, `Follow`, `Stop`, `List`, `Keys(kind)`, `Notify`, `Withdraw`, `Due`, `Told`. `main` builds it
  with whether `follow` is On; otherwise no button is drawn, a stale one answers `Unavailable.` and `Notify`
  stores nothing. It is not a module and has no job.
- **`follow`** has `/follows`, the DM job, the change log job, the leave listener, its page and health.
- `extlookup` and `github` draw and answer their own buttons (`/extlookup/follow/<row id>`,
  `/github/follow/<repository ID>/<number>`) through `followstore`. None of the three imports another.
- **`internal/memberdm`** takes `SendDM`, `DMClass` and `dmlimit.go` from `cases`, and gains:
  - the class `DMFollow` with §4's floor;
  - the result `Refused` (closed DMs, no shared server), apart from `Failed`. A case stores it as failed, as
    today;
  - an optional channel ID and nonce to send with, and the channel ID in the result;
  - the time of the last 40003, which `follow` reads each run and stores.

  `cases` keeps `DMEmbed`. A second sender would break the one limit. ADR 0026's DMs use it too.

### 6. Storage

```sql
-- owner: followstore
CREATE TABLE follows (
    guild_id     BIGINT      NOT NULL,
    user_id      BIGINT      NOT NULL,
    kind         TEXT        NOT NULL CHECK (kind IN ('extension', 'issue')),
    key          TEXT        NOT NULL,
    label        TEXT        NOT NULL,
    told_version TEXT        NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    orphaned_at  TIMESTAMPTZ,           -- its repository isn't configured since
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
    guild_id      BIGINT NOT NULL,
    user_id       BIGINT NOT NULL,
    dm_channel_id BIGINT,               -- NULL: untested
    last_dm_at    TIMESTAMPTZ,          -- the last notice
    PRIMARY KEY (guild_id, user_id)
);
CREATE TABLE follow_state (
    guild_id     BIGINT  PRIMARY KEY,
    last_change  BIGINT  NOT NULL,
    refused_at   TIMESTAMPTZ,           -- the last 40003
    needs_resume BOOLEAN NOT NULL DEFAULT false
);
```

- A follow that ends with its own DM is deleted when the DM is recorded, as its notice hangs on it.
- A decision and its notices commit together, as do the cursor and a change set's notices. A DM sent but not
  recorded before a crash may be sent twice; its nonce covers the first minutes.
- Stored about a member: what they follow, until they stop or leave, and their DM channel and last DM, until
  a day after their last follow.

### 7. Dashboard and health

Page *Follows*, `GET /api/m/follow/summary` (`settings.view`): followers, follows, DMs sent in 24 hours, waiting,
and a stop with its end. *Resume*, `POST /api/m/follow/resume`, needs `settings.follow` (Staff by default),
as the setting does. No new capability: the buttons and `/follows` are public.

**Staff don't see who follows what**, here or on the member page, only counts. It is a private choice, and
some extensions are adult ones.

**Health**: `Followers`, `DMs waiting: 40, oldest 25m`. Degraded while DMs are stopped by a 40003, or when the
oldest is over 6 hours past due.

## Consequences

- Follow DMs carry a risk that pacing lowers and can't remove: Discord may restrict a bot for DMs, and the
  same bot moderates. Hence its own module, the `dms` switch, and the stop that needs a person.
- Amendments, recorded by the slice: 0003 and 0008 (`followstore`, `memberdm`), 0011 (the button), 0017 (the
  consumer), 0020 (`follow`: Off and On), 0027 (rows for followed issues and merged pull requests).

### Slice

**`follow`**: `memberdm` as its own commit, then the rest, with docs, Vitest and screenshots. *Done*:

- **Volume**: a publish of 1,400 updates gives a follower of 25 extensions at most one DM, and none if no
  change names theirs; both sources in either order give one line; 5,000 followers keep the pace on a fake
  clock while a moderator's DM goes first.
- **Limits**: 100 *Follow* presses leave automatic DMs their tokens; a 40003 stops for 24 hours, across a
  restart; a second needs *Resume*; no second channel is opened for a member.
- **Failures**: closed DMs at follow and later; a `5xx` deletes nothing; a crash between each two steps.
- **Ends**: leave, rename, removal; 26 removals and their re-adds tell nobody and end nothing; a removed
  package listed again; a corrected repository URL; reopened before the DM.
- Off then On sends nothing old; no route returns a follower's ID.
- **Live**: the first DM, closed DMs, and a DM to a stored channel.

### Not in this version

Following pull requests, or from `/issue search` or a hint; notices for comments or labels; other channels
than DM; a list of the most followed.
