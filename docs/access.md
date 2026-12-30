# Access

Who may use what ([ADR 0018](adr/0018-access-control.md)). Every command, button, modal and
dashboard route names a **capability** (`mod.ban`, `tags.manage`) or is public; features that treat
some members differently name a **scope** (`antispam.exempt`). Who holds each capability and who is
in each scope is the `access` settings group, which names **groups** of roles. The access service
answers every check from memory.

## Who holds what

A member holds a capability when:

1. they are the server owner or have Administrator: every capability, locked ones included;
2. otherwise, never a **locked** one (`access.manage`);
3. one of their roles is in the grant in force (its roles, or one of its groups), or the grant is
   **hand** and the member's server-wide permissions hold the capability's permission;
4. and, for a **required** permission, the member holds it too, whoever granted the capability
   (Discord enforces the same for the action itself). Refused then: `Missing: Ban Members.`

The grant in force is the stored override for the capability, else its default (the catalog below).
A member is in a scope when one of their roles is among the scope's, or they are in one of its groups.

## Groups

| Group | Members |
|---|---|
| `staff` | `staff_roles`, the Moderators' roles, the owner and Administrators |
| `moderators` | `moderator_roles` |
| custom | its roles; an ID `[a-z0-9-]`, 1 to 32, fixed |

Moderators are staff. The owner and Administrators are in Staff, and otherwise only in a group
holding `@everyone` (every member is); a role-only group doesn't take them in. At most 20
custom groups and 25 roles per group. `@everyone` (the role whose ID is the server's) may not be
in `staff_roles` or `moderator_roles`. A custom group may hold it, and then every member is in
the group; but no grant or scope reaches it, directly or through a group, except a grant of a
capability marked **everyone OK** (`status.view`), where it means every member.
Discord leaves `@everyone` out of a member's roles; the access service counts it as held by
everyone.

On a fresh install only the owner and Administrators are staff. **Fill Staff and Moderators first**
([setup](setup.md#access)): until Moderators has roles, `/warn` and `/note` answer only the owner
and Administrators, and the member actions only those Discord lets act by hand.

## The `access` settings group

| Key | What |
|---|---|
| `staff_roles` | Staff's roles |
| `moderator_roles` | Moderators' roles |
| `groups` | custom groups: `id`, `name`, `roles` |
| `grants` | overrides of a capability's default, whole: `capability`, `groups`, `roles`, `hand`; no subjects is the owner and Administrators only |
| `scopes` | overrides of a scope's default, whole: `scope`, `groups`, `roles` (at most 25); neither is nobody |

It is edited on the dashboard's [Access page](#the-access-page); the Settings pages don't show it.
The CLI ([configuration](configuration.md#settings-cli)) is the fallback without the dashboard. What it
writes applies at once in a running bot; a page open on the older revision gets a `409` when it saves:

```sh
kei-kun settings set access staff_roles 1215000000000000001 moderator_roles 1215000000000000002
kei-kun settings set access grants 'mod.warn groups=staff'
```

- **An invalid document** (one that fails its rules) is ignored whole: only the owner and
  Administrators hold anything, hand grants included, and the `access` health row is Down with the
  first problem. The Access page lists the problems and resets a key (`access.manage`), or fix it
  with the CLI; the bot keeps the owner and Administrators only until a restart. Until then
  [anti-spam](antispam.md) is Down too: it couldn't tell who is exempt.
- **A record the running code can't apply** (its capability or scope is gone, the capability is
  locked, `hand` on one without a permission, a grant reaching `@everyone` for a capability not
  marked everyone OK, a scope record naming `@everyone` or a group that holds it) is skipped on its own: its capability or scope runs on its default, and the health row is Degraded,
  naming it. Nothing removes it automatically; the Access page lists it with *Remove*.

## The Access page

`/access` on the dashboard, for every staff member (`dashboard.use`), built from the catalog: a new
module's capabilities and scopes appear there without a page of their own.

- **Check a member**: pick a member (or *Check access* on a member page): their groups, every
  capability with yes or no and why (Owner, Administrator, the groups and roles, `@everyone`, the
  hand permission, or the permission missing), and every scope.
- **Groups**: Staff's and Moderators' roles, custom groups (create, rename, roles, delete; a group
  a grant or scope names can't be deleted). A new group's ID is made from its name. An empty Moderators group shows a notice here and on
  the Overview.
- **Permissions**, a closed row per feature, its settings' among them: the grant in force (groups and
  roles in one list, *Members with Ban Members* for hand), *Default* or *Not default* with *Reset*, marks for dangerous, locked, sensitive and everyone
  OK, *Also needs Ban Members* for a required permission, and *In Discord, visible with Ban Members* under a
  capability gating a command Discord's picker hides ([below](#discords-command-permissions)).
  Widening a dangerous grant asks to confirm. `@everyone` is offered only to an everyone-OK grant.
  Roles that hold a permission but can't open the dashboard are named under it, with *Allow dashboard*
  (grants them `dashboard.use`; `access.manage`).
- **Exceptions**, under the permissions of their feature: each scope and who is in it, read-only, linking to
  the feature's page, which [changes it](#scopes-on-settings-pages).
- **Not applied**: stale and ignored records, each with *Remove*.
- **History**: the group's revisions, who saved each and what changed.
- **Show setting IDs** shows the IDs of groups, capabilities and scopes; `/access#<ID>` leads to one (a
  group's is `group.<ID>`, a feature's its name).

Each row saves on its own. Groups, grants, *Remove* and any change to a record not applied need
`access.manage` (the owner and Administrators); a scope needs its editor, wherever it is changed, judged on what the member
holds now; the server checks every change against the revision it
was made on (a row someone else changed meanwhile keeps the edit and offers
[**Discard and reload**](dashboard.md#changed-elsewhere); other rows don't hold a save up) and refuses one that would leave a record the bot
can't apply, naming it. A saved change applies at once, without a restart, and is posted to the mod
log (`shared.log_mod`) with who made it; the audit log and the history keep it too.

## Checking a member

The Access page's *Check a member* shows it on the dashboard, and so does the [command line](cli.md):

```sh
docker compose exec kei-kun /kei-kun access check <user ID>
```

It prints the member's groups, every capability and every scope, from the document in force and a read of the member from Discord.
It needs the running bot. `access edit` changes the document as the page does.

Neither shows who may use a [saved command](commands.md#saved-commands): that is `mod.warn`, `mod.timeout` or `mod.kick`, by what
it does, or a role picked in the setting.

## Discord's command permissions

Discord's own gate (Server Settings → Integrations) runs before the bot's: a member Discord hides a
command from can't run it whatever they hold. Widening a command there doesn't grant anything; the
bot still checks the capability. So that members' `/` list doesn't show what they can't use, the bot sets each command's `default_member_permissions`
([ADR 0018](adr/0018-access-control.md) §6):

| The command | Who sees it |
|---|---|
| Every path needs one and the same required permission: the member and channel actions, `/emoji`, *Add emoji*, `/emoji-manage` | who has that permission |
| A path is public or granted to `@everyone`: `/tags`, `/issue` | everyone |
| No role is granted it | administrators |
| Any other: `/warn`, `/note`, `/reason`, `/case`, `/history`, `/xp`, `/status`, `/update` | who has the first permission below that every role granted it has and `@everyone` hasn't; everyone, when there is none |

The permissions, in order: Manage Messages, Moderate Members, Kick Members, Ban Members, Manage Channels, Manage Roles,
Manage Server. The role must have it by itself, server-wide; one with Administrator has them all. With a grant by hand, only
that capability's own permission counts. So when `/warn` shows for everyone, a role that may use it has none of these.

After a change of the access settings or of a role the commands are registered again within about 10 seconds, if the change makes a
difference; at most 40 times a day. Switching a feature off [removes its commands](commands.md#commands-that-are-off), and with
them what was set for them under Integrations. Each capability on the Access page names what its hidden commands are visible with.

## Scopes on settings pages

Each scope is a list on its feature's settings page, beside the settings it goes with, and is changed
there: groups and roles, picked from one list. `mod.protected` and `mod.lock_exempt` are under Moderation's
Exceptions, `antispam.exempt` under Anti-spam's, `levels.no_xp` under Levels', `github.hint_exempt` under
Issue hints, `github.reference_limit_exempt` under Issue links, `github.fixed_no_ping` under Fix notices,
`github.filing_only` and `github.filing_trusted` on the *Filing* tab, and `autoresp.exempt` alone on Auto
responses' *Settings* tab. A list that counts only with some choice of a setting shows with that choice.

- **Who may change one** is its editor, as the catalog names it: `settings.<feature>`, or `access.manage` for
  `mod.protected`, `mod.lock_exempt`, `antispam.exempt` and `autoresp.exempt`. Everyone else with `settings.view` reads it.
- **Saving** goes with the page's settings ([Settings pages](dashboard.md#settings-pages)). The list itself is a
  record of the `access` group: its history is the Access page's.
- `@everyone` is in no list, directly or through a group.
- No feature has a list of members of its own.

Two lists of roles are kept where they are used: a tag's *Allowed roles*, and the *Roles* of a
[saved command](commands.md#saved-commands), a second way to that one warning, timeout or kick beside `mod.warn`, `mod.timeout`
and `mod.kick`, for members without the Discord permission. Changing saved commands therefore takes `settings.mod`,
`settings.protected` and all three. [Saved reasons](commands.md#saved-reasons) give nobody an action, so `settings.mod` is enough.

## Catalog

Defaults: groups, `hand` (holding the permission grants it), or the owner and Administrators only
(`–`). Flags: **locked** (no grant may name it), **dangerous** (hard to undo), **sensitive** (reads
other members' content), **everyone OK** (may be granted to `@everyone`). Any other grant reaching
`@everyone` is refused, or ignored when stored. A scope's editor is the capability
that may change who is in it.

<!-- catalog:start (generated by TestAccessDocCatalog; GOLDEN_UPDATE=1 rewrites it) -->

| Capability | Module | Label | Default | Permission | Flags |
|---|---|---|---|---|---|
| `dashboard.use` | dashboard | Use the dashboard | staff | – | sensitive |
| `dashboard.health` | dashboard | View health | staff | – | – |
| `dashboard.audit` | dashboard | View dashboard audit | staff | – | – |
| `dashboard.features` | dashboard | Turn features on or off | – | – | dangerous |
| `dashboard.member_data` | dashboard | Delete member data | – | – | dangerous |
| `dashboard.setup` | dashboard | View setup | – | – | – |
| `shadowlog.view` | shadowlog | View the shadow log | staff | – | sensitive |
| `status.view` | status | View bot status | staff | – | everyone OK |
| `mod.cases.view` | mod | View cases | staff | – | sensitive |
| `mod.cases.edit` | mod | Edit case reasons | staff | – | – |
| `mod.warn` | mod | Warn and note | moderators | – | – |
| `mod.timeout` | mod | Time out members | moderators, hand | Moderate Members (required) | – |
| `mod.kick` | mod | Kick members | moderators, hand | Kick Members (required) | dangerous |
| `mod.ban` | mod | Ban members | moderators, hand | Ban Members (required) | dangerous |
| `mod.purge` | mod | Purge messages | moderators, hand | Manage Messages (required) | dangerous |
| `mod.channels` | mod | Manage channels | moderators, hand | Manage Channels (required) | – |
| `mod.lockdown` | mod | Lock down the server | moderators, hand | Manage Channels (required) | dangerous |
| `modlog.messages` | modlog | View logged messages | staff | – | sensitive |
| `modlog.files.remove` | modlog | Remove copied files | – | – | dangerous |
| `antispam.hits` | antispam | View honeypot hits | staff | – | sensitive |
| `tags.manage` | tags | Manage tags | staff, hand | Manage Messages | – |
| `tags.import` | tags | Import tags | – | – | dangerous |
| `autoresp.manage` | autoresp | Manage auto responses | staff, hand | Manage Messages | – |
| `autoresp.import` | autoresp | Import auto responses | – | – | dangerous |
| `sticky.manage` | sticky | Manage sticky messages | staff, hand | Manage Messages | – |
| `botmsg.send` | botmsg | Send bot messages | staff, hand | Manage Messages | – |
| `updates.manage` | updates | Manage status updates | staff, hand | Manage Messages | – |
| `levels.xp` | levels | Change XP | staff | – | – |
| `levels.rewards` | levels | Manage role rewards | staff | Manage Roles (required) | – |
| `levels.cards` | levels | Edit level cards | staff | – | – |
| `levels.import` | levels | Import from Amari | – | – | dangerous |
| `github.connect` | github | Connect GitHub account | – | – | dangerous |
| `github.filing` | github | Manage filed issues | staff | – | sensitive |
| `emoji.add` | emoji | Add emoji | staff, hand | Create Expressions (required) | – |
| `emoji.manage` | emoji | Manage emoji | staff, hand | Manage Expressions (required) | dangerous |
| `reports.handle` | reports | Handle reports | staff | – | – |
| `settings.view` | settings | View settings | staff | – | – |
| `settings.shared` | settings | Edit settings: General | staff | – | – |
| `settings.antispam` | settings | Edit settings: Anti-spam | staff | – | – |
| `settings.modlog` | settings | Edit settings: Logging | staff | – | – |
| `settings.extensions` | settings | Edit settings: Extension list | staff | – | – |
| `settings.extannounce` | settings | Edit settings: Extension announcements | staff | – | – |
| `settings.extlookup` | settings | Edit settings: Extension lookup | staff | – | – |
| `settings.github` | settings | Edit settings: GitHub | staff | – | – |
| `settings.filing` | settings | Edit settings: Issue filing | staff | – | – |
| `settings.tags` | settings | Edit settings: Tags | staff | – | – |
| `settings.welcome` | settings | Edit settings: Welcome | staff | – | – |
| `settings.levels` | settings | Edit settings: Levels | staff | – | – |
| `settings.mod` | settings | Edit settings: Moderation | staff | – | – |
| `settings.emoji` | settings | Edit settings: Emoji | staff | – | – |
| `settings.reports` | settings | Edit settings: Reports | staff | – | – |
| `settings.quotes` | settings | Edit settings: Quotes | staff | – | – |
| `settings.starboard` | settings | Edit settings: Starboard | staff | – | – |
| `settings.updates` | settings | Edit settings: Status updates | staff | – | – |
| `settings.protected` | settings | Edit protected settings | – | – | dangerous |
| `access.manage` | access | Manage access | owner and Administrators | – | locked, dangerous |

| Scope | Module | Label | Default | Editor |
|---|---|---|---|---|
| `mod.protected` | mod | No mod actions on | staff | `access.manage` |
| `mod.lock_exempt` | mod | Can write when locked | staff | `access.manage` |
| `antispam.exempt` | antispam | No anti-spam for | staff | `access.manage` |
| `autoresp.exempt` | autoresp | No auto responses for | – | `access.manage` |
| `levels.no_xp` | levels | No XP for | – | `settings.levels` |
| `github.hint_exempt` | github | No issue hints for | staff | `settings.github` |
| `github.reference_limit_exempt` | github | No issue link limit for | staff | `settings.github` |
| `github.fixed_no_ping` | github | No fix notice pings for | staff | `settings.github` |
| `github.filing_trusted` | github | No filing limits for | staff | `settings.filing` |
| `github.filing_only` | github | Can file | – | `settings.filing` |

<!-- catalog:end -->
