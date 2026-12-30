# Architecture

kei-kun is one Go binary (`cmd/kei-kun`). It talks to Discord's gateway and REST API through
[disgo](https://github.com/disgoorg/disgo) and keeps its state in Postgres. It serves one server, the stored
[binding](#server-binding).

This page is what no other page says: how the process starts and stops, how the packages are layered, and how the
host runs the modules. What a feature does is on that feature's page. Why it is built this way is in the
[ADRs](adr/README.md). How to write a module is in [development.md](development.md#writing-a-module).

## Process

On start, `cmd/kei-kun/main.go`:

1. reads and validates the process configuration from the environment ([configuration.md](configuration.md));
   any error exits with status 1;
2. sets up the log (JSON or text on stdout) and removes a [health report](#health-check) left by the previous run;
3. connects to Postgres, retrying once a second for up to a minute, and applies the migrations in the binary;
   reads the binding (`binding.Store.Load`), none being unbound. A set `GUILD_ID` chooses no server, but with none bound
   it ends the start ([Server binding](#server-binding));
4. builds the disgo client. Its intents are Guilds, Guild Members, Guild Messages, Guild Message Reactions, Message
   Content, Guild Moderation and Guild Expressions. It caches guilds, channels, roles, emoji and members; the bound server's members are requested on connect.
   disgo's message cache is off, since `modlog` keeps its own in Postgres. The [guard](#server-binding) is the
   client's first listener and the bot's presence the second;
   - **unbound (setup mode)**: runs the setup host until the bot is added to a server. It holds the guard,
     `healthcheck` and, with the dashboard on, the dashboard's setup variant; without it, the setup link goes to
     the log. No settings are loaded and no feature is built. Once a server is bound, the setup host shuts down
     and the start goes on with the same client and gateway. If it doesn't shut down in time the start fails, so
     two hosts are never live;
   logs `binding: server` with its `guild_id`, then registers the [settings](#settings) groups
   (`shared`, `access`, `modules`, `antispam`, `modlog`, `extensions`, `extannounce`, `extlookup`, `github`, `filing`, `tags`, `levels`, `mod`, `emoji`, `reports`, `quotes`, `starboard`, `updates`) with the registry for the bound server, storing the
   defaults of a group that has no row yet;
5. builds the shared services and the modules, each with its settings and the parts of the Discord client it uses. A
   feature that is Off, or whose settings are invalid in the database, is replaced by a stand-in ([Module
   modes](#module-modes));
6. registers the modules on the full [host](#the-module-host), sets the order of the message chain, and adds the host
   as the client's last listener;
7. starts the host and opens the gateway unless setup mode did. The slash commands are registered once Discord has sent
   the server; a refusal is Degraded and doesn't end the start;
8. runs until SIGINT or SIGTERM, then shuts down.

A failure in a step ends the process with status 1. A signal during the start is a clean stop. A second signal
kills the process. A gateway that doesn't open is left to `gwwatch`, which restarts the process when the bot hasn't
been connected for 5 minutes and Discord can be reached.

The subcommands (`access`, `bind`, `healthcheck`, `invite`, `levels`, `settings`, `tags`, `unbind`) run none of this: they do
their one job and exit. Those that need the database connect once. Only `bind` migrates it.

### Shutdown budget

Each step of the shutdown has its own budget (`cmd/kei-kun/main.go`), together inside the 25 s compose allows
([ADR 0014](adr/0014-action-queue.md) §6):

| Step | Budget |
|---|---|
| Gateway close | 5 s |
| Host: events, interactions and jobs in progress, then every module's `Drain` | 10 s; 0.5 s more for a `Drain` that ignores its deadline |
| `shadowlog.Close` (1 s at most), then `logpost.Close` | 5 s |
| REST client close | 2 s |
| **Total** | **22 s**, 3 s under the limit |

A new shutdown step takes its time from this table and changes ADR 0014 §6 with it; the total stays at or under 22 s.
The setup host has the same 10 s. Closing the database pool comes last and has no budget: by then nothing uses it.

Docker kills a container it stops after 25 s. A restart the bot asks for itself has nobody to do that, so the bot
ends its own process 30 s after the request.

## Layers

| Layer | Packages | May import |
|---|---|---|
| Wiring | `cmd/kei-kun` | everything; the only place that knows every feature |
| Host | `internal/host` | shared packages |
| Editors | `dashboard`, `settingsapi`, `settingscli`, `access/accessapi` | shared packages |
| Features | see [Packages](#packages) | shared packages, never another feature |
| Shared | see [Packages](#packages) | other shared packages, never a feature |

The linter enforces this (`.golangci.yml`, depguard). Only `cmd/kei-kun` and tests import the host, the editors and the
binding. Only `cmd/kei-kun` and `access/accessapi` import the access service: the others ask it through interfaces they declare. A new
feature adds itself to the rule `features-independent`.

**Features don't depend on each other**, data included ([ADR 0003](adr/0003-module-architecture.md) §4): no import, no
other feature handed in by `main`, and no reading of another feature's tables, settings or state. What two features
need moves to a shared package named for what it provides. Grab-bag names (`util`, `common`, `helpers`) are refused.
Where one feature has to know something of another, `main` hands it a small shared interface. There are few of these,
listed in ADR 0003; for example `autoresp` and `welcome` read the tags through `tagtext`.

A feature reaches Discord only through small interfaces it declares itself, given to its `New`.

## Packages

All are under `internal/` unless the name says otherwise. Packages only their parent can
import aren't listed: the generated queries (`<package>/internal/queries`) and `extindex/internal/search`.

**Commands**

| Package | What it is |
|---|---|
| `cmd/kei-kun` | The bot: start and shutdown, wiring of every module, and the subcommands. |
| `cmd/i18ngen` | Build tool: writes the message accessors and checks the catalogs ([Messages](development.md#messages)). |
| `cmd/handlercheck` | Build tool: runs the project's own static checks as a `go vet` tool ([Static checks](development.md#static-checks)). |

**Features**

| Package | What it does |
|---|---|
| `antispam` | Acts on posts in the honeypot channel and on the same message posted in several channels or several times ([antispam.md](antispam.md)). |
| `autoresp` | Answers messages that match a rule ([autoresp.md](autoresp.md)). |
| `botmsg` | Posts what staff write on the dashboard, and edits and deletes it ([botmsg.md](botmsg.md)). |
| `cmdsync` | Registers the slash and message commands with Discord. |
| `emoji` | Adds and manages the server's emoji, takes members' suggestions, runs the votes on them, counts how often each emoji is used, and lists the most used ([emoji.md](emoji.md)). |
| `extannounce` | Posts updates of extensions to channels ([extannounce.md](extannounce.md)). |
| `extlookup` | Answers `/ext` from the extension index, and an extension's recent changes from GitHub ([extensions.md](extensions.md#ext)). |
| `github` | Indexes GitHub issues, answers references and searches, gives hints ([github.md](github.md)). |
| `github/filing` | `github`'s other half: files issues from Discord ([filing.md](filing.md)). |
| `github/issueform` | Reads GitHub's issue forms and lays them out as Discord modals. |
| `healthcheck` | Writes the health file and reads it for the container's probe ([Health check](#health-check)). |
| `levels` | Counts XP, gives reward roles and draws rank cards ([levels.md](levels.md)). |
| `mod` | The moderation commands, saved commands, temporary bans and channel locks ([commands.md](commands.md), [channels.md](channels.md)). |
| `modlog` | Caches messages and logs what happens in the server ([logging.md](logging.md)). |
| `quotes` | Posts members' messages as pictures ([quotes.md](quotes.md)). |
| `reports` | Posts members' reports to staff ([reports.md](reports.md)). |
| `starboard` | Shows the messages and quotes with enough ⭐, or reactions with any emoji, in one channel ([starboard.md](starboard.md)). |
| `status` | Answers `/status`. |
| `sticky` | Keeps a message at the bottom of a channel ([sticky.md](sticky.md)). |
| `updates` | Keeps the posts staff write in the status channel ([updates.md](updates.md)). |
| `welcome` | Posts a tag for each new member ([welcome.md](welcome.md)). |
| `tags` | Posts stored texts by name ([tags.md](tags.md)). |
| `tags/carltags`, `tags/tagdate` | `tags`' readers of Carl-bot's tags and of date formats. |

**Shared services** hold state or run jobs:

| Package | What it does |
|---|---|
| `access` | Decides who may do what ([access.md](access.md)). |
| `avatars` | Fetches members' avatars and custom emoji for the cards ([cards.md](cards.md#avatars-and-emoji)). |
| `banlock` | Holds a user's ban lock for `mod` and `antispam`. |
| `binding` | Stores the one server the bot serves and leaves all others ([Server binding](#server-binding)). |
| `botprofile` | Keeps the bot's status, activity and description as the settings say. |
| `card` | Draws the cards, two at a time ([cards.md](cards.md)). |
| `cardlook` | Stores how the server's cards look ([cards.md](cards.md)). |
| `cases` | Numbers and stores moderation cases, posts them and sends members their DMs ([cases.md](cases.md)). |
| `extindex` | Polls the extension repositories and keeps their packages and changes ([extensions.md](extensions.md)). |
| `extissues` | Holds the open and recently fixed issues and site problems of each extension, and the extensions removed because of one, published by `github`. |
| `extstatus` | Holds the status updates that are up, by extension and name, published by `updates`, whether support hints answer, and which member was told of which one last. |
| `githubapi` | The client for GitHub's API with `GITHUB_TOKEN`: its queues, limits and the token's state ([github.md](github.md#fetching)). |
| `gwwatch` | Restarts the process when the gateway stays away though Discord can be reached, and spaces out the logins. |
| `imagetext` | Has the text in images read by the image reader, and reads the start of log files itself ([imagetext.md](imagetext.md)). |
| `logpost` | Queues and sends posts to the log channels ([logging.md](logging.md#posting)). |
| `modes` | Stores each feature's last run and gives Shadow its write-refusing Discord clients. |
| `people` | Finds the name and avatar of a user ID for the dashboard. |
| `permissions` | Compares the bot's permissions with what the modules need, and builds the invite links. |
| `posthere` | The *Post here* button that puts a private answer in the channel ([commands.md](commands.md#post-here)). |
| `privacy` | Writes the public privacy page ([dashboard.md](dashboard.md#privacy-page)). |
| `restlimit` | Holds every Discord call while Discord says to wait. |
| `secrets` | Stores credentials an administrator connected, encrypted. |
| `settings` | Describes, checks and stores the settings groups ([Settings](#settings)). |
| `shadowlog` | Stores what features would have done in Shadow ([shadowlog.md](shadowlog.md)). |

**Shared code** without state of its own:

| Package | What it does |
|---|---|
| `core` | The contract between modules and the host: `Module`, its optional interfaces, and the types they use. |
| `actionq` | A bounded queue with workers, for a module's Discord calls. |
| `addrfilter` | Refuses connections to private and reserved IP addresses. |
| `answer` | Answers an interaction with a message only its user sees. |
| `apicli` | The CLI over the dashboard's API: the table of commands made from the routes, and the client that runs them. |
| `auditlog` | Reads bans, unbans, kicks and timeouts from Discord's audit log entries. |
| `carl` | Reads Carl-bot's exports, for the imports. |
| `cdnfetch` | Downloads attachments and custom emoji from Discord's two CDN hosts. |
| `clisock` | The Unix socket between the running bot and the CLI: who may listen and connect. |
| `db` | The connection pool, the migrations, transactions, and the time limits for reads and handlers. |
| `discorderr` | Tells what a failed Discord call means: refused, rate limited, or perhaps done. |
| `discordfmt` | Escapes, cuts and formats text for Discord. |
| `dropnote` | Collects dropped work so staff get one notice for a period. |
| `duration` | Reads and writes durations such as `1d12h`. |
| `extmatch` | Finds extension names in free text. |
| `failtext` | Turns a stored failure reason into a message. |
| `githubapi/ghhttp` | What `githubapi` and `github/filing`'s client share. |
| `gwext` | Adjusts disgo's gateway handlers: one event for a bulk delete, and caches that follow a reconnect. |
| `httpbody` | Reads a response body up to a size limit, decompressed bytes counted. |
| `i18n` | Loads the message catalogs and picks the language of each output. |
| `memsize` | Estimates how much memory a value holds. |
| `msgfmt` | Parses and renders the ICU message format. |
| `msgtext` | Reads a message's text as Discord shows it, spoilers covered ([cards.md](cards.md#quotes)), and swaps the custom emoji in one. |
| `outbound` | Builds the HTTP clients for fetching from the web. |
| `ownpost` | Sends the bot's own messages for modules that keep them: the call and its timeout, the nonce, and the look for a post without an answer. |
| `pickers` | Lists the channels a dashboard viewer may see, says which they may write in, and lists the server's roles. |
| `readback` | Reads back once whether a ban, a timeout or their end without a clear answer was done, for `mod` and `antispam`. |
| `redact` | Removes secrets from the log. |
| `reply` | What modules that post messages share: texts and embeds as Discord takes them, cooldowns, pauses, names after a prefix. |
| `tagtext` | How other features read the tags. |
| `webapi` | The contract between the dashboard and the sections that add pages to it. |
| `locales` (repository root) | The message catalogs, embedded in the binary. |

**Editors** change settings for an administrator:

| Package | What it does |
|---|---|
| `dashboard` | The dashboard's server ([Dashboard](#dashboard)). |
| `settingsapi` | The dashboard's settings routes. |
| `access/accessapi` | The dashboard's Access page routes. |
| `settingscli` | `kei-kun settings`. |

**The host, checks and test helpers**

| Package | What it does |
|---|---|
| `host` | Runs the modules ([The module host](#the-module-host)). |
| `handlercheck` | The static check that `cmd/handlercheck` runs. |
| `testdb` | A migrated database for each test. |
| `discordtest` | A fake of Discord's REST API with a real client around it. |
| `healthtest` | Compares a module's health reports with its golden file. |
| `goldentest` | Compares a test's output with a file in its package's testdata. |
| `clocktest` | A clock that moves only when a test moves it. |
| `logtest` | Keeps what a test's code logs, as records or as text. |
| `i18n/i18ntest`, `settings/settingstest` | The message catalog; a settings group's texts, and a settings source a test changes. |
| `access/accesstest`, `cases/casestest`, `extindex/extindextest`, `people/peopletest`, `posthere/postheretest`, `shadowlog/shadowlogtest` | Test helpers of the package they are in. |

## The module host

A module has a name and any of the optional interfaces in `core`; the host finds them by type and runs them. The
interfaces are listed in [development.md](development.md#writing-a-module).

disgo calls its listeners one after another, on the gateway's own loop. So the host never blocks there: it only sorts
each event into a queue.

```
Discord gateway ──> disgo (listeners run on the gateway loop, in order)
                      └──> host.OnEvent    drops other servers' events, never blocks
                             ├──> module shards     per subscriber: shard hash(key), bounded queue
                             ├──> chain shards      new messages, by author: steps in order
                             └──> router            interactions, one goroutine each
```

- **Shards.** A module that listens to events has 8 worker goroutines, each with its own queue. Events with the same
  key (a channel, a user) go to the same worker, so they run in order, one at a time. An event without a key goes to
  any of them.
- **Bounds.** A module's queues hold at most 10,000 events and 24 MiB together, by `memsize`'s estimate; a module may
  ask for less (`core.Limited`). When a queue is full the new event is dropped for that module only. The drop is
  counted, logged at most once a minute, and shows in the module's health. The last quarter of a queue is kept for
  events other than new and edited messages and reactions, so a flood of those can't push out deletes and member events
  ([ADR 0014](adr/0014-action-queue.md) G9). A module that is a `core.DropObserver` is told what it missed.
- **Time limits.** A call has 30 s from when its turn comes, unless the module sets another limit. Its database
  statements have 2 s together ([Database](#database)). Every call runs under `recover`: a panic or an error is logged
  once and counted in the module's health.
- **The message chain.** Modules that act on messages (`core.Trigger`) run one after another for each new message:
  `antispam`, `mod` (saved commands), `tags`, `autoresp`, `github`, `imagetext`, `emoji` (counts), `levels`. A step that answers the
  message claims it, or its text alone, and later steps see that. `Drop` ends the chain. Modules that only watch messages (`modlog`,
  `sticky`) get every message beside the chain, dropped ones too, in no fixed order to it.
- **Jobs.** The host runs each background job until shutdown. One that fails or panics is started again after 1 s, then 2 s, up
  to a minute.
- **Interactions.** Each command, button, select and modal runs in its own goroutine. When a handler fails before it
  answered, the host answers for it. A button nobody handles any more gets `Expired.`
- **The access gate** ([ADR 0018](adr/0018-access-control.md) §1) is closed by default. Every command path and every
  component names the capability it needs, or says that it is public. The host checks it before the handler runs, on
  every press of a button as well. A refused member reads `Not allowed.`, or `Missing: <permission>.` when only a
  Discord permission is missing.
- **Registration fails at start**, not at the first event, for a command path no handler takes, a path or component
  without a capability, an event the client has no intent for, or a chain step left out of the chain.
- **Health.** The host asks each module for a report (2 s at most), adds what it measures itself, and sets the
  state. `/status`, the dashboard and the health file show the same report.
- **Shutdown.** The host takes no new events, ends the jobs and lets the queues run dry. At the deadline it drops what is
  left and says so in the log. Then it calls each module's `Drain`, all at once, so that queued Discord calls still go
  out.

The setup host has no server: it refuses modules with commands, listeners or a chain step.

## Dashboard

With `DASHBOARD_BASE_URL` set, the module `dashboard` serves the web app and its API from the bot's process
([ADR 0006](adr/0006-dashboard-web-foundation.md)). What it serves, who may see what and its limits are in
[dashboard.md](dashboard.md).

A request passes, in this order: panic recovery, security headers, the check of the host name, the request log, the
time and body limits. Under `/api` these follow: the session, the CSRF token for a change, the member's rate limit, the
access check when it is due, the section's capability, the route's capability. After a change its audit row is
written.

Each feature adds its pages as a section (`webapi.Provider`), which `main` lists in the order of the navigation. Its
routes are under `/api/m/<name>/`. Routes are closed by default like commands: `dashboard.New` fails for a route without
a capability. A problem of the dashboard never makes the bot unhealthy, and moderation never depends on it.

**The CLI's socket** ([ADR 0043](adr/0043-local-api.md)). The module serves the same routes on a Unix socket too, with or without
`DASHBOARD_BASE_URL`, for commands run in the bot's container. They have a mux of their own (`dashboard/local.go`), which only the
socket's listener serves. Its gate wants no session: the bot acts, or the member the header `Kei-Kun-By` names, with their rights now.
The [commands](cli.md) are made from the mounted routes (`apicli`): the bot serves their table, and the command line,
which knows no feature, turns arguments into a request by it.

## Permissions

A module that calls Discord declares the server permissions it needs (`core.Permissioned`,
[ADR 0009](adr/0009-required-permissions.md)), also those another module declares too. The table of them all is in
[setup.md](setup.md#permissions).

- **The invite link** asks for the permissions of every module, whatever their modes. So it never changes with the
  settings, and `kei-kun invite` can build it without starting the bot.
- **The check** (`permissions`) compares what the bot's roles and `@everyone` grant with what the running modules need, from the
  gateway's caches, each time health is read. What is missing is Degraded and names the bot's role: the invite link
  doesn't change the role of a bot in the server. It looks at the server's roles only; a
  channel's own overwrites aren't part of it.
- **Commands** are registered once Discord has sent the server after a start, and again when they changed or the bot was added
  again. A failed try is made again until it lands. If the bot isn't in the server or lacks the scope, the row *Commands* says so and carries the link.

## Health check

`kei-kun healthcheck` is the container's probe. The image has no shell and no HTTP client, and the dashboard's port is
optional, so the probe reads a file. The module `healthcheck` writes it every 15 s to `HEALTH_FILE`, whole, so it is
never read half-written. The probe is unhealthy when:

- there is no report: the bot is still starting, or it stopped;
- the report is over a minute old, or dated in the future;
- the gateway isn't connected;
- a module is Down, for example `modlog` when the message cache can't be read. Degraded counts as healthy.

A report that can't be written is logged, and the bot runs on. Compose runs the container read-only with a tmpfs on
`/tmp`, where the report lives.

Docker only marks the container unhealthy. Don't add something that restarts it for that: during an outage of Discord a
restart cures nothing, and each one logs in again and registers the commands again.

## Server binding

The bot serves one server, stored in the database ([ADR 0012](adr/0012-server-binding.md)). While none is stored, the
bot binds to the first server it is added to; it leaves every other one, then and later.

- **The guard** (`binding.Guard`) is the client's first listener. It notes which servers the bot joined and left, and
  its job does the rest, so nothing waits on the gateway's loop. One guard runs on the setup host and then on the
  full host.
- **Public Bot must be off.** Before it binds, the guard asks Discord whether anyone could add the bot, and binds only
  while the answer is no. A server joined before the first such answer, or while Public Bot was on, is left. This way a
  stranger can't take an unbound bot. The check runs at start, every minute, and again right before each bind.
- **By hand.** `kei-kun bind <server ID>` stores the server without a join, unless one is bound or the stored settings are another
  server's; `kei-kun unbind <server ID>` removes the binding ([operations.md](operations.md#running)).
- **`GUILD_ID`** is only a guard for the start. Set while no server is bound, it refuses the start, so a bot on an empty or
  wrong database doesn't leave its server. With one bound it is ignored, with a warning.
- **Members.** The guard requests the member list of the bound server at every new gateway session, when it joins and after
  an outage. Once the list is complete, it drops the cached members who weren't in it: they left while there was no
  session. No leave is reported for them. `Guard.MembersListed` tells a feature that the cache is right. A list drops nobody
  when it fails, brings nothing for 2 minutes, or isn't complete: a part missing, the bot not in it, or more members
  short of the server's count than a small allowance. It is requested again after a minute, and after longer with each failure
  in a row, up to an hour.
- **Health**: the row *Server* is never Down. It is Degraded while no server is bound, while leaving another server fails,
  and while the member list failed twice or more in a row.

## Database

Postgres 17, accessed with pgx v5. Compose and the tests pin one exact version. The schema is in
`internal/db/migrations/*.sql`, one numbered sequence in the binary, applied with goose at start. The files are the
reference: each names its owner and says what its tables are for.

- **Never edit a migration that is on `main`.** A change is a new numbered file.
- **One migrator at a time.** `db.Migrate` takes a lock for its schema. A second process waits up to 5 minutes for
  it, then gives up.
- **Every table has one owner.** A migration starts with `-- owner: <package>` and creates only that package's tables.
  Queries live in the owning package; other packages ask it. `TestTableOwners` fails when a package's SQL names a table
  it doesn't own. A table whose code moved to another package is listed there (`movedTables`).
- **Queries are generated** with sqlc ([ADR 0005](adr/0005-generated-queries-with-sqlc.md)): how to write one is in
  [development.md](development.md#writing-a-query).
- **Derived values aren't stored.** A member's level comes from their XP, for example.

**Time limits.** All statements of one handler call share one deadline of 2 s, from `db.Bound`
([ADR 0014](adr/0014-action-queue.md) §3). Waiting for a connection counts. So a database that doesn't answer fails
the call in 2 s, and doesn't hold its shard for 30 s. A dashboard read runs under `db.Read`, with 2 s for each
statement. The pool has 16 connections for everything. Dashboard reads are limited only by each member's rate limit,
so many at once can still make handlers wait.

A statement that runs out of time closes its connection, and Postgres isn't told: it may still finish and commit it.
A write is one statement or one transaction, so the database stays consistent. Only what the handler posts may
be less than what was written.

The rules that hold between tables are on the page of the feature: [tag names](tags.md#names-in-the-database),
[cases and the audit log](cases.md#in-the-code), [temporary bans](commands.md#temporary-bans-in-the-code) and
[channel locks](channels.md#locks-in-the-code).

## Settings

A setting is one value per server: a channel, a role list, a switch, a limit, or a short list of records that is read
and written as one ([ADR 0004](adr/0004-settings-in-database.md) §1). Things staff add, change and remove one at a time,
such as tags, are feature data with tables of their own.

Settings come in groups. A module's group is declared next to its `Settings` struct. GitHub has two, `github` and `filing`,
and `extensions` belongs to the service `extindex`. Three more belong to
no feature: `shared` (the mod log's channel, the language, the bot's profile), `access` ([access.md](access.md)) and
`modules` ([Module modes](#module-modes)). Every key, with its default and limits, is in
[configuration.md](configuration.md). How to add one is in [development.md](development.md#writing-settings).

- **Spec.** A group's `settings.Spec` lists one field per value of its struct: the type, the key, and how the form shows
  it. This one list drives the stored document, the CLI and the dashboard's form. Titles, labels and help are
  messages in the catalog, found by the setting's key.
- **Document.** A group is stored as one JSON object: IDs as strings, durations as `"30s"` or `"1d12h"`, an unset ID as
  `null`. A key that is missing takes its default. A key no field knows is kept and logged.
- **Validation.** The limits live only in the group's `Validate`. It names the setting to change, and all problems are
  listed together, so one edit can fix them.
- **Store.** `guild_settings` holds the document and its version; `guild_settings_audit` every version written, with who
  and how. A write is one transaction: lock the row, compare the version it was based on, change it, check the
  whole document, store it with the next version. A write based on an older version is refused as a conflict. A migration that
  reshapes a group rewrites its audit rows the same way.
- **Registry.** `settings.Register` (the bot) stores the defaults of a missing row once, as revision 1
  (`via = 'seed'`), then loads the row. An invalid row gives no `Live` and its problems, for that group
  only; `settings.Unavailable` stands in for the module (Down, with the problems). `Describe` (the
  CLI) adds a group without touching the database; `Load` and `Write` never store the defaults; `Since` says when a setting took the value it has (by the history). `Group.Set` (the
  dashboard) is `Write` plus the install: the snapshot and, if the module runs, its `Live` take what
  the locked row holds, the new value or, on a conflict, the current one. A mutex per group around
  the transaction and the install keeps installs in commit order. One process writes live values.
- **Live values.** A module takes a `core.Source` and reads `Current()` once per use. A change on the dashboard so
  applies at once, without a restart.
- **Wiring.** `cmd/kei-kun` registers every group of its `settingsList` (spec, field) at
  start and passes each module its `Live` values. A group whose
  stored document is invalid leaves its modules (for `shared`: every module that takes it; for `access`: `antispam`) down as
  `settings.Unavailable`, its problems named `group.key`; the rest of the bot starts.
- **CLI.** `kei-kun settings` writes the same groups in the database, without the bot, then has a running one put the group in
  use over its [socket](#dashboard) ([configuration.md](configuration.md#settings-cli)).

## Module modes

Every feature but `cmdsync`, `healthcheck` and `status` runs in a mode, a setting in the group `modules` ([ADR 0020](adr/0020-module-modes.md)). It is Off by
default and applies at start; the dashboard offers the restart
([dashboard.md](dashboard.md#modes-and-the-restart)).

- **Off**: the module isn't built. A stand-in keeps its name, its permissions (for the invite) and its access
  declarations. It has no commands, no listeners and no pages, and its health reads Off. The exceptions are `tags`,
  `autoresp`, `sticky` and `levels`: their content can be prepared while they are Off, so they are built for their dashboard
  pages alone, on Discord clients that refuse every write.
- **Shadow**: the module does everything except write to Discord. Its Discord clients come from `modes`: reads pass, writes
  are refused, and only posts to the mod log go out. The host registers none of its commands and components, and its step in the
  message chain never claims or drops a message. What it would have done goes to the
  [shadow log](shadowlog.md). `core.Shadowable` modules have this mode: anti-spam, tags, auto responses, sticky messages, welcome, levels, starboard, GitHub and extension
  announcements.
- **On**: the module runs.

A module never gets the `bot.Client` itself, so the wrapped clients are its only way to write.

A module that ran Off or Down before is told first (`core.Resumer`), so it can catch up or skip what it missed. If that
fails it is Down for this run. After the start, one embed in the mod log names each module whose mode changed and
who changed it.

Two GitHub settings, `hints` and `fixed`, have a trial of their own while the module is On. The health report
then shows them as silent.

## Memory budget

The limit of every structure held in memory, and what it costs when full. Most sizes are **estimates** from Discord's
limits ([ADR 0014](adr/0014-action-queue.md) §7); "measured" means a scale test holds it. A new bounded structure adds
its row in the same branch. In normal use nearly all of these are close to empty.

| Structure | Limit | Worst case |
|---|---|---|
| Host: `modlog`'s shard queues | 10,000 events, 24 MiB | 26.7 MiB |
| Host: the chain's shard queues | 10,000 events, 24 MiB | 26.7 MiB |
| Host: the shard queues of `botmsg`, `cmdsync`, `levels`, `quotes`, `starboard` and `updates` | 10,000 events, 4 MiB each | 4.5 MiB each |
| Host: the shard queue of `emoji` (reactions) | 10,000 events, 2 MiB | 2.2 MiB |
| Host: `shadowlog`'s shard queues | 10,000 events, 4 MiB | ~0, its handlers wait for nothing |
| Host: interactions in progress | one goroutine each, under the command's time limit | 5 MiB |
| `antispam`: the action queue | 1000 items, 512 MiB; half of each for delete batches | 569 MiB |
| `antispam`: the duplicate `Detector` | 100,000 posts | 22 MiB |
| `antispam`: `recent`, the members acted on | 16,384 | 6 MiB |
| `antispam`: what honeypot bans may have left up | 100 messages a member, for those waiting for a ban (1000) or banned in the last minute | 2 MiB at Discord's ban rate, below 60 MiB with 16,384 bans in a minute |
| `logpost`: waiting posts | 1000 posts and 16 MiB a channel; 4 channels and one just replaced | 80 MiB |
| `logpost`: the lane for notices | 4 posts a channel, 32 KiB each | 640 KiB |
| `dropnote`: notices of dropped work | 10,000 subjects a period | 1.1 MiB, measured |
| `modlog`: members who just left, and parked entries | 1024 each | 1 MiB |
| `modlog`: files waiting to be copied, and the authors' quotas | 2000 files, 10,000 authors | 4 MiB |
| `modlog`: files being copied or served | 3 downloads of 25 MB (`attachment_max_size`; 8 MB by default) | 220 MiB, measured; 70 MiB at the default |
| `modlog`: posts waiting for their files, and the upload | 500 posts; one upload of 20 MiB at a time | 20 MiB, and 60 MiB while one is sent |
| `extindex`: one index being fetched | 32 MiB unpacked, 20,000 packages | 52 MiB |
| `extindex`: the list of extensions | 20,000 extensions, 100,000 words, 4 MiB of names | 2 MiB, measured; a page of the read 10 MiB |
| `extlookup`: the folders of recent changes read last | 200 folders of 15 changes, 10 minutes | 2 MiB |
| `extannounce`: change sets being announced | 5 of 2 MiB | 10 MiB |
| `extannounce`: posts whose list was opened last | 4 posts, 4 MiB of JSON | 14 MiB, measured; 8 MiB more while one is decoded |
| `posthere`: the cooldown, and answers with files being posted | 2000 entries; 2 answers of 4 MiB | 9 MiB |
| `githubapi`: responses being read | one REST and one GraphQL, 16 MiB unpacked each | 32 MiB |
| `github`: the issue numbers of open resyncs | 10 repositories, 500 pages of 100 | 8 MiB |
| `github`: issues looked up and not found | 1000 | 1 MiB |
| `extissues`: the extensions with their open and fixed issues | 20,000 extensions, 100,000 words; 3 open issues, 3 fixed ones and 3 site problems each | 82 MiB; 164 MiB while it is rebuilt. Measured with 10 × 50,000 issues: 30 MiB |
| `extstatus`: the status updates that are up | 50 updates of 30 extensions and 10 typed names each | 6 MiB, measured; twice that while they are read again |
| `extstatus`: who was told of which update last | 10,000 pairs of a member and an update | 2 MiB |
| `github`: the reply queue | 100 items, 1 MiB; hints at most half | 1.2 MiB |
| `github`: the limits on references | 10,000 references, 10,000 members, 1000 channels | 4 MiB |
| `github`: the limits on mentions | 10,000 members | 3 MiB |
| `github`: the limits on hints | 10,000 members, 20,000 extension entries | 5 MiB |
| `github`: matching a publish to closed issues | one matcher, 5 change sets of 2 MiB | 46 MiB, for seconds |
| `github`: mentions being told | 10,000 rows | 10 MiB |
| `github`: issue forms, and a response of the filing client | 10 repositories × 50 forms; one form parsed at a time; 16 MiB a response | 25 MiB |
| `github`: filings waiting to be told on their card | 200 | 1 MiB |
| `banlock`: ban locks | one per ban in progress | 100 KiB |
| `mod`: the saved commands' queue | 100 items, 1 MiB | 1.2 MiB |
| `mod`: the queue of purges and lock work | 64 items, 1 MiB | 1.2 MiB |
| `mod`: actions taken outside the bot | a page of 100 audit log entries | 1 MiB |
| `mod`: previews of purges and lockdowns | 50 each, for 10 minutes | 300 KiB |
| `emoji`: adds in progress | 3 images of 256 KiB | 1.2 MiB |
| `emoji`: the suggestion being worked on, until its answer is sent, and the limit | 1 image of 256 KiB, encoded once more for its answer; 1000 members | 1 MiB |
| `emoji`: a vote being started, one at a time | 1 image of 256 KiB, encoded once more | 1 MiB |
| `emoji`: the server's emoji list | 500 emoji and the managed ones | 1 MiB |
| `emoji`: the 7TV search | 256 pages; 2048 emotes a preview may show; 4 requests of 1 MiB | 7 MiB |
| `emoji`: who used which emoji today, and the uses not yet saved | 200,000 pairs | 7 MiB, measured |
| `quotes`: the cooldowns | 2000 members and channels | 0.3 MiB |
| `starboard`: messages waiting for a look or at rest, and the queue; who gave the reactions of the two being looked at | 4000 messages, 2600 items; 4000 members each | 2 MiB |
| `starboard`: the posts that are up | 10 more an hour at most, 110 bytes each, and 8 while their originals are read again | 9 MiB a year at that rate, measured; 1 MiB at 20 a day |
| `starboard`: copies of emoji, those that can't be copied, and the one being made | 2000 copies, 2000 emoji; 1 image of 256 KiB, encoded once more | 2 MiB |
| `updates`: the updates that are up or still to be removed, while their posts are compared; what was tried and waits | 50 up; three texts of 2000 units each | 1 MiB |
| `reports`: messages waiting for their form, and the limits | 50 messages, 1000 reports | 2 MiB |
| `tags`: every tag, swapped whole on a reload | 1000 tags, 11,000 names | 8 MiB; 16 MiB during a reload |
| `tags`: cooldowns and paused channels | 1000 channels each | 1 MiB |
| `tags`: the reply queue | 100 items, 1 MiB | 1.2 MiB |
| `autoresp`: the rules, swapped whole on a reload | 200 rules, 10,000 regex instructions together | 3 MiB; 6 MiB during a reload |
| `autoresp`: cooldowns and paused channels | 10,000 pairs, 1000 channels | 1 MiB |
| `autoresp`: the response queue | 100 items, 1 MiB | 1.2 MiB |
| `autoresp`: the dashboard's image and log tests | 4 of 8 MiB | 32 MiB |
| `sticky`: the stickies, their counts and the queue | 50 stickies, 100 items | 1.5 MiB |
| `welcome`: the last welcomes and the queue | 10 members, 10 items | ~0 |
| `levels`: XP not yet saved | 100,000 members, two batches | 11 MiB, measured |
| `levels`: notices of lost XP | 10,000 subjects each | 1 MiB |
| `levels`: the announcement queue | 200 items, 256 KiB; 1000 channels | 0.5 MiB |
| `levels`: the role queue | 1000 items, 1 MiB | 1.2 MiB |
| `avatars`: the cards' avatars and emoji | 8 MiB of pixels, for an hour | 8 MiB |
| `card`: fonts and backgrounds | 28 fonts, 11 MiB of backgrounds | 33 MiB (fonts measured at 22) |
| `card`, `avatars`: cards being drawn | 2 at once, 8 avatar downloads | 16 MiB |
| `levels`: a card background being decoded | one, 4 MiB and 4 megapixels | 120 MiB, measured, usually under a second |
| `imagetext`: the file being read, and the messages waiting | one of 8 MiB; 20 waiting | 24 MiB |
| `shadowlog`: entries waiting to be written | 500 for each of 9 features | 19 MiB |
| `shadowlog`: deleted messages and channels to blank | 10,000 IDs each | 1 MiB |
| `people`: looked-up users | 5000 | 1 MiB |
| `people`: member names for the search | 8 MiB | 8 MiB |
| disgo's caches: channels, roles, emoji, 50,000 members | the server's size | 50 to 100 MiB |
| **Total** | without a card background and an image being read | **1200 to 1250 MiB** |

The total needs every limit reached at once, which a real server doesn't come near. `GOMEMLIMIT` is 1200 MiB, a soft limit,
and compose's `mem_limit` is 1536 MiB ([operations.md](operations.md)). A scale test fills the action queue under these
limits, with the other rows as ballast, and checks that the process stays under `mem_limit`.
