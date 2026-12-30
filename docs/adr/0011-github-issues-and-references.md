# 0011. GitHub issues and references

- Status: Accepted
- Date: 2026-12-12
- Deciders: the maintainer

The maintainer decided that a bare `#123` works where references are on, that hints fire on any message in support channels
and their threads, that `/issue search` is open to everyone and that private repositories are refused.

## Context

Members name issues as `#123`, ask whether one exists, and report in support channels what already has an open issue. The bot
is to answer all three from the server's own list of public GitHub repositories.

GitHub allows 5,000 requests an hour with a token and 60 without. A conditional request answered `304` is free when it
carries a token. The search API allows 30 a minute. A list of issues holds pull requests too, and never shows that one was
deleted or transferred. Issue forms write each answer into the body under a `### <label>` line. A repository gone private
answers `404` like a deleted one.

Writing to GitHub is [ADR 0026](0026-filing-issues-from-discord.md)'s, with a credential, client and queue of its own.

## Options

| Question | Chosen | Not chosen, and why |
|---|---|---|
| A. Modules | one, over one index | one per feature: three copies of the repositories and the token |
| B. Where answers come from | an index of all issues and pull requests in Postgres | GitHub per request: every member's typing shares 30 searches a minute, and autocomplete has 2 s; an index of open issues only: two paths |
| C. Keeping it current | a poll of what changed, and a daily list of the open ones | the whole list each poll: one update shifts every page; webhooks: admin rights on the repository and an inbound endpoint |
| D. What a hint matches | the title and one named form answer | the title alone: misses trackers with a form field for the extension; the whole body: logs, and other extensions named in passing |
| E. Extension names | a shared package, `extmatch` | a list kept by staff: a second copy of the index |
| F. Credential | a token from the environment | a GitHub App: keys and signing to read public data; a setting: a secret in settings, history and dashboard; none: 60 requests an hour, so a first read takes over 8 hours |

## Decision

### 1. The module

`internal/github` is one module and settings group. Its client is shared code, `internal/githubapi` ([ADR
0039](0039-github-client.md)). `internal/extmatch` (names in text) and `internal/httpbody` (a capped, decompressed body) are
leaves that `extindex` uses too; features never import each other.

### 2. Settings

The keys and limits are in [configuration.md](../configuration.md#github).

- **`repositories`** holds at most 10 records with `repo` as natural key ([ADR
  0010](0010-extension-repository-announcements.md) §2). The first is the default for a bare `#123` and for search. Upper
  case is refused, since `Validate` can't rewrite a value; GitHub's own casing is what people see.
- **Per repository**: `match` says whether its issues are about extensions, `form_fields` names up to 3 form labels, and an
  issue with one of up to 10 `skip_labels` is tied to no extension. One with one of up to 10 `site_labels` is a problem
  with the site (§9).
- **References run in chosen channels** (`reference_scope` `selected`), since a bare `#123` is often just a number. `all` is
  for a server that wants every channel, later ones included, without listing them. Hint channels are always a list. A thread
  counts as its parent.
- **`hints` is `off`, `trial` or `on`.** `trial`, shown as Shadow, does everything but post: it reads a thread's stored
  limits and never writes them. Hints are the part that can be wrong about what a member meant.

### 3. The token

- It comes from `GITHUB_TOKEN` or `GITHUB_TOKEN_FILE`, never from a setting, and is never logged. It needs read access to
  public repositories only. The hourly limit is the account's, so an account of its own keeps other tools from spending it.
- **Without a token** nothing is requested, and every feature answers as if the index were empty.
- **A `401` is the token's failure**, not a repository's: all requests stop, whichever feature made it, and the index keeps
  answering. A free `GET /rate_limit` every 15 minutes finds out when it works again; each repository then goes on where it
  stopped. The state is the client's ([ADR 0039](0039-github-client.md) §2).

### 4. Fetching

[github.md](../github.md#fetching) has the requests and errors.

- **Only `https://api.github.com`**, so there is no address filter. Every URL, GitHub's own next-page links included, is
  checked for host, path and canonical encoding: an escaped slash would be read differently there than by the check.
- **Issues are requested by the repository's stored ID**, not its name: a repository that takes over the name can't write
  into the index. A `301` is followed once, to that ID only; other redirects never. Before the ID is stored none is.
- **One request at a time** for each of GitHub's two limits, REST and GraphQL ([ADR 0039](0039-github-client.md) §3). A live
  lookup (§5) goes ahead of the sync job, five in a row at most, so they can't starve it. A request that never left the queue
  is no failure.
- **Reserves**: below 500 remaining requests the sync job stops until the reset, below 100 live lookups too, so references
  still work when a first read has spent the hour.
- **A body** is at most 16 MiB decompressed, read as a stream. A larger page of issues is asked for again with half the
  items, down to 10.
- **A wait GitHub asks for** is followed, up to 1 h. **Failures back off per repository**: 2 minutes, doubled each time, at
  most 1 h, ±10 %, stored so a restart keeps it. A page Postgres refuses to store is one too, so the other repositories go
  on.

### 5. The index

A job runs every 30 s, for 60 s of requests at most, and gives each repository that has work one request in turn.
[github.md](../github.md#index) has the details.

**5.1 The check**: at first sight, daily, and hourly while something is wrong. It sets the state, and only `ok` and `renamed`
have rows in use.

- **`private`**: the rows are deleted at once.
- **`not_found`, `moved`, `issues_disabled`**: the rows are kept for 7 days and not used. A `404` may mean that the
  repository went private, so its rows stop showing with the first one; a mistake undone within the week goes on without a
  new first read. The rows of a `moved` one can't be kept current.
- **Another ID under the same name** is another repository: the rows go and the first read starts over.
- **A renamed repository** is still read, by its ID. Entering its new name in the settings renames it in place and keeps its
  rows; any other change of the key is a removal and an addition.

**5.2 The first read** (backfill) lists newest updated first, 500 pages of 100 at most: 50,000 items, older ones are left
out. In that order an item updated meanwhile can repeat but none is skipped. The place is stored, so it goes on after a
restart. A place GitHub refuses starts it over once; refused again it ends as if at its cap, so it can't loop.

**5.3 The poll**, every 2 minutes, asks for what was updated after the last item seen. The interval is no setting, as a quiet
poll is free. The first page's `ETag` is kept only when that page was the last and brought nothing newer: any other would
answer `304` and hide later pages.

**5.4 The open resync**, daily (± 1 h) and after a change of `form_fields`, lists all open items. A stored open item it
doesn't list is asked for alone and deleted when gone, at most 100 a run. Before the first deletion of a run the repository's
list must answer: a repository that is gone gives the same `404` for each item. A resync that hits the 500 pages deletes
nothing. Its failures are its own, since the poll's successes would clear them. Closed items keep the form answer they were
read with.

- **The form answer** is the one under the first of `form_fields` that the body has, outside code blocks, cut to 300
  characters. Only the first 64 KiB of a body are read, and no body is stored.
- **The live lookup** asks GitHub for a number the index can't know: one above its highest, or any while the first read is
  unfinished or was cut. Else a missing number is absent, with no request. It has 5 s, waiting included, no retry, and 30 a
  minute for the module; 1,000 missing numbers are remembered for 10 minutes.

### 6. References

[github.md](../github.md#references) has the syntax.

- **`owner/name#123`, `alias#123` and `#123`**, of configured repositories with rows in use, at most 3 a message. What stands
  before the `#` names a repository whole or nothing, so `a#1` isn't the default's. Names match ignoring ASCII case only.
- **Skipped text**: code, quotes, spoilers, links (Discord shows GitHub's already), mentions, custom emoji and timestamps.
- **Limits**, in memory: one reply per channel in 10 s, the same reference per channel once in 10 minutes, 10 references per
  member in 10 minutes. The scope `github.reference_limit_exempt` lifts the last. What passes none counts against none and
  isn't queued.
- **The chain step comes after every step that answers messages.** It skips a claimed message and always passes: a reference
  annotates a message, it doesn't answer it. It never waits on Discord or GitHub ([ADR 0014](0014-action-queue.md) §1), so a
  thread the cache doesn't know counts as unlisted, and a queue keyed by channel looks up and sends.
- **A reply is best effort**: one that waited a minute is dropped, as the talk has moved on. One that reached nobody gives
  its limits back, except the member's: that bounds the live lookups one member can cause.
- **The reply** has a card per reference and pings nobody. An unknown number gets none. When the message is gone, it is sent
  once more without the reference to it; Discord's client library can't ask for that in one request.
- **Missing permissions** pause replies in that channel for 1 h. With `reference_scope` `all` the bot's cached permissions
  are checked first, and a pause doesn't degrade health: nobody picked that channel.
- **Item links** are built from the name GitHub gave last, `/issues/<n>` or `/pull/<n>`, so a renamed repository links right.
- **Links in GitHub text**: anyone can open an issue, so a title can carry a phishing link that would show under the bot's
  name. Every `://` in it is broken, control characters are removed and markdown is escaped. The only links are to the item,
  on `https://github.com/`.

### 7. `/issue search`

It reads the index only, so nothing past the first read's cap. [github.md](../github.md#search) has the options;
[ADR 0033](0033-post-here.md) says where answers go.

- **Words match the start of a title's words**, without stemming, so it works alike in every language. A number puts that
  item first in any state.
- **Without a token or with `search` off** it isn't registered ([ADR 0018](0018-access-control.md) §6); called from an old list it answers `Off.`

### 8. Names and the catalog

**`extmatch` is the one place for the name rules.** [github.md](../github.md#catalog) lists the spellings.

- **A package's names** are its own, without v1's `App: `, and its sources'.
- **Text is folded** before it is compared: invisible characters, case, width, and the accents of Latin, Greek and Cyrillic
  letters. Other scripts keep their marks, which are often vowels.
- **Whole words only**, so a name inside unspaced Chinese, Japanese or Thai text is missed. A name of several words matches
  joined as well.
- **Against false hits**: a name needs 4 letters or digits; one that more than 3 extensions share names nothing; the longest
  match wins. Of misspellings only a final `s` on words like `scan` and a version glued to the name are forgiven. A dropped
  or ignored name still takes its place in the text, so an ambiguous `Example Scans` doesn't name the extension `Example`.
  `hint_ignore` is for the rest.
- **A one-word name written as several** (`Sample Reader`) counts only when something says a name is meant: capitals,
  `extension` or `source` beside it, or an ending like `scans`. Ordinary sentences hold the same words. Everyday words alone
  name nothing; that list is English. A title in capitals can still name one by accident; leaving those out would lose more.

**The catalog job** lists each open issue under every extension its title or form answer names, and publishes that map to
`internal/extissues` for hints, `/ext` and auto responses. Readers take a finished map and never lock or read the database.

- It ignores the filters of `extensions`: an NSFW extension's issues are still issues.
- **Bounds**, applied while the names are read: 20,000 extensions, 100,000 words and 4 MiB of names. Ten large indexes would
  otherwise take hundreds of MiB at each build. What is past them is left out, and health says so.
- **It is built again** when an open issue changed, at most every 30 s or three times the last build's time, so a large map
  can't fill the time with building; the names are read again every 10 minutes. A failed build keeps the map.

### 9. Support hints

In `hint_channels` and their threads, a member's message gets a reply with up to 3 issues when:

1. **its text**, without §6's skipped text, names an extension. The first message of a forum post is read with the post's
   name. With no name in the text, its image is read ([ADR 0028](0028-text-in-images.md)).
2. **It names one or two extensions.** Three are a list, not a report. In an image it must be exactly one.
3. **They have issues** in the map: open ones first, newest updated first, then site problems, then recently fixed ones; or
   a status update is about them ([ADR 0044](0044-status-updates.md) §4).
4. **It doesn't already point at an issue**: a reference, or a link to any GitHub issue or pull request, quoted or not.

A claimed message gets none, but from its image when only its text was answered ([ADR 0028](0028-text-in-images.md), amendment
`hint-image`). Nor does a member of the scope `github.hint_exempt`: staff who name a known issue needn't hear of it. The hint never says that it is the same problem.

- **Limits per thread** are stored: an extension once, 3 hints in all.
- **The other limits are waits**, set by the server and kept in memory: a member's next hint (10 s), a member's next about
  the same extension (6 h), a channel's next about the same extension (2 min, not in threads). One count for a whole channel
  would let a hint about one extension hold back the next member's question about another. An extension held back drops out
  alone. A full map drops its oldest tenth: an early repeat is better than a hint refused.
- **Hints take at most half of the reply queue**, so they can't crowd out references.
- **Nobody can dismiss a hint.** Staff delete one like any other message, and it still counts for the thread's limits.
- **Recently fixed issues**: members keep asking about what was fixed, because their app has the old version.
  Issues closed as completed in the last `hint_fixed_days` show with the version to be on, which is the one listed, as that
  is what people can install.
  - Only once a version came out after the closing, in the order of [ADR 0027](0027-fixed-replies.md) §1. The issue is about
    the extension of its form answer, else of its title: a wrong one would name a wrong version.
  - In doubt there is no line: an extension not known to be listed before the closing (the issue may have asked for it), or
    repositories that list different versions.
  - Who or what closed the issue isn't asked, so one closed by hand counts. A wrong line costs a member an update.
  - A hint with only fixed issues doesn't hold back one with an open issue, which is news; the reverse does.
- **Site problems** (2026-12): many reports are about the site, down or changed, and nothing the extension's developers
  can fix. An issue with one of the repository's `site_labels` says so under a heading of its own. Empty, nothing changes.
  - An open one is an open issue in all else.
  - A closed one of an extension that is still listed shows for 7 days when closed as not planned, until a new version.
    Whether the site is back isn't known, so it can be wrong; later it mostly would be. It is in hints only: `/ext` and
    filing state facts.
  - **A removed extension** is told of for 90 days, with the date and the site problem it was removed with: members keep
    asking where it went, and no listed extension has the name. The issue was opened before the removal and closed at
    most 7 days before it, whatever the reason but as a duplicate; without one the bot stays silent, as it can't tell why.
  - A listed extension always wins: a message naming one is about it, and a name it shares is its own.
  - Closed ones and removals count against the limits as fixed ones do.
- **Status updates** (2026-12, [ADR 0044](0044-status-updates.md) §4): staff's own short answer about an extension comes before
  its issues, in the same card. The updates are read from a shared service, `extstatus`, as they are another feature's.
  - Names that only an update has count after the listed extensions' and before the removed ones'. `hint_ignore` holds for them too.
  - An update has limits of its own, by its ID, so one posted after a hint about the extension's issues is still told. It counts
    as an open issue does. In a thread its row is of no repository.
  - One that ended before the hint is sent isn't linked.
- **From an image**, the card says so and is only sent as a reply: without the message nothing would show
  what it is about.

### 10. `/ext`'s open issues

`/ext` shows the count of a package's open issues and up to 3 links, from the map of §8 by package, so it shows what a hint
would. Without a map, or for a package past its bounds, the field is left out: no answer isn't "none". A removed package's
answer has the site problems it was removed with (§9).

### 11. Storage, permissions, health

- **The index holds** titles, states, labels, logins, dates and one form answer. Removing a repository from the settings
  deletes its rows and hints. Hint rows go after 90 days.
- **Permissions**, whatever the settings: those of posted answers (ADR 0033) and Read Message History, to reply to a message.
- **Never Down.** Degraded with repositories and no token, with a rejected token, for a repository in any state but `ok` or
  one that keeps failing, for hints with no extension or no repository to match, and for a paused channel that was picked.

## Consequences

- The bot holds a copy of public issue data. One of a repository gone private stays unused for up to 7 days.
- A closed issue that is transferred or deleted keeps its last state here: only open ones are checked.
- A source named like a common word gives false hints until staff put it in `hint_ignore`; so does a form field with free
  text, and a stray `#123` in a reference channel shows an unrelated issue.
