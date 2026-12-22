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
A member is in a scope when they are in one of the scope's groups.

## Groups

| Group | Members |
|---|---|
| `staff` | `staff_roles`, the Moderators' roles, the owner and Administrators |
| `moderators` | `moderator_roles` |
| custom | its roles; an ID `[a-z0-9-]`, 1 to 32, fixed |

Moderators are staff. The owner and Administrators are in Staff and in no other group. At most 20
custom groups and 25 roles per group. `@everyone` (the role whose ID is the server's) may not be
in `staff_roles` or `moderator_roles`. A custom group may hold it, and then every member is in
the group; but no grant or scope reaches it, directly or through a group, except a grant of a
capability marked **everyone OK** (`status.view`, `github.dismiss`), where it means every member.
Discord leaves `@everyone` out of a member's roles; the access service counts it as held by
everyone.

On a fresh install only the owner and Administrators are staff. **Fill Staff and Moderators first**
([setup](setup.md#access)): until Moderators has roles, `/warn` and `/note` answer only the owner
and Administrators, and the member actions only those Discord lets act by hand.

## The `access` settings group

| Key | What |
|---|---|
| `staff_roles` | Staff's roles (`STAFF_ROLE_IDS` seeds it) |
| `moderator_roles` | Moderators' roles |
| `groups` | custom groups: `id`, `name`, `roles` |
| `grants` | overrides of a capability's default, whole: `capability`, `groups`, `roles`, `hand`; no subjects is the owner and Administrators only |
| `scopes` | overrides of a scope's default: `scope`, `groups` |

It is edited on the dashboard's Access page, which is coming next
([ADR 0018](adr/0018-access-control.md) slice 3); the Settings pages don't show it. Until the page
lands, the interim path is the CLI ([configuration](configuration.md#settings-cli)), then a restart
of the bot:

```sh
kei-kun settings set access staff_roles 1215000000000000001 moderator_roles 1215000000000000002
kei-kun settings set access grants 'mod.warn groups=staff'
```

- **An invalid document** (one that fails its rules) is ignored whole: only the owner and
  Administrators hold anything, hand grants included, and the `access` health row is Down with the
  first problem. Fix it with the CLI and restart.
- **A record the running code can't apply** (its capability or scope is gone, the capability is
  locked, `hand` on one without a permission, a grant reaching `@everyone` for a capability not
  marked everyone OK, a scope record naming a group that holds `@everyone`) is skipped on its own: its capability or scope runs on its default, and the health row is Degraded,
  naming it. Nothing removes it automatically.

## Checking a member

```sh
docker compose exec kei-kun /kei-kun access check <user ID>
```

prints the member's roles, groups, every capability (`yes`, `no`, `no (missing Ban Members)`) and
every scope (`in`, `out`) from the stored document and a Discord read of the member, and the records
not applied. It reads `DISCORD_TOKEN` and `DATABASE_URL` and writes nothing.

## Discord's command permissions

Discord's own gate (Server Settings → Integrations) runs before the bot's: a member Discord hides a
command from can't run it whatever they hold. Widening a command there doesn't grant anything; the
bot still checks the capability. The bot sets a command's `default_member_permissions` to the
permission of the capability gating it when that permission is required, and for a command with
subcommands when every subcommand is gated by such a capability with the same permission (the six
member actions: Moderate Members, Kick Members, Ban Members; `/emoji` and *Add emoji*: Create
Expressions; `/emoji-manage`: Manage Expressions), so the picker hides them from members who couldn't run them by hand; other commands
stay visible to everyone. Registration doesn't change with the
grants.

## Scopes on settings pages

Each scope shows on its module's settings page as a read-only line naming the groups assigned to
it, where the module's own role list used to be: `antispam.exempt` under Anti-spam's Exemptions,
`levels.no_xp` under Levels' Exemptions, `github.reference_limit_exempt` under References and
`github.hint_exempt` under Hints. No feature has a role list of its own: a role a feature should
skip goes in a custom group assigned to the scope.

## Catalog

Defaults: groups, `hand` (holding the permission grants it), or the owner and Administrators only
(`–`). Flags: **locked** (no grant may name it), **dangerous** (hard to undo), **sensitive** (reads
other members' content), **everyone OK** (may be granted to `@everyone`). Any other grant reaching
`@everyone` is refused, or ignored when stored. A scope's editor is the capability
that may change its groups.

<!-- catalog:start (generated by TestAccessDocCatalog; GOLDEN_UPDATE=1 rewrites it) -->

| Capability | Module | Label | Default | Permission | Flags |
|---|---|---|---|---|---|
| `dashboard.use` | dashboard | Use the dashboard | staff | – | sensitive |
| `dashboard.health` | dashboard | View health | staff | – | – |
| `dashboard.audit` | dashboard | View dashboard audit | staff | – | – |
| `dashboard.setup` | dashboard | View setup | – | – | – |
| `status.view` | status | View bot status | staff | – | everyone OK |
| `mod.cases.view` | mod | View cases | staff | – | sensitive |
| `mod.cases.edit` | mod | Edit case reasons | staff | – | – |
| `mod.cases.void` | mod | Void cases | – | – | dangerous |
| `mod.warn` | mod | Warn and note | moderators | – | – |
| `mod.timeout` | mod | Time out members | moderators, hand | Moderate Members (required) | – |
| `mod.kick` | mod | Kick members | moderators, hand | Kick Members (required) | dangerous |
| `mod.ban` | mod | Ban members | moderators, hand | Ban Members (required) | dangerous |
| `modlog.messages` | modlog | View logged messages | staff | – | sensitive |
| `antispam.hits` | antispam | View honeypot hits | staff | – | sensitive |
| `tags.manage` | tags | Manage tags | staff, hand | Manage Messages | – |
| `tags.import` | tags | Import tags | – | – | dangerous |
| `autoresp.manage` | autoresp | Manage auto responses | staff, hand | Manage Messages | – |
| `autoresp.import` | autoresp | Import auto responses | – | – | dangerous |
| `levels.xp` | levels | Change XP | staff | – | – |
| `levels.rewards` | levels | Manage role rewards | staff | Manage Roles (required) | – |
| `levels.import` | levels | Import from Amari | – | – | dangerous |
| `github.dismiss` | github | Dismiss hints | staff | – | everyone OK |
| `emoji.add` | emoji | Add emoji | staff, hand | Create Expressions (required) | – |
| `emoji.manage` | emoji | Manage emoji | staff, hand | Manage Expressions (required) | dangerous |
| `settings.view` | settings | View settings | staff | – | – |
| `settings.shared` | settings | Edit Shared settings | staff | – | – |
| `settings.modules` | settings | Edit Modules settings | staff | – | – |
| `settings.antispam` | settings | Edit Anti-spam settings | staff | – | – |
| `settings.modlog` | settings | Edit Logging settings | staff | – | – |
| `settings.extensions` | settings | Edit Extensions settings | staff | – | – |
| `settings.extannounce` | settings | Edit Extension announcements settings | staff | – | – |
| `settings.github` | settings | Edit GitHub settings | staff | – | – |
| `settings.tags` | settings | Edit Tags settings | staff | – | – |
| `settings.levels` | settings | Edit Levels settings | staff | – | – |
| `settings.emoji` | settings | Edit Emoji settings | staff | – | – |
| `settings.protected` | settings | Edit protected settings | – | – | dangerous |
| `access.manage` | access | Manage access | owner and Administrators | – | locked, dangerous |

| Scope | Module | Label | Default | Editor |
|---|---|---|---|---|
| `mod.protected` | mod | Protected | staff | `access.manage` |
| `antispam.exempt` | antispam | Anti-spam exempt | staff | `settings.antispam` |
| `autoresp.exempt` | autoresp | No auto responses | – | `access.manage` |
| `levels.no_xp` | levels | No XP | – | `settings.levels` |
| `github.hint_exempt` | github | No support hints | staff | `settings.github` |
| `github.reference_limit_exempt` | github | No reference limit | staff | `settings.github` |

<!-- catalog:end -->
