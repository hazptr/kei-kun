# 0032. One page per feature

- Status: Accepted (2026-12-24)
- Date: 2026-12-23
- Deciders: the maintainer

## Context

The first real admin's first day:

- **Two switches for one thing.** He set features to On and nothing happened: a second switch inside kept them silent
  (`tags.shadow` on, `extannounce.enabled` off by default). They repeat the mode of [ADR 0020](0020-module-modes.md).
- **One feature in three places.** Levels: mode under Settings > Modules, options under Settings > Levels, rewards under
  Levels.
- **"How do I make it reply to staff?"** The settings page names the scope read-only; it changes on Access, under a label he
  didn't find, and takes groups but no role.
- **Settings that don't count look like the others.** *Announcement channel* is used only with one choice of *Level-up
  announcements*.

`levels.shadow` is replaced on its own, by `reward_roles` ("Give reward roles") beside `announce`: two settings, no combined
switch.

## Options

| | Options | Chosen |
|---|---|---|
| **A.** Where a feature lives | 1. as now, with more links between the pages. 2. one page per feature, tabs below its mode | 2 |
| **B.** Saving a mode | 1. pick, *Save*, *Restart* (now). 2. a pick saves at once; the page then says what a restart changes | 2: nothing to forget, and picking the running mode again undoes it |
| **C.** A server On but silent, at the upgrade | 1. stays On and starts posting. 2. becomes Shadow | 2 |
| **D.** Preparing a feature that is Off | 1. settings only. 2. also the pages that only edit its data | 2 |
| **E.** The list of features | 1. a page of its own in place of Modules. 2. the Overview's *Features* card, which lists them already | 2: one list. It shows the pending mode and *Restart* too |
| **F.** Finding a setting | 1. the menu alone. 2. one search over pages, settings, permissions and members | 2: it answers in the admin's own words, and replaces the member search |

The maintainer decided C and E, asked for F, and decided that turning features on is for Administrators only by default (§6).

## Decision

### 1. The page

`/m/<feature>` for each feature module, Off or not:

- **Header**: name; Off / Shadow / On (a badge for who may not change it); which part is in Shadow ("Issue hints: Shadow") on
  every tab; what it still needs on every tab but *Settings*, where the card says it. Each is a link to the setting.
- **What runs and what waits.** Until the restart the mode that runs stays filled and the picked one is outlined, with a restart
  icon. The menu and the Overview use the same mark ("Off", then the outlined "On"). Picking the running mode takes it back.
  **Restart required** names every pending change ("Levels: Off → On") with *Restart*, behind the confirmation it has now.
- **Shadow says what it is**: "Shadow: logged, not posted", linked to the Shadow log, under the header while the feature is in
  Shadow and in the card of a part that is.
- **Tabs.** *Settings* is second, after the page staff open daily, so it is on screen on a phone. The third is *Shadow log*
  ([ADR 0031](0031-shadow-log.md), this feature's entries) while the feature or a part of it is in Shadow, and as long as it
  is open. No tab bar for one tab; a row cut off on a phone fades out with an arrow. `/m/<feature>` opens the first tab the
  viewer has; *Settings* while the feature is Off. Single items (`/m/tags/5`, `/m/mod/cases/42`) stay pages of their own,
  without the header.

| Feature | Tabs | While Off |
|---|---|---|
| Moderation | Cases, Settings, Active, Channels | Settings |
| Logging | Messages, Settings | Settings |
| Anti-spam | Honeypot hits, Settings | Settings |
| Tags | Tags, Settings, Import | all |
| Auto responses | Rules, Settings, Import | all |
| Sticky messages | (Stickies) | all |
| Levels | Leaderboard, Settings, Rewards, Cards, Import | all |
| GitHub | Issues, Settings, Filing, Fixes | Settings, Filing (its settings alone) |
| Extension announcements | (Settings) | Settings |
| Extension lookup | (Settings) | Settings |
| Emoji | Emoji, Settings | Settings |

- *Rewards* holds the settings `reward_roles` and `reward_mode` over the list; a tab names the settings it holds.
- *Import* (Levels) says that an import runs, then when the last one ended and what it changed, also after leaving the page:
  `GET /import` answers both, the last one from a row the import writes. The import starts the check that marks members who
  left (`reconcile`, else hourly) itself; the box says while it runs. Then *Sync roles* is the box's button, or a link to
  *Rewards* while *Give reward roles* is off. The confirmation counts the rewards that differ.
- *Settings* has links to the feature's *Permissions* and *History*.

**Navigation**: the search (§10); Overview; every feature, marked *Off* or *Shadow*; *General* (tabs *Mod log and language* and
*Extension list*; *Settings* is only a feature's tab), Access, Shadow log, Audit. No sub-entries. Without `dashboard.health` the
Overview lists the features' names and modes. The `modules` group's unreadable values show there with *Reset*.

**The Overview's first line** counts the rows under it ("2 features need attention"), and the state *Degraded* reads *Needs
attention* everywhere. *All OK* only while nothing is in Shadow and no mode waits for a restart; else "In Shadow: Issue hints"
or the restart notice stands there.

**Touch screens** (`pointer: coarse`) get targets of at least 44 px, set once in the shared controls; with a mouse they stay
compact. A picker's list grows with them, and shows a shadow at the edge where it goes on.

### 2. Routes

Tab routes keep their paths; a tab at its section's index gets one (`/m/tags/list`). New: `/m/<feature>/settings`,
`/m/<feature>/shadowlog`, `/m/github/filing`. Old links redirect with their query (`?restore=`) and `#setting`:

| Old | New |
|---|---|
| `/m/settings/<group>` of a feature | `/m/<feature>/settings` |
| `/m/settings/filing`, `/m/github/setup` | `/m/github/filing` |
| `/modules`, `/m/settings/modules` | `/` |
| `/m/settings/shared#log_messages` (`#log_members`, `#log_member_updates`) | `/m/modlog/settings#…` |

### 3. Settings that depend on another

A setting that counts only with some choice of another shows only then, right under it, as soon as the choice is picked in the
form. `settings.Opts.When` names the other setting and its choices (or: any value); the API's `Field.when` carries it, for a
field of a record `Item.when`, and `ScopeRef` gets the same with the lists (§5). Registration checks that the other one is in
the same group (or record) and listed first, which rules out loops; it may be in another section. If the other one is hidden, so
is the setting. A section with nothing left goes with its heading.

| Shown with | Settings |
|---|---|
| `levels.announce` One channel | `announce_channel` |
| `github.hints` not Off | `hint_channels`, `hint_wait_*`, `hint_fixed_days`, *No issue hints for* (not `hint_ignore`: fix notices and `/ext` use it too) |
| `github.references` | `reference_scope`, *No issue link limit for* |
| `github.reference_scope` Selected channels | `reference_channels` |
| `github.fixed` not Off | `fixed_channels`, `fixed_ping` |
| `github.fixed_ping` | *No fix notice pings for* |
| `github.search` | `search_answers` |
| `github.repositories[].match` | `form_fields`, `skip_labels` of that repository |
| `filing.mode` not Off | `show_reporter`, the limits, *No filing limits for* |
| `filing.mode` Selected members | *Can file* |
| `shared.bot_status_type` not None | `bot_status_text` |
| `modlog.attachment_copies` | `attachment_uploads`, `attachment_max_size` (not the budget: it also limits the files already kept) |
| `antispam.honeypot_channel` set | `honeypot_action`, `honeypot_delete_messages`, `honeypot_notice` |
| `antispam.honeypot_notice` | `honeypot_notice_heading`, `_text`, `_image`, `_color`, `_counter` |
| `antispam.honeypot_notice_counter` | `honeypot_notice_count_start` |

- `levels.reward_mode` always shows: in Shadow it decides what the shadow log records, also while reward roles aren't given.
- **Hidden keeps its value**: nothing is reset, and it is back with the choice. CLI, history and restore treat it as any other.
- **Nothing is saved or wrong unseen**: with an unsaved change or a problem of its own it shows anyway. An edited one stays
  until *Save*, *Discard* or *Reload*, also when typed back to its value, so no field goes while someone types in it.
- **The page holds still**: the control just used stays where it is on screen, also when the page gets shorter under it. If the
  setting with the focus goes, its choice gets the focus.
- **A link to a setting** (health, history, a search hit, an old link) opens its page scrolled to it, with a frame around its row.
  The focus goes to the setting's name, not into its field: there it would open the phone's keyboard over it. The frame goes
  with the focus. The same for a list (`#github.hint_exempt`), a permission (`/access#tags.manage`) and a group
  (`/access#group.staff`). It waits until the settings and the lists are there.
- **A link to a hidden setting** lands on the choice that hides it; nothing is switched. Health reports no missing value of a
  setting that doesn't count.

### 4. What a feature still needs

A health problem names the part it is about, so it shows on the Overview, in the header and in that part's card, with its link:
issue hints without a repository with *Extension issues* or with an empty extension list; Logging without any channel; extension
announcements without a channel. The cards that read the extension list (issue hints,
fix notices, announcements, lookup) link to it; Logging's *Channels* links to the mod log.

Figures nobody can act on are marked `Technical`: above zero only, in a closed fold of the Overview's details. *Access*
prints IDs only with *Show setting IDs*, and makes a new group's ID from its name.

### 5. Settings and lists of members

- **Gone**: `tags.shadow`, `extannounce.enabled`, the `settings.Shadow` builtin. A part's own switches stay: `github.hints`,
  `github.fixed`, `github.references`, `filing.mode`, `levels.announce`, `levels.reward_roles`.
- **Moved** to `modlog`: `log_messages`, `log_members`, `log_member_updates`; only Logging posts there. Moderation's purge and the honeypot
  notice read them too, to stay out of those channels. `log_mod`, which most
  features use, stays in `shared`.
- **Answers** (Private, Public): `levels.rank_answers`, `levels.leaderboard_answers`, `github.search_answers`, and
  `extlookup.answers` in a new group.
- **Scopes take roles as well as groups**: `ScopeRecord` gains `roles`, as a grant has, with its limits and without
  @everyone. One picker, *Add role or group*; groups carry the word *Group* in the list, on the chip and in its name for
  screen readers. The same one for permissions on Access.
- They are edited on their feature's page, by their `Editor` as now, with the page's *Save*: it sends the settings, then
  `PATCH /api/access`. A part that is refused stays unsaved and says why at its field. Every save ends with *Saved*, one of
  lists alone too. `settings.ScopeRef` gains the setting the list follows (`After`) and the choice it counts with (`When`). Auto responses, without a group, gets a Settings
  tab with its list alone.
- **Leaving with unsaved changes** asks: *Save* (the main button; a refusal stays on the page), *Discard*, *Stay*.
- *Protected* shows only to those it stops.
- **One label each**, the catalog's, also in the member check:

| Scope | Label |
|---|---|
| `github.hint_exempt` | No issue hints for |
| `github.reference_limit_exempt` | No issue link limit for |
| `github.fixed_no_ping` | No fix notice pings for |
| `github.filing_only` | Can file |
| `github.filing_trusted` | No filing limits for |
| `antispam.exempt` | No anti-spam for |
| `levels.no_xp` | No XP for |
| `autoresp.exempt` | No auto responses for |
| `mod.protected` | No mod actions on |
| `mod.lock_exempt` | Can write when locked |

- **Who can file** is one choice: Off, Everyone (`on`), Selected members (`trusted`: only *Can file*). *No filing limits for* no
  longer decides who files.

### 6. Permissions

- **`dashboard.features`**, *Turn features on or off*: the modes and *Restart*. Administrators only by default, dangerous. It
  replaces `settings.modules`, which was Staff's by default but did nothing without `settings.protected`, and the restart in
  `dashboard.setup`. A new ID, so no stored grant widens; whoever had both by a grant needs this one.
- *Settings* tabs need `settings.view`, and are read-only, said once, without `settings.<group>`.
- **Access** keeps groups, permissions, the member check, records not applied and history. Its scope rows become read-only lines
  under their feature's permissions, each linking to the list, so Access still shows the whole.
  Permissions are a closed row per feature, `settings.<group>` with its feature. Under a permission: the roles in it that
  can't open the dashboard, with *Allow dashboard*.
- **`/api/me`** gains `features`: name, title, running mode and group of each feature the viewer can open something of (all with
  `settings.view`). The navigation needs no other read.
- **`/api/modules`** gains the `modules` group's version, so a pick saves without the settings index. Another admin's change of
  the same feature meanwhile is a conflict, as now.

### 7. Pages of a feature that is Off

This changes ADR 0020 §1, "Off: the module isn't built". For `tags`, `autoresp`, `sticky` and `levels`, whose pages only
read and write their own rows, `buildHost` builds the module over the write-refusing Shadow clients and mounts its
dashboard section **only**. The host still gets the stand-in: no listener, chain step, job, command or health of it. Other
features get no source from it (`tagtext.Off` as now). Actions that need the running module (*Sync roles*) are hidden and
refused; so is *Adjust XP*, which posts to the mod log.

A section must then work before any job ran. Sticky's list refuses until its job has loaded the rows and has to load them
itself. GitHub is left out: its forms and account are read by its job.

### 8. Migration

One migration, before the modes are read. A missing key or row counts as its default.

1. `tags` On with `tags.shadow`, or `extannounce` On without `extannounce.enabled`: the mode becomes `shadow`. Off and Shadow
   stay.
2. The two keys leave their documents; the three log channels move to `modlog`. `LOG_CHANNEL_*` seeds them there.
3. `filing.mode`, so that nobody new may file: `trusted` with an empty `filing_only` gets `filing_trusted`'s groups there; with
   both set, the groups and single roles in both (Moderators, where one has Staff and the other Moderators), and none in common
   turns filing off. `on` with a `filing_only` becomes `trusted`.
4. Every changed group gets a new version and a history row, `via` `upgrade` (the check on `guild_settings_audit` is widened).

The mod log's start post says "Tags: On → Shadow". `/tag`, which did answer on such a server, stops until Tags is switched
On; the release notes say so in a line of their own. Going back to an older version needs Down
first: that version alone reads the missing switches as silent and the missing log channels as off. Down sets the switches where
the mode is On and moves the channels back. It never opens filing: `trusted` stays, with *Can file*'s groups in both old lists, or
becomes Off where the access document can't be read. Both directions can run twice (`docs/operations.md`, *Rolling back*). Old revisions
stay as written, an exception to [ADR 0004](0004-settings-in-database.md); restoring one leaves settings the upgrade brought into
the group as they are and names them.

### 9. Reads

Limit: 48 a minute per page ([ADR 0029](0029-live-dashboard.md)). Every page has `/api/me` (2). The navigation's settings
index (2) goes; `/api/modules` is read every 30 s (2; now 6 on settings pages), and so is `/api/access` on these tabs.

| Page | A minute | At most |
|---|---|---|
| Overview (status, access, modules) | 12 | 12 |
| a Settings tab (index 2, access 2, channels 1, roles 1) | 10 | 16 (anti-spam's notice) |
| Rewards (with the index) | 12 | 26 while role syncs are due |
| Import (Levels), 5 s while it or the check after it runs | 6 | 16 |
| Filing (account, forms, blocks, index, access, channels, roles) | 28 | 40 while GitHub is read |
| other data tabs | as now | as now |

Counted from the queries' intervals; slice 3 pins them in `live.test.tsx`. Opening the search (§10) reads the settings index and
`/api/access` once, unless read within 30 s, and doesn't poll; a pause in typing asks the member search, as now.

### 10. Search

One search, for everything the dashboard can open. It replaces the header's member search
([ADR 0013](0013-dashboard-history-and-actions.md) §14).

- **Where**: a box in the menu, above the features; on a phone also an icon in the top bar. `/` outside a field and Ctrl or
  Cmd+K anywhere open it, not over another dialog. All open the same dialog: a field, and results once something is typed. On a
  phone it is at the top, as wide as the screen, and ends above the keyboard (`visualViewport`).
- **What it finds**, in this order, each kind under its heading:

| Kind | Entries | Shown to |
|---|---|---|
| Pages | features, their tabs, General's tabs, Overview, Access, Shadow log, Audit | who can open them (`/api/me`) |
| Settings | settings, lists of members | `settings.view` |
| Access | groups, permissions | `dashboard.use`, as the page |
| Members | the member search's answer: a name or an ID | `dashboard.use`, as now |

- **Never** what tags, messages, cases or issues say: their pages have their own search.
- **Each result says where it is**: "GitHub › Settings". A hidden setting names the choice that hides it, where a pick lands:
  "Levels › Settings › Level-up announcements". A result of a feature that is Off or in Shadow says so, as in the menu.
- **Matching.** Every word typed has to start a word of the entry, without regard to case, accents or punctuation ("level up"
  finds *Level-up*). It looks in the label, the other words, then the choices, records' columns and key (a permission's ID and
  Discord permission), then the description. The entry's place counts too, but not alone: "tags cooldown" finds one *Cooldown*,
  "github" not every setting of GitHub.
  - The pickers match inside words as well. Over this many texts that is noise: "ana" found ten "Manage …" before the member
    ana. Typing errors find nothing, as in the pickers.
  - **Plurals**: when nothing matches, once more without the final "s" of the words typed ("rate limits" finds *rate limit*). Only
    then: "kick members" isn't "kick member".
  - **Small words** ("how do I make it … to") are left out when others remain: a list in the dashboard's strings.
- **Order in a kind**: what was typed is the label, is in it, is in the other words, small words aside; then the better places on
  average. Ties keep the menu's order.
- **Other words**: what people call it and the label doesn't say. "reply to staff, ignore, quiet, …" for *No issue hints for*;
  "xp, rank, …" for Levels. A catalog message beside the label, words separated by commas:
  `settings.<key>.search` with `settings.Opts.Search`, `scope_<name>_search` for every list (a list's label names what stops,
  not for whom); a feature's are its mode's, `modules.settings.<name>.search`. A translator writes the words of their language
  and doesn't translate these. The longest form, since a word is found by its start: "warnings", not "warn". A tab's are strings of the dashboard. The API's `Field`, `/api/access`'s scopes and `/api/me`'s
  features carry them as `search`.
- **Built in the browser**, by one function of `/api/me`, the settings index and `/api/access`: no new endpoint, and nothing
  about a page the viewer can't open. The results wait for those reads. Members come last, so their later answer moves nothing.
- **States**: an empty field shows nothing else; "Nothing found" only after the member search answered; "Search failed" when one
  of the reads did, over what the others found.
- **Keys and screen readers**: a combobox with a list, as the pickers: arrows and Enter, Escape gives the focus back. A result is
  read with its place and mode; the number of results is announced.
- With unsaved changes a pick asks as any link does (§5).
- **Filing while GitHub is Off** (§1): the settings there don't need the module, and without the tab the search would find none
  of them.

## Consequences

- A new setting is found by its texts without more work; a list needs its other words, a test fails without.
- One switch per feature, in one place; what it says is what the feature does.
- A new feature gets its page, settings tab and navigation entry from its declarations; a section lists tabs instead of
  navigation entries.
- "Off builds nothing" becomes "Off starts nothing" for four modules, held by a test per module.
- An older version drops a scope's roles, so after a rollback a list has its groups only.
- `kei-kun settings set tags shadow …` and `extannounce enabled …` fail as unknown settings.

### Slices

1. **`one-switch`**: the two switches, the log channels, §8 but filing, with Health, CLI and docs. First and alone: it fixes
   "nothing happened" on the pages of today. *Done*: the migration tested for stored, missing and default values in each mode,
   and Down.
2. **`dependent-settings`**: §3 in the spec, API and form, also alone on the pages of today. *Done*: each row of the table shown
   and hidden in a test; hidden values survive a save; a link lands on the choice. With it, the leave dialog and 44 px targets.
3. **`feature-pages`**: `/api/me` `features`, the page, tabs, navigation, Overview, redirects (every old link in a test), the
   marks for what waits and what is in Shadow, §4, `dashboard.features`, the import's state, the read counts.
4. **`lists-in-place`**: roles in scopes, the lists and the one *Save*, *Who can file* with its migration, Access.
5. **`setup-while-off`**: §7, a test per module that its section answers unstarted and writes nothing to Discord.
6. **`dashboard-search`**: §10, and the header's member search goes. *Done*: a table of searches with the first result each
   ("reply to staff" → *No issue hints for*); every entry's link lands on a row that exists; nothing listed that a viewer
   without the permission can't open.

3 needs 1 and 2; 4 and 5 need 3 and not each other; 6 needs 4. *Answers* come with the private-answer button, on
whichever page is there.
