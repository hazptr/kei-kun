# GitHub

Package `internal/github` ([ADR 0011](adr/0011-github-issues-and-references.md)). The module will keep
an index of the issues and pull requests of the server's public GitHub repositories and serve
references, `/issue search`, support hints and `/ext`'s open issues from it. So far only its API
client exists: `fetch.go`.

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
