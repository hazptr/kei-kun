# Architecture

kei-kun is one Go binary (`cmd/kei-kun`) talking to the Discord gateway and REST API through
[disgo](https://github.com/disgoorg/disgo), with its state in Postgres. It serves one guild, the stored binding
([ADR 0012](adr/0012-server-binding.md)).
Decisions behind this shape are recorded in [adr/](adr/README.md).

## Process

On start, `cmd/kei-kun/main.go`:

1. reads and validates the process configuration from the environment ([configuration.md](configuration.md));
   any error exits with status 1;
2. sets up the slog logger (JSON or text on stdout) as the process default, and removes a
   [health report](#health-check) left by the previous run;
3. connects to Postgres, retrying once a second for up to a minute, and applies the embedded goose
   migrations (`internal/db/migrations`) under the schema's migration lock, logging each one applied;
   reads the binding (`binding.Store.Load`), none being unbound;
4. builds the disgo client: intents Guilds, Guild Members, Guild Messages, Message Content, Guild
   Moderation, Guild Expressions; caches for guilds, channels, roles, emoji and members (members of the bound server are chunked on
   connect, through `binding.Guard.Chunk`); disgo's message cache is off, `modlog` keeps its own in
   Postgres; events run synchronously, with the `gwext` handlers (bulk delete, guild cache reconciled
   on READY and GUILD_DELETE); adds the [guard](#server-binding) as its first listener, then the bot's presence
   (`botprofile.Presence`), which every identify carries;
   - **unbound (setup mode)**: builds the setup host (`GuildID` 0) with the guard, `healthcheck`
     and, with the dashboard on, `dashboard.NewSetup` (static files, `/api/setup`, `/api/brand`;
     its `serve` hands the address to the full dashboard's at the handover); without the dashboard
     logs `binding: not bound` with the setup link (`invite_url`); starts it, opens the gateway
     and waits for `guard.Bound`; then shuts the setup host down (the handover; one that doesn't
     drain within 10 s ends the start, exit 1, so two hosts are never live), reads the binding
     back from the store and goes on with the bound server on the same client and gateway. No settings are loaded and no feature module is
     built until then. A signal stops the signal context (a second one kills the process), closes
     the gateway (5 s), shuts the setup host down (10 s), closes the
     REST client and the pool, and exits 0; a gateway that fails to open is left to `gwwatch`;
   logs `binding: server` with its `guild_id`, then registers the [settings](#settings) groups
   (`shared`, `access`, `modules`, `antispam`, `modlog`, `extensions`, `extannounce`, `extlookup`, `github`, `filing`, `tags`, `levels`, `mod`, `emoji`) with the registry for the bound server, storing the
   defaults of a group that has no row yet;
5. builds the services (`logpost`, `cases`, the `people` resolver, the extension index `extindex`, built
   whatever its group's state, ADR 0017 §3) and the modules (`access`, `imagetext`, `shadowlog`, `modlog`, `antispam`, `tags`, `autoresp`, `sticky`, `extannounce`, `extlookup`, `github`, `levels`, `mod`, `emoji`, `botprofile`, `status`,
   `healthcheck`, `permissions`, `cmdsync`, and `dashboard` when `DASHBOARD_BASE_URL` is set), handing each its live settings and the client's REST API, caches, gateway and
   identity it uses; a module whose settings group (or `shared`) is invalid in the database is
   replaced by `settings.Unavailable` (Down, with the problems, keeping the module's
   [permissions](#permissions)) and left out of the chain;
6. creates the full [host](#the-module-host), registers the guard and the modules (`logpost` is one
   too), declares the [message chain](#the-module-host) and adds the host as the client's listener after
   the guard;
7. starts the host (shards and jobs; this fails for a misdeclared chain), registers the host's slash
   commands as guild commands for the bound server through `cmdsync` (overwriting the set there), and
   opens the gateway unless setup mode opened it (one that fails to open is left to `gwwatch`, and
   the start goes on; `ErrGatewayAlreadyConnected` counts as opened);
   Discord refusing the commands with Missing Access or Unknown Guild (not in the server or the bot
   lacks the applications.commands scope) is one warning with the invite link and the start goes
   on, any other failure ends it ([Permissions](#permissions)). A failure in steps 4–7 after a bind
   in setup mode (no live host) closes the gateway, the REST client and the pool and exits 1; the
   next start takes the bound path. A signal in these steps is a clean stop;
8. runs until SIGINT or SIGTERM (a signal while connecting is a clean stop too), then closes the gateway
   (5 s), shuts the host down (10 s to drain the modules and then their queues, so the actions
   anti-spam's chain step queued run), writes what the shadow log still holds and closes `logpost` (5 s
   together, to send what the modules left), closes the REST client and
   the pool. Compose allows 25 s (`stop_grace_period`); the budgets are the [shutdown budget](#shutdown-budget).

Exactly one host is live at a time. `main` holds no commands or handlers and starts no goroutines
of its own: in setup mode it waits on `guard.Bound`. `kei-kun healthcheck`
runs none of this: it reads the health report and exits ([Health check](#health-check)). Nor does
`kei-kun settings`: `main` reads `DATABASE_URL`, connects once (`db.Connect`), reads the bound
server (none: `not bound (bot not added yet)`, exit 1), describes the groups and hands them to
`settingscli.Run`, the settings CLI ([Settings](#settings)), which never migrates or seeds.
`kei-kun invite` reads `DISCORD_TOKEN` and the binding (`DATABASE_URL`, one attempt) and prints the
invite link, or unbound the setup link and `not bound` on stderr ([Permissions](#permissions)).
`kei-kun bind <server ID>` reads `DATABASE_URL`, migrates and binds the server (`Store.Bind`), unless one is bound or the
stored settings are another server's (`settings.Guilds`); `kei-kun unbind <server ID>` removes the binding (`Store.Unbind`).

### Shutdown budget

Each step of the shutdown gets its own budget (`cmd/kei-kun/main.go`), inside compose's 25 s
([ADR 0014](adr/0014-action-queue.md) §6):

| Step | Budget |
|---|---|
| Gateway close | 5 s |
| Host: shards, interactions and jobs, then queues (anti-spam's actions, `tags`', `autoresp`'s and `github`'s replies, `sticky`'s posts, `Drain`, and `mod`'s purges and lock work, `levels`' last flush beside its role queue's and announcements' `Drain`, each cut by `deadline − min(5 s, remaining/2)`); a `Drainer` that ignores its deadline is given up on 0.5 s past it | 10 s (10.5 s with a stuck `Drainer`) |
| `shadowlog.Close` (1 s at most), then `logpost.Close` | 5 s |
| REST client close | 2 s |
| **Total** | **22 s** (3 s margin; 2.5 s with a stuck `Drainer`) |

A new shutdown step takes its budget from this table, changes ADR 0014 §6 with it and keeps the total
at or under 22 s. The setup host's handover and its stop use the host's 10 s. Closing the pool,
last, has no budget: `pgxpool.Pool.Close` waits for connections still checked out, and by then
every user of the pool has returned or been cut by its own budget. Docker kills a container it stops
after 25 s; a restart the bot asks for itself (the dashboard's Restart, `gwwatch`) has nobody to do that, so
`restarter` ends the process 30 s after it, with the same exit status.

## Packages

| Package | Responsibility | Depends on |
|---|---|---|
| `cmd/kei-kun` | Process config from the environment (`config.go`), the CLI's read of the binding (`bind.go`), the setup mode and the process sequence across the setup and full hosts (`setup.go`), registering the groups and handing out their live values (`settings.go`), building the services and modules, wiring the host, process lifecycle; dispatching the subcommands (`bindcli.go` has `bind`, `unbind` and what a set `GUILD_ID` does to a start; `settingscli.go` opens the database and describes the groups for `settingscli`; `invite.go` prints the invite link for `requiredPermissions`, the union of the modules' declared sets). The only place that knows every feature. | everything below |
| `cmd/i18ngen` | The message accessor generator ([Messages](development.md#messages), [ADR 0007](adr/0007-internationalisation.md) §3): reads `locales/en`, writes `messages_gen.go` into each owner package; refuses catalogs whose accessors wouldn't compile; `-check` (in `make generate-check`) fails on stale files and unused accessors. A build tool, not part of the binary. | `msgfmt`, `core`, `i18n` |
| `cmd/handlercheck` | The module's own static checks ([Static checks](development.md#static-checks)), a `go vet` tool (`unitchecker`) running its list of go/analysis passes with their configuration: today `handlercheck`, given the module's core, `actionq.Item.Drop` as a root field, the queues' `Enqueue` methods, `actionq.Queue.Drain` as blocking and the handler allow-list (`handlerAllow`, empty); and `typednil`, given `*webapi.Error` as its one exempt result type (`typedNilConfig`). `make lint` builds it into `bin/` and runs it. A build tool, not part of the binary. | `handlercheck`, `typednil`, `x/tools` |
| `internal/antispam` | Honeypot channel and cross-channel duplicate detection ([antispam.md](antispam.md)): the chain's first step (`Trigger`), with its mode as health. `access.go` declares the capability `antispam.hits` and the scope `antispam.exempt` (Staff by default): the step skips an author who is the owner, an Administrator or in the scope. `decide.go` is pure logic; `recent.go` remembers whom it acted on, so one burst gets one action (a claim holds while its action is queued or running, and is released unless Discord definitely refused the action); `queue.go` configures its `actionq` queue, whose job (`actions`) makes it a `Worker`: the chain step only decides and queues, keyed by member, and makes no Discord call (a user-installed app's owner the member cache lacks is fetched by the action, within 5 s: ADR 0014 G2); four workers, at most three of them on bans (class `ban`); 1000 actions and 512 MiB estimated (each action sized by `memsize` when anti-spam builds it, a delete joining a batch charged as it joins), delete batches low priority; a `Drainer`, its queue drained by the host after its shards; honeypot and duplicate actions name their member as the item's `Subject`, and `dropnotice.go` is the queue's `Report`: the members of dropped protected actions logged at warn and posted to the mod log as a `First` post, per period of drops at the bound and once at shutdown (ADR 0014 G5b); `antispam.go` is the module and its side effects; `settings.go` its settings, defaults and spec; `notice.go` the honeypot notice ([ADR 0021](adr/0021-honeypot-notice.md)): its job (`notice`) compares the wanted state with the applied one and queues one `notice` item at a time on the action queue (keyed by the server, low priority, route `notice`, 5 s per call), the only writer of the message and its row; the module is a `Listener` (the notice's deletes and `GuildReady`) and a `DropObserver` (a dropped delete or ready), both only marking the notice for a re-read, and the notice's status is a health field; it reaches the row and the ban count through `noticeStore` and the server locale through a consumer-side `ForServer`; `card.go` is the card it posts, pure (layout, hash, picture `honeypot.png`, drawn in `honeypot.svg`); `section.go` is the dashboard section (`Page`, a `webapi.Provider` apart from the module and served in every mode: the notice's default texts, ban count and picture for the settings page's preview; and the honeypot's hits, `hits.go`, under `antispam.hits`, read through the consumer interfaces of `PageDeps`), its wire types in `api.go`; `queries.sql` and its wrapper `queries.go` own `honeypot_hits` and `honeypot_notice`. | `core`, `settings`, `db`, `cases`, `logpost`, `discordfmt`, `discorderr`, `memsize`, `actionq`, `i18n`, `gwext`, `webapi`, `people`, `cdnfetch`, `dropnote`, `duration`, `shadowlog` |
| `internal/modlog` | Message cache, message log and event logging ([logging.md](logging.md)): a `Listener` (message events keyed by channel, member events by user, audit entries by target; for mod action names and member history rows the recently left users in memory, `left.go`, and bans and kicks parked until the target's leave, `pending.go`), a `Worker` (the hourly purge of the cache, the message log, member history and then the attachment copies neither lists, in batches; `settle` for parked mod actions) and a `Reporter` (estimated cached rows). `embeds.go` builds embeds and the bulk-delete transcript, capped at 1 MiB (pure); `memberevents.go` builds the `member_events` rows from member and audit events (pure); `pages.go` is its dashboard section, Messages (a `webapi.Provider` under `modlog.messages`, which `access.go` declares: the recorded deletes and edits, keyset pages read inside `db.Read` and named through `people`, and the logged channels; [ADR 0013](adr/0013-dashboard-history-and-actions.md) §6); `profile.go` its member profile (`GET /people/{id}`: the person and their `member_events` timeline, the leave a kick or ban caused hidden in SQL, case numbers through `Pages.Cases`, `cases.Service.Search`, one search a page; §7) and `Departed`, the store `main` gives the dashboard's member search (people who left by their folded names, and a person's newest names); `dropnote.go` is its `core.DropObserver`: the host's notice of protected events missed, logged at warn and posted to the mod log through `logpost`'s `First` lane ([logging.md](logging.md#missed-events)), its text from `locales/en/modlog.json` (English until the module gets a server locale); `modlog.go` is the module, with the channel rule (a thread judged by its parent from the channel cache) that decides both the post and the `message_log` row; `settings.go` its settings, defaults and spec; `queries.sql` and its wrapper `queries.go` own `message_cache`, `message_log`, `member_events`, `attachment_copies`, `attachment_files` and `attachment_removed`, an edit, a delete and a bulk delete each one statement that changes the cache and records the event ([ADR 0013](adr/0013-dashboard-history-and-actions.md) §6). `filestore.go` keeps the copied files in the database ([ADR 0013](adr/0013-dashboard-history-and-actions.md) §16): `attachment_files` holds each distinct file once, by its SHA-256, and whoever stores one or deletes those no stored row names does it in a transaction under one advisory lock; a file is served in parts of 1 MiB. `copies.go` fills it: `onCreate` queues a logged message's files without waiting, the `copies` job marks rows without a file failed and queues the last hour's, and three `copy-N` jobs download with `cdnfetch` within the limits of `copylimits.go`, still PNGs as WebP, and none while the database's disk is known to be nearly full; a copy lives while a cache or log row lists its file. `uploads.go` adds the copies to the post of their message's delete or edit, in the job `uploads`. `files.go` serves a copy only while the message list would show an entry with it, and removes one for good. | `core`, `settings`, `db`, `logpost`, `discordfmt`, `gwext`, `cdnfetch`, `webapi`, `people`, `cases`, `extmatch`, `auditlog`, `duration`, `i18n` |
| `internal/mod` | The moderation commands ([cases.md](cases.md)): `/case` and `/history` with its page buttons (`Interactive`, custom IDs `/mod/history/<user>/<page>`), `/reason`, `/note` and `/warn` (a warning's DM is built and sent by `cases`), each under its capability, answered ephemerally; and the channel actions ([channels.md](channels.md)): `/purge`, *Purge to here* with its Delete button (`/mod/purge/<token>`) `/slowmode`, `/lock` and `/unlock` (`channelcommands.go`), `/lockdown` with its Lock button (`/mod/lockdown/<token>`, `lockdowncommands.go`), their cores in `purge.go`, `slowmode.go`, `locks.go` and `lockdown.go` ([below](#channel-locks)), who may act where in `place.go`, the previews in `previews.go`, and the rows of `mod_channel_actions` with the purges' queue (jobs `actions` and `interrupted`, drain, health) in `channelactions.go`. `access.go` declares `mod.cases.view`, `mod.cases.edit`, `mod.warn`, `mod.timeout`, `mod.kick`, `mod.ban`, `mod.purge`, `mod.channels` and `mod.lockdown` and the scopes `mod.protected` and `mod.lock_exempt` (Staff by default, edited with `access.manage`): every command's `Caps` and the page buttons' `ComponentCaps` name one, and a target in `mod.protected` is refused (`No mod actions on this member.`), a target the cache can't resolve never acted on. `history.go` builds the history page (pure). Every action is a core, `Prepare…` and `Prepared.Run`, which its command and its dashboard route share ([Moderation actions](#moderation-actions); `cores.go`, `acts.go`, their checks in `checks.go`); `actions.go` is the commands' side, `sectionactions.go` the routes'. Temporary bans ([below](#temporary-bans)): `bans.go` is what every ban command does first (`withBan`, `settle`) and `/tempban`, `banlock.go` the ban lock, `expiry.go` the job `unban` that ends them and its health. Native cases ([below](#cases-and-the-audit-log)): `native.go` is the audit log's listener and the job `native` that reads it, `postgroups.go` the grouped posts, `settings.go` the group `mod`. Saved commands ([commands.md](commands.md#saved-commands), [ADR 0035](adr/0035-saved-commands.md)): `saved.go` is the chain step (`Trigger`, after `antispam`), which reads memory only, their own queue (job `saved-commands`, a route for kicks) and the answer; it runs the cores of `/warn`, `/timeout` (without the check of the actor's rank) and `/kick`, a warning or kick not again within a minute of such a case, and reads the prefixes through `Deps.Prefix`. Saved reasons ([commands.md](commands.md#saved-reasons)): `reasons.go` suggests them at the commands' `reason` (from memory, no call), reads the picked one's marker before the core and serves them to the dialogs (`GET /api/m/mod/reasons`). Owns `scheduled_actions`, `mod_channel_actions`, `mod_channel_locks` and `mod_audit_cursors` (`queries.sql`). `messages.go` turns results into catalog messages (`locales/en/mod.json`). Opens, reads and edits cases through `cases`. The module is also the dashboard's Moderation section, a `webapi.Provider` under `mod.cases.view` (`section.go`, wire types in `api.go`): the case list `GET /api/m/mod/cases` through `cases.Service.Search` and a case `GET /api/m/mod/cases/{n}`, each inside `Section.Read` (`main`'s `db.Read` on the pool), the people they name through `people`; the actions `PATCH /cases/{n}/reason` and `POST /members/{user}/{action}` for the nine actions about a person; the Active page's `/active/timeouts` and `/active/bans` (`activesection.go`); and the Channels and Active pages' `/channels…`, `/channel-actions…` and `/active/channels` (`channelsection.go`), a channel its viewer can't see left out or `404`. The bot's half of the target checks (its permission, the hierarchy) is `core.BotCanAct`; the caller's half uses `core.HighestRole`. | `core`, `actionq`, `auditlog`, `cases`, `db`, `logpost`, `discordfmt`, `discorderr`, `webapi`, `people`, `duration`, `i18n`, `memsize`, `reply`, `settings` |
| `internal/cmdsync` | The `cmdsync` module: registers the host's slash and message commands as guild commands for the bound server, each with `default_member_permissions` derived from the capabilities gating its paths (`Commands`: the one `Permission` of the `Required` capabilities gating its root, or every subcommand, in groups too; else unset; [ADR 0018](adr/0018-access-control.md) §6), at start (`Sync`, one try; an access refusal is a warning with the invite link, anything else fatal) and from its job `sync`, which `GuildJoin` and every `GuildReady` wake through a 1-buffered channel (three tries over a minute, on the job's context); `GuildLeave` marks the bot not in the server. Health Degraded while not registered, with the invite link while Discord refuses for want of access. | `core`, `permissions`, disgo |
| `internal/extannounce` | Extension announcements ([extannounce.md](extannounce.md), [ADR 0010](adr/0010-extension-repository-announcements.md), [ADR 0017](adr/0017-extension-index-service.md) §5). `extannounce.go` is the module: the `send` job (the handoff: up to 5 change sets of the index's log after its own cursor read per transaction, an outbox row each (a repeated change set skipped), and the cursor moved in the same transaction, past the purged IDs on an expiry; then the send, in Shadow only logged; then the daily purge of sent rows, past 30 days or the newest 500 that keep their changes) and its health. `send.go` sends the outbox through the client's REST API (`CreateMessage`): rows past 7 days dropped by the database's clock, each repository with unsent rows resolved through `extindex.Repository` (Present: rows from before its seed deleted, the rest sent to its route or the default channel; Removed: deleted; Unknown: held), then at most 5 messages and 60 s per run, oldest first per channel with a waiting channel holding back only its own rows, refused before the call when the gateway cache has the channel as another type, nonces `extannounce-<id>` with `enforce_nonce` and in-window retries of an ambiguous outcome, a channel backoff from 1 min to 1 h kept on the row with the channel that failed, the minimal-form retry and drop for a message refused as invalid (`50035`); it declares `Permissions` (`core.Permissioned`). `publish.go` holds a change set's changes in posting order. `render.go` builds the post from those a filter passes: one embed per kind, more than 25 updates as names or counts per language, a partial post with the `All changes` button in a text channel, else `changes.md` attached (cut to 1 MiB); or the minimal form; limits counted in UTF-16 code units, lines sorted by collation, names and versions escaped, text from `locales/en/extannounce.json`. `list.go` builds a page of the private list (pure), `components.go` answers its button, page buttons and menu (`Interactive`, `/extannounce/open`, `/page` and `/lang`, `core.Public`; at most two reads under one `db.Bound`, no other REST call) and `kept.go` keeps the posts opened last decoded, one read at a time. `settings.go` its settings (`channel`, `routes`) and `Validate`; `queries.sql` and `queries.go` own `extannounce_posts` and `extannounce_cursor`. It reads the index through a consumer interface (`Repository`, `Filter`, `Changes`). | `core`, `settings`, `db`, `extindex`, `discordfmt`, `discorderr`, `failtext`, `i18n`, `reply`, `shadowlog`, disgo, `x/sync`, `x/text` |
| `internal/extlookup` | `/ext` ([extensions.md](extensions.md#ext), ADR 0010 §13). `lookup.go` is the module (`Commander`, `core.Public`; no tables), `settings.go` its one setting: autocomplete through `extindex.Search` (the listed packages of the configured repositories that pass the display filters, up to 25 choices valued `id:<row id>`), the answer through `extindex.Row` and `Exact` (one package's embed, a list of up to 10, a removal, `Not found.`), private or public through `posthere`; one `db.Read` under `db.Bound`, no REST call; then, for an answer showing a listed package, the `IssueFinder` (declared here, `extissues.Service` from `main`) asked in memory for the package's open issues, the field left out when there is nothing to count. `answer.go` renders the answers (pure, within Discord's limits by construction), the package embed ending with the open issues field (ADR 0011 §10), text from `locales/en/extlookup.json`. | `core`, `settings`, `db`, `extindex`, `extissues`, `posthere`, `discordfmt`, disgo, `x/text` |
| `internal/github` | GitHub issues and references ([github.md](github.md), [ADR 0011](adr/0011-github-issues-and-references.md)); its settings, health, API client, replies, the index, the live lookup past it, `/issue search`, the open issues by extension (published to `extissues`), references, support hints with their `Dismiss` button, and fixed replies ([ADR 0027](adr/0027-fixed-replies.md)): `mentions.go` stores who waits for an issue, `fixes.go` is the job `fixes` (what closed an issue, through `closer.go`'s GraphQL query, and its publish in `extindex`'s change log), `fixmatch.go` the pure rules tying them, `fixreply.go` the message and its results, `fixasks.go` the messages naming an issue read again before a send, `fixstore.go` the wrapper of `github_mentions`, `github_asks` and `github_fixes`, `fixsection.go` the dashboard's Fixes page. `github.go` is the module: the `sync` job, the reply queue's `actions`, the `catalog` and the `fixes` job registered only with a token (`catalog` and `fixes` also only with a catalog); `Permissions` (View Channels, Send Messages, Send Messages in Threads, Embed Links, Read Message History); Degraded with repositories and no token (`GITHUB_TOKEN` or `GITHUB_TOKEN_FILE`, read by `cmd/kei-kun`), else a field per repository (state, items, backfill, last poll, failure), the rate limit, the live lookups given up and a cut catalog, Degraded while the token is rejected, hints run with an empty catalog (`Hints: no extensions`), or a repository is in any state but `ok` or failing. `access.go` declares the capability `github.dismiss` and the scopes `github.hint_exempt`, `github.reference_limit_exempt` and `github.fixed_no_ping`, Staff by default. `catalog.go` builds the open issues by extension (§8): the `catalog` job looks every 10 s, each run under a 1-minute deadline; it reads the catalog again (`Catalog`, its own interface over `extmatch` types; `extindex.Service` from `main`, bounded while read) when no map exists, 10 minutes after the last read, or when `hint_ignore` changed, building a new `extmatch` matcher only when the catalog's SHA-256 or `hint_ignore` differs; it rebuilds from the published matcher when the `match` `on` repositories, their rows' use, names or backfill start change, and after an item write that changed an open issue (the upsert counts them; a live lookup's, a resync's deletion and dropped rows count too) no sooner than 30 s or 3× the last build's time after the last build; it reads the open issues (not pull requests) of `match` `on` repositories in use 1000 at a time and keeps per held package the count and the newest 3, then publishes the snapshot to `extissues`, where the hints read it too. `resync.go` is the open resync (§5.4): `state=open` every page, after the first backfill, daily ± 1 h and at once after a `form_fields` change (recorded when it completes), open items it didn't list confirmed one by one (at most 100 a run; a run's first `404` checked against the issues list before anything is deleted), its failures backing off apart from the repository's. `refs.go` finds a message's references (§6, pure): `owner/name#123`, `alias#123`, `#123`, of repositories whose rows are in use, at most 3 distinct, skipped text (code, quotes, spoilers, masked links, URLs, mentions, emoji, timestamps) removed first. `references.go` is the chain step (`Trigger`, after every step that answers messages): skips claimed messages, always `Pass`, members' default messages and replies only, `reference_channels` and their threads (the parent from the channel cache only) or every channel (`reference_scope`), there only where the cached permissions let the bot reply, the in-memory limits first and then one `db.Bound` read of the repositories in use, the limits (`replies.go`: per channel, per reference, per member cut to the room left with members in `github.reference_limit_exempt` exempt (a member the cache can't resolve in no scope), the 1 h missing-permissions pause; in memory, bounded; given back when a reply goes out to no one), then an `actionq` queue keyed by channel (2 workers, 100 replies, 1 MiB estimated by `memsize`, 30 s each; shared with hints) whose worker resolves through `Lookup`, renders and sends, once more without `message_reference` when Discord says the member's message is gone (`discorderr.UnknownReference`), pausing the channel on `50001`/`50013` (`discorderr.MissingPermissions`), a reply or hint queued a minute or more expired by the queue (`MaxAge`), paused during a global rate limit (`Discord.Global`, `main`'s `restlimit.Limiter`) and per route on transient send failures (every `CreateMessage` observed under route `send`, which both items list); a `core.Drainer`, drained by the host; `OnMessage` gives each message to references and to hints under one `db.Bound`. `hints.go` is the hint decision (§9, pure, time a parameter): pointing at an issue (a reference of a configured repository, held or not, or a GitHub issue or pull request link of any repository in the raw content or a forum post's name), the text read (skipped text removed, a forum post's starter after the post's name), the issues picked from the catalog map (each once, newest first, at most 3) and the in-memory limits (the `hint_wait_*` settings: per member, per member and extension, and outside threads per channel and extension; bounded; given back when a hint goes out to no one). `hintreply.go` is the hints' part of the chain step and their worker: hints on or in Shadow (stored as `trial`), members' text in `hint_channels` or a thread under one (the parent and a forum post's name from the channel cache only), not in `github.hint_exempt` (a member the cache can't resolve is in no scope, so hinted; health `Member roles unknown` counts such authors for both scopes), 1 or 2 extensions named, the in-memory limits, their maps' room and the pause first, then in a thread one read of its stored limits (`github_hint_threads`: each extension once, 3 hints in all; `github_hint_dismissals`), then the reply queue (Shadow logs `would hint` and keeps the last 5 for health instead, writing no row); the worker reads the thread's limits again, sends through the references' sender (the one retry without `message_reference`, the pause) and stores one row per extension shown, with the sent message's ID, on the queue's bookkeeping context; health has the group *Hints*. `dismiss.go` is the hint's `Dismiss` button (`core.Interactive`, `/github/dismiss/<author>/<thread>`, at most 55 characters, `core.Public` at the gate): a custom ID the message carries, pressed by the author named in it or a holder of `github.dismiss` (from the caches; the one check conditional on data), is acted on; anyone else gets `Not allowed.` ephemerally; in a thread one bounded write of `github_hint_dismissals` first, then `DeferUpdateMessage` and `DeleteMessage` of the hint, an already deleted hint answering `Done.`. `lookup.go` is `Lookup` (§5), for references: the index (rows in use only), else one `Live` request when the number is past the highest held or the index is partial, 30 a minute, a 1000-entry negative cache for 10 minutes, 5 s in all; it makes an outbound request, so never from a handler or chain step (ADR 0014 §1). `token.go` is the `token_rejected` state (§3): a `401` stops syncs and live lookups, a `GET /rate_limit` probe every 15 minutes resumes them. `sync.go` is the index job (§5): every 30 s the stored repositories matched to the settings and the 7-day rule applied, then due repositories one request each in turn, round robin from settings order, under a 60 s budget: the check and its states (`ok`, `private`, `renamed`, `moved`, `not_found`, `issues_disabled`; rows used in `ok` and `renamed` only; another ID under the name drops the rows), the backfill (newest first, its cursor stored, at most 500 pages), the incremental poll (keyset paging on `since`, `rel="next"` through a burst of one `updated_at`, the first page conditional so a quiet poll is a `304` that writes nothing; its schedule in memory), lists by the stored repository ID, a refused cursor restarting the backfill once, pages over 16 MiB asked for again with smaller pages, the failure backoff on the row (a page the database refuses included), the daily purge of hint rows, and a removed `renamed` repository re-added under its `full_name` renamed in place (its items and hint rows following). Item links are built from the stored `full_name`. `formfield.go` parses one issue-form answer from a body (pure). `queries.sql` and its wrapper `queries.go` own `github_repos`, `github_items`, `github_hint_threads` and `github_hint_dismissals`. `settings.go` its settings and `Validate` (repositories as records keyed by `repo`, lower case like aliases; `form_fields` labels; the channel lists required while their feature is on). `fetch.go` is the client for `https://api.github.com` (§4): one request at a time with live lookups ahead of waiting sync requests (at most 5 in a row; a request timed out in the queue is `ErrQueued`), 30 s per sync request and 5 s per live lookup (the wait included), conditional requests, a `301` followed once and only to the request's path and query under the stored `/repositories/{id}`, `rel="next"` links checked against the request's path or its stored-ID form (canonical paths, no fragments), rate limits kept per resource with the 500 and 100 reserves and GitHub's waits (`retry-after`, none remaining; capped at 1 h), `401` as `ErrTokenRejected`, a gzip body capped at 16 MiB decompressed and decoded as a stream (through `httpbody`). No address filter: the host is fixed. `render.go` builds the replies (pure): the compact embed of a reference, the search list and the hint embed with its `Dismiss` button, every one pinging nobody, its text from GitHub one line by the text rule, defused (no mention, `@everyone`, `@here` or URL renders), escaped and cut to Discord's limits by construction. `search.go` is `/issue search` (`Commander`, `core.Public`, §7): autocomplete of repositories and of items (`<repo_id>#<number>` values), prefix matching of title words through `title_tsv` (`simple`), a number first, the `state` option, the chosen item's embed or the search list from `render.go`, private or public through `posthere`, `Off.` without search or a token; reads in one `db.Read` under `db.Bound`, rows of repositories in use only, never GitHub. | `core`, `settings`, `db`, `httpbody`, `discordfmt`, `discorderr`, `extmatch`, `memsize`, `actionq`, `extindex`, `extissues`, `failtext`, `github/filing`, `github/ghhttp`, `imagetext`, `pickers`, `posthere`, `shadowlog`, `webapi`, disgo, pgx, `x/text` |
| `internal/github/filing` | The `github` module's filing half ([filing.md](filing.md), [ADR 0026](adr/0026-filing-issues-from-discord.md)); the connected account, its repositories (targets) and their issue forms, `/issue new` and `/issue mine`, and sending what members submit. `filing.go` is the service and its job `filing`, which needs no `GITHUB_TOKEN` and runs in Shadow: the hourly check, the forms every 10 minutes, a token's revocation, dropping old drafts and texts; `client.go` the API client with the account's token (own transport, one request at a time, own limits); `check.go` what GitHub says of a token and targets; `connect.go` check, connect, change targets, disconnect and revoking; `recheck.go` the stored connection's check and the expiry notices; `forms.go` the forms' sync; `avatar.go` the account's picture as a `data:` URL; `flow.go` the commands, buttons and modals, `draft.go` the drafts, `render.go` the pages and the text to file, `modal.go` a page as a modal, `view.go` the messages; `store.go` the filings, `send.go` the job `filing-send`, `issues.go` creating an issue and looking for one, `tell.go` cards, DMs and mod log posts; `staff.go` retrying, closing and removing the text of an issue, `filings.go` the list, `blocks.go` who may not file, `button.go` the posted button; `health.go` its part of the module's health; `section.go` the routes of the module's dashboard section and `settings.go` the group `filing`. Imported by `github` and `cmd/kei-kun` only (depguard `filing-from-github`). | `core`, `db`, `settings`, `secrets`, `cases` (its DMs), `logpost`, `people`, `pickers`, `webapi`, `i18n`, `discorderr`, `discordfmt`, `duration`, `httpbody`, `outbound`, `addrfilter`, `github/ghhttp`, `github/issueform` |
| `internal/github/issueform` | GitHub's issue forms: `Parse` reads a form's YAML under bounds on nodes and text, and `Pages` lays its elements out in Discord modals within their limits; `Missing` checks a member's answers and `Write` makes the issue's title and body of them, with what they typed neutralised (`write.go`; `neutral.go`, `reading.go` and `markdown.go` the Markdown, `target.go` addresses). Pure. A leaf (depguard `issueform-leaf`). | `discordfmt`, `yaml/v3`, `goldmark` |
| `internal/github/ghhttp` | What the module's two GitHub clients share: the API's host and version, the transport, the common headers, a repository's name and how GitHub asks to wait. No state. | — |
| `internal/tags` | Tags ([tags.md](tags.md), [ADR 0016](adr/0016-tags.md)). `tags.go` is the module (jobs `index` and `actions`, drain, health, `Permissions`); `index.go` the in-memory index of every name and body, swapped whole and reloaded after each change and when `tag_state`'s version moves; `calls.go` which tag a message calls (the prefixes, longest first; the word after its name picking `rule-10` for `!rule 10`; the names `Deps.Taken` lists, those of saved commands, call none); `mentions.go` whom a call mentions and pings; `step.go` the prefix chain step, its reply queue (`actionq`: the reply under route `send`, then the call's deletion for a tag set to, under `delete`, which no item lists: `actionq.Attempt` skips it while paused) and the per-channel cooldowns; `placeholders.go` the placeholders, filled by one `renderer` for calls, `/tag` and `tagtext`, a date's format read by the package `tagdate`; `options.go` the per-tag options (allowed roles, checked from the event's member roles and, for `tags.manage`, the access service; deleting the call); `cores.go` the two-step cores (`Prepare…`, `Run` under the `tag_state` row lock) the commands and the dashboard share; `access.go` declares `tags.manage` (Staff, and by hand Manage Messages); `commands.go` `/tag` and `/tags` with their modals, `/tag`, `/tags info` and `/tags list` `core.Public`, the other subcommands, their name autocomplete and both modals under `tags.manage`; `section.go` the dashboard section (`dashboard.use` to read the tags the viewer may use, filtered in SQL by the session's roles and `tags.manage`; `tags.manage` to change); `render.go` the placeholders and allowed mentions; `source.go` the index as a `tagtext.Source` for other features; `embed.go` the tag's embed (`reply.Embed`) and its checks on save; `importer.go` the import and export shape; `io.go` the dashboard's import (multipart, `tags.import`) and export routes; `carltags/` the Carl-bot adapter on `internal/carl`: its tags' TagScript idioms translated to the tag's options and embed, the rest flagged for review. | `core`, `db`, `actionq`, `discordfmt`, `discorderr`, `i18n`, `memsize`, `people`, `reply`, `settings`, `tagtext`, `webapi`, `posthere`, `shadowlog`, `tags/carltags`, `tags/tagdate` |
| `internal/autoresp` | Auto responses ([autoresp.md](autoresp.md), [ADR 0023](adr/0023-auto-responses.md)). `autoresp.go` is the module (jobs `rules`, which loads the rules and retries a failed reload every 30 s, and `actions`; drain, health, `Permissions`), its load and its one-at-a-time write, which reloads before it returns; `match.go` the compiled rules, swapped whole, and the matcher the step and the test box share (match types, NFC, simple folding, RE2 with its instruction caps, captures, channel and role lists; pure); `render.go` the placeholders, allowed mentions and embed suppression (pure); `answer.go` what a rule answers with, its text or a tag read from `tagtext`; `imagematch.go` the matcher for text read in images, letters and digits only (pure; [ADR 0028](adr/0028-text-in-images.md) §5); `extension.go` the line naming the message's one extension, read from `extindex` and `extissues` in the queued send; `step.go` the chain step after `tags`, its response queue (`actionq`: route `send`, then the matched message's deletion under `delete`, which no item lists) and the cooldowns per rule and channel, and, when no text matched, whether a message's image is wanted (`TakeImage`, for `imagetext`), whose text is answered through the same queue; `rules.go` the checks of a rule's fields and the create, edit, switch and delete cores; `carl.go` Carl-bot's triggers as rules (pure), `importer.go` their import in one write and `io.go` its route; `access.go` declares `autoresp.manage` (Staff, and by hand Manage Messages), `autoresp.import` (dangerous, no default) and the scope `autoresp.exempt` (no group by default); `section.go` the dashboard section (`dashboard.use` to read, `autoresp.manage` to change and test, `autoresp.import` to import; wire types in `api.go`), `imagetest.go` its test on an image. `queries.sql` and its wrapper `queries.go` own `autoresponses`. | `core`, `db`, `actionq`, `carl`, `discordfmt`, `discorderr`, `duration`, `extindex`, `extissues`, `extmatch`, `i18n`, `imagetext`, `memsize`, `people`, `pickers`, `reply`, `tagtext`, `webapi`, `shadowlog`, `x/text` |
| `internal/sticky` | Sticky messages ([sticky.md](sticky.md), [ADR 0024](adr/0024-sticky-messages.md)). `sticky.go` is the module (listener: `GuildMessageCreate`, `GuildMessageDelete`, `GuildMessageDeleteBulk`, `GuildReady`; drop observer; jobs `due`, which loads the stickies, retries a failed load every 30 s and queues the due ones each second, and `actions`; drain, health, `Permissions`) and its one-at-a-time write, applied to memory before it returns; `entry.go` a sticky with its channel's state and when it is due (pure); `body.go` the checks of its fields, the messages sent and the hash that finds a posted copy (pure); `item.go` the queued Discord work of one channel: open post, old copy, edit, post, each written down (`actionq`: route `messages`, keyed by channel); `section.go` its dashboard section, Sticky messages (a `webapi.Provider` under `dashboard.use`), and `access.go` declares `sticky.manage` (Staff, and by hand Manage Messages). | `core`, `db`, `actionq`, `discorderr`, `reply`, `pickers`, `people`, `webapi`, `i18n`, `duration`, `discordfmt`, `gwext`, `shadowlog` |
| `internal/levels` | Levels ([levels.md](levels.md), [ADR 0015](adr/0015-levels.md)); XP counted and saved, members who leave marked, reward roles synced and configured on the dashboard, level-ups announced, `/rank`, `/leaderboard`, `/xp` and *Adjust XP* (one core, `change.go`: it holds the flush, saves what is unsaved, then changes, records and queues the role sync in one transaction). `levels.go` is the module: the chain's last step (`Trigger`, after `github`'s references: every message anti-spam lets through, claimed ones included; always `Pass`, no statement, no Discord call), the `flush`, `reconcile` and `rolesync` jobs, the role queue's `role-actions` and the announcement queue's `actions`, `Drain`, its shards' limit (4 MiB of queue) and health (`Unsaved members`, `Last flush`, `Thread channel unknown`, `Not recorded`, `Member roles unknown`; Degraded `XP not saved for <age>` after a minute of failed flushes, `Buffer full` for a minute after a refusal and `Reconcile skipped: <cached>/<count> members cached` while the last reconcile was skipped; `members.go` is the listener: `GuildMemberJoin` and `GuildMemberLeave` (keyed by the member) clear and set the member's `xp.left_at`, one statement by primary key under `db.Bound` each (the join's also queues a full role sync when the member's XP reaches the lowest reward), touching no row for a member who never earned (remembered as a pending leave, marked left after the next flush writes the row, forgotten on rejoin); `GuildReady` makes `reconcile` due 2 minutes later; job `reconcile` (hourly and after each `GuildReady`) walks `xp` by primary key in pages of 1 000 and corrects `left_at` against the member cache, skipped while the guild isn't cached or the cache holds under 95 % of its `MemberCount` (logged at warn, retried 5 minutes later), each page's writes leaving out members whose join or leave was handled since its cache reads, and clearing `left_at` queuing a full role sync for members at or past the lowest reward. `roles.go` is the role rewards: the outbox `level_role_syncs` (a row per member due a sync, written in the transaction that made them due: the flush's level-ups, a join, reconcile, `levels resync`; a merge bumps `gen`), job `rolesync` (every 30 s and when woken) handing up to 100 due rows to the role queue (`actionq`: 2 workers, 1000 items, 1 MiB, 30 s, no `MaxAge`, route `roles` paused with anti-spam's numbers, no `Report`), the item computing the change (`plan`, pure: `stack` or `replace`, a level-up or a full sync) from the member's current XP and calling `AddMemberRole`/`RemoveMemberRole` with the audit-log reason, skipping roles above the bot, managed or deleted (health names them), then deleting or backing off its row under the `gen` it read; with `reward_roles` off `rolesync` deletes the rows not queued instead and a queued item changes nothing; the module in Shadow logs `would sync roles` whatever it says; health `Roles changed`, `Role changes refused`, `Would change roles`. `cli.go` is `Sync roles`, `kei-kun levels resync`'s statements (each page of members from `ResyncCandidates`, then queued by `QueueFullSyncs`), and `ResyncCount`, the same pages counted for the dashboard's confirmation. `award.go` decides what earns (pure): members' default messages and replies, not in `exempt_channels` nor a thread under one (the parent from the channel cache; with exempt channels set, a channel the cache lacks earns nothing); the step then skips a member in `levels.no_xp` (from the caches with `core.MemberFromCache`; a member the cache can't resolve earns, counted as `Member roles unknown`). `buffer.go` is the in-memory map of unsaved XP and cooldowns (one 24-byte entry per member, at most 100 000; past it a new member's message counts nothing and is noted), awards drawn from its own `math/rand/v2` source under its mutex, taken as batches sorted by user with eviction after the cooldown. `flush.go` is the flush every 10 s and `Drain`: one transaction (15 s) per batch that moves `levels_flush.seq` from `N − 1` to `N`, adds the rows, 5 000 per statement, and queues a level-up sync for each member who crossed a rewarded level (waking `rolesync`); the first flush loads the stored seq (creating the row); a failed batch is kept and settled by the next run in its own transaction against the stored seq (landed: dropped; `N − 1`: written; anything else: logged `flush sequence mismatch` and renumbered); `Drain` settles the kept batch and writes the final one in one transaction, cut at `deadline − min(5 s, remaining/2)`. `dropnotice.go` notes members refused at the bound (`xp not recorded`) and those `Drain` couldn't write (`xp lost at shutdown`) into `dropnote` periods and posts each period's notice to the mod log (`ForServer`, an ordinary post). `curve.go` is the curve (`Need`, `Cum`, `Level`, the cap `MaxXP`, pure). `announce.go` announces the level-ups of a flush that landed (the upsert returns each member's XP; a level-up is the batch's own delta crossing a level; none from `Drain`): one `ForServer` message per channel (the award's in `here`, `announce_channel` in `channel`) of at most 10 lines, pinging only those members, one per channel per 10 s, on its own `actionq` queue (route `announce`, 1 worker, 200 items, `MaxAge` 1 minute); silent logs `would announce`; a permissions refusal pauses the channel for an hour; health `Announced`, `Announcements dropped`, Degraded `Announcement channel missing` and `<#channel>: missing permissions`. `access.go` declares `levels.xp` and `levels.rewards` (Manage Roles required), which no route or command gates on yet, and the scope `levels.no_xp` (no group by default). `section.go` is the dashboard's Levels section, a `webapi.Provider` under `dashboard.use` (wire types in `api.go`): the rewards `GET /api/m/levels/rewards` with each role's state from the cache and, under `levels.rewards`, `POST` (refused field by field for `@everyone`, a role not cached, managed, not below the bot's or the viewer's highest role, rewarded already, past 100; additions serialised by a transaction-scoped advisory lock) and `DELETE /api/m/levels/rewards/{role}`, and `GET`/`POST /api/m/levels/resync` (`cli.go`'s `ResyncCount` and `Sync roles`, for the whole server or one member), audited in the server's language; a change queues no role sync; `GET` also answers the outbox's due and retrying counts. `rank.go` is `/rank` (`Commander`, `core.Public`): one `db.Read` of the member's row and their rank (a count over `xp_rank_idx`), the buffer's unsaved XP and messages added, then deferred and answered with the member's card; private or public (then `ForServer`) through `posthere`; pings nobody. `leaderboard.go` is `/leaderboard` (`Commander`, `core.Public`) and its page buttons (`Interactive`, `core.Public` at the gate, `/levels/lb/<n|p>/<invoker>/<xp>/<user>/<rank>/<ordinal>`, base 36, ≤ 75 characters): keyset pages of 10 over `xp_rank_idx` in `(xp DESC, user_id)` order (a keyset as two `UNION ALL` branches, the tie then past it), ranks carried in the custom ID and continued without counting, *Previous* and the last page placing their first row with two counts; one `db.Read` per command or press, no state in memory (presses work across restarts), only the invoker may press, a stale cursor showing the nearest page; deferred and answered (or edited) with the page's card and, under it, a menu of its members (`/levels/lb-member`, `core.Public`: that member's rank card, ephemeral, under their mention); names through `people`; private or public as `/rank`, sharing its channel limit. `cards.go` turns both views into images in the server's look (`level_cards`), with the same facts as alt text; `avatars.go` fetches the avatars through its own `outbound` client (`cdn.discordapp.com` only, 512 KiB, 8 at once, 1.5 s a card, decoded ones kept within 8 MiB, an initial for a missing one); `internal/card` is the drawing, pure: embedded subset fonts shaped with `go-text/typesetting`, vector shapes rasterised with `golang.org/x/image`, two cards at once, the last four backgrounds kept. `cardsection.go` is the dashboard's Level cards page under `levels.cards`: the accent and background, the custom background's upload (checked by header, one at a time, stored as a JPEG written anew) and previews from the same renderer. `Permissioned`: View Channel, Send Messages (and in threads) for the announcements, Manage Roles for the reward roles. `settings.go` its settings and `Validate`. `queries.sql` and its wrapper `queries.go` own `levels_flush`, `xp`, `level_roles`, `level_role_syncs` and `level_cards`. | `core`, `settings`, `db`, `actionq`, `dropnote`, `discorderr`, `discordfmt`, `i18n`, `logpost`, `memsize`, `outbound`, `addrfilter`, `people`, `webapi`, `posthere`, `shadowlog`, disgo, pgx, go-text/typesetting, x/image |
| `internal/emoji` | Emoji ([emoji.md](emoji.md), [ADR 0022](adr/0022-emoji.md)): Discord emoji, their CDN links, uploads, 7TV (search and links) and BTTV links. `emoji.go` is the module (`Commander`, `MessageCommander`, `Interactive`, `Reporter`, `Permissioned`: Create Expressions and Manage Expressions, `Capable`, `Limited`: 5 minutes; no Shadow, no table) and its health (`Slots`, `Writes paused until`, `7TV backoff until`, `7TV search paused until`; Degraded `7TV: unreachable` while 7TV's backoff runs, `7TV: search paused` past a minute). `settings.go` is the group `emoji` (`seventv`, `bttv`, read per use; a source off answers `Off.`). `add.go` is the one add core the commands, forms and routes call: `Prepare` (an admission slot of 3, `Busy.` without one; the source switched on; the name; the pause; a 7TV emote's `emote(id)` read on every add, refusing deleted, private and NSFW ones, its files and kind replacing the client's; a pre-check against a list under a minute old; the download within 15 s, the renditions in order, at most 4; the sniff) and `Prepared.Run` (the module's one-slot lock within 40 s; the bot's permission from the cache; the list, the create and, after an ambiguous create, the detached re-list on `context.WithoutCancel`, each with its own 5 s, 10 s, 5 s, through `Deps.REST`, `main`'s no-retry client (`restlimit.NoRetry`); a `429` or the limiter's deadline sets the emoji writes' pause and releases the lock; the mod-log post, `ForServer`, pinging nobody). `manage.go` is the manage core the commands and routes call for renames, roles changes and deletes: `BeginManage` (the one manage slot, `Busy.` while taken, held across a batch; no add slot), `PrepareManage` (the name, the pause, no `@everyone` or repeated role) and `PreparedChange.Run` (the add's lock, its wait cut to the caller's deadline less the 20 s hold and a 5 s margin, `Out of time.` without room; the bot's Manage Expressions from the cache; the slot cache when under a minute old, else the list; the emoji by ID, not managed; the name in use or unchanged, the roles rule against the held roles; one `UpdateEmoji` or `DeleteEmoji` through the no-retry client with its own 10 s; `10014` a done delete, an ambiguous answer the detached re-list; the slot cache updated in place, the mod-log line); `deleteAll` runs up to 25 deletes under one slot, the first `429` stopping the rest. `managecmd.go` is `/emoji-manage rename` and `delete` (a root of its own, so cmdsync can gate it on Manage Expressions; autocomplete over the server's emoji from the slot cache or one list read within 1.5 s; a typed name matched in any case, several refused; delete's confirmation with the *Delete* button `/emoji/manage/delete/<id>`, which defers its update first). `managesection.go` is the section's `PATCH /emoji/{id}`, `POST /emoji/delete` (Raw, 90 s) and `GET /emoji/roles` under `emoji.manage`. `parse.go` reads typed text, links, select values and custom IDs by fixed patterns (pure); `pick.go` the renditions (Discord's sizes; 7TV's files by listed size, pixel size and format, never an animated emote's `_static`; BTTV's `3x`–`1x` WebP then the original; the previews' `1x`) and the sniff of PNG, JPEG, GIF, WebP (`ANIM`) and AVIF (`avis`) by magic bytes (pure); `fetch.go` the requests through an `outbound` client (the five hosts, port 443, resolve first, no redirects; per host its paths; images 256 KiB and previews 64 KiB with no encoding, the 7TV API's JSON 1 MiB decompressed with one gzip; 10 s per image, 4 requests at once shared by adds, searches and previews, previews at most 2 of them). `seventv.go` is the 7TV client: `POST https://7tv.io/v4/gql`, 5 s per call; `emote(id)`; search pages through a 256-entry, 10-minute LRU cache and `singleflight` (the shared request detached on its own 5 s, a caller's wait bounded by its own context: autocomplete's 1.5 s); the search budget from `x-ratelimit-search-*` (also as 7TV's HTTP 200 `RATE_LIMIT_EXCEEDED` error carries them), pausing searches at 10 left until the reset (the error on an emote read fails only that read); the backoff (a `429`, `5xx`, timeout or failed connection: 30 s doubling to 10 minutes, a failure while it runs only stretching it, cleared by the next answer) holding every 7TV request. `commands.go` is `/emoji add` (custom emoji and Discord, 7TV and BTTV links), `/emoji upload` (a file over 256 KiB refused before the defer), `/emoji 7tv` (autocomplete from the search within 1.5 s; the answer a preview by the listed sizes with the *Add* button `/emoji/add/7tv/<id>/<name>`, which defers its update first and runs the whole add), *Add emoji* and its two modals (`/emoji/steal/<a|s>/<id>`, `/emoji/pick`), every submit deferred before any download and every value parsed as untrusted; several emoji run one after another while 75 s of the interaction are left, a pause stopping the rest. `section.go` is the Emoji section (`webapi.Provider`, wire types in `api.go`): `GET /emoji` under `dashboard.use`, `POST /emoji/resolve` (`Query`; a 7TV link read), `GET /emoji/search` (7TV, 24 a page), the `Raw` preview `GET /emoji/preview/{source}/{id}` (`Files`, 64 KiB, the sniffed type, a private day's cache; only emotes listed or resolved in the last 10 minutes, `shown.go`) and the `Raw` adds `POST /emoji` (JSON; `discord`, `7tv`, `bttv`) and `POST /emoji/upload` (multipart, 300 KiB) under `emoji.add`, 90 s each. `access.go` declares `emoji.add` (Staff and hand, Create Expressions required) and `emoji.manage` (Staff and hand, Manage Expressions required, dangerous). | `core`, `settings`, `outbound`, `addrfilter`, `restlimit`, `discorderr`, `discordfmt`, `i18n`, `logpost`, `webapi`, disgo, `x/sync` |
| `internal/status` | `/status`, under `status.view` (Staff by default; the host's gate refuses anyone else): version, uptime, gateway latency, each problem of the host's health report with its fix, and the modules' headline figures (`embed.go`, within Discord's limits: 15 modules with problems, 6,000 characters). | `core`, `discordfmt`, `i18n` |
| `internal/healthcheck` | The container's health probe ([Health check](#health-check)): a `Worker` writing the gateway state and the problems of the modules that are down to a file, and `Check`, which `kei-kun healthcheck` runs on it. | `core`, disgo |
| `internal/core` | The contract between modules and the host ([ADR 0003](adr/0003-module-architecture.md)): `Module` and its optional capabilities (`Commander`, `MessageCommander`, `Interactive`, `Listener`, `Trigger`, `Worker`, `Drainer`, `DropObserver` with `EventDrops`, `Reporter`, `Limited`, `Permissioned`, `Capable`, `Scoped`), `Command` (with `Caps`), `MessageCommand` (a message context-menu command: `Create`, `Timeout`, `Handle`, `Cap`; [ADR 0022](adr/0022-emoji.md) §1), `Subscriptions` and `On`, the chain's `Message` and `Verdict`, `Job` and `Every`, the health report (`health.go`: `Health`, `Problem`, `Fix`, `Figure`, `QueueHealth` and the sealed `Value`), settings sources (`Source`, `Fixed` for tests), `Msg` (a catalog message: ID, named arguments, English pattern; built by generated accessors or `Literal`; `Msg.English` renders it in English through `msgfmt`), `FieldError` (a setting's problem by key and a `Msg` of `core`'s catalog namespace, `locales/en/core.json`, whose accessors are in `messages_gen.go`; built by the `Err…` constructors in `messages.go`, its key changed only by `WithField`; `Render` names its settings and values through a `Namer`, joining a list with `core.list`; `Error` its English with keys), the access declarations (`access.go`, [ADR 0018](adr/0018-access-control.md) §1: `CapID`, `ScopeID`, `GroupID` with `GroupStaff` and `GroupModerators`, `Capability`, `Grant`, `Scope`, `Public`, `ScopeAssignment`), the shared settings group `Shared` (log channels and language), `Member` (`member.go`: user, roles, server-wide permissions, the guild's owner; `OwnerOrAdmin`; `MemberFromCache` builds it from the gateway caches through `MemberCache`, failing when the guild or a role isn't cached), `CheckRoles` for role-list settings, `CanPostIn` (whether a member may post in an interaction's channel, the check before a public answer in their name) and `IsThread`, and the permission and hierarchy checks (`permissions.go`): Discord's display names (`PermissionName`, `PermissionNames`), `CachedMember` and `EffectivePermissions` through `RoleCache` (a member's server-wide permissions, failing unless the member, its roles and `@everyone` are cached), `RoleRank` and `HighestRole` (position, then the older ID above), and `BotCanAct` over an `ActTarget` (the bot holds the permission, the target isn't the owner, a member target's highest role is below the bot's). Beyond the contract, only the access declarations, the member, the permission and hierarchy checks, and rendering a message's English text (ADR 0003 §1, ADR 0007 §3). | disgo, `duration`, `msgfmt` (depguard `core-imports`) |
| `internal/duration` | Duration text: `Parse` (Go's syntax plus `d` and `w`) and `Format` (whole units, largest first: `1d12h`). A leaf: the standard library only. Settings, the CLI, messages and anti-spam's alerts use it. | — |
| `internal/settings` | Guild settings groups ([ADR 0004](adr/0004-settings-in-database.md), [Settings](#settings)): the field DSL a group's `Spec` is written in, the codec between a group and its JSON document, `ParseText` and `FormatText` for text input and output, `CheckSpec`, the group's text as catalog messages whose IDs the keys derive (`MessageIDs`), resolved from an `English` lookup (`Fields`, and the registry's groups), `FormMessage` (a field error for the dashboard's form, through a `Printer`), `Live` (a `core.Source` whose value is swapped atomically), `Opts.Multiline` and `Opts.Placeholder` (a string of several lines; the message `<group>.settings.<key>.placeholder` its empty input shows), `Opts.Search` (the message `<group>.settings.<key>.search`: other words the dashboard's search finds the setting by), `Opts.Words` (a string of words, kept with one space between them and none twice), `LiteralEnum` (an enum whose choices, values of any form and `core.Literal` labels, derive no message ID), the spec of `core.Shared` (`SharedSpec(locales)`, `shared.locale`'s choices the catalog's manifest, which `main` and the CLI map; a stored tag no longer shipped reads as English, `Opts.StaleAsDefault`), and the registry and store: `Register`/`Describe`, `Load`, `Write`, `Set`, `History` (a group's, and `Registry.History` over every group), `Unavailable`. Owns `guild_settings` and `guild_settings_audit` (`queries.sql`, wrapped in `queries.go`). Imports no feature. | `core`, `db`, `duration`, disgo, pgx |
| `internal/host` | Runs modules: registration with its checks, the modules' disgo listener (after the binding guard), per-module shards bounded by count and estimated bytes (each event sized by `memsize`), the message chain, the interaction router with its access gate (`gate.go`, [The module host](#the-module-host)) and its error policy (its two replies, `host.error` and `host.expired`, rendered with `Config.Locales`: `ForInteraction`, or `ForServer` when the reply edits a public deferred response, which the acknowledgement state records), jobs, health, the required permissions (`Permissions`, the union of the modules' `core.Permissioned`), shutdown and draining the modules' `core.Drainer` queues, and the drop notices of a `core.DropObserver` (a `dropnote` period of its protected drops per type, told when it closes and at shutdown before `Drain` with the discard count; [ADR 0014](adr/0014-action-queue.md) G17). Only `cmd/kei-kun` and tests import it (depguard `host-from-main`). | `core`, `gwext`, `memsize`, `dropnote`, `i18n`, disgo |
| `internal/auditlog` | The moderation actions in Discord's audit log: `Parse` reads a ban, unban, kick or timeout from an entry, `EntryTypes` are the types that hold one, `Key` a subscription's shard key. Used by `modlog` and `mod`. | disgo |
| `internal/cases` | Moderation cases ([cases.md](cases.md)), numbered per guild: open, get, a member's history by page, reason edits (who and when, capped at `MaxReason`), what became of an action's DM (pending, sent, failed, off, skipped), sending that DM (`SendDM`, through the client's REST API, rate limited per `DMClass` with a shared and a moderators' reserved bucket and a 40003 cool-off, `dmlimit.go`; `DMEmbed` builds it, `dm.go`), counting a member's recent cases of one source on the database's clock (`CountRecent`, `recent.go`), closing a temporary ban's case with how it ended and finding a later ban by the bot (`Close`, `BanSince`, `close.go`), the dashboard's case search (`Search`, `search.go`: keyset pages by number, a date range as number bounds, one index walked per query), and each case's mod-log post. Reads and writes run on the `db.DBTX` each call is given, so a caller can commit a case with its own rows. `Post(ctx, caseID, alert)` posts the case and the feature's alert as one message; it reads the case on the pool, so only a committed case is posted, and stores the alert's embeds on the case (`log_extra`) for later edits. The post's bookkeeping (its message, edits built when sent, a deleted post forgotten) runs on the pool. `embed.go` builds the case embed (pure). `messages.go` holds its member-facing strings. Owns `cases` and `case_counters` (`queries.sql`). Not a module. | `core`, `db`, `logpost`, `discordfmt`, disgo |
| `internal/logpost` | Posting to log channels ([logging.md](logging.md#posting)): a queue of up to 1000 posts and 16 MiB (approximate size, files included; past either the new post is dropped and counted) and a sender per channel, consecutive embed-only posts coalesced (10 embeds, 6000 characters per message), edits of earlier posts queued in the same order and built when sent (`EnqueueEdit`; a deleted message is reported to the edit's `OnGone`, not counted as a failure), edits past the queue for those that take long (`EditNow`), posts that give up their own message while more than 10 wait (`MayShare`), a `First` lane for notices of dropped protected work ([ADR 0014](adr/0014-action-queue.md) G5: ahead of the waiting posts, never coalesced, past both bounds, up to 4 per channel, each text only and at most 32 KiB; a fifth dropped as `first lane full`, one with files or larger as `first post with files` or `first post too large`; a test allows `First` only in the notices' files), pings nobody unless the post says so, a zero channel is off, failures logged and counted here. A module (`Worker` for its senders' context, `Reporter`); keeps accepting posts after its job ends and drains at `Close`, after the host, still accepting the follow-ups a running sender queues. `Flush` sends synchronously for tests. | `core`, disgo |
| `internal/modes` | Running feature modules by mode ([ADR 0020](adr/0020-module-modes.md), [Module modes](#module-modes)): each module's last run (`module_runs`, read before the build, saved once the host started), the write-refusing REST client and the mod-log-only poster a Shadow module is built on, and the mod log embed of a start whose modes changed. | `core`, `db`, `discordfmt`, `i18n`, `logpost` |
| `internal/extindex` | The extension index, a shared service registered as the module `extensions` ([extensions.md](extensions.md), [ADR 0010](adr/0010-extension-repository-announcements.md), [ADR 0017](adr/0017-extension-index-service.md)): a `Worker` and `Reporter` only (no Discord calls, commands or permissions). `extindex.go` is the `poll` job (one at a time under `Poll`'s lock; nothing while its group is invalid: no feed deleted, nothing fetched; repositories matched to the settings, due ones fetched under a 90 s budget with persisted backoff, the seed with `seeded_at` from the database's clock, the downgrade hold, each changed index applied with its change log row in one transaction, a data error storing a repository made its failure, the daily purge of tombstones and of change log rows past 7 days recording the last purged ID) and its health (Down while invalid). `calls.go` holds what features read, each over a `db.DBTX`: `Configured`, `Repository` (Present, Removed or Unknown), `Filter`, `Changes` (the log after a cursor, each set with how many packages its index lists and since when it may have changed, `expired` past a purge), `HeadAt`, `ListedCodes`, `Search`, `Exact` and `Row` for `/ext` (every stored repository while invalid). `model.go` is the model features share (`Package`, `Change`, `Repo`, `Filter`, `ShownRepo`, `PackageLink`, …). `catalog.go` is `Service.Extensions`, the catalog `main` passes to `github` ([ADR 0011](adr/0011-github-issues-and-references.md) §8): listed packages read 50 at a time in primary-key order and bounded as read (`extmatch.Budget`), each once, names (`extmatch.Names`) merged across repositories, display filters not applied. `internal/search` builds `/ext`'s search columns (`name_key`, `keys`, `search`) with `extmatch.Normalize`, written with each package. `fetch.go` fetches an index ([ADR 0010](adr/0010-extension-repository-announcements.md) §5; Content-Encoding and the decompressed cap through `httpbody`, the dial filter through `addrfilter`). `index.go` reads a v1 (`index.min.json`) or v2 (`index.json`) body as a stream into one package model, applying the pkg, APK link, source, language and text rules, counting bad entries, refusing a body over 32 MiB or 20 000 entries. `diff.go` compares it with the stored packages: added, re-added, updated, renamed (paired by shared source IDs, bounded), removed; the version code decides, and a diff with a downgrade is flagged to wait. `queries.sql` and `queries.go` own `extindex_feeds`, `extindex_packages`, `extindex_changes` and `extindex_state`; `extindextest` writes and reads exact rows for consumers' tests. It imports no feature (depguard `extindex-no-features`, a strict list). | `core`, `settings`, `db`, `discordfmt`, `httpbody`, `addrfilter`, `extmatch`, `failtext`, `outbound` |
| `internal/extissues` | Open and recently fixed issues by extension ([github.md](github.md#catalog), [ADR 0017](adr/0017-extension-index-service.md), [ADR 0028](adr/0028-text-in-images.md)): a shared service in memory. A `Snapshot` holds the `Catalog` (the `extmatch` matcher with the ignored names applied, each extension's display name), each extension's open issues' numbers and newest 3, its newest 3 fixed ones with the version listed now, and whether an issue index exists; immutable once published and swapped whole (`Service`: `Publish`, `Current`, `OpenIssues`), so readers take no lock. `github` builds and publishes it; its hints, `/ext` and `autoresp` read it. Empty until the first build, and with `github` Off or without a token. No table, no settings, no feature imported (depguard `extissues-no-features`). | `extmatch` |
| `internal/access` | The access service ([access.md](access.md), [ADR 0018](adr/0018-access-control.md)), a shared service registered as the module `access` (health only). `catalog.go` checks and indexes the declarations: every module's `core.Capable` and `core.Scoped` lists, the dashboard's, the settings API's generated ones and its own `access.manage` (locked), each ID prefixed by its declarer, none twice, at most 128 capabilities and 64 groups. `settings.go` is the `access` settings group (`staff_roles`, `moderator_roles`, `groups`, `grants`, `scopes`) and its document rules (`Validate`). `snapshot.go` is the in-memory snapshot (role → capability and group bitsets, hand grants, each scope's groups), rebuilt when the document changes and swapped through an atomic pointer; a record the running code can't apply is skipped on its own. `service.go` answers `Check`, `Can`, `In` and `Caps` from it, without a lock, the database or Discord, and `Explain` (with why) for `kei-kun access check` and the Access page; `edit.go` is the Access page's side, pure: `Diff` (record by record, order aside), `Need` (a scope record's editor, else `access.manage`), `Refused` (records a save may not leave) and `Resolve`; health Down while the stored document is invalid (the owner and Administrators only, hand grants ignored), Degraded while records are skipped. Imports `core` and `settings` only; only `cmd/kei-kun` and `accessapi` import it (depguard `access-consumers`). | `core`, `settings`, disgo |
| `internal/imagetext` | The image reader's client ([imagetext.md](imagetext.md), [ADR 0028](adr/0028-text-in-images.md) §3), a shared service registered as the module `imagetext` (chain step, jobs and health; no settings). `eligible.go` picks a message's image from Discord's fields; `imagetext.go` is the step after `github`, which asks the takers (`Taker`: `autoresp`, then `github`'s hints, set by `main`) whether they want an unclaimed message's image, and the queue (20 waiting, one worker, one image per author in 15 s, age limits), whose worker hands the text to those in order until one answers, and `Read` for a request a person waits on, both taking the reader's one turn with the whole image in memory; `client.go` the reader's HTTP API over its Unix socket; `health.go` its state, asked once a minute, and the counts. It keeps and logs no image and no text. The reader itself is `ocr/`, a Go module of its own the bot never imports. Imports no feature (depguard `imagetext-no-features`). | `core`, `cdnfetch`, `duration` |
| `internal/shadowlog` | The shadow log ([shadowlog.md](shadowlog.md), [ADR 0031](adr/0031-shadow-log.md)): what features would have done in Shadow or silent, a shared service registered as the module `shadowlog` (jobs `write` and `trim`, listener, health, `Capable`: `shadowlog.view`; no settings) and its dashboard section. `shadowlog.go` is the service: `For` gives a feature its `Recorder`, whose `Record` never waits, and the bounded queue; `entry.go` the kinds and an entry's caps; `deleted.go` what goes when a message is deleted; `queries.go` the rows; `section.go` and `api.go` the page's API. `shadowlogtest.Log` is the recorder of a feature's tests. Imports no feature (depguard `shadowlog-no-features`). | `core`, `db`, `pickers`, `people`, `webapi`, `discordfmt`, `gwext`, `i18n` |
| `internal/botprofile` | The bot's own profile in Discord ([configuration.md](configuration.md#bot-profile)), a shared service registered as the module `botprofile` (jobs and health; its settings are the `shared` group's). `presence.go`: `Presence`, built with the client (`newBot`), writes the status and activity set into every identify (its `GatewayOpts` hook disgo's identify rate limiter, which runs just before each) and hears `Resumed` as a listener of the client; the job `presence` sends an update when the session has another one, 5 s apart, the last value only. disgo's `SetPresence` isn't used: it changes what the next identify sends without a lock. `description.go`: the job `description` reads and writes `/applications/@me` through the no-retry client, a refused write once per revision of the group, a temporary failure again after 1 min, doubling to 1 h. Imports no feature (depguard `botprofile-no-features`). | `core`, `discorderr`, `failtext`, `restlimit`, disgo |
| `internal/permissions` | The bot's server permissions against the required set ([Permissions](#permissions)): `InviteURL` and `SetupInviteURL` (no server), `AppIDFromToken` (the application ID in a bot token's first segment), and the `permissions` module `Check` (health, and `Report` for the dashboard), over core's permission checks. A shared package holding a module, like `logpost`. | `core`, disgo |
| `internal/binding` | The one server the bot serves ([ADR 0012](adr/0012-server-binding.md)): `Store` (`Load`; `Bind` after a join, storing the binding and its log row in one read committed transaction unless one exists, returning the stored binding and whether the call stored it; `Unbind`, removing the binding only if it names the given server, returning the binding it found; `Log`, a keyset page of one server's `binding_log` rows, inside `db.Read`). Guild 0 is refused. `Guard` and `AppCheck`: the client listener and module that binds the first eligible server and leaves the rest ([Server binding](#server-binding)). `queries.sql` and its wrapper `queries.go` own `binding` and `binding_log`. Imported only by `cmd/kei-kun` (depguard `binding-from-main`). | `core`, `db`, pgx, disgo |
| `internal/discordfmt` | Text for Discord: escaping (`Escape`, `EscapeText`, which keeps channel mentions, and `EscapeInline` for text within a line), the text rule for one line of outside text (`Plain`: whitespace collapsed, control, format and separator characters stripped but the joiners, `Invisible`), outside text for the middle of a line (`Inline`: `Plain`, `Defuse` breaking `@everyone`, `@here`, every `://` and bare invites, then `EscapeInline`), links a message may make (`SafeLink`: a fixed https prefix, a plain path), lengths in UTF-16 units (`Units`) and cutting escaped text to them (`Cut`), code-block quoting, truncation, user lines, timestamps, colours. `github` and `extlookup` render GitHub text through it. | — |
| `internal/redact` | Keeps secrets out of the log: `NewHandler` wraps the process's `slog.Handler` and replaces, in every record's message and attributes (groups included; any other value checked in both its JSON and its `%+v` form), the secret values `cmd/kei-kun` passes in from its configuration (`Config.Secrets`: token, dashboard client secret, database password; each as written, percent-encoded and JSON-escaped; none shorter than `MinSecret`) and, as a backstop (`rules.go`), credential-shaped text: JSON members and `key=value`/`key:value` pairs named for a token, secret or password, `Bot`/`Bearer`/`Basic` values, interaction and webhook tokens in API paths and rate limit bucket hashes, bot-token-shaped strings. Each rule runs only where its literal anchor occurs, so a megabyte gateway payload at debug stays cheap. `Payloads` wraps the logger disgo gets: gateway messages and REST bodies, which hold members' texts and names, are logged as their size. A leaf: the standard library only. | — |
| `internal/secrets` | Credentials an administrator connected ([ADR 0026](adr/0026-filing-issues-from-discord.md) §3): `Store.Put`, `Get` and `Delete` over a `db.DBTX`, each sealed with AES-256-GCM under a key derived from `DISCORD_TOKEN` and bound to the server and the name, which starts with the owning module's. `Get` tells a row sealed under another Discord token (or damaged) from a missing one. `Value` prints and marshals as `[redacted]`; only `Reveal` gives the text (depguard `secrets-leaf`). | `db` |
| `internal/msgfmt` | The ICU MessageFormat 1 subset of [ADR 0007](adr/0007-internationalisation.md) §4, read as FormatJS reads it (checked against a FormatJS corpus): `Parse` (a `*Message`, or an `*Error` with its byte offset, `Unsupported` for valid ICU outside the subset), `Message.String` (the canonical pattern), `Message.Placeholders`, `Message.MapText` and `Message.Surround` (copies with the literal text mapped or added, structure kept), and `Locale.Format`, which renders with CLDR plural rules and number formats and never fails (a missing argument shows as `{name}`); `Locale.WrapArgs` wraps each rendered argument, given its value and text. A leaf: the standard library and `x/text` only (depguard `msgfmt-leaf`). | `x/text` |
| `internal/extmatch` | Extension names in free text ([ADR 0011](adr/0011-github-issues-and-references.md) §8): the shared type `Extension`; `Names` (a package's name, the part after the first colon and space of a v1 `App: Name`, and its sources' names); `Normalize` (format characters and variation selectors removed, NFKC, case-folded, Latin, Greek and Cyrillic accents stripped; words of letters and digits, marks continuing one, joined by spaces), also as a `Normalizer` reusing its buffers for many strings without allocating; and the `Matcher` (`New`, `Find`): whole words, a multi-word name also as its words joined, names under 4 letters and digits or ignored dropped, forms shared by more than 3 extensions dropped, dropped forms kept as blockers, the longest of overlapping matches wins; a last word such as `scans` or `comic` also found with its final `s` removed or added, a version glued to a name split off first; a one-word name also written as 2 to 4 words where capitals, `extension` or `source` beside them or a last word such as `scans` show that a name is meant (`split.go`). `SkipText` removes what names and references aren't read in: code, quotes, spoilers, links, mentions. The catalog bounds (`MaxCatalog`, `MaxCatalogWords`, `MaxCatalogBytes`) and `Budget`, which counts a name's cost (its forms' words, its bytes and its forms') so a catalog applies them while it reads. Pure; consumers declare their own interfaces over its types and remove skipped text first. A leaf: the standard library and `x/text` only (depguard `extmatch-leaf`). | `x/text` |
| `internal/failtext` | What people read for a stored failure reason (`HTTP 503`, `connection failed`), as a catalog message: the features that poll or post keep a terse reason and show this in health. | `core` |
| `internal/healthtest` | Test-only (depguard `healthtest` in the test-only list): a module's health reports against its golden, `testdata/health.golden`, in English and with no English left in `en-XA`; and helpers that write a problem, figure or queue as text. | `core`, `i18n/i18ntest` |
| `internal/discorderr` | What a failed Discord REST call tells about its effect ([ADR 0014](adr/0014-action-queue.md) §3): `Classify` reads an error into a `Failure` (a `Kind`, the HTTP status, Discord's JSON code): a `*rest.Error` first (a 4xx other than 429 `Refused`, 429 `RateLimited`, 500 and above `ServerError`, anything else or no response `Other`, a nil `*rest.Error` included), then `context.Canceled` (`Cancelled`), `context.DeadlineExceeded` (`Timeout`), transport errors (`Network`), never by string. `Definite` (took no effect for certain) and `Transient` (may succeed later). A consumer that branches on codes checks `Code` before `Kind`. Anti-spam's claim release and extannounce's send classification use it. A leaf: the standard library and disgo's `rest` only (depguard `discorderr-leaf`). | disgo |
| `internal/httpbody` | A response body for fetchers that decompress it themselves ([ADR 0011](adr/0011-github-issues-and-references.md) §4): `Gzipped` reads Content-Encoding (none, `identity` or one gzip; anything else `ErrEncoding`), `Open` returns a `Reader` that decompresses and yields at most the cap plus one byte, so `TooLarge` tells a body over the cap without reading further. `extindex` and `github` use it. A leaf: the standard library only (depguard `httpbody-leaf`). | — |
| `internal/addrfilter` | Which IP addresses an outgoing connection may dial: public unicast only, judged on the address actually dialled (a dialer's `Control`, or `Check` on a resolved address), so a DNS answer can't steer a fetch to the host or the local network. Refused: loopback, unspecified, private (unless `AllowPrivate`), link-local, CGNAT (likewise), multicast, broadcast, documentation, benchmarking and reserved ranges, IPv6 outside `2000::/3` (NAT64 among it), Teredo and 6to4; IPv4-mapped addresses are judged as IPv4, or refused with `RefuseMapped`. `outbound` dials through it. A leaf: the standard library only (depguard `addrfilter-leaf`). | — |
| `internal/outbound` | The HTTP clients the bot fetches from the web with ([ADR 0022](adr/0022-emoji.md) §8): `NewClient(Options)` gives an `http.Client` with https only, no user info, no proxy, no cookies and the transport's decompression off; per caller `Hosts` (checked on every request and redirect; nil any host), `Port443`, the `addrfilter.Filter`, `ResolveFirst` (resolve, filter every address, dial IPv4 first with 5 s each, check again at the socket; off: the socket check only) and `CheckRedirect` (nil refuses every redirect). `Read` reads a body whole under a cap counted decompressed (`httpbody`): one gzip for JSON, no encoding at all for images. `extindex` (any host, its redirect rule), `cdnfetch` (the Discord CDN hosts, port 443, resolve first) and `emoji` use it. A leaf over `addrfilter` and `httpbody` (depguard `outbound-leaf`). | `addrfilter`, `httpbody` |
| `internal/cdnfetch` | Downloads a file from the two Discord CDN hosts only, through `outbound`: `https`, no redirects, no proxy, each resolved and dialled address through `addrfilter` on port 443, a size cap by header and while streaming into the caller's `Sink`; the timeout and whether a transient failure is retried once are the caller's. `LinkExpiry` reads from a CDN link when it runs out. Used by `modlog`, `imagetext` and, for the expiry alone, `antispam` (depguard `cdnfetch-leaf`). | `addrfilter`, `outbound` |
| `internal/memsize` | The heap a value holds, estimated ([ADR 0014](adr/0014-action-queue.md) G9, G9c): `New(skip ...reflect.Type)` returns a `Sizer` with its own type cache, `Of(v)` the struct sizes, string lengths, slice capacities and map tables reachable from `v`, interfaces followed to their dynamic type, rounded to Go's size classes; every path is counted, so shared pointers err high; `*time.Location` and the `skip` types count as shared. A walk stops at 64 levels and 100 000 visits (`MaxVisits`). Within 0.9–1.5× the measured heap on the host's corpus. The host sizes each event with it (skipping `*bot.Client`), anti-spam each queued action. A leaf: the standard library only (depguard `memsize-leaf`). | — |
| `internal/dropnote` | Periods of dropped protected work, for a notice per period ([ADR 0014](adr/0014-action-queue.md) G5, G17): a `Period` opens at the first `Note(kind, units, subject)` and its timer closes it a minute after the last (`Quiet`) or 10 minutes after it opened (`MaxSpan`), whichever is earlier, but no sooner than 10 minutes after its previous report (`Spacing`) nor before `Options.Hold`; `OnClose` gets the `Report` (span, the first 100 subjects in the order first dropped, `Distinct` up to 10 000 and `Capped` past it, units per kind) on the timer's goroutine, a panic recovered and logged (`drop report panicked`). `Forget` takes a subject off the open period; `Recheck` re-arms the open period's timer for a hold that moved earlier; `Close` ends it at once, whatever the spacing or hold (shutdown), and stops its timer; a timer that fired as it closed does nothing, and one that already took its report is waited for until its `OnClose` returns (so `OnClose` must not call `Close`). A panic in `Now` or `Hold` when the timer fires is logged (`drop period timer panicked`) and the timer re-armed a minute later. Kinds come from a fixed set. ≤ 512 KiB a period at 10 000 subjects (measured ~290 KiB). The host uses it for its observing owners' protected drops (G17), `actionq` for its drop reports (G5b). A leaf: the standard library and `snowflake` only (depguard `dropnote-leaf`). | `snowflake` |
| `internal/posthere` | *Post here* ([commands.md](commands.md#post-here), [ADR 0033](adr/0033-post-here.md)): puts a private answer in the channel. `posthere.go` is the `Service` (one, from `main`), the `Answers` setting's type and choices, and `Poster`, a feature's buttons: `Mount` and `Caps` register them under the feature's components, `Answer` or `Take` with `AddTo` answers privately with the button or in public. `press.go` checks a press, turns the button to *Posted* and posts a copy of the message Discord sent with it, its files fetched through `cdnfetch`. `limits.go` is the cooldown by channel and member. Nothing is stored. Texts in `locales/en/posthere.json`; `postheretest` presses the button in a feature's tests. | `core`, `settings`, `i18n`, `cdnfetch`, `reply`, `discordfmt`, `discorderr` |
| `internal/reply` | What the modules that answer messages share ([ADR 0023](adr/0023-auto-responses.md)): `ParseCall`, `Prefixes`, `FoldName` and `NameChars` (a name typed after a prefix, for tags and saved commands), `MemberText` (a default message or reply by a member), `ShownName`, `AvatarURL`, `HasLink`, `WrapNewLinks` (a member's links in `<…>`), `Cooldowns` (quiet times by a key of the module's and channels paused 10 minutes for missing permissions, in memory, bounded), `Throttle` (one log line a minute at its level, the rest at Debug and counted), and `Embed` (a stored embed, Discord's limits, `Render` filling and cutting it, `WrapLinks`, `CleanEmbed` and `CleanText`, the checks on save with refusals from `locales/en/reply.json`, `EncodeEmbed` and `DecodeEmbed`) ([ADR 0016](adr/0016-tags.md) `tags-carl`). | `core`, `discordfmt` |
| `internal/tagtext` | The server's tags for other features ([ADR 0023](adr/0023-auto-responses.md) `autoresp-tag`): `Source` (is there a tags module, a tag's name, its answer to a member, who may use it), which `tags` implements on its index in memory and `cmd/kei-kun` hands to `autoresp`, and `Off` while `tags` isn't built. Types only: no state, no tables. | `webapi` |
| `internal/pickers` | What a section's channel picker offers a viewer ([ADR 0024](adr/0024-sticky-messages.md) §7): `ChannelsFor` (the cached channels they may see, threads aside; wire type in `api.go`) and `Sees`, the check behind it and the settings', threads included. For stored messages, `Reads` and `PlacesFor`: who may read a channel, old messages too (Read Message History, and Connect in a voice or stage channel). | `core`, `webapi` |
| `internal/carl` | What the imports from Carl-bot share ([ADR 0016](adr/0016-tags.md) `tags-carl`): `Endpoint` (a dashboard snapshot's endpoint body, `body_raw` first so snowflakes stay exact, or a bare body), `Server` (the body's roles and channels: user and role IDs with the lossy check and rounded match, role lists resolved by mention, ID or name, invisible characters aside) and the TagScript block helpers (`Split`, `Parse`, `RoleListOf` for `{require}`/`{blacklist}`, the reply-ping and `{delete}` idioms, `Reason`, `Tidy`). Runs no TagScript. | none |
| `internal/actionq` | A bounded queue for a module's slow side effects ([ADR 0014](adr/0014-action-queue.md) §4), so an event handler or chain step only decides and enqueues (`Enqueue` never blocks): items with the same key run in enqueue order, one at a time; `Config.Workers` workers take keys round-robin, with a cap on running items per `Class` (`Config.Caps`); each item gets `Config.Timeout` from when a worker takes it, under `recover`, its failure logged (`action failed`, `action`, `key`) and counted. Bounded by count (`MaxItems`) and estimated bytes (`MaxBytes`; the module sizes each `Item` and `Charge`s/`Release`s what it gains while waiting), half of each kept from `Low` items; at a bound the incoming item is dropped, never a queued one (its `Drop` run, counted, protected ones apart, warned once a minute, Degraded for a minute). `Bookkeeping` is the detached context for an item's database writes and alert, capped at `Drain`'s deadline. The workers outlive the job (`Job`, `actions`) until `Drain` (the owning module's `core.Drainer`), which runs what waits and, at a deadline, cuts the running items early enough for their bookkeeping and drops the rest. `Config.Global` (a `GlobalLimit`: `main`'s `restlimit.Limiter`, handed through `buildHost` to anti-spam's `New` and github's `Discord.Global`) pauses the workers while its reset is pending: they take nothing, items keep their place and order, running items go on, and its health is Degraded with the reset as the next try; `Drain` beginning (or a worker after it began) with a reset pending drops what waits, reason `shutdown`, rather than run it. `Config.Report` (ADR 0014 G5b) gets the `Item.Subject` of each protected item dropped, through two `dropnote` periods: drops at `queue full` and `queue bytes full` reported when their period closes (held while a global reset is pending, a subject taken off when a later item for it is admitted), and drops by shutdown (the pause, the cut, `runOne` after the context ended, `Enqueue` after close) together with what is left of the first at the end of `Drain`, in one `DropReport` before it returns (it closes them without its lock and waits for a timer's report in flight, so no report reaches the module after `Drain` returns); a drop after that is logged (`action dropped after drop report`). Items cancelled at the cut are not reported. `Config.MaxAge` (ADR 0014 G3a; 0 never) expires an item that has waited at least `MaxAge` since `Enqueue`: never run, its `Drop` run without the lock, its bytes released, checked when a worker takes an item (the ready keys' stale heads) and while the workers wait (their wait also ends at the oldest waiting item's expiry, so an item held by a global pause or a cap expires on time), and by `Drain` before it runs or drops anything and again at its cut (an item stale by then is expired, not dropped); counted in `Expired actions` (shown when `MaxAge` > 0, never Degraded), logged at info at most once a minute (`actions expired`, `expired`, `action`), and an expired item not `Low` with a `Subject` noted into the full period with kind `expired` (`KindExpired`); `github` sets 1 minute, anti-spam 0. `Config.Pause` (ADR 0014 G3b; the zero value never pauses) pauses a route, a group of the module's Discord calls named by the module (`Route`; at most 16 a queue, a 17th logged once and ignored): each call an item makes is observed under its route (`Observe(ctx, route, err)`, finding the queue and the running item through the item's context; a no-op outside an item or after it finished), classified by `discorderr` (a 5xx, `Network` or `Timeout` a transient failure; `Refused`, `RateLimited` or nil an answer, resetting the run; `Cancelled` and `Other` ignored; ignored too after the item's own context ended and while a global reset is pending); `After` failures in a row (each within `Window` of the one before) open the route for `First`: a waiting item whose `Item.Routes` include it is held, skipped and left ready as a head at its cap is, keeping its place, claim and bytes, taking no worker and no cap slot; when the pause ends the next item listing it (held by nothing else, allowed by the caps) runs as its one probe, whose first non-ignored observation closes it (an answer) or reopens it for twice the pause, at most `Max`; a probe without one, or that panics, frees the slot for the next item; another item's answer on the route closes it. `Attempt(ctx, route)` is for an optional call on a route the item doesn't list, so a pause there holds no item: false while the route is open or another item's probe on it runs, the item becoming its probe once the pause ended, true otherwise (outside an item, without `Pause`, a route never observed or closed). Logged `actions paused: transient failures` (warn), `actions pause extended`, `actions resumed` (info); health is Degraded with the next try while a route is open, or probing with an item waiting or its probe running; `Drain` drops the items of an open route (wherever they stand in their key, also for a route opening during it) with reason `shutdown`, its error naming `routes paused (<routes>)`; the full period's `Hold` is also the routes' hold (a paused route with items waiting on it until 10 minutes after it first opened, else an open route's pause end or a running probe's start plus `Timeout`, each at most those 10 minutes; an idle probing route none), kept in an atomic so `Hold` never takes the queue's lock, and a hold that moved earlier re-arms the period's timer (`Recheck`). `github` observes its sends under `send`; anti-spam its bans under `ban`, timeouts under `timeout`, deletes under `messages` and member fetches under `member`. `Report` appends the queue to a module's health, with its problem; `Settled` and `Stats` are for tests. `New` panics without workers, a timeout or a byte bound, with a negative `MaxAge`, with a cap not below `Workers`, or with `Pause.After` negative, or above 0 without a `Window` and `First` above 0 and a `Max` of at least `First`. Anti-spam and `github` (references and hints) use it. Imports the standard library, `snowflake`, `core`, `discorderr`, `dropnote` and `duration` only (depguard `actionq-imports`). | `core`, `discorderr`, `dropnote` |
| `internal/restlimit` | The process-wide Discord rate limit ([ADR 0014](adr/0014-action-queue.md) §3a): `Limiter` wraps disgo's rate limiter and is the REST client's (built in `main`'s `run` by `newRateLimiter`, handed to `newClient`, installed with `rest.WithRateLimiter`). `Unlock` records a global reset from any 429 with `X-RateLimit-Global` or without `Via` (Cloudflare), with or without `X-RateLimit-Bucket`: `Retry-After` (5 s if it isn't a number), else `X-RateLimit-Reset-After`, else 5 s, within 1 s and 10 minutes; a later reset only extends a pending one. `Wait` holds every call, disgo's own retries included, until the reset passes (`context.DeadlineExceeded` at once, unsent, when it lies past the context's deadline), and if a reset lands while it holds the inner bucket, releases the bucket and waits again; no failed `Wait` leaves a bucket locked. `Until` is the pending reset, which pauses every `actionq` queue (`Config.Global`). Route 429s are the inner limiter's ([operations.md](operations.md#discord-rate-limits)); those without a bucket header are counted and warned about. What the inner limiter reads is corrected first (`forInner`): a `Retry-After` it would fail the call over, and an interaction's answer without rate limit headers, whose bucket it would keep for good. `NoRetry` wraps it for a client that must never wait on or retry a 429 (the `emoji` module's, ADR 0022 §3): the same buckets and global reset, `MaxRetries` 1, a wait that didn't end in a send marked `ErrNotSent`. A leaf: the standard library and `disgo/rest`. | — |
| `internal/handlercheck` | The static check of [ADR 0014](adr/0014-action-queue.md) §2: `New(Config)` returns a go/analysis pass reporting each root (`core.On`'s function values, `Trigger.OnMessage`, `DropObserver.EventsDropped`, the configured root fields) that reaches a blocking call or channel operation through static calls and function values in the module, with the path, across packages through facts; and each root it can't follow. Names the module's packages by path (in `Config`) and imports none of them. Imported by `cmd/handlercheck` only (depguard `handlercheck-from-cmd`). | `x/tools` |
| `internal/typednil` | The typed-nil check of [ADR 0014](adr/0014-action-queue.md) G20: `New(Config)` returns a go/analysis pass reporting, outside test files, each function or literal with a concrete error pointer result (but `Config.AllowResults`' types) and each concrete error pointer converted to an interface while not known non-nil (a literal's or variable's address, a sentinel, or dominated by a nil check of the same value, on SSA); a sentinel (a package-level `&T{…}` never reassigned) carries a fact, and another package assigning it or taking its address is reported. Imported by `cmd/handlercheck` only (depguard `handlercheck-from-cmd`). | `x/tools` |
| `internal/i18n` | Message catalogs ([ADR 0007](adr/0007-internationalisation.md)): `Load` reads the manifest and each shipped locale's `<tag>/<namespace>.json` (from `locales.FS` in production) and parses every message; `Match` maps a tag to a shipped locale (itself, then shorter tags, with the `zh` and `no` aliases, never dropping a script), `DiscordTag` each of Discord's client locales to a catalog tag (a hand-written table); `Printer` renders a message (`Text`, a `core.Msg`; `Render`, by ID and pattern) in the first locale of its chain that has it, then English, a `core.Quoted` argument as `common.quoted`, a nested `core.Msg`, a `core.Ref` and a duration rendered first (each passed on as `Rendered`), and a field error with settings and values named by the editor's `core.Namer` (`FieldError`). `Pseudo` is the printer for the test-only pseudo-locale `en-XA` (English accented and wrapped in `⟦…⟧`, every argument between the sentinels `ArgStart`…`ArgEnd`, a `Rendered` nested message between `NestedStart`…`NestedEnd`); `Leftover` lists the text in its output that didn't come from the catalog; `Variants` gives argument sets reaching every plural and select case, and `MarkupAcrossCases` the catalog check that no markup spans a case boundary; `messages_gen.go` holds `common`'s accessors. `Catalog.English` gives an English message's pattern as written, the source of settings text (a `settings.English`). `Sentence` ends a rendered text as the locale's sentence (`common.sentence`), and `AcceptLanguage` reads an `Accept-Language` header into the tags a printer's chain starts with. `NewLocales(c, shared)` is the locale picker, `Locales`, reading the server locale from `shared.locale` at each call; every output takes exactly one of its printers ([Choosing a printer](development.md#choosing-a-printer)): `ForInteraction` (the interaction's Discord locale through `DiscordTag`, the server's, English) for what only the interaction's user sees, `ForServer` (the server's, English) for what everyone sees or is stored, `ForRequest` (its `Accept-Language`, the server's, English; the pseudo-locale never) for the dashboard, and `Descriptions` for command descriptions (each Discord locale whose catalog has the message). The host, the dashboard and its settings section take it through consumer-side interfaces. | `core`, `msgfmt`, `duration`, `x/text`, disgo |
| `locales` (repository root) | The catalogs, embedded (`FS`): `locales.json` and `<tag>/<namespace>.json`. | — |
| `internal/settingscli` | `kei-kun settings` ([configuration.md](configuration.md#settings-cli)): parses the command line and runs `show`, `set`, `reset`, `history` on the groups `cmd/kei-kun` hands it (an `Editor` interface over `*settings.Group`), printing values as shell words. An editor, like `dashboard`: imports shared packages only, imported only by `cmd/kei-kun` (depguard `editors-from-main`). | `settings`, `core`, pgx |
| `internal/dashboard` | The staff dashboard's server ([dashboard.md](dashboard.md), [ADR 0006](adr/0006-dashboard-web-foundation.md)): its configuration, the `dashboard` module (jobs `serve`, `sweep`, `self`; health: OK or Degraded, never Down), the `http.Server`, the mux of [Dashboard routes](#dashboard), the middleware every response of its handler goes through (recover, security headers and CSP, host check, request log, timeout, body limit), the built SPA from `DASHBOARD_WEB_DIR` with its fallback, the `/api` dispatcher mounting each `webapi.Provider` behind the gate, sessions (`sessions.go`: tokens stored as their SHA-256, idle and absolute expiry, the `sweep` job), Discord sign-in (`oauth.go`, `loginstate.go`), the gate and its access rechecks through the `Access` interface and its REST implementation `NewAccess` (`access.go`: the member, whose capabilities the access service computes per request), its capabilities `dashboard.use`, `dashboard.health`, `dashboard.audit` and `dashboard.setup` (`capabilities.go`, `api.go`), the route gates (`mount.go`: each section's `Cap` and each route's `Need` or own `Cap`, `403` `missing_capability`), CSRF (`csrf.go`), the audit trail (`audit.go`), its own routes `/api/me`, `/api/status` (the health report rendered for the request, `health.go`), `/api/logout` and `/api/setup` (`own.go`, wire types in `api.go`), the audit page's lists `/api/audit` and `/api/binding` (`lists.go`: queries inside `Deps.Read`, `main`'s `db.Read` on the pool; the binding log through a consumer-side interface `main` fills from `binding.Store.Log`), the server's emoji `/api/emoji` (`emoji.go`: a minute-old list over REST), the member search `/api/members` (`members.go`: a pasted ID through `people` and the `Departed` interface, members through `people.Resolver.Members`, people who left through `Departed.Search`; `Departed` from `modlog.NewDeparted`), the setup variant `NewSetup` while unbound (jobs `serve`, `self`; `/api/setup` from the guard's state through a consumer-side interface, every other `/api` path 401, `/auth/login` and `/auth/callback` redirecting to `/`), the bot's identity for `/api/brand` and `/favicon.png` (`brand.go`: the self-user cache, the `self` job), its user-facing text (`messages.go`: the health strings, still English literals until slice 7 of [ADR 0007](adr/0007-internationalisation.md); its envelope messages, plain-text pages and audit summaries from `webapi`'s catalog and `locales/en/dashboard.json`), every envelope, plain-text page and section title rendered with the request's printer from `Deps.Locales` (a consumer-side `ForRequest` and `ForServer` interface), its own audit summaries once, when written, with the server's; `queries.sql` and its wrapper `queries.go` own `dashboard_sessions` and `dashboard_audit`. An editor: imported only by `cmd/kei-kun` (depguard `editors-from-main`). | `core`, `webapi`, `db`, `i18n`, `people`, `permissions`, disgo's REST types, `golang.org/x/oauth2` |
| `internal/settingsapi` | The dashboard's settings section ([dashboard.md](dashboard.md#settings-api), ADR 0006 §8), a `webapi.Provider`: the groups with their fields for the form (`GET /groups`), a change to one group (`PATCH /groups/{group}`) saved with `settings.Group.Set` (validated, versioned, audited and installed live), its generated capabilities (`capabilities.go`: `settings.view` for every route, `settings.<group>` to change a group, `settings.protected` for a protected field), the `access` group never served, the groups' revisions with what each changed worded for the viewer (`history.go`, `GET /history`) and one revision's values for the form to restore (`GET /groups/{group}/revisions/{revision}`), each group's scope lines (`Section.scopes`: the groups assigned, named through `Deps.Scopes`, the access service), the groups' text (title, sections, labels, help, choice labels, placeholders) and problems rendered per request locale (`settings.FormMessage` over the printer `Deps.Locales` gives, a consumer-side `ForRequest` and `ForServer` interface), its audit summaries once, when set, in the server's locale, and the server's channels and roles from the gateway cache for pickers, a channel shown only to a viewer who may view it (`guild.go`: the owner and Administrators every channel, others by the session member's roles and the channel's overwrites). Wire types in `api.go`; its refusals are catalog messages (`locales/en/settingsapi.json`, `webapi`'s). An editor: imported only by `cmd/kei-kun` (depguard `editors-from-main`). | `settings`, `core`, `webapi`, `i18n`, `people`, `pickers`, disgo's cache types |
| `internal/webapi` | The contract between the dashboard and the sections that contribute to it: `Provider` (its `Title()` a `core.Msg`, the section's `section_title` message, rendered per request; its `Cap()`, the section's view capability), `Router` (`Need(cap)` for the capability a route needs besides the section's; a route outside `Need` fails `Collect`), the markers `Public` and `SessionOnly` for the dashboard's own routes, `CapUse` (`dashboard.use`), `ErrMissingCapability`, the typed registrations `Get`, `Query`, `Post`, `Patch`, `Delete` and the plain `Raw` (`RawOpts`: body limit, timeout, `Query`, `Files` for the file rate-limit bucket), `Collect`, `Error` and `FieldError` (the JSON error envelope: an `Error` carries a `core.Msg`, zero for its code's default `webapi.<code>`, which only the codes in `api.go` have, and `WriteError` renders it with the request's printer; `FieldErrors` renders each field error with the section's renderer; its wire types and codes in `api.go`; the code defaults and the shared refusals (`Invalid cursor.`, `Invalid parameter: {name}.`, `From must be before To.`) are `locales/en/webapi.json`, whose accessors are exported, `messages_gen.go`), `Viewer` (`ViewerOf`, `WithViewer`; the session member, its capabilities and `Can`), `SetAuditSummary` (with `WithAuditSlot`, the request-scoped slot the dashboard reads), the list conventions of [ADR 0013](adr/0013-dashboard-history-and-actions.md) §3 (`Page`, `Cursor` and `DecodeCursor`, `Limit`, `ErrTooBroad`, `Params` refusing an unknown query parameter, `Text` reading `q`: trimmed, 1 to 100 characters; `list.go`), and the JSON rules (`encoding/json/v2`: nil slices and maps as `[]` and `{}`, unknown request members refused). No server, auth or SQL; any feature may implement a `Provider`. | `core`, disgo's snowflake |
| `internal/privacy` | The public privacy page ([dashboard.md](dashboard.md#privacy-page), [ADR 0036](adr/0036-privacy-page.md)), a shared service: `Service` decides whether there is one (only with a contact) and writes its HTML (`page.html`) from the parts `main` lists, each a `core.Privacy` its package declares in its `privacy.go`. `queries.go` looks which declared tables have rows, at most every 5 minutes. Its text is `locales/en/privacy.json`'s. | `core`, `i18n`, pgx |
| `internal/people` | Names people for the dashboard ([ADR 0013](adr/0013-dashboard-history-and-actions.md) §3): `Person` (ID, name, CDN avatar path, `left`; wire type in `api.go`) and `Resolver` (`New`; `Member`, one member from the gateway's member cache; `Resolve`, IDs to people from the member cache, then the caller's hints (names its rows recorded), then an LRU of earlier lookups (5,000; found and Unknown User for an hour, other failures for a minute), then `GET /users/{id}`: at most `MaxLookups` (10) a call, one sending at a time across calls (disgo serialises the route on one bucket anyway), at most 32 in progress (past that a call returns those people unnamed at once), one per user, each on a context detached from its callers with its own 10 s timeout, so it lands in the cache though every caller stopped waiting at its `Budget` (1 s); a 429 disgo gave up on, or disgo refusing at once because the bucket resets past the lookup's deadline, stops lookups for 5 s; never called from a gateway handler or chain step; `MatchIDs`, everyone that search would find, for a list filtered by name (the leaderboard); `ParseID`, an ID or mention typed into a search; `Find`, one user and their member read from Discord now, for an action that must know whether they are in the server and not a bot (`mod`, `levels`); `Members`, the member search over the cache (`search.go`): both sides normalised as `extmatch.Normalize`, ASCII names in place, non-ASCII ones through an `extmatch.Normalizer` and a store of normalised names bounded at 8 MiB (never emptied mid-scan; names past it normalised each time, without allocating), prefix before substring over username, global name and nickname, the best `limit` kept, disgo's member-cache read lock held for the scan). `main` builds one and gives it to the dashboard (and the sections that list people). | `extmatch`, `discorderr`, disgo |
| `internal/db` | The pgx pool (`Open`, which waits for Postgres; `Connect`, one attempt for the CLI), embedded migrations (`Migrate`), `DBTX` (pool or transaction), `InTx`, `Read` (a READ ONLY transaction under `ReadTimeout` with custom plans forced, a statement timeout returned as `ErrReadTimeout`; `read.go`), `Bound` (one `HandlerTimeout` deadline, 2 s, for all of one event handler call's statements; `bound.go`), the pool size `MaxConns` (16), snowflake conversion (`ID64`, `FromDB`). | pgx, goose |
| `internal/gwext` | Gateway handler overrides: one bulk-delete event instead of disgo's per-message deletes; READY and GUILD_DELETE reconcile the guild cache (guilds READY doesn't list are dropped, a removal clears the unavailable and unready marks); GUILD_CREATE replaces the server's cached roles and channels in one step (`CacheOpts`), so a reader finds the server as it was or as it is, never half refilled. | disgo |
| `internal/gwwatch` | The gateway's watch ([ADR 0014](adr/0014-action-queue.md#10-the-gateway-and-disgo)): `Opener` opens the gateway and restarts the process (`restarter`) once it hasn't been Ready for 5 minutes; `ConfigOpts` space the logins, so that they stay under 500 a day across restarts. | disgo |
| `internal/testdb` | Test helper: an isolated, migrated schema per test (`Pool`, `URL`), with `pg_trgm` created in the server's `public` schema first; the scale tests' tools (`scale.go`): `Scale` (skip unless `make test-scale`), `Seed` (rows streamed through `COPY`, then `ANALYZE`) `Explain` (a query's `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)` as a `Plan`: `UsesIndex`, `SeqScans`, `RowsRead`, `Buffers`) and `ExplainGeneric` (the same for the generic plan, under `plan_cache_mode = force_generic_plan`). Imported by tests only. | `db`, pgx |
| `internal/i18n/i18ntest` | Test helper: `Pseudo(t)`, the `en-XA` printer over the shipped catalogs, and `NoEnglish(t, texts...)`, which fails on text in a module's output that didn't come from the catalog (ADR 0007 §10); `Catalog(t)` and `English(t)`, the shipped catalogs and their English patterns (what a group's test passes to `settings.CheckSpec`), loaded once per process; `Fixed`, a locale picker giving every output one printer (a test's English or `en-XA`); `Translated(t, tag, messages)`, the shipped catalogs plus a partial test locale, for tests that text follows a reader's or the server's locale; `SharedLocale`, a shared source whose locale a test changes; `LocaleChoices` and `ShippedLocales`, a catalog's locales as `shared.locale`'s choices. Imported by tests only. | `i18n`, `locales`, `core`, disgo |
| `internal/settings/settingstest` | Test helper: `English(t, patterns)`, a `settings.English` for test specs: the shipped English, then the test's patterns, then a pattern derived from the message ID. Imported by tests only. | `core`, `i18n`, `locales` |
| `internal/access/accessapi` | The dashboard's Access page API (`/api/access…`, [dashboard.md](dashboard.md#access-page)): the catalog and the `access` group resolved against it, a `PATCH` applied to the base revision, diffed and authorised record by record (`access.Diff`, `Catalog.Need`), checked against the document and declaration rules (`Catalog.Refused`) and saved through `settings.Group.Set`, with its audit summary and mod-log post; the member check (`Explain`) and the group's history. Mounted by the dashboard as own routes (`Deps.AccessPage`); only `cmd/kei-kun` imports it (depguard `editors-from-main`). | `access`, `settings`, `webapi`, `logpost`, `people`, `i18n`, `core`, `discordfmt` |
| `internal/access/accesstest` | Test helper: `New(tb, doc, mods...)`, a real access service over the declarations of the modules under test (plus `dashboard.use` and the `settings.<name>` editor each scope needs) and a fixed document; `Roles(staff, mods)` builds one. Tests outside `internal/access` import it instead of the service (`access-consumers`). Imported by tests only. | `access`, `core` |
| `internal/cases/casestest` | Test helper: `Age(tb, q, caseID, opened, expires)` moves a case's opening and expiry relative to the database's `now()`, for tests that count cases (`CountRecent`). Imported by tests only. | `db` |
| `internal/discordtest` | Test helper: a recording fake of disgo's `rest.Rest` (message edits through `Updated`; messages it holds, `SetMessage`, read back by `GetMessage` and `GetMessages`, also through `Do` for `ShadowREST`), a real `bot.Client` around it with seeded caches (self user `SelfID`), builders for gateway events and interactions, and the message corpus (`Corpus`: payloads at Discord's limits, the worst `EmbedReply`) that the host's estimator tests and anti-spam's action tests size. Imported by tests only. | disgo, `gwext` |

Each feature reaches Discord through small interfaces it declares itself (the REST calls, cache reads and
bot identity it uses), satisfied by the disgo client's `Rest`, `Caches` and the client; handlers never
take the client from the event (forbidigo). Handlers have the shape `func(ctx, *events.X) error`: a
failed step doesn't stop the later ones, the failures are joined and returned, and the host logs them
once. Handlers take the time from an injected clock (`now func() time.Time`), so tests pin timestamps.

Pure decision logic lives apart from code that calls Discord or the database, so it can be
table-tested: `decide.go` and `embeds.go` take no clock (time is a parameter) and do no I/O.

## Layers

Packages under `internal/` are in one of two layers:

- **Feature packages** (`antispam`, `modlog`, `mod`, `status`, `healthcheck`, `cmdsync`, `extannounce`, `extlookup`, `github`, `tags`, `autoresp`, `sticky`, `levels`, `emoji`, …) each own one feature: its
  listeners, commands, jobs and decision logic. Features depend only on core, the infrastructure
  and shared services, never on each other, data included ([ADR 0003](adr/0003-module-architecture.md)
  §4): no import (depguard `features-independent`), no other feature as a
  dependency handed in by `main`, no reading another feature's tables, settings or state. Data two
  features need belongs to a shared service; consumers learn of changes by pulling from its log
  with a cursor of their own. The exceptions are listed there, among them: `modlog` asks `mod` through `core.NativeCases` which of them posts
  what is done outside the bot ([ADR 0025](adr/0025-moderation-tools.md) §9), and `autoresp` reads the tags through the interface of
  the shared `tagtext`, handed in by `main` ([ADR 0023](adr/0023-auto-responses.md) `autoresp-tag`).
- **Shared packages** (`core`, `access`, `duration`, `settings`, `db`, `binding`, `auditlog`, `cases`, `logpost`, `extindex`, `extissues`, `permissions`, `people`, `discordfmt`, `msgfmt`, `extmatch`, `httpbody`, `addrfilter`, `outbound`, `cdnfetch`, `imagetext`, `shadowlog`, `botprofile`, `failtext`, `discorderr`, `restlimit`, `memsize`, `dropnote`, `actionq`, `reply`, `posthere`, `tagtext`, `pickers`, `i18n`, `gwext`, `gwwatch`, `redact`, `secrets`, `testdb`, `discordtest`, `i18ntest`, `casestest`, `shadowlogtest`, `postheretest`, `settingstest`, `accesstest`, `healthtest`) hold
  what more than one feature needs. Each is named for what it
  provides; grab-bag names (`util`, `common`, `helpers`, …) are rejected by the linter.

- **Build tools** (`handlercheck`, `typednil`) are go/analysis passes for `cmd/handlercheck`: they
  import only the standard library and `x/tools` (depguard `handlercheck-leaf`, `typednil-leaf`); only `cmd/handlercheck`
  imports them or `x/tools` (`handlercheck-from-cmd`), so they never reach the binary.

- **Editors** (`settingscli`, `dashboard`, `settingsapi`) change the settings through `settings`
  for an administrator. They import shared packages only and are imported only by `cmd/kei-kun`
  (depguard `editors-from-main`).

A feature may import shared packages, never another feature. A shared package never imports a feature.
`cmd/kei-kun` sits above both and is the only place that knows every feature. depguard enforces this
(`.golangci.yml`, rule `features-independent`); a new feature package adds itself to that rule's deny
list. When two features need the same code, it moves down into a shared package rather than one feature
importing the other.

The access service (`internal/access`) is consumed through interfaces: rule `access-consumers` denies
its import to every file under `internal/` outside `internal/access/`, so only `cmd/kei-kun` builds
it and hands it out. Features declare capabilities and scopes in `core` terms and take a consumer
interface over `Check`, `Can` or `In`; their tests build a real service with `accesstest`. The
package itself is under `features-independent`: it imports no feature.

`internal/host` sits beside `cmd/kei-kun`, above both layers: it imports `core` and no feature, and
only `cmd/kei-kun` and tests import it. Features depend on `core`, never on the host.

## The module host

disgo runs events synchronously. Its listeners are the binding guard, the bot's presence and the host
([ADR 0003](adr/0003-module-architecture.md) §5), which alone passes events to modules:

```
Discord gateway ──> disgo (sync: listeners run on the gateway loop, in order)
                      └──> host.OnEvent    drops other guilds, never blocks
                             ├──> module shards     per subscriber: shard hash(key), bounded FIFO
                             ├──> chain shards      GuildMessageCreate, by author: steps in order
                             └──> router            interactions, one goroutine each
```

- **Shards.** Each module with subscriptions has `Shards` goroutines (default 8, per module with
  `core.Limited`), each with a FIFO of `MaxQueue / Shards` events (default 10 000 per module, never
  more shards than that) and `MaxQueueBytes / Shards` of estimated event size (default 24 MiB per
  module, 3 MiB a shard; `core.Limits.QueueBytes` per module: `cmdsync` declares 4 MiB). Events with
  the same non-zero key go to the same shard, picked by a mixing hash so real snowflakes spread, and
  run in gateway order, one at a time; a zero or nil key goes round-robin to the next shard that
  admits it. A full queue drops the event for that module only, counts it, warns at most once a
  minute (drops in between are logged a minute later or at shutdown), and the module reports
  Degraded for a minute after the last drop.
- **The byte bound** ([ADR 0014](adr/0014-action-queue.md) G9). Each event is sized once in
  `enqueue`, only when it is the bound server's and has a subscriber, by a reflective walker
  (`internal/memsize`): struct sizes, string lengths and slice capacities rounded to Go's size classes,
  interfaces followed to their dynamic type, maps by their Swiss-table layout, the client and time
  zones skipped as shared; what a type holds is cached per `reflect.Type`. A walk stops at 64
  levels and 100 000 visits (a cycle or a diamond; the corpus's largest event takes under 6000),
  returning what it counted. The size is charged to each owner that queues the event
  (a create shared by `modlog` and the chain counts for both) when pushed and released when the
  task returns or is discarded, so a shard's bytes include its running event. Admission adds the
  size to the shard's counter and takes it back if that passes the limit, so concurrent pushers
  can't pass it together. Each row of the supported events table has a class: **content**
  (`GuildMessageCreate`, `GuildMessageUpdate`) or **protected** (every other row). For a module
  subscribed to both classes a content event is admitted only while its shard holds fewer than
  ¾ of its slots (937 of 1250) and its bytes stay within ¾ of its budget (2.25 MiB); a protected
  event may use the whole shard. An owner of one class (the chain, `cmdsync`) uses all of it. At
  the bound the incoming event is dropped, never a queued one, which would reorder the key's
  history. `HostStats` carries `QueuedBytes` and `DroppedProtected`; the warning carries
  `protected`, the protected drops since the last one; after a protected drop the problem
  is `Too many events: deletes and member events were missed`, or `server events were missed`
  for an owner of protected events alone. An owner whose module is a `core.DropObserver` (`modlog`)
  also gets a `dropnote` period: each protected drop is noted by event name (one lock and map
  increment on the drop path, ~50 ns), and the module's `EventsDropped` is told the counts per type
  and the span when the period closes, a minute after the last drop or 10 minutes after the first,
  at least 10 minutes after the previous notice, on the period's timer goroutine, never the gateway
  loop ([ADR 0014](adr/0014-action-queue.md) G17). Content drops aren't noted, and other owners (the
  chain, `cmdsync`) record nothing. The estimate lies within 0.9–1.5× the measured heap over
  a corpus at Discord's limits (`TestEstimateAgainstHeap`). Each row also carries the event's
  largest estimate, above its worst corpus instance (`TestEventMaxCoversTheCorpus`); `Register`
  and `Chain` refuse an owner whose empty shard can't admit an event it takes at that size (for
  content in a two-class owner, ¾ of the shard), so no event is too big to queue at all.
- **Contexts.** `Start(ctx)` derives the module context from `ctx` without its cancellation; each call
  gets a timeout from it, starting when the shard picks the event up (`core.Limits.Timeout`, default
  30 s). A handler's database statements together get `db.HandlerTimeout` (2 s) inside that, through
  `db.Bound` ([Database](#database)). Every handler, chain step, interaction and job runs under `recover`; an error or panic is
  logged once with the module and event and counted in the module's health. `Start` fails for a
  `Trigger` without a chain, a second `Start`, or after `Shutdown`.
- **The chain** (`h.Chain(antispam, mod, tags, autoresp, github, imagetext, levels)`) runs the `Trigger` steps in order per
  message: the first `Claim` wins and later steps see it in `Message.Claimed` (the host owns it and
  resets it before each step); `Drop` stops the chain; an error keeps the step's verdict, a panic or
  unknown verdict counts as `Pass`. Plain listeners on `GuildMessageCreate` are observers and see every
  message, dropped ones too, concurrently with the chain (a module that is both gets it on both paths).
  The chain's health row, `chain`, counts the messages it handled and its own queue drops. Order across
  modules isn't guaranteed, only within the chain.
- **No guild** (`Config.GuildID` 0, the setup host of [ADR 0012](adr/0012-server-binding.md) §3):
  every guild event and interaction is dropped, so registration refuses a `Listener`, `Commander`,
  `MessageCommander`, `Interactive` or `Trigger`.
- **Interactions.** Each `Command` is mounted in its own router group and each `Interactive` module
  under `/<name>`. Registration fails unless every path of a command's `Create` reaches the handler
  registered for exactly that path in its group (not a shorter one, which would take it by prefix) and
  no earlier route takes it or its autocomplete, and fails if a command route would take a module's
  components or modals. Each `MessageCommand` ([ADR 0022](adr/0022-emoji.md) §1) gets its own group
  too, its `Handle` mounted by the host at `/<name>` (`Create.Name`, the English name, a code
  constant; only `NameLocalizations` come from the catalog), after the module's slash commands.
  The path checks are type-aware: a slash path is matched as a slash command and its autocomplete,
  a message path as a message command, so routes of one type don't take the other's. Paths stay
  untyped in the gates and `CommandCap`, so registration refuses a message command whose `/<name>`
  is a slash command's root, in either order and across modules (only a name that could also be a
  slash name can clash), one with an empty, padded, over-32-character, `/`-holding or `{var}`
  name, and a sixth message command (Discord's limit per server). A middleware per mount sets
  the context (module context, the command's `Timeout` or the module's; 2 s for autocomplete),
  records the acknowledgement and recovers panics. On
  an error or panic it answers on a fresh 5 s context: an ephemeral message if nothing was sent, an edit
  of the original response after `DeferCreateMessage`, an ephemeral follow-up after
  `DeferUpdateMessage` or an answer; autocomplete gets no choices. Paths nobody handles (stale buttons)
  get "Expired.", counted in the `router` health row. Both replies render in the interaction's
  locale (`Config.Locales.ForInteraction`), except the edit of a deferred response that isn't
  ephemeral, which everyone sees, in the server's (`ForServer`); a guild host without
  `Config.Locales` refuses to start.
- **The access gate** ([ADR 0018](adr/0018-access-control.md) §1, `gate.go`), closed by default:
  every full command path (`/tags/create`; a user or message command by `/<name>`) names a
  capability or `core.Public` in its `Command.Caps` (a `MessageCommand` in its `Cap`), and every pattern a module's `Components`
  registers one in `ComponentCaps`, keyed below `/<name>`. One middleware per command group and per
  module's `/<name>` route, after the context middleware, matches the interaction's path (slash
  commands, user and message commands, autocomplete, components and modals alike) against that
  map at dispatch and refuses what matches no entry. For a capability it builds the caller's
  `core.Member` from the cache (`Config.Members`) and asks `Config.Access`; a refusal is answered
  there, ephemerally, `Not allowed.`, or `Missing: <permission>.` when only a required Discord
  permission is lacking; a refused autocomplete gets no choices; a member the cache can't resolve
  is an error, never let through. Every press of a component is checked again. `Register` fails
  for a path or pattern without an entry, an entry that gates nothing, a capability nobody
  declared, two entries of one map overlapping as prefixes (`/edit` and `/edit/{id}`) with
  different capabilities, a `core.Capable` module whose capabilities the service doesn't know, and
  a `Mount` or `With` on the router handed to a command's `Mount` or a module's `Components`
  (either would hide patterns from these checks). A guild host with commands or components needs
  `Config.Access` and `Config.Members`. `Gates()` lists every gate, for the docs and the
  registration test.
- **Health** gives a row per module, then `chain` and `router`: its `Reporter`'s report (bounded to
  2 s; one that panics or is late is `Status not available`), plus the host's own problem (dropped
  events) and any call running for 10 s or more. The host sets the row's state, the worst of its
  problems, and names it from `Config.Modules` (label, settings group, mode), which `main` builds;
  `Register` refuses a module without an entry. **A report** (`core.Health`,
  [ADR 0003](adr/0003-module-architecture.md)) is typed: problems (what is wrong, what about, the next
  try, where to fix it), figures and queues, each text a message. Its readers render it: `/status`,
  the dashboard and the health file.
- **Shutdown(ctx)** stops intake and cancels the jobs, then waits for shards, interactions and jobs.
  If `ctx` ends first it cancels the module context, discards what is still queued (counted and logged
  per module) and gives up on the calls still running, naming them in its error; with nothing running
  or queued it just finishes. Either way it then closes each `core.DropObserver`'s drop period and
  calls its `EventsDropped` synchronously with what the period held and the owner's discard count, if
  either is nonzero, so the notice is in `logpost` before `Close` (a panic is logged as `drop notice
  panicked` and counted). Then it calls every `core.Drainer`'s `Drain` concurrently
  with `ctx` (already ended after a missed deadline, so the queues drop what waits at once) and
  returns their errors (`drain <module>: …`, a panic logged with its stack as `drain panicked` and
  returned as `panicked: …`) joined with its own; `Drain` returns by the deadline, so `Shutdown` does
  too ([ADR 0014](adr/0014-action-queue.md) §6). A `Drainer` still running 0.5 s past the deadline is
  given up on and named (`drain <module>: still running`), so `main` still closes `logpost`, the REST
  client and the pool. Job owners (`logpost`, anti-spam's
  action queue, `mod`'s two, `tags`', `autoresp`'s and `github`'s reply queues, `sticky`'s, the scheduler) keep accepting work after their job's context ends, since the shards
  drain after it: anti-spam's, `mod`'s, `tags`', `autoresp`'s, `sticky`'s and `github`'s queues drain at their `Drain`, `logpost`, which every `Drainer` posts to,
  at its `Close` in `main` after the host.

Registered today, in this order (the order of `/status`): `logpost` (job `send`, health), `access`
(health), `imagetext` (the image reader's client: chain step, jobs `check` and `read` when `OCR_SOCKET` is set, health), `shadowlog` (jobs `write` and `trim`, listener: `GuildMessageDelete`, `GuildMessageDeleteBulk`, `ThreadDelete`, `GuildChannelDelete`, health), `modlog`
(listener, jobs `purge`, `settle`, `copies`, `uploads` and `copy-1` to `copy-3`, drop notices, health), `antispam` (chain step, jobs `actions` and `notice`, listener: `GuildMessageDelete`, `GuildMessageDeleteBulk`, `GuildReady`; drop observer; drain, health), `tags`
(`/tag`, `/tags` and their modals, chain step, jobs `index` and `actions`, drain, health), `autoresp` (chain step, jobs `rules` and `actions`, drain, health), `sticky` (listener: `GuildMessageCreate`, `GuildMessageDelete`, `GuildMessageDeleteBulk`, `GuildReady`; drop observer; jobs `due` and `actions`, drain, health), `extensions`
(the extension index: job `poll`, health), `extannounce` (job `send`, the buttons and menu of its posts' lists, health), `extlookup` (`/ext` and its button), `github` (`/issue search`, `/issue new`, `/issue mine` and their components, chain step, job `filing`, `filing-send` unless in Shadow, and `sync`, `actions`, `catalog` and `fixes` when a token is set; drain, health), `levels` (`/rank`, `/xp`, `/leaderboard` and its page buttons, chain step, listener: `GuildMemberJoin`, `GuildMemberLeave`, `GuildReady`; jobs `flush`, `reconcile`, `rolesync`, `role-actions` and `actions`; drain; health; Manage Roles; limits: 4 MiB of queue), `mod`
(`/case`, `/history` and its page buttons, `/reason`, `/note`, `/warn`, `/timeout`, `/untimeout`,
`/kick`, `/ban`, `/tempban`, `/softban`, `/unban`, `/purge` and its Delete button, *Purge to here*, `/slowmode`, `/lock`, `/unlock`, `/lockdown` and its Lock button; chain step; jobs `unban`, `actions`, `saved-commands`, `interrupted`, `locks`, `native` and `native-posts`, listener: `GuildAuditLogEntryCreate`, drop observer, `Resume`, drain, health), `emoji` (`/emoji`, *Add emoji* and their forms, `/emoji-manage` and its Delete button, health),
`botprofile` (jobs `presence` and `description`, health), `status` (`/status`), `healthcheck` (job `report`),
`permissions` (health), `cmdsync` (listener: `GuildJoin`, `GuildReady`, `GuildLeave`; job `sync`; health;
limits: 4 MiB of queue) and, when
`DASHBOARD_BASE_URL` is set, `dashboard` (jobs `serve`, `sweep` and `self`, health). The chain is `antispam`, then `mod` (saved commands, claimed), then `tags` (prefix commands, claimed), then `autoresp` (one rule per message, claimed), then `github` (references and hints, after every step that answers messages; it skips claimed messages, but for the issues they name for fixed replies), then `imagetext` (queues an unclaimed message's image for the auto responses and hints that want its text), then `levels` (last: XP for every message anti-spam lets through). `modlog` and `sticky` observe `GuildMessageCreate` beside the chain, so
they see messages anti-spam drops; anti-spam deleting a copy and `modlog` logging that delete are
ordered only by Discord.

## Dashboard

With `DASHBOARD_BASE_URL` set, the `dashboard` module serves the staff dashboard from the bot's
process ([dashboard.md](dashboard.md), [ADR 0006](adr/0006-dashboard-web-foundation.md)). Its job
`serve` listens on `DASHBOARD_LISTEN` from `Start`, independent of the gateway; when the host shuts
down it gives requests in flight 5 s, then closes. A listen or serve failure is returned, and the
host restarts the job with its backoff. Its job `sweep` deletes expired sessions hourly. Its health
row is Degraded, never Down, while it isn't serving, while the web directory has no `index.html`,
and for 5 minutes after a failed audit write or an access check Discord failed, so the dashboard
never takes the bot's health down; its figure is the live sessions (counted up to 1000). The listen
address, the web directory and an error's text are in the log.

Every response the handler writes goes through, outermost first (`http.Server`'s own answers to
malformed requests, such as an oversized header, don't): recover (a panic is a logged `500` with a
request ID, or a dropped connection once part of the response is out), security headers (CSP
without inline script, `nosniff`, frame and referrer policies, HSTS with an `https` base URL,
`no-store` on `/api`, `/auth` and every error page), the host check (`421` for a `Host` other than
the base URL's), a debug log record (method, route pattern, status, duration, request ID), a 15 s
request timeout and a 64 KB body limit. Under `/api` the last two are per route, defaults unless a
`Raw` route sets `RawOpts.Timeout` (which also moves the connection's read and write deadlines) or
`RawOpts.BodyLimit`; a path the mux would redirect is a `404` envelope there instead. The mux holds
exactly six patterns:

| Pattern | Handler |
|---|---|
| `/api/` | The API dispatcher: an inner mux with one method-less pattern per registered path; a path nobody registered is `404` `not_found`, a method it doesn't serve `405` `method_not_allowed` with `Allow`, both in the JSON envelope. `HEAD` is served wherever `GET` is. |
| `GET /auth/login`, `GET /auth/callback` | Discord sign-in (`oauth.go`, `loginstate.go`): the OAuth2 code grant with PKCE, its state sealed in the `kei_login` cookie; both answer `303`. |
| `GET /favicon.png` | `302` to the bot's avatar on Discord's CDN (`brand.go`), its default avatar without one or while not known; `Cache-Control: public, max-age=300`. |
| `GET /privacy` | The privacy page (`policy.go`, from `Deps.Policy`, a `privacy.Service`): HTML, `Cache-Control: public, max-age=300, no-transform`, `Vary: Accept-Language`; `404` while it isn't published and on the setup variant. |
| `/` | The built SPA from `DASHBOARD_WEB_DIR` (opened per request through `os.Root`): files as built, `/assets/` cached for a year with `Last-Modified`, everything else `no-cache` with an `ETag` of size and modification time (no `Last-Modified`, so a rolled-back `index.html` is never a `304`); `index.html` for every other GET path that isn't a file, never for `/api`, `/auth` or a missing asset (`404`), judged on the path with empty and `.` segments removed; dotfiles `404`, `..` `400`, other methods `405`. Without `index.html` every path here is `503` "Dashboard not built." (the health row names the directory). |

The dashboard's own API routes are `GET /api/me` (the viewer, their capabilities, the session's
CSRF token, the sections they may view, a hash of the built `index.html`), `GET /api/members?q=` (the member search of [dashboard.md](dashboard.md#what-it-serves): at most
25 people, a pasted ID first, then members by prefix and substring, then people who left from
three characters; `dashboard.use`), `GET /api/status` (`dashboard.health`; the host's health rows and the gateway, as `/status` shows them; [dashboard.md](dashboard.md#what-it-serves)),
`POST /api/logout`, `GET /api/audit` (the `dashboard_audit` trail, `dashboard.audit`) and `GET /api/binding` (the binding log, `dashboard.setup`; [dashboard.md](dashboard.md#audit-trail)), and two public routes, rate-limited per client address (`Retry-After` on
`429`, a count each, no session): `GET /api/setup` (whether the bot is in the server, from
`Report.Server`, not known before READY, and the invite link while it isn't) and `GET /api/brand`
(the bot's own user from the client's self-user cache, or, before READY, from the `self` job's one
`GET /users/@me`). A section is a `webapi.Provider` that `main` lists, in navigation order: its
endpoints mount under `/api/m/<name>/`. Every other `/api` route is behind the gate (the session, CSRF on
every method but `GET` and `HEAD`, the per-user rate limit (`ratelimit.go`: 240 reads, 30 changes
and, for `RawOpts.Files` routes, 600 files a minute in a fixed window, at most 1,024 users plus an
overflow counter; `429` with `Retry-After`), then the access recheck when due), the section's capability and then the route's (`403`
`missing_capability`, `data` `{"capability"}`), for a state-changing route the audit row, and the
error envelope (`{"error": {"code", "message", "fields": [{"field", "code", "message"}], "data"}}`, `data` optional: a
stable code and the text rendered by the server in the request's locale (`Deps.Locales`, `i18n.Locales.ForRequest`: its
`Accept-Language`, the server locale, then English), which the app shows as it is; only `code` is wire contract, a message may be reworded or
renamed; an error that isn't
a `webapi.Error` is `500` `internal` with the request ID, logged with its cause; a `db.ErrReadTimeout` `422` `too_broad`, logged at info; a deadline `503`
`timeout`, logged at warn; a client that went away gets nothing, logged at debug). `dashboard.New` fails, never panics,
for a bad or repeated section name, a malformed or repeated path, two handlers for one method and
path, a registration outside `API`, or a pattern the mux refuses or finds in conflict.

**Route gates** ([ADR 0018](adr/0018-access-control.md) §1), closed by default: a section names its
view capability (`Provider.Cap()`, `webapi.CapUse` when every staff member may view it), required on
every route of the section before the route's own; each route is registered under
`Router.Need(cap)`. The dashboard's own routes name a capability or one of two markers in
`Endpoint.Cap`: `webapi.SessionOnly` (`/api/me`, logout: a live session, no capability) and
`webapi.Public` (`/api/setup`, `/api/brand`, `/privacy`, sign-in). `dashboard.New` fails for a route outside
`Need`, an empty `Cap`, `core.Public` or a marker on a section route or as a section's `Cap`, and a
capability nobody declared. `Routes()` lists every route with its section's and its own capability,
for the registration test. A per-item check that depends on data (what a case offers this viewer)
uses `Viewer.Can`.

- **Sessions**: a 32-byte random token in the `kei_session` cookie (`__Host-` on `https`), the row
  in `dashboard_sessions` keyed by its SHA-256 and the bound server, with the member as of its
  last access check (`role_ids`, `permissions`, `owner`; migration 00031); 24 h idle (`seen_at` written at most
  every 5 minutes), 7 days absolute, a new token at every sign-in (the session the browser still
  sent is deleted). Sign-out deletes the row. A `401` clears a session cookie no live session backs.
- **Sign-in**: `/auth/login` seals a random state, a PKCE verifier and the checked `next` path into
  the `kei_login` cookie (AES-256-GCM under a key drawn at start and never stored, 10 minutes) and
  redirects to Discord (scope `identify`, `prompt=none`). `/auth/callback` clears that cookie,
  checks the state, exchanges the code on the dashboard's own HTTP client (at most 30 exchanges a
  minute across all users), reads `/users/@me` and drops the token, then runs the access check: a
  session and `303` to `next`, or `303` to `/?signin=<outcome>`. Discord failing marks the health
  row as an access check does.
- **Access**: `dashboard.NewAccess` over the bot's REST client (`GetMember`, `GetGuild`, 5 s
  together; independent of the gateway) reads the member (roles, server-wide permissions, owner),
  and the dashboard asks the access service for `dashboard.use`: not a member, pending screening
  or no `dashboard.use` is a refusal; any other failure is Discord's. Each request computes the
  viewer's capabilities from the session's member and the access document in force, so a grant
  change applies at the next request (a viewer who lost `dashboard.use` has every session deleted,
  `401` `revoked`) and a role change at the recheck. A request whose session was checked more than 5 minutes ago,
  or a state-changing one more than 30 s ago, is rechecked first; `Get` and `Query` never force one,
  and concurrent checks of one user share one call. Allowed: the name, avatar, admin flag (a
  display fact) and member of every session of the user updated. Refused: every session of the user deleted, `401` `revoked`. Discord
  failing: `503` `discord_unavailable`, the session kept, and the user's next checks answered so
  for 10 s without asking again. Sign-out checks only the session and CSRF.
- **CSRF**: `http.CrossOriginProtection`, `Content-Type: application/json` and the `X-CSRF-Token`
  header equal to the session's token (the SHA-256 of a fixed label and the session token, from
  `/api/me`), else `403` `csrf`, logged. It runs straight after the session lookup, so a forged
  request moves no `seen_at`, triggers no access check and writes no audit row.
- **Idle expiry**: `seen_at` moves only for a change or a request with `X-Active: 1`, sent after real
  input, at most once per 5 minutes. The app's polling alone lets a session end after 24 hours.
- **Audit**: every `Post`, `Patch`, `Delete`, unsafe `Raw` and sign-out writes a `dashboard_audit`
  row after the handler (user, method, route pattern, section, final status including refusals once
  the session passed CSRF, `499` when the client went away unanswered, the handler's
  `SetAuditSummary`), on its own 5 s context; sign-ins and refused sign-ins too (route
  `/auth/callback`), and a revocation a read found ("Access revoked"). A failed write is logged at
  error and never changes the response. A body refused by its `Content-Length` before the session
  is read has no row.

## Permissions

Each module that calls Discord declares the server permissions it needs by implementing
`core.Permissioned` ([ADR 0009](adr/0009-required-permissions.md)): `logpost` (View Channels, Read
Message History, Send Messages, Embed Links, Attach Files), `modlog` (View Channels, View Audit Log),
`antispam` (View Channels, Send Messages, Attach Files, Read Message History, Manage Messages, Ban Members, Moderate Members), `extannounce` (View
Channels, Send Messages, Embed Links, Attach Files), `extlookup` (`posthere.Permissions`: View Channels, Send
Messages, Send Messages in Threads, Embed Links, Attach Files), `github` (the same and Read Message History), `tags` (`github`'s
and Manage Messages), `autoresp` (`tags`' without Attach Files), `sticky` (View Channels, Send Messages, Embed Links, Read Message History), `levels` (`extlookup`'s
and Manage Roles), `emoji` (Create and Manage Expressions) and `mod` (Kick, Ban and Moderate Members, View Audit Log, View Channels, Read Message History, Manage Messages, Manage Channels, Manage Threads, Manage Roles, Send Messages, Send Messages in Threads, Create Public and Private Threads). Each package exports its set as the constant `Permissions`. The set is fixed, not
derived from settings, so the invite link doesn't change with them and `kei-kun invite` reads
only the binding from the database. The host's `Permissions` is the union over the registered modules; a module replaced by
`settings.Unavailable` keeps its set. `cmd/kei-kun`'s `requiredPermissions` is the same union from the
constants, for the CLI, and a test pins the two together.

- **Per-module rule**: a module declares everything its own calls need, even what another module
  declares too; each package's test pins its constant.
- **Invite link**: `permissions.InviteURL` for the application ID, the bound server and the required set,
  with the scopes `bot` and `applications.commands` and the server preselected. The bot uses the
  client's application ID; `kei-kun invite` reads it from the token's first segment (base64 of the
  bot user's ID, as disgo does; applications created before 2016 can differ), with no Discord call. The link
  grants the permissions on first invite; afterwards, if the bot's role lacks a permission, edit the
  bot's role. `permissions.SetupInviteURL` is the same without the server, so Discord's invite screen
  asks for one (unbound, [ADR 0012](adr/0012-server-binding.md) §6).
- **Commands**: `cmdsync.Sync` at start, one try: Missing Access or Unknown Guild warns once (`not
  in the server or the bot lacks the applications.commands scope`, `guild_id`,
  `invite_url`), marks the bot not in the server and returns nil, so the gateway opens; any other
  failure ends the start. A `GuildJoin` (added while running, or again after a kick) and every
  `GuildReady` (one idempotent PUT per IDENTIFY, covering a removal or re-add missed while the
  session was lost) wake the job `sync` through a 1-buffered channel; handlers do nothing else, so
  none runs long. The job tries three times over a minute, each logged, the last failure at error,
  then waits for the next wake; its context ends at the start of shutdown, so a wait never holds
  up the drain. A `GuildLeave` marks the bot not in the server. The `cmdsync` row is OK once
  registered; otherwise Degraded, `Commands not registered`, with the link while Discord refuses for want of
  access, or with Discord's reason after another failure.
  With no server reachable the log, and the dashboard's sign-in screen when it is on, carry the
  link.
- **Check**: the `permissions` module (`permissions.Check`) computes the bot's server-wide
  permissions from the gateway caches (`@everyone` and the bot's roles, all of them for
  Administrator or the owner, only View Channels and Read Message History while timed out; channel
  overwrites aside) on every `Health` and `Report` call, so it follows guild, role and member updates
  without listening for them, for a few cache reads per `/status`, dashboard status request and
  health report (every 15 s). OK with nothing missing; Degraded with `Missing: <names>` (display names, in a
  fixed order) and the invite link, or while the server, the bot's member, its roles or `@everyone` aren't
  cached (`Not in the server` once READY or a GUILD_DELETE said so). Never Down. `Report.Server` is
  the bot's membership for `/api/setup`: unknown before READY; in while the server is cached,
  listed in READY and not yet sent, or unavailable; out otherwise. `gwext` keeps the cache true to
  that: READY drops the guilds it doesn't list (as their GUILD_DELETE would, GuildLeave included)
  and a GUILD_DELETE for a removal clears the unavailable and unready marks. Per-channel checks are
  the follow-up `perms-channels` (ADR 0009).

## Health check

`kei-kun healthcheck` is the container's probe (compose `healthcheck`; the distroless image has no shell
or HTTP client, and the probe must not depend on the dashboard's optional port). The `healthcheck` module's job writes a small JSON report
every 15 s to `HEALTH_FILE` (written to a temporary file and renamed, so it is never read half-written):
the time, the gateway's state and the problems of the rows in state Down, in English. The subcommand reads it and exits 0
(healthy) or 1, printing why:

- no report: still starting (waiting for Postgres, migrating), or stopped; `main` removes the previous
  run's report at start and the job removes its own when it stops;
- a report older than a minute (the process is hung, or the report can't be written) or dated in the
  future (a clock step, or a stray file);
- the gateway not `Ready` (connecting, resuming, disconnected);
- a module down (for example `modlog` when the message cache can't be read). Degraded rows count as
  healthy.

The report never stops the bot: a failure to remove or write it is logged as a warning and the bot
runs on, its report going stale. Compose runs the container read-only with a tmpfs on `/tmp`, where
the report lives.

Docker only marks the container unhealthy; it doesn't restart it for that. An auto-restarter
(autoheal and the like) doesn't help: a Discord outage reads as unhealthy, a restart doesn't cure it,
and each restart re-registers the slash commands.

## Server binding

The bot serves one server, stored by `binding` ([ADR 0012](adr/0012-server-binding.md)). `binding.Guard`
binds the first eligible server the bot is added to and leaves every other one. `main` builds one
guard per process, adds it as the client's first listener and registers it on the setup host, then
on the full host ([Process](#process)).

- **Rule**: the bound server's first `GuildJoin` reaches the guard only: it arrives in setup mode,
  before the full host exists, as do the server's events between the handover and the full host's
  start. No module depends on them: `cmdsync.Sync` registers the commands at the full host's start
  and the guard requests the members.

- **Listener**: a client listener of its own, added before the host. It counts `Ready`s and records
  each server's `GuildJoin`, `GuildReady` and `GuildLeave` in a pending map under a mutex (one entry per
  server, the latest event wins; a `GuildLeave` removes the server's entry), then wakes the job through
  a 1-buffered channel. It never blocks and never calls Discord. `GuildUnavailable` is ignored, and
  `GuildAvailable` of a server it has an entry for; of the bound server it makes the member request
  due, of another server it counts as a join.
- **Application check** (`AppCheck`): `GET /applications/@me` on its own `http.Client` (5 s, body
  capped at 64 KiB, `User-Agent: DiscordBot (<repository>, <version>)`, `Cache-Control: no-cache`, no
  environment proxy, no redirects), because disgo's REST client returns no headers. A `Date` not in
  the HTTP format, with an `Age`, more than 5 min off the local clock or before the previous one fails
  the check. Errors name the status or the transport failure, never the token. A private answer starts
  `privateSince` at its `Date` plus 3 s if unset, or if the last answered check is more than 90 s old
  (monotonic or wall clock, whichever is longer); a public answer or a failure clears it. The first
  failure of a run is a warning. Run while unbound only: at the job's start, every minute,
  between leaves when a minute has passed, and before each bind.
- **Job `guard`**: works the pending map on each wake and every minute; its state lives in the guard,
  so one guard runs on the setup host and then the full host. Started unbound, it decides servers in
  `JoinedAt` order: one that joined before `privateSince` (or with none) is left without a check
  (`public_bot` when the last check answered public, else `joined_before_check`); then a fresh check
  (failed: `check_failed`; public: `public_bot`; a `GuildLeave` meanwhile drops the decision; a new
  run started by it: `joined_before_check`); then `Store.Bind` (5 s). A store failure is the job's error, the server stays pending. Once bound, every other
  server the pending map and the caches know is marked `other_server` and the job returns. Started
  bound, it leaves those (5 s each; skipped if the entry changed since the list was taken; Unknown
  Guild counts as left, except for a server taken from the caches at the bind; another failure waits
  for the next minute) and requests the bound server's members after a live `GuildJoin` of it or the
  bind.
- **Member request**: `RequestMembersWithQuery` on a goroutine of the guard's, one at a time per
  gateway session, with the job's context values and no cancel or deadline (disgo's request must never
  be cut mid-stream). The job's end waits for it up to 5 s. A request of an earlier session never ends;
  a new session, or a re-add after the bound server's `GuildLeave`, may start another.
- **`Bound`** waits for the binding, **`State`** is the setup state (`Known`, `PublicBot`, `Bound`),
  **`Chunk`** is the member chunking filter (the bound server only, an atomic read on the gateway loop).
- **Health** row `binding`, never Down: Degraded while unbound (no server yet, Public Bot on, the
  application's check failing) or while leaving other servers fails. *Servers left* counts those since the start.

## Database

Postgres 17 (compose and the tests pin one exact version), accessed with pgx v5. The schema lives in
`internal/db/migrations/*.sql`, one sequence embedded in the binary and applied with goose at start.
Migrators of one schema take turns: `db.Migrate` holds a session-level advisory lock keyed by the
schema while it runs, so two processes starting together apply each migration once. A migrator that
finds the lock taken logs `waiting for another migrator` and gives up after `db.LockTimeout` (5 min). A migration is
never edited once it is on `main`; a change is a new numbered file. Snowflakes are stored as `BIGINT` (`db.ID64`,
`db.FromDB`).

**Bounds.** An event handler's statements run on one context from `db.Bound(ctx)`, a deadline of
`db.HandlerTimeout` (2 s) for all of one handler call's statements together ([ADR
0014](adr/0014-action-queue.md) §3): a database that doesn't answer fails the call in 2 s, counted
and logged by the host like any error, instead of holding its shard for the 30 s handler timeout.
`modlog`'s handlers are the only ones with statements today. The 2 s include waiting for a pool
connection. The pool has `db.MaxConns` (16) connections, shared by `modlog`'s 8 shards, anti-spam's
4 action workers, the jobs and dashboard reads; a dashboard read runs under `db.Read`, each
statement bounded by `db.ReadTimeout` (2 s), and reads are limited only in rate, by the per-member
rate limit ([dashboard.md](dashboard.md#sessions-and-access)), so many reads at once can still make
handlers wait. A statement whose context ends returns at once by closing its connection (pgx's
default), so each timeout costs the pool a reconnect, and Postgres, which isn't told, may still
finish the statement and commit it. Each handler's write is one statement, so the database stays
consistent; only what the handler posts may be less than what was written.

Every migration starts with `-- owner: <package>` and creates only that package's tables; queries live
in the owning package, and a test in `db` (`TestTableOwners`) fails if a package's SQL names a table it
doesn't own.

Queries are generated with sqlc ([ADR 0005](adr/0005-generated-queries-with-sqlc.md)): the owner's
`internal/<package>/queries.sql`, checked against the migrations, becomes typed Go in
`internal/<package>/internal/queries`, which only the owner can import. Its `queries.go` wraps each
generated method in the package's own types (snowflakes, JSON, "none" as a zero value) and passes the
`db.DBTX` it was given, so transactions stay the caller's. Generated code is committed;
`make generate-check` (CI) fails when it is stale. Other packages go through the owner (`cases` for cases). The
migrations, by number:

| Migration | Owner | Tables | Purpose |
|---|---|---|---|
| `00001_settings.sql` | `settings` | `guild_settings`, `guild_settings_audit` | settings groups, one versioned JSON document per guild and group, and every version written |
| `00002_cases.sql` | `cases` | `cases`, `case_counters` | moderation cases numbered per guild, with their mod-log post (and the alert embeds it carries), last reason edit and what became of an action's DM (pending, sent, failed, off, skipped) |
| `00003_scheduler.sql` | `mod` | `scheduled_actions` | the ends of temporary bans ([Temporary bans](#temporary-bans)) |
| `00004_tags.sql` | `tags` | `tags`, `tag_names` | tags and every name they answer to |
| `00005_autoresp.sql` | `autoresp` | `autoresponses` | auto responses |
| `00006_sticky.sql` | `sticky` | `stickies` | sticky messages |
| `00007_levels.sql` | `levels` | `xp`, `level_roles` | levels |
| `00008_modlog.sql` | `modlog` | `message_cache` | content for delete/edit logs, purged after the TTL |
| `00009_antispam.sql` | `antispam` | `honeypot_hits` | every honeypot message acted on (one per burst), live or shadow |
| `00010_dashboard.sql` | `dashboard` | `dashboard_sessions`, `dashboard_audit` | signed-in dashboard sessions (keyed by the token's hash), and a row per dashboard change, sign-in and sign-out |
| `00011_binding.sql` | `binding` | `binding`, `binding_log` | the bound server (at most one row, made by a join, `via` = `join`; `adopt` is from versions that took it from the environment), and every bind, adoption and unbind |
| `00012_extrepos.sql` | `extrepos` | `extrepo_feeds`, `extrepo_packages`, `extrepo_posts` | each polled extension repository (validators, schedule, backoff), its packages and tombstones, and the outbox of announcements |
| `00013_extrepo_posts_channel.sql` | `extrepos` | `extrepo_posts` | `wait_channel`: the channel an outbox row's last failed attempt went to |
| `00014_message_log.sql` | `modlog` | `message_log` (and `message_cache`'s author name, avatar and thread parent) | every logged edit and delete, old and new text, kept for `message_log_ttl` ([ADR 0013](adr/0013-dashboard-history-and-actions.md) §6); `message_cache` loses its `created_at` index, the purge going by message ID |
| `00015_member_events.sql` | `modlog` | `member_events` | each person's joins, leaves, kicks, bans, unbans and name changes, kept for `member_events_ttl`; ensures `pg_trgm` for its name index |
| `00016_dashboard_audit_idx.sql` | `dashboard` | `dashboard_audit` | the audit list's indexes: `(guild_id, id DESC)` and `(guild_id, user_id, id DESC)` |
| `00017_attachment_copies.sql` | `modlog` | `attachment_copies`, `attachment_removed` | a row per attachment copied or tried (state, SHA-256, size, sniffed type), the files in `attachment_files` since `00069` ([ADR 0013](adr/0013-dashboard-history-and-actions.md) §16); the hashes an Admin removed, never stored again |
| `00018_cases_search.sql` | `cases` | `cases` | no column: indexes for the filters of the dashboard's case list, a trigram one on the reason among them ([ADR 0013](adr/0013-dashboard-history-and-actions.md) §5) |
| `00019_github.sql` | `github` | `github_repos`, `github_items`, `github_hint_threads`, `github_hint_dismissals` | each configured repository's check, state, backfill and poll progress and backoff; its issues and pull requests (no bodies: one issue-form answer; `title_tsv` for search); hints given per thread and extension, and dismissed threads ([ADR 0011](adr/0011-github-issues-and-references.md) §11) |
| `00020_github_search.sql` | `github` | `github_items` | `github_items_updated` `(guild_id, repo, updated_at DESC)`: `/issue search` across every state, newest updated first ([ADR 0011](adr/0011-github-issues-and-references.md) §7) |
| `00021_github_rename.sql` | `github` | `github_items`, `github_hint_threads` | their foreign keys to `github_repos` gain `ON UPDATE CASCADE`, so a repository's key can change in place |
| `00022_extrepo_lookup.sql` | `extrepos` | `extrepo_packages` | `name_key`, `keys` and `search`, the names `/ext` matches, with a GIN index on `keys` (exact answers), a trigram index on `search` and one on `lower(pkg)` for prefixes over listed rows (autocomplete), and a partial index on rows still without them ([ADR 0010](adr/0010-extension-repository-announcements.md) §13) |
| `00023_member_events_folded.sql` | `modlog` | `member_events` | `names_folded`, a row's names folded as the member search folds a query, with the trigram name index moved onto it |
| `00024_tag_state.sql` | `tags` | `tags`, `tag_state` | `tags.updated_by` (who last changed the body) and `tags.review` (an imported body with template syntax); `tag_state`, one version per server, bumped by every change to tags or names, which the index job polls to see another process's writes ([ADR 0016](adr/0016-tags.md)) |
| `00025_levels_engine.sql` | `levels` | `levels_flush` | the flush's commit marker: one row per guild whose `seq` reads the last XP batch that landed ([ADR 0015](adr/0015-levels.md) §5) |
| `00026_levels_members.sql` | `levels` | `xp` | `left_at` (NULL while the member is in the server); `xp_leaderboard_idx` replaced by `xp_rank_idx` `(guild_id, xp DESC, user_id) WHERE left_at IS NULL AND xp > 0`, the leaderboard's keyset and the rank counts ([ADR 0015](adr/0015-levels.md) §6) |
| `00027_levels_roles.sql` | `levels` | `level_role_syncs` | the role syncs' outbox: one row per member due a sync (`from_level` NULL: full), `next_at`, `attempts`, `gen` bumped by each merge, index `(guild_id, next_at)`; the function `levels_cum(level)`, the curve's total XP ([ADR 0015](adr/0015-levels.md) §6, §7) |
| `00028_extrepos_drop.sql` | `extrepos` | `extrepo_feeds`, `extrepo_packages`, `extrepo_posts` | dropped: the package split into `extindex`, `extannounce` and `extlookup` ([ADR 0017](adr/0017-extension-index-service.md)); nothing was deployed, so nothing is carried over. Down recreates them empty |
| `00029_extindex.sql` | `extindex` | `extindex_feeds`, `extindex_packages`, `extindex_changes`, `extindex_state` | each polled extension repository (validators, schedule, backoff, `seeded_at`), its packages and tombstones with `/ext`'s search columns and indexes, the change log (one row per changed index, `created_at` from the database's clock, deleted with its feed), and the last purged change ID per server; ensures `pg_trgm` |
| `00030_extannounce.sql` | `extannounce` | `extannounce_posts`, `extannounce_cursor` | the announcement outbox (one row per handed-off change set with its `change_id`, unique per server; no foreign key to the index) and the handoff's cursor per server |
| `00031_dashboard_session_member.sql` | `dashboard` | `dashboard_sessions` | `role_ids`, `permissions` and `owner`: the session's member as of its last access check, which each request checks capabilities on ([ADR 0018](adr/0018-access-control.md) §8) |
| `00032_module_runs.sql` | `modes` | `module_runs` | each feature module's last run per server: its mode, whether it was built (not a stand-in) and since when it runs so ([ADR 0020](adr/0020-module-modes.md) §4) |
| `00033_tag_options.sql` | `tags` | `tags` | `allowed_roles` (the roles whose members may use the tag; empty: everyone) and `delete_call` (a prefix command is deleted once answered) ([ADR 0016](adr/0016-tags.md), amendment `tags-options`) |
| `00034_honeypot_notice.sql` | `antispam` | `honeypot_notice` | the honeypot notice's message per server: its channel and message ID ([ADR 0021](adr/0021-honeypot-notice.md)) |
| `00035_autoresp_rules.sql` | `autoresp` | `autoresponses` | drops `response_embed`, requires `response_text`, makes 10 s the default cooldown and adds `updated_by` (who last changed the rule) ([ADR 0023](adr/0023-auto-responses.md)) |
| `00036_tag_embed.sql` | `tags` | `tags` | `embed` must be a JSON object; adds `review_notes` (why an imported body needs review) ([ADR 0016](adr/0016-tags.md) `tags-carl`) |
| `00037_levels_changes.sql` | `levels` | `xp_changes` | every XP change by staff or an import, with the XP before and after ([ADR 0015](adr/0015-levels.md) §6) |
| `00038_sticky_state.sql` | `sticky` | `stickies` | an embed or a text, never both; bounds of quiet time and message count; what is posted (`shown`, `posted_at`, `old_message_id`), the open post (`posting_after`, `posting_match`), `deleted` (kept until its copies are gone) and `updated_by` ([ADR 0024](adr/0024-sticky-messages.md)) |
| `00039_level_cards.sql` | `levels` | `level_cards` | how the rank and leaderboard cards look: accent, background, and the uploaded background image with a revision ([ADR 0015](adr/0015-levels.md) §17) |
| `00040_honeypot_card.sql` | `antispam` | `honeypot_notice`, `honeypot_hits` | `card`, a hash of the card the notice shows (`''` unknown), `message_id` 0 for a server that has had a notice and has none now, and a partial index for its ban count ([ADR 0021](adr/0021-honeypot-notice.md), amended) |
| `00041_secrets.sql` | `secrets` | `secrets` | credentials connected on the dashboard, encrypted, one per server and name ([ADR 0026](adr/0026-filing-issues-from-discord.md) §3) |
| `00042_github_filing.sql` | `github` | `github_filing_account`, `github_filing_targets`, `github_forms`, `github_filing_revocation` | the account issues are filed as (its token is in `secrets`), its repositories by GitHub's ID with the state of each, their issue forms as text, and the last replaced or disconnected token's revocation ([ADR 0026](adr/0026-filing-issues-from-discord.md) §1, §4) |
| `00043_dashboard_session_actor.sql` | `dashboard` | `dashboard_sessions` | `username` and `timeout_until`: the session's member as of its last access check, for the actions they take ([ADR 0025](adr/0025-moderation-tools.md) §10) |
| `00044_autoresp_images.sql` | `autoresp` | `autoresponses` | `image_channel_ids` (the channels where the rule also reads images, empty: none) and `show_extension` ([ADR 0028](adr/0028-text-in-images.md)) |
| `00045_unbans.sql` | `mod` | `scheduled_actions` | `wake_at` (when the loop looks at the row next, with the due index on it) and `started_at` (the bot is lifting the ban); `unban` the only action ([ADR 0025](adr/0025-moderation-tools.md) §3) |
| `00046_cases_expiry.sql` | `cases` | `cases` | the source `expiry`: the bot's own unban at the end of a temporary ban ([ADR 0025](adr/0025-moderation-tools.md) §3) |
| `00047_mod_channel_actions.sql` | `mod` | `mod_channel_actions` | what staff did to channels: a row per purge, slowmode, lock and unlock, with its state, result and filters; kept ([channels.md](channels.md#history)) |
| `00048_autoresp_tag.sql` | `autoresp` | `autoresponses` | `response_tag_id`, the tag a rule answers with in place of `response_text`, exactly one of them set; no foreign key ([ADR 0023](adr/0023-auto-responses.md) `autoresp-tag`) |
| `00049_mod_channel_locks.sql` | `mod` | `mod_channel_locks` | the channels the bot locked: the state, the plan (what was there before and what was set), the end and the retries; at most one per channel that hasn't ended, ended ones kept ([below](#channel-locks)) |
| `00050_github_filings.sql` | `github` | `github_drafts`, `github_filings` | what members are writing, and each issue submitted with what became of it; the sequence `github_filing_numbers` counts them ([ADR 0026](adr/0026-filing-issues-from-discord.md) §9, §11) |
| `00051_mod_audit_cursors.sql` | `mod` | `mod_audit_cursors` | how far the audit log was read for native cases, by entry type ([ADR 0025](adr/0025-moderation-tools.md) §9) |
| `00052_extindex_since.sql` | `extindex` | `extindex_feeds`, `extindex_changes`, `extindex_packages` | `top_code`, the highest version code a package was ever listed with; `current_at`, when a check last found the stored packages current or made them so, and `since`, its value before a change set ([ADR 0027](adr/0027-fixed-replies.md) §1) |
| `00053_github_fixes.sql` | `github` | `github_mentions`, `github_asks`, `github_fixes` | which channel waits for which issue and what came of telling it; the newest messages that named it there and whom each says to ping, never the text; and each closing some channel waits for, with the publish it was tied to ([github.md](github.md#fixed-replies)) |
| `00054_levels_change_request.sql` | `levels` | `xp_changes` | `request`, what asked for a change (an interaction, a dashboard dialog), unique per actor, so one sent again is made once ([ADR 0015](adr/0015-levels.md) §10) |
| `00055_github_filing_staff.sql` | `github` | `github_filings`, `github_filing_blocks` | the status `rejected`, and what staff did to an issue (retried, closed with or without a comment, its text removed; who and when); who may not file, until when, why and by whom, dropped once over ([ADR 0026](adr/0026-filing-issues-from-discord.md) §8, §10) |
| `00056_tag_placeholders.sql` | `tags` | `tags` | no column: flags the tags that hold a placeholder of the amendment `tags-placeholders` as plain text for review, which keeps their output ([ADR 0016](adr/0016-tags.md)) |
| `00057_mod_lockdown.sql` | `mod` | `mod_channel_locks` | `failure`, why a lockdown couldn't lock the channel or left it open, `relocked`, a lock from before it that it makes again, and indexes for the running lockdowns and their locks ([channels.md](channels.md#lockdown)) |
| `00058_honeypot_hits.sql` | `antispam` | `honeypot_hits` | `app_id`, the user-installed app that posted the message, and `delete_error`, why its message couldn't be deleted (both `NULL` for none and in older hits); an index for a member's hits newest first in place of the one on the member, and one for the hit that opened a case ([ADR 0013](adr/0013-dashboard-history-and-actions.md) §12) |
| `00059_shadow_log.sql` | `shadowlog` | `shadow_log` | what features would have done, 14 days and 5,000 a feature; `place_id` is the channel whose permissions decide who sees it (a thread's parent), indexes on `message_id` and `channel_id` serve the deletes ([ADR 0031](adr/0031-shadow-log.md)) |
| `00060_levels_reward_roles.sql` | `settings` | `guild_settings`, `guild_settings_audit` | no column: rewrites the `levels` documents and every audit row of them, `shadow` becoming `reward_roles` and, where it was on, `announce` `off` ([ADR 0020](adr/0020-module-modes.md)) |
| `00061_extindex_top_at.sql` | `extindex` | `extindex_packages` | `top_at`, when the highest version code so far was first listed, and `top_since`, when the index was last known to be current before that; `first_at`, when the package itself was first listed; filled from `version_at` and the change log for what is stored ([ADR 0011](adr/0011-github-issues-and-references.md) §9) |
| `00062_github_hint_open.sql` | `github` | `github_hint_threads` | `open`, whether the hint showed an open issue for the extension, now part of the key: one with only fixed issues doesn't hold back a later one ([ADR 0011](adr/0011-github-issues-and-references.md) §9) |
| `00063_one_switch.sql` | `settings` | `guild_settings`, `guild_settings_audit` | no column: `tags.shadow` and `extannounce.enabled` go, a module On they kept silent becomes Shadow; `log_messages`, `log_members` and `log_member_updates` move from `shared` to `modlog`. Each group changed gets a version by `upgrade`, a new `via`; those before stay as written ([ADR 0020](adr/0020-module-modes.md)) |
| `00064_attachment_copies_kept.sql` | `modlog` | `attachment_copies` | loses `protected_until` and its index: a copy is kept while the cache or the log lists its file ([ADR 0013](adr/0013-dashboard-history-and-actions.md) §16) |
| `00065_attachment_copies_off.sql` | `settings` | `guild_settings`, `guild_settings_audit` | no column: `modlog.attachment_copies` stored as `true` becomes `false`, a revision by `upgrade` |
| `00066_levels_imports.sql` | `levels` | `levels_imports` | the last import of each server: when, what it changed and whether what follows it was done ([ADR 0032](adr/0032-feature-pages.md) §1) |
| `00067_saved_commands.sql` | `settings` | `guild_settings`, `guild_settings_audit` | no column: `mod.saved_timeouts` becomes `mod.saved_commands`, each item with `command` `timeout`, a revision by `upgrade` ([ADR 0035](adr/0035-saved-commands.md) §8) |
| `00068_who_can_file.sql` | `settings` | `guild_settings`, `guild_settings_audit` | no column but a comment on `guild_settings.value`, which says it ran: who may file moves into `github.filing_only`, `filing.mode` following, revisions by `upgrade` ([ADR 0032](adr/0032-feature-pages.md) §8) |
| `00069_attachment_files.sql` | `modlog` | `attachment_files` | the copied files, each once by its SHA-256; not in the backup ([operations.md](operations.md#backups)) |
| `00070_member_events_names.sql` | `modlog` | `member_events` | `names_folded` is never NULL, and the index of the rows without it goes |
| `00071_filing_reason.sql` | `github` | `github_filings` | no column: the reason `untrusted`, stored until 00068, becomes `not_allowed` |
| `00072_modlog_unread.sql` | `modlog` | `message_cache`, `attachment_copies` | lose `edited_at` and `fetched_at`, which nothing read; a cached message without its author's name gets the tag |
| `00073_antispam_unread.sql` | `antispam` | `honeypot_hits`, `honeypot_notice` | lose `channel_id` and `message_id`, and `updated_at` |
| `00074_levels_unread.sql` | `levels` | `xp`, `level_cards` | lose `last_award_at` and `updated_at` |
| `00075_extindex_unread.sql` | `extindex` | `extindex_feeds`, `extindex_packages` | lose `checked_at` and `changed_at`, `source_ids` and `updated_at` |
| `00076_extannounce_unread.sql` | `extannounce` | `extannounce_posts` | loses `message_id` |
| `00077_binding_unread.sql` | `binding` | `binding` | loses `bound_at`: `binding_log` has it |
| `00078_mod_unread.sql` | `mod` | `scheduled_actions` | loses `finished_at` |
| `00079_retired_settings.sql` | `settings` | `guild_settings`, `guild_settings_audit` | no column: the keys no setting has any more go (`shared.staff_roles`, `antispam.exempt_roles` and `shadow`, `levels.enabled` and `exempt_roles`, `github.hint_exempt_roles`, `tags.manager_roles`), revisions by `upgrade` |

Rules the tables carry (the migrations' tests in `internal/db` pin them):

- **Scheduled actions** (`scheduled_actions`): one row per temporary ban, `pending` until it ends as
  `done` or `cancelled`. A user has at most one pending row (a partial unique
  index), so a stale unban never lifts a later ban. How a row is written, looked at and ended:
  [Temporary bans](#temporary-bans).
- **Tag names** (`tag_names`, key `(guild_id, name)`): a tag's primary name and its aliases share one
  case-insensitive name space per guild (one unique index on `lower(name)`), so an alias can't take
  another tag's name or the reverse; a name can only point at a tag of its own guild (a composite
  foreign key). The `tags` package keeps the rest:
  - it trims and NFC-normalises every name before storing or comparing it, and compares through
    SQL's `lower()` only (`lower(name) = lower($1)`), never Go's case folding. The schema refuses
    what must never be stored: 1 to 64 characters, no leading or trailing spaces, no control
    characters;
  - a tag gets its primary name in the transaction that creates it, and has exactly one;
  - removing an alias deletes with `AND NOT is_primary`, so it can never take the primary name; a
    tag and all its names go only by deleting the tag, through the `tags` package (the foreign key
    cascades);
  - promoting an alias to primary is two statements in one transaction, demote the old primary then
    promote the alias (the one-primary index is checked per row, so a single swapping `UPDATE` can
    fail); `TestTagNameRules` runs both;
  - `lower()` follows the database's locale (the image's `en_US.utf8`, so `É` and `é` collide).
- **Derived values aren't stored**: a member's level comes from their XP, and a sticky message's count
  of messages since its last repost is kept in memory (a restart starts it again).

### Cases and the audit log

Discord writes an audit log entry for every ban, kick and timeout, including the bot's own. The rule
that keeps one case per action:

- The module that takes an action opens its case (anti-spam, the `mod` commands and routes), with
  `source` `antispam`, `bot` or `dashboard` and no `audit_entry_id`, and posts it to the mod log after its
  transaction commits, together with its own alert: the case post is the alert, one message per
  action ([cases.md](cases.md#mod-log-posts)).
- Cases from the audit log (`source = 'audit'`, `internal/mod/native.go`, [ADR
  0025](adr/0025-moderation-tools.md) §9) are opened only for entries whose actor
  isn't the bot (`ID()`), and always carry the entry's ID. An entry comes by its event and by the job
  `native`, which reads the log from the cursors in `mod_audit_cursors`, page and cursor in one
  transaction; `cases.CreateAudit` numbers it once. An entry recorded already takes no number; of two
  transactions at the same entry the second fails on the unique index on `audit_entry_id`
  (`ErrRecordedMeanwhile`): a handler is done then, the job records its page again. A check constraint
  holds `source = 'audit'` exactly when `audit_entry_id` is set.
- Lock order: a transaction that opens a case and touches a `scheduled_actions` row takes the case's
  number first.
- `main` hands `modlog` the `core.NativeCases` of `mod`: while `Active`, `modlog` posts no mod actions and
  `mod` posts their cases, so each is posted once.
- The mod log skips the bot's own entries as well, since the acting module posts its case and alert
  ([logging.md](logging.md#mod-actions)).

### Moderation actions

Every action of `mod` is a core ([ADR 0025](adr/0025-moderation-tools.md) §1), the one path of its
command and its dashboard route:

- **`Prepare…(ctx, Actor, Target, Options)`** makes every check of the action but its capability, in the
  order of [commands.md](commands.md#refusals), and does nothing. It answers a `Prepared`, or a refusal: the
  `core.Msg` the moderator reads.
- **`Prepared.Run(ctx)`** carries it out: Discord's call, the DM, the case, its post. It answers an
  `Outcome` (the case, the DM's fate, whether it happened, the cause if not), or a refusal only
  Discord or the database can give (a user already banned, no such case). A failure without a clear
  answer (`Outcome.Unanswered`) is never told as one: the action may have happened. A read of Discord
  the action needs first is wrapped in `errDiscordUnavailable`: nothing was tried. Each step that
  follows a done action has its own 5 s deadline.
- **`Actor`** is who acts: the member, their user name, and the source their cases get. **`Target`** is
  who is acted on, as read for this action, never from the member cache.

| | Command (`actions.go`) | Dashboard (`sectionactions.go`) |
|---|---|---|
| Capability | the host's gate, from the command's `Caps` | the dashboard's gate, from the route's `Need` |
| Actor | the interaction's member, source `bot` | `GetMember` of the viewer, the capability and a timeout checked again on it (`actingMember`), source `dashboard`; for a channel or a reason the session's member, read at most 30 s before |
| Target | the interaction's resolved user | `GetMember`, and `GetUser` for someone not in the server (`lookupTarget`) |
| Refusal | the ephemeral answer | `409` `refused` |
| Outcome | `Outcome.Answer()`, deferred by `runAction` | `ActionResult`, or `502` (`carryOut`) |
| Discord unreadable | `Discord unavailable. Nothing done.` | `503` `discord_unavailable` |
| Sent twice | – | `actOnce` for every action about a person (`once.go`) |

**Adding one**: write its `Prepare…` with the signature `prepareFunc`, its answer in `Outcome.Msg` if the
general ones don't fit; the command is `runAction` with it (or its own deferral and then `runDeferred`,
when it has no target or its `Prepare…` reads Discord), the route is `actOnce` with it and the options read from its body (its path and types in `api.go`, its
name in `memberActions`, its capability in `memberCap`); on the web it is an entry of `actions` in
`web/src/sections/mod/actions.tsx`. `TestSameOnBothSurfaces` takes a row, and `memberRoutes` for the tests of every route. No permission,
hierarchy or target check goes in a command handler or a route.

**About a channel**, the target is a `place` (`place.go`): the channel, and the one whose overwrites count (a
thread's parent). `placeRefusal` is every permission check, the moderator's and the bot's, `begin` and
`finish` keep the action's row, and the row tells the result (`Outcome.Row`, `Outcome.Audit` for the audit
trail). A purge has two steps: `preparePurge` picks the message IDs, `prepareDelete` checks again and
deletes those and no others, whoever asks. The route is `actInChannel` with the `Prepare…`; its name goes in
`listChannels`, the web's `actions` of `channels.tsx` and `channelActionLabels`.

### Temporary bans

[ADR 0025](adr/0025-moderation-tools.md) §2 and §3; what members and staff see is in
[commands.md](commands.md#temporary-bans). What matters to code that touches bans:

- **The ban lock** (`banlock.go`): one mutex per user, held from the ban's read to the last record of
  what was changed. Everything in `mod` that changes a ban runs inside `withBan`, or, for the loop,
  under `tryLock`. A new action that bans or unbans does too.
- **The row comes first.** A temporary ban's row is committed before its DM and its ban, so whatever
  stops the bot, something looks at the ban later. Nothing is lifted from memory: `settle` reads the
  ban and brings the row in line, for the commands and the loop alike.
- **The marker**: the ban's reason starts with `Tempban <row id>`, never translated. Only a ban that
  carries the pending row's marker, with no later `ban` or `softban` case by the bot, is ever lifted.
- **`started_at` is written before the unban**, and cleared when Discord refuses it: a ban found gone
  was lifted by the bot if it is set, by someone else if not.
- **`wake_at`** is when the loop looks next: a minute after the row is written, then at the end;
  5 s later while a command holds the lock; 1, 2, 4 … 60 minutes after a failed look, at the end if
  that comes first; at once after a ban or unban in the audit log. It is written after a look only if it still has the value the look
  started from, so a wake-up during a look isn't lost.
- **The loop** (job `unban`) is one goroutine: the oldest due row, 30 s a look, then sleep until the
  next `wake_at`, a signal or a minute. It pauses while a global rate limit lasts (`ratelimit.Global`).
- **A ban placed outside the bot on top of a temporary one can't be seen**: Discord keeps the first
  ban and logs nothing. It is lifted at the end; `/ban` makes the ban permanent.

`TestStops` stops the bot between every two steps; a new step gets a point there.

### Channel locks

[ADR 0025](adr/0025-moderation-tools.md) §7; what staff see is in [channels.md](channels.md#locks).

- **A command only records** (`locks.go`): it writes the action's row and the lock's state
  (`applying`, `active`, `lifting`, `ended`) in one transaction, wakes the feeder and waits up to 10 s
  for the result. Every change of state is a compare-and-set.
- **The feeder** (`lockwork.go`, job `locks`) is the only code that queues lock work, at most 16 items and one
  per channel: at start, at a signal, and every minute, when it also ends the locks whose time has come. It waits
  until the bot's member and the server's roles are cached: planned without them a lock would shut staff out.
- **An item starts from what is there**: it reads the lock and the channel, and makes what is missing. So
  one that stopped anywhere is simply run again.
- **The plan** (`lockplan.go`, pure) is stored before the first change. Per overwrite and
  permission it holds the state before and the one set; one at neither is someone else's and is left alone.
- **`unsure_until`**: a write without a clear answer may still land. Until a read a minute later finds
  the channel as it should be, the lock is neither `active` nor `ended`. After a start every unfinished
  one with a plan is unsure, since the bot may have stopped during a write.
- **Locking again** (`lockScene.again`) plans anew from the channel as an unlock would leave it now, so the
  unlock gives back the same as before. That holds for any edits: `TestLockAgainPlan`.

**A lockdown** (`lockdown.go`, [ADR 0025](adr/0025-moderation-tools.md) §8) only records too: one transaction
writes its row and a lock per channel, another turns those to `lifting`. The feeder and its items do
the work as for single locks.

- **`lockdown_id`** marks its locks. Those it made have it as their `action_id` too; one that was there before
  has another and is only held: it doesn't end while the lockdown lasts, and is let go at the end. A held
  one whose channel was open is made again (`relocked`) and counted with the lockdown's own.
- **Which channels** is `lockScene.public`. The `version` of a preview is a hash of their IDs, compared inside
  the transaction that starts it.
- **Row locks**: a transaction takes the lockdown's row before its locks'. An item only changes its lock;
  the feeder counts (`tendLockdowns`), so two items never wait for each other.
- **The count and the posts** are made by whoever sets `counted` in the row, so once.

`TestLockStops` stops the bot before and after every step; `TestLockRestores` locks and unlocks random
overwrites with random edits in between.

## Settings

A setting is one fixed-shape value per guild (a channel, a role list, a toggle, a limit), or a bounded
list of records with no identity of their own, or identified by a natural key of their own value,
read and written as one value (the saved commands, ADR 0004 amendments `settings-records` and
`records-strings`); records staff add, remove or edit one at a time are feature data with their own
tables. Settings come in groups: `shared`
(`core.Shared`: the mod log's channel, language and bot profile, spec in `settings`), `access` (`access.Settings`:
the groups, grant overrides and scope overrides; [access.md](access.md)), `modules` ([Module modes](#module-modes)), and one per module that has
settings (`antispam`, `modlog`, `extensions`, `extannounce`, `extlookup`, `github`, `filing`, `tags`, `levels`, `mod`, `emoji`), each declared next to its `Settings` struct
([ADR 0004](adr/0004-settings-in-database.md)).

- **Spec.** A group's `settings.Spec` lists one field per leaf of its struct, built with the
  constructors `Bool`, `Int`, `Duration`, `String`, `Enum`, `Channel`, `Channels`, `Role`, `Roles` and
  `Records` (at most `MaxItems` records whose fields are `Enum`s, `Duration`s, `String`s and
  `Channel`s, one of them optionally the natural key, described by
  `FieldInfo.Items`), each with a key (`[a-z][a-z0-9_]*`), an accessor (`func(*T) *V`) and form options (section
  key, optional, maximum length, channel types, the setting it depends on: `Opts.When`); every field has a section, a section's fields
  listed together. One list drives encoding, decoding, text input
  and the dashboard form. `Spec.Scopes` (`ScopeRef`: a scope of the module, a section key, the field it follows and the choice it
  counts with) places the module's lists of members in the form (`Group.Scopes`), storing nothing: they are saved in the
  `access` group ([ADR 0032](adr/0032-feature-pages.md) §5). `settings.CheckSpec` checks a spec; each group's tests call it.
- **Text.** The title, sections, labels, help and choice labels aren't in the spec: each is a
  catalog message in the group's namespace whose ID the keys derive (`<group>.settings.title`,
  `<group>.settings.section.<section>`, `<group>.settings.<key>.label`, `.help`,
  `<group>.settings.<key>.<value>`, record fields under `<group>.settings.<key>.<item>.`; ADR 0007
  §5). `main` loads the catalogs once and gives `settings.NewRegistry` their
  English (`Catalog.English`); `Describe` and `Register` resolve each `FieldInfo`'s and the title's
  `core.Msg` through it and refuse a spec whose messages it lacks (`CheckSpec`). The CLI loads the
  catalogs in its `open` and shows the English title; the dashboard renders the text per request
  locale. `cmd/kei-kun`'s tests check the reverse: every settings message belongs to a group of
  `settingsList`.
- **Document.** A group is stored as a JSON object: IDs as decimal strings, durations as
  `duration.Format` writes them, whole units largest first (`"30s"`, `"1d12h"`; Go's `"36h0m0s"`
  still decodes), enums and strings as strings, lists as arrays, records as arrays of objects
  holding every item field (keys no item field knows are dropped: `Doc.Dropped`, logged by
  `Register` and the write that removes them; a change to `null` is refused), an unset ID as
  `null`. Decoding starts from
  the defaults, so an absent key takes its default; a value that doesn't decode is a
  `core.FieldError` for its key, as is a blank string that isn't optional or one with whitespace at
  either end (text input is trimmed, so every stored string reads back from its text) (IDs and lists may always
  be unset; requiring one is `Validate`'s rule). Keys no
  field knows are reported and kept: writes patch the stored document.
- **Validation.** `Validate` returns `core.FieldError`s (values) by key, joined; a cross-field rule names the
  field to change. Its message is a catalog ID with named arguments (`core.ErrBetween(key, low,
  high)`, `core.ErrAboveZeroWhen(key, setting, value)`, …): the CLI shows keys and values
  (`err.Error()`), the dashboard labels, choice labels and role names (`settings.FormMessage`). Any other error is about the group as a whole. Bounds live only in `Validate`. A
  stored document's problems are reported in one list: the values that don't decode, then
  `Validate`'s on the rest (fields that didn't decode keep their defaults for it, and its problems
  about them are dropped), so one edit can repair everything. An item field's problem is named
  `core.ItemField(key, n, field)` (`saved_commands.2.duration`), an item's `core.Item(key, n)`;
  settings compare by the name's first part (`core.SettingKey`), so a problem in one item stands
  for the whole setting.
- **Store.** `guild_settings` holds one row per guild and group: the document and a version.
  `guild_settings_audit` keeps every version written, with who (`actor_id`: the staff member, or
  the user a CLI write names with `--by`) and how (`via`: `seed`, `cli`, `dashboard`, `upgrade`); a change's old value is the previous version's row (`Group.History` pairs
  them). A write is one transaction: lock the row, check the base version (`ErrConflict` if it
  moved), patch, decode and validate the whole document (`ValidationError`), write version + 1 and
  its audit row. A patch sets keys (`null` clears an ID or list) and resets keys, which removes
  them so they take their defaults; keys it doesn't touch are kept, unknown ones included. Known
  keys are stored in canonical form (`"1h30m"`, `"1w"`), and a patch that changes no value (values
  compared decoded, so `"36h0m0s"` and `"1d12h"` are the same) writes nothing.
  A migration that reshapes a group's document rewrites all its audit rows the same way (ADR 0004).
- **Registry.** `settings.Register` (the bot) stores the defaults of a missing row once, as revision 1
  (`via = 'seed'`), then loads the row. An invalid row gives no `Live` and its problems, for that group
  only; `settings.Unavailable` stands in for the module (Down, with the problems). `Describe` (the
  CLI) adds a group without touching the database; `Load` and `Write` never store the defaults; `Since` says when a setting took the value it has (by the history). `Group.Set` (the
  dashboard) is `Write` plus the install: the snapshot and, if the module runs, its `Live` take what
  the locked row holds, the new value or, on a conflict, the current one. A mutex per group around
  the transaction and the install keeps installs in commit order. One process writes live values;
  a CLI write applies on the next start.
- **Live values.** A module takes `core.Source[Settings]` and reads `Current()` once per use, so a
  `settings.Live` (an atomically swapped, immutable snapshot) can replace `core.Fixed` without the
  module changing. Derived state (anti-spam's duplicate `Detector`) is rebuilt by comparing what it
  came from.

- **Wiring.** `cmd/kei-kun` registers every group of its `settingsList` (spec, field) at
  start and passes each module its `Live` values. A group whose
  stored document is invalid leaves its modules (for `shared`: every module that takes it) down as
  `settings.Unavailable`, its problems named `group.key`; the rest of the bot starts.
- **CLI.** `kei-kun settings`: `cmd/kei-kun` describes every group of the same `settingsList` with
  `Describe` (so a new group needs no CLI code) and `internal/settingscli` uses `Load`, `Write` and
  `History`: `show` formats values with `FormatText` (quoted as shell words), `set` parses them with
  `ParseText` and writes over the version it just loaded (a stale one is a conflict, nothing
  written) and reports the keys whose stored value changed, `reset` writes a `Patch.Reset`. Writes are `via = 'cli'`, with `--by`'s user as the actor if given. It never seeds
  and installs nothing: the bot picks the change up at its next start
  ([configuration.md](configuration.md#settings-cli)).

## Module modes

Every feature module (anti-spam, logging, tags, auto responses, sticky messages, levels, GitHub, extension announcements, extension
lookup, moderation; `staticModules()` entries marked `feature`) runs in a **mode**, the `modules`
settings group's value for it ([ADR 0020](adr/0020-module-modes.md); Protected keys, Off by default,
decoded key by key so one bad value turns only its module Off and is listed as a problem). The mode
applies at start:

- **Off**: the module isn't built. A stand-in (`settings.StandIn`) keeps its name, its static
  permissions (the invite asks for every module's; the permissions row checks only running ones)
  and its access declarations; it registers no command, component, chain step or dashboard section,
  and its health row reads Off (never Down, never unhealthy). Of `tags`, `autoresp`, `sticky` and
  `levels`, whose content can be prepared while they are Off, `featureBuild.offPages` builds the module
  for its dashboard section only ([ADR 0032](adr/0032-feature-pages.md) §7): on Discord access that
  refuses every write, the mod log's too, with `EnterOff` called and the host still given the
  stand-in, so none of its jobs, listeners or commands starts and what those keep in memory isn't
  loaded; with invalid settings there is no section. What Off leaves behind (anti-spam's
  posted honeypot notice, the posted stickies) is its `staticModules()` entry's `offNote`, a catalog message the Modules
  API serves and the mode control shows at Off; its `onNote`, shown at On, says what starts with it (tags, extension
  announcements).
- **Shadow** (only modules that implement `core.Shadowable`: anti-spam, tags, auto responses, sticky messages, levels, GitHub and
  extension announcements): the module is built on `modes.ShadowREST` (reads pass, every other
  request is refused with a warning) and `modes.ShadowPoster` (only posts to the current
  `shared.log_mod` pass), `EnterShadow` is called, the host registers none of its commands or
  components and forces its chain verdict to `Pass`. It does everything except the Discord write:
  anti-spam detects, records and posts a grey `… skipped (Shadow)` alert; tags logs prefix
  calls; auto responses log each answer; sticky messages log each due post; levels counts XP and logs role changes and announcements; GitHub syncs its index and logs
  replies and hints; extension announcements render and log each post. Each would-do is also an entry of the
  [shadow log](shadowlog.md). Modules get the bot's own
  ID through a wrapper (`botSelf`), never the `bot.Client`, so the wrappers are their only way to
  write.
- **On**: the module runs.

A module that runs (Shadow or On) after a run that was Off, Down or absent is `Resume`d first when it
implements `core.Resumer`; a failed Resume gives the stand-in Down and saves no run, so the next start
retries. The runs are saved (`module_runs`) only once the host started; then one embed on the mod log
names each module whose mode changed, with who saved it and when (the `modules` group's history).
Inner switches that keep a running feature silent (`github.hints` and `github.fixed`
at `trial`) stay their modules' own settings, live, and have no effect in Shadow. A module On reports
each that is silent in its health row's `Silent` (setting keys); `/status`, the Overview and the
feature's page show them by the setting's silent label from the catalog (`settings.Opts.Silent`:
"Issue hints: Shadow"). A change of mode takes a restart: the
dashboard offers one ([dashboard.md](dashboard.md#modes-and-the-restart),
[operations.md](operations.md#restart)). Anti-spam's behaviour: [antispam.md](antispam.md#shadow-mode).

## Memory budget

The bounds of every in-memory structure, and what each costs when full. This is **an estimate, not a
measurement** ([ADR 0014](adr/0014-action-queue.md) §7): sizes per item are guesses from Discord's
limits, and the total is a worst case that needs every bound full at once. A new bounded structure
adds its row in the branch that adds it.

| Structure | Bound | Worst case (estimate) |
|---|---|---|
| Host: `modlog`'s shard queues, running events included | 10 000 events and 24 MiB estimated (3 MiB per shard, ¼ kept for protected events) | ≤ 26.7 MiB (estimate at 0.9×) |
| Host: the chain's shard queues, running events included | 10 000 events and 24 MiB estimated | ≤ 26.7 MiB beyond `modlog`'s (shares its creates) |
| Host: `cmdsync`'s shard queues | 10 000 events and 4 MiB (512 KiB per shard) | ≤ 4.5 MiB |
| Host: `levels`' shard queues (member events, `GuildReady`) | 10 000 events and 4 MiB (512 KiB per shard) | ≤ 4.5 MiB |
| Host: `shadowlog`'s shard queues (deletes of messages, threads and channels) | 10 000 events and 4 MiB (512 KiB per shard) | ~0: its handlers wait for nothing |
| Host: interactions in flight | one goroutine each, under their command's timeout | < 5 MiB |
| Anti-spam: the action queue, running actions included | 1000 items and 512 MiB estimated (½ of each for delete batches) | ≤ 569 MiB (estimate at 0.9×; ~507 MiB at the measured 1.01×); < 1 MiB normally |
| Anti-spam: the duplicate `Detector` | 100 000 posts, keys as 8-byte hashes | ~22 MiB (per post with 11 keys: ring slot 16 B, post 56 B, keys 96 B, user entry ~72 B); ~1 MiB normally |
| Anti-spam: `recent` | 16 384 settled claims, plus pending ≤ ~1013 (the action queue's bound) | ~6 MiB (~380 B per claim, its own user, reason string included); ~2 MiB in a real raid |
| `logpost` | 1000 posts and 16 MiB per channel; 4 log channels, plus one draining after a channel change | 80 MiB |
| `logpost`: the `First` lane | 4 waiting posts per channel past its bounds, each refused over 32 KiB or with files (a notice is ~5 KiB) | ≤ 128 KiB a channel, ≤ 640 KiB over 5 channels |
| Drop notices (`dropnote`): anti-spam's full and shutdown periods (G5b); one per observing owner in the host (`modlog`, G17) | 10 000 subjects a period (100 listed), counts per kind; the host's periods hold counts only, one per protected event type (≤ 9) | ≤ 1.1 MiB (≤ 512 KiB a period, measured ~290 KiB at 10 000 subjects, anti-spam's two ~250 and ~290 KiB through the queue; `Forget` and re-`Note` churn at the cap plateaus at ~549 KiB, reached only after ~20M churns in one period; the host's period ≤ 16 KiB, measured ≤ ~6.3 KiB opened and given a million drops, runtime noise included); ~0 normally |
| `modlog`: recently left and parked | 1024 each | < 1 MiB |
| `modlog`: the files waiting to be copied, and the authors' hourly quotas | 2000 files of < 1 KiB (a name, a URL); 10 000 authors | ≤ ~4 MiB; ~0 normally |
| `modlog`: the files being copied, and served | 3 downloads of ≤ 25 MB (`attachment_max_size`), each held whole and twice more while it is written, and by its connection until that runs another statement with parameters; a part of 1 MiB for each file served | ≤ ~220 MiB measured with three of 25 MB, ~70 MiB of 8 MB (the default); after them up to ~60 MiB, 20 MiB |
| `modlog`: the posts waiting for their files, and the files being uploaded | 500 posts, each with its message's text (≤ 4000 characters, an edit's twice) and file list; one upload at a time, ≤ 20 MiB, whole in the request's buffer | ≤ ~20 MiB; ≤ ~60 MiB while one is sent, by calculation (the buffer doubles); ~0 normally |
| `extindex`: one index fetch | body capped at 32 MiB decompressed, then parsed as a stream into ≤ 20 000 packages | ~32 MiB body + ~20 MiB model while a poll runs |
| `extindex`: the catalog read (`Extensions`) | 20 000 extensions, 100 000 words, 4 MiB of names; 50 packages a page | ≤ 2 MiB held measured (`TestScaleCatalog`), a page ≤ ~10 MiB |
| `extannounce`: the handoff | 5 change sets at once, each capped at 2 MiB of JSON | ≤ 10 MiB while it runs; a few KiB for real publishes |
| `extannounce`: the posts whose list was opened last | 4 posts and 4 MiB of stored JSON together (always the last one); one read and decoded at a time | ≤ 14 MiB held measured (`TestScaleKeptLists`; 4.6 MiB for four updates of 1700 packages); a post being decoded up to ~8 MiB more, briefly |
| `posthere`: the cooldown of posted answers, and the answers with files being posted | 2000 entries, a channel or a member each; 2 answers of ≤ 4 MiB of files | < 1 MiB; ≤ ~8 MiB, briefly |
| `github`: one response (a sync page decoded as a stream into its items; a run holds one page) | 16 MiB decompressed | 16 MiB |
| `github`: open resyncs in progress, the numbers each listed | 10 repositories × 500 pages of 100 | ~4 MiB (8 B a number), up to ~8 MiB while an appended slice grows |
| `github`: the live lookups' negative cache | 1000 entries | < 1 MiB |
| `extissues`: the snapshot `github` publishes (the matcher, and per held extension its name, its open issues' numbers, newest 3 open issues and newest 3 fixed ones) | 20 000 extensions; names of at most 100 000 words and 4 MiB (names and forms); 3 open and 3 fixed issues per extension, the fixed from at most 1000 closings of each of 10 repositories, titles cut to 101 runes, names to 61, links built when read | ≤ ~82 MiB a map (matcher ≤ 26 MiB measured in its worst shape, open issues ≤ ~32 MiB: 60 000 × a 404-byte title and 80 B, their numbers ~16 MiB measured for 1.6 million listings of 8 B, fixed ones ≤ ~6 MiB; 0.3 MiB measured for 600 closings, `TestScaleCatalogFixed`); a rebuild holds the old map besides the new: ≤ ~137 MiB when it reuses the matcher (issue and repository changes), ≤ ~164 MiB when the catalog or `hint_ignore` changed (at most every 10 minutes, the catalog's read included: its result ≤ the bounds, its page ≤ ~10 MiB); 30.3 MiB measured for 10 × 50 000 open issues and a catalog at the bound (`github` `TestScaleCatalog`), the catalog read holding ≤ 2 MiB (`extindex` `TestScaleCatalog`) |
| `github`: the reply queue (references and hints), running replies included | 100 items and 1 MiB estimated, hints at most half of either (a reference reply well under 1 KiB; a hint ≤ ~1.5 KiB: 3 issues with titles of 101 runes and their links) | ≤ 1.2 MiB (estimate at 0.9×); ~0 normally |
| `github`: the references' limits | 10 000 references, 10 000 members (≤ 10 times each), 1000 paused channels | ~4 MiB |
| `github`: the mentions' limits | 10 000 members (≤ 10 times each) | ~3 MiB |
| `github`: a matcher and the change sets it reads, while a closed issue waits and a set is new to it | one matcher at the catalog's bound; 5 sets of ≤ 2 MiB of JSON | ≤ 26 MiB and ~20 MiB, for seconds after a publish; 0 otherwise |
| `github`: the mentions due, while the `fixes` job tells them | 10 000 rows of titles and packages | ≤ ~10 MiB; ~0 normally |
| `github`: the hints' limits | 10 000 members, 10 000 member-extension and 10 000 channel-extension entries (a package name and a time); the last 5 would-be hints in Shadow | ~5 MiB |
| `github`: the issue forms and a response of the filing client | 10 repositories × 50 forms, each its file, name and problem of ≤ 100 characters, not its text; one form at a time parsed, ≤ 64 KiB, ≤ 5000 YAML nodes and ≤ 256 KiB of text with aliases followed; one response ≤ 4 MiB decompressed, a page of 30 issues looked through ≤ 16 MiB | ≤ ~1 MiB, ≤ ~8 MiB more while a form is parsed, ≤ 16 MiB in flight |
| `github`: the filings waiting to be told on their card | 200 filings, an interaction's token each; the texts stay in the database, one read at a time | < 1 MiB |
| `mod`: ban locks | one per ban action in progress | < 100 KiB |
| `emoji`: adds in flight, each holding its image from the download to the end of the create | 3 admission slots × 256 KiB, plus the one create's ~350 KiB of base64 | < 1.2 MiB; ~0 normally |
| `emoji`: the slot cache (the server's last emoji list) | one list of ≤ 500 emoji (250 of each kind) plus managed ones | < 1 MiB |
| `emoji`: the 7TV search cache | 256 pages × ≤ 25 results (ID, name, kind, one rendition's size) | ≤ ~2 MiB |
| `emoji`: the emotes previews may serve | 2048 × (source, ID, time) | ≤ ~300 KiB |
| `emoji`: 7TV answers and previews in flight | the fetcher's 4 requests × 1 MiB JSON (decompressed) or 64 KiB preview | ≤ 4 MiB, briefly |
| `mod`: the saved commands' queue, running ones included | 100 items and 1 MiB estimated (a call and its reason ≤ ~2 KiB) | ≤ 1.2 MiB; ~0 normally |
| `tags`: the index (every name and body, swapped whole on a reload) | 1000 tags of ≤ 2000 UTF-16 units, 11 000 names | ≤ ~8 MiB, ≤ ~16 MiB while a reload holds both; ~200 KiB for a few hundred real tags |
| `tags`: cooldowns and paused channels | 1000 channels each | < 1 MiB |
| `tags`: the reply queue, running replies included | 100 items and 1 MiB estimated (a reply ≤ ~7 KiB) | ≤ 1.2 MiB; ~0 normally |
| `autoresp`: the rules, compiled and swapped whole on a reload | 200 rules: patterns of 500 characters, responses of 2000 UTF-16 units, 10 000 regex instructions, compiled twice for a rule that reads images | ≤ ~3 MiB, ≤ ~6 MiB while a reload holds both; ~0.3 MiB for 200 ordinary rules |
| `autoresp`: cooldowns and paused channels | 10 000 rule and channel pairs, 1000 channels | ≤ ~1 MiB |
| `autoresp`: the response queue, running responses included | 100 items and 1 MiB estimated (a text ≤ ~7 KiB, a tag with an embed ≤ ~50 KiB) | ≤ 1.2 MiB; ~0 normally |
| `autoresp`: the dashboard's image tests, each holding its upload | 4 × 8 MiB | ≤ ~32 MiB, briefly; ~0 normally |
| `sticky`: the stickies, their channels' counts and the queue | 50 stickies (a body ≤ ~24 KiB), 200 deletes each while an item runs, 100 items of ~0.5 KiB | ≤ ~1.5 MiB; ~0.1 MiB normally |
| `mod`: the queue of purges and lock work (16 items of 1 KiB), running ones included | 64 items and 1 MiB estimated (≤ 500 message IDs each) | ≤ 1.2 MiB; ~0 normally |
| `mod`: native cases | the reading's page of 100 entries; 64 groups of posts and one more per action | < 1 MiB; ~0 normally |
| `mod`: the lockdown previews | 50, 10 minutes | ≤ ~50 KiB; ~0 normally |
| `mod`: the purge previews | 50 × ≤ 500 message IDs, 10 minutes | ≤ ~250 KiB; ~0 normally |
| Levels: the buffer (cooldowns, unsaved XP, last channel), and the kept and final batches, which coexist only in `Drain` | 100 000 members; two batches of ≤ 100 000 rows | ≤ ~11 MiB measured (the buffer 5.0 MiB at the bound, a batch 3.05 MiB; `TestScaleBufferMemory`); ~0.2 MiB normally |
| Levels: the drop periods (`xp not recorded`, `xp lost at shutdown`) | 10 000 subjects each | ≤ 1 MiB; ~0 normally |
| Levels: the announcement queue, running items included, its channel limit and paused channels | 200 items and 256 KiB estimated (an item ~1 KiB); 1000 channels each | ≤ 0.5 MiB; ~0 normally |
| Levels: the role queue, running items included, and the set of members queued | 1000 items and 1 MiB estimated (an item ~256 B); 1000 members | ≤ 1.2 MiB (estimate at 0.9×); ~0 normally |
| Levels: the cards' decoded avatars | 8 MiB of pixels, an hour | 8 MiB |
| Levels: the cards' fonts, read when first drawn from, and drawn backgrounds | 27 fonts; 4 backgrounds of 840 × 820 px | 22 MiB measured (~2 MiB for Latin and Cyrillic) + ≤ 11 MiB |
| Levels: cards being drawn, their avatars on the way | 2 at once, ~6 MiB allocated each; 8 downloads of 512 KiB | ≤ ~16 MiB, briefly |
| Levels: an uploaded card background being decoded | one, ≤ 4 MiB and 4 megapixels | ≤ ~120 MiB measured (a progressive JPEG), usually for under a second, 30 s at most |
| disgo caches (guilds, channels, roles, 50 000 members) | the server's size | ~50–100 MiB |
| `imagetext`: the image being read, its download growing in memory; 20 waiting (a URL and the message's text for each of two takers, ≤ ~40 KiB) and 1000 authors | 8 MiB a file, one at a time | ≤ ~24 MiB, briefly; ~0 normally |
| `shadowlog`: entries waiting to be written, and the batch being written | 500 of each of 7 features, ≤ ~4 KiB each (mostly under 1), of features in Shadow or silent only; 250 | ≤ ~15 MiB; ~0 normally |
| `shadowlog`: deleted messages to blank, and those remembered for 5 minutes; the same for threads and channels | 10 000 IDs each | < 1 MiB |
| `people`: lookup LRU ([ADR 0013](adr/0013-dashboard-history-and-actions.md) §3) | 5000 people | ~1 MiB |
| `people`: normalised member names | 8 MiB, key + value + 64 B per entry | 8 MiB |
| **Total**, an uploaded card background and an image being read aside | | **~1180–1230 MiB** (~1119–1169 MiB at the walker's measured 1.01×) |

The total needs every bound full at once, and as measured is under `GOMEMLIMIT` (1200 MiB, a soft limit,
[operations.md](operations.md)) by 30 MiB or more (reading a card background adds ~120 MiB for under a second, when staff upload one; an image being read at most ~24 MiB); two rows (the fetches) and half the catalog map's are transient, and a realistic
raid peak is far lower (the design raid of typical messages holds a few MiB in the action queue).
Every queue is bounded by count and by bytes ([ADR 0014](adr/0014-action-queue.md) G9, G9c): the
host's shard queues at 24 MiB per owner and the action queue at 512 MiB, both estimated by
`memsize` (at least 0.9× the heap, so a bound of B holds at most B ÷ 0.9); the duplicate `Detector`
and `recent` by count since G9b. A scale test fills the action queue to its bound under the shipped
`GOMEMLIMIT` with the other rows as ballast and garbage at a raid's rate, and holds the runtime's
peak under `mem_limit` (1536 MiB).

## Adding a feature slice

1. **Architecture check first** ([development.md](development.md#architecture-check)): which package owns
   the feature, which seams and shared types it uses, whether it needs anything new from core. If a cleaner
   result needs an architecture change, propose it and get an ADR decided before writing the feature.
2. Put the feature in its own `internal/<feature>` package, written as a module
   ([development.md](development.md#writing-a-module)): pure decision code in its own file with
   table tests, the listener/command code next to it, its queries in its own `queries.sql` (an entry in
   `sqlc.yaml`, `make generate`) wrapped in `queries.go` with integration tests (`internal/testdb`),
   and the Discord calls it makes behind interfaces it declares
   ([development.md](development.md#writing-a-query)).
3. Schema changes: a new migration file starting with `-- owner: <package>`.
4. Settings: a `Settings` struct with its own `Validate`, its defaults and its spec
   ([development.md](development.md#writing-settings)).
5. Access: its capabilities and scopes (`core.Capable`, `core.Scoped`), a `Caps` entry for every
   command path, a `Cap` for every message command, `ComponentCaps` for its components, `r.Need` on every dashboard route, `In` where a
   scope applies ([access.md](access.md), [ADR 0018](adr/0018-access-control.md) §1).
6. Wire it in `cmd/kei-kun`: register its settings group (`settings.Register`, in
   `loadSettings`), build it with its dependencies (the group's live value, the clock) or
   `settings.Unavailable` when the group is invalid (with its static permissions and access
   declarations), list it in `staticModules` so its declarations join the access catalog, and register
   it with the host (a chain step also goes into `h.Chain`).
7. Declare it a feature module (`staticModules()`, `feature`; a `modules` group field and its text in
   `locales/en/modules.json`), build it through `featureBuild.feature`, and give it a Shadow
   (`core.Shadowable`) if it acts on members or messages.
8. Privacy: declare what it does with members' data ([development.md](development.md#the-privacy-page)).
9. Write `docs/<feature>.md`: behaviour, commands, config, permissions, failure behaviour, modes.
