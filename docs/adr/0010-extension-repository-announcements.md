# 0010. Extension repository announcements

- Status: Accepted (2026-12-12)
- Date: 2026-12-12
- Deciders: the maintainer

## Context

The maintainer (2026-12-11): a module that announces extension updates. A Mihon/Tachiyomi extension
repository publishes an index of its extensions; when a new version is published, post it to a
channel. Poll the index every few minutes with `If-None-Match` (a `304` is free); webhooks are out,
they need admin rights on the repository. Diff by package against the stored index; CI publishes
many extensions at once, so one message per publish, listing name, language, old → new version and a
link, calling out new and removed extensions. Generic GitHub feeds are ruled out. Later candidates:
issue and pull request reference expansion, and an `/ext <name>` lookup over the same index.

**The index formats** (checked 2026-12-12 against public repositories):

- **v1**, `index.min.json`: a JSON array, one object per extension (one APK):

  ```json
  {"name": "Aniyomi: Example", "pkg": "eu.kanade.tachiyomi.animeextension.all.example",
   "apk": "aniyomi-all.example-v14.33.apk", "lang": "all", "code": 33, "version": "14.33",
   "nsfw": 0, "sources": [{"name": "Example", "lang": "all", "id": "4620219025406449669",
   "baseUrl": "https://example.org"}]}
  ```

  `code` is the Android version code (an integer), `version` the display version, `nsfw` 0 or 1,
  `apk` a file name under `apk/` next to the index. Some repositories add keys (`torrent`).
- **v2**, `index.json` (the JSON form of the protobuf `index.pb` that `repo.json`'s `index_v2`
  names): an object with the repository's `name`, `badgeLabel`, `signingKey`, `contact`, `iconUrl`
  and `extensionList.extensions`:

  ```json
  {"name": "Example", "packageName": "eu.kanade.tachiyomi.extension.all.example",
   "resources": {"apkUrl": "https://…/tachiyomi-all.example-v1.6.1.apk", "iconUrl": "https://…",
   "jarUrl": "https://…"}, "extensionLib": "1.6", "versionCode": "106001", "versionName": "1.6.1",
   "contentWarning": "CONTENT_WARNING_MIXED", "sources": [{"id": "9124545289113350724",
   "name": "Example", "language": "es", "homeUrl": "https://example.org", "mirrorUrls": []}]}
  ```

  `versionCode` is a decimal string (int64 in protobuf JSON); there is no extension-level language,
  only each source's; `contentWarning` is `CONTENT_WARNING_SAFE`, `_MIXED` or `_NSFW`; the APK link
  is absolute. One large repository lists about 1700 extensions in 1.8 MB.
- **A repository that moved to v2 leaves a stub at `index.min.json`**: two placeholder entries
  telling old apps to update.
- `raw.githubusercontent.com` answers with a weak `ETag`, `Cache-Control: max-age=300`, and `304` to
  a matching `If-None-Match`; `github.com/<owner>/<repo>/raw/…` redirects there. Its CDN can serve a
  publish up to five minutes late, and different nodes can briefly serve different bodies.

**What exists:**

- **Modules** (ADR 0003): a `Worker`'s jobs run for the process lifetime; `core.Every(name,
  interval, fn)` runs `fn` now and then every `interval()`, and an error from `fn` restarts the job
  with the host's backoff. A `Reporter` gives the module's `/status` row; Down rows fail the
  container's health check. Every table has one owning package (`-- owner:`, `TestTableOwners`),
  its queries generated with sqlc (ADR 0005).
- **Settings** (ADR 0004): one JSON document per group, `Validate` by key and pure (no Discord or
  cache access), `CheckSpec`, the CLI and the generic dashboard form (ADR 0006 §8, D2;
  `Opts.AdminOnly` on `d2a-settings-api`). ADR 0004 §1: a setting is one fixed-shape value; records
  staff add and remove are feature data with their own tables.
- **The records kind** (ADR 0008 §4, merged as `0703e67`): a bounded list of records with no
  identity of their own, read and written as one value; record fields are `Enum` or `Duration` only,
  with a label, help and choices; the text form splits on `;` and whitespace and reads
  `field=value`. A record's problem reads `{setting} {n}: {item}` (`core.item_field`), `null` is
  refused on write, and `FieldInfo` carries `Items` and `MaxItems`.
- **CLI writes** apply on the bot's next start (ADR 0004, Admin CLI); dashboard writes apply at once.
- **Posting**: `logpost` queues posts per channel, coalesces embed-only posts and logs failures
  without returning them; a feature can't learn that its post failed.
- **Permissions** (ADR 0009, `perms-invite`): a module declares what its own calls need as a constant
  returned by `core.Permissioned`; the invite link and the permissions check use the union.
- **i18n** (ADR 0007): channel posts render in the server locale (`shared.locale`, `i18n-bot`, not
  merged); `cmd/i18ngen` (merged) writes accessors for a namespace's catalog; content from outside the
  bot is never translated.
- **Shadow mode** (architecture.md): for modules that act on members or messages; observers have none.
- The bot makes no outbound HTTP request today except the dashboard's OAuth exchange with Discord.

Out of scope: generic feeds (commits, releases, issues), the protobuf `index.pb`, announcing source
changes inside a package (a source added, a mirror changed), and the later candidates, which get
slices of their own (§12).

## Options

**A. Where the repositories live.**

1. *Flat keys for one repository* (`index_url`, `channel`, …): no DSL change. A second repository
   needs a migration of the keys to a list later.
2. *A records setting*, one record per repository: same document, version, audit, CLI and form as
   every setting. Needs `String` and `Channel` record fields, a quoted text form for URLs (they
   contain `;` and `=`), and a rule for records that key feature state.
3. *A feature table* with its own commands or dashboard section: an API, history, conflict handling
   and a form of its own for a list that changes a few times a year.

**B. What is stored per repository.**

1. *The raw index body*: up to megabytes per change; every diff re-parses two bodies.
2. *One row per package* with the fields the diff, the post and the later lookup read: diffs are a
   query; a removed package stays as a tombstone.
3. *Version and version code only*: enough to diff, not to name a removed package, detect a rename
   or answer a lookup.

**C. What counts as an update.**

1. *The version code changed*: what the app compares to offer an update.
2. *The version string changed*: strings that compare as text; a rebuild with a new code and the
   same name goes unannounced.

**D. Sending.**

1. *Through `logpost`*: a failed post is lost after the stored index has moved on.
2. *An outbox*: the diff is written in the transaction that stores the new index and sent from there,
   so a missing channel or a Discord outage delays a post and never loses it.

**E. A publish too large for one message.**

1. *Split over several messages*: 300 updates at ~150 characters a line are eight messages.
2. *A summary*: counts, as many names as fit, and the full list as an attached file; still one
   message.
3. *Truncate* with "and N more": the rest is lost.

**F. An index that shrinks massively** (a broken publish, a stub left behind).

1. *Apply it*: its removals post like any other change, in the summary form when large.
2. *Hold it* past a threshold and apply it only when it persists.
3. *Never remove in bulk* without an admin's confirmation.

**Do nothing:** each server runs its own script or a generic feed bot that announces commits, not
extensions.

## Decision

A2, B2, C1, D2, E2, F1. The details below are what the code is checked against.

**Decided by the maintainer** (2026-12-12, on the first draft):

- No shrink guard or hold: removals post like any other change, and a large publish uses the summary
  form with its attachment (F1).
- NSFW extensions are listed and marked 18+ by default (`content` `all`).
- Crossposting is a later slice (§12).
- Fetching stays default-deny for non-public addresses, with the filter of §5.

**Why A2 and not A3.** ADR 0008 §4 keeps in tables what has an identity the bot assigns, an
unbounded number of entries, or edits one entry at a time. A repository list is bounded (10), edited
rarely and as a whole, and a repository's identity is its own value, the normalised URL, not an ID
the bot hands out. The state keyed by it is a cache: losing it costs a silent reseed (§8). That
makes it a setting under the natural-key rule (§2), with the version, audit, CLI and form every
setting has.

### 1. The module

- **`internal/extrepos`**, module and settings group `extrepos` (title "Extension repositories"): a
  `Worker` (job `poll`), a `Reporter` and `core.Permissioned`. A feature package; it adds itself to
  the `features-independent` deny list.
- Files: `index.go` parses a body into packages (pure), `diff.go` compares them with the stored ones
  (pure), `render.go` builds the message (pure), `fetch.go` the HTTP client, `extrepos.go` the
  module, job and health, `settings.go`, `queries.sql` and `queries.go`.
- Its Discord calls (`CreateMessage`), the channel lookup (`Channel(id)` from the gateway cache, for
  the type check of §10) and the HTTP fetch go through interfaces it declares; `main` passes the
  client's REST API, its caches and the module's own `http.Client` (§5).

### 2. Settings

| Key | Kind | Default | Section |
|---|---|---|---|
| `repositories` | records, at most 10: `url`, `channel`, `link`, `page_url`; admin only | none | Repositories |
| `channel` | channel, optional; text or announcement | unset | Posts |
| `content` | enum: `all`, `hide_nsfw`, `safe_only` | `all` | Posts |
| `languages` | string, optional, at most 500 characters | `""` (every language) | Posts |
| `interval` | duration, 1m to 1d | `5m` | Polling |

`repositories` is labelled `Repositories`, help `Mihon/Tachiyomi extension index URLs
(index.min.json or index.json)`. A repository record:

| Field | Kind | Meaning |
|---|---|---|
| `url` | string, at most 500 characters; the natural key | the index URL, `https` |
| `channel` | channel, optional; text or announcement | where its posts go; unset: the module's `channel` |
| `link` | enum: `apk`, `page`, `none` | each line's link: the APK, a page built from `page_url`, or none |
| `page_url` | string, optional, at most 500 characters | `https` URL with `{pkg}` (the package name, path-escaped), for `link` `page` |

Text form: `'https://example.org/repo/index.json' channel=123 link=apk page_url=''`.

- **No repositories, no requests**: the default polls nothing and its health row is OK, `No
  repositories`.
- **`repositories` is admin only** (`Opts.AdminOnly`): it makes the bot fetch URLs (§5).
- **`languages`**: language codes separated by spaces or commas (`en pt-BR`), compared
  case-insensitively; empty means every language. Each code `[A-Za-z0-9-]{1,20}`, at most 50.
- **`content`**: `all` lists every extension and marks NSFW ones 18+; `hide_nsfw` leaves NSFW ones
  out; `safe_only` leaves out NSFW and mixed ones (§3).
- **Filters apply when a post is built, never to what is stored**: a filter changed later neither
  floods nor hides the stored state, and counts in a post are of what it lists.
- **No `shadow`**: the module posts announcements and doesn't act on members or messages
  (architecture.md, Shadow mode). A trial run is a repository pointed at a staff channel.

**Validate**, by key:

- `repositories`: each `url` absolute `https`, a host, no user info, no fragment; URLs unique after
  normalising (scheme and host lowercased, default port dropped), compared normalised and kept as
  typed (the module keys its state by the normalised form); each
  record's channel or the module's `channel` set (`core.ErrRequiredWithout` naming
  `repositories.<n>.channel`); `page_url` `https`, free of whitespace and `(`, `)`, `<`, `>`, with
  `{pkg}` as its only placeholder (`core.ErrUnknownPlaceholder`), required when `link` is `page`
  (`core.ErrRequiredWhen`); a fragment is allowed.
  Both field errors come from ADR 0008 slice 5a, or from slice 3c here if it lands first. A record field's problem is named by path (`repositories.2.url`) and reads `Repositories 2:
  URL must …` on the dashboard.
- `languages`: the token rule above; `interval` 1m to 1d.
- **Channel types**: `Validate` is pure and has no channel cache, so it can't tell a thread or forum
  ID from a text channel's. The picker offers text and announcement channels only (`ChannelTypes`),
  and sending refuses any other type before calling Discord (§10).

**The records kind grows** (slice 1, amending ADR 0004 §1 and ADR 0008 §4):

- **`String` and `Channel` record fields.** `String` zero value `""`, `Channel` zero value `null`.
  `CheckSpec` accepts `Enum`, `Duration`, `String` and `Channel` in a record; a record field may set
  a label, `Help`, `Optional`, `MaxLen` (`String` only) and `ChannelTypes` (`Channel` only), and
  nothing else; it still refuses `;`, `=` and whitespace in an enum choice. A record field's problem
  reads `{setting} {n}: {item}` (`core.item_field`).
- **The natural-key rule.** A records setting may name one record field its natural key. The group's
  `Validate` keeps it unique (compared normalised), and the field's `FieldInfo` says so. Feature state
  keyed by it belongs to the feature's tables, and is deleted when its key leaves the list. Changing
  the key is removing one record and adding another. Records without a natural key stay as ADR
  0008 §4 has them: no feature state may be keyed by them.
- **Quoting in the text form.** A value may be single-quoted: `''` is empty, and inside a quoted
  segment `\'` is a quote and `\\` a backslash; outside quotes a backslash is literal. `;` and
  whitespace split records and words only outside quotes. A word starting with `'` is the first
  field's value (not split at `=`); otherwise a word is `field=value` and the value may be quoted
  (`page_url='https://x/?a=b;c'`). A quote left open is `core.unterminated_quote`; text after a
  closing quote within the same word is `core.after_quote`. `FormatText` quotes the first field's
  value always when it is a `String`, and any other value that is empty or contains whitespace, `;`,
  `=`, `'`, `"` or `\`. Unquoted input that parsed before parses the same.
- **The form**: the D2 records input gains a text input and a channel picker for these kinds.
  `Opts.ShownWhen` on a record field names a sibling field of the same record; `CheckSpec` checks
  that it does (slice 5).

### 3. Reading an index

- **Format by shape**: a body whose first non-space byte (after a UTF-8 byte order mark, skipped) is
  `[` is v1, `{` is v2; anything else is invalid (`unsupported format`), which is what `index.pb`
  reads as. A v2 object with a string `name` and no `extensionList`, or an `extensionList` without
  `extensions`, is an empty index (protobuf JSON leaves an empty list out); without `name` it is
  `unsupported format`, so a bare `{}` or an error object is never read as an empty index. An
  `extensionList` that isn't an object or `extensions` that isn't an array is `unsupported format`.
- **One package model** for both:

| Field | v1 | v2 |
|---|---|---|
| `pkg` | `pkg` | `packageName` |
| `name` | `name` | `name` |
| `code` (int64) | `code` | `versionCode`, parsed |
| `version` | `version` | `versionName` |
| `langs` | `lang`, then each source's `lang`, deduplicated | each source's `language`, deduplicated |
| `content` | `nsfw` 1 → `nsfw`, else `safe` | `contentWarning` → `safe`, `mixed`, `nsfw`; unknown (missing, a number, a new name) → `nsfw`, counted as bad |
| `apk` | index URL's directory + `apk/` + `apk` | `resources.apkUrl` |
| `sources` | `[{id, name, lang, url: baseUrl}]` | `[{id, name, lang: language, url: homeUrl}]` |

- **Shown language**: the package's one language, or `all` when it lists `all` or several; a package
  with no language shows no language segment.
- **Language filter**: a package passes when one of its languages is listed, it is `all`, or it
  lists none (counted as `all`). Languages are lower-cased at parse.
- **`pkg`** matches `[A-Za-z0-9_.]{1,200}`, else the entry is bad. In `page_url` it is
  path-escaped.
- **`apk`**: at most 500 bytes of valid UTF-8, parsed as an absolute `https` URL with a non-empty
  hostname and no user info, and free of whitespace, the characters the text rule strips, and `(`,
  `)`, `<`, `>` (v1: the joined URL, from a file name `[A-Za-z0-9._+-]+\.apk`); otherwise the line
  has no link. A source's URL is kept when it is at most 500 bytes of valid UTF-8 free of
  whitespace and the stripped characters, else empty.
- **Sources**: at most 500 per package; a source that isn't an object or whose `id` isn't an int64
  is dropped. The array is walked one element at a time: past 500 kept or 500 dropped, the rest are
  skipped unread and counted.
- **Text**: in names (the repository's too) and versions, whitespace (tabs, line breaks, U+2028 and
  U+2029 included) becomes one space; control (Cc), format (Cf, except U+200C and U+200D) and
  separator (Zl, Zp) characters are stripped; the text is trimmed, cut to 100 runes and trimmed
  again before the cut mark. An empty name is stored empty and rendered as the `pkg`. A language
  that doesn't match `[A-Za-z0-9-]{1,20}` is dropped. In a post,
  names and versions go through `discordfmt.EscapeInline` within a line and `discordfmt.Escape`
  at a line start. A name that reads as a URL may still be
  auto-linked by Discord's client; accepted, since the message pings nobody and embeds no preview.
- **Bad entries**: an entry whose `pkg` is missing or fails the rule is skipped (it was never stored,
  so it can't be removed). An entry with a valid `pkg` whose `code` doesn't parse keeps its stored row
  unchanged and isn't counted as removed; a `pkg` not stored yet is skipped. A repeated `pkg` keeps
  its highest code. An omitted `versionCode` (protobuf JSON leaves a zero out) is a code that
  doesn't parse. Each is counted in health.
- **Limits**: the body is read to at most 32 MiB decompressed and decoded as a stream; more is
  invalid. At most 20 000 entries, bad ones included.

### 4. Polling

- **One job, `poll`**: `core.Every("poll", 30s, …)`. Each run first sends the outbox (§7), for at
  most 5 rows and 60 s, then fetches the repositories that are due, one at a time in settings order,
  for at most 90 s of fetching; what is left waits for the next run. The job returns an error only
  for its own failures (the database); a repository's failure is that repository's state.
- **Due time**: after a fetch that reached the server (`200`, `304`), `next_at` is `interval` later,
  ±10 % jitter. A due time is served by the next run, and runs are 30 s apart plus their own length,
  so the spacing varies by that much; accepted. No start jitter: at start a repository whose stored
  `next_at` has passed (or that has none) is fetched on the first or second run; one in backoff keeps
  its `next_at`.
- **Conditional requests**: `If-None-Match` with the stored `ETag` (weak ones as given), and
  `If-Modified-Since` with the stored `Last-Modified` when there is no `ETag`. A `304` updates
  `checked_at` only. A `200` whose body's SHA-256 equals the stored `body_hash` counts as a `304` (its
  validators are stored). Any other `200` is processed and its validators and hash stored in the same
  transaction as its packages (§6), so a crash mid-way refetches.
- **Failures** (connection, timeout, `5xx`, `429`, other `4xx`, an invalid body): the next try is
  `interval` × 2^(n−1) after the n-th consecutive failure, capped at 1 h (or `interval` if longer),
  ±10 % jitter. A `429` or `503` with `Retry-After` waits that long instead, at least `interval` and capped at 6 h. `failures`,
  `next_at` and `last_error` are stored on the feed, so a restart keeps the backoff. Logged at warn on
  the first failure and when the kind of failure changes, at info when it recovers.
- **An invalid body** (§3) stores its `ETag` and hash with the state `invalid` and counts as a
  failure. A `304` (or an equal hash) while `invalid` keeps the state, `failures` and the backoff; the
  previous packages stay. The next different body replaces it.
- **Settings changes** apply on the next run after they are live (a dashboard write at once, a CLI
  write after the next start): a new URL is due at once; a removed repository's rows, its unsent
  outbox rows included, are deleted on that run.

### 5. Fetching

- **Its own `http.Client`**: no proxy, at most 3 redirects, `https` only (an `http` redirect target
  fails), `User-Agent: kei-kun/<version>`. 30 s per fetch, covering the connection, the headers and
  the whole body read.
- **Compression**: the transport's own decompression is off; the request sends `Accept-Encoding:
  gzip` and the module decompresses, counting the decompressed bytes against the 32 MiB cap (§3).
- **Addresses.** The dialer checks the address actually dialled, after unmapping IPv4-mapped IPv6
  addresses and stripping any zone, on the first request and every redirect (so a DNS answer that
  changes can't get past it):
  - **IPv4**: global unicast (`netip.Addr.IsGlobalUnicast`), not private (`IsPrivate`), and not in
    `0.0.0.0/8`, `100.64.0.0/10`, `192.0.0.0/24`, `192.0.2.0/24`, `192.88.99.0/24`,
    `198.18.0.0/15`, `198.51.100.0/24`, `203.0.113.0/24`, `240.0.0.0/4`;
  - **IPv6**: inside `2000::/3` only, and not in `2001::/23`, `2001:db8::/32`, `2002::/16` or
    `3fff::/20` (which leaves out `64:ff9b::/96`, `100::/64`, unique local, link-local, loopback,
    multicast and unspecified by construction).

  Everything else is refused. A self-hosted repository on a private network is allowed with
  `EXTREPOS_ALLOW_PRIVATE_ADDRESSES=true` (environment, the operator's choice; default off), which
  lifts the IPv4 private and CGNAT ranges and IPv6 unique local (`fc00::/7`) only.
- No credentials, cookies or Discord data are ever sent.

### 6. Storage

The next free migration number, `-- owner: extrepos`:

- **`extrepo_feeds`** `(guild_id, url)`, `url` normalised (§2): `etag`, `last_modified`,
  `body_hash`, `state` (`ok`, `invalid`), `seeded_at`, `checked_at`, `changed_at`, `next_at`,
  `failures`, `last_error`, `repo_name` (v2's `name`, cut as in §3), `downgrade_hash` (§7),
  `bad_entries JSONB` (the counts of §3's bad entries by kind, written in the index's transaction).
- **`extrepo_packages`** `(guild_id, url, pkg)`: `name`, `code BIGINT`, `version`, `langs TEXT[]`,
  `content`, `apk`, `sources JSONB`, `source_ids BIGINT[]` (indexed, for renames), `updated_at`,
  `removed_at` (null while listed). A removed package stays as a tombstone, so a re-add shows its old
  version. Tombstones older than 365 days are deleted by the `poll` job once a day.
- **`extrepo_posts`** (the outbox): `id` (an identity column), `guild_id`, `url`, `created_at`,
  `diff JSONB` (§7's changes, every field a post needs), `attempts`, `last_error`, `next_at`,
  `sent_at`, `message_id`. No channel: it is resolved at send (§7).
- The URL is the repository's identity (the natural key, §2): a record whose URL changes is a new
  repository (seeded, §8) and the old one's rows go. One process writes (ADR 0004 §8), so a
  repository's poll needs no row lock.

### 7. Diffing and the outbox

`diff.go` takes the stored packages (listed and tombstones) and the parsed index and returns the
changes:

| Change | When | Line |
|---|---|---|
| **New** | a `pkg` not stored, or a tombstone listed again | name, language, version (a re-add: old → new) |
| **Updated** | a listed `pkg` whose `code` differs | name, language, old → new version; a lower code marked as a downgrade |
| **Renamed** | a new and a removed package in the same publish that share a source ID | old name → new name, old → new version; a lower code marked as a downgrade |
| **Removed** | a listed `pkg` missing from the index | name, language, last version |

- **The version code decides**: a changed `version` with the same `code` (and a changed name,
  language, content warning, APK or sources) is stored without a post. The shown version is
  `version`; two codes with the same `version` show `version (code)`.
- **Renames** pair by shared source ID, one to one, the pair with the most shared IDs first; what
  doesn't pair stays new or removed. A source ID listed by more than two packages on one side
  pairs nothing, and at most 20 000 candidate pairs are considered (new packages in `pkg` order
  while theirs fit), so pairing stays linear in the sources.
- **A diff with a downgrade waits one poll**: a body whose changes include any downgrade is not
  applied; its hash goes into `downgrade_hash` and its validators aren't stored, so the next poll
  fetches again. If that poll sees the same body, it is applied whole. Any other outcome clears
  `downgrade_hash`: a `304`, a `200` equal to `body_hash`, a different body (applied or held in its
  turn), an invalid body, or a failed fetch. So A, B (held), `304` (cleared), B (held again) posts
  nothing, and a CDN node serving an older body for one poll posts nothing.
- **One transaction per changed index**: the packages, the feed's validators, hash, state and
  `bad_entries`, and, when the diff has any change, one outbox row: at most one row per repository
  per poll. Filters apply only when the row is sent (§9).
- **Sending** (at the start of each run, at most 5 rows and 60 s, so a backlog drains over several
  runs): due rows oldest first by `id`. The channel is resolved from
  the current settings (the record's, else the module's); a row whose repository is gone was deleted
  with it (§4). One message per row.
- **Delivery is at least once.** The message carries the nonce `extrepos-<id>` with
  `enforce_nonce` while that is at most 25 characters (an ID of up to 16 digits); past that it is sent
  without a nonce. Discord drops a
  repeat only inside its nonce window (a few minutes). An ambiguous outcome (a timeout, a dropped
  connection, a `5xx`) is retried at once and then after 30 s, inside that window, before the backoff
  of §10. A repeat past the window posts twice. A sent row keeps its `message_id` and is deleted after
  30 days.
- **Ordering**: one rule, posts in `id` order per channel. A row waiting on its channel (§10) holds
  back that channel's later rows only; other channels go on.

### 8. First run

- A repository with no `seeded_at` stores its first valid index and posts nothing; logged at info
  (`seeded`, with the count). The same for a changed URL and after its rows were removed.
- A repository whose first fetch fails stays unseeded and retries with backoff (§4); nothing is
  posted until a seed succeeds, and the changes between the seed and the next publish are the first
  post.

### 9. The message

One message per outbox row: embeds only, `AllowedMentions` empty, rendered in the server locale when
it is sent. Lengths are counted in UTF-16 code units, as rendered in the server locale: within Discord's
limits whether it counts code points or code units.

- **Title**: the repository's name (v2's `name`, else the URL's host and path, cut to 100), as the
  first embed's author line.
- **Sections in order: New, Updated, Renamed, Removed**, each an embed titled with its count
  (`{count, plural, one {# extension updated} other {# extensions updated}}`), lines sorted by name
  with the server locale's collation, then `pkg` (a rename by its old name). A line: `**Name** · lang · 1.6.0 → 1.6.1 ·
  [APK](url)`; `18+` on NSFW ones when `content` is `all`; names and versions escaped
  (§3).
- **The full form** when every line fits one message: at most 10 embeds, 6000 units across them,
  4096 per description, 256 per title. A section longer than one description continues in an
  untitled embed.
- **The summary form** otherwise, one embed that fits by construction:
  - the description starts with one count line per non-empty section (at most four lines of a
    bounded catalog message), measured as rendered;
  - then a name list per section in the order New, Renamed, Removed, Updated, each name at most 100
    runes before escaping (at most 200 units after): names are added while the description stays
    within a 3500-unit budget, keeping room for the section's `and N more` line (measured as rendered at
    its longest count), which closes a section that ran out of room;
  - nothing else in the embed is variable beyond the 100-character author line, so the embed stays
    under 4096 and 6000;
  - the full list is attached as `changes.md`, the same lines with links as plain URLs, cut at a line
    boundary to 1 MiB with a last line `… N more lines not shown`.
- **The minimal form**: one embed with the author line and the count lines, no names, no file. Used
  once when Discord refuses a message as invalid (§10).
- **Rendering happens at send**, from the row's `diff`: a locale or filter change applies to posts
  not yet sent. A row whose every line the filters now drop is deleted unsent.

### 10. Failure handling

| Failure | Effect |
|---|---|
| Index unreachable, `5xx`, timeout | Backoff (§4); state and packages unchanged; health Degraded after 3 failures in a row (`HTTP 503 (3×), next 20m`). |
| `429` / `Retry-After` | Waits as asked, at least `interval`, capped at 6 h; Degraded while waiting. |
| `404`, `410`, other `4xx` | As a failure, backoff to the cap; Degraded at once (`HTTP 404`). |
| Invalid JSON, unsupported format, over a limit | `state = invalid` with its `ETag` and hash; packages unchanged; Degraded (`Invalid index: …`); logged at warn once per body. |
| Bad entries (§3) | Skipped or kept as stored; the post goes on; counted in health fields; Degraded only while over 10 % of the index. |
| An index that shrinks massively (a broken publish, a stub) | Applied: its removals are posted like any change, in the summary form when large. |
| Channel unset (record and module) | Refused by `Validate`; can't be stored. |
| Channel in the cache and not a text or announcement channel (a thread, a forum) | Not sent; the row waits for its channel with backoff from 1 min to 1 h; Degraded (`<#id>: not a text or announcement channel`). |
| Channel not in the cache | Sent anyway; Discord's answer decides (`10003` below). |
| Channel gone (`10003`), Missing Access (`50001`), Missing Permissions (`50013`) | The row waits for its channel, retried with backoff from 1 min to 1 h; Degraded (`<#id>: missing permissions`); polling and storing go on. |
| Message refused as invalid (`50035` Invalid Form Body) | Permanent: rendered once more in the minimal form (§9) and sent; refused again, the row is dropped, logged at warn with its counts. |
| Other Discord errors, `429` beyond disgo's own waits | Retried with the channel's backoff (an ambiguous outcome first as in §7); logged at warn. |
| An outbox row older than 7 days unsent | Deleted, logged at warn with its counts; Degraded for an hour. That hour is kept in memory: a restart clears it, the log keeps the drop. |
| Database error | The run returns it; the host restarts the job with its backoff. |

- **Health is never Down**: a repository or a channel failing degrades the module only; the bot's
  health check doesn't fail for a third party's outage. Down only as `settings.Unavailable`.
- **Health fields**, each value within Discord's 1024 runes and names escaped: failing repositories
  first, one each (`<name>: <state>`, the reason, the next try), then each channel with waiting rows
  (`<#id>: N pending, <reason>`), then the repositories that are OK collapsed into one field
  (`OK: 3 repositories, 5210 extensions`). Bad-entry counts come from `bad_entries`. A value that
  would pass the limit ends with `and N more`.

### 11. Permissions, rate limits, i18n, dashboard

- **Permissions**: `extrepos.Permissions` = View Channels, Send Messages, Embed Links, Attach Files
  (the summary's file). Static (ADR 0009), whatever the settings; pinned in a test and added to
  `requiredPermissions`. Posts go to text and announcement channels only (§2, §10).
- **Rate limits**: at most one message per repository per poll, sequential; disgo's per-route limits
  apply. Upstream: one request per repository per `interval`, `304`s when nothing changed, and the
  backoff above.
- **i18n**: post text in `locales/en/extrepos.json` with generated accessors; plural counts as
  `plural`, section titles as `select` where they share a shape. Until `i18n-bot` gives
  `Locales.ForServer`, the module renders `Msg.English()`; after it, the server locale, a one-line
  change. Names, versions, languages and URLs are arguments, never translated. Settings labels
  follow `i18n-settings` (derived IDs) like every group.
- **Dashboard**: settings only, through the generic form (D2 and the records input of ADR 0008 slice
  7, with this ADR's `String` and `Channel` record inputs). No section of its own; status through
  `/api/status` like every module.

### 12. Later candidates

- **`/ext <name>` lookup** (`Commander`): autocomplete over `extrepo_packages` (listed, filters
  applied), answering with the package's version, language, sources and link; ephemeral by default.
  Reads only this module's tables.
- **Issue and pull request references**: expanding `owner/repo#123` in messages is a chain step with
  its own settings and an outbound API with stricter rate limits; it shares no state with the index,
  so it is a separate module and ADR, not part of this one.
- **Crossposting** in announcement channels: a `crosspost` toggle, limited by Discord to 10
  crossposts per channel per hour; past that the message stays unpublished, counted in health.

## Consequences

- A server points the module at its repository's index and gets one post per publish, with renames
  and removals called out and no flood on first setup or on a URL change.
- The records kind grows by two field kinds, quoting and the natural-key rule; `CheckSpec`, the
  codec, `ParseText` / `FormatText`, `FieldInfo`, the CLI and the D2 records input change with it
  (amendments to ADR 0004 §1 and ADR 0008 §4).
- The bot makes outbound requests to URLs staff choose: admin only, `https` only, global unicast
  addresses only unless the operator allows private ones, size and time bounded.
- A new table set and migration; `extrepos` joins the `features-independent` rule, `main`'s settings
  list and module list, and `requiredPermissions` (the invite link gains nothing new: the four
  permissions are already `logpost`'s).
- `extrepos` sorts lines with `golang.org/x/text/collate` (already a dependency through `x/text`),
  by the server locale.
- Docs: `docs/extrepos.md` (behaviour, formats, settings, failure handling, health),
  `configuration.md` (keys, the records quoting, `EXTREPOS_ALLOW_PRIVATE_ADDRESSES`),
  `architecture.md` (package row, migration row, registered modules), `setup.md` unchanged.

### Branches (one or two commits each)

**Dependencies**: the records kind (merged, `0703e67`), `perms-invite` (`core.Permissioned`, ADR
0009), `d2a-settings-api` (`Opts.AdminOnly`), ADR 0008 slice 5a (`core.ErrRequiredWhen`,
`core.ErrUnknownPlaceholder`), `i18n-bot` and the D2 records input where named.

- **1. `records-strings`**, on the records kind of `0703e67`: `String` and `Channel` record fields
  with their zero values, the record-field options `CheckSpec` allows (label, `Help`, `Optional`,
  `MaxLen` for `String`, `ChannelTypes` for `Channel`), the natural-key flag, quoting in the records
  text form and in `FormatText`, `core.unterminated_quote` and `core.after_quote` with their catalog
  messages; amendments to ADR 0004 §1 and ADR 0008 §4. *Done*: codec and text round trips for URLs
  with `;`, `=`, quotes, backslashes and spaces, a quoted first field, `\'` outside quotes literal,
  an open quote and text after a closing quote refused with their messages, unquoted input
  unchanged, empty strings, a channel record field decoded and validated, `CheckSpec` refusals per
  option and kind, CLI `set`/`show` with quoted values, a `testdb` write and history;
  `configuration.md`; CI green.
- **2. `extrepos-index`**: `index.go` (v1 and v2 by shape, the package model, the `pkg`, `apk`,
  source, language and text rules, bad entries, limits) and `diff.go` (new, updated, downgrade,
  renamed, removed, re-added, the version-code rule, the downgrade rule: any diff with a downgrade is
  flagged to wait). Pure; no module yet. *Done*: table tests over small v1 and v2 fixtures under
  `internal/extrepos/testdata` (generic names), a v2 index with mixed content warnings, the stub
  case posting its removals, rename pairing with several candidates, a diff with one downgrade among
  updates flagged, an unparsable code on a stored and on a new `pkg`; a fuzz test asserting no panic,
  every `pkg` matching its rule, every link passing the `apk` rule, at most 500 sources each with an
  int64 ID, every language matching `[A-Za-z0-9-]{1,20}`, every text at most 100 runes with no
  control characters; CI green.
- **3a. `extrepos-fetch`**, in parallel with 1 and 2: `fetch.go` (conditional requests, redirects,
  the address filter with unmapping and zone stripping, manual gzip under the cap, the 30 s limit
  over the body). *Done*: `httptest` tests for `200`/`304`, `Retry-After`, a redirect to `http`
  refused; dial tests for every listed IPv4 range, `192.88.99.0/24`, an address outside
  `2000::/3`, each excluded IPv6 range, a v4-mapped private address and a zoned link-local address
  refused, a public IPv4 and a `2000::/3` address allowed; the opt-in lifting only its ranges; a
  gzip bomb stopped at 32 MiB; a slow body cut at 30 s; CI green.
- **3b. `extrepos-render`**, after 2: `render.go` (full, summary and minimal forms, escaping,
  collation, the attachment and its 1 MiB cut), English via `Msg.English()`. *Done*: render tests at
  the 10-embed, 6000- and 4096-rune limits; a 300-update publish in the summary form; the worst
  case: 100-rune names and versions made of characters `discordfmt.Escape` doubles, in every
  section, in all three forms, within every limit; an attachment over 1 MiB cut with its last line;
  CI green.
- **3c. `extrepos-poll`**, after 1, 2, 3a, `d2a-settings-api` and ADR 0008 slice 5a (or adding
  `core.ErrRequiredWhen` and `core.ErrUnknownPlaceholder` with their catalog messages itself, if it
  lands first): the migration, `queries.sql` and wrapper, settings (`Opts.AdminOnly`) and
  `Validate`, the `poll` job with due times, the per-run fetch budget and persisted backoff,
  `body_hash`, `bad_entries`, the seed, the downgrade hold and its clearing, outbox rows written in
  the index's transaction (nothing sent: until 3d merges rows accumulate, so 3c isn't deployed
  alone), repository removal, health fields, wiring in `main`, `features-independent`. *Done*:
  `testdb` tests for a seed without a row, one outbox row per changed index in the same transaction
  whatever the filters, an equal hash taken as a `304`, a `304` while `invalid` keeping the backoff,
  a restart keeping the backoff, tombstones and re-adds, a diff with a downgrade applied on its
  second sighting, the sequence A, B, `304`, B posting nothing, a URL change reseeding, a removed
  repository's rows and unsent posts deleted; a health test with 10 repositories with maximum-length
  names within 1024 runes per field; `docs/extrepos.md`, `configuration.md`, `architecture.md`; CI
  green.
- **3d. `extrepos-send`** (done 2026-12-12), after 3b, 3c and `perms-invite`: sending at the start of each run (5 rows
  and 60 s per run), the channel resolved from current settings, the channel lookup, nonces with the
  length fallback and the in-window retries, per-channel waiting, the channel-type refusal, the
  minimal-form retry and drop on `50035` only (any other `400` waits on the channel's backoff), the
  7-day cut, `Permissions`. *Done*: tests with a REST
  fake that drops a repeated nonce inside its window: a crash between Discord's answer and the row's
  update posting once, a missing channel holding only its own rows and then sending in order, a
  cached thread refused without a call, an uncached channel sent to and its `10003` handled, a
  `50035` sent once more minimal and then dropped, another `400` waiting, a backlog of 12 rows sent over three runs; the
  permissions test; docs; CI green.
- **4. `extrepos-i18n`**, after 3d and `i18n-bot`: render with `Locales.ForServer`, collation and
  summary budgets measured in the server locale, `en-XA` leftover test. *Done*: a post rendered in a
  test locale and through the fallback chain; a summary in a locale with longer count lines within
  its limits; no English leftovers; CI green.
- **5. `extrepos-form`**, after 1 and the D2 records input (ADR 0008 slice 7): text and channel inputs
  in records rows; `Opts.ShownWhen` on a record field naming a sibling field of the same record,
  checked by `CheckSpec`; the annotation on `page_url` (shown when `link` is `page`). *Done*:
  `CheckSpec` refusing a `ShownWhen` that names no sibling; Vitest for a repository row added, edited
  and removed, `page_url` hidden and shown, server problems mapped to `repositories.<n>.<field>`; CI
  green.
- **6. `extrepos-lookup`** (later, own amendment if it needs a new seam): `/ext <name>` over the
  stored packages. *Done*: autocomplete and answer tests, filters applied, docs; CI green.
- **7. `extrepos-crosspost`** (later): the `crosspost` toggle and the hourly cap. *Done*: crosspost
  after send, the cap leaving a message unpublished and counted; docs; CI green.

1, 2 and 3a run in parallel; 3b after 2; 3c after 1, 2, 3a, `d2a-settings-api` and 0008 slice 5a
(or with its own field errors); 3d after 3b, 3c and `perms-invite`; 4 after 3d and `i18n-bot`; 5
after 1 and the D2 records input; 6 and 7 when asked for.

### Risks

- **A moved or stubbed repository posts its removals** (one summary with the attachment); the admin
  edits the URL, which reseeds silently.
- **A CDN serving an older body on two polls in a row** reads as a downgrade and then an update.
  Downgrades are marked; a real revert looks the same, and is announced one poll late.
- **A name that reads as a URL** can be auto-linked by Discord's client; it pings nobody and has no
  preview.
- **Duplicates past Discord's nonce window**: a crash with a send in flight, recovered after the
  window, posts twice. Delivery is at least once.
- **Source-ID renames can mis-pair** when one publish splits or merges packages; the worst case is
  a renamed line where new and removed lines were right.
- **A stale body with no code signal**: a CDN serving an older body can remove a package added in the
  newest publish (posted as removed, then re-added on the next poll), or relist a tombstone at its
  old code (posted as re-added). Neither lowers a code, so neither waits.
- **A v2-shaped body with no extensions is an empty index**: one with the repository's `name` and no
  `extensionList.extensions` removes every package, posted like any removal. Accepted: no shrink
  guard (Decision). A bare `{}` or an object without `name` is `unsupported format`.
- **Upstream format drift**: unknown keys are ignored; a missing or malformed required key makes
  entries bad (counted) rather than the whole index invalid.
- **Outbound fetches of staff-chosen URLs**: bounded by admin-only editing, `https`, the address
  filter, redirects, size and time limits.

## Amendment (2026-12-12): reading an index (`extrepos-index`)

Review of slice 2 settled what §3 and §7 left open, written into them above: a v2 object with its `name` and without
`extensionList.extensions` is an empty index, one without `name` unsupported; an unknown content warning fails closed as `nsfw`
and is counted; a package with no language counts as `all` and shows none; languages are
lower-cased; the text rule also strips format and separator characters and collapses whitespace,
and an empty name renders as the `pkg`; the `apk` rule refuses user info, an empty hostname and
the stripped characters; the 20 000 limit counts every entry; a sources array is walked and
bounded rather than read whole; rename pairing is bounded (two packages per source ID and side,
20 000 candidate pairs); a rename to a lower code is a downgrade and waits.

## Amendment (2026-12-12): rendering (`extrepos-render`)

Slice 3b settled what §9 left open:

- **A line** is name, language, version, `downgrade`, `18+` and link, joined by ` · ` (each a
  catalog message). A removal has no link; a rename links the new package. An empty version shows
  the code; an unchanged version and code (a re-add or rename) show one version, not `X → X`; a
  name shown as the `pkg` is cut to 100 runes like any name.
- **Order**: a rename sorts by its old name, a removal by its name, the rest by the new name.
- **Filters** (§2) are applied by the renderer, to the new package (the old one for a removal);
  `hide_nsfw` passes `safe` and `mixed`, an unknown `content` value only `safe`. `Render` reports
  nothing to post when they drop every line; a change of an unknown kind is dropped.
- **Limits** are counted in UTF-16 code units (§9); the text rule still cuts names at 100 runes.
- **The summary's name lists**: per section a bold heading line, then the names joined by `, `
  (a rename by its new name), then `and N more` on its own line when cut. Room for every later
  section's heading and `and N more` line is reserved before a section's names are added, so the
  description stays within 3500 units whatever the names.
- **`changes.md`**: each section's count line as a `##` heading, then its lines; the 1 MiB is
  bytes, `N` counts every line left out, headings included, and the cut never ends on a heading.
- **Escaping**: within a line names and versions go through `discordfmt.EscapeInline` (the
  markdown characters, not the line-start markers, so `1.4.1` stays as it is); the summary's names
  go through `discordfmt.Escape`, since the first starts a line. `changes.md` keeps the lines'
  escaping.
- **The 10-embed limit can't bind first**: four sections, and an untitled embed starts only when
  two neighbouring descriptions together pass 4096 units, so ten embeds pass 6000 units before
  they pass ten. It is checked anyway.
- **For slice 4**: `and N more` and the attachment's last line are measured at the largest
  count, which is their longest form in English only; other locales must measure the longest
  plural form.

## Amendment (2026-12-12): polling (`extrepos-poll`)

Slice 3c settled what §2, §6 and §10 left open, written into them above where they apply:

- **URLs are compared normalised and kept as typed.** `Validate` is pure and the settings package
  has no normalising hook, so the stored value is what staff typed; uniqueness and the module's
  rows (`extrepo_feeds.url`) use the normalised form.
- **URL identity** also drops the host's trailing dot and an empty `?`, and makes an empty path
  `/`, so those spellings can't list one repository twice.
- **Field errors**: a record's missing channel is `core.ErrRequiredWithout(key, setting)` (`must be
  set when Default channel is unset`; the module-level `channel` is labelled "Default channel");
  `core.ErrRequiredWhen(key, setting, value)` is `page_url` required for `link` `page`;
  `core.ErrNotPageURL(key, placeholder)` is a `page_url` that isn't an https URL with a host and no
  user info, lacks `{pkg}` or has it in the host. `page_url` also refuses invisible characters, as
  the apk rule does. With `core.ErrUnknownPlaceholder`, `core.ErrNotHTTPSURL`,
  `core.ErrForbiddenChar` and `core.ErrNotLanguage` they land in 3c; ADR 0008 slice 5a reuses
  them rather than adding its own.
- **Validators** (`ETag`, `Last-Modified`) not all printable ASCII are dropped like long ones (§5).
- **A data error** (SQLSTATE class 22) storing what a repository served is that repository's
  failure (`Not storable: SQLSTATE …`, Degraded at once), written over the row as it was read;
  the run goes on to the later repositories and the purge. Feed writes apply only while
  `body_hash` is the one read.
- **`Retry-After`** waits at least `interval` (§4, §10).
- **Outbox retention lands in 3c**, in the daily purge beside the tombstones: sent rows deleted
  after 30 days (§7), unsent ones dropped after 7 days (§10; warn with the change counts, Degraded
  for an hour). Until 3d sends, every row is dropped that way.
- **A stored diff is capped** at 2 MiB of JSON (twice the attachment, §9), changes kept in
  `Compare` order; the rest are counted by kind in the row's `omitted`. *For slice 3d*: add
  `omitted` to the section counts and to the attachment's `… N more lines not shown`; those
  counts are unfiltered.
- **Health's whole row is bounded**, not only each field: `/status` joins a module's detail and
  fields and its host counters into one 1024-rune value, so failing repositories are kept while
  the row fits beside the counters' longest line (220 runes), the last one shown ending with
  `and N more`; a recent drop (`Outbox: N unsent posts dropped`) and the OK field always show.
  A next try under 30 s shows as `due`.
- **Indexes**: `extrepo_posts (guild_id, url)` for the cascade; no GIN index on `source_ids`
  until a slice reads it.
- **`extrepo_feeds`** also stores `last_status` (the last failure's HTTP status) and `retry_after`
  (its wait came from `Retry-After`), which decide health's "Degraded at once"; `bad_entries`
  carries the index's entry count, for the 10 % share.
- **`icon` and `lib`** (ADR 0011's amendment) are parsed in 3c, since slice 2 merged without them.
- **A downgrade held while the stored body is invalid** keeps the failure; returning to the invalid
  body after another failure shows the invalid reason again.
- **A failure's kind**, for logging, is its reason up to the first colon (`HTTP 503`, `connection
  failed`, `Invalid index`).
- **Health** shows no per-channel fields until 3d sends.

## Amendment (2026-12-12): sending (`extrepos-send`)

Slice 3d settled what §7, §9 and §10 left open:

- **A run's order** is: repositories matched to the settings, the outbox sent, due repositories
  fetched, the daily purge. Matching first means a removed repository's rows are deleted before
  they could be sent (§4).
- **The 7-day cut runs at the start of every send**, not in the daily purge (3c's amendment), so
  no row is sent past 7 days. The purge keeps the tombstones and the sent rows.
- **The nonce fits up to 16 digits**: `extrepos-` is 9 characters, so §7's 25-character rule
  allows IDs up to 16 digits (corrected in §7, which read "below 16").
- **The 5 rows per run** count rows that reached Discord, failed or not. A row deleted unsent (the
  filters drop every change, or its diff doesn't decode, logged at warn) or refused before the call
  (the channel type) doesn't count; the 60 s bound them: every read and write of the loop but a
  sent call's outcome runs on the run's budget, checked before each row. Each message has 30 s
  for its rate-limit wait and its request (disgo's HTTP client caps the request itself at 20 s).
  A call cut by the run's budget or by the bot stopping leaves the row as it was, unless the row
  has already had a full call (an earlier attempt, or a failed call in this one): then it counts
  as a failed attempt with the reason `timeout`. The next run resends it with the same nonce.
- **The channel's backoff** lives on the channel's next row (`attempts`, `next_at`,
  `last_error`, and `wait_channel`, migration 00013): only that row is tried, so its wait is the
  channel's. The n-th failed attempt waits a minute × 2^(n−1), at most an hour. An ambiguous
  outcome on the row's first attempt is retried at once as part of that attempt (not for a
  timeout, which a rate-limit wait causes too), then after 30 s; its first backoff is then 2
  minutes, and the third attempt degrades health. A row whose repository now resolves to another
  channel than `wait_channel` is due at once there, its attempts starting over; until it is tried
  health names the channel that failed.
- **Invalid** is `50035` only; any other `400` waits on the channel's backoff. The minimal-form
  retry isn't stored: a minimal send that fails for another reason waits, and the next attempt
  starts from the full form again.
- **Omitted changes** (3c's amendment) also count in the summary's `and N more` lines and the
  minimal form's count lines, and force the summary form, so the attachment's last line can carry
  them. In the summary a section with omitted changes only reads as one line (`4 more updated`),
  and has no heading in `changes.md`.
- **Health**: a field per channel whose next row waits after a failed attempt (`<#id>: N pending,
  <reason> (n×), next 4m`; seconds under a minute), after the repositories and bounded with them. A channel's own problem
  (gone, the wrong type, missing access or permissions) degrades at once; other failures from the
  third attempt, as a repository's (§10 left "other Discord errors" open). The detail counts the
  waiting channels beside the failing repositories.
- **`Permissions`** is exported and returned by the module; `settings.Unavailable` keeps it, and
  `requiredPermissions` includes it (the union is unchanged: `logpost` declares the same four).

## Amendment (2026-12-13): lookup (`extrepos-lookup`)

Slice 6 implements `/ext` as ADR 0011's amendment to this ADR specifies it, and settles what that left
open. Architecture check: fits as-is (`Commander` is an existing seam; the `IssueFinder` parameter is
ADR 0011 slice 9's).

- **Stored names** (migration 00022, `-- owner: extrepos`): `extrepo_packages` gains `name_key` (the
  shown name, `extmatch.Normalize`d: the sort key), `keys` (the name and the part after a v1
  `App: ` prefix, normalised, each also with its words joined, then the `pkg` lower-cased, always
  last: what a free-text answer matches exactly; GIN-indexed) and `search` (`" <name words> | <words
  of the pkg's last segment and the source names>"`, joined forms included, at most 2 KiB, the name's
  words within 1 KiB; a trigram index over listed rows). The rest of the `pkg` is a namespace every
  package of a repository shares (`eu.kanade.tachiyomi.extension.en`), so its words would match
  every package; it is matched as a prefix of the `pkg` instead (an index on `lower(pkg)`). Written in Go by `storePackages` with each package, since Postgres can't fold text as
  `extmatch` does. Rows stored before the migration are `NULL` until the `poll` job fills them, at
  most 2000 a run; a later change to the folding rule nulls the columns in a migration and the same
  fill rewrites them.
- **Autocomplete matching**: each typed word (`extmatch`'s words, at most 20) starts a word of the
  name, the `pkg`'s last segment **or a source name**; or the typed words joined start one (`manga
  dex` finds `MangaDex`); or the `pkg` starts with the text. The amendment named name and `pkg`;
  source names are added because members know a multi-source extension by a source's name. The
  longest word of three letters or more also goes through the trigram index; shorter words scan the
  listed rows.
- **Order**: a name (or its joined form) equal to the text, then a name starting with it, then every
  word in the name, then the `pkg` starting with it, then the rest (source names, the `pkg`'s last
  segment); within each, the interaction locale's collation, then repository name, then `pkg`. Only
  name keys rank first, so `e` or `eu` lists names before the packages whose namespace starts so.
- **Choices**: `<name> · <lang> · <version> · <repository>` in at most 100 UTF-16 units (Discord's
  count, as `/issue search`): the version cut to 20 runes, the repository to 30 units, the name to the
  rest; a package without languages shows no language segment, a repository without an index name its
  URL's host and path (as posts).
- **Choice values are `id:<row id>`** (at most 22 characters), replacing ADR 0011's "the row's `id`
  in decimal": a bare number is ambiguous with a name of digits.
- **Free text**: an exact match is the name or its `App: ` part folded alike (or either with its
  words joined, typed or stored), or the `pkg` ignoring case; source names don't count (the
  amendment's "name or `pkg`"). Digits alone are free text. A choice value whose row is gone,
  unconfigured or hidden by the filters falls back to free text too (and so answers `Not found.`).
  Several matches list up to 10 (`N extensions`, `<name> · <lang> · <repository>` with the repository
  cut to 50 runes) and `and N more`.
- **Tombstones**: a removal answers only when no listed package matches; of several, the newest. The
  removed answer is an embed (repository as author line, `**<name>** <version>: removed <t:…:D>.`), so
  `show` treats it like any answer. A choice whose row was removed since answers the same.
- **Filters**: applied in SQL by the rule `Filter.pass` applies to posts (a test checks they agree); a
  hidden row answers `Not found.` by name or by `id`.
- **The embed**: `Language` and `Library` only when set; `Content` `Safe`, `Mixed`, `18+`. Ten source
  lines at §3's limits (100-rune names, 500-byte URLs) pass a field's 1024 units, so Sources are
  `name · lang · [host](url)` lines added while the field holds them, closed by `and N more`; the
  source URL rule allows parentheses and angle brackets, so they are percent-encoded in the link. The
  embed stays within 6000 − 1074 units, leaving room for ADR 0011 §10's issue field, which goes last.
- **`show`**: also requires the member's Send Messages (Send Messages in Threads in a thread;
  Administrator passes) from the interaction's permissions, as `/issue search` does. `Not found.` is
  never posted and takes no slot; a post Discord refuses gives its slot back (taken before the call,
  so two answers at once can't both pass). The limit is in memory, at most 1000 channels.
- **No repositories**: nothing offered, `Not found.`; there is no toggle, and the command stays
  registered.
- **For slice 9**: the found answer carries the whole package (sources included), so `extrepos-issues`
  builds `extmatch.Extension` from it and calls `OpenIssues` (in memory) after the read and before
  rendering, and `packageEmbed` appends the field.
- **Text** is English until the module's i18n slice; autocomplete already sorts by the interaction
  locale.
- **Measured** (`TestScaleExtLookup`, 10 repositories × 20 000 packages in keiyoushi's `pkg` shape,
  slowest of 6 runs, on a shared host): autocomplete at most about 0.6 s alone and 0.8 s with 8 at
  once (review measured 0.59–0.67 s and 0.79 s), so about 2.5× under the host's 2 s. The slowest are
  one- and two-letter text (`e`, `eu`, `ka`, `e k`), which scans the listed rows; a word of three
  letters or more takes milliseconds through the trigram index unless it is common (`exa`, about
  0.2 s). Answers stay under 0.2 s (20 000 exact matches listed in 0.13 s).
