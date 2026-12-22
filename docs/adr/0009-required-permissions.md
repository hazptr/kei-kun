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
  ADR 0008 adds Kick Members to `antispam` (slice 4a-2), and Send Messages and Send Messages in
  Threads (slice 5b); the union and `setup.md` change then.
- **`internal/permissions`**, a shared package holding a module, as `logpost` does: `InviteURL`,
  `AppIDFromToken`, and the module `Check`, named `permissions` after its package. Display names,
  effective permissions and the hierarchy are `core`'s (ADR 0003 amendment `perms-invite`).
- **Invite link**: `https://discord.com/oauth2/authorize?client_id=…&scope=bot+applications.commands&permissions=…&guild_id=…&disable_guild_select=true`.
  It grants the set on first invite; afterwards, if the bot's role lacks a permission, edit the bot's
  role. Whether re-authorising updates the managed role is unverified; it is tested
  on the test server once the bot token arrives.
- **Application ID**: the token's first segment. For applications created before 2016, whose bot
  user ID can differ from the application ID, the link names the wrong client.
- **`kei-kun invite`** prints the link for `requiredPermissions()`, the union of the feature packages'
  constants, from `DISCORD_TOKEN` and `GUILD_ID` only. A test pins it to the host's union.
- **Start**: the `cmdsync` module registers the commands, one try. Missing Access or Unknown Guild
  (not in the server, GUILD_ID is wrong, or the bot lacks the applications.commands scope) is not
  fatal: one warning with `guild_id` and `invite_url`, the commands pending, and the gateway opens.
  Any other failure ends the start, as before.
- **Later**: the handlers only wake `cmdsync`'s job `sync` through a 1-buffered channel (a wake
  already waiting covers the next): a GuildJoin for GUILD_ID, and every GuildReady (one idempotent
  PUT per IDENTIFY, covering a removal or re-add missed while the session was lost). A GuildLeave
  marks the bot not in the server, without a registration. The job tries three times over a minute
  (waits of 20 s and 40 s), logs every try, logs a last failure at error and waits for the next
  wake. Its context ends at the start of shutdown, so a wait between tries never holds up the
  drain, and handlers never run long, so `cmdsync` sets no `Limits`. The host supports `GuildJoin`,
  `GuildReady` and `GuildLeave` (intent Guilds).
- **Health**: the `cmdsync` row is OK once registered; otherwise Degraded, `Commands not
  registered` with the link while the last failure was not-in-guild (or the bot was removed), or
  `Commands not registered: <cause>` (Discord's message) after another failure. `cmdsync.State`
  exposes the same (`Registered`, `NotInServer`, `Cause`) to other callers.
- **Check**: the `permissions` module reads the caches on every `Health` and `Report`. OK with
  nothing missing; Degraded with `Missing: <names>` and `Invite: <link>`, or while the server, the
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
  (Amended by ADR 0006's `perms-web` amendment: with the dashboard on, its sign-in screen offers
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
- 2026-12-22, [ADR 0025](0025-moderation-tools.md) (**Proposed**; in force once that ADR is
  accepted): `mod` also declares View Channels, Read Message History, Manage Messages, Manage
  Channels, Manage Roles, Manage Threads, Send Messages, Send Messages in Threads, Create Public
  Threads and Create Private Threads, each with the slice that uses it. New in the union: Manage
  Channels, Manage Threads and the two Create Threads permissions, which a lock can only deny while
  the bot holds them. `core.PermissionName` gains their names. A running server edits the bot's role.
