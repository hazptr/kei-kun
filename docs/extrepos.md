# Extension repositories

Package `internal/extrepos` ([ADR 0010](adr/0010-extension-repository-announcements.md)). The module
polls Mihon/Tachiyomi extension repository indexes, stores each repository's packages, writes one
announcement per publish to an outbox in the transaction that stores the index, and sends the
outbox to each repository's channel.

`fetch.go` fetches an index, `index.go` parses it, `diff.go` compares it with the stored packages and
`render.go` builds the post (all pure but the fetch); `send.go` sends the outbox; `extrepos.go` is
the module, its `poll` job and its health; `settings.go` its settings; `catalog.go` the catalog the
GitHub module matches; `queries.sql` and `queries.go` own its tables.

## Index formats

- **v1**, `index.min.json`: a JSON array, one object per extension (`pkg`, `name`, `code`, `version`,
  `lang`, `nsfw`, `apk`, `sources`). The APK link is the index URL's directory plus `apk/<apk>`, the
  icon `icon/<pkg>.png`; the extension library is the version without its last dot segment
  (`1.4.33` → `1.4`).
- **v2**, `index.json`: an object with the repository's `name` and `extensionList.extensions`
  (`packageName`, `name`, `versionCode`, `versionName`, `contentWarning`, `extensionLib`,
  `resources.apkUrl` and `iconUrl`, `sources`).

The format is told by the first byte (`[` or `{`); anything else, a v2 object without `name`, a
body over 32 MiB decompressed or over 20 000 entries is an invalid index. Entries without a valid
`pkg` are skipped, one whose code doesn't parse keeps its stored row, a repeated `pkg` keeps its
highest code, an unknown content warning counts as NSFW; each is counted as a bad entry. Names and
versions are cleaned and cut to 100 characters; links must be `https` without spaces, parentheses or
angle brackets.

## Polling

The `poll` job runs every 30 s:

1. **Repositories are matched to the settings.** A repository is identified by its normalised URL
   (scheme and host lower-cased, the host's trailing dot, port 443 and an empty `?` dropped, an empty
   path made `/`). A new one is due at once; one that left the list
   is deleted with its packages and its unsent posts. A changed URL is a new repository.
2. **The outbox is sent** ([Sending](#sending)): at most 5 messages and 60 s per run.
3. **Due repositories are fetched** in settings order, for at most 90 s of fetching per run; the
   rest wait for the next run. A fetch cut by that budget, or by the bot stopping, counts nothing
   against the repository.
4. **Once a day**, tombstones (removed packages) older than 365 days and sent posts older than 30
   days are deleted.

A fetch sends `If-None-Match` with the stored `ETag`, else `If-Modified-Since` with the stored
`Last-Modified`. Outcomes:

| Answer | Effect |
|---|---|
| `304`, or a `200` whose body hashes (SHA-256) to the stored body | Unchanged; next check after `interval` (±10 %). For a `200` its validators are stored. |
| A new valid body, first for the repository | **Seed**: every package stored, nothing posted. |
| A new valid body with a downgrade (a lower version code) | **Held** for one poll: nothing stored, the validators kept, so the next poll fetches it again; seen again, it is applied. A `304`, an equal body, another body or a failure in between clears the hold. |
| Any other new valid body | **Applied**: changed packages stored, removed ones marked, and, if anything changed, one outbox row, in one transaction with the validators, the hash and the bad-entry counts. |
| An invalid body | The state becomes `invalid` with that body's validators and hash; packages unchanged; a failure. A `304` or the same body again keeps the state, the failures and the backoff. |
| Connection, TLS or DNS failure, timeout, `4xx`, `5xx` | A failure. |
| What the repository served can't be stored (Postgres refuses a value: SQLSTATE class 22) | A failure (`Not storable: SQLSTATE 22021`): nothing of the fetch stored, the next try fetches it again; later repositories and the purge go on. |

**The version code decides**: a package whose code is unchanged is stored without a post, whatever
else changed. Changes are new, re-added, updated (a lower code marked as a downgrade), renamed
(paired by shared source IDs) and removed. Filters (`content`, `languages`) apply when a post is
sent, never to what is stored or queued.

**Failures** back off: `interval` × 2^(n−1) after the n-th in a row, capped at 1 h (or `interval`
when longer), ±10 %. A `429` or `503` with `Retry-After` waits that long instead, at least
`interval` and at most 6 h. The
count, the next try and the reason are stored, so a restart keeps the backoff. A failure is logged
at warn when it starts and when its reason changes; a recovery at info.

**Fetching** uses the module's own HTTP client: `https` only, no proxy, at most 3 redirects (all
`https`), 30 s per fetch including the body, `User-Agent: kei-kun/<version>`, gzip decompressed by
the module. An `ETag` or `Last-Modified` over 1 KiB or not all printable ASCII is not stored, so
that fetch is unconditional next time. Only public addresses are dialled, checked on every connection; private ranges are
allowed with `EXTREPOS_ALLOW_PRIVATE_ADDRESSES` ([configuration.md](configuration.md#extension-repositories)).

## Storage

| Table | Holds |
|---|---|
| `extrepo_feeds` | one row per repository: validators, body hash, state, seed, check and change times, next try, failures and last error, repository name, held body's hash, bad-entry counts. A write applies only while the body hash is the one read. |
| `extrepo_packages` | each repository's packages (name, code, version, languages, content warning, APK and icon links, library, sources), listed or removed (`removed_at`); `version_at` is when the bot saw the code published, unset for seeded packages |
| `extrepo_posts` | the outbox: one row per changed index with its changes as JSON, its attempts, last failure, the channel that failed and next try, then its send time and message. Changes past 2 MiB of JSON (twice the attachment a post can carry) are not stored, only counted by kind (`omitted`). |

## Catalog

`NewCatalog(pool, guild)` is a reader over `extrepo_packages` for the GitHub module's support hints
and `/ext` issue field ([github.md](github.md#catalog), ADR 0011 §8). `main` builds it without the
module and passes it to `github.New`. `Extensions` lists the listed packages of every stored
repository once each, tombstones left out; an extension's names are `extmatch.Names` of the
package's name (a v1 `App: Name` by the part after the first `: `) and its sources' names, merged
across the repositories that list it, spellings that normalise alike kept once, names too short to
match left out (and an extension left with none). The display filters (`content`, `languages`)
don't apply: an 18+ extension's issues are still issues.

It reads 50 packages a query (keyset on the primary key: repository URL, then package; each source
name once per package) and applies the matcher's bounds as it goes (`extmatch.MaxCatalog` 20 000
extensions, `MaxCatalogWords` 100 000 words, `MaxCatalogBytes` 4 MiB): at the first package or name
past one it stops, reports the cut, and leaves that name's extension out whole with everything after
it. A page holds at most ~10 MiB (50 packages × 500 sources × 100 runes), a few KiB for real
indexes; the result at most the bounds. Measured (`TestScaleCatalog`): 10 repositories listing the same
20 000 packages, 200 000 rows, read in 2.8 s holding 2 MiB; 10 name-heavy repositories cut at the
word bound after 0.3 s. It writes nothing.

## Sending

Each run first drops the posts unsent for 7 days (logged at warn with their change counts; health
Degraded for an hour), then sends the due posts, at most 5 messages and 60 s per run; a backlog
drains over several runs.

- **Channel and order.** A post goes to its repository's `channel`, else the default `channel`, as
  the settings are when it is sent. Posts go out in the order they were written, per channel: a
  post waiting on its channel holds back that channel's later posts only.
- **The message**: rendered when sent, from the stored changes and the current `content` and
  `languages` filters, in the full form, else the summary with `changes.md` attached
  ([ADR 0010](adr/0010-extension-repository-announcements.md) §9). Changes not stored (`omitted`)
  are added to the counts, the summary's `and N more` lines and the attachment's last line; a post
  with omitted changes always uses the summary. Embeds only, pinging nobody. A post whose every
  change the filters now drop is deleted unsent.
- **At least once.** Each message carries the nonce `extrepos-<id>` with `enforce_nonce` while it
  fits Discord's 25 characters, so a repeat inside Discord's nonce window (a few minutes) returns
  the message already created. A post is marked sent with its message ID; a crash after Discord's
  answer and before that resends on the next run and gets the same message. Past the window a
  repeat posts twice.

| Failure | Effect |
|---|---|
| Dropped connection, `5xx` (the message may exist) | On the first attempt sent again at once (the same attempt), then 30 s later, with the same nonce; then the channel's backoff. |
| Timeout (30 s per message, its rate-limit wait included) | As above, without the immediate retry: a rate-limit wait times out the same way. |
| The run's 60 s ending during a call | The run stops. The post is left as it was, unless it has already had a full call: then the cut call counts as a timeout. |
| Channel cached as something other than a text or announcement channel (a thread, a forum) | Not sent; the post waits. |
| Unknown channel (`10003`), Missing Access (`50001`), Missing Permissions (`50013`) | The post waits. An uncached channel is sent to and this decides. |
| Message refused as invalid (`50035`) | Sent once more in the minimal form (the count lines only); refused again, the post is dropped, logged at warn with its change count. |
| Other Discord errors (other `400`s included), a `429` past disgo's own waits | The post waits. |
| Database error | The run fails; the host restarts the job with its backoff. |

A waiting post is tried again after the channel's backoff: a minute, doubling per failed attempt,
at most an hour. The post keeps the channel that failed; when its repository now posts elsewhere it
is due at once there, its attempts starting over. A wait is logged at warn on the post's first
failure and when the kind of failure changes.

## Settings

Group `extrepos` ([configuration.md](configuration.md#extension-repositories)): `repositories` (admin
only), `channel`, `content`, `languages`, `interval`. A changed setting applies on the next run once
it is live: at once from the dashboard, after the next start from the CLI.

## Health

Never Down; a third party's outage doesn't fail the bot's health check.

- No repositories: OK, `No repositories`.
- Each failing or invalid repository gets a field, in settings order: its name (the index's, else
  the URL's host and path), the reason, the failure count when above one and the next try
  (`HTTP 503 (3×), next 20m`).
- A repository whose bad entries pass 10 % of its index gets a field too (`3 bad entries of 20`).
- Each channel whose next post waits after a failed attempt gets a field after the repositories:
  the channel that failed, its unsent posts, the reason, the attempt count when above one and the
  next try, in seconds under a minute (`<#123>: 2 pending, missing permissions (3×), next 4m`).
- Unsent posts dropped in the last hour: `Outbox: 2 unsent posts dropped`.
- The rest are one field: `OK: 3 repositories, 5210 extensions`, with their bad entries if any.
- The fields, as `/status` joins them with the detail and the host's counters, stay within 1024
  characters: repositories and channels that don't fit are counted in `and N more` on the last one
  shown.
- **Degraded** for an invalid index, a `4xx`, a `Retry-After` wait, a value that couldn't be stored,
  three failures in a row, bad entries over 10 %, a channel that is gone, the wrong type or missing
  access or permissions, a post failing three attempts in a row, or a drop of unsent posts within
  the hour; the detail counts the repositories and channels (`1 of 3 repositories failing, 1
  channel waiting`).

## Permissions

View Channels, Send Messages, Embed Links and Attach Files (the summary's file), in the channels
posts go to.
