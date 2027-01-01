# GitHub

Package `internal/github` ([ADR 0011](adr/0011-github-issues-and-references.md)). The module keeps
an index of the issues and pull requests of the server's public GitHub repositories and serves
references, `/issue search`, support hints and `/ext`'s open issues from it. Its settings, its health,
its replies (`render.go`), the index (`sync.go`, `resync.go`), `/issue search` (`search.go`), the live
lookup past the index (`lookup.go`), the open issues by extension it publishes to `internal/extissues`
(`catalog.go`), references (`refs.go`, `references.go`) and support hints (`hints.go`,
`hintreply.go`), and [fixed replies](#fixed-replies) (`mentions.go`, `fixes.go`, `fixmatch.go`, `fixreply.go`) are here; `/ext`'s open
issues field reads what it publishes ([extensions.md](extensions.md#ext)). Filing issues from Discord is the package's other half,
with its own token: [filing.md](filing.md).

## Modes

The module's mode (`modules` `github`: Off, Shadow or On, applied at the next start;
[architecture.md](architecture.md#module-modes)):

- **Off**: nothing runs: no sync, no replies, no `/issue`; `/ext` gets no open issues.
- **Shadow**: the `sync` job keeps the index (GitHub reads and the `github_*` rows), `filing` runs as in On, `filing-send` not at all, and
  `/ext`'s open issues and the catalog's snapshot are served from it. References and hints run as
  would-do: a reference reply is logged at info as `would reply` (`channel`, `message`, `refs`) and
  counted in health (*Would reply*), never queued; hints and fixed replies `on` behave as in their own Shadow. `/issue`
  isn't registered. Each would-be reply, also of hints and fixed replies in their own Shadow, is in the dashboard's [shadow log](shadowlog.md).
- **On**: everything runs; hints and fixed replies follow `hints` and `fixed`, whose own Shadow (stored as `trial`) stays silent.

## Settings and token

The `github` group, with every key, default and limit, and the token's variables are in
[configuration.md](configuration.md#github). How to make a token is in [setup.md](setup.md#github-token). It is never a setting and never
logged.

- **Repositories**: the first one is the default for a bare `#123` and for search. `repo` and `alias` are lower case; GitHub's own
  spelling is what members see.
- **Channel lists** are required while their feature is on, a trial included.
- **Access** ([access.md](access.md#catalog)): the scopes `github.hint_exempt`, `github.reference_limit_exempt` and
  `github.fixed_no_ping`, all Staff by default. The scopes are lists on the settings page.
  `/issue search` is public.

**Health**: *Repositories* is `None` without any. With repositories and no token it is Degraded (`No GitHub token. Set
GITHUB_TOKEN`) and requests nothing. Otherwise it shows the index's figures and a group for each repository ([Index](#index)). *Scope cache
misses* counts authors the member cache couldn't resolve while references or hints are on: they are in no scope, so hints
and the reference limit apply to them.

## Fetching

`internal/githubapi` ([ADR 0039](adr/0039-github-client.md)) is the client for GitHub's API with `GITHUB_TOKEN`, shared code
that knows no feature: `fetch.go` has the requests and limits, `closer.go` and `history.go` the GraphQL queries, `token.go` the
token's state. `main` builds one, whatever the modes, for its two users: this module and `/ext`'s [recent
changes](extensions.md#recent-changes).
It talks to `https://api.github.com` only, so
it has no address filter (ADR 0010's filter is for staff-chosen URLs); the transport uses no proxy, no
cookies and doesn't follow redirects itself.

**Requests** carry `Authorization: Bearer <token>`, `Accept: application/vnd.github+json`,
`X-GitHub-Api-Version: 2022-11-28`, `User-Agent: kei-kun/<version>` and `Accept-Encoding: gzip`. A URL
not on the API host over `https`, or with user info, is refused before anything is sent.

**Kinds**: a request is `Sync` (the jobs), `Live` (a live lookup) or `Answer` (a member waits on a deferred
answer: a recent changes query), plus the token probe (`GET /rate_limit`, free).

| | Sync | Live | Answer | Probe |
|---|---|---|---|---|
| Time limit (queue wait, headers and body) | 30 s | 5 s | 10 s | 30 s |
| Refused below remaining (of its limit) | 500 | 100 | 1000 | never |
| In a wait GitHub asked for | refused | refused | refused | refused |
| While the token is rejected | refused | refused | refused | sent |
| Place in the queue | behind the two others, at most 5 in a row | ahead of `Sync` | ahead of `Sync` | as `Sync` |

**One request at a time for each rate limit**, `core` (REST) and `graphql`, following GitHub's guidance against
concurrent requests: a slow query holds up no REST request, and at most two run at once. A waiting `Live` or
`Answer` goes ahead of waiting `Sync` requests, so it waits behind the one request in flight; after 5 of them in a row
with a `Sync` request waiting, that one goes next, so they can't starve the jobs. A request whose time limit runs out while it waits is
`ErrQueued`: it was never sent, so the caller doesn't count it as the repository failing. The limits
are checked before a request queues, again when its turn comes, and again before a `301` is followed.

**Conditional requests**: with a stored `ETag`, `If-None-Match` is sent; a `304` returns
`NotModified` and costs nothing. An `ETag` over 1 KiB or with bytes outside printable ASCII is not
kept. A `304` to a request without one is an error.

**URLs**: every URL the client requests, follows or returns is on the API host (port included) over
`https`, without user info or a fragment, and with its path in its one canonical encoding: an escaped
slash or letter (`o%2Fn`, `%69ssues`) is refused, since GitHub would read a different path than the
checks compare.

**Redirects**: a `301` is followed once, with the same `Authorization` and `If-None-Match`, and only
when its target is the request's URL with `/repos/{owner}/{name}` replaced by
`/repositories/{id}`, `{id}` the repository's stored ID: so only the check's request by name. Anything
else is a `*MovedError`: a `301` before an ID is stored, to another ID, host, path or query, or a second
`301`. `302` and `307` are never followed: a `*StatusError`, like any other `4xx`.

**Paging**: the `Link` header's `rel="next"` URL is an opaque cursor, returned as given after a check:
at most 2 KiB, a URL as above, and with the request's own path (`/repositories/123/issues`). Any other
next link is `ErrNext`. Pages are never built from numbers.

**Rate limits**: every response's `x-ratelimit-limit`, `-remaining`, `-reset` and `-resource` are kept
per resource (`Rate`); `core` gates REST requests, `graphql` queries. A `403` or `429` with `retry-after`, or with no
requests remaining, is a `*RateLimitError` with the time to try again: the `retry-after` wait, or the
reset but at least 1 minute away (a reset already past mustn't mean a request per run), at most 1 h. A
shorter wait never cuts a longer one short. Every request, the probe included, is refused until then
without being sent. Only a query refused because the `graphql` limit is used up, by a `403` or by an error in a
`200`, holds back queries alone; with `retry-after` it holds everything too. A refusal for a
rate limit that names no time holds the queue it came from for a minute: a `429` without either header, a `403`
without them whose message names a rate limit, or such an error in a query's `200`. Each next one in a row holds it
twice as long, up to 1 h, until a request on that queue goes through; each wait is logged at warn. Its
`*RateLimitError` has the status in `Code` and counts as a failure of what was asked for (the repository, its
resync or its closing query), which backs off and shows in health: one repository that is always refused doesn't
keep the others from their turn. Any other `403` is a plain `*StatusError` (the caller's backoff applies).
Below the reserves above, requests are refused until the limit resets.

**Bodies**: gzip is decompressed by the module (shared package `httpbody`, which `extindex` uses too),
at most 16 MiB decompressed (`ErrTooLarge`; a gzip bomb stops at the cap), and decoded as a stream: an
issues page item by item. Decoding fails closed: anything after the JSON value but whitespace, a
repository without `id` or `private`, or an issue whose `number` isn't the one asked for is
`ErrDecode`. The body is read to its end so a gzip checksum is checked. The first 4 KiB of a body that
isn't read (a `301`, an error status) are drained so the connection is reused.

**Errors** have fixed texts and never carry the token, since they reach the repository's `last_error`
and health:

| Error | Meaning |
|---|---|
| `ErrURL` | a URL refused before sending (above) |
| `ErrConnect` | the connection, TLS or the body read failed |
| `ErrTimeout` | the request's own time limit ran out after it was sent |
| `ErrQueued` | the time limit ran out while waiting for the request in flight; nothing was sent |
| `ErrTooLarge`, `ErrTruncated`, `ErrEncoding`, `ErrDecode` | the body was over 16 MiB, cut short, badly encoded or not the expected JSON |
| `ErrNext` | the `rel="next"` link was refused |
| `ErrTokenRejected` | `401`, or not sent while the token is rejected |
| `*StatusError` | any other status (`HTTP 404`, `HTTP 410`, `HTTP 302`, …) |
| `*MovedError` | a `301` that isn't followed |
| `*RateLimitError` | GitHub's rate limit, or a reserve; `Until` says when to try again, `Code` is the status of a refusal that named no time |

When the caller's own context ends first, the error wraps its `context.Canceled` or
`context.DeadlineExceeded` instead: the caller's budget ran out, not GitHub.

## Index

The `sync` job (`sync.go`, registered only with a token) keeps `github_items`: every issue and pull
request of each configured repository, with its title, state, labels, author, comment count, dates and
one issue-form answer (`form_value`); never the body. `github_repos` holds each repository's progress.
A run every 30 s brings the stored repositories in line with the settings (a removed one's row goes
with its items and hint rows), applies the 7-day rule, then gives each due repository one request in
turn, round robin from settings order (starting one further along each run), until 60 s of requests
are spent or none has work left. Each request is one step:

1. **The check** (`GET /repos/{repo}`) on first sight, daily, and hourly in any state but `ok` and
   `renamed`; also at once when an issues list answers `404` or a `301` that isn't followed (once a
   run), so a repository that went away is told apart from one that moved.
2. **The backfill**, once: `state=all&sort=updated&direction=desc&per_page=100`, one page a step,
   following `rel="next"` (stored as `backfill_cursor`, so it goes on across runs and restarts), at
   most 500 pages (`backfill_capped`: older items are left out). The highest `updated_at` of the first
   page becomes `since`; an empty repository's `since` is the Unix epoch. A cursor GitHub refuses (a
   `400` or `422` to it, a `404` to it after that run's check found the repository, or a `rel="next"`
   the paging check refuses) restarts the backfill from page 1 once (`backfill_restarted`, `since`
   and the stored items kept); a second refusal ends it as capped, and the poll takes over, except
   when no page was ever listed: there is no `since` to poll from, so that refusal is an ordinary
   failure with its backoff and the backfill stays. The marker clears when a backfill ends.
3. **The incremental poll**, every 2 minutes once backfilled: keyset paging on
   `state=all&since=<since>&sort=updated&direction=asc&per_page=100`. Each item is upserted and `since`
   moves to the last item's `updated_at`. A full page asks again with the new `since` (`since` is
   inclusive, so the boundary item repeats, and an upsert equal to the stored row writes nothing);
   while a full page ends on the `since` it was asked with, the poll follows `rel="next"` instead, so a
   burst of one `updated_at` can't loop; a short page ends the poll, as does a full page ending on its
   `since` with no `rel="next"`. The first page is conditional on the `ETag` stored for it, kept only
   when that page was also the last and `since` didn't move (an `ETag` of a first page with pages
   after it would answer `304` and hide updates past a burst): a quiet repository is a free `304`
   that writes nothing. The poll's schedule and a `rel="next"` being
   followed are kept in memory; a restart polls at once.
4. **The open resync** (`resync.go`), once the backfill has finished: `state=open`, every page,
   each item upserted. It runs right after the first backfill, daily after that (± 1 h, a jitter
   fixed by the repository and the last resync's time, so a restart keeps the schedule), and at
   once when the record's `form_fields` differs from the one the last complete resync parsed with
   (`github_repos.form_fields`); a change during a backfill waits for it to finish. An item stored
   as open, not listed and not updated since the resync started is confirmed with
   `GET /repositories/{repo_id}/issues/{n}`: a `200` upserts it (closed in between, or missed by the
   list as items shifted between pages), a `301` deletes it. A `404` or `410` deletes it too, but
   the first one of a run is checked first with `GET /repositories/{repo_id}/issues?state=open&per_page=1`,
   since a repository that went away (or disabled its issues) answers the same for every item: a
   `200` there and the confirmation is asked again; a `404` asks for the repository check and a
   `410` is `issues_disabled`, the rows kept either way. A confirmation failing for its item (a
   `5xx`, a bad body) skips that item until the next resync. At most 100 confirmations a run for
   the module; the rest wait for the next run. When nothing is left to confirm the resync
   completes, storing `form_fields` and `resynced_at`. Its progress is kept in memory across runs;
   a restart starts it over from page 1, and `form_fields` isn't recorded until one completes.

   **The resync's failures** are its own, not the repository's, so the poll's successes don't
   clear them: a list page failing (connection, timeout, `5xx`, another `4xx`, a refused next
   link, an unstorable page) starts the resync over after 2 min × 2^(n−1), at most 1 h, ±10 %
   (in memory, logged at warn on the first failure and when its kind changes, at info on
   recovery); a confirmation losing its connection or timing out, or 5 confirmations in a row
   failing for their items, waits the same with the run kept. The failures go with the
   repository's removal, its dropped index or `issues_disabled`, and follow a rename in place.
   Health shows the *Full check error*, its failures in a row and its next try in the repository's
   group, and degrades (`Full check failing`) once the resync has failed for over a day. A `404`, `410` or unfollowed `301` to a page is the repository's (its state, or the
   check), and the run's budget, GitHub's limit or a rejected token end the run with the resync
   kept. A resync stops at 500 pages like the backfill;
   one that stops there confirms nothing, since the items it didn't reach may be open. It runs
   while no poll is due, so it never delays one.

Once the check has stored a repository's ID, its issues are listed at
`/repositories/{repo_id}/issues` and single items requested at `/repositories/{repo_id}/issues/{n}`
(the resync's confirmations, live lookups), not by name; a transferred item's `301` there is never
followed: a repository that takes the configured name between
daily checks can't write into the index; the check sees its other ID and starts over. A page over
16 MiB is asked for again with `per_page` halved, down to 10, before it counts as a failure. A page
listing one number twice is stored once (the latest updated).

**Changing a repository's key** in the settings is a removal and an addition (the old key's rows go
and the new key backfills from the start), except after a rename on GitHub: a removed repository in
`renamed` whose stored `full_name`, lower-cased, is a key added in the same change is renamed in place
before the removals. Its row takes the new key in state `ok`, its items and hint rows follow through
`ON UPDATE CASCADE` (`00021_github_rename.sql`), and its sync progress and in-memory poll schedule
are kept: the next run checks the new key (`checked_at` cleared) and requests nothing for its items
beyond their usual schedule. Not when the new key is already stored, nor while the old key is still
configured.

**Upserts** never move an item back to an older `updated_at` (a live lookup or a resync page
answered before a poll's newer write; equal times still write, so a form-field re-parse lands),
and write nothing when the repository's stored ID isn't the one the writer read (a live lookup in
flight while the repository is recreated under its name).

**States** (`github_repos.state`), set by the check and the issues list:

| Outcome | State | Rows | Health |
|---|---|---|---|
| `200`, public, `full_name` the configured name (ignoring case) | `ok` | used | `OK` |
| `200`, `private: true` | `private` | deleted at once, with the sync progress | Degraded `Private. Not read` |
| `200` with another `full_name` (through the stored-ID redirect) | `renamed` | used; syncing goes on by the stored ID | Degraded `Renamed to <full_name>. Update the setting` |
| `301` not followed (before an ID is stored, or to another ID) | `moved` | kept, not used | Degraded `Moved. Enter the new name` |
| `404` | `not_found` | kept, not used | Degraded `Not found. Check the name` |
| issues list `410` | `issues_disabled` | kept, not used | Degraded `Issues are off on GitHub` |
| `200` with another `id` under the name | `ok` or `renamed` | deleted; the backfill starts over | |

In `issues_disabled` the hourly check is followed by one issues list, which decides; a `200` there
moves the repository back to `ok` (or `renamed`). **The 7-day rule**: a repository in `not_found`,
`issues_disabled` or `moved` for 7 days (from `state_since`, which a repeated outcome doesn't move) loses its
items, the hint rows of its issues and its sync progress; back within the week, it resumes from the
stored `since` without a backfill. Readers use rows only in `ok` and `renamed`.

**Item links** are built from the stored `full_name` as the check found it, not the configured key:
`https://github.com/<full_name>/issues/<n>`, `/pull/<n>` for a pull request, so a renamed repository
names and links its current name. `github_items` keeps no URL.

**Extension fields** (`formfield.go`, pure): with `form_fields` set, each item's body is read at upsert for
the answer of the first configured label it has a heading for: line endings made `\n`, a heading is a
line `### <label>` outside a fenced code block (```` ``` ```` or `~~~`, up to three spaces indented,
closed by the same marker), labels compared after trimming, NFKC and case folding; the answer is the
lines up to the next line starting `### ` outside a fence, or the end, trimmed, `_No response_` as
empty, control characters removed (line breaks and tabs made spaces), cut to 300 runes. Only the first
64 KiB of a body are read, cut back to a rune boundary. A body edit changes `updated_at`, so the
incremental poll re-parses it. Issues [filed from Discord](filing.md#title) get their extension's name
for the title from the same fields.

**Language fields** (`language_fields`) name the field with the extension's language in the same way, for an issue filed
from Discord about [an extension the member picked](filing.md#the-extension). No stored issue is read for them, so a change starts no resync.

**Failures** (connection, timeout, `5xx`, other `4xx`): per repository, 2 min × 2^(n−1) after the n-th
failure in a row, capped at 1 h, ±10 % jitter, stored on the row (`next_at`, `failures`,
`last_error`), so a restart keeps it. Logged at warn on the first failure and when its kind changes,
at info on recovery. A page the database refuses for its data (SQLSTATE classes 21 to 23) is the
repository's failure (`Not storable: SQLSTATE <code>`), not the run's. Not failures of the repository, ending the run with nothing recorded: the run's
budget running out, GitHub's rate limit (unless the refusal named no time) or a reserve (the client holds the
requests until then), and a request that timed out waiting behind a live lookup (`ErrQueued`), and a `401` (the token state,
below).

**Purge**: hint rows older than 90 days are deleted once a day.

**Health**, with repositories and a token: *Issues and PRs* of all repositories, the oldest *Last sync* (in
memory) and *Calls left* with *Limit resets* once a response reported it; under *Technical*, *Lookups without
answer* once one was; and *Extensions used* while the catalog is cut ([Catalog](#catalog)). Then a group per
repository, named by its `full_name` (its key when renamed): *Issues and PRs*, *Last sync*, the *First read page*
while it runs or *First read* `Cut short: too many issues`, and a failure's *Error*, *Failures in a row* and *Next try*.
Degraded, `GitHub token rejected` first, while the token is rejected; while `hints` is on or in Shadow
and hints have nothing to match, one problem leading to the page that fixes it:

- the `extensions` settings invalid: `Hints: Extension settings not valid`;
- no repositories configured: `Hints: No extension repositories. Add one`;
- repositories configured but the last map built from an empty catalog: `Hints: No extensions read
  yet` (the *Extensions* row has each repository's failure);

and a problem per repository, leading to `repositories`, while it is in any state but `ok`, fails with
a `4xx` or an unstorable page, or fails for the third time in a row. Never Down.

## Live lookup

`(*Module).Lookup(ctx, repo, number)` resolves a reference to an item: from the index, and
past it from GitHub, `GET /repositories/{repo_id}/issues/{n}`, when the index can't tell:

- the number is above the highest the index holds; or
- the index is partial: its backfill hit its cap, or hasn't finished (it lists newest updated first,
  so older numbers come last).

In a repository with a complete index, a number up to the highest that the index doesn't hold is
absent (deleted or transferred) with no request. Nothing goes to GitHub without a token, while the
token is rejected, for a repository whose rows aren't in use or whose ID the check hasn't stored, or
for a repository that isn't configured.

- **One request**, no retry, no wait on GitHub's rate limit: a `retry-after` window or the 100
  reserve gives up at once without a request (the client's `Live` kind). The whole call, database
  reads and the wait for the one request in flight included, takes at most 5 s.
- **At most 30 a minute** for the module (a sliding window of the last 30 sent); over it, the lookup
  gives up. A slot is taken only once the client would send (no wait GitHub asked for, above the
  reserve).
- **One at a time per number**: a second lookup of a number in flight waits for the first and reads
  its answer from the index. When the first left neither a row nor a negative-cache entry (its
  caller gone, its time up), a waiter looks it up once more, as the one in flight if none is; a
  waiter that already did gives up.
- A `200` upserts the item (its form field parsed); a `301`, `404` or `410` goes into a **negative
  cache** of 1000 entries (least recently used dropped first) for 10 minutes, checked before the
  limit. A `401` rejects the token.
- A lookup given up (rate limited, failing, out of its 5 s, database reads included, over the
  limit) counts in health, never in the repository's backoff; one whose caller's context ended
  (shutdown) doesn't count. Lookup then returns not found with no error: the reference gets no
  reply.

`Lookup` makes an outbound request, so it is for jobs, interactions and queued work, never an event
handler or chain step ([ADR 0014](adr/0014-action-queue.md) §1): the references step hands it to
its reply queue. A repository whose rows aren't in use resolves nothing, the items it still stores
included.

## Token

A `401` to any request, whichever feature made it, puts the client in the `token_rejected`
state (`githubapi`, `token.go`), logged at error once: health is Degraded (`GitHub token rejected`), every request
stops, and references, search, hints and `/ext` go on reading the index. No repository counts it as a
failure. Every 15 minutes one probe is sent, `GET /rate_limit` (free), by the first to ask whether the token is all
right (`TokenOK`; here the sync job at each run); the others are told no until its answer. Its first `200`
resumes syncing in the same run where each repository left off. A probe in a wait GitHub asked for
waits it out. The state is in memory: after a restart the first request finds out again.

## Catalog

The `catalog` job (`catalog.go`, ADR 0011 §8) builds the snapshot support hints and `/ext` read: the
extensions of the server's extension repositories, and for each its display name, the open issues
that name it and the recently [fixed](#fixed-issues) ones. It publishes it to `internal/extissues`, a shared service in memory that imports no
feature ([ADR 0017](adr/0017-extension-index-service.md)). Like `sync`, it runs only with a token.

**The catalog** is the extension index, `extindex.Service` ([extensions.md](extensions.md#catalog)),
a shared service `main` passes to `github.New` through the module's own `Catalog` interface
(`Extensions`, `Configured`, `Listed`): every listed package once, its names merged across repositories,
bounded while it is read. The repositories are the `extensions` group's ([extensions.md](extensions.md#settings));
the module reads no announcement setting and no other feature's table. The matcher is `extmatch.New` over it
with `hint_ignore`'s names (word boundaries, the joined form, the 4-character minimum, ignored and
ambiguous names; ADR 0011 §8).

**Spelling**: in messages, issue titles and form values alike, a name whose last word ends in `scan`,
`toon`, `manga`, `manhwa`, `manhua` or `comic`, with or without a final `s`, is found by the other
spelling too (`Example Scan` finds `Example Scans`), unless some extension's name is spelled that way.
An ignored name is ignored in both, except a spelling that is another extension's own name. A
version glued to a name (`Examplescans1.4.24`: numbers joined by dots, right after a letter) is
split off first. No other typo is corrected.

**A one-word name written as several** (`Sample Reader` for `SampleReader`; two to four words, with spaces, a
hyphen or an underscore between them) is found when each word starts with a capital or a digit (in a line where
half the words or more have a small letter), when `extension`, `ext` or `source` stands right before or after them
(a version or a language in brackets may stand between), or when the last is
`scan`, `scanlation`, `scantrad`, `fansub` or `translation` (also with `s`) after 4 letters or more. Words that are
all everyday ones or numbers (`All Manga`, `read manga`) name nothing. An extension whose name is spelled as typed
wins, and ignoring either spelling ignores both.

**Bounds** (`extmatch.MaxCatalog`, `MaxCatalogWords`, `MaxCatalogBytes`): at most 20 000
extensions, and names whose forms come to at most 100 000 words (a multi-word name's joined form
counting as one) and whose bytes, as given plus their forms, come to at most 4 MiB. The catalog
reads packages 50 at a time in primary-key order (repository URL, then package) and stops at the
first package or name past a bound: that name's extension is left out whole (one a repository read
earlier kept included), and everything after it. Names too short to match, and extensions left with
none, aren't kept. A cut is logged at warn when it starts and shown in health (*Extensions
used*).

**The map**: the open issues, not pull requests, of the repositories with `match` `on` whose rows are
in use (`ok` or `renamed`, checked), read 1000 at a time by number. An issue is listed under every
extension its title or its `form_value` names, once each. One with a label of the repository's
`skip_labels` (*Ignored labels*; compared after trimming, NFKC and case folding) is left out: it is
in no hint, no `/ext` answer, no auto response's extension line and none of their counts, while
`/issue`, references and live lookups still find it. Per extension the map keeps the numbers and
the newest 3 (newest updated first; a tie keeps the repository first in settings order, then the
lower number), titles cut to 101 runes (one past the 100 a hint shows, so its cut still shows); an
issue under several extensions is kept once. The display name is the first the catalog kept, cut to 61
characters. Links are built when read, from the stored
`full_name` ([Item links](#index)).

**When it is rebuilt**: the job looks every 10 s, each run under a 1-minute deadline (a hung read
fails the run, and the host restarts the job with its backoff).

- **With the catalog read again**: when no map exists yet, 10 minutes after the last read, or when
  `hint_ignore` changed. The matcher is rebuilt only when the read catalog (a SHA-256 of its
  extensions, names and cut) or `hint_ignore` differs from the published map's; otherwise it is
  reused. A change in the extension repositories shows at the next read.
- **From the published matcher**, without reading the catalog: when the `match` `on` repositories,
  their rows' use, their names, whether their backfill listed a page, their `skip_labels`, `site_labels` or `hint_fixed_days` changed
  (the labels are stored: nothing is fetched); and when an item
  write changed an open issue (one that is open or was: the sync job's upsert counts them, a live
  lookup's too, a resync's deletion and rows dropped with their repository count as such), no sooner
  than 30 s, or 3× the last build's time when longer, after the last build. The change waits
  meanwhile; nothing is lost.

The new snapshot is built off the event path and published atomically; readers keep the old one until then
and never take a lock, read the database or call GitHub. A failing build (the database, the catalog,
the deadline) keeps the published map and the reason to rebuild.

**Readers** (`extissues.Service`) take `Current`, one snapshot for all their calls: `Find` (the packages
a text names), `Screen` (those the lines read in an image name), `Extension` (a package's name, count,
up to 3 open issues, up to 3 fixed ones and their version, up to 3 closed [site problems](#site-problems)), `Gone` and
`Removed` (the [removed extensions](#site-problems): their matcher, and one's name, date and up to 3 issues), `Open` (the numbers of all its open issues in a repository, for
[likely duplicates](filing.md#duplicates)) and `Indexed`. Auto responses' [Show extension](autoresp.md#show-extension) reads
them so. `/ext` uses
`OpenIssues(pkg)`, the count and up to 3 issues, `ok` false when there is nothing to count: nothing
published (no token, the module Off, no build since the start), no repository with `match` `on` whose
rows are in use and whose backfill listed a page, or a package the snapshot doesn't hold (past the cut,
without a name the matcher can use, or listed since the last read). A held package with no issue is a
count of 0, and a rejected token keeps the published snapshot serving (Token). The issues `/ext` shows
are those a hint picks for a message naming that extension (`TestOpenIssuesAsHints`). Readers run
while the job publishes without a lock (`TestOpenIssuesDuringRebuild`, under `-race`). Measured
(`TestScaleCatalog`): on a snapshot of 17 714 extensions over 10 × 50 000 open issues, one call takes at
most 30 µs.

### Fixed issues

The map also lists recently fixed issues (`mapFixed`) for hints, while `hints` isn't `off` and `hint_fixed_days`
isn't 0: the issues, not pull requests, of the same repositories closed as completed in the last `hint_fixed_days`
days, but those with one of `skip_labels`. They are matched as for [fixed replies](#fixed-replies), stricter than open ones: an
issue is about the extension its form answer names when that is exactly one, else about the one to three its
title names. Closed as not planned or as a duplicate never counts. At most the 1000 newest closings
of a repository are read. An issue is listed under an extension only when the version listed now came out after
the closing: the version is the one people can install, not the one with the fix. When a version came out is
`Listed`'s `At` and `Since` ([extensions.md](extensions.md#calls)), ordered as for [fixed replies](#fixed-replies):
seen after the closing, and either not listed yet at a check after it, or seen an hour or more after it, or found by
two checks at most three polls (15 minutes if longer) apart. No line for:

- an extension without a new version since the bot first read its repository: when it came out isn't known;
- one not known to be listed before the closing (`Listed`'s `Added`), at any version: the issue may have asked for it. A new
  package name counts as a new extension, and nothing is known from before the bot first read the repository;
- a removed one, and one rolled back to an older version;
- one that several repositories list, unless all list the same version and each since the closing;
- one that shares its display name with another extension, unless the issue is about both and both have the same
  version.

Per extension the map keeps the version and the newest 3 closings. Closed by hand counts as completed: only fixed
replies ask GitHub what closed an issue. A new version, a rollback, a removal or a changed label shows at the next
catalog read, at most 10 minutes later, and so does an issue's end after `hint_fixed_days`.

### Site problems

An issue, not a pull request, with one of its repository's `site_labels` (*Site problem labels*) and none of its
`skip_labels` is a problem with the site, not the extension (`siteproblems.go`). Labels compare as ignored ones do. Hints show
them apart. Without `site_labels` nothing is read for this.

| | Extension listed, issue open | Extension listed, issue closed | Extension removed |
|---|---|---|---|
| Matched | as any open issue | as [fixed ones](#fixed-issues) | as fixed ones, against removed names alone; not when the form answer names one listed extension |
| Which | all | closed as not planned | open, or closed other than as a duplicate; opened before the removal, closed at most 7 days before it |
| Until | closed | 7 days after the closing, or a version first listed after it | 90 days after the removal, or listed again |
| Shown in | hints; `/ext`, auto responses and filing as any open issue | hints | hints, `/ext` |

- **Removed** is what `extindex` says (`Removed`, [extensions.md](extensions.md#calls)): in none of the extension
  repositories, since the latest date one removed it. A name that finds a listed extension is left out, and the whole
  extension when it is its display name. A longer listed name that holds a removed one isn't it. Names in `hint_ignore` are left out too.
- **A closed one** isn't listed under an extension that shares its display name with another, unless the issue is about both.
- **Its label** decides at the next build: a change on an open issue shows within a minute, on a closed one at the next
  catalog read, at most 10 minutes later. That holds for removals and the ends in the table too. A label renamed on
  GitHub keeps its old name on the stored issues until GitHub updates them: both belong in the setting.
- **Bounds**: per repository the open ones, then the newest closings, 1000 in all; the spellings of a label are found
  among the 10 000 most used. Measured (`TestScaleCatalogSite`): over 22 000 items, 2200 of them site problems, with 600
  removed extensions, the build takes about 60 ms more and the map 0.7 MiB.

**The labels to pick from**: `GET /api/m/github/labels` (`settings.view`) lists the labels on each repository's stored issues,
most used first, at most 200, without those the setting can't hold (one with `|`).

## Replies

`render.go` builds every message the module posts (§6, §7, §9 of the ADR), pure, in English for now
(`Msg.English()`; the server and interaction locales come with `i18n-bot`). Its text is the `github`
namespace (`locales/en/github.json`); titles, labels, logins and repository names are arguments, never
translated.

**No ping, ever**: every reply carries an empty `allowed_mentions` (no parse, users or roles, no
replied user), so Discord pings nobody whatever the text holds. A reply to a member's message
(references, hints) sets `message_reference` to that message alone. disgo drops `fail_if_not_exists`
when false (`omitempty`), so Discord's default applies and a reply to a message deleted meanwhile is
refused; the sender then sends it once more without the reference (ADR 0011 §6). `TestWire` pins the
JSON that goes out.

**Text from GitHub** (titles, labels, logins, repository names), and an extension's name in a hint, goes through, in order:

1. the text rule (`discordfmt.Plain`, the extension index's rule moved there): whitespace runs, line breaks
   included, to one space; control, format and line or paragraph separator characters stripped, the
   zero-width joiner and non-joiner kept. So a title can't start a line of its own (a heading, a list
   item, a forged search row), reorder the text after it (bidirectional overrides) or hide characters;
2. defusing: a zero-width space after the `@` of `@everyone` and `@here`, and after the `:` of every
   `://`, so no URL in the text links (Discord's link pattern needs `://` whole; a zero-width space after
   it isn't whitespace to Discord, so the link would still match there);
3. escaping (`discordfmt.EscapeInline`): a user, role or channel mention, custom emoji or timestamp
   loses its closing `>` to an escape and doesn't render, and markdown shows as typed.

The author line isn't escaped (Discord renders no markdown there); it gets the text rule only.

**The compact embed** (a reference, or a search choice picked): title `#123 <title>` linking to the
item, the repository (`owner/name`) as author line, the description `<state> · <labels> · by <login> ·
<n> comments` (up to 5 labels, a part left out when there are no labels or no login), coloured by state
and dated by the item's creation. With `embed_image` on (the default) its image is GitHub's card for the
item, the one GitHub's own link preview shows:
`https://opengraph.githubassets.com/<key>/<owner>/<name>/issues/<n>` (`/pull/<n>` for a pull request),
from the same repository name as the item's link, and none when the item isn't linked. The key only
names GitHub's cached copy; it is the item's `updated_at` in Unix seconds, so a changed item (state,
title, labels, comments) gets a new URL and Discord's media proxy, which caches by URL, fetches a new
card. Discord fetches the image, not the bot: it costs no GitHub request. The search list and the hint
carry no image.

| State | When | Colour |
|---|---|---|
| Open | open issue or pull request | green |
| Draft | open draft pull request | grey |
| Merged | merged pull request | purple |
| Closed | issue closed as completed (or without a reason) | purple |
| Closed | issue closed as a duplicate | grey |
| Closed as not planned | issue closed as not planned | grey |
| Closed | pull request closed without merging (a closed draft too) | red |

A locked item shows its state like any other: the index doesn't keep `locked`.

**The reference reply**: one compact embed per reference, at most 3.

**The search list**: title the total count (`42 matches`, `No matches`; a total below the items given
counts the items), the repository as author line, then up to 10 lines `[#123](url) · <state> · <title>`.

**The hint**: title `Open issues with Example Scans`, then up to 3 lines `[owner/name#123](url)
<title>`. When the issues are about two extensions the title holds both names (`Open issues with Example
Scans and Other Reader`) and each line starts with the name of its own, or both: `Other Reader:
[owner/name#123](url) <title>`. Two extensions of one name show it once, in the title only. An extension
none of the issues is about isn't named. Below the open issues stands `Same problem? It's already reported, so
please wait for a fix.` [Fixed issues](#fixed-issues) follow the open ones, in the same 3 lines, under
`**Recently fixed**`; after them `Make sure you're on **Example Scans 1.6.33** or newer.`, once per extension.
[Site problems](#site-problems) stand between the two, under `**Site problem**`, open ones first, and end with `Reported as a problem
with the site, not the extension. No need to report it again.` The title names only the extensions of the first group:
without open issues it is `Site problem: Example Scans`, without those either `Recently fixed: Example Scans`. The hint
never says that it is the same problem.

With [status updates](#status-updates) those come first and the first makes the title, `Status update: Example Scans`: its short
answer, then `[Full update](url) · <date>`. A second one follows under a heading like that title, then the issues as above, the open ones
under `**Open issues**`, those of removed extensions under `**Removed**`. An issue's line starts with its extension's name as soon as the hint is about two.

Of removed extensions the hint is `Removed: Gone Comics`, the issues' lines, and `**Gone Comics** was removed on <date>
because its site is down or broken.`, once per extension.

**Links** are made only to `https://github.com/` URLs of at most 200 bytes of letters, digits and `-._/`
(GitHub's `html_url` always is one), so a link can't break out of its markdown or point elsewhere; any
other URL shows the number unlinked.

**Limits**, by construction (Discord's are in UTF-16 code units; markdown escapes double a character
at most, as does a character outside the BMP):

| Text | Cut |
|---|---|
| Embed title `#123 <title>` | to 256 units, escapes included, never splitting an escape from its character, nor a character from a combining mark, emoji modifier or joiner after it |
| Label | 50 runes (GitHub's limit), then escaped |
| Login | 39 runes (GitHub's limit), then escaped |
| Repository, author line | 256 units (Discord's limit) |
| Repository, hint line | 140 runes (the settings' limit), then escaped |
| Search line's title | 80 runes, then escaped, then to its line's share of the description: the 4096 units left, less a line break each, shared equally among the lines still to come. A line whose number and state alone take its share ends the list, so any state word in any catalog fits |
| Hint line's title | 100 runes, then escaped |
| Extension name, hint | 60 runes, then escaped; in the title also to its share of the 256 units |
| Extension version, hint | 30 runes, then escaped |
| Issues beside status updates | the last left out until the description fits |

The worst cases, checked in `TestWorstCase` with every text (repository included) at its cut and at
four times it, made of characters that grow (`*`, `\`, `😀`, `@here`, `<@&1>`, `a://`, `e` with a
combining accent), the largest number and comment count, the longest state and the longest link; the
largest of each column:

| Reply | Title (256) | Description (4096) | Author (256) | Total (6000) |
|---|---|---|---|---|
| 3 references | 256 | 641 | 256 | 3453 |
| Search list, 10 lines | 21 | 4019 | 256 | 4296 |
| Hint, 3 lines | 254 | 2877 | none | 3145 |
| Hint, 3 lines, 2 of them fixed | 254 | 3323 | none | 3591 |

`TestListBudget` renders the search list with a 40-unit state word: 10 lines in 4095 units.

## References

In `reference_channels` and the threads under them, or with `reference_scope` `all` in every channel,
thread and forum post (ones made later included; the list is kept, not read), a member's message naming an issue or pull
request of a configured repository gets a reply with its compact embed ([Replies](#replies)).
`references` on, a token and at least one repository are needed; without a token nothing is
answered. Only members' text is read: default messages and replies, not from bots, webhooks or the
system (a thread's creation notice carries the thread's name and isn't read).

**Syntax** (`refs.go`, pure): `owner/name#123` (a configured key), `alias#123`, and `#123` for the
first repository. The number is 1 to 2³¹−1 with no leading
zero; the reference isn't preceded by a letter, digit, mark, `_`, `/`, `\` (an escape), `&` or `#`,
nor followed by a letter, digit, mark (a keycap's) or `_`. The run of letters, digits, marks and
`_/-.` before the `#` is the prefix: it names a key or alias whole or nothing (`a#1`, `é#1` and
`x/owner/name#1` name nothing; `fixed.#1` and `-#1` are bare references). Keys and aliases match
ignoring ASCII case only, so no Unicode case mapping (the Kelvin sign) makes text match one. Only repositories
whose rows are in use (`ok`, `renamed`) count; a reference to any other is ignored and takes no
place. At most 3 distinct references per message, in order of appearance.

**Skipped text**, removed before the search (each span becomes a space): code blocks and inline
code, block quotes (`> ` lines, everything after a `>>> ` line), spoilers, masked links, URLs
(Discord already unfurls GitHub links), user, role and channel mentions, slash-command mentions,
custom emoji and timestamps.

**Limits**, in memory (a restart forgets them):

| Limit | Bound |
|---|---|
| per channel | one reply per 10 s; a thread is its own channel |
| per reference | the same reference in the same channel once per 10 minutes; the message's other references still go out |
| per member | 10 references per 10 minutes across channels, a message cut to the room left (9 in the window and `#4 #5` answers `#4`); members in `github.reference_limit_exempt` (from the caches; a member the cache can't resolve is in no scope) are exempt |

A message no limit admits gets no reply and counts against none of them; it isn't queued for later.
A reply that goes out to no one gives back its channel slot and its per-reference entries (the
member's count stays): every reference unresolved, dropped by a full queue or at shutdown,
references off or the channel paused by the time it runs, waiting at least 1 minute (expired by
the queue, below), or a send that failed. So a typo followed by the right number within 10 s still gets its answer. The maps are bounded (10 000 references, 10 000
members, 1000 paused channels; expired entries go first; past a bound a message gets no reply, and a
new pause replaces the one ending soonest).

**The chain step** (`references.go`) runs after every step that answers messages, skips a message an
earlier step claimed, and always passes: a reference annotates a message, it doesn't answer it. It
never waits on Discord or GitHub ([ADR 0014](adr/0014-action-queue.md) §1): a thread's parent comes
from the channel cache only (an uncached thread counts as an unlisted channel, with no REST call);
a message without a `#` ends there, before anything is built for it; its one database read, which repositories have rows in use, runs under `db.Bound` and only once the
in-memory limits (the channel's slot, the member's cap, the per-reference entries, a pause) would
admit the message. It takes the limits and queues the reply.

**The reply queue** is an `actionq` queue keyed by channel, its job `actions`: 2 workers, 100
replies and 1 MiB estimated (each reply sized by `memsize`, well under 1 KiB), 30 s per reply
(three live lookups of at most 5 s, then the send), Degraded at 50 waiting or the oldest waiting a
minute (since replies expire at a minute, the age shows only while both workers are busy past a
waiting reply's minute). A worker reads the settings again (references turned off meanwhile send nothing), resolves
each reference from the index and past it through the live lookup (a database error on one leaves
it out, logged; the rest are sent), renders the reply and sends it. A reply or hint that has
waited at least 1 minute (the queue's `MaxAge`) is expired by the queue rather than run: never
sent, its limits given back when a worker takes the next reply or a waiting worker wakes at its
minute (also during a global rate limit), so with both workers busy nothing expires until one
finishes; counted in the queue's *Expired* and logged at info at most once a minute (`actions
expired`). The module is a `core.Drainer`: the host drains the queue at shutdown, after its
shards, with anti-spam's.

**Global rate limit**: while Discord or Cloudflare has the bot wait out a global 429
([operations.md](operations.md#discord-rate-limits)), the workers start no reply; replies stay
queued in order, and health is Degraded, with when the wait ends. A reply held for a minute expires at its minute, as above, not
when the reset passes; the rest are sent when it passes. A shutdown during the reset drops what
waits (`shutdown`), giving back its limits.

**Discord failing** ([ADR 0014](adr/0014-action-queue.md) G3): every send (`CreateMessage`, its
retry without the reference included) is observed under the queue's route `send`; GitHub lookups
never are. 5 sends in a row failing transiently (a 5xx, a transport failure or a timeout, each
within a minute of the one before; a refusal, a 429 or a success resets the count) pause `send`
for 5 s: replies and hints are held in order, unrun, so a held reply makes no GitHub lookup, and
expire at their minute as above. When the pause ends the next reply probes: its send succeeding
(or Discord answering at all) resumes the rest; failing, it pauses again for 10, 20, 40, then 60 s.
A pause is logged at warn (`actions paused: transient failures`), each failed probe and the resume
at info. Health is Degraded, with the next try, while `send` is paused, or probing with
a reply waiting or the probe running. A shutdown while `send` is paused (not probing) drops the
held replies (`shutdown`), giving back their limits.

**Sending**: one message, a reply to the member's message without a ping. Discord refusing it
because the member's message is gone (a `50035` naming `message_reference` with
`MESSAGE_REFERENCE_UNKNOWN_MESSAGE` or the older `REPLIES_UNKNOWN_MESSAGE`, or a `10008`) sends it once more without the reference; no
other refusal is retried, and a failed reply is logged (`action failed`, `action=references`) and
counted in the queue's *Failed*.

**Missing permissions**: a reply refused with `50001` or `50013` pauses replies in that channel (a
thread on its own) for 1 h, logged at warn (`replies paused: missing permissions`, `channel`,
`code`), once per refusal; health is Degraded with `Missing permissions` per paused channel
while references are on and the channel is still listed.
With `reference_scope` `all` nobody picked the channel, so its pause is logged but is no health
problem (unless hints or fixed replies list it), and the step first checks the bot's permissions in
the channel from the cache (a thread's from its parent, with Manage Threads in a locked one; Connect
in a voice channel): where it may not reply, a reference is passed over, with no request, limit or
log line. A permission the bot lacks in the whole server is one problem, on the *Permissions* row
([operations.md](operations.md)). What the cache can't tell, Discord's answer and the pause decide. The module declares View Channels, Send
Messages, Send Messages in Threads, Embed Links, Read Message History and, for posted answers, Attach Files
(`github.Permissions`).

**Health**, while `references` is on (or `hints`, which share the queue): in Shadow *Would reply* (the
reference replies logged since the start), then the queue *Replies* and its problems; expired replies
and hints don't make it Degraded.

## Support hints

In `hint_channels` (text and forum channels) and the threads under them, a member who names one or two extensions that
have open issues, [site problems](#site-problems) or recently fixed issues, or that were removed because of one, gets a
reply pointing at them ([The hint](#replies)): `Open issues with Example Scans` and up to 3 links, and for fixed ones
the version to be on. `hints` on (or in Shadow, below), a token, at least one repository and a published snapshot
([Catalog](#catalog)) are needed. Only members' text is read, as for references: default messages and replies, not from
bots, webhooks or the system.

**Who**: never a member in `github.hint_exempt` (from the caches; a member the cache can't resolve,
a guild or role the cache lacks, is in no scope, so is hinted and counted in `Member roles unknown`).

**Status updates** go before the issues, and an extension with one needs no issue ([below](#status-updates)).

**What is read** (`hints.go`, pure): the message's content without [References](#references)' skipped
text; for the first message of a forum post (its ID is the thread's), the post's name before it. A
thread started from a text-channel message has no such starter, so its messages are read alone.

**Which extensions**: the snapshot's matcher finds the extensions the text names. None, or three
or more (a list, not a report), gets no hint. Their issues come from the snapshot, each once: the open ones,
newest updated first across the extensions, then the [site problems](#site-problems), open ones first, then the [fixed
ones](#fixed-issues), newest closing first, at most 3 in all. None gets no hint. What follows holds for all kinds alike,
but for what one holds back (below).

A text that names no listed extension is matched against the removed ones, one or two again; it gets their issues,
newest first. A removed one without an issue doesn't keep the message's image from being read. On an image removed names
count only when it shows no listed one.

**Skipped** when an earlier chain step claimed the message (its [image](#from-images) may still get one), when a limit applies, and when the
message already points at an issue: any reference to a configured repository (the references'
syntax, `#123`, `alias#123` and `owner/name#123`, whether or not the index holds the number or the
repository's rows are in use), or any link to a GitHub issue or pull request
(`https://github.com/<owner>/<repo>/issues/<n>` or `/pull/<n>`, any repository) anywhere in the raw
content, inside code or a quote too, or in a forum post's name for its starter. An unconfigured repository's `other/repo#1` doesn't skip. So in
a channel that is in both lists a message with a reference gets the reference reply alone.

**Limits**:

| Limit | Bound | Kept |
|---|---|---|
| per thread and extension, or status update | once | stored (`github_hint_threads`), across restarts |
| per thread | 3 hints in total | stored |
| per member, across channels | one per `hint_wait_member` (10 s) | in memory |
| per member and extension, or status update | one per `hint_wait_member_extension` (6 h) | in memory |
| per channel and extension, or status update, outside threads, whoever asks | one per `hint_wait_channel_extension` (2 min) | in memory |

The three waits are settings; `0` is no such limit. A changed wait holds at once for the hints already
given. An extension held back by a limit drops out of a message, which still gets a hint about its other one.

A hint that shows only fixed issues of an extension, closed site problems or its removal holds back only its like: the first one with an open issue still
goes out, in the thread (`github_hint_threads.open`; its 3 hints then count those with an open issue alone), for the
member and in the channel, once the member's own wait is over. One with an open issue holds back both.

The extensions a hint counts against are those it shows at least one issue for. A thread's hinted
extensions drop out of a message before its issues are picked, so `Example Scans and Other Reader`
after a hint about `Example Scans` there is a hint about `Other Reader` alone. A hint that goes out
to no one (dropped by a full queue or at shutdown, hints no longer `on` or the channel paused by the
time it runs, waiting at least 1 minute (expired by the queue), refused by the thread's stored limits when it runs, or a send
that failed) gives back its in-memory limits unless a later hint took their place: the hint before it counts again. The
maps are bounded: 10 000 members, 10 000 member-extension and 10 000 channel-extension entries. A new entry in
a full one drops its 1000 oldest, so a member always gets their hint, and one of those dropped may get the
same hint early. Hints take at most half the reply queue, so they never crowd out reference replies. Rows older than 90 days are purged ([Index](#index)).

**The chain step** is the references' step (`OnMessage` gives the message to both; their database
reads share one `db.Bound`). The hints' part (`hintreply.go`) reads the message, the settings, the
caches (a thread's parent and name, the author's scope) and the published snapshot (no lock, no
database), applies the in-memory limits and a pause, and only in a thread whose message they would
admit, and whose maps have room, reads the thread's stored limits (one statement). Then it takes the limits and queues the hint
on the reply queue, keyed by channel (a thread is its own key, so a thread's hints run one at a
time). It never waits on Discord or GitHub ([ADR 0014](adr/0014-action-queue.md) §1).

**The worker** reads the settings again, reads the thread's stored limits again (two messages queued
before the first hint went out: the second finds the first's rows), drops the issues of extensions
hinted meanwhile, renders the hint and sends it as the references' replies are sent: without a ping,
once more without `message_reference` when the member's message is gone (a hint [from an image](#from-images) isn't), the channel paused on
`50001` or `50013` (`<#id>: missing permissions` while hints run and the channel is listed). In a
thread it then stores one row per extension and per status update shown with the message that went out, on the queue's
bookkeeping context. A failed hint is logged (`action failed`, `action=hints`) and stores nothing.

**Shadow** (the value `trial`, and hints `on` while the module runs in Shadow) does everything but the post and the
stored rows: a would-be hint is checked against
a thread's stored limits (read, never written, so in a thread nothing it would have hinted counts
later), takes the in-memory limits (forgotten at the first message naming an extension once hints are on, so
no would-be hint holds back a real one), is logged at info (`would hint`, `channel`, `message`, `issues`), and is counted in health
(*Would hint*). A fixed issue reads `owner/name#123 (fixed: Example Scans 1.6.33)` in the log and in the
shadow log, a site problem `owner/name#123 (site problem)`, one of a removed extension `owner/name#123 (removed: Gone Comics)`. A status update is in the log as `updates`, by its ID, and in the shadow log
as `Status update: Example Scans`. Nothing is queued.

**Health**, while `hints` is on or in Shadow: the group *Issue hints* with *Sent* and *From images* (those of them [from an image](#from-images)),
since the start; in Shadow *Would hint*; the queue *Replies*;
Degraded while hints have nothing to match: no repository with *Extension issues*, or no extension
([Index](#index)). While hints
alone are in Shadow, the row's silent switches name it (*Issue hints: Shadow*); a module in Shadow shows the mode
instead.

**Deleting one**: nobody can dismiss a hint, and it has no button. Staff delete it like any other message. It still counts
for the thread's limits, so it isn't given again, and a [fixed reply](#fixed-replies) no longer counts it as asking. The
*Dismiss* button of a hint sent by an older version gets `Expired.`

### Status updates

A hint also tells of the [status updates](updates.md) that are up ([ADR 0044](adr/0044-status-updates.md) §4), read from
`internal/extstatus`, a shared service in memory. With none up, hints are as if there were no such thing.

- **Which one**: of several about an extension, the one about the fewest extensions and names, then the newest. One about both extensions
  of a message shows once.
- **Which names**: a text without a listed extension is matched against the names only updates have: the typed ones, and those of picked
  extensions no longer listed. Then come the removed extensions. Typed names within a longer listed one, or in `hint_ignore`, aren't meant. A typed name that is
  a removed extension's shows that one's site problems too.
- **Limits**: an update counts by its ID, apart from the extension's issues, and holds back as an open issue does. So one posted after a
  hint about the extension is still told, and what is held drops out alone. The update is chosen before the limits: a held one makes no
  room for a broader one.
- **In a thread** its row in `github_hint_threads` has `update:<id>` in place of the package, and no repository.
- **Told once**: who was told of it by an [auto response](autoresp.md#status-updates) isn't told again within `hint_wait_member_extension`.
- **Before the send** it is read again: its text is the one of then, and one that ended isn't linked and holds nothing back.
- **No update** for a message with a link to its channel, or the channel's mention. Its issues still show.
- Hints tell `extstatus` whether they answer (`on`, not in Shadow, with a token, a repository and a channel), which the health of
  Status updates shows.

### From images

With the [image reader](imagetext.md) running, a screenshot gets the same hint ([ADR 0028](adr/0028-text-in-images.md)).
There is no setting for it: hints read images wherever they run. They don't read [logs](imagetext.md#logs).

- **Which images**: of a message that could get a hint, but whose text (and post's name, for a starter) names no
  extension. A text that names one, two or a list decides alone, also when a limit or a lack of issues kept its hint
  back.
- **Which extension**: exactly one on the whole screen, as a whole line or a whole part between `•` or `·`
  (`Ongoing • Example Scans (EN)`). A name in capitals alone on its line doesn't count, unless the extension writes
  it so.
- **An answered text**: the image is read too when an [auto response](autoresp.md) answered the text, or kept it in its cooldown.
  Not when the rule deletes the message, nor for a tag call or a saved command.
- **Auto responses first**: when no rule matched the text and a rule matches the image, or a log beside it, in its cooldown too, there is no hint. One in Shadow
  doesn't hold a hint back.
- Settings, channel, issues and limits count as they are once the image was read (`onImage`); then the hint takes the
  way of a typed one (`offerHint`).
- The card ends in `From the image`. If the message is gone by then nothing is sent, and the limits are given back.
- Health counts them in *From images*. Shadow logs them with `source=image`, and the shadow log marks them.

To see what would be sent first, set hints to Shadow. That holds back typed hints as well.

## Fixed replies

When an issue that came up in a channel is done and its extension is published, the bot says so there, once
([ADR 0027](adr/0027-fixed-replies.md)). `fixed` is `off`, `trial` (Shadow) or `on`, for `fixed_channels` and the threads
under them.

**Who waits** (`mentions.go`): a member's message naming an issue, by reference or by a link to an issue of a
configured repository outside code, quotes and spoilers, whether or not another step answered the message.
At most 3 a message and 10 a member in 10 minutes. The open issues of a hint posted in a thread count as well and ping nobody.
The chain step only queues the mention on the reply queue. The queue drops what
waits over a minute, so a long global rate limit loses mentions. The channel is stored in `github_mentions` and
the messages with whom they ask for in `github_asks`, never the text, for 30 days after the last mention or as long as the issue's row; at most
10,000 rows. The 3 newest messages with an asker and the 3 newest without are kept, so when one is deleted the
one before it still counts, and when the newest asker left, the one before is pinged. Who asked is forgotten after
30 days, though others keep naming the issue.

**Whom it pings**, with `fixed_ping`, within 14 days of asking, once per closing, at most 5 a message, and never
who left the server, a bot or a member of `github.fixed_no_ping` (Staff by default):

1. in a forum post, its owner;
2. whom a member of that scope answered with the issue;
3. the author.

**When it is out** (`fixes.go`, `fixmatch.go`): the job `fixes` runs every 30 s, with a token and an extension index.
A closed issue some channel waits for gets a row in `github_fixes`, unless it closed over 3 days ago, its
repository has `match` off, or it has one of `skip_labels`.

| Closed as | |
|---|---|
| completed, by a merged pull request or a commit (one GraphQL query per repository and run) | waits for its publish |
| completed by hand, not planned, duplicate | nothing is said |

A waiting row reads the [change log](extensions.md#change-log) from its closing on. A set ties it when it
publishes an extension the issue names: the one its form answer names, else the one to three in its title, former
names and `hint_ignore` applied. The set must start after the closing, or be logged an hour or more after it, or span
at most three polls (15 minutes if longer). A set with over 25 updates ties only as the first publish after the
closing. Downgrades, a version already seen (a restored index, a package listed again as it was), a package that more than
one repository lists (`several`), and over 25 removals or re-adds in one set don't count. After 3 days a row is given up.

**The reply** (`fixreply.go`): one message per channel with all that is due, up to 10 issues, one per channel in 10
minutes and 5 a run, longest waiting first, channels whose last try failed after the others. With one issue it replies to the message that asked. Before each
send the issue must still be closed as completed at that time, and the extension still listed at that version, by one
repository; otherwise the row is `withdrawn` and waits 3 more days for a newer version, or for that one to be listed again. The messages that asked are read
again too (`fixasks.go`): one deleted, or edited so that it no longer names the issue, doesn't count. After a start, or
whenever the member cache is filled anew, nothing is sent until the member list has been read and
95 % of the members are cached, or for 10 minutes.

| At sending | Result |
|---|---|
| sent, also in an archived thread | `sent` |
| locked thread | `locked` |
| channel or thread gone, every message that asked gone, or not in `fixed_channels` any more | `gone` |
| missing permissions; the channel pauses for an hour | `no_permission` |
| another refusal | `failed` |
| rate limit, server error, timeout | tried again each run, `expired` after 24 hours |
| Shadow, its own or the module's: logged `would reply fixed` | `trial` |

The message's nonce is stored before the send, so one sent but not recorded isn't posted twice, unless the bot
stays down longer than Discord remembers nonces (a few minutes). Turning `fixed` off deletes what is stored.

**Dashboard**: *GitHub → Fixes*, `GET /api/m/github/fixes` (`settings.view`): the closings, newest first, with their
state, extensions and channels (one the viewer can't see as its ID); filters `status`, `before`, `limit`.

**Health**, unless `off`: *Fixes waiting* and *Sent* (*Would announce* in Shadow). Degraded without extension
repositories, without a repository with `match` on, from a repository's third failed query in a row while it has closings to ask about, and for a channel
without permissions.

## Fixed reports

Which of the issues [members filed](filing.md) were fixed, for the badge on their [rank card](levels.md#badges) (`filed.go`). It is a
step of the job `fixes`, whether fixed replies are on, off or in Shadow, so it needs a token; the repository's `match` and `skip_labels` don't matter.

| The filed issue | |
|---|---|
| closed as completed, by a merged pull request or a commit | fixed, however long ago it was filed or closed |
| closed as completed by hand or by a pull request that wasn't merged, as not planned or as a duplicate | not fixed |
| open again | not fixed, until it is fixed again |
| removed by staff | doesn't count |
| not in the index: its repository was removed from `repositories` or isn't readable any more, or the backfill's cap left it out | keeps what it had |

**Requests**: one GraphQL query answers for up to 20 closings of one repository, and each closing is asked about once. At most one goes out
every 2 minutes, the repositories in turn, the newest closing first. So the first look at 1,000 closed filings takes 50 queries over
1 h 40 min, and a day after that about one per filed issue closed that day, none on a day without. They count against GitHub's GraphQL limit, which is
apart from the index's, and stop below 500 remaining.

**An answer that is behind the index** (the issue still open, or its closing before the last) isn't stored in the first hour after the
closing: it is asked about again at the next look, 30 times at most. After that what GitHub says counts.

**When a query fails** the numbers stay and the closings wait, as they do while the token is rejected or the limit is reached:

- One issue GitHub answers with an error for fails the whole query. The next one asks about half as many, down to one; after an answer about twice as many.
- A closing that fails alone 3 times is set aside for a day, or until a restart, and logged; 12 times when GitHub gives the query no answer at all, as
  a `5xx`. One bad issue takes at most 20 requests a day, and the others of its
  repository are counted within the hour, after `5xx` answers some two hours.
- After 8 failures in a row the wait for that repository doubles, up to an hour: one for which every query fails takes at most 40 requests a day.
- A refusal for a rate limit that names no time counts as the repository's failure, too. One that names a time, and the wait after either,
  counts as none: the look is made when the wait is over, before the fixed replies' queries, so neither keeps the other waiting.
- Other repositories go on. From the third failure in a row health names the repository (`GitHub query failing`).

What came of it is in `github_filings`: `closing_asked`, the closing GitHub was asked about, and `fixed_at`, the same when a change closed the
issue (migration `00085_filings_fixed.sql`). *Delete data* empties both.

## Search

`/issue search` (`search.go`, ADR 0011 §7) is open to everyone, guild only, and reads the index alone:
no GitHub request per search or keystroke. Items past a backfill's cap aren't found, and a repository
whose rows aren't in use (any state but `ok` and `renamed`, or not checked yet) isn't searched.

| Option | Kind | Meaning |
|---|---|---|
| `query` | text, autocomplete, required, at most 100 characters | words of the title, or `#123` |
| `repo` | text, autocomplete | a repository's `repo` or `alias` (any case); default the first configured |
| `state` | `Open`, `Closed`, `All` | default `Open` |

**Matching**: each word of `query`, as the `simple` text-search configuration splits and folds it
(language-neutral, no stemming or stop words), must be the start of a word of the title
(`title_tsv`), newest updated first. A query that is a number (`123` or `#123`) puts that item first
whatever `state` says, then the titles with a word starting with those digits in `state`. A query
with no word (`??`) lists the newest items in `state`. Text-search syntax in `query` (`&`, `!`, `:*`,
quotes) is plain text, and NUL characters are removed.

**Autocomplete** (the host's 2 s): up to 25 choices, `#123 · Open · <title>`, the title by the text
rule and the choice cut to Discord's 100 characters; value `<repo_id>#<number>` (GitHub's repository
ID, at most 30 characters). Focused on `repo`, the configured repositories (at most 10) whose key or
alias contains the text, `owner/name · alias`, value the key; a key over 100 characters (a choice
value's limit) isn't offered, and its alias or the key typed out still picks it. No choice while search is off, without a token, or for an
unknown repository.

**The answer**: a choice's value whose repository is configured, has its rows in use and whose item
the index holds answers with that item's compact embed ([Replies](#replies)). Anything else is free
text, a stale choice or one of a repository removed from the settings included: the search list, up to
10 matches and the total count (`42 matches`, `No matches`). An unknown `repo` answers `Unknown
repository.`

**Private by default**, with [*Post here*](commands.md#post-here) on an answer that shows an item. `search_answers` `public` posts it
at once, in any channel the member may write in, whether references are answered there or not.

**Off**: with `search` off, no token or no repository, `/issue search` [isn't listed](commands.md#commands-that-are-off); from an old list it answers `Off.` (ephemeral) and
autocomplete offers nothing.

**Database**: each answer and autocomplete runs its reads in one `db.Read` under `db.Bound` (2 s).
Indexes: `github_items_title` (GIN on `title_tsv`), `github_items_state` for one state and
`github_items_updated` (`(guild_id, repo, updated_at DESC)`, migration `00020`) for all states.
`TestScaleIssueSearch` (`make test-scale`) times both paths on 10 repositories of 50 000 items, a
quarter of the titles ending in eight one-letter words (the worst shape for prefix matching), queries
up to 44 short words among them: every query's slowest of 6 runs (past the 5 after which a prepared
statement may switch to a generic plan) under 2 s for autocomplete and 1 s for a search.

Its text is English (`Msg.English()`).
