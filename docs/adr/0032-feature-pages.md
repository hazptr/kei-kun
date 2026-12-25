# 0032. One page per feature

- Status: Accepted
- Date: 2026-12-23
- Deciders: the maintainer

## Context

The first administrator who set up the bot alone lost his way:

- **Two switches for one thing.** He turned features on and nothing happened, because a second switch inside kept them
  silent.
- **One feature in three places.** Its mode, its options and its data were on different pages.
- **He couldn't find a setting he could describe.** Who a feature leaves alone was changed on the Access page, under a name he
  didn't know.
- **Settings that had no effect looked like the others.**

How the pages work is in [dashboard.md](../dashboard.md#feature-pages).

## Options

- **Where a feature lives**: more links between the old pages leave three places. Chosen: one page per feature with tabs.
- **Saving a mode**: a pick, a save and a restart are one step too many to forget. Chosen: a pick saves at once, and the page
  says what the restart will change.
- **Preparing a feature that is Off**: with the settings only, its content has to be written while it is live. Chosen: also the
  pages that only edit its data.
- **The list of features**: a page of its own repeats the Overview. Chosen: the Overview.
- **Finding a setting**: a menu needs the bot's words. Chosen: one search over pages, settings, permissions and members.

## Decision

### 1. The page

Every feature has the page `/m/<feature>`, Off or not. Its header holds the name and the mode, what waits for a restart, what
is in Shadow, and what the feature still needs. *Settings* is always its second tab, so it is on screen on a phone.

- **The mode that runs and the one that waits look different**, and the same everywhere. Picking the running one takes the
  change back.
- **What needs attention is said where it is**: *All OK* on the Overview only while nothing is in Shadow and nothing waits for
  a restart.
- The menu lists features and not their tabs.

### 2. Addresses

An old address leads to where its content is now, with its query and the setting it points at. Links in Discord posts and in
people's bookmarks keep working.

### 3. Settings that depend on another

A setting that counts only with some choice of another shows only then. Its spec names the other setting and the choices, so
the form, the API and the health check follow the same rule.

- **Hidden keeps its value.** Nothing is reset, and it is back with the choice.
- **Nothing is saved or wrong unseen**: a hidden setting with an edit or a problem shows anyway.
- **A link to a hidden setting lands on the choice that hides it.** Nothing is switched by following a link. The focus goes
  to the setting's name and not into its field, where it would open a phone's keyboard over it.
- **The page holds still** under the control someone just used.

A choice that also matters elsewhere isn't hidden, even when its own part is off: the names issue hints ignore count for
`/ext` too.

### 4. What a feature still needs

A health problem names the part of the feature it is about, and carries the link that solves it. So it shows on the Overview,
in the header and on that part's card. Figures nobody can act on are marked as technical and folded away.

### 5. Settings and lists of members

- **The mode is the only switch for the whole feature.** A switch inside it is for a part, and says which.
- **A setting belongs to the feature that uses it.** Only what most features use is shared, such as the mod log's channel.
- **A list of members is edited on its feature's page**, though the access document stores it. Page and lists are saved
  together. A list takes roles as well as groups, since a group for one role is a detour.
- **Each list has one name everywhere**, and the name says what stops or is allowed: *No XP for*, *Can file*.
- Leaving with unsaved changes asks first.

### 6. Permissions

- **`dashboard.features`** changes modes and restarts the bot. It is dangerous and an administrator's by default, because
  turning a feature on can ban members. It is one capability, so nobody can change a mode and be unable to apply it.
- A feature's *Settings* tab is there for whoever may view settings, and read-only without the right to change them.
- The Access page shows every list under its feature and links to it, so it still shows the whole.
- What a viewer can't open isn't in the menu, and the server decides that.

### 7. Pages of a feature that is Off

For tags, auto responses, sticky messages and levels the dashboard section works while the module is Off, because it only reads
and writes the module's own rows.

**Off starts nothing**: the module is built for its section alone, on a Discord client that refuses every write. The host gets
only a stand-in, so there is no listener, job or command. Such a section must work before any job ran. Actions that need the
running module are hidden and refused.

GitHub's pages aren't among them, since their data is read by its job. Its filing settings are reachable all the same.

### 8. The upgrade

Where the removed inner switch had kept a running feature silent, the upgrade turned it to Shadow and not to On: nothing may
start to post because of an upgrade. In the same way nobody new may file issues because of one.

How to go back to an older version is in [operations.md](../operations.md#rolling-back).

### 10. Search

One search finds everything the dashboard can open: pages, settings, lists, permissions and members. It never searches what
tags, messages, cases or issues say; their pages do that.

- **It answers in the reader's words.** Settings, features and lists carry other words that people use for them, in the
  message catalogs, so a translator writes those of their language.
- **Every word typed must start a word of the entry.** Matching inside words, as the pickers do, is noise over this many
  texts.
- **It is built in the browser** from what the viewer may read anyway. So it needs no endpoint and can't show a page someone
  can't open.
- **Members come last**, because their answer arrives later and must move nothing.
- **Plurals are tried only when nothing matches**: "kick members" isn't "kick member".
- A result says where it is and whether its feature is Off or in Shadow.

## Consequences

- One switch per feature, in one place, and it does what it says.
- A new feature gets its page, settings tab and menu entry from what it declares. A new setting is found by its texts; a list
  needs its other words, and a test fails without them.
- "Off builds nothing" is no longer true for four modules. A test per module holds that Off starts nothing.
- An older version doesn't know roles in lists and drops them.
