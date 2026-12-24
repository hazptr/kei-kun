# 0017. The extension index as a shared service

- Status: Accepted (2026-12-13)
- Date: 2026-12-13
- Deciders: the maintainer

## Context

**What happened** (the maintainer, 2026-12-13): support hints silently did nothing on the live bot.
The `extrepos` settings had no repository, so the catalog hints read was empty. `extrepos` is the
new-extension announcer (ADR 0010), but its repositories, its polling and its `extrepo_packages`
table are also the catalog `github` reads for hints and the `/ext` lookup (ADR 0011 §8, §10), and
each repository requires an announcement channel. The maintainer called it "pretty unintuitive" and
"cross-module pollination".

**How the coupling looks in the code** (`b4436de`):

- `cmd/kei-kun/main.go` `repoModules`: `github.New(…, extrepos.NewCatalog(pool, guild), …)`. That is a
  reader over `extrepos`' tables, built without the module, handed to `github` as its `Catalog`.
  Then `extrepos.New(…, issues, …)` takes the `github` module as `/ext`'s `IssueFinder`. Neither
  package imports the other, so depguard's `features-independent` passes. But each feature reads the
  other's state, and a setting in one (`extrepos.repositories`) decides whether the other works.
- `extrepos.Settings.Validate` refuses a repository without a channel (its own, or the module's
  `channel`). So nobody can configure the catalog without configuring announcements.
- `extrepos`' one `poll` job matches the repositories to the settings, sends the outbox, fetches,
  fills the search columns and purges (ADR 0010, 3d amendment: "A run's order"). The outbox row is
  written in the same transaction as the packages (ADR 0010 §7). That is where the "no missed post"
  guarantee comes from.
- `/ext` (`lookup.go`, `answer.go`, `search.go`) lives in `extrepos`. It uses the `content` and
  `languages` filters and each repository's `link` and `page_url`. Posts use the same four.
- `github` health already says `Hints: no extensions` (ADR 0011 §11). The line shows only on
  `/status` and the overview, and points nowhere. The GitHub settings page shows nothing.

**What exists to build on:**

- **Shared services** (ADR 0003 §1, §4): `cases` and `people` are built in `main` and used by
  several features. They take a `db.DBTX` per call and never begin a transaction themselves; the
  caller decides. `logpost` is a shared package that is also registered as a module, for its
  `Worker` and `Reporter`. So a shared service with a job and a health row has a precedent.
- **Table ownership** (ADR 0003 §4): each migration names one owner; `TestTableOwners` derives
  owners from `CREATE TABLE` and fails when a package or another owner's migration names the table.
  `REFERENCES` is exempt.
- **Settings shape changes are goose migrations owned by `settings`**, and they rewrite the latest
  audit row too (ADR 0004 §3 and its `d0-store` amendment). The registry only reads registered
  groups, so a row of a group nobody registers is left alone. No migration has moved settings
  between groups yet.
- **Migrations**: main's latest is `00024` (tags, ADR 0016). `00025`–`00028` are reserved for
  levels.

Out of scope: any change to how an index is read, diffed, rendered or sent (ADR 0010 stands).
Also out of scope: GitHub's own index, apart from the catalog seam.

## Options

**A. Where the extension list lives.**

1. *A new feature module `extensions`* owns the repositories, polling, the package list and `/ext`,
   and publishes changes that an announcing feature consumes. The package moves cleanly. But
   the announcer and `github` would still depend on another feature: through a consumer interface
   over its tables, or a change feed it pushes. That is the coupling this ADR removes, one level
   down. The announcer also needs the package model and filters, which would then need a third
   package anyway.
2. *A shared, non-feature service* (`internal/extindex`, on the model of `cases` and `people`). It
   owns the repositories setting, polling, the package list and change detection, as tables and
   one settings group. Announcements, `/ext` and GitHub hints are independent features on top of
   it, and none reads another's state. It costs a third package and an exported service API. Most
   of the code moves as is: the index, fetch, diff, poll, storage, catalog and search queries go
   to `extindex`; rendering and sending go to `extannounce`; the `/ext` command and its answer go
   to `extlookup`.
3. *Keep `extrepos`, make the channel optional, and cross-link the settings pages.* This is the
   smallest diff, and it fixes the symptom (hints without a channel). But the catalog stays in the
   announcer's group and under its name, `github` still reads a feature's tables, and the next
   consumer joins the same knot.

**B. How announcements get the changes.**

1. *An in-process event through core* after the index commits. A crash or a stop between the commit
   and the event loses the post, and a consumer that is down misses everything. This breaks ADR
   0010's guarantee.
2. *The service writes the consumer's outbox row inside its own transaction* (a sink interface).
   This keeps today's atomicity exactly. But the service would call into a feature and depend on
   whether the feature exists, which is the push dependency 2's rule forbids.
3. *A change log owned by the service, pulled by each consumer with its own cursor.* The service
   writes one log row per changed index in the index's transaction, as it writes the outbox row
   today. A consumer moves log rows into its own tables and advances its cursor in one transaction
   of its own. Nothing is lost or doubled between the two. The service knows no consumer.
4. *Consumers diff the stored packages themselves.* Each consumer keeps a copy of every package
   to diff against, and renames and the downgrade hold get reimplemented. Ruled out.

**C. Table names.**

1. *Rename to the new owners* (`extindex_feeds`, `extindex_packages`, `extannounce_posts`). In
   Postgres a rename only touches the catalog: no rewrite, nothing re-polled. The owner test has to
   learn a takeover line.
2. *Keep `extrepo_*` and only move the owner.* There is no rename, but the owner test still has to
   learn a takeover, and the names would keep pointing at a package that no longer exists.

**D. The old settings history.**

1. *Delete it*: the history of who changed the repositories is lost.
2. *Leave it under `extrepos`, unread*: an admin can't see it.
3. *Project it into both new groups* (each old version in the new shape, versions with no change
   in that group dropped), and keep the old rows untouched as the rollback copy.

**Do nothing:** every new consumer of the extension list inherits the announcer's settings, and
hints keep failing silently whenever announcements aren't set up.

## Decision

A2, B3, C1, D3. The maintainer chose A2 (2026-12-13): features depend only on core and shared
services, never on each other, data included. That rule is stated generally in §1 and recorded as
an amendment to ADR 0003. The details below are what the code is checked against. The product
questions were decided with their defaults on 2026-12-13 (§10).

### 1. The dependency rule (amendment to ADR 0003 §4)

Recorded here, applied to ADR 0003 as an amendment in slice 1:

> **Features depend only on core, the infrastructure (`host`, `settings`, `db`, `logpost`, …) and
> shared services, never on each other, data included.** A feature doesn't import another (depguard
> `features-independent`, unchanged). It doesn't take another feature as a dependency through a
> consumer interface that `main` satisfies with that feature's module or one of its readers. It
> doesn't read another feature's tables, outbox, settings or in-memory state. Data that two features
> need belongs to a shared service: a non-feature package that owns its tables (and its settings
> group, if it has one) and exports typed calls. Features declare consumer interfaces over those
> calls (code standard). A shared service never imports a feature and never calls one. When
> consumers need to learn about changes, they pull: the service keeps a log and each consumer keeps
> its own cursor. Infrastructure that shows every module (`status`, `healthcheck`, the dashboard's
> overview) reads module health through the host, and that is not a dependency on a feature.
> Review enforces the wiring part. `development.md`'s architecture check gains the question "does
> this module read anything another feature owns?".
>
> **Known exceptions, tracked** (ADR 0017's audit, rows 2–4), each removed by its follow-up:
> `extlookup`'s `/ext` takes `github`'s in-memory issue map as its `IssueFinder` (follow-up: a
> `ghindex` shared service, its own ADR); the dashboard's member search reads the names `modlog`
> records (follow-up: the names move into `people`); the dashboard's overview reads
> `cmdsync.Module.State()` (follow-up: `cmdsync` reclassified as infrastructure). No new exception
> is added without a row here.

**Audit of `main` (`b4436de`) against the rule.** These are listed with a recommended fix. Only the
first is fixed here.

| # | Dependency | Kind | Recommended fix |
|---|---|---|---|
| 1 | `github` reads `extrepos.NewCatalog` (`extrepos`' tables) | feature reads a feature's data | **This ADR**: the catalog comes from `extindex`. |
| 2 | `extrepos`' `/ext` takes the `github` module as its `IssueFinder` (`OpenIssues`, github's in-memory issue map) | feature calls a feature | A follow-up ADR. GitHub's issue index (`github_repos`, `github_items`, the sync job, the catalog map) becomes a shared service, say `ghindex`. References, hints, `/issue search` and `/ext`'s issue field become features on top of it. Until then `extlookup` keeps the optional `IssueFinder` from `main`, a known exception. |
| 3 | The dashboard's member search takes `modlog.NewDeparted` (names `modlog` records in its own tables) | infrastructure reads a feature's data | The recorded member names move into `people` (a shared service that owns the names table, with `modlog` writing through it). The search then doesn't depend on `modlog`'s storage. Low priority: it works today while `modlog` is down. |
| 4 | The dashboard's overview reads `cmdsync.Module.State()` (`commandsView`) | infrastructure reads a feature's state | Reclassify `cmdsync` as infrastructure, beside `permissions`. It registers every module's commands and owns no feature behaviour. It leaves `features-independent` and is denied to feature packages instead. Alternatively the overview reads the same state from its health row. |
| — | `mod`, `antispam`, `modlog` use `cases`; the dashboard and sections use `people`; `github` reads `core.Shared`; `status`, `healthcheck` and `permissions` read the host | compliant | — |
| — | `tags` (ADR 0016, merged after the audit): imports only core, infrastructure and `people`; `main` hands it settings, the pool and REST, no other feature | compliant (checked 2026-12-13) | — |

### 2. Packages and modules

| Package | Kind | Module name, settings group | Owns |
|---|---|---|---|
| `internal/extindex` | **shared service**, also registered as a module (as `logpost` is) | `extensions`, group `extensions` (title "Extensions") | the repositories setting, the filters, polling, fetching, the package list and tombstones, the search columns, the change log, the catalog; tables `extindex_feeds`, `extindex_packages`, `extindex_changes`, `extindex_state` |
| `internal/extannounce` | feature | `extannounce`, group `extannounce` (title "Extension announcements") | the cursor, the outbox, rendering and sending posts, routes; tables `extannounce_posts`, `extannounce_cursor` |
| `internal/extlookup` | feature | `extlookup`; no settings group until [ADR 0033](0033-post-here.md) | `/ext`: the command, autocomplete, answers; no tables |
| `internal/github` | feature (unchanged) | `github` | its `Catalog` now from `extindex` |

- **`extindex`** is a `Worker` (job `poll`), a `Reporter` and nothing else: no Discord calls, no
  permissions, no commands. It imports `core`, `settings`, `db`, `discordfmt`, `httpbody`,
  `addrfilter`, `extmatch` and `x/text`, and no feature. It gets `extindex-no-features` (it is
  denied every feature package, like any shared package) and doesn't join `features-independent`'s
  deny list as a feature. The files move from `extrepos`: `index.go`, `diff.go`, `fetch.go`,
  `search.go`, `catalog.go`, `settings.go` (without `channel`), the poll part of `extrepos.go`, and
  `queries.sql` (without the outbox).
- **The pure model is exported from `extindex`** so features can use it: `Package`, `Source`,
  `Content`, `Change`, `ChangeKind`, `Repo` (name, URL, `Link`, `PageURL`), `RepoState`, `LinkMode`,
  `Filter` and `ContentFilter` with `Filter.Pass`, `ParseLanguages`, `NormaliseURL`, `PackageLink`,
  `ShownName`, `ShownLang`. Text that goes to Discord stays in the features. `extlookup` gets its own
  copies of the author line and the version text that `answer.go` borrows from the post renderer
  today (about 40 lines), so the two renderers don't share an i18n namespace.
- **`extannounce`** takes `render.go` and `send.go` with their tests, the outbox queries and the
  channel lookup. It declares `Permissions` (View Channels, Send Messages, Embed Links, Attach Files,
  as `extrepos` does now).
- **`extlookup`** takes `lookup.go`'s command, autocomplete and limit and `answer.go`. The SQL it ran
  (`SearchPackages`, `ExactPackages`, the row by `id`) becomes `extindex` calls, since `extindex`
  owns the table. It declares no permissions: interaction responses need none, pinned in a test. Its
  `IssueFinder` stays as today (audit row 2).
- **`extrepos` is removed.** depguard's `features-independent` swaps it for `extannounce` and
  `extlookup`. `requiredPermissions` takes `extannounce.Permissions`; the union doesn't change.
- **`main`** builds `extindex.New(src, pool, guild, fetcher, now, log)` among the services, registers
  it as a module, and passes it to `github` (as `Catalog`), `extannounce` and `extlookup`, each
  behind the consumer interface that feature declares.

### 3. The service's calls

Consumers see only these calls, never the tables. Every read takes a `db.DBTX` where a caller might
want it inside its own transaction, as `cases` does.

```go
package extindex

// Configured is the number of repositories in the current settings. valid is false (and n 0)
// while the group is invalid.
func (s *Service) Configured() (n int, valid bool)
// Repository is a repository's state by normalised URL. When state is Present it also returns the
// repository (name: v2's, else ""; link settings) and its feed's seeded_at.
func (s *Service) Repository(ctx context.Context, q db.DBTX, url string) (r Repo, seededAt time.Time, state RepoState, err error)
// Filter is the display filter of the current settings (content, languages).
func (s *Service) Filter() Filter
// Extensions is the catalog (ADR 0011 §8 as amended: bounded while read, filters not applied).
func (s *Service) Extensions(ctx context.Context) (exts []extmatch.Extension, cut bool, err error)
// Search, Exact and Row are /ext's reads (ADR 0010's lookup amendment), over the configured
// repositories, the filter given applied in SQL.
func (s *Service) Search(ctx context.Context, q db.DBTX, in SearchQuery) ([]Found, error)
func (s *Service) Exact(ctx context.Context, q db.DBTX, in ExactQuery) ([]Found, error)
func (s *Service) Row(ctx context.Context, q db.DBTX, id int64, f Filter) (Found, bool, error)
// Changes are the change log's rows after id, oldest first, at most limit; expired is true when
// rows after id were purged unread (a consumer that was away longer than the retention).
func (s *Service) Changes(ctx context.Context, q db.DBTX, after int64, limit int) (cs []ChangeSet, expired bool, err error)

type RepoState int

const (
	Unknown RepoState = iota // can't tell yet: hold the rows
	Present                  // configured, its feed stored and seeded
	Removed                  // not configured, and a poll has deleted its feed
)

type ChangeSet struct {
	ID      int64
	URL     string             // normalised
	At      time.Time          // the database's clock (§5)
	Changes []Change           // Compare order, capped at 2 MiB of JSON as today
	Omitted map[ChangeKind]int // past the cap, by kind
}
```

- **`Repository`'s three states.** *Present*: the URL is configured and its feed is stored and
  seeded. *Removed*: the group is valid, the URL isn't configured, and no feed is stored for it (a
  poll saw the removal). *Unknown*: everything else. That is the group being invalid (every URL is
  Unknown then), a configured URL whose feed isn't stored or seeded yet, and an unconfigured URL
  whose feed a poll hasn't deleted yet. Unknown never deletes anything: a consumer holds its rows.
- **`github.Catalog`** gains `Configured() (int, bool)`, so hints can tell invalid settings, "no
  repositories" and "no extensions yet" apart (§7).
- **The settings group is invalid** (the stored document fails `Validate`). `extindex`'s row is
  Down with the problems (`settings.Unavailable`'s detail). The poll **skips `syncFeeds` entirely**
  and fetches nothing, so `DeleteFeedsExcept([])` never runs and no feed, package or log row is
  deleted (the cascade can't fire). `Configured` is `(0, false)` and `Repository` is Unknown for
  every URL, so no outbox row is deleted either. `Extensions`, `Search`, `Exact` and `Row` serve
  every stored feed, so hints and `/ext` keep their last data. `Changes` serves the log. This is the
  one difference from `settings.Unavailable` for a feature: other packages hold the service, so
  `main` always builds it.

### 4. Settings

**`extensions`** (owned by `extindex`), the same keys and rules as ADR 0010 §2, without the
announcement keys:

| Key | Kind | Default | Section |
|---|---|---|---|
| `repositories` | records, at most 10: `url` (natural key), `link`, `page_url`; admin only | none | Repositories |
| `content` | enum `all`, `hide_nsfw`, `safe_only` | `all` | Filters |
| `languages` | string, optional, at most 500 characters | `""` | Filters |
| `interval` | duration, 1m to 1d | `5m` | Polling |

- The record loses `channel`, and `Validate` loses `ErrRequiredWithout`. Nothing in this group
  depends on announcements any more.
- `link` and `page_url` stay on the repository record. They describe the repository (where a
  package's page is), and both `/ext`'s title link and the posts' line links read them. Moving them
  to Extension announcements would make `/ext` read the announcer's settings (decision 1, §10).
- The filters apply to `/ext` and to posts, as today. Hints ignore them, as today.
- Help on `repositories`: "Extension index URLs (index.min.json or index.json). Used by /ext,
  support hints and announcements."

**`extannounce`** (owned by `extannounce`, title "Extension announcements"):

| Key | Kind | Default | Section |
|---|---|---|---|
| `enabled` | bool | `false` | Posts |
| `channel` | channel, optional; text or announcement | unset | Posts |
| `routes` | records, at most 10: `url` (natural key, compared with `extindex.NormaliseURL`), `channel` (text or announcement) | none | Routes |

- `Validate`: `enabled` needs `channel` set or at least one route
  (`core.ErrRequiredWhen("channel", "enabled", "true")`, naming `channel`). Route URLs are unique
  and valid https URLs. Their channels are required (a route without a channel is meaningless).
  `Validate` is pure, so it can't check that a route's URL is a configured repository. A route for a
  URL that isn't one is ignored and listed in health (`Route not used: <url>`, not Degraded). The
  form's help says so.
- A repository with no route uses `channel`. If `channel` is unset too, its rows wait (§5) and
  health is Degraded (`<repository>: no channel`).
- Defaults are off, so a fresh install posts nothing until an admin picks a channel and turns it on.

**Dashboard** (ADR 0013's settings section; generic forms, no new section):

- **Settings → Extensions**: Repositories (records: URL, link, page URL with `ShownWhen`
  `link=page`), Filters (content, languages), Polling (interval).
- **Settings → Extension announcements**: Posts (on/off, default channel), Routes (repository URL,
  channel).
- Navigation order follows registration: `shared`, `antispam`, `modlog`, `extensions`,
  `extannounce`, `github`, `tags`, `levels` (when levels lands).
- The module health banner on each page comes in slice 2 (§7).

### 5. How announcements consume changes

**The change log** (`extindex_changes`). When a changed index is applied, `extindex` writes one row
in that transaction: the row `insertPost` writes today, without the delivery columns. Seeds write
none (ADR 0010 §8). There is at most one row per repository per poll.

**One clock.** The log row's `created_at` and the feed's `seeded_at` are both written by SQL as
`now()`, the database's clock (the transaction's start), not passed in from the process as today.
The outbox row copies the change's `created_at`. The poll is the one sequential writer, so a change
committed before a re-add's seed always has the earlier timestamp. Rows the old binary wrote carry
its process clock; the bot and the database share a host, and a re-add is at least one poll after
the removal, so the skew can't reorder them.

**The handoff** (the `extannounce` job `send`, `core.Every("send", 30s, …)`). Each run:

1. **Handoff**, in one `extannounce` transaction: read the cursor (no row: 0), call
   `Changes(tx, cursor, 5)`, then:
   - while `enabled`, insert one `extannounce_posts` row per change set (`id` from its own
     identity, `change_id`, `url`, `diff` with `omitted`, `created_at` = the change's, `next_at`
     now);
   - while off, insert nothing.

   Either way the cursor moves to the last ID read. Repeat until `Changes` returns fewer than 5 or
   the 60 s budget is spent. The cursor and the outbox commit together, so a crash leaves both as
   they were, and the next run reads the same rows again.
2. **Send**: ADR 0010's send unchanged (5 messages and 60 s per run, per-channel order and backoff,
   nonces, the minimal-form retry, the 7-day cut). The channel comes from the current
   `extannounce` settings (route, else `channel`). The `Repo` (name, link, page URL) and `Filter`
   come from `extindex.Repository` and `extindex.Filter` at send, as ADR 0010 §9 renders "at send".
   By the row's `Repository` state:
   - *Present*: a row with `created_at < seeded_at` belongs to an earlier feed of the same URL
     (removed and re-added) and is deleted unsent (logged at info: `repository re-added`). Others
     are sent. This holds for migrated rows and new ones alike.
   - *Removed*: deleted unsent (logged at info: `repository removed`).
   - *Unknown*: held, like a row without a channel. Only ADR 0010's 7-day cut ever drops it.
3. **Purge** once a day: sent rows after 30 days, as today.

**Why a cursor by ID can't skip a row.** IDs are taken at insert, not at commit, so with concurrent
writers a lower ID could commit after a higher one that a consumer has already passed. There is one
writer: `extindex`'s `poll` job is sequential, and one process writes (ADR 0004 §8). So log IDs
commit in order. A test pins it. If writers ever become concurrent, this decision has to be revisited
(Risks).

**Retention.** `extindex` deletes log rows older than 7 days in its daily purge (ADR 0010's 7-day
cut for unsent posts). It records the highest ID it deleted per guild in `extindex_state`. `Changes`
reports `expired` when the consumer's cursor is below that ID. `extannounce` then logs at warn and
is Degraded for an hour (`Changes expired before they were announced`), as with today's dropped rows.

**Hard cases**, each pinned by a `testdb` test in slice 1:

| Case | Behaviour | Same as today? |
|---|---|---|
| Restart or crash mid-poll | The index transaction is atomic: packages, feed and log row commit together or not at all. The next run refetches (validators not stored). | Yes |
| Restart mid-handoff | The handoff transaction is atomic: cursor and outbox rows commit together. Nothing is doubled or skipped. | New step, no new failure |
| Restart mid-send | ADR 0010 §7: same nonce, at least once. | Yes |
| Database outage | Both jobs return the error and the host backs them off. Nothing advances. On recovery the poll refetches, the handoff resumes from its cursor, and sends resume from the outbox. | Yes |
| `extannounce` invalid or not built | The log fills (at most one row per repository per poll). On recovery the backlog within 7 days is handed off and posted in order. Older rows expire, with a warning. | Today an invalid `extrepos` stops polling, and the first poll afterwards posts one combined diff. Now the posts are per publish, as they would have been. |
| `extensions` invalid | The poll skips `syncFeeds` and fetches nothing: no feed, package or log row is deleted. Every repository is Unknown, so no outbox row is deleted; waiting rows are held (the 7-day cut still applies). When it is fixed, the next diff covers everything since. Test: "invalid: no outbox row deleted, no feed deleted". | Yes (today the whole module stops, the cut included) |
| First poll of a new repository | A seed: no log row, no post. | Yes |
| Repository removed | The next poll deletes its feed, packages and log rows (cascade). Until then it is Unknown and its outbox rows wait; after, it is Removed and they are deleted at send. | Yes, at send instead of at the next poll |
| Removed and re-added within one poll interval | No poll saw the removal, so the feed, its `seeded_at` and its rows stay, and the old rows post, as today. | Yes |
| Removed, polled, re-added | A poll deleted the feed, so the re-add is a new feed, seeded silently. Its rows wait (Unknown) until the seed, then every row with `created_at < seeded_at` is deleted, not posted for the new feed. | Yes |
| Announcements off, then on | While off the handoff advances the cursor and posts nothing. Turned on, only changes from then on are posted, with no backlog flood. | New setting |
| Upgrade | The log is empty when created, and there is no cursor, which counts as 0. Every change logged after the upgrade is handed off. Unsent `extrepo_posts` rows become `extannounce_posts` rows and are sent as before, checked by `seeded_at` like any row. | Nothing lost or reposted |

**Latency.** A change logged by a poll is handed off and sent by the next `send` run, at most about
30 s later (two jobs on 30 s timers). Today the change is sent on the next run, also about 30 s.

### 6. Data

**Owners after the split:**

| Table (today) | Table (after) | Owner |
|---|---|---|
| `extrepo_feeds` | `extindex_feeds` | `extindex` |
| `extrepo_packages` | `extindex_packages` | `extindex` |
| (new) | `extindex_changes`: `id` identity, `guild_id`, `url`, `created_at DEFAULT now()`, `diff JSONB`; `FOREIGN KEY (guild_id, url) REFERENCES extindex_feeds ON DELETE CASCADE`; index `(guild_id, id)` | `extindex` |
| (new) | `extindex_state`: `guild_id` primary key, `purged_through BIGINT` | `extindex` |
| `extrepo_posts` | `extannounce_posts` (+ `change_id BIGINT`, null for migrated rows; the foreign key to the feeds dropped) | `extannounce` |
| (new) | `extannounce_cursor`: `guild_id` primary key, `last_change BIGINT NOT NULL` | `extannounce` |

- **Renamed, not recreated**: `ALTER TABLE … RENAME` and `ALTER INDEX … RENAME` change only the
  catalog, with a brief lock and no rewrite. Validators, `seeded_at`, `next_at`, backoff, packages,
  tombstones, search columns and identity values all stay, so nothing is re-polled, reseeded or
  re-announced. Indexes are renamed to the new prefixes, and the nonce stays `extrepos-<id>` (§9).
- **The identity sequences keep their old names** (`extrepo_packages_id_seq`,
  `extrepo_posts_id_seq`): Postgres doesn't rename a table's sequences with it. Nothing refers to
  them by name, so this is harmless and they are left alone.
- **`extannounce_posts` drops its foreign key to the feeds**: `extannounce` must not depend on
  `extindex`'s schema, only on its calls. Removal is handled at send (§5).
- No column is added to `extindex_feeds`: `seeded_at` already tells two feeds of one URL apart.

**Migrations**: three files, since each has one owner and `settings` owns the documents. Main's
latest is `00024` (tags) and levels hold `00025`–`00028`, so these take **`00029`, `00030` and
`00031`** (decision 4, §10).

- **`00029_extindex.sql`** (`-- owner: extindex`, `-- takes: extrepo_feeds extrepo_packages`):
  renames both tables and their indexes, creates `extindex_changes` and `extindex_state`. Down
  reverses it.
- **`00030_extannounce.sql`** (`-- owner: extannounce`, `-- takes: extrepo_posts`): renames the
  outbox and its indexes, adds `change_id`, drops the foreign key
  (`DROP CONSTRAINT IF EXISTS extrepo_posts_guild_id_url_fkey`), creates `extannounce_cursor`.
  Down drops the cursor and `change_id`, renames back, and re-adds the foreign key
  (`ON DELETE CASCADE`) as **`NOT VALID`, deleting nothing**. Rows whose feed went while the new
  binary ran stay. The old binary copes: its send leaves out a row whose repository isn't
  configured (`send.go`, `channelHeads`), so the row waits, and its 7-day cut drops it
  (`send.go`, `dropExpired`).
- **`00031_settings_extensions.sql`** (`-- owner: settings`): moves the documents (settings
  migration below).
- **The owner test learns `-- takes: <table>...`**: a migration may take tables another owner
  created. It names them in its body, and from that file on they and the names it renames them to
  (`ALTER TABLE x RENAME TO y`, read in file order) belong to it. A takeover of a table that doesn't
  exist yet, or a rename the test can't follow, fails the test. `TestTableOwners`' sanity list gains
  `extindex` and `extannounce`.
- **Idempotent**: goose runs each file once under its lock. Each statement is also written to be
  harmless on re-run (`IF EXISTS`, `IF NOT EXISTS`, the settings inserts `ON CONFLICT DO NOTHING`
  and only for guilds without the new groups), so a manual re-run or a partly applied dev database
  does no damage.

**Settings migration** (`00031`, no manual steps):

For each guild with an `extrepos` row and no `extensions` row:

1. **Project every audit version** of `extrepos`, oldest first, into the two shapes:
   - `extensions`: `repositories` with each record's `channel` removed, plus `content`, `languages`
     and `interval`, each only when the old document had the key (absent keys keep their defaults,
     ADR 0004 §3);
   - `extannounce`: `channel`; `routes`, one `{url, channel}` per repository whose record had a
     channel (the URL as typed); and `enabled` set to true when `channel` is set or any route exists,
     otherwise left out (the default, off).
   - **Unknown keys are kept** (ADR 0004 §3): a top-level key neither shape knows goes to
     `extensions` as it was, and an unknown field of a repository record stays on that record.
   - The projection is mechanical and doesn't call `Validate`.
2. **Drop a projected version equal to the previous one** in its group (a version that only touched
   the other group's keys), then **renumber from 1**. Each kept version keeps its `actor_id`, `via`
   and `at`. That is the audit as it would have read if the groups had always been split.
3. **Append one more version per group**: the current document projected, `via = 'migration'`,
   `actor_id` null, `at` the migration's time. `guild_settings` gets that version and document. The
   `via` CHECK gains `'migration'` (in this file, which owns the table).
4. **Leave the `extrepos` row and its audit rows untouched.** No spec registers `extrepos`, so the
   bot never reads them. They are the exact rollback copy: Down deletes the two new groups and their
   audit, and `extrepos` is as it was before the upgrade (changes made after it are lost, which Down
   notes). A later release deletes them (Consequences).

A valid `extrepos` document projects to two valid documents: the repositories were valid and
unique, `extannounce` is enabled only when it has a channel or a route, and route URLs come from
unique repositories. A test runs `00031` over the documents in the existing `extrepos` tests and
validates every projection. **An invalid current `extrepos` document** (a test case) is projected
all the same; the group whose projection fails `Validate` loads invalid at start, as any invalid
stored document does (ADR 0004), and its health row says what to fix. For `extensions` that is §3's
invalid state.

**`via = 'migration'` everywhere it is shown** (slice 1): `settings.ViaMigration` beside `ViaSeed`,
`ViaCLI` and `ViaDashboard` (and the doc comments that list them); the `Via` doc comment in
`settingsapi/api.go`; the web `viaLabels` map in `sections/settings/model.ts`; the
`settings.via.migration` string in `app/strings.ts`; and the `en-XA` pseudo-locale check covering
it.

**What an admin sees:**

- **Dashboard**: Settings lists Extensions and Extension announcements, and Extension repositories
  is gone. Each page's header reads `Revision N · migration · <when>`. History shows the projected
  earlier versions with their original actors, then the migration version.
- **CLI**: `kei-kun settings show extensions` and `show extannounce` work as for any group.
  `kei-kun settings show extrepos` answers `unknown group "extrepos" (moved to extensions and
  extannounce)`. That hint is one entry in `settingscli`, deleted with the archived rows.
- **Logs**: at the first start after the upgrade, each group logs its `settings loaded` record as
  usual. The migration logs nothing itself (goose names the file).

### 7. Hints, `/ext` and the actionable state

- **Hints** read `extindex` through `github.Catalog` (`Extensions`, `Configured`). `github` reads no
  announcement setting and no other feature's table.
- **`/ext`** (`extlookup`) reads `extindex.Search`, `Exact`, `Row`, `Filter` and `Repository`. It
  doesn't depend on announcements in any way. With no repositories it answers `Not found.`, as today.
- **GitHub health** (slice 1) splits today's `Hints: no extensions`. While hints are `on` or
  `trial`, each line names the page that fixes it:
  - `Configured()` not valid: Degraded, `Hints: the extension settings are invalid. Fix them in
    Settings → Extensions.`;
  - `Configured() == 0`: Degraded, `Hints: no extension repositories. Add one in Settings →
    Extensions.`;
  - repositories configured but the catalog empty: Degraded, `Hints: no extensions yet (repositories
    not loaded). See Settings → Extensions.` (that page's health shows each repository's failure).
- **A fix link on health** (slice 2, a `core` change): `core.Health` gains `Fix *core.SettingsRef`
  with `Group` and an optional `Key`. `/api/status` sends it as `fix: {group, key}`. The overview's
  module row and the **settings page of the module's own group** (new: a banner with the module's
  state and detail when it isn't OK) render it as a link, "Open Extensions settings", labelled with
  the target group's title and going to `/m/settings/<group>` (focusing `key`). GitHub's three lines
  above get `Fix` pointing at `extensions` (`repositories` for the first two). `/status` in Discord
  shows the detail text, which names the page itself. The settings API gets health from the host it
  already sits beside (`settingsapi.Deps` gains a health reader). The banner is generic: any
  module's Degraded or Down state shows on its settings page, so Extensions shows repository
  failures and Extension announcements shows waiting channels and repositories without a channel.
- **Extension announcements health**: `Off` while `enabled` is false. Otherwise ADR 0010 §10's
  channel fields, plus `<repository>: no channel`, `Route not used: <url>` and the expiry line.
  **Extensions health**: ADR 0010 §10's repository fields, without channels; `No repositories` is
  OK; invalid settings are Down with the problems.

### 8. Scale and memory

ADR 0010's numbers and `architecture.md`'s memory table stand for everything that moves unchanged:
one index fetch (~32 MiB body + ~20 MiB model while a poll runs), `/ext`'s limit (< 1 MiB), the
catalog read (≤ 2 MiB measured, `TestScaleCatalog`), `/ext` speed (`TestScaleExtLookup`). The
`github` map is unchanged. The changes:

- **The handoff** holds at most 5 change sets at once, each capped at 2 MiB of JSON (ADR 0010's
  3c amendment): ≤ 10 MiB while it runs, a few KiB for real publishes. New row in the memory table.
- **Storage**: every diff is stored twice, in the log for 7 days and in the outbox (unsent ≤ 7
  days, sent 30 days). At ADR 0010's bound (10 repositories, one row per poll), the log at most
  doubles the outbox's unsent rows. Real repositories publish a few times a day, which comes to
  tens of rows and a few MiB. A sent outbox row's `diff` is set to `'{}'` once its message is
  recorded (it is never read again: edits aren't a feature), so the 30-day rows hold only
  their IDs. This is net smaller than today.
- **Queries**: one more indexed read per 30 s (`Changes`), and `Repository` per sent row (primary
  key). Polling, fetch budgets and rates upstream are unchanged.

### 9. Names kept on purpose

- `EXTREPOS_ALLOW_PRIVATE_ADDRESSES` keeps its name. Renaming it would silently drop a deployed
  operator's setting (decision 3, §10).
- The nonce prefix stays `extrepos-`. The outbox keeps its identity sequence, and changing the
  prefix could repost a message that was in flight across the upgrade.
- The identity sequences keep their `extrepo_*` names (§6).
- `locales/en/extrepos.json` splits into `extindex.json` (settings text under the derived IDs, health
  text), `extannounce.json` (posts, health) and `extlookup.json` (`/ext`). Message IDs are
  regenerated with `cmd/i18ngen`, and `en` is the only shipped locale.

### 10. Product decisions (2026-12-13)

The maintainer accepted the proposed defaults:

1. **`link` and `page_url`** stay on the repository record in Extensions, because `/ext` links
   through them too (§4). The brief had put them under announcements.
2. **Per-repository channels** are kept as `routes` in Extension announcements, so the migration
   loses nothing.
3. **`EXTREPOS_ALLOW_PRIVATE_ADDRESSES`** keeps its name (§9).
4. **Migrations `00029`, `00030` and `00031`** are claimed, one owner per file.
5. **Audit row 2** (`/ext` → `github`'s issue map) is a follow-up ADR right after this one
   (`ghindex`), not folded in here.
6. **Module names**: the announcer is `extannounce`, titled "Extension announcements" (module,
   package, settings group stored in the database, tables, locale file, docs), so it can't collide
   with a later generic announcements feature. `extlookup` keeps its name.

## Consequences

- The extension list is configured in one place, Settings → Extensions. `/ext`, hints and
  announcements each use it without the others. A server can have hints without announcements, and
  announcements are an opt-in with a channel.
- The dependency rule is written down (ADR 0003 amendment, §1), with audit rows 2–4 as its known,
  tracked exceptions.
- `extrepos` is gone. `extindex` (shared), `extannounce` and `extlookup` (features) replace it, and
  most files move without change. In slice 2, `core.Health` gains `Fix` and the settings pages gain a
  health banner.
- The owner test learns `-- takes:`. `architecture.md` (packages, migrations `00029`–`00031`, module
  list, memory table), `extrepos.md` (split into `extensions.md` and `extannounce.md`, with `/ext`
  in `extensions.md`'s lookup section or its own page), `github.md` (catalog source, the health lines),
  `configuration.md` (both groups, the moved keys), `development.md` (the architecture-check
  question) and ADR 0003 (the §1 amendment) change in slice 1; `dashboard.md` (the banner, the fix
  link) in slice 2.
- **Follow-ups**: the archived `extrepos` settings rows (and the CLI hint) are deleted by a
  migration one release after this one ships. Audit rows 2–4 each get an ADR or a slice.

### Slices

The light process applies: **one implementer per slice**, slice 2 after slice 1 is merged.

**Slice 1, `extindex-split`** (backend), on `main` with tags' `00024` merged and levels'
`00025`–`00028` reserved: `internal/extindex`, `internal/extannounce` and `internal/extlookup` from
`internal/extrepos` (moves first, then the new calls, `RepoState`, the change log, the handoff and
the `seeded_at` check); migrations `00029`, `00030` and `00031` with the settings projection and
everything `via = 'migration'` needs (§6); the owner test's `-- takes:`;
`github.Catalog.Configured` and GitHub's three health texts naming Settings → Extensions;
`main`'s wiring, `settingsList` and `requiredPermissions`; depguard; the CLI's moved-group hint; the
locales split; the docs listed in Consequences for slice 1.

*Done when*:
- `testdb` tests for every row of §5's hard-case table, including "invalid: no outbox row deleted,
  no feed deleted";
- `Repository`'s three states, each pinned (Unknown while invalid, before the seed, and before the
  poll that sees a removal);
- a log written in the index's transaction and absent after a rolled-back one;
- the cursor and outbox committed together (a failure injected between them leaves both as they
  were);
- `expired` after a purge past the cursor;
- off advancing the cursor without rows;
- a re-added repository's older rows (`created_at < seeded_at`, migrated and new) deleted, not
  sent; a re-add within one poll interval posting the old rows;
- `seeded_at` and the log's `created_at` written from the database's `now()`;
- `00029`–`00031` applied to a database holding `extrepos` data (feeds, packages with search
  columns, sent and unsent posts, a settings document with per-repository channels, unknown keys
  and a history of several versions), with every row, validator and identity kept, the projected
  histories as §6 describes, unknown keys kept, both documents passing `Validate`, Down restoring
  `extrepos` (the foreign key back `NOT VALID`, no row deleted), and a second run changing nothing;
- `00031` over an invalid current `extrepos` document: projected, the group loading invalid with a
  health message;
- `via = 'migration'` shown in the dashboard's header and history, with the `en-XA` check;
- the owner test passing with `-- takes:` and failing on a takeover of a missing table;
- `github` health for invalid extension settings, no repositories, and repositories with an empty
  catalog, each text naming Settings → Extensions;
- the existing `extrepos` tests moved and passing unchanged in substance (render, send, poll,
  lookup, scale);
- full local checks (`make check`) green before the push, CI green.

**Slice 2, `health-fix-links`** (core and dashboard): `core.Health.Fix` (`core.SettingsRef`);
`/api/status`'s `fix`; the settingsapi health reader (`settingsapi.Deps`); GitHub's three lines
setting `Fix`; the settings page's module health banner and the fix link on the banner and the
overview row (generated types through `tygo`); `dashboard.md`.

*Done when*:
- `core` and `/api/status` tests for `Fix` (absent, group only, group and key);
- settingsapi tests for the health reader (OK hides the banner, Degraded and Down show it);
- `github` health carrying `Fix` to `extensions`/`repositories`;
- Vitest for the banner and the link (label from the target group's title, the `key` focus, an
  `en-XA` leftover check);
- `dashboard.md` updated;
- full local checks (`make check`) green before the push, CI green.

### Risks

- **A cursor over identity IDs depends on one sequential writer** (§5). A future second writer (a
  manual refresh command running beside `poll`) must take the same lock or switch the handoff to
  "rows not yet handed off" (an anti-join on `change_id`). A test pins the single-writer assumption
  by asserting `poll` is the only caller of the log insert.
- **The `seeded_at` check depends on one clock** (§5). Both timestamps come from the database; a
  change that writes either from the process clock breaks it, and the slice's test pins it.
- **The audit projection's renumbering** makes the new groups' version numbers differ from the old
  ones. They are new groups, so nothing refers to old numbers (`baseVersion` is read fresh by every
  editor). A browser tab open across the upgrade gets a conflict on its next save and reloads.
- **A route for a URL that isn't configured** goes unnoticed except in health, since `Validate`
  can't see the other group. The form's help and the health line cover it.
- **The `extensions` group being invalid no longer silences everything**: hints and `/ext` serve
  stored data, nothing is deleted, and the Extensions row is Down. That is intended, and the Down
  row and GitHub's health line say so.
- **Audit row 2 stays open**: `/ext`'s issue field still reaches into `github`'s map until the
  follow-up.

## As built (slice 1, `extindex-split`)

**The upgrade path was dropped because nothing is deployed** (the maintainer, 2026-12-13). The bot
has never run against real data, so slice 1 carries nothing over:

- **Migrations are plain**: `00028_extrepos_drop.sql` (`-- owner: extrepos`) drops the three
  `extrepo_*` tables (its Down recreates them empty); `00029_extindex.sql` creates `extindex_feeds`,
  `extindex_packages` (search columns `NOT NULL`, no unsearched index), `extindex_changes` and
  `extindex_state`; `00030_extannounce.sql` creates `extannounce_posts` (`change_id NOT NULL`, no
  foreign key) and `extannounce_cursor`. Each has an ordinary Down. No `github_*` table is touched.
  Migration numbers are assigned at merge, not reserved, so these follow main's `00027` directly
  rather than the `00029`–`00031` of decision 4.
- **No settings projection, history conversion, `via = 'migration'` or unknown-key carry-over**:
  `extensions` and `extannounce` are new groups at their defaults, and `extrepos` is simply gone
  (no archived rows, no CLI moved-group hint). The owner test needs no `-- takes:`; it now counts
  `CREATE TABLE` in Up sections only, so a Down that restores dropped tables isn't a second owner.
- **No search-column fill**: every package is written with its search columns, so the poll's
  batch fill for rows from before `00022` went with the upgrade path.
- **The nonce prefix is `extannounce-`** (§9 kept `extrepos-` only for rows in flight across an
  upgrade). It fits Discord's 25 characters for ids up to 13 digits.

**Smaller deviations:**

- `RepoState`'s values are `RepoUnknown`, `RepoPresent` and `RepoRemoved` (`Removed` is already a
  `ChangeKind`).
- `extindex.New` also takes the group's problems (`New(src, problems, pool, guild, fetcher, now,
  log)`), so its health is Down with them while the group is invalid (`src` nil).
- `Service.Poll` is exported and serialises polls under a lock: the `poll` job calls it, and so do
  consumers' tests that drive a real index. `TestChangeLogSingleWriter` pins that the log insert is
  reached only from it.
- The settings file of `extindex` is `locales/en/extensions.json`: settings message IDs derive from
  the file name (`<group>.settings.*`), and the group is `extensions`. `extannounce.json` and
  `extlookup.json` hold the other two namespaces.
- `extannounce`'s `Validate` uses `core.ErrRequiredWithout("channel", "routes")` for "on needs a
  channel or a route": `ErrRequiredWhen(…, "true")` put the raw `true` into the translated text.
- `extindex.BoundFields` is exported: `extannounce` bounds its health row the same way.
- `extannounce`'s health lists unused routes among the bounded fields (ten 500-character URLs
  would otherwise pass the 1024-character row).
- The search columns live in `internal/extindex/internal/search`; `internal/extindex/extindextest`
  writes and reads exact rows for consumers' tests (`/ext`'s, `extannounce`'s and the scale
  tests), and `internal/extannounce/extannouncetest` writes outbox rows for `main`'s `/status`
  test; both denied outside tests. No test touches another module's tables.
- `Changes` returns the highest purged ID instead of `expired` (`expired` is `purged > after`),
  and reads the rows before it, so a purge between the two reads shows as an expiry. The handoff
  moves its cursor to the purged ID when it is past the cursor, also when no row comes back, so an
  expiry is reported once.
- While posts are off, `send` sends nothing and deletes the unsent rows, so rows queued before
  posts were turned off don't go out when they are turned on again (the table's "off, then on"
  row); health reads `Off, N unsent posts deleted at the next run` until then.
- `extannounce_posts` has `UNIQUE (guild_id, change_id)`; a repeated handoff of a change set is a
  no-op.

## Amendment (2026-12-22): the size of the index in a change set (`ext-bulk`)

- Status: Accepted (2026-12-22), with the amendment of the same date in
  [ADR 0010](0010-extension-repository-announcements.md).

A post that says every extension was updated needs to know how many there were at that publish. The
package table can't tell later: a post may be sent after further polls.

- **`ChangeSet` gains `Listed int`**: the repository's packages listed once the change set was
  applied, unfiltered, entries kept because their code didn't parse included. The poll writes it in
  the change log row's `diff` as `listed`, in the same transaction. No migration; a row without it
  reads as 0, unknown.
- **§8, Storage**: a sent outbox row's `diff` is emptied only when its message has no `All changes`
  button. Kept ones go with their row, after 30 days or past the newest 500 that keep one.
- **§5's cursor, order and one row per change set are unchanged.** Nothing is combined at the
  handoff; publishes between two polls are one change set, as before.
- *Done* in ADR 0010's slice: `Listed` after a poll with additions, removals, re-adds, a rename and
  an unparsed entry; an old row without it.

## Amendment (2026-12-22): open issues as a shared snapshot

- Status: Accepted (2026-12-22), with [ADR 0028](0028-text-in-images.md), whose slice 2 builds it.

**Audit row 2 is settled** without `ghindex`: `github` publishes its map of open issues and the matcher
to a shared service in memory, `internal/extissues`, and `/ext` and auto responses read it there. The
service imports no feature (depguard, as for `extindex`). GitHub's tables, sync, references, hints and
`/issue search` stay in `github`: no other feature needs them. With that slice, `/ext`'s known exception
in §1 is gone; rows 3 and 4 stay.

## Amendment (2026-12-22): fix links per problem

- Status: Accepted (2026-12-22), with the typed health of [ADR 0003](0003-module-architecture.md).

§7's `core.Health.Fix *SettingsRef` becomes `core.Problem.Fix`, one per problem. Slice 2 keeps the settings pages' health banner, over the same problems. `extindex.BoundFields` and `internal/extannounce/extannouncetest` are gone: lists are
bounded by count, and `/status` has its own goldens.

## Amendment (2026-12-23): the span of a change set (`fixed-replies`)

- Status: Accepted (2026-12-22), with [ADR 0027](0027-fixed-replies.md), whose slice builds it.

`ChangeSet` gains `Since`: when the stored packages were last known to be current before the set
(`extindex_feeds.current_at`, copied to `extindex_changes.since`; zero for a set logged before the column). An
unchanged valid index, the seed and an applied index move it. A failure, an invalid body and a held downgrade
don't. Three calls are new: `HeadAt(t)` (the log's head as it was at a time), `Listed` (which
repositories list given packages, and at which version code) and `Interval`.

A `Change` gains `Seen`: its package was listed with that code or a higher one before
(`extindex_packages.top_code`), so it brings no new version.

## Amendment (2026-12-24): no posts switch (`one-switch`)

- Status: Accepted (2026-12-24), with [ADR 0020](0020-module-modes.md)'s amendment of the same name.

`extannounce.enabled` is gone (§5, §7): the module's mode is the switch. The handoff always inserts rows, and unsent rows
go only when the module resumes after a time it didn't run, or after 7 days.
