# GitHub

Package `internal/github` ([ADR 0011](adr/0011-github-issues-and-references.md)). The module will keep
an index of the issues and pull requests of the server's public GitHub repositories and serve
references, `/issue search`, support hints and `/ext`'s open issues from it. So far its settings,
its health, its API client (`fetch.go`) and its replies (`render.go`) exist; nothing is wired yet.

## Settings and token

The `github` settings group: the repositories (at most 10 records of `repo`, `alias`, `match` and
`form_fields`), `references` and `reference_channels`, `search`, `hints`, `hint_channels`,
`hint_ignore` and `hint_exempt_roles`. Keys, defaults and limits: [configuration.md](configuration.md#github).
`repo` is the records' natural key and, like `alias`, lower case (upper case is refused, so what is stored is what GitHub's lower-cased name compares with; display casing comes from GitHub's `full_name`); the first repository is the
default for a bare `#123` and for search. A channel list is required while its feature is on
(`hints` `trial` counts as on).

The token comes from `GITHUB_TOKEN` or `GITHUB_TOKEN_FILE` (a regular file of at most 4 KiB, read
once at start, trimmed), printable ASCII only, never a setting and never logged; both set is an
error at start ([setup.md](setup.md#github-token)).

**Health**: `Off` with no repositories; Degraded, `No token`, with repositories and no token (the
module then requests nothing); otherwise OK.

## Fetching

`fetch.go` is the module's client for GitHub's REST API. It talks to `https://api.github.com` only, so
it has no address filter (ADR 0010's filter is for staff-chosen URLs); the transport uses no proxy, no
cookies and doesn't follow redirects itself.

**Requests** carry `Authorization: Bearer <token>`, `Accept: application/vnd.github+json`,
`X-GitHub-Api-Version: 2022-11-28`, `User-Agent: kei-kun/<version>` and `Accept-Encoding: gzip`. A URL
not on the API host over `https`, or with user info, is refused before anything is sent.

**Kinds**: a request is `Sync` (the sync job) or `Live` (a live lookup), plus the token probe
(`GET /rate_limit`, free).

| | Sync | Live | Probe |
|---|---|---|---|
| Time limit (queue wait, headers and body) | 30 s | 5 s | 30 s |
| Refused below remaining (`core`) | 500 | 100 | never |
| In a wait GitHub asked for | refused | refused, at once | refused |
| Place in the queue | behind live lookups, at most 5 in a row | ahead of sync requests | behind live lookups |

**One request at a time** for the whole module, following GitHub's guidance against concurrent
requests per token. A waiting live lookup goes ahead of waiting sync requests, so it waits behind the
one request in flight; after 5 live lookups in a row with a sync request waiting, that sync request goes
next, so live lookups can't starve the sync job. A request whose time limit runs out while it waits is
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
when its target is the request's own path and query with `/repos/{owner}/{name}` replaced by
`/repositories/{id}`, `{id}` the repository's stored ID. Anything else is a `*MovedError`: a `301`
before an ID is stored, to another ID, host, path or query, or a second `301`. Its `RepoID` is the
target's repository ID when the target is a plain `/repositories/{id}` URL, else zero. `302` and `307`
are never followed: a `*StatusError`, like any other `4xx`.

**Paging**: the `Link` header's `rel="next"` URL is an opaque cursor, returned as given after a check:
at most 2 KiB, a URL as above, and its path either the request's own or `/repositories/{id}` plus the
rest of the request's path after `/repos/{owner}/{name}`, with `{id}` the stored ID. GitHub's next links
name the repository by ID (`/repos/o/n/issues` pages on to `/repositories/123/issues?after=…`). Any
other next link is `ErrNext`. Pages are never built from numbers.

**Rate limits**: every response's `x-ratelimit-limit`, `-remaining`, `-reset` and `-resource` are kept
per resource (`Rate`); only `core` gates requests. A `403` or `429` with `retry-after`, or with no
requests remaining, is a `*RateLimitError` with the time to try again: the `retry-after` wait, or the
reset but at least 1 minute away (a reset already past mustn't mean a request per run), at most 1 h. A
shorter wait never cuts a longer one short. Every request, the probe included, is refused until then
without being sent. A `403` with neither is a plain `*StatusError` (the caller's backoff applies).
Below the reserves above, requests are refused until the limit resets.

**Bodies**: gzip is decompressed by the module (shared package `httpbody`, which `extrepos` uses too),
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
| `ErrTokenRejected` | `401` |
| `*StatusError` | any other status (`HTTP 404`, `HTTP 410`, `HTTP 302`, …) |
| `*MovedError` | a `301` that isn't followed |
| `*RateLimitError` | GitHub's rate limit, or a reserve; `Until` says when to try again |

When the caller's own context ends first, the error wraps its `context.Canceled` or
`context.DeadlineExceeded` instead: the caller's budget ran out, not GitHub.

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

**Text from GitHub** (titles, labels, logins, repository names) goes through, in order:

1. the text rule (`discordfmt.Plain`, `extrepos`' rule moved there): whitespace runs, line breaks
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
and dated by the item's creation.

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

**The hint**: title `There may already be an issue for this.`, then up to 3 lines `[owner/name#123](url)
<title>`. The `Dismiss` button is added by the hint's sender.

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

The worst cases, checked in `TestWorstCase` with every text (repository included) at its cut and at
four times it, made of characters that grow (`*`, `\`, `😀`, `@here`, `<@&1>`, `a://`, `e` with a
combining accent), the largest number and comment count, the longest state and the longest link; the
largest of each column:

| Reply | Title (256) | Description (4096) | Author (256) | Total (6000) |
|---|---|---|---|---|
| 3 references | 256 | 641 | 256 | 3453 |
| Search list, 10 lines | 21 | 4019 | 256 | 4296 |
| Hint, 3 lines | 39 | 2087 | none | 2126 |

`TestListBudget` renders the search list with a 40-unit state word: 10 lines in 4095 units.

