# Extensions

The extension index is package `internal/extindex`, a shared service
([ADR 0010](adr/0010-extension-repository-announcements.md),
[ADR 0017](adr/0017-extension-index-service.md)). It polls Mihon/Tachiyomi extension repository
indexes, stores each repository's packages, and logs each publish's changes in the transaction that
stores the index. Features read it through its calls and never touch its tables:
[`/ext`](#ext) (`internal/extlookup`), [announcements](extannounce.md) (`internal/extannounce`),
[issue filing](filing.md#the-extension) (`internal/github/filing`) and the GitHub module's support hints ([github.md](github.md#catalog)) and [fixed replies](github.md#fixed-replies). It is registered as the module
`extensions` (a `poll` job and a health row; no commands, no Discord calls, no permissions) and
never imports a feature (depguard `extindex-no-features`).

`fetch.go` fetches an index, `index.go` parses it and `diff.go` compares it with the stored packages
(all pure but the fetch); `model.go` is the model features share (packages, changes, repositories,
the display filter); `extindex.go` is the service, its `poll` job and its health; `calls.go` the
calls features make; `choice.go` an extension as a choice in Discord; `settings.go` its settings; `catalog.go` the catalog the GitHub module matches;
`internal/search` the names `/ext` matches (pure); `queries.sql` and `queries.go` own its tables.
`extindextest` writes exact rows for consumers' tests.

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

The `poll` job runs every 30 s, one poll at a time (`Service.Poll` holds a lock, so the change log
has one sequential writer):

1. **Repositories are matched to the settings.** A repository is identified by its normalised URL
   (scheme and host lower-cased, the host's trailing dot, port 443 and an empty `?` dropped, an empty
   path made `/`). A new one is due at once; one that left the list is deleted with its packages and
   its change log rows. A changed URL is a new repository.
2. **Due repositories are fetched** in settings order, for at most 90 s of fetching per run; the
   rest wait for the next run. A fetch cut by that budget, or by the bot stopping, counts nothing
   against the repository.
3. **Once a day**, tombstones (removed packages) older than 365 days and change log rows older than
   7 days (by the database's clock) are deleted.

**While the `extensions` group is invalid** the poll does nothing: no repository is matched, so no
feed, package or change log row is deleted, and nothing is fetched. The reads go on serving every
stored repository ([Calls](#calls)). Fixed, the next poll's diff covers everything since.

A fetch sends `If-None-Match` with the stored `ETag`, else `If-Modified-Since` with the stored
`Last-Modified`. Outcomes:

| Answer | Effect |
|---|---|
| `304`, or a `200` whose body hashes (SHA-256) to the stored body | Unchanged; next check after `interval` (±10 %). For a `200` its validators are stored. |
| A new valid body, first for the repository | **Seed**: every package stored, nothing logged; `seeded_at` set from the database's clock. |
| A new valid body with a downgrade (a lower version code) | **Held** for one poll: nothing stored, the validators kept, so the next poll fetches it again; seen again, it is applied. A `304`, an equal body, another body or a failure in between clears the hold. |
| Any other new valid body | **Applied**: changed packages stored, removed ones marked, and, if anything changed, one [change log](#change-log) row, in one transaction with the validators, the hash and the bad-entry counts. |
| An invalid body | The state becomes `invalid` with that body's validators and hash; packages unchanged; a failure. A `304` or the same body again keeps the state, the failures and the backoff. |
| Connection, TLS or DNS failure, timeout, `4xx`, `5xx` | A failure. |
| What the repository served can't be stored (Postgres refuses a value: SQLSTATE class 22) | A failure (`Not storable: SQLSTATE 22021`): nothing of the fetch stored, the next try fetches it again; later repositories and the purge go on. |

**The version code decides**: a package whose code is unchanged is stored without a change, whatever
else changed. Changes are new, re-added, updated (a lower code marked as a downgrade), renamed
(paired by shared source IDs) and removed. Filters (`content`, `languages`) apply when a consumer
shows something, never to what is stored or logged.

**Failures** back off: `interval` × 2^(n−1) after the n-th in a row, capped at 1 h (or `interval`
when longer), ±10 %. A `429` or `503` with `Retry-After` waits that long instead, at least
`interval` and at most 6 h. The
count, the next try and the reason are stored, so a restart keeps the backoff. A failure is logged
at warn when it starts and when its reason changes; a recovery at info.

**Fetching** uses the module's own HTTP client: `https` only, no proxy, at most 3 redirects (all
`https`), 30 s per fetch including the body, `User-Agent: kei-kun/<version>`, gzip decompressed by
the module. An `ETag` or `Last-Modified` over 1 KiB or not all printable ASCII is not stored, so
that fetch is unconditional next time. Only public addresses are dialled, checked on every connection; private ranges are
allowed with `EXTREPOS_ALLOW_PRIVATE_ADDRESSES` ([configuration.md](configuration.md#extensions)).

## Storage

| Table | Holds |
|---|---|
| `extindex_feeds` | one row per repository: validators, body hash, state, seed (`seeded_at`, the database's clock), check and change times, next try, failures and last error, repository name, held body's hash, bad-entry counts. A write applies only while the body hash is the one read. |
| `extindex_packages` | each repository's packages (name, code, version, languages, content warning, APK and icon links, library, sources), listed or removed (`removed_at`); `version_at` is when the bot saw the code published, unset for seeded packages; `top_at` and `top_since`, when the highest code so far (`top_code`) was first listed and when the index was last known to be current before that; `first_at`, when the package itself was first listed, unset for seeded ones; `name_key`, `keys` and `search`, the names [`/ext`](#ext) matches, written with the package |
| `extindex_changes` | the [change log](#change-log): one row per changed index, its changes as JSON, `created_at` from the database's clock; deleted with its repository and after 7 days |
| `extindex_state` | per server, the highest change log ID the purge has deleted (`purged_through`) |

## Change log

Each applied index with changes writes one `extindex_changes` row, in the transaction that stores
the packages and the feed, so a rolled-back poll leaves no row. Its `diff` holds every change with
the fields a post shows; changes past 2 MiB of JSON (twice the attachment a post can carry) are not
stored, only counted by kind (`omitted`). A change is `seen` when the package was already listed with
that version code or a higher one (`extindex_packages.top_code`), as after a rollback or a removal that was
undone. `listed` is how many packages the new index lists, which
tells a consumer when a publish updated the whole repository. The poll is the only writer
(`TestChangeLogSingleWriter` pins that `insertChange` is reached only from `Poll`), so IDs commit in
order and a consumer's cursor by ID skips nothing.

A poll compares the newest index with the stored one, so everything published between two checks is
one change set, from the first old version to the last new one. A longer `interval` merges more
publishes into one, and `/ext` is then as old too.

Consumers pull: each keeps its own cursor and calls `Changes(after, limit)` (ADR 0017 §5). Rows go
with their repository and after 7 days; `Changes` also returns the highest purged ID, which tells
a consumer whose cursor is below it that it missed some (every ID up to it is gone, so the cursor
can move there). The rows are read before it, so a purge between the two reads still shows.

## Calls

What features read, each taking a `db.DBTX` where a caller may want its own transaction:

| Call | Returns |
|---|---|
| `Configured()` | the number of configured repositories; `valid` false (and 0) while the group is invalid |
| `Repository(url)` | the repository's state: **Present** (configured, stored and seeded; also its name, link settings and `seeded_at`), **Removed** (the group valid, not configured, its feed deleted by a poll) or **Unknown** (anything else: the group invalid, not seeded yet, or removed but not yet polled). Unknown never deletes anything: consumers hold their rows. |
| `Filter()` | the display filter (`content`, `languages`); safe extensions only while the group is invalid |
| `Changes(after, limit)` | the change sets after a cursor, oldest first, and the highest purged ID; each with `Since`, when the index was last known to be current before it |
| `HeadAt(t)` | the change log's head as it was at `t`: a cursor from then |
| `Listed(packages)` | which repositories list each of the packages given, with its version there, when that version was first listed (`At`) and when the index was last known to be current before that (`Since`); no `At` for one listed since the seed or below an earlier version; and since when the package itself is known to be listed (`Added`), at the earliest since the seed |
| `Interval()` | how often a repository is polled; 0 while the group is invalid |
| `Search`, `Exact`, `Row` | [`/ext`](#ext)'s reads over the configured repositories (every stored one while the group is invalid, with no links), the filter given applied in SQL |
| `Extensions()` | the [catalog](#catalog) |
| `Removed(since)` | the extensions removed after a time that no repository lists now, with the names the catalog would give them and the latest removal; read and bounded like it |

## Catalog

`Service.Extensions` is the catalog the GitHub module's support hints and `/ext` issue field match
([github.md](github.md#catalog), ADR 0011 §8). `main` passes the service to `github.New` as its
`Catalog`. `Extensions` lists the listed packages of every stored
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

## /ext

Package `internal/extlookup`, module `extlookup` (its group `extlookup` has one setting, `answers`; it uses
the `extensions` group's repositories and filters through the index's calls). `/ext <name>` looks up an
extension in the stored packages of the configured repositories, for everyone (`core.Public`, its
autocomplete too; [commands.md](commands.md)). It reads Postgres only: one bounded read
(`db.Read` under `db.Bound`) before the answer, no request to a repository or to Discord's REST API. Only its button
[*Recent changes*](#recent-changes) asks GitHub.

| Option | Kind | Meaning |
|---|---|---|
| `name` | text, autocomplete, required, at most 100 characters | an extension's name or package |

**Names.** Each package stores, with the package (`internal/search`): `name_key`, its name (the `pkg` when
it has none) as `extmatch.Normalize` folds it (format characters removed, NFKC, case-folded, Latin,
Greek and Cyrillic accents stripped, words of letters, digits and marks); `keys`, that name and, for a
v1 `App: Name`, the part after the prefix, each also with its words joined, then the `pkg`
lower-cased; `search`, the words of those names and their joined forms, then the words of the `pkg`'s
last segment (the rest is a namespace a repository's packages share) and of the source names (each
also joined) as far as 2 KiB holds. Typed text is folded the same way; NUL characters are removed.

**Autocomplete** (the host's 2 s, `extindex.Search`): the listed packages (no tombstones) of the
configured repositories that pass the display filters, `content` and `languages`, as posts do, and
in which each typed word starts a word of a name, a source name or the `pkg`'s last segment (`Café
Sc` finds `Example: Café Scans`, `cafescans` its joined form), or the typed words joined start one (`manga dex` finds
`MangaDex`), or whose `pkg` starts with the text (`eu.kanade.tachiyomi.extension.de`). Best first: a
name equal to the text, then a name starting with it, then every word in the name, then the `pkg`
starting with it, then the rest (source names, the `pkg`'s last segment); within each, by name in the
collation of the member's client language, then repository and `pkg`. So `e` lists the names starting
with `e` before the packages whose namespace does. Up to 25 choices, `<name> · <lang> · <version> ·
<repository>`, plain text in at most 100 characters (the version cut to 20, the repository to 30);
value `id:` and the row's `id`. A package listed by two repositories is offered once for
each, told apart by the repository. Nothing is offered without repositories.

**The answer.** A choice's value answers with that row while its repository is configured and the
filters pass it. Anything else is free text (digits alone included: an extension may be called `9`),
answered by the packages whose name (or the part after `App: `) folds to the same text or its words
joined, or whose `pkg` is the text ignoring case:

| Found | Answer |
|---|---|
| one listed package | its embed (below) |
| several | `N extensions`, up to 10 lines `<name> · <lang> · <repository>`, and `and N more` |
| none listed, a removed one | `<name> <version>: removed <date>.` (the newest removal) and up to 3 [site problems](github.md#site-problems) it was removed with, its repository as author line |
| none, or only packages the filters hide | `Not found.` |

The embed: the repository's name as author line; the name as title, linking to what the repository's
`link` gives (its APK, its page, or nothing); the icon as thumbnail; and the fields **Version** (with
`<t:…:R>` when the bot saw it published, not for seeded packages), **Language** (`all` for several),
**Content** (`Safe`, `Mixed`, `18+`), **Library** (when known), **Package** (the `pkg`) and **Sources**
(up to 10 lines of name, language and a link to the site shown as its host, parentheses and angle
brackets in the URL percent-encoded, then `and N more`, within one field), then **Open issues**
(below). Within Discord's limits by construction: the fields before Open issues stay within 6000 −
1074 units, the room its name (50) and value (1024) take.

**Open issues** (ADR 0011 §10): an answer showing a listed package asks the module's `IssueFinder`,
after the read, by the package's `pkg`. That is `extissues.Service`, a shared service in memory which
the GitHub module fills, empty while that is Off or has no token; it answers with the issues support hints use for the same package ([github.md](github.md#catalog)), so a
package two repositories list shows the same issues from either. The field is the count on its first
line, then up to 3 lines `[owner/name#123](url) <title>`, newest updated first: the title from GitHub
cut to 100 runes, on one line, `@everyone`, `@here` and every `://` broken and Discord's markdown
escaped (`discordfmt.Inline`), so it neither pings, links nor formats; the link only to the issue on
`https://github.com/` (`discordfmt.SafeLink`). Each line gets an even share of the field's 1024 units:
a title is cut to it, a link that doesn't fit is left out (the reference stays), a reference that
doesn't fit ends the list. The field is left out when the module isn't built, when it has nothing to
search (`ok` false: no token, no map yet, no indexed `match` repository, or a package past the
catalog's cut), and when the call fails (logged at warn; the answer goes out without it). A rejected
token doesn't remove it: the module keeps serving its map (github.md, Token). Removed packages, lists
and `Not found.` don't ask.

**Recent changes** is a button on an answer about one extension, listed or removed ([below](#recent-changes)).

**Private by default**, with [*Post here*](commands.md#post-here) on an answer that shows an extension or a list. `answers` `public`
posts it at once. Answers ping nobody and are in English until the module's i18n slice. Posted answers need View Channels,
Send Messages, Send Messages in Threads, Embed Links and Attach Files.

**Speed**, measured (`TestScaleExtLookup`, 10 repositories × 20 000 packages, with and without
filters, slowest of 6, on a shared host): autocomplete at most about 0.6 s alone and 0.8 s with 8 at
once, against the host's 2 s, so about 2.5× headroom. The slow ones are one- and two-letter text (`e`,
`eu`, `ka`), which scans the listed rows and, for `e` or `eu`, matches every package's namespace; a
word of three letters or more goes through the trigram index on `search` in milliseconds, unless
it is common. Answers stay under 0.2 s (20 000 exact matches listed in 0.13 s). With the open issues field
(`TestScaleExtIssues`: the same 200 000 packages, a map of 20 000 extensions holding 100 000 open
issues, 50 000 of them under one extension, titles of 256 runes), an answer takes at most about 1.4 ms
alone and 10 ms with 8 at once, against the host's 2 s; every field within 1024 units. The finder
there is an in-memory fake, so these numbers are the read and the rendering; the real `OpenIssues`
adds at most 30 µs ([github.md](github.md#catalog)), and its readers take no lock
(`TestOpenIssuesDuringRebuild`).

## Recent changes

`history.go` and `changes.go` of `internal/extlookup`. The button *Recent changes* is on `/ext`'s answer about one
extension when its repository has a `source` and the bot has a [GitHub token](setup.md#github-token). The [GitHub
module](github.md) may be Off. On a posted answer anyone may press it. Only who pressed sees the list.

**The list** has the extension's name, `Version <version>, out <time>` (without the time when the bot didn't see it published;
`Removed <time>.` for a removed one), then a line for each change, newest first: its title, linked to its pull request or
else its commit, and when it was made. The first 6; *More* shows up to 15 in the same message. *Full history* opens the
folder's commits on GitHub. The buttons carry the row's `id` (`/extlookup/changes/<id>`, `…/more`), so they work after a
restart.

**Which changes.** Those that changed the version code, nothing else: each gave members an update. They are read from the history of
the extension's build file, `build.gradle.kts` or `build.gradle` in `src/<language>/<name>` (the last two parts of its package), and
of its theme's in `lib-multisrc/<theme>`: a theme's bump updates its extensions too.

- **The version code** is the number of `versionCode`, `baseVersionCode`, `extVersionCode` or `overrideVersionCode`. A commit is
  in the list when the number after it isn't the one after the next older commit that has one, so a revert is, and a clean-up of the
  whole repository only when it bumped the extension.
- **The file's first commit** is in the list: the extension was added. When GitHub has more than the newest 100 commits, the oldest
  one read isn't, as nothing says what came before.
- **The theme** is the one the build file names, `theme = "x"` or `themePkg = 'x'`. Its bumps count since the extension got it. A
  theme that can't be read is left out, and asked for again at the next press.
- A build file without such a number gives `No changes found.`
- **A listed extension without a build file there** was renamed with its site. It is looked for once more, in
  `src/<language>/<its name, folded and joined>`, and counts only if the build file there sets the package's last two parts as
  `pkgName`. Otherwise the answer is `No changes found.`: the old folder's list ends at the move and would look current.
- **A removed one** has the commit that removed it first, then its bumps, which GitHub keeps, without its theme's.
- **A title** is shown without the pull request's number that ends it and without the name in front (`Name:`, `Name (EN):`,
  `Name [EN]:`, `Name - ` or `[Name]`, compared folded and joined). The name stays when no word is left, as in `Name: 1.6`,
  which would read as a version. Its first letter is in upper case, and it is cut to 80 characters.

**When it can't answer**, it says so, with *Full history* where that leads somewhere:

| Answer | When |
|---|---|
| `Try again in a minute.` | an error, a timeout, the bot's limit, or GitHub asks to wait at most 2 minutes |
| `Not available right now.` | GitHub asks to wait longer, the token is rejected, or `source` is empty by now, missing, private or refused to the token |
| `No changes found.` | nothing to show, or no such folder |
| `Not found.` | the filters hide the extension, or the index no longer has it |

When *More* can't, the list stays and the sentence comes as a message of its own.

**Cost.** One GraphQL query a folder (`githubapi.Client.History`: the newest 100 commits to each spelling of the build file, with the file
after each; 1 point, at most 2 MiB): 1 for an extension, 2 with a theme,
3 for a renamed one. GitHub takes about a second for each, up to 5 for a folder nobody asked for lately. A query has 10 s, an answer 15.
What can be shown is kept in memory for 10 minutes, for at most 200 folders. Members who ask for the same folder at once
share one query and its outcome. The bot sends at most 30 queries a minute, whoever asks; one that never left the client's queue doesn't count.
Failures are one warning a minute in the log. Nothing is stored.

**Text from strangers.** Titles go through `discordfmt.Plain`, `Defuse` and `EscapeInline`, so they neither ping, link nor end their
own link. The bot builds every link itself from the repository's name, a number or a hash, all checked. A private
repository is refused even when the token can read it.

## Settings

The `extensions` group, *Extension list* on the dashboard, is in [configuration.md](configuration.md#extensions). Its filters apply to
`/ext` and to posts; hints ignore them. A change applies on the next run.

## Health

A repository's outage is never Down, so it doesn't fail the bot's health check; only invalid
settings are.

- Invalid settings: **Down**, a problem per setting, leading to it; the stored data is still served.
- *Repositories* and *Extensions*, and *Bad entries* when there are any.
- Each failing or invalid repository, in settings order, is a group named by the index's name (else
  the URL's host and path): the *Error*, *Failures in a row* and *Next try*; one with bad entries
  over 10 % of its index, *Bad entries* of all. At most 10, then `and N more`.
- **Degraded**, a problem per repository leading to `repositories`, for an invalid index, a `4xx`, a
  `Retry-After` wait, a value that couldn't be stored, three failures in a row or bad entries over
  10 %.

`extlookup` reports what keeps [recent changes](#recent-changes) from being read, when a repository has a `source`: **Degraded** with `No GitHub
token`, `GitHub token rejected` or, for each one that was missing or private when read last, `Source not found`, or whose
owner refused the token, `Token refused`. Each leads to `repositories`.

## Permissions

None for the index, which makes no Discord call. `/ext` needs those of a posted answer ([`/ext`](#ext)).
