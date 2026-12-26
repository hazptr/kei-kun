# Configuration

The bot reads two kinds of configuration ([ADR 0004](adr/0004-settings-in-database.md)), and
serves the server stored in the database ([Server](#server)):

- **Process configuration** (the variables below): token, database, process logging, health file. Read
  from the environment at every start (`cmd/kei-kun/config.go`); a change takes effect on the next start
  (`docker compose up -d`).
- **Settings** (a group and a key): log channels, staff roles, what each feature does. They live in the
  database, one group per document, and are changed on the dashboard or with the
  [settings CLI](#settings-cli). A group's first start stores its defaults.

With compose, the variables come from `.env` (copy `.env.example`).

## Value formats

- Every value is trimmed of surrounding whitespace. An empty value is the same as an unset one and
  takes the default.
- **IDs** are Discord snowflakes (Developer Mode, right-click → Copy ID). A value that isn't a number is an
  error.
- **ID lists** are separated by commas, spaces or both: `1, 2 3`.
- **Records** (a bounded list such as the saved commands) are items separated by `;`, each its first
  field bare and the others `field=value`: `calm command=timeout duration=10m; quiet command=timeout
  duration=1d`. On input any field may be named (`command=kick name=out`); a duration left
  out is `0`, a command (an enum) can't be left out; empty items are skipped; an empty value (`''` in a shell) is no items.
  Values are printed with every field in order. A stored item's key that no field knows is
  dropped: `show` lists it (`dropped keys: saved_commands.1.note`), the bot warns at start
  (`unknown record keys dropped`), and the next write of the group stores the items without it. A
  problem with one item is named by its position from 1: `saved_commands.2.duration: must be
  between 1m and 27d23h59m`, `saved_commands.2: sets "duration" twice`.
  - **Quoting.** A value may be single-quoted: `'a b'`, `''` for an empty string or an unset
    channel. Inside quotes `\'` is a quote and `\\` a backslash (any other backslash stays as it
    is); outside quotes a backslash or a quote within a word is literal. `;` and whitespace split
    items and words only outside quotes. A word starting with `'` is the first field's value;
    any other word is `field=value`, split at its first `=`, and its value may be quoted:
    `'https://example.org/index.json' channel=123 note='a; b'`. A quote left open
    (`saved_commands.1: has an unclosed quote`) and text after a closing quote in the same word
    (`saved_commands.1: has text after a closing quote in "'a'b"`) are problems; a quote left
    open that runs into a later one is reported as left open. A word or value starting with `"`
    is refused (`"` is kept free), as is a word whose part before `=` isn't a field name
    (`https://x/?a=b`: quote it). Printed values
    quote a text field that comes first always, and any other value that is empty or holds
    whitespace, `;`, `=`, `'`, `"` or `\`. Text and channel fields may be left out: an optional
    text is `''`, a channel unset; a required text can't be. A field that identifies its item
    (a natural key, such as a URL) can't repeat an earlier item's value:
    `sources.2.url: is the same as in item 1`.
- **Booleans** accept what Go's `strconv.ParseBool` accepts: `1 t T TRUE true True` and `0 f F FALSE false False`.
- **Durations** are numbers with units, combined largest first or in any order: `30s`, `90m`,
  `1h30m`, `1d` (24h), `1w` (7d), `1w2d`, `1d12h`. Go's syntax (`ms`, `us`, `ns`, fractions such as
  `1.5h`) is accepted too; a fraction of `d` or `w` is exact to the nanosecond per hour (`0.1d` is
  `2h24m`; anything finer is truncated). Stored and printed values are exact, in whole units,
  largest first, each part below the next unit: `24h` is `1d`, `90m` is `1h30m`, `7d` is `1w`; days
  become weeks only when they are whole weeks (`9d`, not `1w2d`); zero is `0`. Values stored in
  Go's form (`1h0m0s`) read as before and take the new form at the group's next write that
  changes something.

Invalid process values are reported all at once, and the bot exits with status 1 before connecting
to anything. Each settings group is checked by its owner (the shared group, `core.Shared`: the mod log's channel,
language and bot profile; access's, `access.Settings`: staff roles; anti-spam's, `antispam.Settings`; logging's,
`modlog.Settings`). An ID must be from 1 to 9223372036854775807.

## Settings in the database

- Each group (`shared`, `access`, `modules`, `antispam`, `modlog`, `extensions`, `extannounce`, `extlookup`, `github`,
  `filing`, `tags`, `welcome`, `levels`, `mod`, `emoji`, `reports`, `quotes`, `starboard`) is one JSON document per guild in `guild_settings`, with a revision (a number each
  write raises; the `version` column). A key that isn't stored takes its default.
- Every revision is kept in `guild_settings_audit`: who changed it (a staff member; none for the
  first start, an upgrade, and for the CLI unless `--by` names one), how (`seed`, `cli`, `dashboard`, `upgrade`), when, and the
  document written. The first start's defaults are revision 1 (`seed`). `kei-kun settings history` lists them, and so does the
  dashboard, which can also [restore one](dashboard.md#settings-history).
- **A stored group that doesn't decode or validate** stops only the modules using it: its own module,
  or for `shared` `modlog`, `antispam`, `mod`, `levels` and `emoji`. Such a module is shown as down in `/status` and the
  container's health check, with each problem naming its setting and leading to it, and
  logged as an error at start (`settings: stored group invalid, modules down`). The rest of the bot runs; the group can be fixed in place and the module starts on
  the next restart.
- Each start logs one `settings loaded` record per group: its revision (`version`), whether it was `seeded` now
  and whether it is `valid`.
- The [settings CLI](#settings-cli) changes a stored group. A development database can also be recreated (`docker compose down
  -v`): every group starts at its defaults again.

## Settings CLI

`kei-kun settings` shows and changes the stored settings of the bound server. Run it in the bot's
container, whose environment gives it `DATABASE_URL` and `CLI_SOCKET` (the only variables it reads):

```sh
docker compose exec kei-kun /kei-kun settings show [<group>]
docker compose exec kei-kun /kei-kun settings set [--by <user ID>] <group> <key> <value> [<key> <value>...]
docker compose exec kei-kun /kei-kun settings reset [--by <user ID>] <group> <key>...
docker compose exec kei-kun /kei-kun settings history [--limit <n>] <group>
```

When the bot isn't running, `docker compose run --rm kei-kun settings …` works the same; beside a running bot it
can't reach it, so the change waits for a restart. Options
come before the group. The CLI makes one attempt to reach the database (5 s at most): a database
that is down or refuses the login is an error at once, with the reason.

**Values are printed as shell words**, so a value `show` prints can be pasted back into `set`
as it is: bare when it holds only letters, digits and `_-.,:/@%+=` (`1h30m`, `1,2`, `ban`), in
single quotes otherwise (`'two words'`, `''` for an unset ID, an empty list or an empty string),
in double quotes when it holds a single quote and none of `"`, `$`, `` ` ``, `\` and `!` (records
with quoted values: `"'https://example.org/index.json' channel=''"`), and as `$'…'` with `\n`,
`\t`, `\'` and `\\` escapes when it holds a newline or a tab, so the row stays on one line (bash, zsh and current POSIX shells read it). `set` trims every value; a stored
string never starts or ends with whitespace (it would be a problem), so nothing is lost. A value
that doesn't decode is shown as its stored JSON (`"kick"`), as is a key no setting knows.

- **`show`** prints every group (or one): its revision and the last change (how, by whom, when),
  then a row per setting: key, value, type (an enum's values, `ban|softban`; records their item
  form, `warn|timeout|kick|ban duration=duration`, with `max 10` in the note) and a note, `default`
  when the group doesn't store the key (it takes the default and follows it), `invalid` when it has
  a problem. A first start stores every key, so `default` appears after a `reset` or for settings
  added later. Keys the group stores but no setting knows are listed as `unknown key`. An invalid
  group lists its problems by key; its modules stay down until it is fixed and the bot restarted.
- **`set`** takes a key and a value per setting, one argument each, in the formats above: `1,2`
  or `'1 2'` for a list, `''` to unset an ID or a list, `60m` for a duration, `'warn; timeout
  duration=10m'` for records (the whole list; `"'https://example.org/index.json' channel=5"` when
  a value inside is quoted). Every value is parsed,
  then the changed group is checked as a whole (the same rules as a start: `Validate`), and it is
  written only if all of it is valid; otherwise nothing is written and every problem is listed by
  key. Set several keys at once when one rule spans them (`honeypot_action softban
  honeypot_delete_messages 1h`), or to fix an invalid group in one go. Values are stored in their
  canonical form (`60m` becomes `1h`, `48h` becomes `2d`); setting the value a key already has,
  in any form, writes nothing. After a write it lists the keys whose value changed (`key = value`,
  `reset to the default`, `removed`); a value only stored again in its canonical form isn't
  listed, here or in `history`.
- **Problems** are listed one per line by key, with other settings and their values named by key
  and value: `honeypot_delete_messages: must be above 0 when honeypot_action is softban`. The
  dashboard shows the same message with labels: `Delete messages: must be above 0 when
  Honeypot action is Softban.`
- **`reset`** removes keys from the group, so they take their defaults (and follow them when a later
  release changes them). It also removes a stored key no setting knows.
- **`history`** lists the group's revisions, newest first (20 by default; `--limit` up to 1000): how
  each was written, by whom, when, and the keys it changed (`old -> new`, `(default)` for a key not
  stored); the first start's lists what it stored.
- **`--by <user ID>`** records a Discord user as the change's author (`actor_id`, shown by `show`
  and `history`); without it the change is recorded as the CLI's, author unknown. An empty `--by`
  is refused. It is a label for
  the audit trail, not a permission check: whoever can run the command can change any setting.
- **Applies at once.** After the write the CLI has the running bot put the group in use, over its socket
  ([ADR 0043](adr/0043-local-api.md)), and prints `applied`. It prints `Restart required` for what waits for one, as on
  the dashboard (a mode, a module down since the start), and when no bot runs. If the bot can't be asked, the change is
  saved and the command fails with `<group> saved, but not applied: …`. Running the command again applies it: a group left
  unchanged is put in use too. If the group changes between the CLI's read and its write, the CLI writes nothing and
  reports a conflict (`conflict: <group> is now revision N; nothing written`).
- The CLI never stores a group the bot hasn't: before the bot's first start `show` prints the
  defaults marked `not stored` and `set`/`reset` refuse. With no server bound every command fails
  with `not bound (bot not added yet)`; before the bot's migrations (no tables), with `no binding
  table (bot not started yet)`.
- Exit status: `0` done (also for a change that changed nothing); `1` failed or refused, with
  nothing written, except when applying or printing the result failed (the message then
  says the change was saved, or possibly saved); `2` a command line that doesn't parse or names no group
  (unknown subcommand or group, missing arguments, a bad option), with the usage. Results go to
  stdout, failures to stderr.

## Commands of the running bot

Every other command is one of the dashboard's API, sent to the running bot over its socket
([ADR 0043](adr/0043-local-api.md)): the same checks, applied at once, and marked `CLI` in the
[audit trail](dashboard.md#audit-trail). It works without `DASHBOARD_BASE_URL`. So far there are commands for `autoresp`, `sticky` and
`tags`, and in `levels` for the [resync](levels.md#resync) and the [import](levels.md#importing-from-amari).

```sh
docker compose exec kei-kun /kei-kun --help
docker compose exec kei-kun /kei-kun autoresp --help
docker compose exec kei-kun /kei-kun autoresp add --name hello --pattern hello --response 'Hi!' --only-in channel:general
docker compose exec kei-kun /kei-kun sticky edit channel:rules --every 20
docker compose exec -T kei-kun /kei-kun tags edit faq --content - < faq.md
docker compose exec kei-kun /kei-kun tags delete faq --yes
docker compose exec -T kei-kun /kei-kun tags export > tags.json
docker compose exec -T kei-kun /kei-kun tags import --dry-run < tags.json
```

- **What there is.** `--help` lists the commands, after a feature's name that feature's, and after a command its flags.
- **What it is about** is an ID or a name: a rule's or tag's name as it is written, a channel as `channel:rules`, a role as
  `role:Mods`. A name several have is refused with their IDs, and so is a number that is one record's ID and another's name.
- **Flags** are the API's fields. The start of a name does while only one fits (`--resp`), and a field in an object also goes by its
  own name (`--title` or `--embed-title`); one in an object in an object keeps the inner one's (`--footer-text`). The API's defaults fill
  what a new record isn't given; a missing number is refused.
- **An edit** changes the fields it is given, keeps the rest and prints what changed, the old values with `-` and the new with `+`. If the
  record changed in the meantime, nothing is written.
- **Values.** Lists have commas (`--only-in 1,2`), a switch is `--reply` or `--reply=false`, a colour may be `0xff8800`. An object is JSON
  (`--embed '{"title": "…"}'`) and takes flags for fields it doesn't have itself. `-` reads standard input (`exec -T`, or
  `docker exec -i`). A value that starts with `--` is written `--content=--…`.
- **To clear** a text give `''`; a list, an object or a number `null`. The other way round is refused, so that a variable that isn't set never
  opens a list to everyone. The word `null` is `--content=null`.
- **IDs.** A role's ID where a channel goes is refused, and the reverse; a channel or role the bot doesn't list is taken.
- **What isn't kept.** The bot tidies texts (white space at the end, `60m` as `1h`) and drops parts that show nothing, such as a footer's
  picture without its text. If something that was given is gone, the rest is saved, the command says `not kept: --embed-footer-icon-url` and exits `1`.
- **Files.** A command that takes a file (`< file` in its usage) reads it from standard input, `-T` or `-i` again. Nothing is sent before all of
  it is read, and JSON that isn't one whole object, as when the stream ended early, is refused. An export is written byte for byte.
- **Imports.** `--dry-run` reports and writes nothing. If an import leaves something out (a conflict, a skipped entry, a warning, a refusal), the
  command prints the report, says `left out: conflicts: 2; skipped: 1 (the rest is done)` and exits `1`. `nothing done: refusals: imported` is a refused
  import, which wrote nothing.
- **`--yes`** confirms a delete and a change under a dangerous [capability](access.md#catalog), so every import but a dry run. **`--json`** prints the answer as it came. **`--by <user ID>`** acts as that member, with what they may do now;
  without it the bot acts as an administrator.
- Exit status: `0` done as typed; `1` refused, failed, not all kept or imported, or no bot running; `2` a wrong command line, nothing changed. When the answer is lost after a
  change was sent, or the bot failed at it, the message says that it may have been done.

## Required

| Variable | Description |
|---|---|
| `DISCORD_TOKEN` | Bot token (Developer Portal → Bot → Reset Token). Its first segment is the application ID, which `kei-kun invite` puts in the invite link ([setup.md](setup.md#permissions)). |
| `DATABASE_URL` | Postgres connection URL, e.g. `postgres://keikun@postgres:5432/keikun?sslmode=disable`. Settings it leaves out come from libpq's variables: the password from `PGPASSWORD` (or a password in the URL, percent-encoded). `compose.yaml` sets both, so set them yourself only when running the binary outside compose. |
| `POSTGRES_PASSWORD` | Read by `compose.yaml` only: the Postgres container's password, passed to the bot as `PGPASSWORD`. Any characters (single-quote it in `.env` if it contains `$`). |

## Server

The bot serves one server, stored in the database (`binding`,
[ADR 0012](adr/0012-server-binding.md)). Slash commands are registered as guild commands there;
events from any other guild are ignored. `kei-kun settings` and `kei-kun invite` read it too.

With nothing stored the bot starts in **setup mode**: it serves no server and offers the setup
link (no server preselected) on the dashboard, or without the dashboard logs `binding: not bound`
with it as `invite_url`. The first server it is added to
through that link while Public Bot is off is bound, and the bot starts serving it without a
restart; every other server is left ([setup.md](setup.md#first-start)).

`kei-kun bind <server ID>` stores the server without a join, for a bot that is in it already
([operations.md](operations.md#running)). `kei-kun unbind <server ID>` removes it again.
A `GUILD_ID` variable chooses no server: set while none is bound it refuses the start, otherwise it is ignored with a warning.

Each start logs `binding: server` with its `guild_id`.

## Process

| Variable | Default | Description |
|---|---|---|
| `RESTART_POLICY` | `unless-stopped` (compose.yaml); unset when run outside it | The container's Docker restart policy; compose.yaml sets both `restart:` and this variable from it. `unless-stopped`, `always` or `on-failure` let the dashboard restart the bot (it exits with status 75 and Docker starts it again); `no`, unset or `on-failure:N` (Docker doesn't reset its count while the container runs) hides the Restart button. Anything else is an error at start. |
| `LOG_LEVEL` | `info` | Process log level: `debug`, `info`, `warn`, `error` (case-insensitive; slog offsets such as `info+2` also work). |
| `LOG_FORMAT` | `json` | Process log format on stdout: `json` or `text`. |
| `HEALTH_FILE` | `kei-kun-health.json` in the temporary directory (`/tmp` in the image) | Where the bot writes the report `kei-kun healthcheck` reads ([architecture.md](architecture.md#health-check)). An absolute path; anything else is an error. Both must see the same value; in compose they share the environment. A report that can't be written is logged, never fatal. |
| `CLI_SOCKET` | `kei-kun/cli.sock` in the temporary directory (`/tmp` in the image) | The Unix socket commands ([settings](#settings-cli), [the others](#commands-of-the-running-bot)) reach the running bot on ([ADR 0043](adr/0043-local-api.md)). An absolute path; anything else is an error. Its directory is created if missing and must be the bot's own with mode `0700`, or the socket isn't served and health says so. |
| `OCR_SOCKET` | none (compose: `/run/ocr/ocr.sock`) | The image reader's Unix socket ([imagetext.md](imagetext.md)): an absolute path, anything else is an error. Unset, or with nothing answering there: images aren't read, and the Overview says `Reader: Not running`. |

## Dashboard

Process configuration: the staff dashboard ([dashboard.md](dashboard.md)) runs only when
`DASHBOARD_BASE_URL` is set. A bad value is an error at start, like the other process variables.

| Variable | Default | Description |
|---|---|---|
| `DASHBOARD_BASE_URL` | unset: dashboard off | The dashboard's public origin: `https://host[:port]`, or `http://` only for `localhost`, `127.0.0.1` or `[::1]`. No path, query, fragment or user info. It decides cookie security and HSTS, and requests naming any other `Host` are refused (`421`), so a reverse proxy in front must pass the public host through. |
| `DASHBOARD_LISTEN` | `127.0.0.1:8080` | `host:port` the server listens on, outside compose: `compose.yaml` fixes it at `:8080` (`kei-kun:8080` on the compose network) and publishes no port. |
| `DASHBOARD_WEB_DIR` | `/web` | The built single-page app (the image puts it at `/web`). An absolute path. Without an `index.html` there, the API still runs, every page answers `503` and the `dashboard` health row is Degraded. |
| `DASHBOARD_CLIENT_SECRET` | none | Required when the dashboard is on: the application's OAuth2 client secret (Developer Portal, OAuth2), for Discord sign-in. The client ID is the bot's application ID, read from the token. Never logged. |
| `DASHBOARD_TRUSTED_PROXIES` | none: trust nobody | Comma-separated IPs and CIDRs (IPv4 and IPv6) of the reverse proxies allowed to name the client in `DASHBOARD_REAL_IP_HEADER`, and the keywords `loopback` (`127.0.0.0/8`, `::1`) and `private` (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `169.254.0.0/16`, `fc00::/7`, `fe80::/10`; not CGNAT `100.64.0.0/10`). No CIDR wider than `/8` (IPv4) or `/16` (IPv6). Unset, the client's address is the direct peer and every header is ignored. Required behind a proxy ([below](#behind-a-reverse-proxy)). Feeds the per-address sign-in limit and backoff ([dashboard.md](dashboard.md#discord-sign-in)). |
| `DASHBOARD_REAL_IP_HEADER` | `X-Forwarded-For` | The header a trusted proxy names the client in, case-insensitive: `X-Forwarded-For`, or a header holding one address such as `CF-Connecting-IP`, `X-Real-IP` or `True-Client-IP`. |
| `COMPOSE_PROFILES` | unset | Read by Docker Compose, not the bot. `tunnel` runs the `cloudflared` service with every compose command; its token is the file `./tunnel-token` ([dashboard.md](dashboard.md#publish-the-dashboard)). `ocr` runs the image reader ([imagetext.md](imagetext.md)). Both: `tunnel,ocr`. |

The public side (scheme, host) always comes from the base URL, never a header. The redirect URI
to register is `<DASHBOARD_BASE_URL>/auth/callback` ([dashboard.md](dashboard.md#discord-sign-in)).
No session, signing or sealing key is configured.

### Behind a reverse proxy

> **Required behind a proxy.** Without `DASHBOARD_TRUSTED_PROXIES` every client has the proxy's
> address: the per-address sign-in limit holds for all of them together, and with an `https`
> base URL the sign-in failure backoff is off (a warning at start, the health row Degraded with
> `Trusted proxies not set`).

The header is read only when the direct peer is in `DASHBOARD_TRUSTED_PROXIES`; an untrusted
peer's headers are never read. `X-Forwarded-For` (several header lines are joined in order) is
read from the right, skipping trusted addresses: the first untrusted one is the client, the
leftmost when all are trusted. Another header must hold exactly one address. Entries may carry a
port (`198.51.100.7:443`, `[2001:db8::7]:443`). A missing or malformed value leaves the peer's
address, is logged at warn (at most every 5 minutes) and turns the health row Degraded for 5
minutes; failures it carries don't count for the backoff. Start logs the trusted set and the
header at info.

Trust the proxy's own address: one IP, or the narrowest CIDR that holds it. `private` is the
fallback when that address changes (a container without a fixed IP); every host and container on
those networks can then set the header and pick the address the dashboard sees, so one of them
can dodge the backoff or have its failures counted against someone else's address. Trusting a
range lets anything in it set the header. CIDRs wider than `/8` (IPv4) or `/16` (IPv6) are
refused. `private` doesn't cover CGNAT (`100.64.0.0/10`, which Tailscale uses): add that range,
or the proxy's Tailscale address, explicitly.

| Setup | `DASHBOARD_TRUSTED_PROXIES` | `DASHBOARD_REAL_IP_HEADER` | The proxy must |
|---|---|---|---|
| Direct, no proxy | unset | unset | nothing (no proxy) |
| cloudflared on the same host | `loopback` | `CF-Connecting-IP` | pass Cloudflare's value (cloudflared does; Cloudflare's edge sets it and replaces any the client sent) |
| compose's `tunnel` profile ([dashboard.md](dashboard.md#publish-the-dashboard)) | `loopback` | `CF-Connecting-IP` | as above |
| cloudflared in Docker | its fixed IP (`172.18.0.5`); `private` only as the fallback above | `CF-Connecting-IP` | as above |
| nginx | its IP | `X-Real-IP`, or `X-Forwarded-For` | set `X-Real-IP` to `$remote_addr`, overwriting the client's copy; for `X-Forwarded-For`, append `$remote_addr` (`$proxy_add_x_forwarded_for`), never pass the client's value as its own |
| Traefik | its IP | `X-Forwarded-For` | append the peer to `X-Forwarded-For` (its default); with `forwardedHeaders.trustedIPs` unset it already drops the client's copy |

## Staff

| Setting | Default | Description |
|---|---|---|
| `access` `staff_roles` | none | The Staff group's roles ([access](access.md)). A zero or repeated ID, or the server's ID (@everyone), is an error. |

Moderators, custom groups and who holds what are set in the `access` group too. With
no staff roles, only the owner and Administrators are staff.

Who a feature skips (anti-spam, hints, the reference limit, XP) is a scope in the `access` group,
a list of groups and roles changed on the feature's page; no feature has a role list of its own.

## Log channels

Each category posts to its own channel. A category without one is not logged; an unset channel reads
*Off* on the settings page. See [logging.md](logging.md).
On the dashboard the four log channels,
`ignored_channels`, `message_log_ttl` and `member_events_ttl` are protected (logged message content
could otherwise be sent elsewhere, logging turned off, or deleted content or member history dropped
early): changing them needs `settings.protected`, the owner and Administrators by default
([access](access.md)); other staff see them.

| Setting | Default | Description |
|---|---|---|
| `modlog` `log_messages` | none | Message edits, deletes and bulk deletes. |
| `modlog` `log_members` | none | Joins and leaves. |
| `modlog` `log_member_updates` | none | Nickname, role and server avatar changes. |
| `shared` `log_mod` | none | Case posts ([cases.md](cases.md)), those for bans, unbans, kicks and timeouts done outside the bot included, and anti-spam alerts. |
| `modlog` `ignored_channels` | none | Channels whose message edits and deletes are not logged or recorded, and whose messages aren't cached; their threads and forum posts too. The log channels themselves are always ignored. |
| `modlog` `message_cache_ttl` | `1w` | How long message content stays in the cache that delete and edit logs read from ([logging.md](logging.md#message-cache)). Must be above `0`. |
| `modlog` `member_events_ttl` | `1095d` (3 years) | How long each person's joins, leaves, kicks, bans and name changes are kept ([logging.md](logging.md#member-history)). `30d` to `3650d`. Protected on the dashboard. |

`modlog` `message_log_ttl` starts at `30d` and is protected on the dashboard. It is how long recorded edits and
deletes are kept ([logging.md](logging.md#message-log)), `1d` to `90d`.

## Language

| Setting | Default | Description |
|---|---|---|
| `shared` `locale` | `en` | The server's language: one of the shipped locales' tags (`locales/locales.json`), shown on the dashboard by each language's own name. |

The server language is for text everyone reads: public replies and the bot's messages in channels,
moderation DMs and the reasons it writes to the audit log. Still English whatever it is: event log
posts, anti-spam's alerts, GitHub replies, extension announcements and `/ext`. It is also the fallback after a
reader's own language: a member's Discord language for the replies only they see (and, once
translated, a DM the bot sends because of their own command or button), a dashboard viewer's
browser languages for the dashboard's server text; a message missing in the reader's language
shows in the server's, then in English. A change applies to the next text the bot renders; text
already posted or stored keeps its language. It is protected on the dashboard, and takes one of
the shipped languages. While the stored `shared` group is invalid the server
language is English, and so is a stored language that a later version no longer ships: the bot
logs a warning at start and keeps running. See [ADR 0007](adr/0007-internationalisation.md) §2.

## Bot profile

What Discord shows of the bot, on the dashboard's General page. Everyone who meets the bot sees it;
its name, avatar and banner are set in Discord's developer portal.

| Setting | Default | Description |
|---|---|---|
| `shared` `bot_status_type` | `none` | `none`, `custom` (the text alone), `playing`, `watching`, `listening` or `competing`, which Discord puts before the text. |
| `shared` `bot_status_text` | none | The status text, up to 128 characters; required with any type but `none`. Standard emoji only: a server's custom ones show as text. |
| `shared` `bot_presence` | `online` | `online`, `idle` or `dnd` (Do not disturb). |
| `shared` `bot_description` | none | The bot's About Me, up to 400 characters, several lines. Empty: the bot never writes it, and what the developer portal has stays. |

- **The status** is sent when the bot connects and within a second of a save on the dashboard. Updates
  are 5 s apart (Discord takes 5 in 20 s); of several saves in between, only the last is sent.
- **The description** is written after a save, and at start if Discord has another one: a change made in
  the developer portal is then replaced. Clearing the setting leaves the last text in Discord. Only
  the description is sent, so nothing else of the application changes.
- **A description Discord didn't take** shows on the Overview and in `/status` with the reason
  (`Bot profile`: *Description: Refused by Discord: …*). A refusal is tried again after the next
  save of any General setting and at the next start, never by itself. After a temporary failure (Discord
  down, a rate limit, no connection) the bot also tries again by itself, after 1 minute, then twice as
  long each time up to an hour.
- All four are protected on the dashboard ([access](access.md)). While the stored `shared` group is
  invalid the bot is online without a status and doesn't write the description.

## Privacy page

The bot's public privacy policy, a [page of the dashboard](dashboard.md#privacy-page), on the General page.

| Setting | Default | Description |
|---|---|---|
| `shared` `privacy_contact` | none | Where members ask about their data: a link, an email address or a line of text (`Ask the staff on the server`), up to 200 characters. Everyone sees it. Empty: there is no privacy page. |
| `shared` `privacy_operator` | none | Who runs the bot, a person or a team, named on the page; up to 100 characters. |

Both are protected on the dashboard ([access](access.md)).

## Attachment copies

Copies of the files attached to messages in logged channels, kept so a deleted or edited message's
files stay viewable after Discord drops them ([logging.md](logging.md#attachment-copies)). Off by default.
They live in the database ([operations.md](operations.md#attachment-copies)) and need the dashboard,
the only place that shows them.

The settings are protected on the dashboard.

| Setting | Default | Valid | Description |
|---|---|---|---|
| `modlog` `attachment_copies` | `false` | `true`, `false` | Copy attachments, for the dashboard. Applies at once; turned off, the copies there stay until they run out. |
| `modlog` `attachment_uploads` | `false` | `true`, `false` | Upload a deleted message's copies [to its post in the log channel](logging.md#files-in-the-log-channel) too. Nothing removes them there. Needs `attachment_copies`. |
| `modlog` `attachment_max_size` | `8` | `1` to `25` (MB) | Larger files aren't downloaded; their row says `too_large`. The size as uploaded counts. |
| `modlog` `attachment_budget` | `20` | `1` to `500` (GB) | Room the copies may use, counted by distinct file (a file posted many times counts once). |

## Anti-spam: honeypot

| Setting | Default | Valid | Description |
|---|---|---|---|
| `antispam` `honeypot_channel` | none (off) | ID | The channel nobody should post in; threads and forum posts under it count too. |
| `antispam` `honeypot_action` | `ban` | `ban`, `softban` | `softban` bans and immediately unbans, which only deletes the author's recent messages. |
| `antispam` `honeypot_delete_messages` | `1h` | `0` to `1w`; above `0` with `softban` | Message history deleted with the ban, [what Discord leaves up](antispam.md#after-the-ban) included. `0` with `softban` is an error: that softban would delete nothing and amount to a kick. |
| `antispam` `honeypot_dm` | `true` | `true`, `false` | DM the member why, just before the ban ([antispam.md](antispam.md#the-dm)). |
| `antispam` `honeypot_notice` | `true` | `true`, `false` | Keep a notice in the honeypot channel saying what it is ([antispam.md](antispam.md#honeypot-notice)). Posted once a channel is set; off deletes it. |
| `antispam` `honeypot_notice_heading` | empty | up to 200 characters | The notice's heading. Empty: the default, in the server language. |
| `antispam` `honeypot_notice_text` | empty | up to 2000 characters, several lines | The notice's text, used as written. Empty: the default for `honeypot_action`, in the server language (`shared` `locale`). The dashboard shows both defaults as the empty field's placeholder and trims the text it sends. |
| `antispam` `honeypot_notice_image` | empty | an https URL with a dot in its host, without user info or fragment, up to 2048 characters | The notice's picture; a dead link shows none. Empty: the bot's own honeypot. |
| `antispam` `honeypot_notice_color` | empty | `#rrggbb` | The bar on the notice's left edge. Empty: none. |
| `antispam` `honeypot_notice_counter` | `true` | `true`, `false` | Show the number of bans on the notice ([antispam.md](antispam.md#the-ban-counter)). |
| `antispam` `honeypot_notice_count_start` | `0` | `0` to `1000000000` | Added to the bot's own honeypot bans in that number. |

## Anti-spam: duplicate messages

| Setting | Default | Valid | Description |
|---|---|---|---|
| `antispam` `duplicate_channels` | `3` | ≥ 2 | Distinct channels the same content must reach to trigger. |
| `antispam` `duplicate_copies` | `5` | ≥ 3 | Or how often it must be posted, in any channels; whichever comes first triggers. |
| `antispam` `duplicate_window` | `2m` | above `0` | Within how long the copies have to appear. |
| `antispam` `duplicate_min_text_length` | `20` | ≥ 1 | Normalised texts shorter than this many characters are ignored; an emoji, a channel mention and a command mention are one character each. Attachments, and texts over 1024 normalised characters, always count. |
| `antispam` `duplicate_timeout` | `1h` | `1s` to `27d23h59m` | Length of the timeout: up to a minute under Discord's 28-day maximum, so a clock slightly ahead of Discord's isn't refused. |
| `antispam` `alert_role` | none | ID | Role pinged on duplicate-spam alerts, outside shadow mode only. The ping notifies only if the role is mentionable or the bot has Mention Everyone. |

## Extensions

The `extensions` group ([extensions.md](extensions.md), *Extension list* on the dashboard) starts
at its defaults and is set with the [settings CLI](#settings-cli) or the dashboard. `/ext`,
support hints and announcements all use it.

| Setting | Default | Valid | Description |
|---|---|---|---|
| `extensions` `repositories` | none | at most 10 records; protected | The polled indexes, one record each: `url` (the index URL, `https` with a host and no user info or fragment, at most 500 characters; unique after lower-casing the scheme and host and dropping the host's trailing dot, port 443 and an empty `?`, an empty path counting as `/`; stored as typed), `source` (optional; the public GitHub repository with the extensions' source code, `owner/name` in lower case as in `github` `repositories`, for [*Recent changes*](extensions.md#recent-changes), which needs `GITHUB_TOKEN` too), `link` (`apk`, `page` or `none`: each extension's link in posts and `/ext`), `page_url` (`https` URL with a host and no user info, `{pkg}` for the package name required and outside the host, a fragment allowed, no whitespace, invisible characters, `(`, `)`, `<` or `>`, no other `{name}` placeholder; required for `link=page`). Text form: `'https://example.org/repo/index.json' source=example-org/app link=page page_url='https://example.org/ext/{pkg}'`. |
| `extensions` `content` | `all` | `all`, `hide_nsfw`, `safe_only` | `all` lists every extension and marks NSFW ones 18+; `hide_nsfw` leaves NSFW ones out; `safe_only` leaves NSFW and mixed ones out. Posts and `/ext` alike; hints ignore it. |
| `extensions` `languages` | empty: every language | codes of letters, digits and `-`, at most 20 characters each and 50 codes, separated by spaces or commas; at most 500 characters | Only extensions in one of these languages (or in all or none) are listed, in posts and by `/ext`. |
| `extensions` `interval` | `5m` | `1m` to `1d` | How often each repository is checked. Publishes between two checks are announced as one. |

Process configuration:

| Variable | Default | Description |
|---|---|---|
| `EXTREPOS_ALLOW_PRIVATE_ADDRESSES` | `false` | `true` lets indexes be fetched from private IPv4 ranges, CGNAT (`100.64.0.0/10`) and IPv6 unique local addresses (`fc00::/7`), for a repository on a private network. Loopback, link-local and the other reserved ranges stay refused. |

## Extension announcements

The `extannounce` group ([extannounce.md](extannounce.md), the *Settings* tab of *Extension announcements*) is
set with the [settings CLI](#settings-cli) or the dashboard.

| Setting | Default | Valid | Description |
|---|---|---|---|
| `extannounce` `channel` | none | text or announcement channel | The default channel: where posts of repositories without a route go. |
| `extannounce` `routes` | none | at most 10 records | Per-repository channels, one record each: `url` (a repository's index URL as in `extensions` `repositories`, compared after the same normalising; unique), `channel` (text or announcement channel; required). Text form: `'https://example.org/repo/index.json' channel=123`. A route for a URL that is no repository is ignored and shown in health. |

## Extension lookup

The `extlookup` group ([extensions.md](extensions.md#ext)) starts at its defaults and is set with
the [settings CLI](#settings-cli) or the dashboard.

| Setting | Default | Valid | Description |
|---|---|---|---|
| `extlookup` `answers` | `private` | `private`, `public` | Where `/ext` answers: only the member sees it, with [*Post here*](commands.md#post-here), or in the channel. |

## GitHub

The `github` group ([ADR 0011](adr/0011-github-issues-and-references.md))
starts at its defaults and is set with the [settings CLI](#settings-cli) or the dashboard. With no
repositories the module is off. It keeps the index of
the repositories' issues and pull requests ([github.md](github.md#index)), answers `/issue search`
from it ([github.md](github.md#search)), answers references ([github.md](github.md#references)), gives support hints
([github.md](github.md#support-hints)) and reports health. Changing a repository's `repo` (after a rename on GitHub, say) counts as
removing it and adding another: its index is deleted and the new key backfills from the start.

| Setting | Default | Valid | Description |
|---|---|---|---|
| `github` `repositories` | none | at most 10 records | Public GitHub repositories, one record each: `repo` (`owner/name` in lower case: an owner of 1 to 39 letters, digits and `-`, not starting with `-`, a name of 1 to 100 letters, digits, `.`, `_` and `-`, not only `.` and `-` and not ending in `.git`; unique), `alias` (optional, 1 to 20 lower-case letters, digits and `-`, not starting with `-`, unique: the prefix of `alias#123`), `match` (`on` or `off`: whether its open issues feed hints and `/ext`), `form_fields` (optional, at most 302 characters: up to 3 issue-form labels separated by `\|`, each 1 to 100 characters once trimmed, no control or format characters (zero-width, bidi), unique ignoring case; empty: hints match titles only), `skip_labels` (optional, *Ignored labels*, at most 509 characters: up to 10 GitHub issue labels separated by `\|`, each 1 to 50 characters once trimmed, checked like `form_fields`; an open issue with one of them, ignoring case, is tied to no extension), `site_labels` (optional, *Site problem labels*, the same limits: an issue with one of them is a [problem with the site](github.md#site-problems), not the extension). Text form: `'example-org/app' alias=app match=off; 'example-org/extensions' alias=ext match=on form_fields='Extension name\|Source' skip_labels='New extension\|Question' site_labels='Site down'`. The first repository is the default for a bare `#123` and for search. |
| `github` `references` | `false` | | Reply to issue and pull request references in `reference_channels`, or in every channel. |
| `github` `reference_scope` | `selected` | `all`, `selected` | Where references are answered: in every channel, thread and forum post the bot may reply in, later ones included, or only in `reference_channels`. |
| `github` `reference_channels` | empty | at most 25 text, announcement or forum channels; required while `references` is on and `reference_scope` is `selected` | Where issue links are posted, their threads included. Kept but not used with `reference_scope` `all`. |
| `github` `search` | `true` | | `/issue search`; off, it answers `Off.` |
| `github` `search_answers` | `private` | `private`, `public` | Where `/issue search` answers: only the member sees it, with [*Post here*](commands.md#post-here), or in the channel. |
| `github` `embed_image` | `true` | | GitHub's card image on the compact embed (references and a picked search choice) ([github.md](github.md#replies)). |
| `github` `hints` | `off` | `off`, `trial`, `on` | Support hints; `trial` (shown as Shadow: *Issue hints: Shadow*; and `on` while the module runs in Shadow) logs would-be hints (and shows the last 5 in health), checked against the stored limits but posting and storing nothing. Members in `github.hint_exempt` (Staff by default, [access](access.md)) never get a hint. |
| `github` `hint_channels` | empty | at most 25 text or forum channels; required while `hints` is `trial` or `on` | Where hints are posted, their threads included. |
| `github` `hint_ignore` | empty | names separated by commas, at most 200 names and 1000 characters | Extension names that never trigger a hint, nor tie an issue to a publish for fixed replies. |
| `github` `hint_wait_member` | `10s` | `0s` to `1h` | After a hint, how long that member gets none, across channels; `0s` no limit. The three waits hold at once for hints already given; [limits](github.md#support-hints). |
| `github` `hint_wait_member_extension` | `6h` | `0s` to `1w` | How long until the same member gets another hint about the same extension; `0s` no limit. |
| `github` `hint_wait_channel_extension` | `2m` | `0s` to `1d` | How long until a channel gets another hint about the same extension, whoever asks; threads don't count; `0s` no limit. |
| `github` `hint_fixed_days` | `7` | `0` to `30` | How many days after its closing a hint still shows a fixed issue, once its extension has a new version, with the version to be on; `0` never ([github.md](github.md#fixed-issues)). |
| `github` `fixed` | `off` | `off`, `trial`, `on` | [Fixed replies](github.md#fixed-replies): say so where an issue came up once its fix is published; `trial` (shown as Shadow: *Fix notices: Shadow*; and `on` while the module runs in Shadow) logs and lists them without posting. |
| `github` `fixed_channels` | empty | at most 25 text, announcement or forum channels; required while `fixed` is `trial` or `on` | Where fix notices are posted, their threads included. |
| `github` `fixed_ping` | `true` | | Ping who asked, within 14 days, except members in `github.fixed_no_ping` (Staff by default, [access](access.md)). |

Process configuration (never a setting, never logged):

| Variable | Default | Description |
|---|---|---|
| `GITHUB_TOKEN` | none | A GitHub personal access token ([setup.md](setup.md#github-token)). Without one the module requests nothing, and with repositories configured it is degraded (`No GitHub token`). `/ext`'s [*Recent changes*](extensions.md#recent-changes) uses it too, with the module Off as well. |
| `GITHUB_TOKEN_FILE` | none | A file holding the token instead (a Docker secret), read once at start and trimmed. A missing, empty or unreadable file, one that isn't a regular file, or one over 4 KiB is an error. A token (from either variable) with a character outside printable ASCII (space, BOM, NUL, an inner line break) is an error. Setting both variables is an error: the bot exits with status 1. |

## Issue filing

The `filing` group ([filing.md](filing.md), [ADR 0026](adr/0026-filing-issues-from-discord.md)) has its
page at GitHub → Filing on the dashboard, where the account and its repositories
are connected too; those aren't settings, and no setting names another repository to file to.

| Setting | Default | Valid | Description |
|---|---|---|---|
| `filing` `mode` | `off` | `off`, `trusted`, `on` | Who may file issues with `/issue new` or the posted button: nobody, *Selected members* (the scope `github.filing_only`), or everyone. Off also sends nothing that waits. |
| `filing` `show_reporter` | `false` | `true` or `false` | The member's username in the issue. Issues submitted before keep what was shown. |
| `filing` `member_daily` | `5` | 1 to 20 | Issues a member may submit in 24 hours. |
| `filing` `server_hourly` | `10` | 1 to 60 | Issues filed in an hour for everyone; the rest waits. |
| `filing` `server_daily` | `50` | 1 to 300 | Issues filed in 24 hours for everyone; the rest waits. |
| `filing` `account_age` | `1d` | 0 to 365 days | Least age of the member's Discord account; 0 for any. |
| `filing` `member_age` | `0` | 0 to 365 days | Least time since the member joined; 0 for any. |
| `filing` `forms` | none | at most 50 records | The issue forms that are on, one record each: `form` (`owner/name/file.yml`, unique) and `closed_within` (`0` to `365d`: how far back closed issues are shown as [possible duplicates](filing.md#duplicates); `0`, also when left out: open ones only). Text form: `example/app/bug.yml closed_within=0; example/app/idea.yml closed_within=90d`. One of a repository that isn't connected is never offered and degrades health. |

*Can file* and *No filing limits for* on the same page are the scopes `github.filing_only` (nobody) and
`github.filing_trusted` (Staff), stored in the `access` group ([access.md](access.md#scopes-on-settings-pages)).

## Modules

The `modules` group ([ADR 0020](adr/0020-module-modes.md), [architecture.md](architecture.md#module-modes))
holds each feature module's mode, applied at the next start. Every module
starts Off. A mode is set on the feature's page on the dashboard
(`dashboard.features`, [dashboard.md](dashboard.md#modes-and-the-restart)) or with the
[settings CLI](#settings-cli) (`kei-kun settings set modules antispam shadow`). The bot reads it key
by key: a value that isn't one of its module's modes makes that module Off, and a key no module has
is ignored; both are logged at start and listed on the Overview, and never stop the bot.

| Setting | Default | Valid | Description |
|---|---|---|---|
| `modules` `mod` | `off` | `off`, `on` | Moderation: `/warn`, `/timeout`, `/ban` and the other staff commands, cases. Off, temporary bans, channel locks and lockdowns don't end; those due end at the next start with it On. |
| `modules` `modlog` | `off` | `off`, `on` | Logging: message and member logs. |
| `modules` `antispam` | `off` | `off`, `shadow`, `on` | Anti-spam; Shadow detects, records and alerts without acting ([antispam.md](antispam.md#shadow-mode)). |
| `modules` `tags` | `off` | `off`, `shadow`, `on` | Tags; On answers prefix commands and `/tag` right after the restart; Shadow logs prefix commands without answering and registers no commands ([tags.md](tags.md#modes)). |
| `modules` `autoresp` | `off` | `off`, `shadow`, `on` | Auto responses; Shadow logs each message a rule would answer and sends nothing ([autoresp.md](autoresp.md#modes)). The rules are made on the dashboard; the module has no other settings. |
| `modules` `sticky` | `off` | `off`, `shadow`, `on` | Sticky messages; Shadow logs each post that is due and sends nothing; Off leaves the posted copies ([sticky.md](sticky.md#modes)). The stickies are made on the dashboard; the module has no other settings. |
| `modules` `botmsg` | `off` | `off`, `on` | Bot messages: staff send texts and embeds as the bot ([botmsg.md](botmsg.md)). Off leaves them up. They are written on the dashboard; the module has no other settings. |
| `modules` `welcome` | `off` | `off`, `shadow`, `on` | Welcome; Shadow logs each welcome and sends nothing ([welcome.md](welcome.md#modes)). |
| `modules` `extannounce` | `off` | `off`, `shadow`, `on` | Extension announcements; Shadow renders and logs each post and sends none; a start after Off skips the backlog ([extannounce.md](extannounce.md#modes)). |
| `modules` `extlookup` | `off` | `off`, `on` | Extension lookup (`/ext`). |
| `modules` `github` | `off` | `off`, `shadow`, `on` | GitHub: issue search, references, hints and fixed replies; Shadow keeps the index and logs replies, hints and fixed replies (`on` as `trial`), with no `/issue` ([github.md](github.md#modes)). |
| `modules` `levels` | `off` | `off`, `shadow`, `on` | Levels; Shadow counts XP and logs role changes and announcements, with no `/rank`, `/leaderboard` or `/xp` ([levels.md](levels.md#modes)). On, `levels.reward_roles` turns the role changes on and `levels.announce` the announcements. |
| `modules` `emoji` | `off` | `off`, `on` | Emoji: `/emoji`, *Add emoji*, `/emoji-manage`, `/suggest-emoji`, `/emojis`, the Emoji page, and the count of each emoji's uses ([emoji.md](emoji.md)). The bot's invite asks for Create Expressions, Manage Expressions and Create Polls for it ([setup.md](setup.md#permissions)). |
| `modules` `reports` | `off` | `off`, `on` | Reports: `/report` and *Report to staff* ([reports.md](reports.md)). |
| `modules` `quotes` | `off` | `off`, `on` | Quotes: *Quote* and `/quotes` ([quotes.md](quotes.md)). Off leaves the quotes up. |
| `modules` `starboard` | `off` | `off`, `shadow`, `on` | Starboard; Shadow counts the stars and logs what it would post ([starboard.md](starboard.md#modes)). Off leaves the posts up. |

The rows follow the group's order on the page; the help texts are the dashboard's. What a module in Shadow
would have done is listed on the dashboard for 14 days ([shadowlog.md](shadowlog.md)); that has no settings.

## Tags

The `tags` group ([tags.md](tags.md)) starts at its defaults and is set
with the [settings CLI](#settings-cli) or the dashboard.

| Setting | Default | Valid | Description |
|---|---|---|---|
| `tags` `prefix` | `!` | at most 5 prefixes of at most 5 characters, separated by spaces (`! ?`); empty: off | *Prefixes*. Each starts a tag call in a message (`!cf`, `?cf`), and a [saved command](commands.md#saved-commands). |
| `tags` `cooldown` | `5s` | `0s` to `10m` | A channel's quiet time after a tag is posted there; `/tag` answers ephemerally during it. |
| `tags` `reply_ping` | `true` | | *Ping members*. A prefix command pings the author of the message it replies to and the first 3 members it mentions; never a bot, a webhook, a system message or the caller. Off: no ping, and no mention added. |

## Moderation

The `mod` group ([cases.md](cases.md#cases-and-the-audit-log)) starts at its
defaults and is set with the [settings CLI](#settings-cli) or the dashboard.

| Setting | Default | Valid | Description |
|---|---|---|---|
| `mod` `native_cases` | `true` | | *Cases from Discord*. A ban, unban, kick or timeout done outside the bot opens a case, posted to the mod log. Off, `modlog` posts them without a case. |
| `mod` `saved_commands` | none | at most 25 records; protected | *[Saved commands](commands.md#saved-commands)*, one record each: `name` (1 to 32 characters, no white space; unique without case), `command` (`warn`, `timeout` or `kick`), `duration` (`1m` to `27d23h59m`; only for `timeout`), `reason` (up to 512 characters, one line; required for `warn`) and `roles` (at most 25 role IDs; none: only who may use the slash command). Text form: `calm command=timeout duration=10m reason='Calm down.' roles='123 456'`. On the dashboard a change also needs `mod.warn`, `mod.timeout` and `mod.kick`; the CLI checks no capability. |
| `mod` `saved_reasons` | none | at most 25 records | *[Saved reasons](commands.md#saved-reasons)*, one record each: `name` (1 to 32 characters, spaces allowed; unique without case) and `reason` (1 to 512 characters, one line). Text form: `'Off topic' reason='Please stay on topic.'` |

## Emoji

The `emoji` group ([emoji.md](emoji.md#settings-and-modes)) starts at
its defaults and is set with the [settings CLI](#settings-cli) or the dashboard.

| Setting | Default | Valid | Description |
|---|---|---|---|
| `emoji` `seventv` | `true` | | 7TV: `/emoji 7tv`, its autocomplete, 7TV links and the dashboard's Search. Off: `Off.`. |
| `emoji` `bttv` | `true` | | BTTV links. Off: `Off.`. |
| `emoji` `vote_channel` | none | a text channel | *Vote channel*. Where [votes](emoji.md#votes) are posted. Members can [suggest emoji](emoji.md#suggestions) while one is set. Unset: `/suggest-emoji` answers `Off.` and no vote starts. |

## Welcome

The `welcome` group ([welcome.md](welcome.md)) starts at its defaults and is set with the
[settings CLI](#settings-cli) or the dashboard.

| Setting | Default | Valid | Description |
|---|---|---|---|
| `welcome` `channel` | none | text or announcement channel | Where new members are welcomed. Nothing is posted without one. |
| `welcome` `tag` | none | at most 32 characters | The name or an alias of the [tag](tags.md) that is the message. A name no tag has is shown in health. |

## Reports

The `reports` group ([reports.md](reports.md#setting-up)) starts at
its defaults and is set with the [settings CLI](#settings-cli) or the dashboard.

| Setting | Default | Valid | Description |
|---|---|---|---|
| `reports` `channel` | none | a text channel; protected | Where reports are posted. Whoever can read it sees who reported. None, or one @everyone can read: no report is sent. |
| `reports` `role` | none | | *Ping role*. Pinged by a new post, at most once in 5 minutes. |

## Quotes

The `quotes` group ([quotes.md](quotes.md)) starts at its defaults and is set with the [settings CLI](#settings-cli) or
the dashboard.

| Setting | Default | Valid | Description |
|---|---|---|---|
| `quotes` `exempt_channels` | none | at most 25 | *Ignored channels*. Nothing is quoted there, nor in their threads. |

## Starboard

The `starboard` group ([starboard.md](starboard.md#setting-up)) starts at its defaults and is set with the
[settings CLI](#settings-cli) or the dashboard.

| Setting | Default | Valid | Description |
|---|---|---|---|
| `starboard` `channel` | none | text or announcement channel | Where messages with enough ⭐ are shown. Nothing is posted without one. |
| `starboard` `stars_needed` | `5` | 1 to 50 | *Stars needed*. For new posts. |
| `starboard` `ignored_channels` | none | at most 25 | *Ignored channels*. Nothing is shown from them, nor from their threads. |

## Levels

The `levels` group ([levels.md](levels.md), [ADR 0015](adr/0015-levels.md))
starts at its defaults and is set with the [settings CLI](#settings-cli) or the dashboard.
The module counts and saves XP ([levels.md](levels.md#earning-xp)), gives reward roles
([levels.md](levels.md#role-rewards)), announces level-ups ([levels.md](levels.md#announcements))
and reports health.

| Setting | Default | Valid | Description |
|---|---|---|---|
| `levels` `cooldown` | `1m` | `10s` to `1h` | Time before a member's next message earns XP. |
| `levels` `xp_min` | `15` | `1` to `1000` | Smallest award; each award is a random whole number from `xp_min` to `xp_max`. |
| `levels` `xp_max` | `25` | `1` to `1000`, at least `xp_min` | Largest award. |
| `levels` `reward_roles` | `false` | | *Give reward roles*: whether reward roles are given and taken. Turning it on changes roles from then on; a resync gives them to members who have the level already. Announcements don't depend on it. No effect in Shadow, where role changes are logged. |
| `levels` `reward_mode` | `stack` | `stack`, `replace` | `stack`: a member holds the reward roles of every level reached; `replace`: only those of the highest rewarded level reached. |
| `levels` `exempt_channels` | empty | at most 25 text, announcement, forum, voice or stage channels | Messages there earn no XP, nor in their threads. Members who earn none are the scope `levels.no_xp` ([access](access.md)). |
| `levels` `announce` | `off` | `off`, `here`, `channel` | Level-up announcements: none, in the channel (or thread) where the member's award reached the level, or in `announce_channel`. Each pings only the member. |
| `levels` `announce_channel` | none | a text or announcement channel; required when `announce` is `channel` | Where level-ups are posted in `channel` mode. |
| `levels` `rank_answers` | `private` | `private`, `public` | Where `/rank` answers: only the member sees it, with [*Post here*](commands.md#post-here), or in the channel. |
| `levels` `leaderboard_answers` | `private` | `private`, `public` | The same for `/leaderboard`. |

## Tests only

Read by the test suite, never by the bot. `make test-db` sets them.

| Variable | Description |
|---|---|
| `KEIKUN_TEST_DATABASE_URL` | Postgres server for integration tests. Each test gets its own schema there (`internal/testdb`). Unset: database tests skip. |
| `KEIKUN_TEST_DB_REQUIRED` | Non-empty: database tests fail instead of skipping when `KEIKUN_TEST_DATABASE_URL` is unset. CI sets it. |
| `KEIKUN_TEST_CMARK_REQUIRED` | Non-empty: tests that render with `cmark-gfm` fail instead of skipping without it. CI sets it. |
| `KEIKUN_TEST_MIXTURES` | How many texts `TestMixtures` of `internal/github/issueform` writes (default 3000). |
| `KEIKUN_TEST_PG_IMAGE` | Image `scripts/test-db.sh` runs (default: the version `compose.yaml` pins). |
