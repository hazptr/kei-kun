# 0018. Access control: capabilities and role groups

- Status: Accepted (2026-12-13)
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
| `mod/mod.go` `historyPage` | who may turn a `/history` page (button `/mod/history/{user}/{page}`) | `m.staff` again on each press |
| `status/status.go` | who gets `/status` | `IsStaff` |
| `github/references.go` | who skips the per-member reference limit | `IsStaff` |
| `github/hintreply.go` | who never triggers a hint | `IsStaff` or a role in `github.hint_exempt_roles` |
| `github/dismiss.go` | who may dismiss someone else's hint (button `/github/dismiss/{author}/{thread}`) | `IsStaff` |
| `antispam/antispam.go` | who every rule skips | `IsStaff` or a role in `antispam.exempt_roles` |
| `levels/award.go` | who earns no XP | a role in `levels.exempt_roles` (staff earn) |
| `tags/cores.go` | who manages tags, by command, by the create and edit modals (`modalCreate` `/tags/create`, `modalEdit` `/tags/edit/{id}/{since}`) and on the dashboard | `IsStaff`, else a role in `tags.manager_roles`, else Manage Messages while that list is empty; the autocomplete of `/tags edit`, `delete`, `alias` offers names to anyone |
| `dashboard/access.go` | who may sign in; who is "Admin" | `IsStaff` by REST; `Admin` = owner or Administrator |
| `webapi` `Router.Admin()` | Admin-only routes (binding log, void) | `Viewer.Admin` |
| `settingsapi` (`Opts.AdminOnly`) | who edits `shared.*`, `extrepos.repositories`, `modlog`'s retention, ignored channels and attachment settings | `Viewer.Admin` |
| `dashboard/own.go` `status` | who sees the listen address and web directory | `Viewer.Admin` |
| `settingsapi/render.go` `channelView` | which channels a viewer sees in pickers and values | `Viewer.Admin` sees every channel; other staff by View Channel from cached roles |
| `webapi` read routes | who may `GET` a section's data | any signed-in staff member: no route names a requirement, and nothing fails when one is missing |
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
- **ADR 0017's split**: `extrepos` becomes `extindex` (shared service, module and settings group
  `extensions`), `extannounce` and `extlookup`. The table above describes `main`; the decision uses
  the new names.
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
	// Sensitive: a read of other members' content or records (messages,
	// honeypot hits, cases). Never @everyone, like Dangerous, but no
	// confirmation dialog.
	Sensitive bool
}

// Public marks a command path or component pattern open to every member,
// on purpose. It is no capability: Check never sees it.
const Public CapID = "public"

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
// capabilities. The list is static: it doesn't read settings or state, so
// settings.Unavailable can return it while the module is down.
type Capable interface{ Capabilities() []Capability }

// Scoped is a module that declares scopes, statically as Capable.
type Scoped interface{ Scopes() []Scope }
```

**Closed by default.** Every gate point names its requirement: a capability, or an explicit public
marker. Nothing is open because a map lacks a key.

| Gate point | Declared in | Public marker | Who fails |
|---|---|---|---|
| a full command path (`/tags/create`) | `Command.Caps` | `core.Public` | `Register` |
| a component or modal pattern (`/edit/{id}/{since}`) | `Interactive.ComponentCaps` | `core.Public` | `Register` |
| a dashboard route, reads included | `Router.Need`, `Endpoint.Cap` | `webapi.Public`; `webapi.SessionOnly` for a session without a capability | `dashboard.New` |

**Commands declare their gates too.** `core.Command` gains

```go
	// Caps gates every full command path ("/tags/create") on a
	// capability, or marks it core.Public; the host checks it before the
	// handler runs. Register fails for a path with no entry.
	Caps map[string]CapID
```

**The gate is middleware, not a registration-time wrapper.** The host installs one gate with
`r.Use` on each command group it builds (`host/register.go`, beside today's `guard`) and on each
module's `/<name>` component route (below). At dispatch the middleware takes the interaction's
command path (slash commands, user and message commands, and autocomplete alike) or custom ID,
matches it against the declared map (`Caps`, `ComponentCaps`) and **refuses anything that matches
no entry**: what reaches a handler is decided by the map at dispatch, not by which handlers
registration happened to see. For a match it builds the caller's `core.Member`
(`core.MemberFromCache` on the interaction's member, as `mod.staff` does today), asks the service,
and answers a refusal itself, ephemerally, through one core message: `Not allowed.`, or `Missing:
Ban Members.` when only `Required` failed. The handler runs only for a member who holds the
capability. A cache miss is the error the host already answers ("a member the rule can't be
applied to is never let through").

The host's `recorder` serves only `Register`'s completeness check. `Register` fails for a path
without a `Caps` entry, a `Caps` key that isn't one of the command's paths, or a capability nobody
declared. It refuses `Mount` and `With` on the router it hands a module: an opaque sub-router, or one
the recorder doesn't wrap, would hide patterns from that check (no module uses either today).
Because disgo matches by prefix, `Register` also fails when two keys of one map overlap as
prefixes (`/edit` and `/edit/{id}`) and carry different capabilities: the gate would then depend on
match order.

**Autocomplete on a gated path** goes through the same middleware and answers an empty choice list
to a member who lacks the capability (or whom the cache can't resolve), without calling the
handler: tag names under `/tags edit`, `delete` and `alias` are offered to tag managers only.
Autocomplete on a `core.Public` path (`/tags info`, `/ext`, GitHub's search) is unchanged. **User
and message commands** are keyed in `Caps` by their path (`/<name>`) and gated the same way.

**Components and modals are gated like commands.** `core.Interactive` becomes

```go
type Interactive interface {
	Components(r handler.Router)
	// ComponentCaps gates every pattern Components registers (buttons,
	// select menus, modals), keyed by the pattern as registered, below
	// the module's "/<name>" mount ("/edit/{id}/{since}"), on a
	// capability or core.Public. Register fails for a pattern with no
	// entry, an entry matching no pattern, or an undeclared capability.
	ComponentCaps() map[string]CapID
}
```

The host already mounts the module's router under `/<name>` (`host/register.go`); the gate
middleware goes on that route with `r.Use`, matches each custom ID against `ComponentCaps` with the
same refusals as a command, and refuses a custom ID that matches no entry. The recorder records
each pattern `Components` registers, for `Register`'s completeness and prefix checks only. A
component press is an action like a command: an ephemeral message outlives the
role that opened it, so each press is checked again (as `historyPage` does by hand today). The
handlers on `main` and their gates:

| Module | Pattern (custom ID) | Kind | Gate |
|---|---|---|---|
| `tags` | `/create` (`/tags/create`), `modalCreate` | modal | `tags.manage` |
| `tags` | `/edit/{id}/{since}` (`/tags/edit/…`), `modalEdit` | modal | `tags.manage` |
| `mod` | `/history/{user}/{page}` (`/mod/history/…`), `historyPage` | button | `mod.cases.view` |
| `github` | `/dismiss/{author}/{thread}` (`/github/dismiss/…`), `dismiss` | button | `core.Public`; the handler calls `Can(m, github.dismiss)` unless the presser is the custom ID's author (the one data-conditional check, below) |

That is every `Components` on `main` (`grep -rn 'Components(r handler.Router)' internal`); a module
adding one adds its `ComponentCaps` entry or fails `Register`.

**Dashboard routes declare theirs.** `webapi.Router.Admin()` becomes

```go
// Need returns a router whose routes require cap; the dashboard
// answers a viewer without it 403 missing_capability (the label).
func (r *Router) Need(cap core.CapID) *Router
```

and `Endpoint.Admin` becomes `Endpoint.Cap`. Every route names one: `dashboard.New` fails for any
route, `GET` and `Raw` reads included, registered outside `Need`, and for an undeclared capability.
A route meant for every signed-in staff member says so with `r.Need(webapi.CapUse)`
(`dashboard.use`; the constant lives in `webapi` so features don't import the dashboard); a new
route can't ship ungated by omission.

**The dashboard's own routes** fall under the same rule: each sets `Endpoint.Cap` to a capability
or to one of two explicit markers, `webapi.SessionOnly` (a live session, checked as every session is,
§8, and no capability of its own) and `webapi.Public` (no session). No route is open because its
`Cap` is empty: `dashboard.New` fails for that too.

| Route | `Cap` |
|---|---|
| `GET /api/me`, `POST /api/logout` | `webapi.SessionOnly` |
| `GET /api/status` | `dashboard.health`; its deployment fields only with `dashboard.setup` |
| `GET /api/audit` | `dashboard.audit` |
| `GET /api/binding` | `dashboard.setup` |
| `GET /api/members` | `dashboard.use` |
| `GET /api/setup`, `GET /api/brand`, the sign-in routes under `/auth` | `webapi.Public` |
| `/api/access*` (§8) | as listed there |

**Misusing `Public` fails at start.** `core.Public` is for command paths and component patterns
only. `Need(core.Public)` fails `dashboard.New` (a public dashboard route says `webapi.Public`), a
`Section.cap` of `Public` (either marker) fails it too, and the host fails at start for a
`Scope.Editor` that is `Public` or names a capability nobody declared.

**Section caps are enforced on the server.** A section's view capability (`Section.cap`, §8) is
required on every route of the section, in the dashboard's middleware, before the route's own
`Need`: a viewer without `modlog.messages` gets `403 missing_capability` from every `/api/m/modlog/…`
route, not only a hidden nav entry. A route needing more than the section (Remove file under
`modlog.messages`'s section) requires both.

**What a module writes for access, all of it**: the `Capabilities()` and `Scopes()` lists, the
command `Caps` map, `ComponentCaps()` when it has components, `r.Need(...)` on every route, an `access.In(member, scope)` where a scope applies,
and an `access.Can(member, cap)` only where a check is conditional on data (the hint's author may
dismiss; anyone else needs `github.dismiss`). No settings key, no `Validate`, no help text, no UI.

The host logs each module's capabilities and scopes at start (as `permissions` today) and fails for
a duplicate ID, one not prefixed by its declarer's name, or more than **128 capabilities** in all
(the snapshot's capability bitset, §9), or when the built-in groups plus the custom-group limit
exceed **64** (the group bitset; 22 today, §3). Raising either limit is a change to the bitset width,
made deliberately, never a silent overflow. A module replaced by
`settings.Unavailable` keeps its declarations: `settings.Unavailable` carries the module's static
`Capabilities()`, `Scopes()`, `Caps` and `ComponentCaps` (as it carries `Permissions` today), so its
gates still refuse, its grants stay visible and editable, and its overrides aren't reported stale
while it is down.

Non-module declarers are passed by `main` in the same list: the dashboard (`dashboard.*`), the
settings API (`settings.*`, generated from the registry, §8) and the access service
(`access.manage`).

### 2. The check API: one service, from memory

`internal/access`, a shared service (ADR 0017 §1): it owns the `access` settings group, never
imports a feature, and features declare a consumer interface over its two calls. Dependencies run
one way: `access` imports `core` and `settings` only and knows no feature's capability; features,
the host and the dashboard see it through their consumer interfaces; only `cmd/kei-kun` imports
the package, to build it and hand it out. A **depguard rule** (`access-consumers` in
`.golangci.yml`, beside `features-independent`) denies `github.com/hazptr/kei-kun/internal/access$`
to every file under `internal/` outside `internal/access/`, and `internal/access` itself falls
under `features-independent` (it imports no feature).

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
  move into one `core.CanPostIn(ch, perms)`);
- `default_member_permissions`, derived from declarations (§6);
- the settings pickers' channel visibility (`settingsapi` `channelView`): an owner or Administrator
  sees every channel because Discord shows them every channel, not because the bot ranks them. It
  stops reading `Viewer.Admin` and reads the session member (§8): owner or Administrator in its
  permissions, else View Channel from its roles and the channel's overwrites.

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
- Limits: 20 custom groups (with the two built-in ones, 22 of the snapshot's 64 group bits, §1), 25 roles per group (the role pickers' limit today), names 1–50 characters,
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
  role) also needs that permission, whoever granted it. Fixed in code (§14 Q3, decided).
- **Dangerous** grants: a confirmation on the Access page. **Dangerous and sensitive** capabilities
  never reach `@everyone` (the role whose ID is the guild's), directly or through a group: the rule
  resolves group roles. For each dangerous or sensitive capability, the grant in force (its override,
  else its default) is expanded to roles (its `roles`, every role of its groups, Moderators' roles
  for Staff), and `@everyone` must not be among them. So adding `@everyone` to a custom Helpers
  group is refused while `mod.kick` is granted to Helpers, and granting `modlog.messages` to Helpers
  is refused while Helpers holds `@everyone`. The message names the capability and the group that
  carries it. The built-in groups carry dangerous and sensitive defaults whatever the grants say,
  so **`@everyone` in `staff_roles` or `moderator_roles` is a document rule** (§7): such a document
  is invalid and fails closed.
- **Locked** (`access.manage`): no override record may name it.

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

Two kinds of rule, kept apart because one depends only on the document and the other on the code
running:

- **Document rules: `Validate`**, local to the document, which holds every group reference: the
  shape and kinds, unique group IDs and names, every referenced group defined, at most one record
  per capability and per scope, the limits above, and no `@everyone` (the guild's ID) in
  `staff_roles` or `moderator_roles` (§4). A document that fails them is invalid.
- **Declaration rules**, which depend on what the running code declares: the capability or scope
  exists, the capability isn't locked, `hand` only where it has a `Permission`, no `@everyone` behind
  a dangerous or sensitive capability (§4). A new release can change a declaration under a stored
  record, so these are judged **per record**: a record that breaks one is **ignored on its own**
  (its capability or scope runs on its default), listed on the Access page with the reason, and
  counted in the `access` health row (Degraded: `1 stale grant`, `1 grant ignored: mod.kick names
  @everyone`). The document stays valid and every other record applies.
- **Saving** runs the declaration rules over the **whole resulting document**, not only the records
  the request names: a change to one record can break another (adding `@everyone` to Helpers breaks
  an untouched `mod.kick` grant to Helpers). It refuses the save (400, per record, the Access page
  shows it inline) when a record the request adds or changes breaks a rule, or when **any record
  that passed in the base revision fails in the result**. Records that already failed in the base
  and that the request doesn't touch are carried over as they are: **a stale or ignored record is
  never dropped automatically**, on a save or otherwise.
  Removing one is an explicit admin action on the Access page (*Remove*, `access.manage`), audited
  like any change. A module disabled for a release keeps its overrides for when it returns.
- **An invalid document** (hand-edited, or the CLI) follows ADR 0004 decision 2, failing closed:
  the service ignores the whole document and grants **the owner and Administrators only**: the
  defaults apply with every group role empty, so Staff is the owner and Administrators alone, and
  **hand grants are ignored too**, so holding Ban Members doesn't let anyone `/ban` while the
  document is broken. Scopes resolve through that Staff. The `access` health row is Down with the first problem, and the Access page
  (owner and Administrators) shows the document's errors and offers *Reset to default* per part.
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
- **Migration `00031_dashboard_session_member.sql`** (owner `dashboard`): `dashboard_sessions` gains
  `role_ids BIGINT[] NOT NULL DEFAULT '{}'`, `permissions BIGINT NOT NULL DEFAULT 0` and
  `owner BOOLEAN NOT NULL DEFAULT false`, written by each check. **The session carries the owner**:
  the owner may hold no Administrator role, so `permissions` alone would refuse them; the request's
  `core.Member` gets `GuildOwnerID` = the user when `owner` is set, and step 2 of `Check` passes them.
  The existing `admin` column (owner or Administrator) stays as the display fact behind
  `Viewer.Admin`; no check reads it. Each request computes the viewer's capabilities from that
  member and the current snapshot:
  a grant change applies at the next request (a revoked `dashboard.use` signs the user out then); a
  role change at the recheck, ≤ 5 min to read and ≤ 30 s to change, as today.
- **`Required` permissions on the dashboard** are checked on the same session member, so ADR 0013
  §4's separate member-cache read and its `503 member_unknown` go: one member per request, and the
  30 s change recheck bounds its age as it bounds staff revocation today.

**`/api/me`** gains `caps: string[]` (the viewer's capabilities, sorted). `Section` gains `cap` (its
view capability, declared explicitly, `dashboard.use` by name when every staff member may view it)
and `/api/me` lists only sections the viewer can view; `AdminOnly` goes. The SPA hides nav entries,
routes and buttons by `caps`; the server enforces the section's `cap` on every route of the section
and each route's own `Need` (§1). Per-item `actions` lists (ADR 0013 §4: what a case or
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
who may do what), `PATCH /api/access` (the changed records and the base revision), `GET
/api/access/check/{user}` (`dashboard.use`), `GET /api/access/history` (the `access` group's
revisions; `dashboard.use`, as the document is). These are the only routes that read or write the
`access` group.

**Authorising a PATCH** happens against the document **at the request's base revision**, not the
current one and not the merged result: the server loads that revision and diffs the request's
document against it. Records are diffed by ID (a group's `id`, a grant's `capability`, a scope
record's `scope`), ignoring order: a pure reorder is no difference, and a request with no difference
is a no-op (no revision, no audit). **Any difference outside `scopes` needs `access.manage`**:
`staff_roles`, `moderator_roles`, every record of `groups` and `grants`, any other key, and removing
a stale or ignored record. Within `scopes`, **every record added, changed or removed** (removals
included: taking Staff off `antispam.exempt` needs its editor as much as adding it) needs the
scope's `Editor`. A difference whose capability the viewer lacks fails the whole request (403,
naming it). Only then is the change applied, through `settings.Group` with the base
revision for optimistic concurrency (`via = 'dashboard'`): a document changed since is `409`, and
the page reloads, so a viewer is never authorised against one document and writes into another.

**The `access` group is excluded from the generic settings API.** `settingsapi` skips it when it
enumerates the registry: the index `GET /api/m/settings/groups` doesn't list it, `GET` and `PATCH`
on `/api/m/settings/groups/access` answer `404` (as for a group that doesn't exist), and no `settings.access` capability is generated, so holding a
settings capability can never edit grants. A test pins all three (index, `GET`, `PATCH` → 404, and
`access` absent from the generated capabilities).

**Settings history** belongs with what it records. A settings group's revisions (the Audit page's
Settings tab and each settings page's history) are part of reading settings: `settings.view`,
filtered to the generic groups. The `access` group's revisions are shown on the Access page under
`dashboard.use` (`GET /api/access/history`) and never on the Settings tab. `dashboard.audit` covers
the Dashboard tab (`dashboard_audit`) only.

**Settings pages** render no role list for access or scope: the role keys of §12 are gone, and a
module's settings page shows, where its scope used to be, one read-only line naming the assigned
groups and linking to the Access page ("Skipped: Staff, Bots · Access"). `antispam.alert_role` (whom
an alert pings) is not access and stays.

**Settings capabilities** are generated by the settings API from the registry, `access` excluded:
`settings.view` (read every generic group and its history), one `settings.<group>` per group (edit
its unprotected keys), and `settings.protected` for keys marked protected. `Opts.AdminOnly` is
renamed `Opts.Protected`, same keys as today; `FieldInfo.ReadOnly` comes from the viewer's
capabilities. Every settings route checks them on the server: the index and `GET` need
`settings.view`, a `PATCH` the group's capability and, for a protected key, `settings.protected`.

**Feature independence on the dashboard.** Dependencies run one way, from a feature to `core`,
shared services and the dashboard's own capabilities, never to another feature's:

- **The Overview's health rows** need a dashboard-owned capability, `dashboard.health`, not
  `status.view`: the dashboard reads the host's health (as today) and doesn't depend on the
  `status` module being registered. `status.view` gates `/status` only.
- **Honeypot attachment copies** are served by `antispam`'s own route, `GET
  /api/m/antispam/hits/{id}/files/{attachment}`, under `antispam.hits`, which serves an attachment
  only if it belongs to that hit. It reads the copy through a shared consumer interface
  (`core.AttachmentCopies`, implemented by `modlog`, handed to `antispam` by `main`), so a viewer
  with `antispam.hits` but not `modlog.messages` sees a hit's files, and `antispam` imports no
  feature. `GET /api/m/modlog/files/{attachment}` stays `modlog`'s, under `modlog.messages`.
- **A section links to another feature's page** only through the SPA's routes, shown by `caps`;
  no route checks another feature's capability.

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
- **Building the member for `In`**: Staff includes the owner and Administrators, which a role list
  alone can't tell, so every hot-path scope check takes a full `core.Member`. Levels (award) and
  GitHub (hints, reference limit) build it with `core.MemberFromCache(caches, guild, author,
  e.Message.Member)`, as `github/hintreply.go` and `references.go` do today: the event's member
  roles, the cached guild's owner, the cached roles' permissions. No REST, no DB. Levels gains the
  `core.MemberCache` consumer interface it doesn't have yet (it reads `e.Message.Member.RoleIDs`
  only today).
- **A cache miss fails closed, which for a scope means no exemption**: when `MemberFromCache`
  fails (guild or a role not cached), the step treats the member as in no scope: the message earns
  XP, hints and the reference limit apply. An exemption is a privilege and is never granted to a
  member the rule can't be applied to. This changes the hint step, which today sends no hint to an
  unresolvable author (`notStaff`); the miss is counted, not logged per message. **Anti-spam is
  the exception and keeps its rule**: an author it can't resolve is never acted on (`staff check
  of …` error, today's behaviour), because a wrong action there bans someone; the exemption it
  would fail to grant is moot when it doesn't act at all. **`mod.protected` is the other explicit
  exception**: the action is refused when the cache can't resolve its target, as today (the
  `staff check of …` error in `mod/members.go`), because there the scope protects the target and
  failing closed means not acting.
- **Memory**: ≤ 22 groups × 25 roles plus ~40 grants: under 64 KB with map overhead, swapped whole;
  a rebuild is microseconds.
- **No DB, no REST, no lock of ours** on any check. The dashboard's per-request computation is the
  same `Check` on the session's member.

### 10. Safety

- **No lockout**: the owner and Administrators pass every capability and are in Staff, in code, not in
  the document; an invalid document leaves them, and only them, in (§7).
- **`access.manage` is locked**: only the owner and Administrators, never granted, so it can't be
  removed from Administrators nor given away. Scope editing by a module's settings holders can only
  move groups in and out of scopes, never change what a group contains or grant anything.
- **No escalation through the bot**: `Required` keeps P1 (granting `mod.ban` doesn't let a member
  without Ban Members ban); the caller's hierarchy check stays (a granted moderator still can't act on
  someone at or above their highest role); `mod.protected` keeps staff out of reach of the mod
  commands, and a target the cache can't resolve is refused (§9's explicit exception); dangerous
  capabilities can't go to `@everyone`.
- **Every change audited** (§8), and posted to the mod log.
- **Fail closed**: an unknown capability is false; a member the cache can't resolve is never let
  through (as today); a Discord failure on the dashboard is `503`, as today.

### 11. The catalog

Default grants respect ADR 0013 §4 and ADR 0015 §11: their "all staff" is Staff, their "Admin" is the
owner and Administrators only, their "staff with X" is a `Required` X. *Hand* = members holding the
permission hold it.

| Capability | Covers | Default grant | Discord permission | Flags |
|---|---|---|---|---|
| `dashboard.use` | sign in; Overview, member search and pages, tags and leaderboard lists, reading the Access page and its history | Staff | | sensitive |
| `dashboard.health` | the Overview's health rows | Staff | | |
| `dashboard.audit` | Audit: Dashboard tab | Staff | | |
| `dashboard.setup` | Audit: Binding tab; deployment details on the Overview | Admins only | | |
| `status.view` | `/status` | Staff | | everyone OK |
| `mod.cases.view` | `/case`, `/history` and its page buttons; Cases, case page, Active, the member page's cases | Staff | | sensitive |
| `mod.cases.edit` | `/reason`; reason edit | Staff | | |
| `mod.cases.void` | void, un-void (ADR 0013 §17) | Admins only | | dangerous |
| `mod.warn` | `/warn`, `/note` | Moderators | | |
| `mod.timeout` | `/timeout`, `/untimeout`; Lift timeout | Moderators + hand | Moderate Members, required | |
| `mod.kick` | `/kick` | Moderators + hand | Kick Members, required | dangerous |
| `mod.ban` | `/ban`, `/softban`, `/unban`; scheduled unbans | Moderators + hand | Ban Members, required | dangerous |
| `modlog.messages` | Messages page, the member page's messages, attachment copies | Staff | | sensitive |
| `modlog.files.remove` | Remove file on an attachment copy (ADR 0013 §16) | Admins only | | dangerous |
| `antispam.hits` | Honeypot hits, their content and attachment copies (§8) | Staff | | sensitive |
| `tags.manage` | create, edit, rename, delete, alias, export; commands, modals, the name autocomplete under them, dashboard | Staff + hand | Manage Messages (grants, not required) | |
| `tags.import` | import tags (ADR 0016 `tags-io`) | Admins only | | dangerous |
| `levels.xp` | `/xp set`, `add`, `remove`; Adjust XP | Staff | | |
| `levels.rewards` | add and remove role rewards; resync | Staff | Manage Roles, required | |
| `levels.import` | the Amari import (ADR 0015 L10a, L10b) | Admins only | | dangerous |
| `github.dismiss` | dismiss a hint someone else got (its author always may) | Staff | | everyone OK |
| `settings.view` | read every generic settings page, its history and the Audit page's Settings tab (§8) | Staff | | |
| `settings.<group>` | edit that group's unprotected keys; one per generic group in the registry: `antispam`, `modlog`, `github`, `tags`, `levels`, `shared`, and after ADR 0017 `extensions` (`extindex`) and `extannounce` (`extlookup` has no group); never `access` | Staff | | |
| `settings.protected` | protected keys: `shared`'s log channels and language, `modlog`'s retention, ignored channels and attachment copies, `extensions.repositories` | Admins only | | dangerous |
| `access.manage` | Access page: groups, grants, removing stale or ignored records | Admins only | | locked |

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

**What changes in effect against today** (nothing is deployed; for the record):

- **Timeout, kick and ban** are open to anyone Discord lets do it by hand (today: staff with the
  permission), by hand grant (§14 Q2, decided).
- **Warn and note move to Moderators** (today: any staff member; the maintainer, 2026-12-13). Moderators
  starts empty and warn has no Discord permission to hand-grant it, so **until an admin fills
  Moderators only the owner and Administrators can warn or note**. `docs/setup.md` gains the step
  "fill the Moderators group on the Access page" next to the staff roles, and the Access page shows
  an empty Moderators group as a notice.
- **ADR 0013 P1's permission check moves from "the moment of the action" to the stored session
  member** on the dashboard: P1 reads the actor's permissions when the action runs; with §8 the
  dashboard reads them from the session, refreshed by the 30 s recheck before every change, so a
  permission removed in Discord can still pass for up to 30 s on the dashboard (≤ 5 min for a
  read). Commands are unchanged: the host reads the interaction's member, which Discord sends with
  the interaction, so a command still checks at the moment of the action. Accepted: the same 30 s
  already bounds staff revocation (ADR 0006 §7), and the action still fails at Discord when the bot's
  hierarchy or the target forbids it.
- **ADR 0013 §4's `503 member_unknown`** goes with the separate member-cache read (§8).
- **Hints on an unresolvable author** are sent (§9; today: not sent).
- Everything else is as today.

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
	"/tag": core.Public, "/tags/info": core.Public, "/tags/list": core.Public,
	"/tags/create": CapManage, "/tags/edit": CapManage, "/tags/delete": CapManage,
	"/tags/alias": CapManage, "/tags/export": CapManage,
},

func (*Module) ComponentCaps() map[string]core.CapID {
	return map[string]core.CapID{"/create": CapManage, "/edit/{id}/{since}": CapManage}
}

// in API():
all, w := r.Need(webapi.CapUse), r.Need(CapManage)
webapi.Get(all, PathTags, m.listTags)
webapi.Post(w, PathTags, m.createTag)
webapi.Patch(w, PathTag, m.editTag)
// …
```

(The root is `/tags`; `/tag` shows a tag. `/tags alias` adds an alias and `/tags delete` on an
alias's name removes it; there is no `unalias` subcommand.)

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

// award: mem, err := core.MemberFromCache(…); if err == nil && m.access.In(mem, ScopeNoXP) { return }
// /xp: Caps: {"/xp/set": CapXP, "/xp/add": CapXP, "/xp/remove": CapXP} (and Public for the rest)
// rewards: webapi.Post(r.Need(CapRewards), PathRewards, m.addReward)
```

The settings page loses its Exemptions role list and shows "No XP: none · Access"; ADR 0015's
"staff earn; `exempt_roles` opts a role out" becomes the scope's default.

### 14. Product questions (decided)

The maintainer decided them on 2026-12-13; each is now part of the decision above.

1. **Mod granularity: per Discord permission** (`mod.timeout`, `mod.kick`, `mod.ban`) plus
   `mod.warn` for warn and note. Not per command (eleven).
2. **Discord permissions grant the mirrored capabilities by default**: hand grants on for timeout,
   kick, ban and tags (whoever may ban by hand may `/ban`). Never on bot-only capabilities.
3. **`Required` permissions (P1) stay fixed**, as proposed: a grant never lets a member make the bot
   do what Discord wouldn't let them do by hand.
4. **Built-in groups: Staff and Moderators**, Moderators inside Staff, with warn/note, timeout, kick
   and ban granted to Moderators. Warn/note under Moderators (§11, what changes in effect).
5. **`access.manage` locked to the owner and Administrators**, as proposed.
6. **Who edits a scope: the module's settings capability**, as proposed (`access.manage` for
   `mod.protected`).
7. **Default grants: the table of §11**, as proposed, with **`modlog.messages` to all Staff** (ADR
   0013, the maintainer 2026-12-12), marked sensitive.

## Consequences

**Easier**: a new module's access is a declaration; "who may do X" has one answer, on one page, with
a member check; staff tiers (helpers, trial moderators) need no code; the four role lists, seven staff
calls and three fallback rules collapse into one service with one test suite.

**Harder**: one more indirection when reading a handler (the gate is in `Caps` or `Need`, not in the
body); capability IDs are stored, so renaming one needs a migration of its override records (a test
pins each module's IDs, as `Permissions` constants are pinned).

**Amendments** (ADRs are not rewritten; each gets an Amendments line pointing
here): ADR 0003 §1 (`Capable`, `Scoped`, `Command.Caps`, `Interactive.ComponentCaps`, closed by
default); ADR 0004 `generic-staff` (staff roles move to `access`; per-feature exempt roles replaced
by scopes) and `d2a-settings-api` (`AdminOnly` → `Protected` under `settings.protected`; the `access`
group excluded); ADR 0006 §2 (`Router.Need`, every route gated) and §7 (the rule is `dashboard.use`;
the session's member and owner); ADR 0013 P1 (kept as `Required`; on the dashboard checked on the
session member, §11), P2 (derived, §6), §4 (its table becomes §11's defaults; the member-cache read
and `503 member_unknown` go; warn/note to Moderators), §16 (honeypot copies served by `antispam`'s
route), §17 (`mod.cases.void`); ADR 0011 §9 (hint and reference scopes; a cache miss no longer
suppresses a hint) and ADR 0015 §2, §10, §11 (scopes and capabilities); ADR 0016's manager rule; ADR
0017 (its modules' settings capabilities and gates). Each lands with the slice that changes its
code.

**Docs**: a new `docs/access.md` (the model, the catalog generated into a table by a test that
fails when it drifts, the Discord note, invalid and ignored records); `architecture.md` (an Access
section beside Permissions; the `access-consumers` layer rule); `dashboard.md` (Sessions and access,
the Access page, section caps); `configuration.md` (`STAFF_ROLE_IDS`'s new key,
`ANTISPAM_EXEMPT_ROLE_IDS` gone); `setup.md` (fill Staff and Moderators on first run; until
Moderators is filled only the owner and Administrators can warn or note); `commands.md` (who sees
what); each module's doc (its capabilities and scopes instead of its role keys).

**In flight**: branches that add checks of their own while this lands, today levels L3 (rewards,
"staff with Manage Roles"), L4 (`/xp`) and ADR 0017's split (`extindex`, `extannounce`,
`extlookup`, replacing `extrepos`): **whichever merges second converts its own checks.** If
`access-core` merges first, the branch rebases and declares its capabilities, `Caps`,
`ComponentCaps` and `Need` before it can merge; closed by default makes that unavoidable, since an
ungated path or route fails `Register` or `dashboard.New` in its own tests. If the branch merges
first, `access-core` converts its checks in slice 1 with the rest. Either way `main` never holds an
ungated or doubly gated path.

### Slices

The light process applies: **one implementer per slice**, each after the previous is merged. The cut
keeps `main` secure after every merge: no slice leaves a gate open, keeps two staff rules for one
check, or adds a compatibility shim.

**Slice 1, `access-core`** (the service, the declarations, every gate, and every caller of today's
staff and Admin rules converted at once):

- `core`: `CapID`, `ScopeID`, `GroupID`, `Capability` (with `Sensitive`), `Grant`, `Scope`,
  `Public`, `Capable`, `Scoped`, `Command.Caps`, `Interactive.ComponentCaps`; `settings.Unavailable`
  carrying the static declarations.
- `internal/access`: service, snapshot, `Check`/`Can`/`In`, the `access` settings group, `Validate`
  (document rules), per-record declaration rules with ignored and stale records reported (never
  dropped automatically), the invalid-document fallback (owner and Administrators only, hand
  ignored), the 128-capability and 64-group limits, health row, mod-log post; the
  `access-consumers` depguard rule.
- **Gates, closed by default**: the host's gate middleware (`r.Use` on each command group and each
  `/<name>` component route) for command paths, user and message commands, autocomplete (empty when
  refused) and component and modal patterns, refusing what matches no entry; `Register` refusing
  `Mount` and `With` and overlapping prefix keys with different caps; `webapi.Router.Need`,
  `Endpoint.Cap` with `webapi.SessionOnly` and `webapi.Public`, `missing_capability`,
  `dashboard.New` failing for any ungated route, reads and the dashboard's own routes included;
  section caps enforced on every route of the section; the start-up failures for misused `Public`.
- Dashboard: the gate on `dashboard.use`, migration `00031` (`role_ids`, `permissions`, `owner`),
  `/api/me` `caps` and `Section.cap`, `dashboard.health` for the Overview, `channelView` on the
  session member, `antispam`'s honeypot file route.
- Settings API: generated capabilities, `Opts.Protected`, `access` excluded (404, no
  `settings.access`).
- `kei-kun access check`; `STAFF_ROLE_IDS` seeding `access.staff_roles`.
- **Every caller converted**: `shared.staff_roles`, `Shared.IsStaff`, `Router.Admin` and
  `Viewer.Admin` as a gate are deleted here, so every caller moves to its final form in this slice:
  `mod` (the eleven commands, `historyPage`, the target check as `mod.protected`; `m.staff` gone),
  `status`, `github` (dismiss, the staff part of both scopes), `antispam` (the staff part of
  `antispam.exempt`, `antispam.hits`), `modlog`, **`tags`** (`tags.manage` on its commands, modals,
  autocomplete and routes; `manager_roles`, `mayManage` and `msgNotManager` gone; *hand* reproduces
  today's Manage Messages fallback), **the levels code on `main` at the time** (whichever of L3/L4
  has merged: `levels.xp`, `levels.rewards`), the dashboard and the settings API. A scope's default
  (Staff) replaces the staff half of each exemption; the feature's own exempt-role list
  (`antispam.exempt_roles`, `levels.exempt_roles`, `github.hint_exempt_roles`) keeps working
  unchanged beside it until slice 2. It is the existing feature setting, not a second staff rule.

*Done*: `Check`'s five steps and `In` table-tested (owner without an Administrator role through the
session's `owner`, Administrator, locked, hand, required missing, deleted role, stale record,
ignored record, invalid document with hand ignored); `Validate`'s refusals (`@everyone` in
`staff_roles` or `moderator_roles` included) and the per-record rules;
the snapshot benchmark under 200 ns with 0 allocations; the host's gate tests (refusal texts, an
undeclared cap, an ungated command path and an ungated component pattern each failing `Register`, a
refused autocomplete answering empty, a component press refused for a member who lost the
capability, a custom ID or command path matching no entry refused at dispatch, `Mount`, `With` and
overlapping prefix keys with different caps failing `Register`, `Need(core.Public)`, a `Public`
`Section.cap` and a `Public` or undeclared `Scope.Editor` each failing at start, a cache miss never
let through, a `mod.protected` target cache miss refused); a registration test walking every route
of the real module set (command paths, user and message commands, component and modal patterns,
dashboard routes, the dashboard's own routes `/api/me`, `/api/status`, `/api/audit`,
`/api/binding`, `/api/members`, logout, setup, brand, sign-in, and `/api/access*` from slice 3) and
asserting each has a gate or an explicit marker; a dashboard test per route kind (an ungated `GET`
and an ungated `POST` both failing `New`; a
section route refused without the section's cap); the session columns through a grant change and a
recheck; the `access` group's 404s and its absence from the generated capabilities; each converted
module's tests pin its IDs, defaults, `Caps` and `ComponentCaps`; ADR amendments for 0003, 0004,
0006, 0011, 0013, 0016; `docs/access.md`, `architecture.md`, `dashboard.md`, `configuration.md`,
`setup.md`, `commands.md`, the converted modules' docs.

**Slice 2, `access-lists`** (the per-module role lists become scopes, and Discord's picker is
derived): `levels.no_xp` replacing `levels.exempt_roles`, `github.hint_exempt` replacing
`hint_exempt_roles`, `antispam.exempt` replacing `antispam.exempt_roles`; `ANTISPAM_EXEMPT_ROLE_IDS`,
`settings.ExemptRoles` and `core.HasAnyRole` removed; the read-only scope line on settings pages (API
side: `FieldInfo` for a scope reference); `default_member_permissions` derived from declarations
(§6) with slice 23's test kept and its constants removed; `core.CanPostIn` replacing the three
`canShow`/`canSend` copies. *Done*: the before/after of §13 holds for tags and levels; a test greps
feature packages, component and modal handlers included, for `discord.Permission` and `RoleIDs`
outside the documented exceptions (§2) and for role-list settings fields; ADR amendments for 0015;
`levels.md`, `antispam.md`, `github.md`.

**Slice 2b, `access-everyone`**, after slice 2 and before slice 3 (Amendments):
`Capability.EveryoneOK`, set by `status.view` and `github.dismiss` only; `Check` and `In` treating
the role whose ID is the guild's as held by every member; §4's rule widened from dangerous and
sensitive to every capability without `EveryoneOK`, refused by `Validate`, ignored when stored
(`names @everyone`) and named in the report and the health row; scope records whose groups hold
`@everyone` refused and ignored the same way; `dashboard.use` marked sensitive. *Done*:
`status.view` granted to `@everyone` holding for a member with no roles; `levels.xp` and `mod.warn`
granted to `@everyone`, directly and through a custom group, refused by `Validate` and ignored when
stored; a scope naming a group with `@everyone` refused; `dashboard.use` never reaching it; the
snapshot benchmark still under 200 ns with 0 allocations; the `docs/access.md` catalog regenerated;
`access.md`.

**Slice 3, `access-web`**, next after slice 2b: the Access page (groups, capabilities, scopes, check
a member, the dangerous confirmation, reset to default, ignored and stale records with *Remove*, the
empty Moderators notice, also on the Overview, history), `GET`/`PATCH /api/access`, `GET
/api/access/check/{user}` and `GET /api/access/history`, nav, routes and buttons gated by `caps`,
the settings pages' scope line linking to it, `admin_only` handling replaced by
`missing_capability`; a *Check access* link in the member page header to `/access?check=<id>`; §8's
mod-log post on every access change (dashboard writes; CLI writes stay unposted). Until it lands,
the CLI (`kei-kun settings set access …`) is the interim path and `docs/access.md` and
`docs/setup.md` say the page is coming; nothing is open meanwhile, and the defaults of §11 apply.
*Done*: Vitest (nav hidden per cap, read-only page for a viewer without `access.manage`, a scope
editable by its editor only, the dangerous dialog, the Discord note, the member page link, the
Overview notice, a refused `@everyone` grant's message); the mod-log post per kind of change;
`setup.md` and `access.md` teaching the page first, the CLI as fallback; authorisation tests on
`PATCH` against the base revision (a removal needing its editor, a change to `staff_roles`,
`moderator_roles` or any non-`scopes` key needing `access.manage`, a pure reorder a no-op, a save
refused when a record that passed in the base fails in the result, a stale base revision answering
409); screenshots; `dashboard.md`.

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

## Amendments

- 2026-12-13, [ADR 0019](0019-dashboard-first.md) (dashboard first): **`access-web` comes next
  after `access-lists`**, preceded by the small slice 2b `access-everyone`, and gains a *Check
  access* link from the member page, the Overview's empty Moderators notice and §8's mod-log post on
  an access change (carried from `access-core`).
  **`@everyone` fails closed.** `Capability` gains `EveryoneOK`; at this ADR only `status.view` and
  `github.dismiss` set it. For those, `@everyone` in a grant means every member: `Check` treats the
  role whose ID is the guild's as held by every member (Discord omits it from members' roles, so
  today such a grant silently matches nobody). Any other grant whose subjects reach `@everyone`,
  directly or through a group, follows §4's rule: refused on save, ignored when stored and named in
  the report. Scope records whose groups hold it are refused the same way: exempting or protecting
  every member is a feature switched off, which its own setting does. `dashboard.use` becomes
  **sensitive** (it opens member search and every member's history). The catalog gains
  `tags.import` and `levels.import`, both dangerous, owner and Administrators (ADR 0016, ADR 0015
  Amendments); `tags.manage` no longer covers import.
- 2026-12-13, slice 2 (`access-lists`), where the code differs from the text above:
  - **The scope line** is not a `FieldInfo` kind: a spec places its scopes with `Spec.Scopes`
    (`settings.ScopeRef{Scope, Section}`, checked by `CheckSpec`: the module's own, once each, a
    valid section other than `mode`), and the settings API sends them as a section's `scopes`
    (`ScopeLine`: `scope`, `label`, `groups`, `isDefault`). Fields, codecs and the CLI are
    unchanged. The React app shows the line, read-only, with the groups as chips.
  - **§6** is computed in `cmdsync` from `host.CommandCap` (the capability gating a command's root
    path) and the access catalog; slice 23 had no constants to remove, so the pin is a new
    registration test over the real module set.
  - **The host's recorder** also wraps user, message and entry-point commands and the routers
    `Route` and `Group` return, and `Register` refuses a command or autocomplete route that no
    `Caps` key covers and a `core.Scoped` scope missing from the catalog.
  - **`levels.no_xp`** reads the member from the cache: a member it can't resolve earns XP, counted
    on the health row (a role exemption, unlike a channel's, fails open).
  - **The grep test** is `TestNoAccessReadsInFeatures` (`cmd/kei-kun`), an AST walk with its
    exceptions listed by declaration; an exception nothing matches fails it too.
- 2026-12-21, `emoji-steal` ([ADR 0022](0022-emoji.md) §9): **§6 covers commands with
  subcommands.** `cmdsync` walks every path of a slash command (its root, or each subcommand, in
  groups too) and sets `default_member_permissions` only when every path is gated by a `Required`
  capability and all share one `Permission`; a path ungated or Public, or two permissions, leaves
  it unset. `/emoji` (both subcommands `emoji.add`) is hidden from members without Create
  Expressions; `/tags` and `/issue`, with public subcommands, stay visible.
- 2026-12-22, slice 2b (`access-everyone`), where the code differs from the text above:
  - **"Refused by `Validate`"** is a declaration rule, not a document rule: `Validate` doesn't see
    the declarations (§7 keeps the two apart, so a release changing a flag can't make a stored
    document invalid and fail it closed). A grant reaching `@everyone` for a capability without
    `EveryoneOK`, or a scope record naming a group that holds it, is ignored when stored
    (`names @everyone`, in the report and the health row) and refused on a save by the Access
    page's `PATCH` (slice 3). A CLI write stores it, and the service ignores it.
  - **`@everyone`'s entry**: the snapshot keeps the role whose ID is the guild's apart and adds
    its capabilities and groups to every member's in `Check` and `In` (no extra map read); a
    custom group may still hold `@everyone`, and every member is then in it, which only an
    everyone-OK grant can use. `NewCatalog` refuses `EveryoneOK` together with `Dangerous`,
    `Sensitive` or `Locked`.
  - The catalog on `main` at this slice (with `autoresp.manage`, `emoji.add`, `emoji.manage` and
    the `settings.*` of every group) marks only `status.view` and `github.dismiss` everyone OK.
    The benchmark with a grant to `@everyone`: `Can` 70 ns, `In` 63 ns, 0 allocations.
- 2026-12-22, slice 3 (`access-web`), where the code differs from the text above:
  - **The API is `internal/access/accessapi`**, mounted by the dashboard as own routes
    (`Deps.AccessPage`), all four under `dashboard.use`; the `PATCH` authorises each difference
    itself. The pure half (`Diff`, `Need`, `Refused`, `Resolve`, `Explain`'s why) is
    `internal/access/edit.go`.
  - **The `PATCH` body names records, not the whole document**: `staffRoles`, `moderatorRoles`,
    `groups`/`removeGroups`, `grants`/`resetGrants`, `scopes`/`resetScopes` (set by ID or removed)
    and `resetKeys`, applied to the base revision, then diffed as §8 says. `resetKeys` (the way out
    of an invalid document, which takes nothing else) needs `access.manage`; so does any change
    to a record the base doesn't apply, a scope record included. A refusal by the declaration rules is
    `422 access_refused` (the settings API's validation status), not 400, one field per record.
  - **Roles**: a role a change adds must be in the bot's cache (`503 discord_unavailable` while the
    server's roles aren't cached); a deleted role a record already names stays, shown as deleted.
  - **Live reload**: a save goes through `settings.Group.Set`, which installs the value the access
    service reads, and the service rebuilds its snapshot on the next check: a dashboard change
    applies at once, no restart. A CLI write (another process) reaches the running bot at a
    restart, or when a later dashboard save gets as far as writing: `Set` answers the conflict by
    installing the stored row, so the bot runs on the CLI's revision from then on (the page
    answers `409` and reloads). A document invalid at start keeps the fallback until a restart
    (the page shows the banner).
  - **The owner and Administrators** are in Staff and, since slice 2b, in any group holding
    `@everyone` (every member is); §3's "in no other group" holds for groups of roles only.
    `Explain` and the Access page's member check report them so.
  - **Authorising a `PATCH`** judges the session's member (roles, permissions, owner) against the
    document at the base revision, not the capabilities the session was checked with: a revocation
    saved since counts. Any change to a record the base doesn't apply (stale or ignored), not only
    its removal, needs `access.manage`; the page shows such a scope record read-only to its
    editor.
  - **The picker note** comes from `cmdsync.PickerCaps`: the capabilities gating a command
    registered with `default_member_permissions`.
  - The catalog on `main` at this slice also holds `autoresp.import`. The page is per-row: each
    group, grant and scope saves on its own, and widening a dangerous grant asks to confirm.
- 2026-12-22, [ADR 0025](0025-moderation-tools.md): the catalog gains `mod.purge` (Manage Messages),
  `mod.channels` and `mod.lockdown` (both Manage Channels), each `Required`, for Moderators and by
  hand, purge and lockdown dangerous; `mod.ban` also covers `/tempban`. New scope `mod.lock_exempt`,
  Staff by default, edited with `access.manage`.
  - **`Service.Roles(scope) []snowflake.ID`**: the roles of the scope's groups, Moderators' roles
    included for Staff. A channel lock writes role overwrites, so it needs roles, not a member.
  - **§2's exceptions** gain the actor's permission in the channel acted on, for purge, slowmode and
    lock: one of Discord's own gates, checked besides the capability. A lockdown acts server-wide and
    has none.
  - **§8, timed out**: the access check also stores the member's timeout end in `dashboard_sessions`.
    While it lies ahead, every state-changing request is `403` `timed_out`; reading goes on.
- 2026-12-22, [ADR 0026](0026-filing-issues-from-discord.md): **the catalog gains** `github.connect`
  (dangerous; owner and Administrators), `github.filing` (sensitive; Staff) and the generated
  `settings.filing`, and the scopes `github.filing_trusted` (Staff) and `github.filing_only` (none),
  both with the editor `settings.filing`. The repositories issues can be filed to are chosen under
  `github.connect`, not a setting.
- 2026-12-22, [ADR 0029](0029-live-dashboard.md) (live dashboard): **a save on the Access page sends the revision its record
  was opened on** (§8), not the newest one loaded. While other people's changes leave that record alone
  the base follows them; once they touch it the page shows the conflict before saving. The `409` stays.
- 2026-12-23, [ADR 0025](0025-moderation-tools.md) §10: **a dashboard action about a person checks the
  viewer again** (§8), as Discord has them at that moment: the capability, its Discord permission and a
  timeout. Every other change goes by the session, at most 30 s old.
- 2026-12-23, [ADR 0027](0027-fixed-replies.md): the scope `github.fixed_no_ping` (*No fixed reply pings*), Staff by
  default, edited with `settings.github`: members a fixed reply never pings.
- 2026-12-24, [ADR 0013](0013-dashboard-history-and-actions.md) amendment `attachments`: the capability
  `modlog.files.remove` (dangerous; owner and Administrators). **No honeypot route for copies** (§8), so no
  `core.AttachmentCopies`: the message of a hit is deleted, so its files are on the Messages page.
- 2026-12-24, [ADR 0032](0032-feature-pages.md) §5 and §6: **a scope record takes `roles` as well as `groups`** (§5), with a
  grant's limits and never `@everyone`. **A scope is edited on its feature's settings page** (§8), by the same editor;
  the Access page shows it read-only.
