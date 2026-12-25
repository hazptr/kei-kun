# 0018. Access control: capabilities and role groups

- Status: Accepted
- Date: 2026-12-13
- Deciders: the maintainer

## Context

Every module needs to know who may use it and whom it leaves alone. Left to the modules, each has its own role list and
fallback rule, and nobody can look up who may ban. "Staff" alone is too coarse: helpers who read cases could also warn.

The maintainer asked for one system that modules hook into, configured in one place.

- Some checks run on every message (100,000 a day, some 20 a second at peak): no database or REST call for them.
- The dashboard works with the gateway down ([ADR 0006](0006-dashboard-web-foundation.md) §7).
- A Discord permission doesn't make anyone staff ([ADR 0004](0004-settings-in-database.md)).

## Options

- **Where access lives**: a check in each module is the duplication itself, and Discord has no permission for "may read
  cases". Chosen: one service; modules declare.
- **Where it is stored**: tables need queries and an audit trail for a few kilobytes. Chosen: a settings group.
- **Whether a Discord permission grants a capability**: never, and a server with no groups filled has no moderators; always,
  and Manage Messages could open the dashboard. Chosen: a switch per grant, only for what mirrors a Discord action.
- **How fine the member actions are**: per command, `ban` without `unban` controls nothing; as one, there are no trial
  moderators. Chosen: one per Discord permission.
- **Where exemptions live**: in each module's settings a deleted group leaves dangling references. Chosen: declared scopes in
  the same document.
- **What a dashboard session holds**: with capabilities, a grant change waits for the recheck; with the gateway's cache, the
  dashboard stops when the gateway does. Chosen: the member, capabilities computed per request.

## Decision

### 1. Modules declare, the host and the dashboard check

A module lists its **capabilities** (what some members may do) and its **scopes** (whom a feature treats differently):
`core.Capable` and `core.Scoped`. The lists are static, so a module that is off or down keeps its declarations and its stored
grants stay valid and editable.

**Closed by default.** Every way in names a capability or says that it is public:

| Way in | Named in | Open to all | Fails at start |
|---|---|---|---|
| a command path, its autocomplete included | `Command.Caps` | `core.Public` | `host.Register` |
| a button, menu or modal | `ComponentCaps` | `core.Public` | `host.Register` |
| a dashboard route | `Router.Need`, `Endpoint.Cap` | `webapi.Public`, `webapi.SessionOnly` | `dashboard.New` |

- **The gate is middleware** and decides at dispatch by the declared map: what matches no entry is refused, whatever handlers
  exist. A refusal is ephemeral (`Not allowed.`, or `Missing: <permission>.`); a refused autocomplete gets no choices. A
  component is checked at every press, because a message outlives the role that opened it.
- `Register` refuses `Mount` and `With` on the router it hands out, as they would hide patterns from it, and two overlapping
  patterns with different capabilities, as the gate would depend on match order.
- A section's own capability is required on each of its routes too. The two markers of `webapi` are for the dashboard's own
  routes, never a section's.
- **A module calls the service itself** only where the answer depends on data. For example, the author of the question may
  dismiss a hint, anyone else needs `github.dismiss`.
- An ID starts with its declarer's name and is stored, so renaming one orphans its grants. At most 128 capabilities, 64
  groups and 64 scopes: the widths of the snapshot's bitsets (§9). More fails at start.

### 2. One check, from memory

`internal/access` answers `Check`, `Can`, `In` and, for a feature that acts on roles rather than on a member, `Roles`. It
knows no feature, and only `cmd/kei-kun` imports it; others take an interface. `Check`, in this order:

1. An undeclared capability: no, and logged once.
2. The owner or an Administrator: yes, locked ones included. In code, not in the document, so they can't be locked out.
3. A locked capability: no.
4. A role of the member in the grant, directly or through a group, or the grant by hand (§4): granted.
5. Granted, but without a required permission: no, naming the permission.

Features don't read roles or permissions themselves. The exceptions are Discord's own gates: what the bot needs, the role
hierarchy, a member's permissions in the channel acted on or posted in, Manage Messages for saving an auto response that
deletes, and which channels a viewer sees. Roles picked for
one tag, auto response or saved command are the other exception (§5). A test lists them all (`accessReadExceptions`).

### 3. Groups

- **Staff** holds its own roles, the Moderators' roles, the owner and Administrators. **Moderators** and custom groups hold
  their roles.
- The owner and Administrators are in no other group through their rank: a "Muted" group must not take in every
  Administrator.
- Groups hold roles only and don't nest. A group that a grant or scope names can't be deleted.
- At most 20 custom groups, and 25 roles in a group, the limit of a role picker. A custom group's ID is fixed.

### 4. Grants

- Defaults are in code and name built-in groups. The document stores **overrides**, each replacing a default whole. An
  override without subjects means the owner and Administrators only.
- **By hand**: holding the capability's Discord permission grants it, so whoever may ban in Discord may use `/ban` before any
  group is filled. Only for a capability that has such a permission; it never opens the dashboard or the cases.
- **Required**: the permission is needed besides the grant, whoever gave it. A grant never lets a member make the bot do
  what Discord wouldn't let them do by hand. Fixed in code.
- **Dangerous**: hard to undo, or widens what the bot does for its holder. The Access page asks before widening it.
  **Sensitive**: shows other members' content or records. **Locked**: no grant may name it, as `access.manage`.
- **`@everyone`** means every member, and only a capability marked `EveryoneOK` may reach it, directly or through
  a group. The mark excludes dangerous, sensitive and locked. Discord leaves `@everyone` out of a member's roles, so the
  service keeps it apart and adds it to everyone.

### 5. Scopes

- A scope takes groups and roles, with a grant's limits, and never `@everyone`: exempting everybody is the feature switched
  off, which its own setting does.
- Each scope names the capability that edits it, by default the module's settings capability. It is `access.manage` for
  moderation's scopes, which put people out of the moderators' reach, and for a module without a settings group.
- Anti-spam always skips the owner and Administrators, whatever its scope says: it can't act on them, and an alert about them
  is noise.
- Roles picked on a single tag, auto response or saved command stay with it: they aren't about the whole feature.

### 6. Discord's own command permissions

Discord's gate runs first, the bot's second, and both must pass. `cmdsync` derives `default_member_permissions`: a command is
hidden from members without a permission when every path of it needs a capability that requires that same permission. Any
other command stays visible, because Discord can't express a group and hiding a public subcommand would be wrong.

An admin who widens a command under Integrations gains nothing, the bot still refuses; one who narrows it wins for the
command but not for the dashboard. The Access page marks these capabilities. A grant change registers nothing.

### 7. Storage: the `access` settings group

Keys: `staff_roles`, `moderator_roles`, `groups`, `grants`, `scopes`. The settings layer brings revisions, conflicts, history
and the CLI. Two kinds of rule are kept apart:

- **Document rules** (`Validate`) need only the document: shapes, limits, unique IDs, defined groups, no `@everyone` in Staff
  or Moderators. A document that breaks one is ignored whole and fails closed: only the owner and Administrators hold
  anything, and grants by hand don't count either. The Access page then only resets keys.
- **Declaration rules** depend on the running code: the capability or scope exists, isn't locked, may be granted by hand, may
  reach `@everyone`. A release can change them under a stored record, so each record is judged alone: one that fails is
  ignored, its default applies and health names it. It is never dropped by itself, because a module may come back.

A save on the Access page is refused when a record it touches breaks a declaration rule, or when one that applied before no
longer would: adding `@everyone` to a group can break a grant nobody touched. The CLI stores such a record and the bot
ignores it. `kei-kun access check` answers "why can't they" without the dashboard. A CLI write reaches a running bot at its
restart, or when a save on the page meets it and answers `409`.

### 8. The dashboard

- **The session keeps the member**: roles, server-wide permissions, whether they own the server (an owner may hold no
  Administrator role) and the end of a timeout. Each request computes the capabilities from it, so a grant change applies at
  the next request and a role change at the recheck, at most 5 minutes later for a read and 30 seconds for a change.
- **An action about a person** reads the viewer from Discord again: 30 seconds are too long for someone whose role was just
  taken away and who bans ([ADR 0025](0025-moderation-tools.md) §10). A timed-out member can read but change nothing.
- **The Access page** is built from the declarations, so a new module needs no page. Every staff member may read it and check
  a member: who may do what is no secret among staff.
- **A change is judged against the revision it was made on**, record by record: `access.manage` for everything but a scope,
  the scope's editor for a scope, `access.manage` again for a record that isn't applied. Another revision is a `409`, so
  nobody is authorised against one document and writes into another. The viewer is judged by that document too, not by what
  the session held before it.
- **Scopes are edited on their feature's settings page**; the Access page shows them read-only.
- **The generic settings API never serves the `access` group**, so a settings capability can't edit grants. Its own are
  `settings.view`, one `settings.<group>` per group (the modules' modes have `dashboard.features`), and `settings.protected`
  for what staff mustn't change for themselves, such as where logs go.
- No route checks another feature's capability, so the Overview's health has `dashboard.health`.
- A change is in the group's history, the audit log and the mod log, where staff see it. A CLI write is only in the history.

### 9. The hot path

The document is resolved into a snapshot, swapped whole when it changes: bitsets per role, so a check is a few map reads
without a query or an allocation. Role and member changes in Discord need no rebuild, since permissions are read from the
member at the check.

**A member the cache can't resolve** is in no scope and holds nothing: an exemption is a privilege, never given to someone
the rule can't be applied to. So their message earns XP and the limits apply. Two cases turn it around, because there acting
is the harm: anti-spam doesn't act on an author it can't resolve, and a moderation action is refused for a target that may be
in `mod.protected`.

### 11. The catalog

The capabilities and scopes with their defaults are in [access.md](../access.md#catalog), generated from the code. How the
defaults are chosen:

- One capability per Discord permission for the moderation actions, the lines a server knows from its own role settings.
  `/warn` and `/note` share `mod.warn`: both open a case without touching Discord.
- Moderation actions go to Moderators and, where Discord has the permission, to whoever holds it. Reading and daily upkeep go
  to Staff. What replaces data in bulk, deletes a record for good or concerns the deployment goes to the owner and
  Administrators.
- `modlog.messages` covers every logged message; no route narrows it by channel.
- `dashboard.use` is sensitive: it opens member search and every member's page.

### 13. Defaults with a reason of their own

- **Tags**: `tags.manage` is Staff or, by hand, Manage Messages, which isn't required. Turning the grant by hand off limits
  it to the chosen groups and roles.
- **Levels**: `levels.rewards` requires Manage Roles, what a person needs to hand out roles. `levels.no_xp` is empty: staff
  earn like anyone. It closes the Exemptions section of Levels' settings.
- **Moderators starts empty**, and no Discord permission stands for a warning. Until an admin fills the group, only the owner
  and Administrators can warn or note, so the Access page and the Overview show a notice.

## Consequences

- A new module's access is a declaration, and "who may do this" has one answer on one page.
- Grants by hand open the moderation actions to everyone with the permission. The required permission, the role hierarchy and
  the cases bound that.
- Whoever edits a scope can exempt their own group, but never change what a group holds. The change is audited and posted.
