# Operations

Running a deployed kei-kun with Docker Compose. Deploying it: [setup.md](setup.md).

## Running

```sh
docker compose pull && docker compose up -d   # start, or apply a new version or .env
docker compose logs -f kei-kun   # follow the log
docker compose restart kei-kun   # apply a settings change
```

Process configuration (`.env`) is read at every start; settings are read from the database at start
([configuration.md](configuration.md)). With `COMPOSE_PROFILES=tunnel` in `.env`, these commands cover
the dashboard's tunnel too ([dashboard.md](dashboard.md#publish-the-dashboard)), with `ocr` the image
reader ([imagetext.md](imagetext.md)).

**Memory.** `compose.yaml` limits the bot to 1536 MiB and sets `GOMEMLIMIT=1200MiB`, so Go's
collector runs harder before the limit instead of the kernel killing the process. That covers every
in-memory bound full at once ([architecture.md](architecture.md#memory-budget)); normal use is a
few hundred MiB. A 50,000-member server needs about 20 MiB for the member cache and peaks near
70 MiB while chunking at start. If you change `mem_limit`, change `GOMEMLIMIT` with it, keeping it
about a fifth below: the gap covers a heap past the soft limit, memory outside Go and kernel memory
charged to the container (the `/tmp` tmpfs, page cache). Postgres runs alongside without a limit and
needs a few hundred MiB plus page cache, and the optional image reader up to 640 MiB, so the host needs at least **3 GiB** of RAM, **4 GiB**
recommended.

**Upgrading to the binding** ([configuration.md](configuration.md#server)): before the first start
of a version with the binding, check that `GUILD_ID` is the server the settings are stored under
(`guild_settings.guild_id`), and keep `GUILD_ID` set for that start. That start stores `GUILD_ID`
as the bound server; a wrong one can only be undone with `kei-kun unbind` (planned, not built yet).
Remove `GUILD_ID` only afterwards: a first start without it enters setup mode and leaves the
production server.

**One application per deployment.** From this version, any process started with the token leaves
every server except its own binding: a second deployment, or a development copy run with the
production token against another database, leaves the production server. Use one application per
deployment; never run a development copy with the production token.

**Start against the right database.** An existing deployment started without `GUILD_ID` against an
empty or wrong database (a fresh volume, a mistyped `DATABASE_URL`) finds no binding, runs in setup
mode and leaves its server (`joined_before_check`). Restore the database first
([Restore](#restore)); after a correct restore, adding the bot again brings it back.

**Upgrading levels settings.** Migration `00060` replaces `levels.shadow` with `levels.reward_roles`;
`levels.announce` alone governs the announcements. `shadow` off becomes `reward_roles` on, announcements as
they were. `shadow` on, or never set, becomes `reward_roles` off and `announce` off, also in a module in
Shadow, which then logs no announcements until `announce` is set. An image from before it finds no
`shadow` in the database and reads its default, on: a rollback makes role changes and announcements
silent, and XP counts on. What that image saves as `shadow` is ignored after the next upgrade, which finds
`reward_roles` and `announce` as they were stored.

**Upgrading to one switch per feature.** Migration `00063` removes `tags.shadow` and `extannounce.enabled`: a
feature's mode is its only switch. Nothing that was silent starts posting. Tags On with *Prefix: silent* on (its
default) and Extension announcements On with *Enabled* off (its default) become Shadow, and the mod log's start post
names the change. There `/tag` and `/tags` stop too, until the mode is On again. The channels of the message, member
and member update logs move from the `shared` group to Logging with their values. A revision from before the upgrade restores
everything but what moved or went. An unreadable
channel value, which kept Anti-spam and Moderation down too, now stops only Logging. To go back, see
[Rolling back](#rolling-back).

**Upgrading to saved commands.** Migration `00067` turns *Saved timeouts* into *Saved commands*, each one a timeout as it was, as
a revision of its own. Changing the list now takes the warn and kick capabilities too. To go back, see [Rolling back](#rolling-back).

**Upgrading to lists on a feature's page.** Migration `00068` makes *Can file* the list of who files issues with *Who can file* on
Selected members ([filing.md](filing.md#who-and-how-much)), as revisions of the filing and access settings:

- *Everyone* with a group in *Filing only for* becomes Selected members, with that list.
- *Trusted members* becomes Selected members. *Can file* takes the groups of the *Trusted members* list, which is now *No filing
  limits for*. With a group in *Filing only for* too, *Can file* takes what both lists name, groups or roles; with nothing in
  both, filing is Off.

Nobody files who couldn't before. With both lists used, some may lose it, so check *Can file* after the upgrade: who was on them by
two different roles, and, with more than 25 single roles in both, who has only those past the first 25. Restoring a revision of the
filing settings from before the upgrade with *Everyone* opens filing to everyone, also where *Filing only for* narrowed it.
To go back, see [Rolling back](#rolling-back).

**Upgrading to attachment copies.** Versions before migration `00065` stored `modlog.attachment_copies` as on
by default and copied nothing. The upgrade turns it off, as a revision of its own, so members' files are kept
only once an administrator turns *Attachment copies* on ([what that keeps](logging.md#attachment-copies)).

**Upgrading to files in the database.** Migration `00069` keeps the [attachment copies](#attachment-copies) in Postgres. Those
in the old directory aren't taken over: their rows become `failed`. To do:

- Add `--exclude-table-data=attachment_files` to the [backup](#backups), or every dump holds the files.
- Take `MODLOG_ATTACHMENT_DIR`, its mount and its volume out of your own `compose.yaml` or `.env`; while it is set, each
  start logs that it is unused. Delete the directory, or the volume: `docker volume rm <project>_attachments`.
- The disk of the `pgdata` volume needs the room of `attachment_budget`.
- PNGs removed with *Remove file* before the upgrade can be copied again when someone posts them: they are now kept [as
  WebP](logging.md#attachment-copies), which has another SHA-256.

The log is redacted at every level, so `LOG_LEVEL=debug` is safe to enable. `DISCORD_TOKEN`,
`DASHBOARD_CLIENT_SECRET` and the database password are replaced by `[redacted]` as written,
percent-encoded or JSON-escaped (a value shorter than 8 characters is not looked for), and so is text
shaped like a credential: interaction and webhook tokens, `Bot`, `Bearer` and `Basic` values, JSON
members and `key=value` or `key:value` pairs named for a token, secret or password, and anything
shaped like a bot token. A secret encoded some other way is not caught. A panic nothing recovers
is printed by Go to stderr without redaction.

No line, at any level, holds what a member wrote, a file's name or a member's name: a line about a member
or a message has their IDs, and gateway messages and REST bodies are logged as their size. The names of tags,
auto responses, saved commands and emoji are logged: they are the server's, not a member's.

## Health

`docker compose ps` shows the container's health (compose's `start_interval` needs Docker Engine 25
or newer):

| State | Meaning |
|---|---|
| `starting` | waiting for Postgres, connecting to the gateway |
| `healthy` | gateway ready, no module down (an Off module never counts) |
| `unhealthy` | gateway lost, a module down, or the process hung; a lost gateway [restarts the bot](#lost-gateway) |

`docker inspect --format '{{json .State.Health}}' <container>` shows the probe's last results
([architecture.md](architecture.md#health-check)).

An auto-restarter (such as autoheal) on this health check is not recommended: a Discord outage makes
the bot unhealthy, a restart doesn't fix it, and every restart re-registers the slash commands.

## Status

`/status` in Discord, under `status.view` (Staff by default; [access.md](access.md)), as an ephemeral reply in the member's Discord language
(else the server's, `shared.locale`, else English): the version, uptime, gateway latency and one
field per module with a problem, worst first: what is wrong, a line each, naming what it is about,
when it is tried again, and the invite link where that fixes it. Then every feature module that runs,
a line each, with its mode in Shadow, the inner switches that keep it silent by their settings labels
(`Issue hints: Shadow`) and its most telling figures; the core services that are OK, by name; and the
modules that are Off. At most 15 modules with problems are shown, a field ending `and N more` where it is
cut; the footer counts the modules that didn't fit. Every figure, queue and counter is on the
dashboard's overview. Members without the capability get `Not allowed.`

```
Up since: 3 days ago        Discord ping: 42 ms

Log posts · Needs attention
The last log post couldn't be sent

Features
Tags · Tags: 47
Mod log · Messages kept: ~12

Services
Access, Permissions, Slash commands
```

A module is OK, Degraded (it works, with losses) or Down; Degraded reads *Needs attention*, here and on the
dashboard.

The gateway latency is rounded to the millisecond and shown in its two largest units, in
milliseconds only under a second: `42 ms`, `1 s`, `1 min 5 s`. Sizes are binary: bytes under 1 KiB, then
KiB, MiB or GiB to one decimal, a whole number without `.0` (`512 B`, `2.4 KiB`, `19 MiB`). Numbers use
the reader's language's digits and separators where it has the unit's message.

On the dashboard's overview a module's details end with *Technical*, closed at first: what the host counted
is there, each when nonzero: `Handled`, `Errors`, `Crashes`, `Queued` (events waiting), `Queued size` (their estimated size, the
running events included), `Dropped` (events dropped at a full queue), `Dropped protected` (the dropped
deletes, member events, audit entries and guild events among them), `Discarded` (left queued at a
shutdown that ran out of time) and `Job restarts`. A module that dropped an event in the last minute is
`Degraded` with `Too many events: some were missed`, or `Too many events: deletes and member events were
missed` after a protected drop (`server events` for `cmdsync`, which has only guild events)
([architecture.md](architecture.md#the-module-host)).

*Permissions* compares the bot's server-wide permissions with the set its modules need, from the
gateway caches at the time of asking: `Degraded` with `Missing: Kick Members, Ban Members`, or with
`Not in the server` (READY didn't list it, or it was removed), both with the invite link, or with
`Waiting for Discord to send the server` (still connecting). The link grants the permissions on first
invite; afterwards, if the bot's role lacks a permission, edit the bot's role
([setup.md](setup.md#permissions)). A timed-out bot keeps only View Channels and Read Message History, so
the rest shows missing until the timeout ends. A missing permission never makes the container unhealthy.

*Slash commands* is `Degraded`, `Commands not registered`, while they aren't: with the link when the bot
isn't in the server or lacks the `applications.commands` scope, else with Discord's reason. A bot whose
commands Discord refuses stays up: the log has one warning, `not in the server or the bot lacks the
applications.commands scope`, with `invite_url`; with the dashboard on, its sign-in screen offers the
same link as Add to server ([dashboard.md](dashboard.md#first-time-setup)). The commands are registered
again whenever the gateway connects and when the bot is added (also after a kick and a new invite):
three tries over a minute, each logged, the last failure at error.

The `binding` row is never `Down`; `Degraded` with `Leaving 1 other server` while leaves of other
servers fail (retried every minute). In setup mode, where only `binding`, `healthcheck` and the setup
dashboard run, it is `Degraded` while there is no server yet, while Public Bot is on or while
there is `No answer from Discord about the application`. *Servers left* counts those left since the start, each logged as
`binding: left server` with `guild_id`, `guild_name` and `reason`. Setup mode has no `/status`;
its state shows in the log, the container's health probe and, with the dashboard on, the setup
dashboard's sign-in screen.

## Discord rate limits

A global 429 from Discord (`X-RateLimit-Global`) or a 429 from Cloudflare (no `Via` header) stops
every Discord call of the process until it passes: log posts, anti-spam actions, announcements,
replies. The wait is the response's `Retry-After` (else `X-RateLimit-Reset-After`, else 5 s), at
least 1 s and at most 10 minutes; a `Retry-After` that isn't a number counts as 5 s. A call
whose own time ends before the wait fails without being sent. A command reply held past Discord's
3-second window is sent late and refused (`Unknown interaction`). Route 429s are disgo's, per
bucket, and stop only their route.

Action queues (anti-spam's actions, github's reference replies) start nothing while a reset is
pending: their items stay queued in order, and the module is Degraded, with when the wait ends ([antispam.md](antispam.md#action-queue), [github.md](github.md#references)).

Not held: the application check in setup mode, which calls Discord's API on its own client (when
the guard starts, once a minute, and once per server it decides on, 5 s each, no retry); a 429
fails that check.

Two warnings in the log, module `restlimit`:

| Message | When | Attributes |
|---|---|---|
| `global rate limit` | once per pending wait, at the first 429 that sets it; later ones only extend it | `global`, `cloudflare`, `wait`, `until`, `method`, `route` (the route template, no IDs), and `headers`: the response's `Retry-After`, `Via`, `Content-Type`, `Server`, `CF-Ray` and every `X-RateLimit-*` header, as `retry_after`, `cf_ray`, `x_ratelimit_global` and so on; never a request header |
| `route rate limit without bucket` | a 429 with `Via` but no `X-RateLimit-Bucket`, at most once a minute | `count` (such 429s since the last warning, this one included), `method`, `route` of the latest |

The handling of global 429s rests on an assumption about their headers that can't be tested
against Discord without risking a ban: that they carry `Retry-After` and may lack
`X-RateLimit-Bucket`. The first `global rate limit` warning's `headers` show the real shape; a
wait other than `Retry-After`'s, or a missing header, is worth reporting.

disgo retries a route 429 without a bucket header at once, up to 10 attempts. Repeated `route rate
limit without bucket` warnings mean a route keeps doing that; frequent ones are worth reporting
(ADR 0014 G14).

## Lost gateway

The bot reconnects by itself. When its gateway connection hasn't been ready for 5 minutes, whatever the
reason, the bot logs `gateway not ready, restarting` with the status and the last error, shuts down as
below and exits with status 75, for Docker to start it again. It stays up, unhealthy, and keeps trying:

- when its `RESTART_POLICY` wouldn't start it again ([Restart](#restart));
- while Discord can't be reached: a new process couldn't start either;
- while its logins keep failing: it logs in at most 500 times a day, restarts included, as Discord
  resets the token after 1,000. After 5 quick logins the next one waits up to 3 minutes.

An intent Discord refuses needs a change; until then the bot restarts every 5 minutes. With a token it
refuses, the start itself fails (`fatal`) and Docker tries again, up to a minute apart.

## Shutdown

`docker compose down` (or `stop`) stops the bot cleanly: it disconnects from the gateway, lets the
modules finish their current work (up to 10 s), sends the queued log posts and exits, within
compose's 25-second grace period. In setup mode it disconnects, stops the guard, the health
report and the setup dashboard, and exits.

## Restart

A feature module's mode ([architecture.md](architecture.md#module-modes)) applies at start. The
dashboard restarts the bot for whoever holds `dashboard.features`
([dashboard.md](dashboard.md#modes-and-the-restart)): the bot shuts down as above and exits with status 75,
and Docker starts it again. That needs a restart policy that does: compose.yaml sets the container's
`restart:` and the bot's `RESTART_POLICY` from the same `.env` value, `${RESTART_POLICY:-unless-stopped}`
(`unless-stopped`, `always` and `on-failure` restart it; `no` hides the button, and the bot refuses a
restart). `on-failure:N` is accepted but hides the button too: Docker doesn't reset its restart
count while the container runs, so the (N+1)th restart would leave the bot down. The bot also refuses one in its first minute, so a stale tab or a crash loop can't keep
restarting it. By hand: `docker compose restart kei-kun`.

### Rolling back

**To a version from before a migration below**, take back what it doesn't have, with the bot stopped:

- Without `00068` it reads *Can file* another way: on *Selected members* only who is in *No filing limits for* too files, and when
  *Can file* has single roles alone, everyone in *No filing limits for*.
- Without `00067` it has no [saved timeouts](commands.md#saved-commands): nobody is timed out by one, and a tag of the same name
  answers again.
- Without `00063` it would start healthy but silent: no answers to prefix commands, no extension announcements, no message or
  member logs.

In a checkout that has the migrations, with the old version as `KEIKUN_VERSION` in `.env`. This is for a version from before all
of them; else leave the names the old version has out of the loop, and their numbers out of the list: for one that has `00066`
that is `for m in 00069_attachment_files 00068_who_can_file 00067_saved_commands; do` and `IN (67, 68, 69)`.

```sh
docker compose stop kei-kun &&
  for m in 00069_attachment_files 00068_who_can_file 00067_saved_commands 00066_levels_imports 00063_one_switch; do
    sed '1,/^-- +goose Down/d' "internal/db/migrations/$m.sql"
  done > rollback.sql &&
  echo 'DELETE FROM goose_db_version WHERE version_id IN (63, 64, 65, 66, 67, 68, 69);' >> rollback.sql &&
  docker compose exec -T postgres psql -U keikun -d keikun -1 -v ON_ERROR_STOP=1 < rollback.sql &&
  docker compose up -d
```

It is one transaction, and running it twice changes nothing more. A later upgrade migrates again what was taken back.

- `00069`: the attachment copies are deleted.
- `00068`: *Selected members* becomes *Trusted members*, with the groups of *Can file* on both of the older version's lists: the same
  members file, but past the limits. The list *No filing limits for* had is in the history of Access. Filing turns Off when *Can
  file* has no group, or when the access settings or a list in them can't be read. The older version knows no role in a list of members and leaves those roles out, on every
  feature: put the members it should still cover in a group first. *Everyone* stays.
- `00067`: the saved timeouts are back; saved warnings and kicks go, and come back by restoring, after that upgrade, the revision
  before the rollback. Not taken back, timeouts saved in the older version aren't taken over by the upgrade.
- `00066` starts with no import remembered.
- `00063` moves the log channels back and turns the old switches on where the mode is On; what the upgrade put in Shadow stays in
  Shadow. `00064` and `00065` stand being run twice, but `00065` turns *Attachment copies* off again: switch it back on afterwards
  if you want it.

A migration after them needs its name at the front of the loop and its number in the list: left out, the later upgrade fails
(`missing (out-of-order) migrations`) and the bot doesn't start.

Before going back to an older version, end a [lockdown](channels.md#lockdown): a version from before lockdowns doesn't know one.
A version from before the [shadow log](shadowlog.md) doesn't trim it either: the members' texts in it stay until a version that does
runs again.
With GitHub references answered in all channels, also pick at least one reference channel: a version from
before that setting (`reference_scope`) refuses the group without one, and the whole GitHub module is down
until it has one.
With several [tag prefixes](tags.md#settings) (`! ?`), also leave one: a version that knows only one refuses the space
(`prefix: must not contain " "`, or `prefix: must be at most 5 characters`), and the whole tags module is down (no `/tag`, no Tags page, no tag in an auto response) until
`prefix` holds one and the bot restarted (`kei-kun settings set tags prefix '!'`). The tags themselves are untouched.

## Backups

The data lives in the `pgdata` volume. Backups use `pg_dump`; a copy of a running database's files is
not consistent.

A nightly dump kept for 14 days, as a crontab entry on the host (with a `backups/` directory next to
`compose.yaml`). The dump is written to `keikun.tmp` first, so a failed dump never becomes a dated
file; the next night's dump overwrites `keikun.tmp`. It leaves out the contents of the
[attachment copies](#attachment-copies):

```sh
0 4 * * * cd /path/to/kei-kun && docker compose exec -T postgres pg_dump -U keikun -Fc --exclude-table-data=attachment_files keikun > backups/keikun.tmp && mv backups/keikun.tmp backups/keikun-$(date +\%F).dump && find backups -name 'keikun-*.dump' -mtime +14 -delete
```

Keep a copy of `backups/` off the machine.

### The GitHub account

The token connected for issue filing ([filing.md](filing.md#token)) is in the database, encrypted under a
key derived from `DISCORD_TOKEN`:

- **A new `DISCORD_TOKEN`** makes it unreadable: health says `Token can't be read. Connect the account again`, the mod log
  gets a post, and an administrator connects the account again on GitHub → Filing.
- **A dump** holds the encrypted token; reading it needs `.env` too. Keep the two apart: whoever has both
  can write issues as the account.
- **A dump from before a Disconnect** brings the token back when it is restored. It is dead if it was
  revoked, which is why *Revoke token* is ticked by default; else delete it on GitHub.

## Attachment copies

Copies of logged messages' files ([logging.md](logging.md#attachment-copies)) are in the table `attachment_files`, each distinct
file once. *Attachment copies* in Logging's settings is their only switch.

- **Size**: up to `attachment_budget` (20 GB by default), counted by distinct file. 100,000 messages a day bring about 6,000
  files and 4 GB before PNGs are made smaller, so 20 GB hold at least the last five days, plus what was deleted or edited.
  The table takes more than that, 30% in a test with a budget of 2 GB: the room of deleted files is used again once autovacuum
  has been there (it must be on).
- **Write-ahead log**: every file is written twice, first to the log. An archive of the log (`archive_mode`) or a
  replica gets the files too.
- **A nearly full disk**: Postgres stops when its disk is full, and then messages are lost. So under 2 GB free on the disk of the
  data directory or of `pg_wal` the bot stops copying until there is room.
- **Reading the free space** runs `stat` on the database server (`COPY FROM PROGRAM`). The compose user may; on another Postgres
  a role that isn't a superuser may not. Then the bot copies all the same, up to `attachment_budget`, and doesn't pause for a full disk:
  health says `Free disk space: Unknown`, and the budget has to fit the disk with room to spare.
- **Who can read them**: anyone with access to the database or its volume; the files are not encrypted by the bot.
- **Deleting them all**, which gives the room back at once: turn *Attachment copies* off, then, with the bot stopped,
  `docker compose exec -T postgres psql -U keikun -d keikun -c 'TRUNCATE attachment_files'`. The rows become `failed` at the next start.
- **A smaller budget** deletes files, but the table keeps its size for new ones. `VACUUM FULL attachment_files` with the bot stopped
  shrinks it, and needs room for what is left once more.
- **Logging Off** ([modes](architecture.md#module-modes)) stops the purge with everything else, so the copies, like the
  stored messages, stay until it runs again. To be rid of them, delete them as above.
- **Not backed up**: the [backup](#backups) leaves the files out and keeps their rows.

## Restore

A restore replaces the whole database: `--create` with `--clean` drops `keikun` and recreates it from
the dump (connected to the `postgres` database meanwhile), so no table the dump doesn't know
survives. The dump includes goose's version table, so the bot migrates an older dump forward on start.
The attachment copies aren't in it: their rows become `failed` at the next start.

```sh
docker compose stop kei-kun
docker compose exec -T postgres pg_restore -U keikun -d postgres --clean --if-exists --create --exit-on-error < backups/keikun-YYYY-MM-DD.dump
docker compose start kei-kun
```

Restoring into the existing database with `--clean` alone doesn't work: tables newer than the dump
are in its way. The restore fails on them, or (without `--single-transaction`) leaves them behind
with goose's version table set back to the dump's, and the next start fails re-creating them.

To test a dump, restore it into a scratch database next to the live one:

```sh
docker compose exec -T postgres createdb -U keikun restore_check
docker compose exec -T postgres pg_restore -U keikun -d restore_check --exit-on-error < backups/keikun-YYYY-MM-DD.dump
docker compose exec -T postgres psql -U keikun -d restore_check -c 'SELECT count(*) FROM cases'
docker compose exec -T postgres dropdb -U keikun restore_check
```

## Clock

The host's clock must be synchronised (NTP; any normal distribution does it). Member history pairs a
member's leave, timed by the bot's clock, with the kick or ban audit entry, timed by Discord's, when
they fall within 60 s of each other ([logging.md](logging.md#member-history)); a clock off by more
than that shows kicks and bans as separate leaves.

## Postgres extensions

The schema uses `pg_trgm` (trigram indexes for name and case reason search, [ADR 0013](adr/0013-dashboard-history-and-actions.md)
§5), in schema `public`: the indexes name its operator class as `public.gin_trgm_ops`. The migration
that first needs it creates it (`CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public`), which
the compose image allows; on another Postgres the extension must be installable by the bot's role, or
created beforehand by a superuser, and in `public` (an existing `pg_trgm` in another schema fails the
migration). How it folds case follows the database's `LC_CTYPE`, which should
be a UTF-8 locale (the compose image's is).

## Postgres version

The Postgres image is pinned to an exact version in three places that change together:
`compose.yaml`, `.github/workflows/ci.yml` and `scripts/test-db.sh`.

| Change | Steps |
|---|---|
| Minor version (`17.x`) | new tag |
| Debian suite in the tag (`-trixie`) | new tag, then `REINDEX DATABASE keikun`: a new glibc can change collation rules, which text indexes depend on |
| Major version | dump, stop the stack, remove the `pgdata` volume, start the new version, restore the dump ([Restore](#restore)) |

The database needs a UTF-8 `LC_CTYPE` (the compose image's `en_US.utf8`) and the `pg_trgm`
extension available (the official image's contrib; the database owner may create it). The trigram
indexes of the dashboard's searches take their word characters from `LC_CTYPE`, and `ILIKE` folds
case by it: under `C` or `POSIX` text in other scripts can't be searched. The migration that first
needs `pg_trgm` creates it.
