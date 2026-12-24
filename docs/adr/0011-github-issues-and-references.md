# 0011. GitHub issues and references

- Status: Accepted (2026-12-12)
- Date: 2026-12-12
- Deciders: the maintainer

## Context

The maintainer (2026-12-12): GitHub integrations beyond ADR 0010. Named:

- **issue search**;
- **issue and pull request references** in messages;
- **a support hint**: a member names an extension in a support channel that already has an open issue
  for it, and the bot says there may already be an issue.

Later the same day:

- ADR 0010's `/ext <name>` lookup (slice 6, `extrepos-lookup`) is wanted now. It stays in `extrepos`
  and shows the extension's open issues from this module when this module is on. Its spec and the
  storage it needs are an amendment to ADR 0010 (below).
- Bare `#123` is allowed in reference channels; hints fire on any message in support channels and
  their threads; `/issue search` is open to everyone; private repositories are refused.
- Hints match extension names in titles and in a named issue-form field, from the start.

The maintainer (2026-12-12): members with chosen roles (support or contributor roles, for example)
never trigger a hint (`hint_exempt_roles`).

Chosen in review (2026-12-12), not by the maintainer: staff messages never trigger hints either (§9).

The module is generic: no server, organisation or repository names in the repository. Each server
configures its own list of repositories.

**GitHub's REST API** (checked 2026-12-12 against the public documentation):

- `GET /repos/{owner}/{repo}/issues` lists issues **and pull requests** (a pull request has a
  `pull_request` object with `merged_at`; `draft` is on the item). Parameters: `state` (`open`,
  `closed`, `all`), `since` (updated at or after, ISO 8601), `sort=updated`, `direction`, `per_page`
  up to 100; pages through the `Link` header. Each item has `number`, `title`, `body`, `state`,
  `state_reason`, `user.login`, `html_url`, `created_at`, `updated_at`, `closed_at`, `comments`. A
  repository with issues disabled answers `410`.
- **Issue forms** render each answer into the body as a `### <label>` line, a blank line and the
  answer; an empty optional answer renders as `_No response_`. An edit of the body changes
  `updated_at`.
- `GET /repos/{owner}/{repo}` gives `id`, `full_name` and `private`. A renamed or transferred
  repository answers `301` to `/repositories/{id}`; a missing one, and a private one the token can't
  read, answer `404`.
- `GET /repos/{owner}/{repo}/issues/{number}` gives one item; a transferred issue answers `301`, a
  deleted one `410`, a missing one `404`.
- **Authentication**: a rejected token is `401` on every request. `GET /rate_limit` doesn't count
  against the limit.
- **Rate limits**: 60 requests an hour without a token, 5000 an hour with a personal access token
  (shared by everything using that token). A conditional request answered `304` doesn't count against
  the primary limit when it carries `Authorization`. The search API has its own limit, 30 requests a
  minute with a token. Headers: `x-ratelimit-limit`, `-remaining`, `-reset`, `-resource`;
  `retry-after` on secondary limits (`403` or `429`).
- **Fine-grained personal access tokens** can be limited to read-only access to public repositories
  with no permissions at all.
- **Webhooks** need admin rights on the repository and an inbound HTTPS endpoint.

**What exists:**

- **Modules** (ADR 0003): the message chain (`Trigger`, steps in order, `Pass`, `Claim`, `Drop`),
  `Commander` (slash commands with autocomplete, 2 s for autocomplete), `Interactive` (components under
  `/<name>`, custom IDs at most 100 characters), `Worker` (`core.Every`), `Reporter`,
  `core.Permissioned` (ADR 0009). Features never import each other; `cmd/kei-kun` alone knows every
  feature; code two features need moves into a shared package. A feature declares the interfaces it
  consumes.
- **Settings** (ADR 0004): one document per group, pure `Validate`, the generic form. The records kind
  (ADR 0008 §4) grows `String` and `Channel` record fields, quoting and the natural-key rule in ADR 0010
  slice 1 (`records-strings`, not merged); the D2 records input shows them after ADR 0010 slice 5.
- **`extrepos`** (ADR 0010, accepted, not merged): `extrepo_packages` holds each listed package's
  `name`, `code`, `version`, `langs`, `content`, `apk` and `sources` (with source names), keyed by the
  index URL, and tombstones. `extrepos` owns those tables.
- **i18n** (ADR 0007): what everyone sees renders in the server locale, ephemeral replies and
  autocomplete in the interaction's locale; text from outside the bot (titles, labels, logins) is never
  translated.
- **Intents**: Guild Messages and Message Content are on already. The channel cache holds threads with
  their parent and name.
- The bot makes no outbound request to GitHub today.

Out of scope: private repositories, writing to GitHub (comments, labels, closing), GitHub Enterprise
Server, and the later candidates of §12.

## Options

**A. Module shape.**

1. *One `github` module* for references, search and hints, over one issue index.
2. *One module per feature*: three settings groups, three copies of the repository list and the
   token, and either three indexes or a shared package holding feature state.

**B. Where search and references read from.**

1. *GitHub per request*: the search API for `/issue search` (30 a minute, shared by every member),
   `GET …/issues/{n}` per reference. Autocomplete within 2 s depends on GitHub's latency.
2. *A local index of every issue and pull request* of the configured repositories, kept by polling:
   search, autocomplete, references, hints and `/ext` read Postgres; GitHub sees one conditional
   request per repository per poll. A reference past the index falls back to one request.
3. *A local index of open issues only*, the search API for the rest: two paths and the search budget
   for closed issues.

**C. Keeping the index current.**

1. *Full list every poll* with `ETag`s per page: any update changes page 1's `ETag` and shifts every
   page after it; 2000 open issues cost 20 requests a poll.
2. *Incremental*: `state=all&since=<last updated_at>&sort=updated&direction=asc`, conditional on the
   `ETag` of that exact URL (unchanged `since`, so a quiet repository is a free `304`), plus a daily
   list of open items to catch transfers and deletions, which `since` never shows.
3. *Webhooks*: need repository admin rights and an inbound endpoint.

**D. What hints match in an issue.**

1. *The title.* Misses trackers whose template asks for the extension in a form field.
2. *The title and the whole body*: bodies hold logs, device lists, other extensions tried and links,
   up to 65 536 characters each.
3. *The title and one named issue-form field*: the answer under a `### <label>` heading the server
   names per repository, parsed at sync and stored; never the free body.

**E. Where extension names come from.**

1. *`github` reads `extrepo_packages`*: breaks table ownership.
2. *A shared package `extmatch`* holding the types, the name rules and the matcher; each feature
   declares the interface it consumes; `cmd/kei-kun` wires them.
3. *A staff-maintained name list*: a second copy of what the index already has.

**F. Credentials.**

1. *A personal access token* from `GITHUB_TOKEN` or `GITHUB_TOKEN_FILE`.
2. *A GitHub App* (installation tokens, higher limits): a private key, JWT signing and token refresh,
   for a read-only, public-data use.
3. *A setting*: a secret in the settings document, its audit rows and the dashboard.
4. *No token*: 60 requests an hour; a backfill of one large repository takes days.

**Do nothing:** members paste links and Discord unfurls them; duplicates in support channels are
caught by staff.

## Decision

A1, B2, C2, D3, E2, F1. Polling, not webhooks. The details below are what the code is checked against.

**Why B2.** One index serves four readers (references, search, hints, `/ext`); its cost is one `304`
per repository per poll when nothing changed, free under the primary limit. The search API's 30 a
minute would be shared by every member typing in autocomplete.

**Why D3.** A title names the problem's subject, and issue forms put the extension in a field of its
own. The free body names other extensions in passing ("works on X, broken on Y") and carries logs, so
it would hint on unrelated issues. One parsed field is as precise as the title and costs one short
column. With no field configured, D3 is D1.

### 1. The module

- **`internal/github`**, module and settings group `github` (title "GitHub"): a `Trigger` (references
  and hints, one chain step), a `Commander` (`/issue`), an `Interactive` (the hint's dismiss button), a
  `Worker` (jobs `sync` and `catalog`), a `Reporter` and `core.Permissioned`. A feature package; it adds
  itself to the `features-independent` deny list.
- Files: `refs.go` finds references in a message (pure), `formfield.go` parses a body's form field
  (pure), `render.go` builds embeds and lists (pure), `hints.go` the hint decision (pure, time a
  parameter), `fetch.go` the API client, `sync.go` the index job, `catalog.go` the matcher refresh and
  `OpenIssues`, `search.go` the command and autocomplete, `github.go` the module, chain step and health,
  `settings.go`, `queries.sql` and `queries.go`.
- Discord calls (`CreateMessage`, `DeleteMessage`), the channel cache (a thread's parent and name), the
  extension catalog (§8) and the HTTP client go through interfaces it declares.
- **New shared package `internal/extmatch`** (§8): types, name rules and the matcher. Imports nothing of
  the bot but `x/text`.

### 2. Settings

| Key | Kind | Default | Section |
|---|---|---|---|
| `repositories` | records, at most 10: `repo`, `alias`, `match`, `form_fields` | none | Repositories |
| `references` | bool | `false` | References |
| `reference_channels` | channels; text, announcement, forum | empty | References |
| `search` | bool | `true` | Search |
| `hints` | enum: `off`, `trial`, `on` | `off` | Support hints |
| `hint_channels` | channels; text, forum | empty | Support hints |
| `hint_ignore` | string, optional, at most 1000 characters | `""` | Support hints |
| `hint_exempt_roles` | roles | empty | Support hints |

A repository record:

| Field | Kind | Meaning |
|---|---|---|
| `repo` | string, `owner/name`; the natural key | a public GitHub repository |
| `alias` | string, optional, `[a-z0-9-]{1,20}` | a short prefix: `alias#123` |
| `match` | enum: `on`, `off` | its open issues feed hints and `/ext` |
| `form_fields` | string, optional, at most 302 characters (three 100-rune labels, two separators; slice 4a review) | issue-form labels whose answer hints match, separated by `\|`; empty: titles only |

Text form: `'example-org/app' alias=app match=off; 'example-org/extensions' alias=ext match=on
form_fields='Extension name|Source'`.

- **The first repository is the default** for a bare `#123` and for `/issue search` without `repo`.
- **A feature runs when its toggle is on and it has what it needs**; the toggle pauses a feature and
  keeps its channels.
- **`reference_channels` and `hint_channels` are required when their feature is on**
  (`core.ErrRequiredWhen`). A message in a thread counts for its parent channel. No "every channel":
  a bare `#123` reads as a number in ordinary chat, so references run where staff put them.
- **`hint_ignore`**: names separated by commas, compared as §8 normalises them; at most 200 names.
- **`hint_exempt_roles`**: messages from members with any of these roles never trigger a hint. Read
  from the message's member roles, with no REST call. Exempts from hints only, so it is a plain role
  list in the Support hints section, not the module-wide `exempt_roles` of `settings.ExemptRoles`.
- **`hints` `trial`**: everything but the post and the stored cooldowns. A would-be hint is logged at
  info (`would hint`, with channel, message and issue numbers) and the last 5 show in health.
- **No `shadow`**: the module replies with information and doesn't act on members or messages
  (architecture.md, Shadow mode). `trial` covers the one feature with a false-positive risk.
- **No polling setting**: the incremental poll is every 2 minutes, fixed. Quiet polls are free `304`s;
  a setting would add a knob without a use.

**Validate**, by key:

- `repositories`: `repo` matches `[A-Za-z0-9-]{1,39}/[A-Za-z0-9._-]{1,100}`, the owner not starting
  with `-`, the name not only `.` and `-` and not ending in `.git`, stored lowercased, unique; `alias`
  not starting with `-`, stored lowercased, unique; `match` required (an enum record field);
  `form_fields` at most 3 labels, each trimmed, 1 to 100 runes, no control or format (`Cf`)
  characters, unique ignoring case. Stored lowercased means upper case is refused
  (`core.ErrNotLowercase`), not rewritten: the settings framework doesn't rewrite values; display
  casing comes from `full_name` (amended in the slice 4a review, 2026-12-13).
- `reference_channels`, `hint_channels`: required when on, at most 25 each.
- `hint_ignore`: the token rule above.
- `hint_exempt_roles`: `core.CheckRoles`, at most 25.

**The form**: the generic D2 form with the records input; the `String` record input comes from ADR
0010 slice 5. No form code of this module's own.

### 3. Credentials

- **`GITHUB_TOKEN`** or **`GITHUB_TOKEN_FILE`** (a path, for Docker secrets; read once at start,
  trimmed): bootstrap environment, never a setting, never logged. Both set is an exit-1 error.
- A fine-grained token with "Public repositories (read-only)" and no permissions is enough; a
  dedicated token keeps the 5000-an-hour budget to the bot (`docs/github.md`).
- **No token**: the module runs; with no repositories it is OK (`Off`); with repositories it requests
  nothing and is Degraded (`No token`). Every feature then answers as if the index were empty.
- **Token rejected** (`401` on any request): module-wide state `token_rejected`, Degraded (`Token
  rejected`), logged at error once. Every sync and live lookup stops; one probe, `GET /rate_limit`,
  every 15 minutes; its first `200` resumes syncing where each repository left off. References,
  search, hints and `/ext` keep serving from the index meanwhile.

### 4. Fetching

ADR 0010 §5's client is for staff-chosen URLs (the address filter, `https` redirects, size caps).
Here the host is fixed, so the module has its own small client and reuses ADR 0010's rules where they
apply (amended in the slice 2 review, 2026-12-12: the paging check, `302`/`307`, the address filter,
live lookups in a `retry-after` window, a `403` without limit headers, and the shared body reader):

- **Host**: `https://api.github.com` only. No address filter: the host is fixed, so ADR 0010's dial-time
  filter has nothing to check. A plain transport, no proxy, the transport's own decompression off.
- **Redirects**: a `301` is followed only to `https://api.github.com/repositories/{id}/…` where `{id}`
  is the repository's stored `repo_id` and the rest is the request's own path after
  `/repos/{owner}/{name}` and its query, at most once, `Authorization` kept. Any other target, or any
  `301` before a `repo_id` is stored, isn't followed (§5, `renamed`). Other redirects (`302`, `307`)
  are never followed: plain failures, like any other `4xx`.
- **Listing by ID** (amended in the slice 4b review, 2026-12-13): once the check (§5.1) has stored a
  repository's `repo_id`, the sync job lists its issues at `/repositories/{repo_id}/issues`, not by
  name, so a repository that takes the configured name between daily checks can't write its items
  into the index; the check, by name, sees the other `id` and starts over (§5.1). A `404` or `301`
  there asks for the check. The paging check accepts that path's own `rel="next"` links.
- **Headers**: `Authorization: Bearer <token>`, `Accept: application/vnd.github+json`,
  `X-GitHub-Api-Version: 2022-11-28`, `User-Agent: kei-kun/<version>`, `Accept-Encoding: gzip`
  (decompressed by the module).
- **Limits**: 30 s per request including the body (live lookups 5 s, §5, which includes the wait for
  the one request in flight); a body at most 16 MiB decompressed, decoded as a stream. Content-Encoding
  and the decompressed cap are read by the shared package `httpbody`, which `extrepos` uses too.
- **Paging**: the `Link` header's `rel="next"` URL is an opaque cursor, followed as given after a check
  that it is on the API host, has no fragment, its path is in its canonical encoding (no `%2F` or
  other escapes a path check would read differently) and either the request's own path or
  `/repositories/{repo_id}` plus the rest of the request's path after `/repos/{owner}/{name}`, with
  `{repo_id}` the stored ID; anything else is refused. Never built from page numbers. GitHub's next
  links name the repository by ID (`/repos/o/n/issues` pages on to `/repositories/123/issues?after=…`,
  checked 2026-12-12); the check runs after the repository check (§5.1), which stores `repo_id`.
- **Conditional requests**: `If-None-Match` with the `ETag` stored for that exact URL; a `304` costs
  nothing and changes nothing.
- **Rate limits**: every response's `x-ratelimit-*` headers are kept in memory (per `resource`). Below
  500 remaining, the `sync` job waits until `reset`; below 100, live lookups stop too. A `403` or `429`
  with `retry-after`, or with `remaining` 0, makes the `sync` job wait as told (capped at 1 h); a live
  lookup in that window gives up at once without a request, and the token probe (§3) waits it out
  too. A wait for a reset is at least 1 minute, so a reset already past can't turn into a request per
  run. A `403` with no `retry-after` and
  `remaining` above 0 is another `4xx` (below).
- **Failures** (connection, timeout, `5xx`, other `4xx`): per repository, 2 min × 2^(n−1) after the
  n-th failure in a row, capped at 1 h, ±10 % jitter; stored on the repository row so a restart keeps
  it. Logged at warn on the first failure and on a change of kind, at info on recovery.
- **One request at a time** for the whole module (GitHub's guidance against concurrent requests per
  token). A live lookup waits behind the one request in flight; after 5 live lookups in a row with a
  sync request waiting, that sync request goes next, so live lookups can't starve the sync job. A
  request whose time limit runs out while it waits was never sent and doesn't count as a failure of
  its repository.

### 5. The index

**Per repository**, the `sync` job (`core.Every("sync", 30s, …)`, at most 60 s of requests per run,
due repositories round robin from settings order):

1. **Check**: `GET /repos/{repo}` on first sight, daily, and hourly while in a failure state below.
   The outcome sets the repository's `state`:

   | Outcome | State | Rows |
   |---|---|---|
   | `200`, public, name as configured | `ok` | used |
   | `200`, `private: true` | `private`, Degraded `<repo>: private` | deleted at once |
   | `200`, another `full_name` | `renamed`, Degraded `<repo>: renamed to <full_name>` | used; syncing goes on by the stored ID |
   | a `301` not followed (before a `repo_id` is stored, or to another ID) | `moved`, Degraded `<repo>: moved` | kept, not used; deleted after 7 days in the state |
   | `404` | `not_found`, Degraded `<repo>: not found` | kept, not used; deleted after 7 days in the state |
   | issues list `410` | `issues_disabled`, Degraded `<repo>: issues disabled` | kept, not used; deleted after 7 days in the state |
   | another `id` under the same name | `ok` | dropped; the backfill starts over |

   **Why keep for 7 days and not use.** GitHub answers `404` for a repository that went private as for
   a deleted one, so its rows stop feeding references, search, hints and `/ext` at once: the private
   rule holds from the first `404`. A mistaken deletion or visibility flip undone within the week
   resumes from the stored `since` instead of a backfill of up to 500 pages. `moved` is treated the
   same (amended in the slice 4b review, 2026-12-13): its target isn't the stored repository, so its
   rows can't be kept current. After 7 days the rows,
   the repository row's sync state and the hint rows of that repository's issues are deleted.
2. **Backfill** (once): `state=all&sort=updated&direction=desc&per_page=100`, following `rel="next"`
   across runs (the cursor stored), at most 500 pages (50 000 items; older ones are left out). The
   highest `updated_at` on the first page becomes `since`. An item updated during the backfill moves to
   the front, which the incremental poll catches (its `updated_at` is past `since`); the items behind
   it shift down a place, so a page boundary can repeat an item but never skip one.

   *Amended in the slice 4b review (2026-12-13):* a cursor GitHub refuses (a `400` or `422` to it, a
   `404` to it after the check found the repository that run, or a `rel="next"` the paging check
   refuses) restarts the backfill from page 1 once, keeping `since` and the stored items, with the
   marker `backfill_restarted` set; a second refusal with the marker set ends the backfill as capped
   (the incremental poll runs; the open resync and live lookups of §5 cover the rest). A backfill
   that never listed a page has no `since` to poll from: a second refusal there is an ordinary
   failure with its backoff, and the backfill stays (not capped), so a huge repository is never
   walked from the epoch without the 500-page cap. The marker clears when a backfill ends. A page over 16 MiB (§4) is asked for again with `per_page` halved,
   down to 10, before it counts as a failure; this applies to every issues list of the job.
3. **Incremental** (every 2 minutes, once backfilled), keyset paging: request
   `state=all&since=<since>&sort=updated&direction=asc&per_page=100`, the first page conditional;
   upsert each item; set `since` to the last item's `updated_at`. A full page asks again with the new
   `since` (`since` is inclusive, so the boundary item repeats; an equal upsert writes nothing). While a
   full page's last `updated_at` equals the `since` it was requested with, the poll follows `rel="next"`
   instead, page after page, so a burst of equal timestamps can't loop; the first page whose last
   `updated_at` is later goes back to asking with the new `since`. A short page ends the poll, and so
   does a full page ending on its `since` with no `rel="next"`. The first page's `ETag` is kept only
   when that page is also the last and `since` didn't move (amended in the slice 4b review,
   2026-12-13): an `ETag` of a first page with pages after it would answer `304` to later polls and
   hide updates past a burst. A page the database refuses for its data is the repository's failure
   (backoff), not the run's.
4. **Open resync** (daily, ±1 h jitter, and at once after a record's `form_fields` change; during a
   backfill, once it finishes): `state=open`, every page, upserting each item it lists. The
   repository's `form_fields` is recorded as parsed only when a resync completes, so an interrupted
   resync runs again. An item stored as open, missing from the list and not
   updated since the resync started, is confirmed with `GET …/issues/{n}`: `301`, `404` or `410` delete
   it; `200` upserts it (closed in between). At most 100 confirmations per run; the rest wait for the
   next run.

**Form fields** (`formfield.go`, pure), parsed from each item's `body` at upsert when its record has
`form_fields`; the body itself is never stored:

- Line endings normalised to `\n`. A heading is a line `### <label>` outside a fenced code block
  (```` ``` ```` or `~~~` toggles), the label trimmed and compared with each configured label after
  NFKC and `cases.Fold`.
- The value is the lines after the heading up to the next line starting `### ` outside a fence, or the
  end; trimmed; `_No response_` (the whole value) is empty.
- The first configured label that has a heading wins; within it, the first heading.
- Control characters stripped, cut to 300 runes, stored as `form_value` (`""` when absent or empty).
  Only the first 64 KiB of a body are read, cut back to a rune boundary.
- Body edits change `updated_at`, so the incremental poll re-parses them. A `form_fields` change
  re-parses open items through the open resync (§5.4); closed items keep their old value, which no
  reader uses (hints and `/ext` read open issues).

**Live lookup**: a reference (§6) to a number a configured repository's index doesn't hold fetches
`GET …/issues/{n}` once when:

- the number is above the highest the index holds; or
- the backfill hit its cap, and the number is at most the highest (items past the cap and items the
  index missed both resolve this way).

Then:

- its own 5 s timeout, no retries, and no wait on `retry-after`: rate-limited or failing, it gives up
  at once and counts in health, never in the repository's backoff;
- not while `token_rejected` or below 100 remaining; at most 30 a minute for the module;
- a `200` upserts the item; a `404`, `410` or `301` goes into a negative cache of 1000 entries (least
  recently used dropped first) for 10 minutes.

In a repository whose backfill didn't hit its cap, a number up to the highest that the index doesn't
hold is treated as absent (deleted or transferred), with no request.

**Settings changes** apply on the next run: a new repository starts its check; a removed one's rows go
on that run.

### 6. References

**Syntax**, in `reference_channels` (or their threads), in messages from members (not bots, not
webhooks):

- `owner/name#123`, `alias#123`, and `#123` for the default repository;
- only repositories in `repositories` whose state uses rows (§5); anything else is ignored;
- the number 1 to 2³¹−1, no leading zero; not preceded by a letter, digit, `_`, `/`, `&` or `#`, not
  followed by a letter, digit or `_`.

**Skipped text**: code blocks and inline code, block quotes (`> ` lines, `>>> ` to the end), spoilers
(`||…||`), masked links and URLs (Discord already unfurls GitHub links), channel, role and user
mentions, custom emoji (`<:name:id>`, `<a:name:id>`) and timestamps (`<t:…>`).

**Limits**:

- at most 3 distinct references per message, in order of appearance; the rest are ignored;
- the same reference in the same channel (a thread is its own channel) at most once per 10 minutes;
- per channel, one reply per 10 s; per member, 10 references per 10 minutes across channels (staff
  exempt). A message over a limit gets no reply (not queued).

**Resolution**: from the index; past it, the live lookup (§5). An unknown number gets no reply and no
error.

**The reply**: one message, a reply to the member's message without a ping (`AllowedMentions` empty),
one compact embed per reference:

- title `#123 <title>` (cut to 256 runes) linking to the item; author line `owner/name`;
- description: the state (`Open`, `Closed`, `Closed as not planned`, `Merged`, `Draft`) · up to 5
  labels · `by <login>` · the comment count; titles, labels and logins through `discordfmt.Escape`;
- colour by state; `timestamp` the item's `created_at`.

*Amended in the slice 3 review (2026-12-13):*

- **A reply to a deleted message.** disgo v0.20 drops `fail_if_not_exists` when it is false
  (`omitempty`, no pointer and no raw-body option), so Discord's default, true, applies: a reply to a
  message deleted meanwhile is refused. The sender (references, slice 5; hints, slice 8a) handles it:
  when Discord refuses a reply because the referenced message is unknown, it sends the same message
  once more without `message_reference`. No other refusal is retried this way.
- **Item links.** `github_items` keeps no `html_url` (§11). Links are built as
  `https://github.com/<full_name>/issues/<n>`, `/pull/<n>` for a pull request, from
  `github_repos.full_name` as the check (§5.1) stored it, not the configured `repo` key, so a renamed
  repository links to its current name. Slice 4b builds them and tests the renamed case.
- **Text from GitHub** (titles, labels, logins) goes through the text rule (`discordfmt.Plain`:
  whitespace runs to one space; control, format and line or paragraph separator characters stripped,
  the zero-width joiner and non-joiner kept) before escaping, so it can't start a line of its own or
  carry bidirectional overrides, and every `://` in it is broken with a zero-width space after the `:`,
  so no URL in it links (Risks).

Edits aren't re-read. A deleted source message leaves the reply (later candidate, §12).

**The chain step**: after every step that answers messages. It skips messages an earlier step claimed
and always returns `Pass`, never `Claim`: a reference or hint annotates a message, it doesn't answer it,
so later steps still run. A thread's parent comes from the channel cache only; an uncached thread counts
as an unlisted channel, with no REST call.

**Missing permissions**: a reply refused with `50001` or `50013` pauses replies (references, hints and
`show`) in that channel for 1 h, with the health line `<#id>: missing permissions`.

*Amended in slice 5 (2026-12-13), reconciling §6 with ADR 0014 §1 (handlers and chain steps never
wait on Discord, outbound HTTP or sleep), and in its review:*

- **Where the work runs.** The chain step reads the message, the settings and the caches (a
  thread's parent, the staff rule), applies the in-memory limits and, only when they would admit
  the message, reads which repositories have rows in use (one statement under `db.Bound`, read per
  message rather than kept from the sync job, so a state just written is seen at once); then it
  takes the limits and queues the reply on an `actionq` queue keyed by channel (ADR 0014 §5:
  "tags and auto responses answer from a chain step through an `actionq` keyed by channel"). The
  queue's worker is "the sender": it resolves each reference (the index, then `Lookup`, up to 5 s
  each), renders the reply and sends it, with the one retry without `message_reference`. Nothing in
  §6 required the step to send, so this is a placement, not a change of behaviour. Queue: 2
  workers, 100 items, 1 MiB estimated (`memsize`), 30 s per item (three lookups and the send); the
  module is a `core.Drainer`, so the host drains it after its shards with anti-spam's (ADR 0014 §6).
- **Members' text only**: default messages and replies, not from bots, webhooks or the system. A
  thread's creation notice (type 18) carries the thread's name and is authored by the member, so
  other types aren't read.
- **Limits are taken when the step queues.** A message no limit admits counts against none. The
  per-member limit cuts a message to the room left (after the per-reference filter, before the
  channel's slot): a member with 9 references in the window naming `#4 #5` gets `#4`; at the cap,
  nothing, and nothing is counted. Staff are exempt from the per-member limit only; the per-channel
  and per-reference limits apply to everyone.
- **What a reply that went out to no one gives back**: its channel slot and its per-reference
  entries, unless a later message took their place. That covers a full queue, shutdown dropping
  it, every reference unresolved, references turned off or the channel paused by the time it runs,
  a reply waiting longer than 1 minute (skipped: the conversation has moved on), and a send that
  failed (a `5xx` or a timeout may have landed; a repeat then is the lesser harm than a reference
  answered by no one for 10 minutes). The per-member count stays: it bounds the live lookups one
  member can cause. A database error on one reference leaves it out; the rest are sent.
- **The prefix rule.** The run of letters, digits, marks and `_/-.` before a `#` names a key or
  alias whole, or nothing (`a#1`, `é#1`, `x/owner/name#1`); keys and aliases match ignoring ASCII
  case only (no Unicode case mapping, so the Kelvin sign isn't `k`). `-` and `.` aren't in the list
  of characters that may not precede a reference, so `fixed.#1` and `-#1` are bare references; a
  backslash (Discord's escape) is added to it, so `\#1` isn't. A mark after the number (a keycap's)
  ends the reference as a letter would.
- **The pause** is per channel the reply went to (a thread on its own), checked by the step and
  again by the worker before it sends. It covers references (and hints, slice 8a), not `/issue
  search`'s `show`, which is the interaction's response (as the slice 6 amendment of §7 says); the
  sentence above listing `show` is superseded. Its health line goes once references are off or the
  channel is no longer listed. The refusals are read through `discorderr`: `MissingPermissions`
  (`50001`, `50013`) and `UnknownReference` (a `50035` naming `message_reference` with
  `MESSAGE_REFERENCE_UNKNOWN_MESSAGE`, as captured on a test server on 2026-12-13, or the older
  `REPLIES_UNKNOWN_MESSAGE`; or a `10008`, the only message a create names being the one it replies
  to).
- **`Lookup` honours rows in use** for stored items too (§5.1: "kept, not used"): a repository in
  `not_found`, `moved`, `issues_disabled` or `private` resolves nothing, so a reply queued before a
  state change shows none of its items.
- **Bounds**: the per-reference map holds 10 000 entries, the per-member map 10 000 members, the
  paused channels 1000; expired entries go first; past a bound a message gets no reply, and a new
  pause replaces the one ending soonest (architecture.md, Memory budget).

### 7. `/issue search`

`Commander`, `/issue search`, everyone, ephemeral unless `show` is true:

| Option | Kind | Meaning |
|---|---|---|
| `query` | string, autocomplete, required | words of the title, or `#123` |
| `repo` | string, autocomplete | over `repositories` (`repo` and `alias`); default the first |
| `state` | choice: `open`, `closed`, `all` | default `open` |
| `show` | bool | post the answer in the channel; default false |

- **Autocomplete** (2 s budget): up to 25 choices from the index, each `#123 · Open · <title>` cut to
  100 runes, value `<repo_id>#<number>` (at most 31 characters). Words match title words by prefix
  (`to_tsvector('simple', title)`, language-neutral), newest updated first; `#123` or a number matches
  that number first.
- **The answer**: a chosen choice answers with that item's embed (§6). Free text answers with up to 10
  matches in one embed, one line each (`[#123](url) · Open · <title>`), and the total count.
- *Superseded 2026-12-23 by [ADR 0033](0033-post-here.md): a setting and a button instead of `show`, here and in the amendment to
  ADR 0010; the answer may be posted in any channel the member can write in.*
- **`show`**: allowed only in `reference_channels` (or their threads) while `references` is on, and
  under that channel's reply limit (§6, which it counts against); otherwise the answer is ephemeral with
  the line `Posted privately.` Public answers render in the server locale.
- **`search` off or no token**: `Off.`, ephemeral. The command stays registered (commands are synced at
  start).
- No GitHub request per search: the index only (B2). Items past the backfill cap aren't found;
  repositories whose state doesn't use rows aren't searched.

*Amended in the slice 6 review (2026-12-13):*

- **A number first, whatever `state`**: `#123` or `123` puts that item first in any state (a direct
  lookup); the title words that follow obey `state`.
- **The per-channel limit**: a thread is its own channel, as for the per-reference limit (§6).
- **Unknown and stale values**: a `repo` naming no configured repository or alias answers `Unknown
  repository.` (ephemeral). A choice value whose repository was removed from the settings, isn't in
  use, or whose item the index no longer holds is free text.
- **`show`** is the interaction's response, so the bot needs no permission for it and §6's
  missing-permissions pause doesn't apply; it is allowed only when the member has Send Messages (Send
  Messages in Threads in a thread) in the channel, from the interaction's member permissions, and only
  for an answer that shows an item: one with no match answers privately and takes no slot of the limit.
- **Choice names** are cut to 100 UTF-16 units (Discord's count), not runes. A `repo` choice's value
  is the key, so a key over 100 characters isn't offered; its alias or the typed key still works.

### 8. `extmatch` and the seam with `extrepos`

**`extmatch` holds the types, the name rules and the matcher**; each feature declares the interface it
consumes (code standard: consumer-side interfaces):

```go
package extmatch

// Extension is one listed package and the names members use for it.
type Extension struct {
	Pkg   string
	Names []string // Names(name, sourceNames)
}

type Issue struct {
	Repo    string // owner/name
	Number  int
	Title   string
	URL     string
	Updated time.Time
}

// Issues is a count of matching open issues and the newest few.
type Issues struct {
	Count int
	Top   []Issue // at most 3, newest updated first
}

func Names(name string, sourceNames []string) []string
func Normalize(s string) string // the words, folded, joined by single spaces
func New(exts []Extension, ignore []string) *Matcher
func (m *Matcher) Find(text string) []string // packages named, in order of appearance
```

```go
package github

// Catalog lists the listed extensions of every configured extension repository,
// bounded while read (extmatch.MaxCatalog, MaxCatalogWords, MaxCatalogBytes);
// cut reports that it stopped at a bound. (Amended in the slice 7 review.)
type Catalog interface {
	Extensions(ctx context.Context) (exts []extmatch.Extension, cut bool, err error)
}

// OpenIssues implements extrepos.IssueFinder. ok is false when there is
// nothing to search: no token, no repository with match on and rows in use,
// no index yet, or a package the map doesn't hold.
func (m *Module) OpenIssues(ctx context.Context, e extmatch.Extension) (is extmatch.Issues, ok bool, err error)
```

```go
package extrepos

type IssueFinder interface {
	OpenIssues(ctx context.Context, e extmatch.Extension) (extmatch.Issues, bool, error)
}
```

- `extrepos.NewCatalog(pool, guild)` (ADR 0010 amendment) is a reader over `extrepos`' tables, built by
  `main` without the module, so there is no construction cycle: `main` builds the catalog, then
  `github` with it, then `extrepos` with the `github` module as its `IssueFinder`. When `github` isn't
  built (its group invalid), `main` passes a literal `nil`, never a typed nil pointer.
- The catalog lists every listed package, deduplicated by `pkg` across extension repositories (names
  merged), and ignores `extrepos`' display filters: an NSFW extension's issues are still issues.
- *Amended in the slice 7 review (2026-12-13):* **bounds**, applied by the catalog while it reads,
  never after: at most 20 000 extensions (ADR 0010's cap on one index), and names whose forms come
  to at most 100 000 words (a joined form counting as one) and whose bytes, as given plus their
  forms, to at most 4 MiB (`extmatch.MaxCatalog`, `MaxCatalogWords`, `MaxCatalogBytes`,
  `extmatch.Budget`). The catalog reads 50 packages a query in primary-key order (repository URL,
  then package) and stops at the first package or name past a bound: that name's extension is left
  out whole, with everything after it. Names too short to match aren't kept, nor an extension left
  with none. A cut shows in health (`Catalog: cut at <n> extensions`) and is logged at warn when it
  starts. Without the bounds ten name-heavy indexes at ADR 0010's caps would put ~200–270 MiB in
  memory on every rebuild.

**Names** (`extmatch.Names`, the only place this rule lives): the package's name; for a name with `: `
(v1's `App: Name`), the part after the first `: ` instead; and each source's name. Deduplicated after
normalising.

**Normalising** (`extmatch.Normalize`; amended in review, 2026-12-12): format characters (`Cf`:
zero-width spaces and joiners, directional marks, soft hyphens), variation selectors (U+FE00–FE0F,
U+E0100–E01EF) and U+034F removed; NFKC; case-folded (`x/text/cases.Fold`); accents stripped from
Latin, Greek and Cyrillic letters (NFD, nonspacing marks after a base letter of those scripts dropped,
NFC), so `Cafe` matches `Café`; other scripts keep their marks. Split into words: a word starts with a
letter or digit and continues through letters, digits and marks (Devanagari and Thai vowels are marks);
anything else separates. A name is its word sequence; a multi-word name also matches its words joined
as one word (`Example Scans` matches `examplescans`; `ExampleScans` matches `example scans` only as the amendment `split-names` says).
Names match whole words, so names inside unspaced Chinese, Japanese or Thai text are missed; accepted.
Callers remove §6's skipped text before matching.

**False-positive controls**:

- **Word boundaries**: a name matches whole words only.
- **Minimum length**: a name shorter than 4 letters and digits (joined form) is dropped. No dictionary
  of common words: the bot is language-neutral; `hint_ignore` covers the rest.
- **Ambiguous names**: a name whose joined form equals an entry's joined form in `hint_ignore` is
  dropped (ignoring `Example Scans` or `ExampleScans` drops both); a form that belongs to more than 3
  extensions is dropped.
- **Longest match wins**: overlapping matches keep the longest (in letters and digits, then the
  earliest); a shorter name inside a longer matched name doesn't match on its own.
- **Blockers**: dropped forms and the forms of `hint_ignore` entries stay in the matcher naming
  nothing, so they still win their span: four extensions called `Example Scans` and one called
  `Example` make `example scans is down` name none.

**The catalog job** (`catalog`) builds the matcher from the catalog and indexes the open issues (not
pull requests) of `match` `on` repositories whose rows are in use: an issue is listed under every
extension its title or its `form_value` names, unless it has one of the repository's `skip_labels`
(up to 10 labels, compared ignoring case; amended 2026-12-23), which ties it to none. Hints and
`OpenIssues` read the map. Hints on (or `trial`) with an empty catalog is Degraded (`Hints: no extensions`).

*Amended in the slice 7 review (2026-12-13)*, replacing "every 10 minutes and after a settings change
… after each sync run that changed an open item":

- **The map** keeps, per extension the matcher holds, the count of its open issues and the newest 3
  (newest updated first), titles cut to 101 runes, links built when read; an issue under several
  extensions is kept once. Both readers need no more: a hint shows at most 3 issues in all for 1 or 2
  extensions, `/ext` the count and 3.
- **The job looks every 10 s**, each run under a 1-minute deadline (a hung read becomes the host's
  backoff), and rebuilds:
  - *reading the catalog again* when no map exists, 10 minutes after the last read, or when
    `hint_ignore` changed; the matcher is rebuilt only when the catalog (a SHA-256 of what it listed
    and its cut) or `hint_ignore` differs from the published map's, and reused otherwise;
  - *from the published matcher*, without reading the catalog, when the inputs of the issue read
    change (the `match` `on` repositories, their rows' use, names and whether their backfill listed a
    page), and when an item write changed an open issue: an issue, not a pull request, that is open
    or was, counted by the upsert of a sync page or a live lookup, and a resync's deletion and rows
    dropped with their repository. An issue-triggered rebuild waits until 30 s, or 3× the last build's
    time when longer, have passed since the last build; the change stays pending meanwhile.
- The new map is published atomically; readers never lock, read the database or call GitHub. A
  failing build keeps the published map and the pending change.
- **`OpenIssues`**: `ok` is false without a token, before the first map, with no `match` `on`
  repository in use whose backfill listed a page, or for a package the map doesn't hold (past the
  cut, without a usable name, or listed since the last read); a held package with no issue is a count
  of 0.

### 9. Support hints

In `hint_channels` (text channels, forum channels, and threads under them), on any message from a member
who isn't staff (`core.Shared.IsStaff`) and has none of `hint_exempt_roles` (the message's member roles):

1. **Text**: the message's content with §6's skipped text removed. For the first message of a forum
   post (its ID equals its channel's ID, a forum thread's starter), the thread's name too. A thread
   started from a text-channel message has no such starter; its messages are read alone.
2. **Extensions named**: 1 or 2. Three or more reads as a list, not a report: no hint.
3. **Issues**: from the catalog map (§8), the open issues whose title or form field names one of those
   extensions, newest updated first; at most 3 links in total. None: no hint.
4. **Skipped** when an earlier chain step claimed the message, a limit applies, or the message already
   points at an issue: any reference to a configured repository (§6 syntax, `#123` included, whether or
   not the index holds it), or any GitHub issue or pull request URL
   (`https://github.com/<owner>/<repo>/issues/<n>` or `/pull/<n>`, any repository). URLs are found in
   the raw content, before §6's skipped text is removed. A member who already
   names an issue doesn't need the hint.

**Exempt members**: members with a role in `hint_exempt_roles` never trigger hints (the maintainer's
request, 12-12). Staff don't either, a default chosen in review, not the maintainer's answer: staff
naming a known issue shouldn't be hinted about it.

**Limits**:

- **per thread and extension**: once, stored (`github_hint_threads`), across restarts;
- **per thread**: at most 3 hints in total, stored;
- **a dismissed thread**: none (below);
- **per member**: 3 hints an hour, and once per extension per 6 h, in memory;
- **per channel** (outside threads): one hint per 2 min, in memory.

**The reply**: a reply without a ping, one embed: `There may already be an issue for this.` and up to 3
lines (`[owner/name#123](url) <title>`), titles escaped and cut to 100 runes; one button, `Dismiss`,
custom ID `/github/dismiss/<author ID>/<thread ID>` (`0` outside a thread; at most 55 characters:
16 for the prefix, two snowflakes of at most 19 digits and a slash).

**Dismiss**: a press by the author named in the custom ID or by staff deletes the hint. In a thread it
also stores the thread as dismissed (`github_hint_dismissals`): no more hints in that thread, for any
extension, since a member or staff saying "not this" is about the bot in that thread. Outside a thread
the press only deletes the hint. Anyone else gets `Not allowed.` ephemerally. A hint already deleted
answers `Done.`

**Staff off switch**: `hints` `off` on the dashboard or CLI; `Dismiss` per thread.

**With references**: a message with a reference never gets a hint (step 4); in a channel that is in both
lists it gets the reference reply alone.

### 10. `/ext` issue section

`extrepos`' `/ext` (ADR 0010 amendment) gains one field when it has an `IssueFinder`: `Open issues:
<count>` and up to 3 links (`[owner/name#123](url) <title>`), from `OpenIssues` for the chosen package's
`extmatch.Extension` (built with `extmatch.Names`). The field is absent when the finder is nil, `ok` is
false, or the call fails (logged at warn, the answer goes out without it). Same names and matching as
hints (§8), without the hint's limits or the "1 or 2 extensions" rule.

### 11. Storage, permissions, i18n, dashboard

**Storage**, next free migration number, `-- owner: github`:

- **`github_repos`** `(guild_id, repo)`: `repo_id BIGINT`, `full_name`, `state` (`ok`, `private`,
  `renamed`, `moved`, `not_found`, `issues_disabled`), `state_since`, `checked_at`, `backfill_cursor`
  (null when done), `backfill_pages`, `backfill_capped` (ended with pages left: the cap, or a cursor
  refused twice), `backfill_restarted` (the refused-cursor marker, §5.2) (amended in the slice 4b
  review, 2026-12-13: the cap counts pages across runs and the opaque cursor can't), `since
  TIMESTAMPTZ`, `etag` (of the incremental first page), `form_fields` (as
  last parsed, to detect a change), `resynced_at`, `next_at`, `failures`, `last_error`.
- **`github_items`** `(guild_id, repo, number)`: `is_pr`, `title`, `form_value`, `state` (`open`,
  `closed`), `state_reason`, `merged`, `draft`, `author`, `labels TEXT[]`, `comments`, `created_at`,
  `updated_at`, `closed_at`, `title_tsv tsvector` generated from `title` (`simple`). Indexes:
  `(guild_id, repo, state, updated_at DESC)`, `(guild_id, repo, number)` (the key), GIN on
  `title_tsv`, and `(guild_id, repo, updated_at DESC)` for search across every state (amended in the
  slice 6 review, 2026-12-13: its own migration, `github_items_updated`).
- **`github_hint_threads`** `(guild_id, thread_id, pkg)`: `hinted_at`, `message_id`, `repo` (for
  deletion with its repository).
- **`github_hint_dismissals`** `(guild_id, thread_id)`: `dismissed_at`, `dismissed_by`.
- Hint rows older than 90 days are deleted by the `sync` job daily.
- **Size**: about 30–40 MB per 50 000 items with indexes; at most 10 repositories, so at most about
  400 MB.
- No outbox: replies are best effort; a failed reply is logged and counted, never retried.

**Permissions**: `github.Permissions` = View Channels, Send Messages, Send Messages in Threads, Embed
Links, Read Message History (replies). Static (ADR 0009), pinned in a test, added to
`requiredPermissions`. Deleting its own hint needs none.

**Rate budget** (per token, an hour): incremental polls 10 repositories × 30 = 300, nearly all free
`304`s; a daily check and open resync per repository, 1 + ⌈open/100⌉ plus confirmations; hourly
checks of failing repositories; live lookups at most 30 a minute, stopped below 100 remaining. A backfill
of 500 pages fits in one hour above the 500 reserve.

**i18n**: namespace `github` (`locales/en/github.json`, generated accessors). Reference and hint posts
render in the server locale (`Locales.ForServer` after `i18n-bot`, `Msg.English()` before); ephemeral
answers and autocomplete in the interaction's locale. State words, the hint line, button labels and
replies are messages; titles, labels, logins, form values and repository names are arguments, never
translated. Command and option descriptions and choice names are localised (ADR 0007 §8).

**Dashboard**: settings through the generic form (§2). No section of its own. Health through
`/api/status`:

- `Token rejected` or `No token` when so;
- per repository `<repo>: <state>`, items indexed, last sync, next try;
- the rate limit (`Rate limit: 4210/5000, resets in 12m`: health text uses durations, as `extrepos`'
  does, since the dashboard shows it as plain text; amended in the slice 4b review, 2026-12-13);
- `<#id>: missing permissions` per paused channel (§6);
- `Hints: no extensions` when on (or `trial`) with an empty catalog; `Catalog: cut at <n> extensions`
  while the catalog is cut (amended in the slice 7 review); hints sent and dismissed; in `trial` the
  last 5 would-be hints;
- live lookups given up.

Never Down except as `settings.Unavailable`.

### 12. Later candidates

Not in this ADR; each needs a slice (and an amendment where it adds a seam):

- **Delete the reply with its message**: a listener on message deletes and a short memory of replies.
- **Label and kind filters** on `/issue search`: no use named yet.
- **Webhooks** instead of polling: no. They need repository admin rights, which a server referencing
  others' repositories doesn't have, and an inbound endpoint. Polling with `304`s costs nothing.
- **New issue and pull request feeds**: ruled out with generic feeds in ADR 0010's context; the index
  would make them cheap if that changes.
- **Account linking** (GitHub sign-in on the dashboard): no feature reads a linked account yet.
- **A per-script minimum length and unspaced-script matching** for Chinese, Japanese and Thai names,
  which whole words and the 4-character minimum miss (§8).

## Amendment to ADR 0010

Recorded here, applied to ADR 0010 as an amendment when this ADR is accepted.

**Storage**: `extrepo_packages` gains four columns, added to `extrepos-poll`'s own migration (ADR 0010
slice 3c, not merged), not a second migration. ADR 0010 slice 2 (`extrepos-index`) parses `icon` and
`lib` into the package model; slice 3c stores all four.

| Column | v1 | v2 |
|---|---|---|
| `id BIGINT` identity | assigned on insert | assigned on insert |
| `version_at TIMESTAMPTZ` | poll time of a change of `code`, or of an insert after the seed; null on the seed | same |
| `icon TEXT` | index URL's directory + `icon/` + `pkg` + `.png` | `resources.iconUrl` |
| `lib TEXT` | `version` without its last dot segment when it has two or more (`1.4.33` → `1.4`, `14.33` → `14`), else null | `extensionLib` |

- `icon` follows the `apk` rule of ADR 0010 §3 (absolute `https`, at most 500 characters, no
  whitespace, `(`, `)`, `<`, `>`); otherwise null. `lib` matches `[0-9]{1,3}(\.[0-9]{1,3}){0,2}`,
  otherwise null.
- `version_at` changes only with `code` (§7 of ADR 0010: the version code decides); a stored-only change
  leaves it. A repository's seed (ADR 0010 §8) stores it null: the bot didn't see that version
  published. A re-added tombstone takes the poll time.
- `id` gives autocomplete a short value; it isn't an identity of the package (the natural key stays
  `(guild_id, url, pkg)`).

**Code**:

- **`extrepos.NewCatalog(pool, guild) *Catalog`**, `(*Catalog).Extensions(ctx)
  ([]extmatch.Extension, bool, error)`: listed packages across repositories, deduplicated by `pkg`,
  names from `extmatch.Names(name, source names)`, bounded while read (§8, amended in the slice 7
  review; the `bool` is the cut). Satisfies `github.Catalog`. Built in ADR 0011 slice 7
  (`github-catalog`), nowhere else.
- **`extrepos.New` gains `issues IssueFinder`** (declared in `extrepos`, §8), nil allowed.
- **`extmatch.Names` owns the `App: Name` rule**; `extrepos` stores and shows the name as the index
  gives it.

**Slice 6, `extrepos-lookup`, is wanted now** (not "later"), after ADR 0010 slice 3c and ADR 0011 slice 1
(`extmatch`, for normalising free text). `Commander`, `/ext`, everyone, ephemeral unless `show` is
true:

| Option | Kind | Meaning |
|---|---|---|
| `name` | string, autocomplete, required | an extension's name or package |
| `show` | bool | post the answer in the channel; default false |

- **Autocomplete** (2 s): listed packages (no tombstones) passing `content` and `languages`, matching
  the typed words by prefix in the name or `pkg`; up to 25, sorted by name with the interaction locale's
  collation; each `<name> · <lang> · <version> · <repository name>` cut to 100 runes, value the row's
  `id` in decimal (at most 19 characters).
- **A package listed by two repositories** appears once per repository, told apart by the repository
  name; the answer is that repository's row. The issue field (§10 of ADR 0011) is per `pkg`, the same
  for both.
- **Free text** (no choice picked): an exact match, after `extmatch` normalising, of a listed name or
  `pkg` answers with it; several answer with a list of up to 10 (`<name> · <lang> · <repository>`);
  none, or only rows the filters hide, `Not found.`
- **Tombstones**: never offered; a free-text exact match to a removed package answers `<name>:
  removed <t:…:D>` with its last version.
- **The answer**: one embed, the repository's name as author line, title the name (escaped) linking to
  the line link of the record's `link` setting, thumbnail `icon` when set. Fields: `Version` (`version`,
  and `version_at` as `<t:…:R>` only when set), `Language` (as §3 shows it), `Content` (`Safe`, `Mixed`, `18+`), `Library`
  (`lib`, when set), `Package` (`pkg` in code style), `Sources` (up to 10: name, language, URL; then
  `and N more`), and `Open issues` (ADR 0011 §10). Within Discord's limits by construction (names 100
  runes, at most 10 sources of bounded lines).
- **`show`**: posts in any channel the member runs it in, in the server locale, at most one per channel
  per 10 s; over that the answer is ephemeral with `Posted privately.` Any channel is intended, unlike
  `/issue search`'s `show`: `/ext` answers only about the server's own extension index, on a member's
  explicit request, with no stray-number risk, so a channel list would only add a setting.
- **Permissions**: none new (replies to interactions).
- *Done*: autocomplete within 25 choices, 100 runes and 19-character values; filters hiding
  packages; one package in two repositories offered twice and answered per repository; a free-text
  exact match, several matches and none; a tombstone answered as removed; the answer within embed
  limits with 500 sources and maximum-length names; `version_at` shown when set and left out when null;
  `show` in any channel and its channel limit; `en-XA` leftover test; `docs/extrepos.md`; CI green.
  The columns' tests (`version_at` null on a seed, set on a code change and a re-add, unchanged by a
  stored-only change; `icon` and `lib` from v1 and v2 fixtures, `14.33` → `14`, refused when
  malformed) belong to ADR 0010 slices 2 and 3c.

## Consequences

- Servers get references in chosen channels, a local issue search, hints in support channels, and open
  issues in `/ext`, at one free request per repository per poll.
- A new shared package, `extmatch`, holds the types and name rules both `github` and `extrepos` use;
  `extrepos` gains `NewCatalog`, an optional `IssueFinder`, `/ext` and four columns (amendment above).
- New bootstrap variables `GITHUB_TOKEN` and `GITHUB_TOKEN_FILE`; a new table set and migration;
  `github` joins `features-independent`, `main`'s settings and module lists, `requiredPermissions` (Send
  Messages in Threads is new to the union) and the chain, after every step that answers messages.
- The bot holds a copy of public issue metadata (titles and one form field, never bodies); removing a
  repository from the settings deletes it.
- Docs: `docs/github.md`, `configuration.md` (keys, the token), `architecture.md` (packages, migration,
  modules, chain), `setup.md` (the token), `.env.example`, `docs/extrepos.md` (`/ext`).

### Branches (one or two commits each)

**Dependencies**: `records-strings` (ADR 0010 slice 1: `String` record fields, the natural key,
quoting), ADR 0008 slice 5a (`core.ErrRequiredWhen`), `perms-invite` (merged, `76e5cd0`), `i18n-bot`,
`extrepos-poll` (ADR 0010 slice 3c: the tables `NewCatalog` reads; its migration carries the
amendment's four columns), `extrepos-lookup` (ADR 0010 slice 6, as amended above, after slice 1 here). The form needs no slice: the D2 records input with ADR 0010 slice 5's `String` input
shows `repositories`.

Every slice's *Done* includes its part of `docs/github.md` (or `docs/extrepos.md`), `configuration.md`
and `architecture.md` where it touches them, tests with invented names only (`example-org/app`,
`Example Scans`), and CI green.

- **1. `extmatch`**, in parallel with everything: the package of §8 (types, `Names` with the
  `App: Name` rule, normalising, the matcher with word boundaries, the joined form, minimum length,
  ignore list, the 3-extension ambiguity rule, longest match). Pure. *Done*: table tests (multi-word,
  joined, overlapping, accents and full-width forms, `App: Name`, ignored, ambiguous); a fuzz test
  asserting no panic and every match on word boundaries; `architecture.md` package row.
- **2. `github-fetch`**, in parallel with 1: `fetch.go` (headers, the stored-ID redirect rule, gzip
  under 16 MiB, the 30 s and 5 s limits, conditional requests, `rel="next"` as an opaque cursor with its
  host and path check, rate-limit tracking, `retry-after`, one request at a time, `401` reported as
  token rejected), the shared `httpbody` package (Content-Encoding and the decompressed cap, `extrepos`
  moved onto it unchanged), the package skeleton with its `features-independent` entry and
  `architecture.md` row. *Done*: `httptest` tests for `200`/`304`, a `301` to the stored
  `/repositories/{id}` followed with the header, a `301` to another ID or host refused, a `302` and a
  `307` not followed, a `rel="next"` on the request's path and on the stored `/repositories/{id}` path
  followed, one on another path, another ID or another host refused, `403` and `429` waits, a live
  lookup refused in that window, a `403` without limit headers a plain failure, remaining below each
  reserve, `401`, a gzip bomb cut; `extrepos`' fetch tests unchanged; `docs/github.md` (fetching).
- **3. `github-render`**, in parallel with 1 and 2: `render.go` (the compact embed, the search list, the
  hint embed), English via `Msg.English()`. Pure. *Done*: every state's embed; the worst case
  (256-rune titles and 5 labels of characters `discordfmt.Escape` doubles, 3 references in one reply;
  a hint with 3 lines) within Discord's limits; no ping in any output; `docs/github.md` (replies).
- **4a. `github-settings`**, after `records-strings` and 0008 slice 5a: settings, defaults, spec and
  `Validate` (including `form_fields`), the token variables and their exit-1 rule, the module skeleton
  with health (`Off`, `No token`), wiring in `main`, `features-independent`. *Done*: `Validate` and
  `CheckSpec` tests (`hint_exempt_roles` through `core.CheckRoles`), both token variables refused together, a file token trimmed; health with and
  without repositories and token; `configuration.md`, `.env.example`, `setup.md`, `architecture.md`.
- **4b. `github-sync`**, after 2 and 4a: the migration and queries, `formfield.go`, the `sync` job's
  check and its states (the 7-day rule included), backfill, keyset incremental, backoff on the row,
  health lines. *Done*: `formfield` table tests (heading match after NFKC and `cases.Fold`, value up to
  the next `###`, `###` inside a fence, `_No response_`, CRLF, a second label, the 300-rune cut, a
  64 KiB body cut on a rune boundary); `testdb` tests for a backfill across runs and its cap, an
  incremental `304` writing nothing, keyset paging across a full page, several full pages of one
  `updated_at` following `rel="next"` until it changes, a body edit re-parsed, `private` deleting rows,
  `not_found` and `issues_disabled` hiding rows and deleting them after 7 days, recovery within 7 days
  resuming from `since`, `renamed` through the stored-ID redirect, a recreated repository restarting, a
  removed repository's rows deleted, a restart keeping backoff; item URLs built from the stored
  `full_name` (§6 amendment), tested with a renamed repository; `docs/github.md` (index, states).
- **4c. `github-sync-upkeep`**, after 4b: the open resync with confirmations, the `form_fields` change
  (recorded when a resync completes, deferred during a backfill), the live lookup with its range rule,
  limits and negative cache, the `token_rejected` state and its probe, and an in-place rename of a
  repository's key (amended in the slice 4b review, 2026-12-13: before `DeleteReposExcept`, a removed
  row in `renamed` whose stored `full_name` case-folds to a newly added key is renamed in place, its
  items and hint rows following through `ON UPDATE CASCADE` on the two foreign keys, instead of a new
  backfill). *Done*: `testdb` tests for a
  resync deletion confirmed by `404` and an absent item restored by `200`, a `form_fields` change
  re-parsing open items, an interrupted resync running again, a change during a backfill resyncing after
  it; live lookups above the highest number, below it only in a capped repository, none for a missing
  number in an uncapped one, giving up on `429` without waiting, the 30-a-minute limit and the negative
  cache bound; `401` stopping syncs and live lookups, the probe resuming them, reads going on;
  a removed `renamed` repository re-added under its `full_name` renamed in place without a request
  for its items; `docs/github.md` (resync, live lookup, token).
- **5. `github-refs`**, after 3 and 4c: `refs.go`, the chain step (`Pass`, claimed messages skipped,
  cache-only thread parents), limits, the live-lookup path, the `50013` pause, `Permissions`. *Done*:
  table tests over code blocks, quotes, spoilers, masked links, mentions, `&#123;`, `a#1`, leading zeros,
  aliases, unknown repositories, rows not in use, 4 references; the per-channel, per-reference and
  per-member limits with a pinned clock, staff exempt; an uncached thread with no REST call; a `50013`
  pausing the channel with its health line; a reply refused for its unknown referenced message sent
  once more without the reference, and nothing else retried (§6 amendment); the permissions test;
  `docs/github.md` (references).
- **6. `github-search`**, after 3 and 4b: `/issue search`, autocomplete, the list answer, `show` under
  the channel limit. *Done*: autocomplete within 25 choices, 100 runes and 31-character values, prefix
  and number matching, `state`, `show` refused outside reference channels and over the limit, `Off.`;
  a `testdb` performance test with 10 repositories × 50 000 items answering autocomplete under 2 s and
  search under 1 s; `docs/github.md` (search).
- **7. `github-catalog`**, after 1, 4b and `extrepos-poll`: `extrepos.NewCatalog` (the amendment's
  catalog, built here only), the `github.Catalog` interface, the `catalog` job, the title and form-field map, `OpenIssues`
  with its `ok` rules, the `Hints: no extensions` line. *Done*: `NewCatalog` deduplicating by `pkg` and
  merging names; an issue listed by title and another by `form_value`; pull requests and closed issues
  left out; repositories with `match` `off` or rows not in use left out; `ok` false with no token, no
  matching repository and no index; the map rebuilt after a sync that changed an open item; the empty
  catalog health line; `docs/github.md` (catalog), `docs/extrepos.md` (catalog).
- **8a. `github-hints`**, after 5 and 7: `hints.go`, the hint reply, the skip for messages pointing at
  an issue, `hint_exempt_roles`, `trial`, `github_hint_threads` and every limit. *Done*: table tests (a
  forum starter with its thread name, a text-channel thread without, 3 extensions no hint, a claimed
  message, staff messages ignored, a member with an exempt role ignored and one without hinted, each
  limit with a pinned clock, the per-thread total across restarts); the skip for `#123`, `alias#123`,
  `owner/name#123` of a configured repository (held by the index or not), a GitHub issue URL and a pull
  request URL of any repository, and a URL inside a code block or quote, while an unconfigured
  repository's `other/repo#1` doesn't skip; `trial` posting and storing nothing and showing in health;
  a hint refused for its unknown referenced message sent once more without the reference (§6
  amendment); `docs/github.md` (hints).
- **8b. `github-dismiss`**, after 8a: the `Dismiss` button, `github_hint_dismissals`. *Done*: a press by
  the author in the custom ID, by staff and by another member; in a thread, no more hints there for any
  extension; outside a thread, only the hint deleted; an already deleted hint; a custom ID of 55
  characters at maximum snowflakes; `docs/github.md` (dismiss).
- **9. `extrepos-issues`**, after 7 and `extrepos-lookup`: `extrepos.IssueFinder`, the `New` parameter,
  `main` passing the module or a literal `nil`, the `/ext` field of §10. *Done*: the field with 0, 1 and
  5 matching issues, absent with a nil finder, `ok` false and an error; the same packages found as hints
  for one fixture; `docs/extrepos.md`.
  *Built (2026-12-13, `extrepos-issues`), settling what §10 left open:* the field is named `Open
  issues`, its value the count on the first line and then the lines, each given an even share of
  the field's 1024 units (a title cut to it, a link that doesn't fit left out with the reference
  kept, a reference that doesn't fit ending the list), titles cut to 100 runes as hints cut them.
  GitHub text goes through the helpers `github` used, moved to `discordfmt` (`Inline`, `Defuse`,
  `SafeLink`, `Cut`, `Units`) so both features render it alike. A rejected token keeps the field
  (§3: `/ext` keeps serving from the index); it is absent only while no map was built. `/ext`
  passes the `extmatch.Extension` with its `pkg` alone, not §10's names: the map is keyed by `pkg`
  and built from the catalog's names, so names sent would go unread. "The same
  packages as hints" is tested from each side of the seam: in `github`, `OpenIssues` gives the issues
  `pickIssues` gives a message naming the extension; in `extrepos`, the extension `/ext` asks for is
  the catalog's, and a matcher-built map over one fixture shows each package its issues.
- **10. `github-i18n`**, after 5, 6, 8b and `i18n-bot`: server and interaction locales, localised command
  descriptions. `/ext`'s `Open issues` field name is translated within 50 UTF-16 units
  (`extrepos`' `maxIssueName`, part of the 1074 units the answer keeps for the field). *Done*: `en-XA` leftover tests for embeds, the hint, the list, autocomplete and the
  button; `docs/github.md`.

1, 2 and 3 run in parallel; 4a after its settings dependencies; 4b after 2 and 4a; 4c after 4b; 5 after
3 and 4c; 6 after 3 and 4b; 7 after 1, 4b and `extrepos-poll`; 8a after 5 and 7; 8b after 8a; 9 after 7
and `extrepos-lookup`; 10 after 5, 6, 8b and `i18n-bot`.

### Risks

- **False hints**: a source named like a common word matches ordinary reports. Word boundaries, the
  minimum length, the ambiguity and 3-extension rules, `hint_ignore`, `trial`, the per-thread and
  per-member limits and `Dismiss` bound it; staff add the word to `hint_ignore`.
- **A form field holding free text** ("tried several, none work") behaves like a short body; staff
  name only fields that hold the extension.
- **A stray bare `#123`** in a reference channel answers with an unrelated issue; bounded by channel
  choice and the limits.
- **A shared token** spent by other tools starves the index; health shows the remaining budget and the
  docs ask for a dedicated token.
- **A stale index** after a missed transfer of a closed issue: references show its last known state;
  open items are corrected daily.
- **Items past the backfill cap** (repositories over 50 000 items) aren't searchable; references to any
  number the index misses in such a repository resolve live, under the negative cache and the
  30-a-minute limit.
- **A repository that went private** stays in the database, unused, for up to 7 days.
- **Links in GitHub text**: anyone can open an issue, so a title can carry a phishing URL that would
  show in the server under the bot's name. Every `://` in GitHub text is broken before escaping, so no
  URL in it links; the only links a reply makes are to the item itself, on `https://github.com/`
  (amended in the slice 3 review, 2026-12-13).

## Amendments

- 2026-12-13, `access-core` ([ADR 0018](0018-access-control.md) slice 1): **scopes replace the staff
  rule.** Dismissing someone else's hint needs `github.dismiss`; the staff exemptions become the
  scopes `github.hint_exempt` and `github.reference_limit_exempt` (Staff by default), and an author
  the cache can't resolve is in no scope, so hinted and counted (`Scope cache misses`).
- 2026-12-20, `github-embed-image`: **the compact embed carries GitHub's card image** (§6), as
  GitHub's own link preview does: `https://opengraph.githubassets.com/<key>/<full_name>/issues/<n>`
  (`/pull/<n>`), the key the item's `updated_at` in Unix seconds so Discord's media proxy refetches a
  changed item's card. Discord fetches it, not the bot. The setting `embed_image` (on by default) turns
  it off; the search list and the hint carry none.
- 2026-12-22, [ADR 0026](0026-filing-issues-from-discord.md): **the module files issues.** Writing to
  GitHub is in scope for that feature only: creating issues, and closing, commenting on or blanking
  those it created. §3 stands for `GITHUB_TOKEN`; the connected account is a second credential with its
  own client, queue and rate limit, and neither stands in for the other. Filing's jobs run without
  `GITHUB_TOKEN`. §7 gains `/issue new` and `/issue mine`; §11's "No section of its own" ends with the
  section `github`.
- 2026-12-22, [ADR 0028](0028-text-in-images.md) (its slice 2): **hints name the extension, and the
  catalog map is shared.**
  - §9's title is `Open issues with Example Scans` instead of `There may already be an issue for
    this.` With two extensions it holds both names, and each issue line starts with the name of the
    extension it is about, or both. Equal names show once, and then only in the title. Only
    extensions whose issues are shown are named. Names go through `Inline` and are cut to 60
    characters.
  - §8's map moves to the shared service `internal/extissues`: the matcher, each extension's display
    name (new; the first name the catalog kept), its open issues, and whether an index exists. The
    `catalog` job stays in `github`, builds as before and publishes there; hints read it there, and
    so does `/ext` (§10), whose field doesn't change. `Module.OpenIssues` goes; `Issue` and `Issues`
    move there from `extmatch`, and §6's skipped-text rule moves to `extmatch`.
  - §8's matcher forgives two spellings, in messages, issue titles and form values alike:
    - A name whose last word ends in `scan`, `toon`, `manga`, `manhwa`, `manhua` or `comic`, with or
      without a final `s`, matches the other way too: `Example Scan` finds `Example Scans`. Only when
      no extension has the exact form typed, in one word or more. An ignored name is ignored in both
      forms, except one that is another extension's own name, and the limit of 3 extensions a form
      holds for the added one.
    - A version glued to a name is split off the text first: `Examplescans1.4.24`. A version is numbers
      joined by dots, right after a letter.
    - No other typo is corrected (ADR 0028, Options).
  - An auto response with *Show extension* on reads the same snapshot, so `hint_ignore` holds for it
    too. The message it answers is claimed and gets no hint, as before.
- 2026-12-23, [ADR 0027](0027-fixed-replies.md) (`fixed-replies`): **the module tells a channel when what it asked
  about is out.** §4's client learns one GraphQL query (`POST /graphql`: what closed an issue), on the `graphql`
  limit with the Sync reserve. §6: links to issues count as mentions there, though they still get no
  reference reply, and these replies may ping who asked. §9: a hint in a thread makes the thread wait for its
  issues, until *Dismiss*. §11: the section gains the page *Fixes*, and the tables `github_mentions` and
  `github_fixes`, dropped with a repository's rows.
- 2026-12-23, `refs-all`: **references can run in every channel.** §2's "No every channel" ends: the
  setting `reference_scope` is `selected` (the default, as before) or `all`, for a server where staff
  want every channel, later ones included, without listing them. With `all`, `reference_channels` is
  kept, not read and not required; `/issue search`'s `show` follows it (§7). §6's limits don't change.
  A channel the bot may not reply in is passed over from the cached permissions, before any request,
  and a refusal the cache didn't foresee pauses the channel without degrading health: nobody picked it.
  A permission missing in the whole server still shows once, on the *Permissions* row.
  `hint_channels` and `fixed_channels` stay lists. Health's *Rate limit* is now *Calls left*.
  What `hints` and `fixed` store as `trial` reads Shadow everywhere people see it (*Hints: Shadow*,
  *Fixed replies: Shadow*), as a module's mode does (ADR 0020, 0027); the stored value stays.
- 2026-12-23, `hint-limits`: **the hints' in-memory limits are settings.** §9's 3 hints an hour per member and
  one hint per 2 min per channel end: in a busy channel a hint about one extension held back the next
  member's question about another. Three waits replace them and the fixed 6 h: `hint_wait_member` (10 s, 0 to
  1 h: a member's next hint, across channels), `hint_wait_member_extension` (6 h, 0 to 7 d) and
  `hint_wait_channel_extension` (2 min, 0 to 1 d: outside threads, whoever asks); 0 is no limit. They hold at
  once for hints already given. An extension held back drops out of a message alone, so its other one is
  still hinted. §2: would-be hints count against each other in `trial`, but are forgotten once hints are on.
  The limits per thread don't change. The maps hold 10,000 entries each; a new one in a full map drops the
  1,000 oldest, at the cost of an early repeat, rather than refuse the hint. Hints are `Low` in the reply
  queue (ADR 0014): at most half of it, so they can't crowd out references.
- 2026-12-23, `fixed-hints`: **hints also name recently fixed issues, with the version to be on.** Many issues are
  closed the day they are reported, and members keep asking because their app has the old version. §8's map also
  lists the issues closed as completed in the last `hint_fixed_days` days (7, 0 to 30, 0 is off) once the extension
  has a version that came out after the closing. §9's 3 lines hold the open issues
  first, then the fixed ones under *Recently fixed*, and close with `Make sure you're on **Example Scans 1.6.33** or
  newer.`: the version listed now, which is the one people can install. It never says that it is the same problem.
  - "After the closing" is ADR 0027 §1's order without its rows, which exist only for issues a channel waits for while
    `fixed` is on. `extindex_packages` keeps the span in which the newest version came out (`top_at`, `top_since`).
    `version_at` can't tell: it also moves when an index is rolled back, restored, or lists a package again.
  - A fixed issue is matched as ADR 0027 matches it, by its form answer when that names one extension, else by its
    title: a passing mention in the title would name a wrong version. Open issues stay matched by either.
  - An issue closed before its extension is known to be listed (`first_at`) may have asked for it, and is never shown as
    fixed. So one closed before the bot first read the repository has no line. A new package name counts as a new
    extension.
  - What closed an issue isn't asked, so one closed by hand counts, about 6 % by ADR 0027's count. The rest of ADR
    0027's limits hold too: a build started before the merge and published after the closing is named until the
    next one; after a gap in the checks any version found an hour or more after the closing counts; and a mass rebuild
    always counts here, as nothing remembers which publish an issue waited for. A wrong line costs a member an update.
  - In doubt there is no line: a version listed since the bot first read the repository, several repositories with
    different versions, two extensions of one name of which the issue is about one, or with different versions.
  - A hint with only fixed issues doesn't hold back the first one about an open issue of the extension, in the thread,
    its 3 hints included, for the member or in the channel: the open one is news. So a thread can get 3 of each. The
    member's own wait counts either way, and a hint with an open issue holds back both kinds.
  - Limits, *Dismiss*, the exempt scope, `hint_ignore`, `skip_labels` and Shadow hold for both kinds. A thread doesn't
    wait for a fixed issue (ADR 0027 §2): its version is out.
  - `/ext` and the auto responses' line still show open issues only.
- 2026-12-24, `split-names`: **§8's matcher finds a one-word name written as several.** `SampleReader` is found as
  `Sample Reader`: two to four words in a row, with only spaces, a hyphen or an underscore between them, that joined
  are a name's joined form. Ordinary sentences hold such words too (`the manga here`), so something has to say that a
  name is meant, one of:
  - each of the words starts with a capital or a digit, one at least with a capital, in a line where
    half the words or more have a small letter;
  - `extension`, `ext` or `source` stands right before or after them in the same sentence; a version or a
    language in brackets may stand between (`sample reader 1.4.2 extension`);
  - the last is `scan`, `scanlation`, `scantrad`, `fansub` or `translation`, with or without an `s`, and those before
    have 4 letters or more together.
  - Words that are all everyday ones (`all`, `read`, `top`, `manga`, a number: `everyday` in `split.go`) name nothing
    in any of these cases: people write `All Manga` and `any good manga source`. A name made of such words only is
    found as one word. This is the one word list in the matcher, English only; `hint_ignore` covers the rest.
  - Words ending in `a`, `an` or `the` name nothing: the article belongs to what follows (`a source`).
  - A name spelled as the words typed wins over a joined one. The longest match, blockers, `hint_ignore` in either
    spelling, the limit of 3 extensions and the last word's other spelling hold as before.
  - A title with a capital on every word can still name one by accident (`Where Can I Read Sample Here`). Accepted:
    leaving such titles out would lose the names in them, which are far more common.
- 2026-12-24, `image-hints` ([ADR 0028](0028-text-in-images.md)): **a screenshot that names an extension gets the
  hint too.** §9 step 1 reads the image of a message whose text, and post's name for a starter, names no extension,
  while the image reader runs. A text that names some decides alone, whatever kept its hint back. A message that is
  claimed, points at an issue or is from an exempt member has its image left alone.
  - **Exactly one extension** (§9 step 2 allows two in text), named by a whole line or a whole part of one: other
    screens are lists.
  - An auto response that matches the image goes first, and then there is no hint.
  - Settings, channel, pause, issues and limits are those of the time the image was read; nothing is taken before.
  - The card is the same, with `From the image` in its footer. It is always a reply: when the image's message is
    gone nothing is sent, and the limits are given back. Limits, *Dismiss*, fixed issues and what a thread waits for
    hold as for typed hints. No new setting.
