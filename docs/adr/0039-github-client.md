# 0039. One GitHub client for all features

- Status: Accepted
- Date: 2026-12-25
- Deciders: the maintainer

## Context

`/ext` is to show an extension's recent changes, read from GitHub with `GITHUB_TOKEN`. The client for that token was inside the
`github` module, and features don't import each other ([ADR 0003](0003-module-architecture.md)). The module may also be Off
while `/ext` is On.

GitHub's limits ([REST](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api),
[GraphQL](https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api), read on the date
above) hold whoever asks:

- **5,000 REST requests and 5,000 GraphQL points an hour**, counted apart, for the account the token belongs to. Its other
  tokens spend the same.
- **For both together**: at most 100 requests at once, and 90 s of its processing time a minute, 60 of them for GraphQL. It
  says to estimate that by the time the answers take. Also 900 points a minute for REST and 2,000 for GraphQL, a read being
  one. These can change without notice.
- **It advises to send requests one after another**, and to stop all of them when it asks to wait.

The client therefore sent one at a time, and a live lookup gives up after 5 s, waiting included. The new query takes about
1 s and up to 5 s, so in the same queue members' presses would make references and hints fail.

## Options

1. **A shared package with one client per token.** Moves some 1,000 lines. Chosen.
2. **A second client in `extlookup`.** Nothing moves, but it would go on asking while GitHub told the first to wait, and each
   would find out alone that the token is rejected. Filing has its own because it has its own credential.
3. **`github` reads the changes and publishes them**, as it does open issues. Nothing to publish before someone asks, and
   nothing at all with the module Off.

For the queue:

- **One for everything, with a longer limit**: a slow query holds up every reference.
- **Several requests at once**: against GitHub's advice, and not needed.
- **One per rate limit**: at most two requests at once, one REST and one GraphQL. Chosen.

## Decision

### 1. The package

`internal/githubapi` is shared code: the client, its calls, errors and limits. What it has in common with filing's client is
`internal/githubapi/ghhttp`. The package knows no feature, no settings and no database; the linter holds it to a list of
imports. Each feature declares the calls it uses. Filing keeps its own client.

There is one `Client` for `GITHUB_TOKEN`. `main` still builds it with the `github` module, its only user, so there is none
while that is Off. The next feature that reads GitHub moves it out: built once, whatever the modes, and handed to both.

### 2. The token's state

It is the client's, since a `401` is the token's failure. While rejected, every call but the probe fails with
`ErrTokenRejected` without a request. A feature asks `TokenOK` before its requests. Whoever asks first after 15 minutes sends
the free `GET /rate_limit` ([ADR 0011](0011-github-issues-and-references.md) §3); it takes that turn before sending, so there
is one probe however many ask, and the others are told no until its answer. One that leaves before the answer gives the turn
back. What only looks (`TokenRejected`) never probes: a reference has no time for it.

### 3. The queue

- **One request at a time per rate limit**: REST calls wait for REST calls, GraphQL queries for queries.
- **A third kind, `Answer`**, for a member who waits on a deferred answer: 10 s, the wait included, ahead of `Sync` as `Live`
  is, five in a row at most.
- **`Answer` stops below 1,000 remaining**, `Sync` below 500, `Live` below 100. Queries are only `Sync` and `Answer`: what
  members press never uses up what fixed replies need.
- **A wait GitHub asks for (`retry-after`) holds everything**, and so does a used-up REST limit. A query refused because its
  own limit is used up holds only queries, whether GitHub says so with a `200`, as documented, or a `403`.
- **A refusal for a limit that names no time** (`403`, `429`, or a query's `200`) holds its own queue for a minute, the least
  GitHub asks for, and twice as long for each in a row, up to an hour. It also counts as the failure of what was asked for, so
  that backs off, shows in health and leaves the others their turn. A `403` is one only when its message says so: any other is
  about what was asked for, and one refused repository must not hold up the rest.

A feature that lets members cause requests also has its own limit per minute and doesn't ask twice for the same thing.

## Consequences

- Two requests can run at once where it was one, of the 100 GitHub allows.
- One query at a time also keeps queries within their 60 s a minute. Both queues busy without a pause, as during a first read
  while members press all the time, could pass the 90 s for both; GitHub then asks to wait, and everything does.
- Closing queries no longer wait for the index's sync.
- `github` keeps what is its own: the index, backoffs, the live lookup's limits and its health.
- A new feature that reads GitHub adds its call here and gets the limits with it.
