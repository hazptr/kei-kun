# 0009. Required permissions: declared by modules, invite link and check

- Status: Accepted (2026-12-12)
- Date: 2026-12-12
- Deciders: the maintainer

## Context

The bot's permissions are set by hand from a list in `setup.md`; nothing reports one missing later.
The set lives only in the docs. A bot started before it is in the server fails at the command sync
and exits.

ADR 0003 §1: a new capability is a new optional interface with its own ADR.

## Options

**Where the set lives**

1. **An optional capability** `core.Permissioned`, joined by the host over the registered modules.
   The declaration sits with the code that needs it.
2. **One list in `cmd/kei-kun`.** Drifts from the modules.
3. **Do nothing.**

**Static or settings-dependent**

1. **Static per module.** The invite link is stable; the CLI needs no database.
2. **From settings** (Moderate Members only while a timeout action is on). The link changes with the
   settings, a permission shows missing only once its action is on, and the CLI needs the database.

**Application ID for the CLI**

1. **The token's first segment** (base64 of the bot user's ID; disgo derives `ApplicationID` the same
   way). Offline.
2. **`GET /oauth2/applications/@me`.** A network dependency for a command meant to run first.

**When to recompute the check**

1. **On every read** from the caches.
2. **On guild, role and member events.** New host events for what a cache read answers.
3. **On an interval.** A goroutine, and stale between runs.

**A bot that isn't in the server at start**

1. **Crash loop**: log the link and exit; compose restarts it. The dashboard and `/status` are never
   reachable, the log repeats the link every restart, and a kick at runtime leaves a running bot
   with stale commands.
2. **Stay up**: warn once with the link, open the gateway anyway, register the commands when the
   server's GUILD_CREATE arrives (start, or a kick and re-invite at runtime). Needs a guild-join
   hook in the host.

**Channel overwrites**

1. **Server-wide only** (roles, `@everyone`, Administrator, timeout).
2. **Per channel** as well: a channel override can deny what the role grants.

## Decision

Capability, static, the token, every read, stay up, server-wide now with per-channel as a follow-up.

- **`core.Permissioned`**: `Permissions() discord.Permissions`, fixed whatever the settings. Feature
  packages export the set as `Permissions`, which the method returns. `Host.Permissions()` is the
  union over the registered modules; the capability logs as `permissions`. `settings.Unavailable`
  takes the replaced module's set and declares it.
- **Per-module rule**: a module declares everything its own calls need, even what another module
  declares too. Each package's test pins its constant.
- **Declarations**: `logpost` View Channels, Read Message History, Send Messages, Embed Links, Attach
  Files; `modlog` View Channels, View Audit Log; `antispam` View Channels, Manage Messages, Ban
  Members, Moderate Members; `mod` Kick, Ban and Moderate Members. Union `1099511753862`.
- **`internal/permissions`**, a shared package holding a module, as `logpost` does: `InviteURL`,
  `AppIDFromToken`, and the module `Check`, named `permissions` after its package. Display names,
  effective permissions and the hierarchy are `core`'s (ADR 0003 §1).
- **Invite link**: `https://discord.com/oauth2/authorize?client_id=…&scope=bot+applications.commands&permissions=…&guild_id=…&disable_guild_select=true`.
  Discord grants the set when the bot joins. Authorising again leaves the managed role of a bot in the
  server as it is (tried 2026-12-25), so a permission it lacks is turned on in the role.
- **Application ID**: the token's first segment. For applications created before 2016, whose bot
  user ID can differ from the application ID, the link names the wrong client.
- **`kei-kun invite`** prints the link for `requiredPermissions()`, the union of the feature packages'
  constants, from `DISCORD_TOKEN` and `GUILD_ID` only. A test pins it to the host's union.
- **Start**: the gateway opens without waiting for the commands. The `cmdsync` module's job registers them
  once the server's roles are cached, on its GUILD_CREATE, or at once after the setup mode. So a start is one write, with
  each command shown to whom it should be ([ADR 0018](0018-access-control.md) §6); until then Discord keeps the list of the
  last run. No refusal ends the start.
- **Not in the server** (READY doesn't list it), or refused with Missing Access or Unknown Guild (the bot lacks the
  applications.commands scope): one warning with `guild_id` and `invite_url`, and the row is Degraded with the link. Out of the
  server nothing is sent.
- **Later**: the job compares the commands with what Discord last accepted every 5 seconds, and at once on a GuildJoin
  or GuildReady for GUILD_ID, whose handlers only wake it through a 1-buffered channel. It sends them when they differ, or when
  the bot was added again: after a GuildLeave, or when the server's `joined_at` is another one, which covers a
  removal while the session was lost. A new session alone sends nothing.
- **A failed try** is made again until it lands, whatever it was for: after 20 s, 40 s, then every 10 minutes, and never
  before the wait a 429 names. Each is logged, the third at error. A list refused for its content
  (HTTP 400) is logged at error every time. A try has 30 s and its context ends at the start of shutdown, so
  it never holds up the drain. The host supports `GuildJoin`, `GuildReady` and `GuildLeave` (intent Guilds).
- **Health**: the `cmdsync` row is OK while Discord has the commands as they should be; otherwise Degraded, with the next
  try: `Commands not registered` with the link while the bot has no access, `Commands not registered` with Discord's message after
  another failure, and `Commands not updated` when Discord still has the list it accepted before. A list refused for its content is
  Down, as only another version cures it. Down makes the container unhealthy, which restarts nothing: `gwwatch` looks
  at the gateway alone.
- **Check**: the `permissions` module reads the caches on every `Health` and `Report`. OK with
  nothing missing; Degraded with `Missing: <names>` and the bot's managed role, or while the server, the
  bot's member, its roles or `@everyone` aren't cached; never Down. A timed-out bot keeps only View
  Channels and Read Message History, so the rest shows missing until the timeout ends.
- **Dashboard**: `GET /api/status` gains `permissions: {checked, missing, inviteUrl, channels}`;
  `channels` is reserved and always empty. Not redacted for non-admin staff: permission names and the
  link aren't secret, and only a member with Manage Server can use the link.
- **Follow-up `perms-channels`**: `core.ChannelPermissioned { ChannelPermissions()
  map[snowflake.ID]discord.Permissions }`, settings-dependent (the log and honeypot channels) and
  check-only; computed with `caches.MemberPermissionsInChannel`; reported as
  `permissions.channels: [{id, missing}]`, with no invite link (overrides are per channel).

## Consequences

- The operator runs `kei-kun invite` instead of ticking permissions; `/status` and the dashboard name
  what is missing.
- A bot that isn't in the server runs Degraded and registers its commands when invited. With no
  guild reachable, the log is the only reliable place for the link: `/status` needs the commands and
  dashboard sign-in needs the server.
  (ADR 0006 §3: with the dashboard on, its sign-in screen offers
  the link too, through the public `/api/setup`.)
- A new module that calls Discord declares its permissions, pins them in a test and adds its constant
  to `requiredPermissions`; `TestBuildHost` fails if it doesn't.
- A channel override that denies the bot still fails at use until `perms-channels`.
- A server that doesn't want a module's actions still grants their permissions.

## Amendments

- 2026-12-12, `bind-setup` ([ADR 0012](0012-server-binding.md)): **Invite link**: two forms,
  `InviteURL` (bound: `guild_id`, `disable_guild_select=true`) and `SetupInviteURL` (unbound:
  neither). **`kei-kun invite`** reads `DISCORD_TOKEN` and the binding (`DATABASE_URL`, one 5 s
  attempt), not `GUILD_ID`; still no Discord call; unbound, it prints the setup link and `not
  bound` on stderr. **Start**: the cmdsync warning drops "GUILD_ID is wrong": `not in the server or
  the bot lacks the applications.commands scope`; `docs/operations.md`'s `Not in the server` cause
  list likewise. **Consequences**: the log is the only place for the link only with the dashboard
  off, bound or not (from `bind-dashboard`, which serves the setup link; until then setup mode
  logs it whether or not the dashboard is on).
- 2026-12-22, [ADR 0025](0025-moderation-tools.md): `mod` also declares View Audit Log, View
  Channels, Read Message History, Manage Messages, Manage Channels, Manage Roles, Manage Threads,
  Send Messages, Send Messages in Threads, Create Public Threads and Create Private Threads, each
  with the slice that uses it. New in the union: Manage Channels, Manage Threads and the two Create
  Threads permissions, which a lock can only deny while the bot holds them. `core.PermissionName`
  gains their names. A running server edits the bot's role.
- 2026-12-27, `hide-commands`: **Start**, **Later** and **Health** rewritten. Before, the start registered the commands before
  the gateway opened, and every GUILD_CREATE did again. With visibility from the roles
  ([ADR 0018](0018-access-control.md) §6) the first write would have shown hidden commands to everyone.
