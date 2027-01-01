# Operations

Running a deployed kei-kun with Docker Compose. Deploying it: [setup.md](setup.md).

## Running

```sh
docker compose pull && docker compose up -d   # start, or apply a new version or .env
docker compose logs -f kei-kun   # follow the log
docker compose restart kei-kun   # when a settings change needs it
```

Process configuration (`.env`) is read at every start; settings are in the database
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

**One application per deployment.** Any process started with the token leaves every server except its own
binding: a second deployment, or a development copy run with the production token against another
database, leaves the production server. Use one application per deployment; never run a development
copy with the production token.

**Start against the right database.** A deployment started against an empty or wrong database (a fresh
volume, a mistyped `DATABASE_URL`) finds no binding, runs in setup mode and leaves its server
(`joined_before_check`). Restore the database first ([Restore](#restore)); after a correct restore,
adding the bot again brings it back. **Only with nothing to restore**, bind the server before the first start:

```sh
docker compose run --rm kei-kun bind <server ID>
```

It creates the tables if they are missing, stores the server and prints it. A server already bound stays: the same one is no error, another one is
refused, as is a server other than the one the stored settings are of. The bot then keeps its server and starts with default settings,
unless the database has some. `kei-kun unbind <server ID>` takes a wrong ID back, before a start with it: a bot started
unbound, or bound to another server, leaves its server. The server's data stays.

`GUILD_ID` with the server's ID in `.env` guards against that: it chooses no server, but with it set and none bound the bot refuses to
start. With a server bound it is ignored, with a warning.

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
when it is tried again, and the invite link where that fixes it (**Add to server**, or **Authorize** for a bot in the server without its commands). Then every feature module that runs,
a line each, with its mode in Shadow, the inner switches that keep it silent by their settings labels
(`Issue hints: Shadow`) and its most telling figures; the core services that are OK, by name; and the
modules that are Off. At most 15 modules with problems are shown, a field ending `and N more` where it is
cut; the footer counts the modules that didn't fit. Every figure, queue and counter is on the
dashboard's overview. Members without the capability get `Not allowed.`

```
Up since: 3 days ago        Discord ping: 42 ms

Log posts · Needs attention
#mod-log: The last log post couldn't be sent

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
gateway caches at the time of asking: `Degraded` with `Missing: Kick Members, Ban Members. Turn on in Server Settings → Roles → <role>`, with
`Not in the server` (READY didn't list it, or it was removed) and the invite link, or with
`Waiting for Discord to send the server` (still connecting). What `@everyone` or any of the bot's roles
grants isn't missing. The role is the one Discord made for the bot when it was added; a bot added without
permissions has none, and the row only names what is missing. The invite link doesn't change the role of a
bot in the server ([setup.md](setup.md#permissions)). The row is OK as soon as the role has the
permissions, without a restart. A timed-out bot keeps only View Channels and Read Message History, so
the rest shows missing until the timeout ends. A missing permission never makes the container unhealthy.

*Slash commands* is `Degraded`, `Commands not registered`, while they aren't: with the link when the bot
isn't in the server or lacks the `applications.commands` scope, else with Discord's reason. A bot whose
commands Discord refuses stays up: the log has one warning, `not in the server or the bot lacks the
applications.commands scope`, with `invite_url`; with the dashboard on, its sign-in screen offers the
same link as Add to server ([dashboard.md](dashboard.md#first-time-setup)). The commands are registered
once Discord has sent the server after a start, when the bot is added (also after a kick and a new invite), and when
[access settings or roles](access.md#discords-command-permissions) or [a feature's settings](commands.md#commands-that-are-off)
change what Discord should list. A new connection alone registers nothing. A failed try is made again after 20 and 40 seconds, then every
10 minutes until it works, and never before Discord's own wait is over; each is logged, the third at error. While
A list Discord refuses for what is in it (HTTP 400) is a bug that only another version cures: the row is `Down`, naming the command and
Discord's reason, every try is an error in the log, and the container is unhealthy; nothing restarts the bot for it. While
Discord still has an older list, the row is `Degraded`, `Commands not updated`: the commands work as they were listed before.
`Daily limit reached`: they changed 40 times in a day, and the next change waits until that is over.

The `binding` row is never `Down`; `Degraded` with `Leaving 1 other server` while leaves of other
servers fail (retried every minute), or with `Member list not read` when the list failed twice or more in
a row (retried after a minute at first, then up to hourly; the log has the first failure at warn, the others at
debug). In setup mode, where only `binding`, `healthcheck` and the setup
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

Action queues (anti-spam's actions, github's reference replies) and [log posts](logging.md#posting) start
nothing while a reset is pending: they stay queued in order, and an action queue's module is Degraded, with when the wait ends ([antispam.md](antispam.md#action-queue), [github.md](github.md#references)).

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
limit without bucket` warnings mean a route keeps doing that; frequent ones are worth reporting.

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

### Upgrading

`00095` switches *Read images* on only for the [auto responses](autoresp.md#images-and-logs) whose *Read images in* had the same
channels as their *Only in*; the others stop reading images until someone switches it on. To list those before the upgrade:

```sh
docker compose exec -T postgres psql -U keikun -d keikun -c 'SELECT name FROM autoresponses WHERE cardinality(image_channel_ids) > 0 AND NOT (image_channel_ids @> allow_channel_ids AND image_channel_ids <@ allow_channel_ids) ORDER BY name'
```

### Rolling back

**To the version before migration `00070`**, take back what it doesn't have, with the bot stopped: in a checkout that has the
migrations, with the old version as `KEIKUN_VERSION` in `.env`,

```sh
docker compose stop kei-kun &&
  for m in 00100_github_drafts_unread 00099_github_draft_titles 00098_github_hint_updates 00097_status_updates 00096_starboard_quotes 00095_autoresp_files 00094_emoji_vote_end 00093_starboard_any_emoji 00092_starboard_removal 00091_dashboard_audit_via 00090_starboard 00089_bot_messages_ping 00088_bot_messages 00087_emoji_use 00086_quotes 00085_filings_fixed 00084_github_hint_dismissals_drop 00083_emoji_votes 00082_emoji_suggestions 00081_levels_styles 00080_levels_week 00078_mod_unread 00077_binding_unread \
    00076_extannounce_unread 00075_extindex_unread 00074_levels_unread 00073_antispam_unread 00072_modlog_unread 00070_member_events_names; do
    sed '1,/^-- +goose Down/d' "internal/db/migrations/$m.sql"
  done > rollback.sql &&
  echo 'DELETE FROM goose_db_version WHERE version_id BETWEEN 70 AND 100;' >> rollback.sql &&
  docker compose exec -T postgres psql -U keikun -d keikun -1 -v ON_ERROR_STOP=1 < rollback.sql &&
  docker compose up -d
```

It is one transaction. The columns `00072` to `00078` dropped come back empty or with the time of the rollback; no version shows them.
`00100` takes nothing: likely duplicates of an issue being written are shown once more. The columns it dropped come back empty.
`00099` takes nothing any more.
`00098` takes which status updates were told in which thread.
`00097` takes the [status updates](updates.md), drafts included: their posts stay up, and can be deleted in Discord only.
`00096` takes which posts on the [starboard](starboard.md#quotes) are of quotes: the older version takes a quote for any bot's message and deletes those posts when it next looks at them. They can go up again after an upgrade, as can the original of one that staff took off.
`00095` takes which [auto responses](autoresp.md#images-and-logs) read logs. Those that read images do so in the channels of *Only in* again; one without any reads none in the older version, and none after the next upgrade.
`00094` takes what the votes on emoji do by themselves at their end, and why they didn't add an emoji: one that runs adds nothing and keeps its poll.
`00093` takes which posts on the [starboard](starboard.md) any emoji counts for, and how many members they needed. The older version counts their ⭐ alone, so they show a lower number, often `⭐ 0`, but it never
takes them off for that: they go only with their original or its channel. After an upgrade they stay like that. If the older version ran without this step, they count any emoji again after the upgrade, and get their number back.
`00092` takes the checksums of the [starboard](starboard.md) posts and since when their channels are closed: after an upgrade each post is edited once more, when the bot next looks at it, and a wait begins anew.
`00091` takes which changes on the [Audit page](dashboard.md#audit-trail) came from the CLI.
`00090` takes which messages are on the [starboard](starboard.md): the posts stay up, and may be posted again after an upgrade.
`00089` takes which role each [bot message](botmsg.md) pinged.
`00088` takes the list of [bot messages](botmsg.md): they stay up, and can be deleted in Discord only.
`00087` takes how often each emoji was used; the counting starts over after an upgrade.
`00086` takes who refuses to be quoted, and which messages were quoted: the quotes stay up.
`00085` takes back which filed issues were fixed, which GitHub is asked again after an upgrade.
`00083` takes the votes on emoji with it, and the suggestions in them (a poll that runs stays on Discord, and its images stay
emoji of the bot's application, `vote_…`, until deleted in the Developer Portal), `00082` the emoji members suggested, `00081` the looks members picked for their cards, and `00080` the weeks' XP; the
XP in all stays. `00084` brings back the table of dismissed hints, empty. `00071` and `00079` have nothing to take back. A later upgrade migrates again.

**To an older one**, restore the dump from before the upgrade ([Restore](#restore)) and start that version. What happened since
the dump is lost.

A migration after these needs its name at the front of the loop, or here when it has nothing to take back, and its number in the range
(`TestRollbackSteps` checks both): left out, the later upgrade fails
(`missing (out-of-order) migrations`) and the bot doesn't start.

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

The dump goes into a new, empty database; the old one is kept beside it until the new one is right. The dump includes goose's
version table, so the bot migrates an older dump forward on start. The attachment copies aren't in it: their rows become `failed`
at the next start.

Stop at any error, and never start the bot on an empty or half-filled database: without its [binding](configuration.md#server) it
runs in setup mode and leaves its server. Set `GUILD_ID` in `.env` before a restore: with it set and no server bound, the bot
refuses to start. The binding is in the dump, so a restore needs no [`kei-kun bind`](#running): that is only for when there is no
backup, never before a restore.

**1. Stop the bot, and put the broken database aside** (on a new machine there is none to rename, but the compose stack makes an
empty one: rename that):

```sh
docker compose stop kei-kun
docker compose up -d --wait postgres
docker compose exec -T postgres psql -U keikun -d postgres -v ON_ERROR_STOP=1 -c 'ALTER DATABASE keikun RENAME TO keikun_old' -c 'CREATE DATABASE keikun'
```

A database encrypted by an extension needs that extension in the new one before the restore (`CREATE EXTENSION …`), set as the default
way tables are stored. The next command leaves out how the dump's tables were stored, so a dump of such a database also restores into a plain
Postgres.

**2. Restore and look at it:**

```sh
docker compose exec -T postgres pg_restore -U keikun -d keikun --no-owner --no-table-access-method --exit-on-error < backups/keikun-YYYY-MM-DD.dump
docker compose exec -T postgres psql -U keikun -d keikun -c 'SELECT guild_id FROM binding' -c 'SELECT count(*) FROM cases' -c 'SELECT max(version_id) FROM goose_db_version'
```

The binding must be your server. Failed? `DROP DATABASE keikun`, create it anew and restore again.

**3. Skip the case numbers given out since the dump**, or two cases in the log channel share one:

```sh
docker compose exec -T postgres psql -U keikun -d keikun -v ON_ERROR_STOP=1 -c 'UPDATE case_counters SET last_number = last_number + 1000'
```

**4. Start the bot**, and check its health and its case list:

```sh
docker compose up -d kei-kun
```

**5. By hand, for the hours between the dump and the failure**, which the bot knows nothing of:

- **Temporary bans** have no end any more: in *Server Settings → Bans*, those whose reason starts with `Tempban`. Lift them, or ban
  again with an end.
- **Locked channels** stay locked: unlock them in Discord.
- **The bot's own bans, kicks and timeouts** have no case: they are in the server's audit log, filtered by the bot.
- **Bans, kicks and timeouts made by hand** since the dump, 7 days back at most, need nothing: the bot opens a case for each again,
  with a new number, and posts it to the mod log again.
- **Members' data deleted on request** is back: delete it again.
- Settings, tags and auto responses changed since then are as they were.

When all is well, drop the old database: `docker compose exec -T postgres dropdb -U keikun keikun_old`.

To test a dump, restore it into a scratch database next to the live one:

```sh
docker compose exec -T postgres createdb -U keikun restore_check
docker compose exec -T postgres pg_restore -U keikun -d restore_check --no-owner --no-table-access-method --exit-on-error < backups/keikun-YYYY-MM-DD.dump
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
