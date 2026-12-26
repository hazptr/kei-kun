# 0010. Extension repository announcements

- Status: Accepted
- Date: 2026-12-12
- Deciders: the maintainer

The maintainer decided that removals post like any other change (F), that NSFW extensions are listed by default, and that
addresses which aren't public are refused.

## Context

A Mihon/Tachiyomi extension repository publishes an index of its extensions as one JSON file. Members want to know what is
new, updated and gone, and to look one extension up. CI publishes many extensions at once, up to the whole repository.
Webhooks need admin rights on the repository, so the index has to be polled; an unchanged one costs a `304`. Its CDN can
serve a publish some minutes late, and its nodes can briefly serve different bodies. A repository that moved to the newer
format (v2) leaves a stub of placeholder entries at the old address.

This ADR covers reading, comparing, posting and looking up. Which package owns what, the change log between the index and the
posts, and both settings groups are [ADR 0017](0017-extension-index-service.md)'s.

## Options

| Question | Chosen | Not chosen, and why |
|---|---|---|
| A. Where the repositories live | a records setting | flat keys: one repository only; a table: an API, history and form of its own for a list of at most 10 that rarely changes |
| B. What is stored | a row per package | the raw body: two parses for every diff; version and code only: can't name a removal, find a rename or answer `/ext` |
| C. What is an update | the version code changed | the version's text: a rebuild with a new code and the same name would go unannounced |
| D. Sending | an outbox | the shared log poster: a failed post is lost once the stored index has moved on |
| E. A large publish | one post, the rest behind a button | several messages; cutting the rest away; a dashboard page, which members can't open |
| F. An index that shrinks a lot | applied like any other | holding it, or asking an admin: a real change would wait |
| G. Publishes close together | the poll interval merges them; a server that wants fewer posts raises it | a quiet period: it delays every post to merge about one in twenty |

A generic feed of commits or releases was ruled out: it doesn't speak of extensions.

## Decision

### 2. Settings

- **`extensions.repositories`** holds at most 10 records and is protected (`settings.protected`): it makes the bot fetch
  URLs. Without a repository nothing is requested.
- **The natural-key rule.** A records setting may name one required record field its natural key. The group's `Validate`
  keeps it unique, compared normalised. Feature state may be keyed by it, in the feature's own tables, and goes when the key
  leaves the list; changing the key is removing one record and adding another. Records without one key no feature state. Here
  the key is the URL, and what hangs on it is a cache: losing it costs a silent seed (§8).
- A URL is compared normalised (`NormaliseURL`) and kept as typed, since `Validate` can't rewrite a value.
- **Filters** (`content`, `languages`) apply when something is shown, never to what is stored, so changing one neither floods
  a channel nor loses state. An extension for all languages, or with none, passes every language filter.
- **Posts go to text and announcement channels only.** `Validate` is pure and can't see a channel's type; the picker offers
  no other, and sending refuses one (§10).

### 3. Reading an index

The formats are in [extensions.md](../extensions.md#index-formats).

- **The body's shape decides the format**, not the URL: `[` is v1, `{` is v2, anything else is invalid. A v2 object with its
  `name` but no extensions is an empty index, since protobuf JSON leaves empty lists out. Without either it is invalid, so
  `{}` or an error object never empties a repository.
- **Limits**: 32 MiB decompressed, 20,000 entries with the bad ones, 500 sources a package. Past the first two the index is
  invalid. Sources are walked one by one, so a huge array is never decoded whole.
- **Rules**: `pkg` is `[A-Za-z0-9_.]{1,200}`, a language `[A-Za-z0-9-]{1,20}`, lower-cased. An APK or icon link is an `https`
  URL of at most 500 bytes with a host and no user info, whitespace, invisible character, parenthesis or angle bracket: it
  goes into a markdown link. A source's URL may have the last two; they are percent-encoded when shown. A link that fails is
  left out, the extension stays. Names and versions become one line without invisible characters, cut to 100 characters.
- **v1** has no icon and no library version: the icon is `icon/<pkg>.png` beside the index, the library the version without
  its last part.
- **Bad entries** are skipped and counted, they don't fail the index. One with a valid `pkg` whose code doesn't parse keeps
  its stored row: it is still listed, so it isn't a removal. A repeated `pkg` keeps its highest code. An unknown content
  warning counts as NSFW, so a new value upstream never shows as safe.

### 4. Polling

- **One job, every 30 s**, fetches the repositories that are due, one at a time, for at most 90 s a run. A fetch cut by that
  budget doesn't count against its repository.
- **Requests are conditional** (`ETag`, else `Last-Modified`); a `200` with the stored body's SHA-256 counts as a `304`. The
  validators are stored in the transaction that stores the packages, so a crash in between fetches again.
- **Failures back off**: `interval`, doubled each time, at most 1 h or `interval` when that is longer, ±10 %. `Retry-After`
  on a `429` or `503` is followed, at least `interval` and at most 6 h. The backoff is stored and survives a restart.
- **An invalid body** is a failure; its validators and hash are stored and the packages stay, so the same bad body isn't
  parsed again at every poll. What Postgres refuses to store is that repository's failure, not the run's.

### 5. Fetching

- `https` only, on every one of at most 3 redirects; no proxy, cookie or credential; 30 s for the connection, headers and
  body. The bot decompresses gzip itself, so the 32 MiB bound what a small body can grow to.
- **Only public addresses are dialled**: staff choose the URLs, and the bot runs inside a private network. The check is on
  the address dialled, on every connection, so a DNS answer that changes can't get past it (`internal/addrfilter`). For a
  repository on a private network the operator sets `EXTREPOS_ALLOW_PRIVATE_ADDRESSES`; it isn't a setting, since staff
  mustn't decide it.
- Error texts are fixed: a raw network error would show the resolver and other local addresses in health.

### 6. Storage

- **A feed row per repository** holds the validators, the body's hash, the backoff, a held body's hash (§7) and the bad
  entries.
- **A row per package.** A removed one stays as a tombstone for 365 days, so an extension that comes back shows its old
  version. `version_at` is when the bot saw a version code published, and empty for what the first index held.
- A change set's changes are stored up to 2 MiB of JSON. Later ones are only counted by kind (*omitted*).

### 7. Comparing and the outbox

- **The version code decides.** Anything else that changes in a package is stored without a post.
- **Changes** are new, updated, renamed and removed. A rename is a new and a removed package of one publish that share a
  source ID, paired one to one, most shared IDs first. A source ID that more than two packages of a side list pairs nothing,
  and at most 20,000 pairs are weighed, so the work stays linear in the sources. A publish that splits a package can pair
  wrongly.
- **An index with a lower version code waits one poll.** It is applied when the next poll finds the same body; a `304`,
  another body or a failure ends the wait. So a CDN node with an older body posts nothing, and a real rollback posts one poll
  late.
- **The outbox**: one row per change set, one message per row. A Discord outage or a missing channel delays a post, up to 7
  days.
- **Delivery is at least once.** A message carries an enforced nonce made of its row's ID, so Discord drops a repeat within a
  few minutes. When the outcome is unknown it is sent again at once and after 30 s, inside that window; past it a repeat
  posts twice. A timeout isn't repeated at once, since waiting for a rate limit ends the same way.
- **Order holds per channel**: a post that waits for its channel holds back that channel's later ones only.

### 8. The first index

A repository's first valid index is stored without a post; so is the first one after its URL changed or it was removed and
added again. Otherwise setting it up would announce every extension there is.

### 9. The post

One message, rendered when it is sent, so the repository's settings and the filters are those of that moment. It pings
nobody. [extannounce.md](../extannounce.md#the-post) has the layout.

- **One embed per kind, Updated last**: a removal and an addition that are really a rename stand together when no source ID
  pairs them. Nothing is guessed from names: a wrong "replaced by" is worse than two lines.
- **Up to 25 updates are lines**; a line takes about 150 characters, most of them the link, and 25 fill one description. More
  are names while *all* of them fit 1,000 characters, else counts per language: a part of the names would show the alphabet's
  first letters only.
- **`All 1,300 extensions updated`**, or `Nearly all` from 90 %, is judged on the whole publish before the filters, against
  what is listed less the new and the renamed. The number shown is of what passes the filters.
- **Room**: the kinds share Discord's 6,000 characters. A line too long for its share loses its link, since `page_url` may
  repeat `{pkg}` without bound.
- **A post that doesn't show everything** has a way to the rest: in a text channel the button *All changes*, else the file
  `changes.md`, at most 1 MiB. An announcement channel's posts are copied to servers that follow it: a press there reaches
  the bot as another server's and is dropped, while a file is copied along. A channel the cache doesn't know may be one.
- **The minimal form**, counts alone, is sent once when Discord refuses a post as invalid.

### 10. Failures and health

What each failure does: [extannounce.md](../extannounce.md#sending), [extensions.md](../extensions.md#polling).

- **Neither module is Down for a third party's outage**: Down fails the container's health check. A repository or channel
  that fails is Degraded: at once when it needs someone (an invalid index, a `4xx`, a channel gone, of the wrong type or
  without permission), from the third failure in a row when it may pass. Bad entries degrade from over 10 % of an index.
- **A waiting post is tried after 1 minute, doubled each time, at most 1 h**; at once when its repository's channel changes.
- **A post unsent for 7 days is dropped**, logged with its count, and health says so for an hour.
- **Of Discord's refusals only `50035` (invalid message) drops a post**, once its minimal form is refused too. After any
  other it waits. A channel the cache doesn't know is tried, and Discord's answer decides.

### 11. Permissions

View Channels, Send Messages, Embed Links and Attach Files (the file of §9), whatever the settings. The list and `/ext`
answer interactions; an answer of `/ext` posted in the channel is [ADR 0033](0033-post-here.md)'s.

### 12. The list of all changes

*All changes* answers privately with every change, 15 a page, with a menu of languages
([extannounce.md](../extannounce.md#the-list)).

- **Everyone may open it**: it shows what the index publishes through the filters of that moment, so a forged ID reveals
  nothing.
- **Its state is in the custom IDs**, so lists survive a restart. A page button on a message that isn't private is refused:
  it would rewrite what others see.
- **A sent post keeps its changes only while a button needs them**: 30 days, and only the newest 500 posts, which bounds them
  to 1 GiB at the 2 MiB of §6. After that the button says `Expired.`
- **The posts opened last stay in memory**, at most 4 and 4 MiB of JSON (decoded up to 3.5 times that), read one at a time,
  so many members pressing at once cost one read.

### 13. `/ext`

Everyone may ask. It reads the stored packages only, so it answers at once. [extensions.md](../extensions.md#ext) has the
matching and the answer.

- **Names are folded in Go** (`extmatch`) and stored with the package, since Postgres can't fold text that way.
- **Autocomplete matches words of the name, of a source's name and of the last part of the `pkg`**: members know an extension
  with several sources by a source. The rest of a `pkg` is a namespace that all packages of a repository share, so it matches
  as a prefix only and names rank first.
- **A choice's value is `id:` and the row's ID**: a bare number could be an extension's name.
- **Free text must be a whole name or `pkg`.** Source names don't count there. A removed extension answers only when no
  listed one matches. One hidden by the filters answers `Not found.`, by name or by ID.
- **The fields leave 1,074 characters free** of an embed's 6,000 for the open issues ([ADR
  0011](0011-github-issues-and-references.md) §10), which come last.
- **Recent changes** is a button on the answer, not a command: `/ext` is where the name is typed. It opens one short list
  for the member alone, without search, views or pages, and says nothing of what it leaves out; *Full history* has it all.
  [extensions.md](../extensions.md#recent-changes) has the rules.
- **The list is the version bumps**, the extension's and its theme's: what members got as an update. The commits to a folder,
  sorted out by size and title, left out bumps and showed changes that nobody got.
- **Its changes are read from GitHub when asked for**, with the shared client ([ADR 0039](0039-github-client.md)), and kept 10
  minutes in memory. An index of them would need a request for each of some 8,000 commits, a job, a table and repairs, to
  save a second.
- **The admin names the source repository** (`source`), and that is all: folders and themes follow the layout such
  repositories share. A setting for another layout comes when a repository has one.
- One or two letters have no trigram to look up and scan the listed rows: at most 0.8 s at 10 repositories of 20,000
  packages, the limits of §2 and §3, with 2 s allowed.

## Consequences

- A repository whose URL turns into a stub posts the removal of everything; an admin then changes the URL, which seeds
  silently.
- An older body from the CDN that lowers no code isn't held: it can post a removal and, a poll later, the return.
- Posts are in English. Posts in announcement channels aren't published to followers by the bot.
