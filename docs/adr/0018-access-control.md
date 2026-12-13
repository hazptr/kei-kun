# 0018. Access control: capabilities and role groups

- Status: Proposed
- Date: 2026-12-13
- Deciders: the maintainer

## Context

The maintainer, 2026-12-13: role handling is repeated in every module; he asked for "a higher level
privileges system, with more fine-grained access control", and then set its shape: **the top level
exposes an access control system, each module hooks into it, access control is centralised in the
dashboard, and nobody rewrites that code again.**

What `main` (`5fc0168`) does today:

| Where | What it decides | How |
|---|---|---|
| `core/staff.go` | who is staff | `Shared.IsStaff`: owner, Administrator, or a role in `shared.staff_roles` |
| `mod/mod.go`, `mod/members.go` | who may use the eleven mod commands; who may be acted on | `IsStaff` on the caller; `IsStaff` on the target (`msgNotStaffTarget`); ADR 0013 P1 adds the action's Discord permission on top |
| `status/status.go` | who gets `/status` | `IsStaff` |
| `github/references.go` | who skips the per-member reference limit | `IsStaff` |
| `github/hintreply.go` | who never triggers a hint | `IsStaff` or a role in `github.hint_exempt_roles` |
| `github/dismiss.go` | who may dismiss someone else's hint | `IsStaff` |
| `antispam/antispam.go` | who every rule skips | `IsStaff` or a role in `antispam.exempt_roles` |
| `levels/award.go` | who earns no XP | a role in `levels.exempt_roles` (staff earn) |
| `tags/cores.go` | who manages tags | `IsStaff`, else a role in `tags.manager_roles`, else Manage Messages while that list is empty |
| `dashboard/access.go` | who may sign in; who is "Admin" | `IsStaff` by REST; `Admin` = owner or Administrator |
| `webapi` `Router.Admin()` | Admin-only routes (binding log, void) | `Viewer.Admin` |
| `settingsapi` (`Opts.AdminOnly`) | who edits `shared.*`, `extrepos.repositories`, `modlog`'s retention, ignored channels and attachment settings | `Viewer.Admin` |
| `dashboard/own.go` `status` | who sees the listen address and web directory | `Viewer.Admin` |
| ADR 0013 §4, ADR 0015 §11 | who views each page, edits reasons, lifts timeouts, voids, manages rewards | the table: "all staff", "staff with Moderate Members", "staff with Manage Roles", "Admin" |
| ADR 0013 P2 (slice 23) | who sees the six member-action commands in the picker | `default_member_permissions` = the action's permission |

Not privileges, and not changed here: the bot's own permissions (ADR 0009, `core.BotCanAct`), the
role hierarchy (the bot's and the caller's, `hierarchyRefusal`, ADR 0015's "a role above the
viewer's highest role"), and the member's right to post in a channel before the bot answers
publicly on their behalf (`canShow`/`canSend` in `github/search.go`, `extrepos/lookup.go`,
`tags/commands.go`) or to see a channel in a picker (`settingsapi/render.go`). These are Discord's
own gates (§2, exceptions).

The cost of today's shape:

- **Every module reimplements it**: four role-list settings, each with its own `Validate`, its own
  `maxRoles`, its own help text, its own section; seven call sites that build a `core.Member` and
  ask `IsStaff`; three different fallback rules (tags' Manage Messages, P1's permission, the
  dashboard's Admin).
- **Two concepts are mixed**: *who may act* (manage tags, ban) and *who a feature applies to*
  (skipped by anti-spam, earns no XP) both read raw role lists, and "staff" is both.
- **Granularity stops at "staff" and "Admin"**: a server can't let helpers read cases without
  letting them warn, or let a trial moderator time out without editing settings.
- **The dashboard can't show who may do what**: the answer is spread over code, settings and ADRs.

Forces:

- **Hot path**: anti-spam, levels and both GitHub steps ask membership questions on every message:
  100,000 messages a day, peaks of ~20 a second (ADR 0016's numbers). No DB or REST per check.
- **The dashboard works with the gateway down** (ADR 0006 §7: access by REST, rechecked every 5
  min, 30 s before a change).
- **Decisions in force**: one staff rule, and *other Discord permissions don't make anyone staff*
  (ADR 0004 amendment `generic-staff`, 2026-12-12); an action also needs the permission a person
  needs by hand (ADR 0013 P1, decided); the six member-action commands are hidden by
  `default_member_permissions` (P2, decided).
- **Nothing is deployed**: no settings migration; old keys are replaced, not translated.
- **ADR 0017's dependency rule**: features depend on core and shared services only. Access is a
  shared service; features reach it through consumer interfaces.

## Options

**A. Where access lives**

1. **Per module, as now**, with a shared helper. Keeps the duplication the maintainer named.
2. **A central access service; modules declare capabilities and scopes through a core hook**, the
   way they declare commands, jobs, health and permissions (ADR 0003 §1, ADR 0009). One check API,
   one store, one page generated from the declarations.
3. **Discord permissions only** (map each action to a Discord permission, no groups). No new UI, but
   "may read cases" or "may manage tags" has no Discord permission, and P1's staff part is lost.

**B. Where groups and grants are stored**

1. **One settings group, `access`** (ADR 0004): typed, validated as one document, live through
   `core.Source`, audited per key in `guild_settings_audit`, editable by CLI. A few kilobytes.
2. **Tables** (`access_groups`, `access_grants`): a migration, queries, and an audit trail to build;
   nothing gained at this size (≤ 22 groups, ≤ ~40 grants).

**C. Can a member's own Discord permissions grant a capability?**

1. **Never**: only groups and roles. A fresh server with no groups set has no moderators but
   Administrators; Discord's model doesn't carry over.
2. **For capabilities that mirror a Discord action, as a per-grant switch** ("members with Ban
   Members"), default on where the action is one Discord itself offers by hand. Bot-only surfaces
   (cases, the dashboard, settings) still need a group: permissions never make anyone staff.
3. **Any permission as a grant subject**. Reopens `generic-staff`: Manage Messages could open the
   dashboard.

**D. Granularity of the member actions**

1. **Per command** (eleven): `ban` without `unban` is no real control (an unban undoes a ban), and
   `softban` is a ban plus an unban.
2. **Per Discord permission** (timeout, kick, ban) plus warn/note: the lines Discord itself draws
   (P1's permissions and P2's picker), and the lines a server can explain.
3. **One `mod.act`**: no trial-moderator tier.

**E. Where scope assignments live**

1. **Each module's settings**, referencing groups instead of roles. The access question is again
   spread over settings pages.
2. **Declared scopes, assigned in the `access` document** and edited on the Access page. Every
   group reference lives in one document, so validation is local and a deleted group can't dangle.

**F. How the dashboard knows a viewer's capabilities**

1. **A capability list on the session**, computed at each recheck: a grant change waits up to 5 min.
2. **The member (roles, permissions, owner) on the session**, capabilities computed per request from
   the live snapshot: grant changes apply at the next request, role changes at the recheck (≤ 5 min
   to read, ≤ 30 s to change, as today). Two columns.
3. **The gateway's member cache per request**: live, but the dashboard stops with the gateway.

**G. Do nothing**: the next module (auto responses, stickies) adds a fifth role list and an eighth
`IsStaff` call; the dashboard still can't answer "who may ban?".

## Decision

A2, B1, C2, D2, E2, F2. One sentence: **core exposes an access system; modules hook in by declaring
capabilities and scopes; one service answers every check from memory; the dashboard's Access page is
generated from the declarations and is the only place access is configured.**

### 1. The hook: modules declare, they don't check

Two new optional capabilities in `core` (ADR 0003 §1: a new capability gets an ADR; this is it),
asserted like the others and joined by the host like `Permissioned`:

```go
package core

// CapID names a capability: "<declarer>.<name>", [a-z0-9_.], the declarer's
// Name() first ("tags.manage"). Stable: grants are stored by it.
type CapID string

// ScopeID names a scope, the same way ("levels.no_xp").
type ScopeID string

// GroupID names a role group: "staff", "moderators", or a custom slug.
type GroupID string

const (
	GroupStaff      GroupID = "staff"
	GroupModerators GroupID = "moderators"
)

// Capability is an action a module lets some members take.
type Capability struct {
	ID    CapID
	Label Msg // catalog message: "Manage tags"
	Help  Msg // catalog message: one sentence, what holding it allows
	// Default is the grant in force while the access document has no
	// override for this capability.
	Default Grant
	// Permission is the Discord permission that matches the action
	// (Ban Members for a ban); 0 for none. With Required it is needed
	// besides the grant (ADR 0013 P1); a Grant's Hand lets holding it
	// grant the capability.
	Permission discord.Permissions
	Required   bool
	// Dangerous: hard to undo, or widens what the bot does for its
	// holder. The Access page asks to confirm a grant; never @everyone.
	Dangerous bool
	// Locked: the owner and Administrators only; no grant may name it.
	Locked bool
}

// Grant is who holds a capability, besides the owner and Administrators.
type Grant struct {
	Groups []GroupID
	Roles  []snowflake.ID // stored overrides only; defaults name groups
	Hand   bool           // holding Permission grants it
}

// Scope is a set of members a feature applies to differently: skipped,
// exempt, protected.
type Scope struct {
	ID      ScopeID
	Label   Msg
	Help    Msg
	Default []GroupID
	// Editor may change the scope's groups on the Access page; "" is the
	// declaring module's settings capability (§8), else access.manage.
	Editor CapID
}

// Capable is a module (or editor, or dashboard provider) that declares
// capabilities.
type Capable interface{ Capabilities() []Capability }

// Scoped is a module that declares scopes.
type Scoped interface{ Scopes() []Scope }
```

**Commands declare their gates too.** `core.Command` gains

```go
	// Caps gates full command paths ("/tag/create") on a capability;
	// the host checks it before the handler runs. A path not listed is
	// for everyone.
	Caps map[string]CapID
```

The host already enumerates every full path for the route check (ADR 0003 §1); it now also wraps
each gated path: it builds the caller's `core.Member` (`core.MemberFromCache` on the interaction's
member, as `mod.staff` does today), asks the service, and answers a refusal itself, ephemerally,
through one core message: `Not allowed.`, or `Missing: Ban Members.` when only `Required` failed.
The handler runs only for a member who holds the capability. A cache miss is the error the host
already answers ("a member the rule can't be applied to is never let through"). `Register` fails
for a `Caps` key that isn't one of the command's paths or names a capability nobody declared.

**Dashboard routes declare theirs.** `webapi.Router.Admin()` becomes

```go
// Need returns a router whose routes require cap; the dashboard
// answers a viewer without it 403 missing_capability (the label).
func (r *Router) Need(cap core.CapID) *Router
```

and `Endpoint.Admin` becomes `Endpoint.Cap`. A route outside `Need` requires `dashboard.use` only;
`dashboard.New` fails for a state-changing route (`Post`, `Patch`, `Delete`, an unsafe `Raw`) without
one, or for an undeclared capability, so a new action can't ship ungated.

**What a module writes for access, all of it**: the `Capabilities()` and `Scopes()` lists, the
command `Caps` map, `r.Need(...)` on its routes, an `access.In(member, scope)` where a scope applies,
and an `access.Can(member, cap)` only where a check is conditional on data (the hint's author may
dismiss; anyone else needs `github.dismiss`). No settings key, no `Validate`, no help text, no UI.

The host logs each module's capabilities and scopes at start (as `permissions` today) and fails for
a duplicate ID or one not prefixed by its declarer's name. A module replaced by
`settings.Unavailable` keeps its declarations (as with `Permissioned`), so its grants stay visible
and editable while it is down.

Non-module declarers are passed by `main` in the same list: the dashboard (`dashboard.*`), the
settings API (`settings.*`, generated from the registry, §8) and the access service
(`access.manage`).

### 2. The check API: one service, from memory

`internal/access`, a shared service (ADR 0017 §1): it owns the `access` settings group, never
imports a feature, and features declare a consumer interface over its two calls:

```go
// Check is whether m holds c, and when not, the Discord permission it
// lacks (Required) or 0 for no grant.
func (s *Service) Check(m core.Member, c core.CapID) (ok bool, missing discord.Permissions)
func (s *Service) Can(m core.Member, c core.CapID) bool // Check's ok
// In is whether m is in any group assigned to scope.
func (s *Service) In(m core.Member, scope core.ScopeID) bool
```

`Check`, in this order:

1. An undeclared `c`: false, logged once at error (a test per module pins its IDs, so this is a bug).
2. **The owner or an Administrator: true**, every capability, locked ones included.
3. `Locked`: false.
4. Granted: one of the member's roles is in the grant's roles or in one of its groups, or `Hand` and
   the member's server-wide permissions hold `Permission`.
5. Granted and, for `Required`, the permission held: true. Granted without it: false with `missing`.

`In`: the member is in one of the scope's groups. Group membership (§3) makes the owner and
Administrators members of Staff, so a scope assigned Staff covers them.

`core.Member` is unchanged (user, roles, server-wide permissions, owner). Its builders stay:
`core.MemberFromCache` for gateway events and interactions, the dashboard's REST check (§8).

**Documented exceptions**, the only places code still reads roles or permissions itself:

- the service itself, and its owner/Administrator rule;
- Discord's own gates: the bot's permissions and hierarchy (`core.BotCanAct`), the caller's
  hierarchy against a target or a role (`hierarchyRefusal`, ADR 0015's reward role check), a
  member's channel permissions before a public answer in their name (`canShow`/`canSend`, which
  move into one `core.CanPostIn(ch, perms)`), and channel visibility in the settings pickers;
- `default_member_permissions`, derived from declarations (§6).

`core.Shared.IsStaff`, `core.HasAnyRole` and `Viewer.Admin` as a gate are removed. `Viewer.Admin`
and `MeUser.Admin` stay as display facts (the "always passes" mark on the Access page).

### 3. Role groups

A group is a named set of roles, defined once, on the Access page.

| Group | ID | Members | Removable |
|---|---|---|---|
| **Staff** | `staff` | its roles, the Moderators' roles, the owner and Administrators | no; roles editable |
| **Moderators** | `moderators` | its roles | no; roles editable |
| custom | slug chosen at creation, `[a-z0-9-]`, 1–32, fixed | its roles | yes, unless a grant or scope names it (refused, listing them) |

- Moderators are staff: a moderator role doesn't also need to be listed in Staff.
- The owner and Administrators are in Staff and in no other group: a custom "Muted" group used for
  `levels.no_xp` doesn't silently include every Administrator. They pass every capability anyway.
- Groups don't nest otherwise, and hold roles only (no users, no permissions: C2 puts permissions on
  the grant, where `generic-staff` can still hold for bot-only surfaces).
- Limits: 20 custom groups, 25 roles per group (the role pickers' limit today), names 1–50 characters,
  unique case-insensitively.
- A role deleted in Discord stays listed, shown as deleted, and matches nobody.

### 4. Grants

- **Subjects**: groups and roles (`Grant.Groups`, `Grant.Roles`), plus `Hand` (option C2).
- **Defaults live in code** (`Capability.Default`). The access document stores **overrides only**:
  one record per overridden capability, replacing its default whole. *Reset to default* deletes the
  record. An override with no subjects is "the owner and Administrators only".
- **Hand** is offered only for a capability with a `Permission`. It is how Discord's native model
  works out of the box: with the defaults of §11, a member Discord lets ban by hand may use `/ban`,
  without anyone filling a group. It never applies to bot-only capabilities (no `Permission`), so
  Manage Messages doesn't open the dashboard or the case list: `generic-staff`'s rule holds there.
- **Required** keeps P1: a capability whose action Discord gates (timeout, kick, ban, hand out a
  role) also needs that permission, whoever granted it. Fixed in code; changing it is §14 Q3.
- **Dangerous** grants: a confirmation on the Access page; `Validate` refuses `@everyone` (the role
  whose ID is the guild's) as a subject.
- **Locked** (`access.manage`): `Validate` refuses any override record for it.

### 5. Scopes

A scope is "who a feature applies to differently". Declared by the module, assigned groups (not
roles) in the access document, defaults in code, overrides stored as for grants.

- Each scope names its editor (`Scope.Editor`): by default the declaring module's settings
  capability, so staff who could edit `antispam.exempt_roles` yesterday edit Anti-spam's exemption
  today; a module without a settings group uses `access.manage`.
- Scopes reference groups only. "Skip this one role" means a group with that role; the group then
  has a name the next reader understands.
- Owner and Administrators: through Staff (§3). Where a feature needs them always skipped whatever the
  assignment (anti-spam: it can't act on them anyway, and an alert about the owner is noise), the
  module says so in code next to its `In` call; anti-spam is the only one.

### 6. The outer gate: Discord's command permissions

Discord's gate (`default_member_permissions`, and the server's own overrides under Server Settings →
Integrations) runs first; the bot's capability check runs second. Both must pass.

- **Derived, not declared twice**: `cmdsync` sets `default_member_permissions` on a command to the
  `Permission` of the capability gating its root path when that capability is `Required`, and leaves
  it unset otherwise. That yields exactly P2's six commands (`/timeout`, `/untimeout`, `/kick`,
  `/ban`, `/softban`, `/unban`); slice 23's per-command constants become this rule, pinned by the same
  registration test. Commands without a `Required` capability stay visible to everyone: Discord
  can't express a group, and the host refuses the rest.
- **A capability granted to a role Discord hides the command from**: with `Required` (the only case
  where the bot hides anything), the member also lacks the permission, so the check would refuse
  them anyway; the two gates agree. A server admin who widens the command under Integrations shows it
  to them, and the host answers `Missing: Ban Members.`
- **Integrations narrows** (denies a role the command) while a grant allows it: Discord wins for the
  command; the same capability still works on the dashboard (Lift timeout). The Access page marks
  each capability that gates a hidden command with one label, `Picker: Ban Members` (docs/access.md
  explains the Integrations override; the page doesn't). Reading the server's overrides
  (`GET /applications/{app}/guilds/{guild}/commands/permissions`) to warn per role is a follow-up,
  not in these slices.
- The bot never registers a command more visible than its capability's `Required` permission, and
  never re-registers on a grant change (registration stays static, ADR 0009's reasoning).

### 7. Storage: the `access` settings group

One settings group (ADR 0004), `Module: "access"`, built with the catalog like `SharedSpec(locales)`:

| Key | Kind | Default | What |
|---|---|---|---|
| `staff_roles` | roles, ≤ 25 | empty | Staff's roles (from `shared.staff_roles`; `STAFF_ROLE_IDS` seeds it) |
| `moderator_roles` | roles, ≤ 25 | empty | Moderators' roles |
| `groups` | records, ≤ 20: `id`, `name`, `roles` | none | custom groups |
| `grants` | records, ≤ one per capability: `capability`, `groups`, `roles`, `hand` | none | overrides of `Capability.Default` |
| `scopes` | records, ≤ one per scope: `scope`, `groups` | none | overrides of `Scope.Default` |

- **`Validate`** is local to the document, which holds every group reference: unique group IDs and
  names, every referenced group defined, `hand` only where the capability has a `Permission`, no
  record for a locked capability, no `@everyone` on a dangerous one, the limits above.
- **An override naming a capability or scope nobody declares** (a module removed) is ignored, listed
  as stale on the Access page and in the `access` health row (Degraded, `1 stale grant`), and dropped
  at the next save. It doesn't invalidate the group.
- **An invalid document** (hand-edited, or the CLI) follows ADR 0004 decision 2: the service runs on
  the defaults with no group roles, so only the owner and Administrators hold anything and Staff is
  them alone. Fail closed.
- **CLI**: `kei-kun settings show|set access …` as for any group (applies at the next start), plus
  `kei-kun access check <user>` printing the member's groups, capabilities and scopes from the stored
  document and a REST read of the member, for "why can't X do Y" without the dashboard.
- **Why settings, not a table** (B1): the document is a few kilobytes, changes a few times a month,
  and the settings layer already gives one revision per save, optimistic concurrency, per-key audit
  with old and new text, live reload through `core.Source`, and the CLI.

### 8. The dashboard

**Sign-in and sessions.**

- The access check (ADR 0006 §7) returns the member (roles, server-wide permissions, owner) from the
  same two REST calls; sign-in and every request require `dashboard.use`. Refused: sessions deleted,
  `401 revoked`, as today.
- **Migration `00032_dashboard_session_member.sql`** (owner `dashboard`): `dashboard_sessions` gains
  `role_ids BIGINT[] NOT NULL DEFAULT '{}'` and `permissions BIGINT NOT NULL DEFAULT 0`, written by each
  check. Each request computes the viewer's capabilities from that member and the current snapshot:
  a grant change applies at the next request (a revoked `dashboard.use` signs the user out then); a
  role change at the recheck, ≤ 5 min to read and ≤ 30 s to change, as today.
- **`Required` permissions on the dashboard** are checked on the same session member, so ADR 0013
  §4's separate member-cache read and its `503 member_unknown` go: one member per request, and the
  30 s change recheck bounds its age as it bounds staff revocation today.

**`/api/me`** gains `caps: string[]` (the viewer's capabilities, sorted). `Section` gains `cap` (its
view capability, `dashboard.use` when it has none) and `/api/me` lists only sections the viewer can
view; `AdminOnly` goes. The SPA hides nav entries, routes and buttons by `caps`; every route is
checked again on the server (`Router.Need`). Per-item `actions` lists (ADR 0013 §4: what a case or
active entry offers this viewer) are computed with `Check` and stay.

**The Access page**, `/access`, generated entirely from the declarations, the dashboard's own route
(not a section):

- **Groups**: Staff and Moderators (roles), custom groups (create, rename, roles, delete).
- **Capabilities**, grouped by declarer with its title: label, help, the grant in force (groups,
  roles, *Members with Ban Members* when `hand`), *Default* or *Changed* with *Reset*, marks for
  dangerous and locked, the `Required` permission ("Also needs Ban Members"), and §6's Discord note
  under capabilities that gate a hidden command.
- **Scopes**: label, help, the assigned groups, *Default*/*Changed*.
- **Check a member**: pick a member (the member search of ADR 0013 §3), see their groups, every
  capability with yes/no and why ("Moderators", "Ban Members", "Administrator"), and every scope.
- Nothing on it is written per module: a new module's access appears there from its declarations.

Routes: `GET /api/access` (catalog, document, revision; `dashboard.use`: every staff member may read
who may do what), `PATCH /api/access` (the changed parts and the revision), `GET
/api/access/check/{user}` (`dashboard.use`). The patch is authorised per part: groups and grants need
`access.manage`; a scope its `Editor`. It is written through `settings.Group` (`via = 'dashboard'`).

**Settings pages** render no role list for access or scope: the role keys of §12 are gone, and a
module's settings page shows, where its scope used to be, one read-only line naming the assigned
groups and linking to the Access page ("Skipped: Staff, Bots · Access"). `antispam.alert_role` (whom
an alert pings) is not access and stays.

**Settings capabilities** are generated by the settings API from the registry: `settings.view` (read
every group), one `settings.<group>` per group (edit its unprotected keys), and `settings.protected`
for keys marked protected. `Opts.AdminOnly` is renamed `Opts.Protected`, same keys as today;
`FieldInfo.ReadOnly` comes from the viewer's capabilities. The `access` group itself is not on the
generic settings pages; the Access page edits it.

**Audit.** Every access change is audited three ways: a `guild_settings_audit` revision (who, `via`,
old and new text per key), the request's `dashboard_audit` row with a summary (`grant mod.ban: +
Helpers, hand off`; `group helpers: + @Trial Mod`; `scope antispam.exempt: reset`), and a post to the
mod log (`shared.log_mod`) naming who changed what, so a change is visible to every staff member who
reads the log, not only to those who open the audit page. CLI writes get the revision with
`via = 'cli'` (no post: the CLI has no gateway).

### 9. Hot path

- **The snapshot**: rebuilt from the access document on every change (`core.Source` reload), swapped
  through an `atomic.Pointer`: `role → capability bitset` (128 bits), `role → group bitset` (64 bits),
  the hand grants as `(permission, bitset)` pairs, the `Required` permission per capability, and per
  scope its group bitset. It doesn't depend on Discord's role permissions (hand grants read the
  member's permissions at the check), so role and member updates need no rebuild.
- **Measured** (a sketch of this layout, Go, Ryzen 7 5800XT, 250 roles of which 40 granted, members
  with 0–8 roles): `Can` **62 ns**, `In` **61 ns**, **0 allocations**.
- **Per message**: at most four checks (anti-spam exempt, levels no-XP, hint exempt, reference limit
  exempt): ~250 ns. 100,000 messages a day is 400,000 checks, **~25 ms of CPU a day**; a 20-a-second
  peak is 5 µs a second. The `core.MemberFromCache` each step already calls today (cache reads under
  disgo's lock) costs more than the check and is unchanged.
- **Memory**: ≤ 22 groups × 25 roles plus ~40 grants: under 64 KB with map overhead, swapped whole;
  a rebuild is microseconds.
- **No DB, no REST, no lock of ours** on any check. The dashboard's per-request computation is the
  same `Check` on the session's member.

### 10. Safety

- **No lockout**: the owner and Administrators pass every capability and are in Staff, in code, not in
  the document; an invalid document leaves them in (§7).
- **`access.manage` is locked**: only the owner and Administrators, never granted, so it can't be
  removed from Administrators nor given away. Scope editing by a module's settings holders can only
  move groups in and out of scopes, never change what a group contains or grant anything.
- **No escalation through the bot**: `Required` keeps P1 (granting `mod.ban` doesn't let a member
  without Ban Members ban); the caller's hierarchy check stays (a granted moderator still can't act on
  someone at or above their highest role); `mod.protected` keeps staff out of reach of the mod
  commands; dangerous capabilities can't go to `@everyone`.
- **Every change audited** (§8), and posted to the mod log.
- **Fail closed**: an unknown capability is false; a member the cache can't resolve is never let
  through (as today); a Discord failure on the dashboard is `503`, as today.

### 11. The catalog

Default grants respect ADR 0013 §4 and ADR 0015 §11: their "all staff" is Staff, their "Admin" is the
owner and Administrators only, their "staff with X" is a `Required` X. *Hand* = members holding the
permission hold it.

| Capability | Covers | Default grant | Discord permission | Flags |
|---|---|---|---|---|
| `dashboard.use` | sign in; Overview, member search and pages, tags and leaderboard lists, reading the Access page | Staff | | |
| `dashboard.audit` | Audit: Dashboard and Settings tabs | Staff | | |
| `dashboard.setup` | Audit: Binding tab; deployment details on the Overview | Admins only | | |
| `status.view` | `/status`; the Overview's health rows | Staff | | |
| `mod.cases.view` | `/case`, `/history`; Cases, case page, Active, the member page's cases | Staff | | |
| `mod.cases.edit` | `/reason`; reason edit | Staff | | |
| `mod.cases.void` | void, un-void (ADR 0013 §17) | Admins only | | dangerous |
| `mod.warn` | `/warn`, `/note` | Moderators | | |
| `mod.timeout` | `/timeout`, `/untimeout`; Lift timeout | Moderators + hand | Moderate Members, required | |
| `mod.kick` | `/kick` | Moderators + hand | Kick Members, required | dangerous |
| `mod.ban` | `/ban`, `/softban`, `/unban`; scheduled unbans | Moderators + hand | Ban Members, required | dangerous |
| `modlog.messages` | Messages page, the member page's messages, attachment copies | Staff | | |
| `antispam.hits` | Honeypot hits and their content | Staff | | |
| `tags.manage` | create, edit, delete, alias, export, import; command and dashboard | Staff + hand | Manage Messages (grants, not required) | |
| `levels.xp` | `/xp set`, `add`, `remove` | Staff | | |
| `levels.rewards` | add and remove role rewards | Staff | Manage Roles, required | |
| `github.dismiss` | dismiss a hint someone else got (its author always may) | Staff | | |
| `settings.view` | read every settings page and its history | Staff | | |
| `settings.<group>` | edit that group's unprotected keys; one each for `antispam`, `modlog`, `github`, `extrepos`, `tags`, `levels`, `shared` | Staff | | |
| `settings.protected` | protected keys: `shared`'s log channels and language, `modlog`'s retention, ignored channels and attachment copies, `extrepos.repositories` | Admins only | | dangerous |
| `access.manage` | Access page: groups, grants | Admins only | | locked |

| Scope | Who | Default | Editor |
|---|---|---|---|
| `antispam.exempt` | skipped by every anti-spam rule | Staff | `settings.antispam` |
| `levels.no_xp` | earn no XP | none | `settings.levels` |
| `github.hint_exempt` | never trigger support hints | Staff | `settings.github` |
| `github.reference_limit_exempt` | not counted against the per-member reference limit | Staff | `settings.github` |
| `mod.protected` | can't be the target of the mod commands | Staff | `access.manage` |

**Mod granularity** (D2): one capability per Discord permission, plus warn/note. Splitting ban from
unban adds no control (one undoes the other) and softban is both; timeout and untimeout likewise. The
three lines are the ones Discord draws for P1 and P2, so a server reads them as it reads its own role
settings. Warn and note share one: both open a case without touching Discord.

**What changes in effect against today** (nothing is deployed; for the record): timeout, kick and ban
are open to anyone Discord lets do it by hand (today: staff with the permission), by hand grant;
warn and note need Moderators (today: any staff member); everything else is as today.

### 12. Keys and code that go away

Settings keys (pre-deploy, no migration; stored documents with them fail `Validate`'s unknown-key
check only on a hand-made database, and none exists):

| Gone | Replaced by |
|---|---|
| `shared.staff_roles` | `access.staff_roles` |
| `antispam.exempt_roles` | scope `antispam.exempt` |
| `levels.exempt_roles` | scope `levels.no_xp` |
| `github.hint_exempt_roles` | scope `github.hint_exempt` |
| `tags.manager_roles` | capability `tags.manage` (turning *hand* off is today's "a manager role set") |

Environment: `STAFF_ROLE_IDS` seeds `access.staff_roles`; `ANTISPAM_EXEMPT_ROLE_IDS` is removed (no
group to seed it into; `configuration.md` says so).

Code: `core.Shared.StaffRoles`, `Shared.IsStaff`, `core.HasAnyRole`; `settings.ExemptRoles` and its
shared messages and builtin `exemptions` section; each module's `maxRoles` check and role-list help;
`tags.mayManage` and `msgNotManager`; `mod.staff`; `status`'s, `github`'s and the dashboard's staff
calls; `webapi.Router.Admin`, `Endpoint.Admin`, `CodeAdminOnly` (replaced by `missing_capability`);
`Section.AdminOnly`; the per-command `default_member_permissions` constants of slice 23 (§6 derives
them).

### 13. Before and after

**Tags.**

Before: `tags/settings.go` declares `manager_roles` (field, key constant, `CheckRoles`, help text, a
settings section); `tags/cores.go` has `mayManage` (`IsStaff`, else the roles, else Manage Messages
while the list is empty) called first in each of seven `Prepare*` cores; the command and the dashboard
both map its refusal; ADR 0016 documents the rule.

After, the whole of tags' access code:

```go
const CapManage core.CapID = "tags.manage"

func (*Module) Capabilities() []core.Capability {
	return []core.Capability{{
		ID: CapManage, Label: msgCapManage(), Help: msgCapManageHelp(),
		Default:    core.Grant{Groups: []core.GroupID{core.GroupStaff}, Hand: true},
		Permission: discord.PermissionManageMessages,
	}}
}

// in Commands():
Caps: map[string]core.CapID{
	"/tag/create": CapManage, "/tag/edit": CapManage, "/tag/delete": CapManage,
	"/tag/alias": CapManage, "/tag/unalias": CapManage, "/tag/export": CapManage,
},

// in API():
w := r.Need(CapManage)
webapi.Post(w, PathTags, m.createTag)
webapi.Patch(w, PathTag, m.editTag)
// …
```

`manager_roles`, `mayManage` and `msgNotManager` are deleted; the cores trust the gate both surfaces
passed. The Access page shows "Manage tags: Staff, members with Manage Messages", which today is
written only in ADR 0016.

**Levels.**

Before: `levels/settings.go` declares `exempt_roles` (field, `CheckRoles`, `maxRoles`, a comment on
why it isn't `settings.ExemptRoles`); `award.go` reads the member's roles against it; `/xp` checks
`IsStaff` (L4); the reward routes check staff and Manage Roles from the cache (L3).

After:

```go
const (
	CapXP      core.CapID   = "levels.xp"
	CapRewards core.CapID   = "levels.rewards"
	ScopeNoXP  core.ScopeID = "levels.no_xp"
)

func (*Module) Capabilities() []core.Capability {
	staff := core.Grant{Groups: []core.GroupID{core.GroupStaff}}
	return []core.Capability{
		{ID: CapXP, Label: msgCapXP(), Help: msgCapXPHelp(), Default: staff},
		{ID: CapRewards, Label: msgCapRewards(), Help: msgCapRewardsHelp(), Default: staff,
			Permission: discord.PermissionManageRoles, Required: true},
	}
}

func (*Module) Scopes() []core.Scope {
	return []core.Scope{{ID: ScopeNoXP, Label: msgScopeNoXP(), Help: msgScopeNoXPHelp()}}
}

// award: if m.access.In(mem, ScopeNoXP) { return }
// /xp: Caps: {"/xp/set": CapXP, "/xp/add": CapXP, "/xp/remove": CapXP}
// rewards: webapi.Post(r.Need(CapRewards), PathRewards, m.addReward)
```

The settings page loses its Exemptions role list and shows "No XP: none · Access"; ADR 0015's
"staff earn; `exempt_roles` opts a role out" becomes the scope's default.

### 14. Product questions

Each has a default in force until the maintainer decides.

1. **Mod granularity.** *Default: per Discord permission* (`mod.timeout`, `mod.kick`, `mod.ban`)
   plus `mod.warn`. Alternative: per command (eleven).
2. **Hand grants on by default** for timeout, kick, ban and tags (Discord's model out of the box:
   whoever may ban by hand may `/ban`). *Default: yes.* Alternative: off, so only groups grant, as
   `generic-staff` has it for staff today.
3. **`Required` permissions (P1) stay fixed.** *Default: yes*, a grant never lets a member make the
   bot do what Discord wouldn't let them do by hand. Alternative: a per-grant switch to let a group
   act without the permission (the classic mod-bot model; the bot's own permissions then decide).
4. **Built-in groups: Staff and Moderators, Moderators inside Staff.** *Default: yes*, with warn,
   timeout, kick and ban granted to Moderators. Alternative: Staff only (warn back to all staff, the
   Moderators tier a custom group).
5. **`access.manage` locked to the owner and Administrators.** *Default: yes.* Alternative:
   grantable (dangerous), with "a non-Administrator may only grant what they hold" to build.
6. **Who edits a scope**: *default: the module's settings capability* (as staff edit exempt roles
   today). Alternative: `access.manage` only.
7. **Default grants**: *the table of §11*, respecting ADR 0013's table. Open on it: `modlog.messages`
   to Staff (ADR 0013, the maintainer 2026-12-12) or to Moderators.

## Consequences

**Easier**: a new module's access is a declaration; "who may do X" has one answer, on one page, with
a member check; staff tiers (helpers, trial moderators) need no code; the four role lists, seven staff
calls and three fallback rules collapse into one service with one test suite.

**Harder**: one more indirection when reading a handler (the gate is in `Caps` or `Need`, not in the
body); capability IDs are stored, so renaming one needs a migration of its override records (a test
pins each module's IDs, as `Permissions` constants are pinned).

**Amendments** (ADRs are not rewritten; each gets an Amendments line pointing
here): ADR 0003 §1 (`Capable`, `Scoped`, `Command.Caps`); ADR 0004 `generic-staff` (staff roles move
to `access`; per-feature exempt roles replaced by scopes) and `d2a-settings-api` (`AdminOnly` →
`Protected` under `settings.protected`); ADR 0006 §2 (`Router.Need`) and §7 (the rule is
`dashboard.use`; the session's member); ADR 0013 P1 (kept as `Required`), P2 (derived, §6), §4 (its
table becomes §11's defaults; the member-cache read goes), §17 (`mod.cases.void`); ADR 0011 §9 and
ADR 0015 §2, §10, §11 (scopes and capabilities); ADR 0016's manager rule. Each
lands with the slice that changes its code.

**Docs**: a new `docs/access.md` (the model, the catalog generated into a table by a test that
fails when it drifts, the Discord note); `architecture.md` (an Access section beside Permissions);
`dashboard.md` (Sessions and access, the Access page); `configuration.md` (`STAFF_ROLE_IDS`'s new
key, `ANTISPAM_EXEMPT_ROLE_IDS` gone); `commands.md` (who sees what); each module's doc (its
capabilities and scopes instead of its role keys).

**In flight**: levels L3 (rewards, "staff with Manage Roles") and L4 (`/xp`) land with today's
checks; slice 2 converts them with the rest.

### Slices

The light process applies: **one implementer per slice**, each after the previous is merged. No slice
keeps two staff rules or a compatibility shim.

**Slice 1, `access-core`** (the service, and the staff rule onto it): the `core` types, `Capable`,
`Scoped` and `Command.Caps`; `internal/access` (service, snapshot, `Check`/`Can`/`In`, the `access`
settings group and its `Validate`, stale overrides, health row, mod-log post); the host joining
declarations and gating command paths; `webapi.Router.Need`, `Endpoint.Cap`, `missing_capability`;
the dashboard gate on `dashboard.use`, migration `00032`, `/api/me` `caps` and `Section.cap`; the
settings API's generated capabilities and `Opts.Protected`; `kei-kun access check`; `STAFF_ROLE_IDS`
seeding `access.staff_roles`. `shared.staff_roles`, `Shared.IsStaff` and `Router.Admin` are deleted
here, so every caller of today's staff and Admin rules moves to its final form in this slice: the
capabilities and scopes of §11 for `mod`, `status`, `github` (dismiss, both scopes), `antispam`
(`antispam.exempt`, `antispam.hits`), `modlog`, the dashboard and the settings API.
*Done*: `Check`'s five steps and `In` table-tested (owner, Administrator, locked, hand, required
missing, deleted role, stale override, invalid document); `Validate`'s refusals; the snapshot
benchmark under 200 ns with 0 allocations; the host's gate tests (refusal texts, an undeclared cap
failing `Register`, a cache miss never let through); a dashboard test per route kind (a
state-changing route without a cap fails `New`); the session member columns through a grant change
and a recheck; each converted module's tests pin its IDs, defaults and `Caps` paths; ADR amendments
for 0003, 0004, 0006, 0011, 0013; `docs/access.md`, `architecture.md`, `dashboard.md`,
`configuration.md`, `commands.md`, the converted modules' docs.

**Slice 2, `access-lists`** (the per-module role lists): `tags.manage` (`manager_roles`, `mayManage`
gone), `levels.xp`, `levels.rewards` and `levels.no_xp` (`exempt_roles` gone; L3 and L4 merged by
then), `github.hint_exempt` replacing `hint_exempt_roles`, `antispam.exempt_roles` gone;
`ANTISPAM_EXEMPT_ROLE_IDS`, `settings.ExemptRoles` and `core.HasAnyRole` removed; the read-only scope
line on settings pages (API side: `FieldInfo` for a scope reference); `default_member_permissions`
derived (§6) with slice 23's test kept; `core.CanPostIn` replacing the three `canShow`/`canSend`
copies; ADR 0013 §4's member-cache read removed. *Done*: the before/after of §13 holds for tags and
levels; a test greps feature packages for `discord.Permission` and `RoleIDs` outside the documented
exceptions (§2) and for role-list settings fields; ADR amendments for 0015 and 0016; `tags.md`,
`levels.md`, `antispam.md`, `github.md`.

**Slice 3, `access-web`**: the Access page (groups, capabilities, scopes, check a member, the
dangerous confirmation, reset to default, stale overrides), `GET`/`PATCH /api/access` and `GET
/api/access/check/{user}`, nav, routes and buttons gated by `caps`, the settings pages' scope line
linking to it, `admin_only` handling replaced by `missing_capability`. *Done*: Vitest (nav hidden
per cap, read-only page for a viewer without `access.manage`, a scope editable by its editor only,
the dangerous dialog, the Discord note); per-part authorisation tests on `PATCH`; screenshots;
`dashboard.md`.

### Risks

- **Hand grants widen the member actions** to anyone with the permission (§14 Q2). Mitigated by
  `Required` and the hierarchy check, which are what Discord itself enforces by hand, and by cases
  recording every use.
- **A misconfigured group locks staff out of a page**: the owner and Administrators can't be locked
  out and fix it; the member check on the Access page shows why.
- **Scopes edited by settings holders** can exempt their own group from anti-spam, as staff can today
  with `exempt_roles`; the change is audited and posted.
- **Stored capability IDs**: renaming one orphans its override (shown stale, not lost silently); the
  per-module ID pin catches an accidental rename.
