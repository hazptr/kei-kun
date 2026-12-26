# 0019. Dashboard first

- Status: Accepted
- Date: 2026-12-13
- Deciders: the maintainer

## Context

A feature's admin side is easily planned as a CLI or Discord command, with the dashboard left for later. Later keeps
sliding, and admins end up in a shell for daily work.

## Options

1. **Dashboard first**: every task of admins and staff is done there, and each feature ships its dashboard half. Costs a
   route, a page and its tests each time. Chosen.
2. **The dashboard catches up later**: what leads to the shell.
3. **Discord first**, admin tasks as slash commands. Fine for moderating where the conversation is; poor for settings (no
   lists, no forms, 3 s to answer) and for one-off jobs such as imports.

## Decision

### 1. The rule

- **Everything an admin or staff member configures, views or acts on can be done from the dashboard.** A command may do it
  too.
- **A feature ships its dashboard half with it**: the route with its capability ([ADR 0018](0018-access-control.md)) and
  refusal tests, the page or control, its tests in `en-XA`, screenshots for phone and desktop. A branch too big for that is
  cut by feature, not by surface.
- **It is live by default**: a page polls, an edit form uses the shared form base, an edit route refuses a stale base ([ADR
  0029](0029-live-dashboard.md)).
- **One core for all callers**: route, command and CLI call the same two steps ([ADR
  0013](0013-dashboard-history-and-actions.md) §11), so the checks, the case and the audit don't depend on where someone
  acted.
- **The CLI has two parts**: what has to work with the bot down or nobody able to sign in (`settings`, `access check`,
  `invite`, `healthcheck`), and the dashboard's API over the running bot's socket ([ADR 0043](0043-local-api.md)), for the
  maintainer and scripts. It never replaces a page. The docs teach the dashboard first.
- **Reviews check it**: an ADR names the route, capability and page of what it adds, and a branch without its dashboard half
  isn't done.

### 2. Exceptions

- **Secrets of the deployment stay in the environment**, such as `DISCORD_TOKEN`, `DATABASE_URL` and
  `DASHBOARD_CLIENT_SECRET`: never a setting, never shown. A credential connected from the dashboard is stored encrypted
  ([ADR 0026](0026-filing-issues-from-discord.md)).
- **What must be known before the dashboard runs**: its own addresses, the log level and format, `HEALTH_FILE`.
- **Changing the bound server** ([ADR 0012](0012-server-binding.md) §7): no web route changes it.
- **What Discord shows itself** (ADR 0013 §1): the member browser, the ban list, the audit log.
- **Lookups for members** (`/ext`, `/issue search`, `/tag`, `/rank`): commands, not admin tasks.
- **Left out until someone asks**: the extension outbox, polling again now, the history of a tag's text.

## Consequences

- An admin sets up, runs and audits the bot from the dashboard. The shell is for outages.
- Every feature costs more at first, and none is done while an admin still needs a shell for it.
