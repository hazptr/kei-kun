# Architecture decision records

An ADR records one architecture decision: what was decided, why, and what follows from it. They are how
the project remembers why it is shaped the way it is, and how a proposed change becomes a decision.

## When to write one

- Before a change to the architecture: a new shared abstraction, a boundary move between packages or
  modules, a schema reshaping, a change to the `Module` interface, a new external dependency of note, a
  change to the code standard.
- When a feature's architecture check ([development.md](../development.md#architecture-check)) finds
  the feature would be cleaner with such a change.

Not for decisions local to one feature that change no boundary; those go in the feature's doc.

## Process

1. Copy [0000-template.md](0000-template.md) to `NNNN-short-title.md` with the next free number.
2. Fill in context, options, decision and consequences, with status **Proposed**.
3. Send it up the chain: whoever assigned the work, and ultimately the maintainer, who decides.
4. On a decision, set the status to **Accepted** (or **Rejected**, keeping the file) with the date.
   Code that depends on the decision lands after it.
5. An ADR states what holds. When a decision changes, or the code turns out otherwise, edit the ADR in
   place; git keeps the history. Code cites sections by number: a section keeps its number and meaning,
   or its citations change in the same commit.

## Index

| ADR | Title | Status |
|---|---|---|
| [0001](0001-foundations.md) | Foundations: Go and disgo, Postgres, single binary, shadow mode | Accepted |
| [0002](0002-code-standard-and-lint-gate.md) | Written code standard and lint gate | Accepted |
| [0003](0003-module-architecture.md) | Module architecture and event dispatch | Accepted |
| [0004](0004-settings-in-database.md) | Settings in the database | Accepted |
| [0005](0005-generated-queries-with-sqlc.md) | Generated queries with sqlc | Accepted |
| [0006](0006-dashboard-web-foundation.md) | Dashboard web foundation: Go JSON API and a React SPA | Accepted |
| [0007](0007-internationalisation.md) | Internationalisation | Accepted |
| [0008](0008-antispam-actions-and-escalation.md) | Anti-spam actions, member DMs and lists of records in settings | Accepted |
| [0009](0009-required-permissions.md) | Required permissions: declared by modules, invite link and check | Accepted |
| [0010](0010-extension-repository-announcements.md) | Extension repository announcements | Accepted |
| [0011](0011-github-issues-and-references.md) | GitHub issues and references | Accepted |
| [0012](0012-server-binding.md) | Server binding: first-time setup without GUILD_ID | Accepted |
| [0013](0013-dashboard-history-and-actions.md) | Dashboard history and actions | Accepted |
| [0014](0014-action-queue.md) | A shared action queue, and event handlers never wait on Discord | Accepted |
| [0015](0015-levels.md) | Levels: XP, role rewards, /rank and /leaderboard | Accepted |
| [0016](0016-tags.md) | Tags | Accepted |
| [0017](0017-extension-index-service.md) | The extension index as a shared service | Accepted |
| [0018](0018-access-control.md) | Access control: capabilities and role groups | Accepted |
| [0019](0019-dashboard-first.md) | Dashboard first | Accepted |
| [0020](0020-module-modes.md) | Module modes: Off, Shadow, On | Accepted |
| [0021](0021-honeypot-notice.md) | Honeypot notice | Accepted |
| [0022](0022-emoji.md) | Emoji: adding emoji from messages, links, 7TV and BTTV, members' suggestions and votes on them, and their uses | Accepted |
| [0023](0023-auto-responses.md) | Auto responses | Accepted |
| [0024](0024-sticky-messages.md) | Sticky messages | Accepted |
| [0025](0025-moderation-tools.md) | Moderation tools: temporary bans, purge, slowmode, locks, native cases, dashboard actions | Accepted |
| [0026](0026-filing-issues-from-discord.md) | Filing GitHub issues from Discord | Accepted |
| [0027](0027-fixed-replies.md) | Fixed replies | Accepted |
| [0028](0028-text-in-images.md) | Text in images | Accepted |
| [0029](0029-live-dashboard.md) | Live dashboard | Accepted |
| [0030](0030-follows.md) | Follows | Proposed |
| [0031](0031-shadow-log.md) | Shadow log | Accepted |
| [0032](0032-feature-pages.md) | One page per feature | Accepted |
| [0033](0033-post-here.md) | Post here | Accepted |
| [0034](0034-saved-timeouts.md) | Saved timeouts | Accepted |
| [0035](0035-saved-commands.md) | Saved commands and saved reasons | Accepted |
| [0036](0036-privacy-page.md) | Privacy page | Accepted |
| [0037](0037-welcome.md) | Welcome | Accepted |
| [0038](0038-reports.md) | Reports | Accepted |
| [0039](0039-github-client.md) | One GitHub client for all features | Accepted |
| [0040](0040-quotes.md) | Quotes | Accepted |
| [0041](0041-bot-messages.md) | Bot messages | Accepted |
| [0042](0042-starboard.md) | Starboard | Accepted |
| [0043](0043-local-api.md) | The CLI goes through the running bot | Accepted |
| [0044](0044-status-updates.md) | Status updates | Accepted |
