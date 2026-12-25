# 0012. Server binding: first-time setup without GUILD_ID

- Status: Accepted (2026-12-12)
- Date: 2026-12-12
- Deciders: the maintainer

## Context

The maintainer (2026-12-12): first-time setup must not need `GUILD_ID` in `.env`. The operator picks
the server in Discord's own invite screen, from the dashboard's Add to server button, and the bot binds
to that server.

Today the server is bootstrap configuration:

- `GUILD_ID` is required (`cmd/kei-kun/config.go`); a missing or `0` value exits 1. `kei-kun settings`
  and `kei-kun invite` read it too.
- `main` hands it to `settings.NewRegistry`, `host.Config.GuildID` (events and interactions of other
  guilds are dropped), `permissions.NewCheck`, `cmdsync.New`, `dashboard.Deps.GuildID` (sessions and
  audit rows are keyed by it), `dashboard.NewAccess` and disgo's member chunking filter
  (`MemberChunkingFilterIncludeGuildIDs`). Modules that act take the guild from the event.
- The invite link carries `guild_id` and `disable_guild_select=true` (ADR 0009); `/api/setup` serves
  it signed out (ADR 0006, `perms-web`).
- Every feature table is keyed by `guild_id` (settings, cases, scheduler, modlog, antispam,
  dashboard, and the planned feature tables).

### disgo v0.20.0 facts this relies on

Some changed with v0.21.0: see [Amendments](#amendments).

Checked against the module source:

- `GUILD_CREATE` dispatches `GuildReady` for a guild READY listed, `GuildAvailable` for one back from
  an outage, else `GuildJoin`. Each carries the `CacheGuild`, whose `JoinedAt` is when the bot joined.
- Members are chunked **only on `GuildReady`**, through the chunking filter, by
  `RequestMembersWithQuery(context.Background(), id, "", 0)` on a goroutine of its own. A guild joined
  live is never chunked until the next IDENTIFY. (Today a kick and re-invite leaves the member cache
  empty until then.)
- `RequestMembersWithQuery` returns when the last chunk arrives. If its context ends first, it closes
  the request's unbuffered member channel without the request's lock while `HandleChunk` may be
  sending on it from the gateway loop: a send on the closed channel panics there, and a chunk arriving
  between the read loop's exit and the close blocks the gateway loop. **Never cancel a member request
  mid-stream.** A request whose gateway session ends never completes: no chunk of it comes again.
- `OpenGateway` on a connected gateway returns `discord.ErrGatewayAlreadyConnected`.
- `DispatchEvent` holds the event manager's mutex while it calls the listeners; `AddEventListeners`
  takes the same mutex. Adding a listener from inside a listener deadlocks; from `main` it is safe
  while the gateway runs.
- The REST client's `Do` decodes the body and returns no response headers. `rest.Users.LeaveGuild`
  leaves a guild.

### Discord facts

- `GET /applications/@me` returns `bot_public`, the owner and the team.
- With **Public Bot** off, only the application's owner, or a member of its owning team, can add the
  bot to a server. The adder still needs Manage Server there; the server's owner can be anyone.
- Turning Public Bot off is refused while the application has an install link
  (Installation → Install Link must be None).
- Authorising the bot again for a server it is already in sends no `GUILD_CREATE`.

## Options

**A. Source of truth for the server**

1. **`GUILD_ID` stays, the invite only helps.** The setup still needs the ID in `.env`.
2. **The database, `GUILD_ID` as an override.** Two sources; the override wins silently.
3. **The database only.** One row, written by the first eligible join, changed only by a CLI command.

**B. Existing deployments with `GUILD_ID` set**

1. **Adopt at start**: no stored binding and `GUILD_ID` set: store it once. Zero steps on upgrade;
   `GUILD_ID` is read until a later branch drops the adoption.
2. **SQL data migration** from `guild_settings`: picks the guild without reading the environment. With
   several guild IDs stored (a changed `GUILD_ID`) it can't choose; the bot starts unbound and leaves
   the server it serves.
3. **Refuse to start** while unbound with `GUILD_ID` set, naming a `kei-kun bind <id>` command. Down
   until the operator acts, and a command that exists only for the upgrade.

**C. Going from setup to running without a restart**

1. **Exit after binding; compose restarts.** Ruled out by the maintainer.
2. **Re-exec the binary** (`syscall.Exec`). A restart in all but name: a second IDENTIFY, the
   dashboard port closed and reopened, the start-up path run twice.
3. **One host, modules registered after `Start`.** Breaks ADR 0003's start-time checks (routes,
   chain, command set), and modules built before the guild is known.
4. **Modules read the guild per use** (`GuildSource`, 0 until bound). Every module handles "no
   server"; the guild is no longer fixed at construction.
5. **Two hosts in sequence.** A setup host with the modules that need no server (the guard,
   `healthcheck`, a setup dashboard) runs until bound; it shuts down; `main` builds today's graph
   with the bound ID on a new host. The disgo client and gateway live across both.

**D. The setup dashboard**

1. **A setup variant in `dashboard`** (`dashboard.NewSetup`): static files and `/api/setup` only,
   the same middleware.
2. **The full dashboard with guild `0`**: every route gains a mode check; sessions keyed by `0`.
3. **No dashboard in setup mode**: log and CLI only. Not the maintainer's flow.

**E. Hijack guard** (the setup page and its link are public)

1. **`bot_public == false` at the join.** A join made while the application was public, and
   delivered after it was turned off (a resumed session, a reconnect), passes.
2. **1, and the join after the private run began**: `privateSince` is Discord's time (the `Date`
   header) of the first private answer in an unbroken run of answered checks; a server is bindable
   only if the bot joined it at or after that time (`JoinedAt`), with a fresh check at the decision.
3. **2, and the server's owner is the application's owner or a team member.** Refuses an operator who
   administers a server without owning it; Discord already limits adding a private bot to the owner
   and team, so it rejects legitimate cases and catches none Discord lets through.
4. **2, and the adder from the audit log** (`BOT_ADD`'s user) is the owner or a team member. Repeats
   Discord's own rule; needs View Audit Log granted at the first add.
5. **OAuth2 code grant on the invite** (`response_type=code`, a redirect to the dashboard naming the
   chosen guild). Needs the dashboard on, a second redirect URI and a token exchange; useless with the
   dashboard off.

**F. A join that isn't bound**

1. **Leave the server at once.**
2. **Ignore it.** The bot stays in a stranger's server receiving its messages (Message Content), and
   an operator who added it while public can't add it again without removing it first.

**G. Servers the bot is in when setup mode starts**

1. **Leave them at once** (`joined_before_check`). An unbind followed by picking the same server
   again, and a join made while the process was down, both work through a normal add.
2. **Keep them until a binding.** A dead end: authorising the bot again for a server it is already in
   sends no `GUILD_CREATE`, so such a server could never bind; the operator would have to remove the
   bot by hand first.

**H. Rebinding**

1. **`kei-kun rebind <guild>`**: points at a new server directly. The bot can't already be there (the
   guard leaves every other server), so it still needs an invite, without the hijack guard's check.
2. **`kei-kun unbind <guild>`**: removes the binding; the next start is setup mode and the invite
   screen picks the server, under the same guard.
3. **A dashboard action.** A web route that changes the served server: no.

**I. The old server's data on unbind**

1. **Keep it**, keyed by its ID, unread while another server is bound. Binding it again restores it.
2. **Move it** (rewrite `guild_id`): settings hold that server's channel and role IDs, meaningless
   elsewhere.
3. **Delete it**: irreversible but for backups.

**J. Recording binding events**

1. **A log table of binds, adoptions, unbinds and leaves.** Leaves of strangers' servers are noise
   with no use for the operator; an unverifiable `--by` adds a label, not a fact.
2. **Binds, adoptions and unbinds only**, with no actor. Leaves are log records and a health count.
3. **None.** The binding's history is lost at an unbind.

**Do nothing**: the operator copies the server ID into `.env` before the first start.

## Decision

A3, B1, C5, D1, E2, F1, G1, H2, I1, J2.

### 1. The binding (`internal/binding`)

A new shared package holding a module, as `permissions` does. Owner of its tables.

```sql
-- owner: binding
CREATE TABLE binding (
    one      BOOLEAN     PRIMARY KEY DEFAULT true CHECK (one),
    guild_id BIGINT      NOT NULL,
    via      TEXT        NOT NULL CHECK (via IN ('join', 'adopt')),
    bound_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE binding_log (
    id       BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    action   TEXT        NOT NULL CHECK (action IN ('bound', 'adopted', 'unbound')),
    guild_id BIGINT      NOT NULL
);
```

- The next free migration number, owner `binding`; queries through sqlc; `TestTableOwners` covers
  both tables.
- **`Store`**: `Load(ctx) (Binding, bool, error)` (`Binding{Guild, Via}`); `Bind(ctx, guild)` and
  `Adopt(ctx, guild)`, each one transaction inserting the row (`ON CONFLICT DO NOTHING`) and its log
  row, returning the stored binding (another writer's, if it won); `Unbind(ctx, guild)` deletes the
  row only if it names `guild`, with its log row.
- **Amendment (slice 1)**: `binding.guild_id` also has `CHECK (guild_id <> 0)`; 0 means unbound everywhere,
  so `Bind`, `Adopt` and `Unbind` refuse it too.
- **The guild ID handed to modules never changes in a process.** Only `kei-kun unbind` removes the row,
  and it applies on restart.

### 2. The guard

`binding.Guard`: a disgo listener, a module (`Worker`, `Reporter`) and the source of the setup state.

- **Listener.** Added to the client in `main` before the gateway opens, ahead of the host. It sees
  every guild's `Ready`, `GuildJoin`, `GuildReady` and `GuildLeave`. It records each in a pending map
  under a mutex (keyed by guild; the latest event wins; a `GuildLeave` removes the guild's pending
  decision and leave) and wakes the job through a 1-buffered channel. It never blocks, never drops and
  never calls Discord. `GuildUnavailable` is ignored, and `GuildAvailable` of a guild the guard has an
  entry for: such a guild was in READY and has been decided. `GuildAvailable` of the bound server
  marks the member request due (the member cache refills after an outage); of any other guild it
  counts as a `GuildJoin`.
- **Job `guard`** works the pending map (in `JoinedAt` order) on each wake and on a 1-minute tick.
  Registered on the setup host and then on the full host: one instance, never on two hosts at once;
  its state (binding, `privateSince`, pending decisions, pending leaves, member request) lives in the
  guard. A job started unbound decides and leaves until it binds, then returns (done); a job started
  bound handles everything after.
- **Application check**: `GET /applications/@me` on the guard's own `http.Client` with the bot token,
  5 s (the REST client returns no headers), `User-Agent: DiscordBot (<repository URL>, <version>)`,
  `Cache-Control: no-cache`, no proxy from the environment, no redirects followed, the body read capped
  at 64 KiB. The `Date` must be in `http.TimeFormat`, without an `Age` header, within 5 min of the local
  clock and not before the previous answer's; otherwise the check failed. Errors and log records name the status or the transport failure, never
  the token or the request headers. Read: `bot_public` and the `Date` header. Run while unbound: at the
  job's start, on every tick, between leaves once a tick's time has passed since the last check, and
  for each decision that could bind. A check cut by the job's own context changes nothing.
  - Private: `privateSince` is set, if unset, to the answer's `Date` plus 3 s (`Date` has whole
    seconds; rounding up never admits an earlier join). Answered checks more than 90 s apart (a
    tick plus slack, on the monotonic or the wall clock, whichever is longer, so a suspend counts)
    end the run: `privateSince` restarts from this answer.
  - Public, or a failed check (network, non-2xx, `429`, a missing or unparsable `Date`): `privateSince`
    is cleared. The first failure of a run of failed checks is a warn record (`binding: application
    check failed`, `err`), later ones debug.
  - Bound: no checks.
- **Decision on a guild** (`GuildJoin` or `GuildReady`), unbound, in order:
  1. `privateSince` unset or after `JoinedAt`: leave, no check spent. Reason `public_bot` when the
     last check answered public, else `joined_before_check`. This covers every server the bot is in when
     setup mode starts.
  2. Fresh check. Failed: leave, `check_failed`. Public: leave, `public_bot`. A `GuildLeave` or a
     newer event of the guild during the check drops this decision.
  3. Private and `JoinedAt` at or after `privateSince`, read again after the check (which may have
     started a new run; otherwise leave, `joined_before_check`): `Store.Bind`, 5 s. A store failure
     returns the
     job's error (not when the job's context ended); the guild stays pending, nothing is left, the
     host retries the job with backoff.
     Bound: the binding is set, `Bound` returns, the member request is marked due, and every other
     guild the caches know (cached, unready, unavailable) is marked to leave, `other_server`. The job
     returns.
- **Bound**: a `GuildJoin` or `GuildReady` of another guild is marked to leave, `other_server`. A live
  `GuildJoin` of the bound server marks the member request due. A `GuildLeave` of the bound server
  keeps the binding: the server is "not in the server" (ADR 0009) and the invite names it again.
- **Leaving**: `LeaveGuild`, 5 s, from the job. Unbound, at once; bound, on the full host (leaves
  marked by the setup job resume there). Each leave re-checks under the mutex that the guild's entry
  is still the one listed, so a re-add during the walk isn't left. Success, or Unknown Guild (10004):
  one warn record (`binding: left server`, `guild_id`, `guild_name`, `reason`) and the `Left` count;
  Unknown Guild for a guild marked from the caches at the bind (read apart from the gateway loop, it
  may be gone already) is neither. Another failure stays pending and is retried on the tick.
- **Member request**: run only by a job started bound, so after the handover, on the full host.
  `client.MemberChunkingManager.RequestMembersWithQuery(ctx, id, "", 0)` on a goroutine the guard owns
  (its own goroutine), at most one at a time, with `context.WithoutCancel` of the job's context and
  no deadline, so no stream is cut. It ends with the last chunk. When the job ends it waits for it up
  to 5 s, then returns; shutdown closes the gateway first, so a stream cut there gets no more chunks
  and its goroutine ends with the process. A request started in an earlier gateway session (the guard
  counts `Ready` events) no longer counts as running, so a new session may start one; the old request's
  goroutine never ends (accepted: at most one per lost session, the next IDENTIFY chunks through
  disgo's own filter). The bound server's `GuildLeave` marks a running request stale too, so a re-add
  starts another. A failure is a warn record; the next live join or IDENTIFY chunks again. It is a raw
  `go` with a done channel, not `WaitGroup.Go`: a WaitGroup would make every job end wait the full 5 s
  for a lost session's request, which never ends.
- **No owner or team check** (E3, E4): with Public Bot off Discord admits only the owner and team as
  adders; a server-owner check refuses administrators who aren't owners.
- `Bound(ctx) (snowflake.ID, error)`: the bound ID once set; `ctx`'s error if it ends first. A channel,
  closed on binding.
- `State() State`: `Known` (a READY seen and a check answered), `PublicBot` (the last answer),
  `Bound` (the ID, 0 unbound).
- `Chunk(guild snowflake.ID) bool`: the member chunking filter, `guild == bound` (atomic).
- **Health** row `binding`, never Down: OK with `Server: <id>`; Degraded with `Check failing: <error>`
  (unbound, while checks fail; the error never holds the token), `Not bound`, `Public Bot on` or
  `Leaving: <n> servers`. Field `Left: <n>` (since start).
- Log records: `binding: bound` (info, `guild_id`, `guild_name`, `via`), `binding: public bot on`
  (warn, on each change to public), `binding: removed from bound server` (warn).

### 3. Process sequence (`cmd/kei-kun`)

```go
pool := open and migrate
b, bound := adopt(ctx, store, getenv)               // §5
client := newClient(cfg, guard.Chunk)               // filter reads the guard
client.AddEventListeners(guard)
if !bound {
	sh := host.New(host.Config{Intents: intents})    // GuildID 0
	sh.Register(guard, healthcheck.New(…, sh, …), setupDashboard)
	sh.Start(ctx); client.OpenGateway(ctx)
	b.Guild, err = guard.Bound(ctx)                   // waits; ctx ends on a signal
	sh.Shutdown(drainCtx)                             // the handover
}
set := loadSettings(ctx, settings.NewRegistry(pool, b.Guild, log), …)
h := buildHost(cfg, b.Guild, set, …)                // guard registered here too
client.AddEventListeners(h)
h.Start(ctx)
connect(ctx, cmdsync, client, !bound)              // Sync; open the gateway unless setup opened it
```

- `Config.GuildID` goes; `buildHost` takes the bound ID. Every module is built with it, as today.
- **Env seeds** (ADR 0004 §7) apply only to an adopted binding (`via = 'adopt'`): their variables
  name that server's channels and roles. A server bound by a join seeds every group from its defaults
  (shadow on, logs off), with one warn record per seed variable that is set
  (`settings: env seed ignored`, `variable`).
- **Setup mode**: no settings are loaded and no feature module is built. The setup host carries the
  guard, `healthcheck` and, with the dashboard on, `dashboard.NewSetup` (§4). Without the dashboard,
  one warn record at start: `binding: not bound`, `invite_url` (the setup link).
- **`host.Register` refuses** a `Listener`, `Commander`, `Interactive` or `Trigger` when
  `Config.GuildID` is 0: such a host drops every guild event and interaction.
- **`connect`** takes whether the setup branch opened the gateway and opens it only when it didn't;
  `discord.ErrGatewayAlreadyConnected` from `OpenGateway` counts as success.
- **Rule: the bound server's first `GuildJoin` reaches the guard only.** It arrives in setup mode,
  before the full host exists; so do the bound server's events between the handover and the full
  host's start. No module may depend on them: `connect` registers the commands explicitly and the
  guard requests the members.
- **Health during the handover**: the setup host's `healthcheck` removes the report when its job
  ends; the full host's writes one at its start. A probe in the gap fails once; compose marks the
  container unhealthy only after 3 failures in a row.
- **Shutdown handles exactly one live host.** The setup host is shut down at the handover, before the
  full host is built; a signal in setup mode closes the gateway (5 s), then shuts the setup host down
  (10 s), then closes the REST client and the pool, and exits 0. Bound, today's order: gateway, host,
  `logpost`, REST client, pool.
- **Logs**: `starting` loses its `guild` attribute; `binding: server` (info, `guild_id`) once bound.
- `main` still starts no goroutines: it waits on `Bound`.

### 4. Dashboard

**Setup variant** `dashboard.NewSetup(cfg, SetupDeps{Log, Now, State, InviteURL})`: the module
`dashboard` (job `serve`, health) with the static server, the middleware (headers, CSP, host check,
client address, timeouts) and these routes:

| Route | Setup variant |
|---|---|
| `GET /api/setup` | the state below, with the existing per-address limit |
| any other `/api/…` | `401` `unauthenticated` (no session can exist) |
| `GET /auth/login`, `GET /auth/callback` | `303` to `/`; the login cookie cleared |
| `/` | static files and the SPA fallback |

No sessions, no sweep, no access check, no token exchange. Health as §13 of ADR 0006 without the
sessions field.

**Amendment (slice 4)**: `/api/brand` (with its per-address limit) and `/favicon.png` are served
too (the setup screen shows the bot's name and avatar), so `SetupDeps` also takes `SelfCache` and
`SelfREST` and the variant runs the `self` job. `State` is a consumer-side interface,
`SetupState() (known, publicBot bool)`, which `main` adapts from `Guard.State`; once bound, until
the setup server closes at the handover, it reports not known, so no setup link is served. A path the mux would
redirect stays `404`, as on the full dashboard.

**`GET /api/setup`** gains `bound` and `publicBot`:

```json
{"known": true, "bound": false, "publicBot": false, "inServer": false, "inviteUrl": "https://…"}
```

| Mode | `known` | `bound` | `publicBot` | `inServer` | `inviteUrl` |
|---|---|---|---|---|---|
| setup | READY seen and a check answered | false | the last answer | false | the setup link, only while known and not public |
| bound | as today | true | false (not checked) | as today | the bound link, only while known and out |

**Listen handoff**: the handover stops the setup server (5 s), then the full dashboard's `serve`
listens on the same address; a port still in use is retried with the job's backoff. A poll in between
fails; the app keeps its last answer and polls again in 5 s.

**The app**, signed out, from `/api/setup`:

| State | Screen |
|---|---|
| not known | `Bot connecting` |
| not bound, public | `Public Bot on`, with `Turn off Public Bot in the Developer Portal.`; no button |
| not bound | `Bot not added`, Add to server (the setup link, new tab); no sign-in |
| bound, out | as today: `Bot not in the server`, Add to server |
| bound, in | the sign-in |

It polls every 5 s until bound and in, then every 30 s, as today.

### 5. `GUILD_ID`

Read by one function, `adopt`, at start, after the migrations:

| Stored | `GUILD_ID` | Result |
|---|---|---|
| none | unset | setup mode |
| none | set | `Store.Adopt` (`via = 'adopt'`, log `adopted`), info `binding: adopted GUILD_ID`; then as below |
| bound | unset | run |
| bound, same ID | set | warn `GUILD_ID: ignored, remove it`; run |
| bound, other ID | set | exit 1: `GUILD_ID <x> is not the bound server <y>: remove GUILD_ID` |

- Adoption doesn't check the application or membership: the environment is the operator's.
- `.env.example`, `configuration.md` and `setup.md` drop `GUILD_ID`; `configuration.md` marks the
  env seed variables legacy (adopted servers only).
- A later branch (`bind-drop-guild-id`) deletes `adopt`. One check stays, in the table's last row.

| After slice 7: stored | `GUILD_ID` | Result |
|---|---|---|
| none | set | exit 1: `GUILD_ID is no longer read: start <version> once to adopt it, or remove GUILD_ID` (`<version>` the last release with `adopt`) |
| any other | | as above, without adoption; a set `GUILD_ID` with a binding is ignored |

- **Start against the right database.** An existing deployment started without `GUILD_ID` against an
  empty or wrong database runs in setup mode and leaves its server. Restore the database first
  (`operations.md`).

### 6. Invite links (`permissions`)

- `InviteURL(app, guild, perms)`: unchanged, `guild_id` and `disable_guild_select=true`. Bound.
- `SetupInviteURL(app, perms)`: the same without either parameter. Unbound. The permission set is
  `requiredPermissions()` (the union `TestBuildHost` pins to the host's).
- **Why the setup link may be public**: it names the application and the permission set. A private
  application can be added only by its owner or team; while public, no link is served and joins are
  left.

### 7. CLI

All three connect once (`db.Connect`, 5 s) and never migrate.

- **`kei-kun invite`**: bound, the bound link; unbound, the setup link and `not bound` on stderr. No
  Discord call. Reads `DISCORD_TOKEN` and `DATABASE_URL`.
- **`kei-kun settings …`**: registry for the bound server; unbound: `not bound (bot not added yet)`,
  exit 1.
- **`kei-kun unbind <guild ID>`** (slice 6, not built yet): refused (exit 1) while `GUILD_ID` is set
  (`GUILD_ID set: remove it first`, else the next start adopts it again), when not bound (`not
  bound`), or when the ID isn't the bound one (`not the bound server (bound: <id>)`). Otherwise
  `Store.Unbind` and `unbound: <id> (applies on restart)`. Usage errors exit 2. No `--by`: nothing
  could verify it.
- **What unbind does**: at the next start the bot runs in setup mode and leaves the old server at once
  (`joined_before_check`, §2). Its rows (settings, cases, scheduled actions, message cache, antispam
  hits, dashboard audit, feature data) stay, keyed by its ID; nothing is moved or deleted. Every query
  on a guild-keyed table filters by the module's guild, so they are unread while another server is
  bound. Picking the same server again through the setup link restores them. Its dashboard sessions
  are unreachable; the sweep deletes expired sessions of every guild. The message cache purge, by
  age, removes its cached messages as usual.

### 8. Failure cases

| Case | Outcome |
|---|---|
| Setup mode starts while the bot is in servers | each arrives as `GuildReady` with `JoinedAt` before `privateSince` (or none yet): left at once, warn records. The operator adds the bot to the chosen server. |
| Join while the application is public | left at once without a fresh check (`public_bot`: the last answer was public); `Public Bot on` on the dashboard. |
| Join from a link used before the first check answered | left (`joined_before_check`); add again. |
| Two joins in quick succession, unbound | decided in `JoinedAt` order: the first bindable one is bound, the rest left. |
| First join while the gateway is disconnected | a resumed session replays `GuildJoin`; a new IDENTIFY lists it in READY (`GuildReady`). Bound if `privateSince` survived; a check failed during the outage clears it, then left; add again. |
| First join while the process is down | READY at the next start; `JoinedAt` is before the new `privateSince`: left. Add again. |
| Application check fails at the decision | left (`check_failed`); `privateSince` cleared. |
| Add during a minute whose check failed | left (`joined_before_check` or `check_failed`): `privateSince` restarts at the next answered check, after the join. The add must be repeated. |
| Application check rate-limited (`429`) | a failed check. |
| Database down at start (`Load`, `adopt`) | exit 1, as a failed migration today. |
| Database fails at the commit | the job returns the error; the host restarts it with backoff; the join stays pending; nothing left. |
| Another writer committed first | `Bind` returns the stored binding; the bot binds to it and leaves the joined server if different. |
| Crash between join and commit | as "process down": left at the next start; add again. |
| Crash between commit and leaving the others | bound at the next start; the others are left from their `GuildReady`. |
| Existing deployment started without `GUILD_ID` against an empty or wrong database | setup mode; its server is left (`joined_before_check`). Restore the database before starting. |
| Signal in setup mode | `Bound` ends; gateway, setup host, REST client, pool closed; exit 0. |
| Signal during the handover | the step that fails on the cancelled context ends the start as a clean stop (exit 0), as a signal while connecting does today; the next start takes the bound path. |
| Settings load, `buildHost` or `h.Start` fails after the bind | no live host: close the gateway, the REST client and the pool; exit 1. The next start takes the bound path. |
| `Sync` fails (not an access refusal) after the bind | the full host is live: today's shutdown path; exit 1. The next start takes the bound path. |
| Gateway fails to open in setup mode | setup host shut down, REST client and pool closed; exit 1, as today. |
| Dashboard port still in use at the handover | the full dashboard's `serve` retries with backoff; Degraded meanwhile. |
| Leave fails | pending, retried every minute; `Leaving: <n> servers`. |
| Public Bot turned on after binding | others can add the bot; each is left (`other_server`). |
| Bound server removes the bot | binding kept; Degraded rows and the bound invite link, as today. |
| Bound server unavailable in an outage | `GuildUnavailable` is ignored; its `GuildAvailable` requests the members again. |
| `unbind` while the bot runs | it keeps serving the old server until restarted; the CLI says `applies on restart`. |
| Database restored from a dump | the dump's binding with it. |

## Amendment to ADR 0003

Recorded here, applied to ADR 0003 as an amendment by slice 3c.

- **The guild comes from the binding, not the environment** (§1 Settings, §5). `main` reads the stored
  binding, or waits for it in setup mode, before building anything that takes the guild.
  `host.Config.GuildID` stays and stays fixed for the host's life.
- **Two hosts in sequence** (§5): unbound, a setup host (`GuildID` 0) runs the guard, `healthcheck`
  and the setup dashboard until bound, then shuts down; the full host follows on the same client.
  `Register` refuses `Listener`, `Commander`, `Interactive` and `Trigger` on a host whose `GuildID` is
  0. Shutdown handles exactly one live host.
- **Two client listeners** (§2, "the host as the client's only listener"): `binding.Guard`, added
  first, records guild lifecycle events of every guild without blocking; then the host.
- **One module on two hosts**: `binding.Guard` is registered on the setup host and then the full host,
  never both at once; its state outlives each job.

## Amendment to ADR 0004

Recorded here, applied to ADR 0004 as an amendment by slice 3a.

- **§3**: "another `GUILD_ID` on the same database seeds fresh" reads "another bound server seeds
  fresh; the previous server's rows stay".
- **§7**: `GUILD_ID` leaves the variables the environment keeps. Env seeds apply only to a binding
  adopted from `GUILD_ID`; a server bound by a join seeds from the defaults, warning per seed variable
  set.
- **Admin CLI**: the CLI reads the bound server from `binding` and `DATABASE_URL` from the
  environment; unbound, every command fails with `not bound (bot not added yet)`.

## Amendment to ADR 0006

Recorded here, applied to ADR 0006 as an amendment by slice 4 (the app's screens by slice 5).

- **Setup variant** (§13): `dashboard.NewSetup` serves the static files, `/favicon.png`,
  `/api/setup` and `/api/brand` while the bot is unbound (§4 here); every other `/api` route is
  `401`, `/auth/login` and `/auth/callback` redirect to `/`. It runs on
  the setup host; the full dashboard replaces it on the same address once bound.
- **`/api/setup`** (`perms-web`): gains `bound` and `publicBot`; `inviteUrl` is the setup link while
  unbound and private, and absent while public.
- **The app** (`perms-web`): the signed-out screen adds `Public Bot on` and `Bot not added` (§4 here).
- **Sessions** (§4): found by `token_hash` and the bound server; the sweep deletes expired sessions of
  every guild (slice 1b), so a previous server's sessions don't stay.
- **Why the link may be public** (`perms-web`): also covers the setup link (§6 here).

## Amendment to ADR 0009

Recorded here, applied to ADR 0009 as an amendment by slice 3c.

- **Invite link**: two forms, `InviteURL` (bound: `guild_id`, `disable_guild_select=true`) and
  `SetupInviteURL` (unbound: neither).
- **`kei-kun invite`** reads `DISCORD_TOKEN` and the binding (`DATABASE_URL`, one 5 s attempt), not
  `GUILD_ID`; still no Discord call.
- **Start**: the cmdsync warning drops "GUILD_ID is wrong": `not in the server or the bot lacks the
  applications.commands scope`. `docs/operations.md`'s `Not in the server` cause list likewise.
- **Consequences**: the log is the only place for the link only with the dashboard off, bound or not.

## Consequences

- First-time setup needs `DISCORD_TOKEN`, the database and (for the web flow) the dashboard variables;
  the server is chosen in Discord's invite screen.
- The bot is in at most one server. Every other server it is in or added to, before or after binding,
  is left and logged.
- A fresh install leaves every server the application is already in.
- Moving servers is `kei-kun unbind` and a restart; the old server's data stays.
- A live re-add of the bound server now chunks its members (fixes the stale member cache after a kick
  and re-invite).
- New: package `binding` (depguard: shared; imported by `main` only), two tables, a setup variant in
  `dashboard`, `permissions.SetupInviteURL`, the `unbind` subcommand.
- **Rule** (`code-standard.md`, slice 1b): a query on a guild-keyed table filters by the module's
  guild, or its comment says why it needn't (a surrogate ID only this process wrote, a sweep across
  guilds). Slice 1b audits every existing query against it, `cases.GetCaseByID` (by `id` alone, read
  back after the case's own insert) first.
- Docs: `architecture.md` (process, packages, the guard, table owners, setup mode), `configuration.md`,
  `.env.example`, `setup.md` (Public Bot off, Install Link None, the setup flow), `operations.md`
  (`binding` row, `unbind`, causes), `dashboard.md` (first-time setup), `logging.md`, `antispam.md`,
  `README.md`, `CLAUDE.md` (the one-line summary).

### Tests

- **`binding` unit** (fake application checker with `Date`, fake store, fake leaver and chunker,
  injected clock):
  - unbound, private, live join after `privateSince`: bound once, `Bound` returns, the job returns,
    other cached guilds marked `other_server`; a job started bound then leaves them and requests
    members once;
  - `privateSince` is the first private answer's `Date` plus 3 s, not the local clock; a join at
    `Date` + 2 s is left, at `Date` + 3 s bound;
  - join while public: left (`public_bot`), not bound, `State.PublicBot` true;
  - `JoinedAt` before `privateSince`, and `privateSince` unset after a failed check: left
    (`joined_before_check`) with no check spent; `privateSince` unset after a public answer: left
    (`public_bot`) with no check spent;
  - private, public, private: `privateSince` restarts; a guild joined in between is left;
  - private, failed check, private: `privateSince` restarts;
  - the fresh check fails: left (`check_failed`); says public though the last tick said private: left;
  - store fails at the commit: job error, guild still pending, nothing left; bound on the retry;
  - two bindable joins: the earlier `JoinedAt` bound, the other left;
  - several `GuildReady` at setup start: all left, no check spent;
  - bound: another guild's `GuildJoin` and `GuildReady` left; the bound server's live `GuildJoin`
    requests members; its `GuildLeave` keeps the binding and leaves nothing; its `GuildUnavailable`
    changes nothing and its `GuildAvailable` requests members; another guild's `GuildAvailable`
    counts as a join, unless the guard has an entry for it;
  - a fresh check after a clock jump that starts a new run: the join is left
    (`joined_before_check`); the first failed check of a run warns, and health names the failure;
  - leave failure retried on the tick; Unknown Guild counts as left; Degraded while pending;
  - `OnEvent` returns with the job stopped; a burst of 1000 events loses none (pending map) and wakes
    the job once per drain;
  - job stopped and restarted (two hosts): pending decisions and leaves survive; the member request
    runs only in the job started bound;
  - member request: one at a time; the job's end waits at most 5 s; the request's context isn't
    cancelled by the job's end; a request from an earlier session (a `Ready` since) doesn't block a
    new one;
  - the check's request carries the `DiscordBot` User-Agent; a body over 64 KiB fails the check; no
    error or log record holds the token;
  - `Chunk` true only for the bound guild, before and after binding; `-race`.
- **`binding` database** (`testdb`): `Bind` writes row and log row in one transaction; a second `Bind`
  or `Adopt` returns the stored binding; `Unbind` with the bound ID, another ID, none; log rows per
  action; owner test.
- **`host`**: `Register` refuses each guild-bound capability with `GuildID` 0 and accepts `Worker` and
  `Reporter`.
- **`permissions`**: `SetupInviteURL` has no `guild_id` or `disable_guild_select`; `InviteURL`
  unchanged.
- **`cmd/kei-kun`**: `adopt`'s five rows; seeds from the environment for an adopted binding, defaults
  and one warning per set variable for a joined one with the same environment; the setup sequence with
  `discordtest` (setup host, a join, the full host built with the bound ID, `TestBuildHost` with it);
  `TestConnectOpensGatewayUnlessOpened` (opened by setup: no `OpenGateway`; not opened: one;
  `ErrGatewayAlreadyConnected` from it: success; another error: returned); a signal in setup mode exits 0 after closing the gateway before
  the setup host; settings load, `buildHost` and `h.Start` failing after a bind close the gateway and
  REST client and exit 1, a failed `Sync` takes the full shutdown path; `invite` bound and unbound;
  `settings` unbound; `unbind`'s refusals, success and log row; `GUILD_ID` gone from `Config` and
  `CLIConfig`; after slice 7, `GUILD_ID` set with nothing bound exits 1 naming the version.
- **`dashboard`**: setup variant: `/api/setup` in each state of §4, the per-address limit, `401` on
  every other `/api` route, `/auth/login` and `/auth/callback` to `/` with the login cookie cleared,
  static files and headers; bound: `bound` true, `publicBot` false; lifecycle: setup server stopped,
  full server listening on the same address.
- **Web** (Vitest): each signed-out screen of §4; no sign-in while unbound; polling across a failed
  call during the handoff.
- **Manual**, on a fresh application and two test servers: Public Bot on (no link, an add is left);
  off, an add through the setup screen binds without restart and sign-in works; an add to the second
  server is left and logged; kick and re-add the bound server (commands and members back);
  `unbind`, restart (setup mode, old server left, rows intact); re-add the old server (settings and
  cases back); an existing deployment with `GUILD_ID` adopted, then the warning, then a different ID
  refused. Steps in `docs/setup.md`.

### Branches (one or two commits each)

**Dependencies**: `perms-web` (merged, `efcdc4c`). Nothing else in flight touches `config.go`'s guild
reading, `buildHost`'s signature or `/api/setup`; slices that do land in order below.

Every slice's *Done* includes its part of `architecture.md`, `configuration.md`, `setup.md`,
`operations.md` and `dashboard.md` where it touches them, `make fmt lint test-db` clean, and CI green.

- **1. `bind-store`**, in parallel with 1b, 2 and 3b: the migration, `queries.sql` and its sqlc entry,
  `Store`. *Done*: the `binding` database tests; `TestTableOwners`; `architecture.md` package and table
  rows.
- **1b. `guild-reads`**, in parallel with 1, 2 and 3b: `SweepSessions` across guilds; the guild-keyed
  read rule in `code-standard.md`; the audit of every query against it, `cases.GetCaseByID` included
  (a guild filter, or the comment the rule asks for). *Done*: a `testdb` test of the sweep deleting
  another guild's expired sessions; the audit's findings listed in the branch description and fixed.
- **2. `bind-guard`**, in parallel with 1, 1b and 3b: `Guard` (listener, pending map and wake, job,
  application check with `Date`, `privateSince`, decisions, leaves, member request, `Bound`, `State`,
  `Chunk`, health) over consumer-side interfaces. *Done*: the `binding` unit tests under `-race`.
- **3a. `bind-adopt`**, after 1: `Config.GuildID` and `CLIConfig.GuildID` removed; `adopt` (§5); `main`
  builds from the stored binding; unbound with `GUILD_ID` unset exits 1 `not bound: set GUILD_ID`
  until 3c; env seeds only for an adopted binding, with the per-variable warning; `invite` and
  `settings` from the binding. ADR 0004's amendment applied. *Done*: `adopt`, seed, `invite` and
  `settings` tests; `configuration.md` (legacy seed variables), `.env.example`, `README.md`,
  `CLAUDE.md`; a production-shaped run adopting an existing `GUILD_ID`.
- **3b. `bind-host-invite`**, in parallel with 1, 1b and 2: the `host.Register` refusal for `GuildID` 0;
  `permissions.SetupInviteURL`. *Done*: the `host` and `permissions` tests.
- **3c. `bind-setup`**, after 2, 3a and 3b: the guard listener and `guard.Chunk`; the setup host
  without the dashboard (warn record with the setup link); `Bound`; the handover; `connect` with
  the setup mode's opened flag (`ErrGatewayAlreadyConnected` as success); the failure exits
  after a bind; setup-mode shutdown; unbound start enters setup
  mode (replacing 3a's exit); the cmdsync wording; `kei-kun invite` unbound prints the setup link
  and `not bound` on stderr (§7; 3a exits 1 `not bound (bot not added yet)`); `GUILD_ID` dropped
  from `.env.example`, `configuration.md`, `setup.md` and `README.md`'s quick start (3a keeps it for
  the first start). ADR 0003's and 0009's amendments applied. *Done*:
  the setup-sequence, `connect` and failure tests in `cmd/kei-kun`; `logging.md`, `antispam.md`,
  `operations.md` (restore the database before starting an existing deployment: without `GUILD_ID`,
  an empty or wrong database leaves its server); a run on a test application: setup mode, an add
  binds without restart.
- **4. `bind-dashboard`**, after 3c: `dashboard.NewSetup`, its routes, `Setup.Bound` and
  `Setup.PublicBot`, the setup host's dashboard, tygo types regenerated. ADR 0006's amendment
  applied but for the app's screens. *Done*: the `dashboard` tests, the handoff lifecycle test,
  `generate-check`.
- **5. `bind-web`**, after 4: the signed-out screens of §4 and their strings; ADR 0006's
  amendment gains the app's screens. *Done*: the Vitest tests; `en-XA` leftover check; the manual run of the setup flow through
  the built image recorded in the branch description.
- **6. `bind-unbind`** (not built yet; break-glass CLI, [ADR 0019](0019-dashboard-first.md) §2),
  after 3a (useful once 3c lands; before it, the next start exits `not bound`): `kei-kun unbind`.
  *Done*: the `unbind` tests; `operations.md` (moving servers, what stays); the manual unbind and
  re-add.
- **7. `bind-drop-guild-id`**, after the production deployment has started once with 3a: `adopt` and
  its tests deleted; `GUILD_ID` set with nothing bound exits 1 naming the last version with `adopt`
  (§5). *Done*: that test; `GUILD_ID` in code only in that check, in docs only in this ADR and the
  upgrade note in `operations.md`, which also says that migrating down past `00011_binding.sql`
  drops the binding and its log (a release before 3a needs `GUILD_ID` again).

1, 1b, 2 and 3b run in parallel; 3a after 1; 3c after 2, 3a and 3b; 4 after 3c; 6 after 3a; 5 after 4; 7
after production has started with 3a.

### Risks

- **Residual race, accepted**: a public window that falls entirely between two answered checks (under
  60 s) leaves `privateSince` standing. A join made in that window binds only if its decision is
  delayed past the window's end (a backlog, a resumed session); an immediate decision's fresh check
  sees it public. Accepted: it needs the owner or a team member to turn Public Bot on and off again
  within a minute while a stranger adds the bot.
- **Team-owned application**: every team member can add the bot, so any of them can bind it to a
  server they manage while it is unbound, and is dashboard admin there if they own it or hold
  Administrator. Team membership is trust in the deployment.
- **A wrong add binds**: the owner or a team member adding the bot to the wrong server while unbound.
  `unbind` and a restart undo it; nothing in that server is acted on before its settings are changed
  (defaults, shadow on).
- **The wrong database leaves the server**: an existing deployment started without `GUILD_ID`
  against an empty or wrong database (a fresh volume, a mistyped `DATABASE_URL`) enters setup mode and
  leaves its server. Restore the database before starting (`operations.md`); re-adding the bot after a
  correct restore brings it back.
- **A fresh install leaves servers** the application was in. Documented in `setup.md`: use a dedicated
  application.
- **Events missed in the handover**: the bound server's events between its join and the full host's
  start (the rule in §3). Nothing is configured yet to act on them.
- **A member stream cut by shutdown** leaves the member cache partial until the next IDENTIFY; the
  process is exiting anyway.

## Amendments

- 2026-12-13, [ADR 0019](0019-dashboard-first.md) (dashboard first): **`unbind` is planned, not
  built**: slice 6 `bind-unbind` is still to come, and the docs name `kei-kun unbind` as planned
  until it lands. It stays a CLI command (H2; a web route changing the served server stays
  rejected, H3). `rebind` was option H1, not chosen, and is not planned.

- 2026-12-23, disgo v0.21.0: `DispatchEvent` calls the listeners outside the event manager's mutex, so
  one may add a listener; `RequestMembersWithQuery` takes whether to ask for presences (`false` here).
- 2026-12-24: a gateway that fails to open no longer ends the start, in setup mode or bound: `gwwatch` restarts
  the bot after 5 minutes ([ADR 0014](0014-action-queue.md#10-the-gateway-and-disgo)).
