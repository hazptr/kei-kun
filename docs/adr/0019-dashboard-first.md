# 0019. Dashboard first

- Status: Accepted
- Date: 2026-12-13
- Deciders: the maintainer

## Context

The maintainer, 2026-12-13: "Dashboard needs to be supported fully. Can't be something we tack on or
is an after thought."

Several accepted ADRs plan a feature's admin side as a CLI command or a Discord command and leave
the dashboard for "a later slice" or out of scope: access (ADR 0018 slice 3, the CLI until then),
the levels resync, XP edits and the Amari import (ADR 0015 §7, §11, §12, Q5), tags import (ADR
0016), opening mod actions (ADR 0013 §1), the settings `check` and history routes (ADR 0006 §8) and
the anti-spam DM preview (ADR 0008 §9). An audit of `main` at `ef0cd7b` found that an admin needs a
shell today to set up access, see settings history, back-fill reward roles or import tags, and that
the docs teach the CLI as the normal path for first-run access and going live.

## Options

1. **Dashboard first**: every admin and staff task is done from the dashboard; each slice ships its
   dashboard half; the CLI is break-glass and ops. Costs a route, a page and Vitest per slice;
   makes the dashboard the one place an admin learns.
2. **Dashboard catches up later**: features land with a CLI or Discord surface and a web slice
   follows. What we have; the web slice keeps sliding, and admins end up in a shell.
3. **Discord first**: admin tasks as slash commands. Fine for moderation in context, poor for
   configuration (no lists, no forms, a 3 s answer budget) and for one-off jobs (imports).

## Decision

Option 1.

### 1. The rule

- **Everything an admin or staff member configures, views or acts on is doable from the
  dashboard.** A Discord command may do it too (moderating where the conversation is); the
  dashboard is never the surface that lacks it.
- **Each slice ships its dashboard half in its own Done**: the API route with its capabilities
  (ADR 0018: `Need`/`Endpoint.Cap`, refusal tests), the page or the control on an existing page,
  Vitest in `en-XA`, and phone and desktop screenshots in the branch description. No slice defers
  its web side to a later one; a slice too big for that is cut by feature, not by surface.
- **One core, two or three callers.** The dashboard route, the command and the CLI call the same
  two-step core (ADR 0013 §11), so the checks, the case, the audit and the mod-log post are the same
  whichever surface acted.
- **The CLI is for break-glass and ops only**: what must work with the bot down, the dashboard
  unreachable or nobody able to sign in (`settings`, `access check`, `invite`, `unbind`,
  `healthcheck`), and scripted ops (`tags import`, `levels resync`, `levels import-amari` stay
  beside their routes). The docs teach the dashboard first and give the CLI as the fallback.
- **Design gates and reviews check parity.** An ADR or amendment that adds something an admin or
  staff member configures, views or acts on names its route, capability and page; the gate asks
  "where is this on the dashboard?" and a slice review fails a branch whose Done lacks its
  dashboard half.

### 2. Exceptions

- **Secrets stay in env files**: `DISCORD_TOKEN`, `DATABASE_URL`, `DASHBOARD_CLIENT_SECRET`,
  `GITHUB_TOKEN_FILE`, `AMARI_API_KEY_FILE` (or `AMARI_API_KEY`). Never a setting, never shown. The
  action that uses one runs from the dashboard (the Amari import, ADR 0015 L10a and L10b).
- **Bootstrap and deployment**: the variables that have to be known before the dashboard runs
  (`DASHBOARD_BASE_URL` and the other `DASHBOARD_*` addresses, `LOG_LEVEL`, `LOG_FORMAT`,
  `HEALTH_FILE`, `MODLOG_ATTACHMENT_DIR`).
- **Changing the bound server** (`kei-kun unbind`, ADR 0012 §7): a web route that changes the served
  server was rejected there (option H3) and stays rejected.
- **What Discord shows natively** (ADR 0013 §1, I3): the member browser, the ban list, the audit
  log. The dashboard covers what the bot holds instead (member search including people who left,
  Cases filtered by active bans, Audit), and unban runs from the member page (ADR 0013 slice 24c).
- **Member-facing lookups** (`/ext`, `/issue search`, `/tag`, `/rank`): commands for members, not
  admin tasks.
- **Planned elsewhere**: scheduled unbans and *Unban now* come with the scheduler (ADR 0013 §9,
  its own amendment, under this rule).
- **Dropped for now, not exceptions** (nobody asked; Discord or the bot's posts cover them):
  hint-dismissal views, the extension outbox, re-running a poll, tag change history (the audit
  trail names the tag changed), duplicate-detector hits (no record table; the alert posts are the
  record). A request for one is a slice under this rule.

### 3. Slice order

After what is merged at `ef0cd7b`:

1. ADR 0018 slice 2 `access-lists` (in flight; builds the settings pages' scope line).
2. ADR 0015 L4 `levels-rewards` (in flight), with the resync route and button (ADR 0015
   Amendments).
3. ADR 0018 slice 2b `access-everyone`, then slice 3 `access-web` (ADR 0018 Amendments).
4. ADR 0013 slice 16 `audit-settings`, with each settings page's History link (ADR 0006 and 0013
   Amendments).
5. ADR 0013 slices 8 `cases-reason` → 9 `mod-core` → 10 `active-timeouts`.
6. ADR 0015 L8 `levels-xp` with its dashboard route, then L9 `levels-dashboard`.
7. ADR 0013 slice 17 `honeypot-hits`; no dependency on 5 or 6, may run beside them.
8. ADR 0013 slices 21 → 22 (void).
9. ADR 0013 slices 24a `mod-warn-web` (after slice 9), 24b `mod-timeout-web` (after slice 10)
   and 24c `mod-remove-web` (after 24a) (ADR 0013 Amendments).
10. ADR 0016 `tags-io`, then `tags-rename`; may run beside 8 and 9.
11. ADR 0015 L10a `levels-import-dry-run`, then L10b `levels-import-write`, when the Amari key
    arrives.
12. ADR 0013 slices 12b → 12c → 12d; ADR 0017 slice 2 `health-fix-links`; ADR 0006
    `settings-check`; `ops-web` (§4); ADR 0012 slice 6 `bind-unbind` (CLI, break-glass).
13. ADR 0008 slice 9 `antispam-dm-preview`, with the ladder (after ADR 0008 slices 5a, 7 and 8).

### 4. `ops-web`

A small slice after the above: `POST /api/commands/sync` (`dashboard.setup`) wakes command
registration, with a *Retry* button on the Overview's "Commands not registered" banner; settings
`reset` accepting a stored key no setting knows, so the dashboard can clear it
(`settings.protected`); ADR 0017 fix links for `levels` (reward role above the bot or missing) and
`extannounce` (no channel); **restart**: `POST /api/restart` (`dashboard.setup`), behind a
confirmation naming the modules that are down, ends the process cleanly (the shutdown drain, exit 0)
so the restart policy starts it again, and the "Restart required" banner gains a *Restart* button.
*Done*: route and permission tests (restart included: the drain runs, the exit code), Vitest,
screenshots; `setup.md` requiring `restart: unless-stopped`.

## Consequences

- An admin sets up, runs and audits the bot from the dashboard; a shell is for outages and ops.
- Slices grow by their web half; fewer slices are "done" while an admin still needs a shell.
- Two new dangerous capabilities, `tags.import` and `levels.import` (owner and Administrators),
  join ADR 0018's catalog with their slices.
- Amendments: ADR 0006 (`settings-check`, history through ADR 0013 slice 16), ADR 0008 (slice 9
  `antispam-dm-preview`), ADR 0012 (`unbind` not built yet; slice 6), ADR 0013 (§1's exclusion
  lifted, slices 24a–24c, slice 9's actor, slice 16's History link), ADR 0015 (resync in L4, XP
  adjust in L8, the import in L10a and L10b, Q5, `xp_changes.via`), ADR 0016 (`tags-io`,
  `tags-rename`) and ADR 0018 (slice 2b `access-everyone`, `access-web`'s additions).
- `docs/access.md` and `docs/setup.md` say the Access page is coming and give the CLI as the interim
  path until `access-web` lands; then they teach the page.

## Amendments

- 2026-12-22, [ADR 0025](0025-moderation-tools.md): §2's *Planned elsewhere* is designed there:
  pending unbans and *Unban* on the Active page, with purge, slowmode, locks and lockdown on a
  Channels page. §3's items 5 and 9 (ADR 0013 slices 8, 9, 10 and 24a–24c) become ADR 0025 slices 1
  and 2.
- 2026-12-22, [ADR 0026](0026-filing-issues-from-discord.md): **§2's "Secrets stay in env files" excepts
  credentials connected from the dashboard**, stored encrypted by `internal/secrets`. The variables it
  lists stay in the environment.
- 2026-12-22, [ADR 0029](0029-live-dashboard.md) (live dashboard, Proposed; in force once it is
  accepted): **live is part of the dashboard half** (§1). A slice that adds a page names its topics,
  or how often it is sampled, and its form keeps its base while someone edits; the gate asks "who sees
  this change, and when?".
