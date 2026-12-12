# Extension repositories

Package `internal/extrepos` ([ADR 0010](adr/0010-extension-repository-announcements.md)). The module
polls Mihon/Tachiyomi extension repository indexes, stores each repository's packages, and writes one
announcement per publish to an outbox in the transaction that stores the index. Sending the outbox
to Discord is not implemented yet: rows wait in `extrepo_posts` and the daily purge drops each one
unsent after 7 days, logged at warn, with health Degraded for an hour after every drop. A
deployment running this before the sender drops every publish that way, then posts the last
week's backlog once the sender arrives; deploy the two together.

`fetch.go` fetches an index, `index.go` parses it, `diff.go` compares it with the stored packages and
`render.go` builds the post (all pure but the fetch); `extrepos.go` is the module, its `poll` job and
its health; `settings.go` its settings; `queries.sql` and `queries.go` own its tables.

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
2. **Due repositories are fetched** in settings order, for at most 90 s of fetching per run; the
   rest wait for the next run. A fetch cut by that budget, or by the bot stopping, counts nothing
   against the repository.
3. **Once a day**, tombstones (removed packages) older than 365 days are deleted, sent posts older
   than 30 days deleted, and unsent posts older than 7 days dropped (logged at warn with their
   change counts; health Degraded for an hour).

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
| `extrepo_posts` | the outbox: one row per changed index with its changes as JSON, unsent until the send slice. Changes past 2 MiB of JSON (twice the attachment a post can carry) are not stored, only counted by kind (`omitted`). |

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
- Unsent posts dropped in the last hour: `Outbox: 2 unsent posts dropped`.
- The rest are one field: `OK: 3 repositories, 5210 extensions`, with their bad entries if any.
- The fields, as `/status` joins them with the detail and the host's counters, stay within 1024
  characters: repositories that don't fit are counted in `and N more` on the last one shown.
- **Degraded** for an invalid index, a `4xx`, a `Retry-After` wait, a value that couldn't be stored,
  three failures in a row, bad entries over 10 %, or a drop of unsent posts within the hour; the
  detail counts the repositories (`1 of 3 repositories failing`).
