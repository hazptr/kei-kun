# Dashboard

The staff dashboard is a web app served by the bot's own process: a JSON API in Go and a single-page app
([ADR 0006](adr/0006-dashboard-web-foundation.md)). This page says how to turn it on, who may see and change what, and
how its pages behave. The routes with their fields are in the code: `api.go` of each package, with the TypeScript types
made from them in `web/src/api/gen/`. How to add pages is in [development.md](development.md#adding-a-dashboard-section).

## Turning it on

Set `DASHBOARD_BASE_URL` to the origin users open and `DASHBOARD_CLIENT_SECRET` to the
application's client secret ([configuration.md](configuration.md#dashboard)). Unset, the bot opens
no port. Locally:

```sh
DASHBOARD_BASE_URL=http://localhost:8080 DASHBOARD_CLIENT_SECRET=<client secret> \
  DASHBOARD_WEB_DIR=$PWD/web/dist ./kei-kun
```

With the Vite dev server (`make dev-web`, which proxies `/api` and `/auth` to the bot on
`127.0.0.1:8080`), the base URL is the dev server's origin, `http://localhost:5173`.

Published, the bot listens on the compose network (`compose.yaml` sets `DASHBOARD_LISTEN=:8080`)
behind a TLS-terminating reverse proxy, with an `https` base URL. The proxy must pass the public
`Host` through: any other host is refused with `421`. The proxy must also be listed in
`DASHBOARD_TRUSTED_PROXIES` ([configuration.md](configuration.md#behind-a-reverse-proxy)): only
then does the client's address come from its header; otherwise every client has the proxy's
address and the sign-in backoff is off.

## Publish the dashboard

`compose.yaml` has an optional `cloudflared` service (profile `tunnel`) that publishes the dashboard
through a Cloudflare Tunnel. It shares the bot's network namespace: it reaches the dashboard on
`127.0.0.1:8080`, and the bot sees it as a loopback peer. With `dash.example.com` as the hostname:

1. **Tunnel**: in Cloudflare Zero Trust, *Networks → Tunnels* (or *Connectors → Cloudflare
   Tunnels*), create a tunnel (Cloudflared) and save its token, alone, in `tunnel-token` next to
   `compose.yaml` (gitignored). The container runs as uid 65532 and must be able to read it:
   `chmod 644 tunnel-token`, or `chown 65532 tunnel-token` with `chmod 400`.
2. **Route**: on the tunnel, add a published application route (not a private hostname):
   hostname `dash.example.com`, service type `HTTP`, URL `127.0.0.1:8080`. Leave *HTTP Host
   Header* empty, so the public host passes through.
3. **`.env`**:

   ```sh
   COMPOSE_PROFILES=tunnel
   DASHBOARD_BASE_URL=https://dash.example.com
   DASHBOARD_CLIENT_SECRET=<client secret>
   DASHBOARD_TRUSTED_PROXIES=loopback
   DASHBOARD_REAL_IP_HEADER=CF-Connecting-IP
   ```

   `COMPOSE_PROFILES` makes every compose command cover `cloudflared`. Without it, recreating the
   bot (`docker compose up -d` after an update) leaves `cloudflared` in the old container's
   namespace, unhealthy and cut off from the dashboard.
4. **Discord**: add the redirect URI `https://dash.example.com/auth/callback` (Developer Portal,
   *OAuth2*).
5. **Zone settings** for the hostname, with a Configuration Rule (*Rules → Configuration Rules*)
   matching it:
   - *Email Obfuscation* off: it rewrites HTML; nothing in the dashboard needs it.
   - *Rocket Loader* off: it rewrites how scripts load; the app doesn't need it.
   - *Disable Zaraz* and *Disable Real User Monitoring (RUM)* on: their injected scripts are
     blocked by the CSP, with console errors; the app still works.
   - *Bot Fight Mode*: it can challenge the app's API calls, which then fail. The free version is
     zone-wide (*Security → Settings*) and no rule skips it; Super Bot Fight Mode can be skipped
     for the hostname with a WAF custom rule.
6. **Start**: `docker compose up -d`. With the profile on and no `tunnel-token`, `up` fails
   naming the file; without the profile nothing needs it. `cloudflared` is healthy once connected
   to Cloudflare (`cloudflared tunnel ready` against its metrics on `127.0.0.1:2000`).

Publish no host port for the bot: the tunnel needs none, and a published port reaches the
dashboard around Cloudflare. Every page answering `421`: the route sets an *HTTP Host Header*, or
its hostname isn't `DASHBOARD_BASE_URL`'s.

## First-time setup

The bot can be added to its server from the dashboard. `kei-kun invite` ([setup.md](setup.md#permissions)) does the same
from the command line.

1. Start the bot with `DISCORD_TOKEN` and the dashboard configured. With no server bound it runs in [setup
   mode](#setup-mode).
2. Open the dashboard. It says "Bot not added", with **Add to server**. While Public Bot is on it says "Public Bot on"
   and has no button.
3. **Add to server** opens Discord's page in a new tab, with the permissions the modules need. Only the application's owner
   or team can add an unbound bot.
4. The screen checks every 5 seconds. Once the bot is in the server and connected it turns into the sign-in, without a reload.

A bound bot that isn't in its server stays up. The screen then says "Bot not in the server" with **Add to server**, for
that server only, for a member with *Manage Server*. The bot registers its commands once it is added.

Sign-in needs the bot in the server, since it reads the member through the bot. Whether it is in comes from the gateway:
until its first answer the screen says "Bot connecting". An outage doesn't count as being out.

### Setup mode

While no server is bound the dashboard serves only the app, the bot's picture, `/api/setup` and `/api/brand`. Every other
`/api` path is `401`, and there is no sign-in. Once a server is bound this server stops and the full dashboard takes over the
same address; in between the screen says "Bot connecting".

## What it serves

| Path | What |
|---|---|
| `/api/setup`, `/api/brand` | The only API routes without a session: the setup state with the invite link, and the bot's name and picture. |
| `/api/me` | The signed-in member, what they may do, and what the navigation shows. Any live session. |
| `/api/status` | What `/status` shows; `dashboard.health`. |
| `/api/audit`, `/api/binding` | The [audit trail](#audit-trail); `dashboard.audit` and `dashboard.setup`. |
| `/api/members` | The [member search](#member-search); `dashboard.use`. |
| `/api/members/{user}/delete-data` | [Delete data](#delete-data); `dashboard.member_data`. |
| `/api/emoji` | The server's emoji the bot can use, for the [text fields](#text-fields); `dashboard.use`. |
| `/api/modules`, `/api/restart` | [Modes and the restart](#modes-and-the-restart); `settings.view` and `dashboard.features`. |
| `/api/access…` | The [Access page](#access-page); `dashboard.use`. |
| `/api/m/<section>/…` | Each feature's routes. |
| `/api/logout` | Ends the session. |
| `/auth/login`, `/auth/callback` | [Discord sign-in](#discord-sign-in). |
| `/favicon.png` | The bot's picture, on Discord's CDN. |
| `/privacy` | The [privacy page](#privacy-page), public. |
| anything else | The built app from `DASHBOARD_WEB_DIR`. Paths that aren't files get `index.html`. |

The same API without the web server's routes is on the CLI's socket ([command line](cli.md)).

Failures of the API have one shape, `{"error": {"code", "message", "fields", "data"}}`. The `code` is stable. The `message` is
text for the reader in the language of their browser, else the server's, else English; the app shows it as it is. An internal error adds a request ID.

`/api/setup` gives the invite link of an unbound bot only while Public Bot is off. `/api/setup` and `/api/brand` answer 60 requests
a minute for each address.

Every response has a Content Security Policy without inline script, `nosniff`, frame and referrer restrictions, and
HSTS with an `https` base URL. API and sign-in responses are never cached. Files under `/assets/` are cached for a
year, since their names change with their content.

### Member search

The search and every member filter find people through `/api/members`: at most 25, never the full list, in this order.

1. **An ID**, or a pasted mention: that person, in the server or not. An ID nobody knows still gives a row.
2. **People in the server** whose username, display name or nickname contains the text, those that start with it first. Case, accents
   and punctuation don't count, and fancy letters count as plain ones.
3. **People who left**, by the names recorded for them, from 3 letters or digits in a row.

A person nobody has a name for shows as their ID. Names the bot doesn't have are asked of Discord a few a second, so a
page may show IDs at first.

## Discord sign-in

Sign-in is Discord OAuth2 (authorization code with PKCE, scope `identify`) for the bot's own application.

**Developer Portal**: on the application's *OAuth2* page, add each origin's callback as a redirect URI, exactly
`<DASHBOARD_BASE_URL>/auth/callback`:

| Run | Redirect URI |
|---|---|
| Built app, local | `http://localhost:8080/auth/callback` |
| Vite dev server (`make dev-web`) | `http://localhost:5173/auth/callback` |
| Published | `https://<public host>/auth/callback` |

The same page shows the client secret (*Reset Secret* issues a new one).

**Flow**: `/auth/login` sends the browser to Discord, and Discord sends it back to `/auth/callback`, which checks access and
opens a session. Nothing is stored before that: the login's state is in an encrypted cookie for 10 minutes. Discord's token
is used once, to read the user ID, and dropped. A sign-in that fails lands on the sign-in screen with the reason:

| Reason | When |
|---|---|
| `cancelled` | The user cancelled on Discord. |
| `expired` | The login is older than 10 minutes, was started before a restart or in another tab since, or was used already. |
| `denied` | No access: not a member, membership screening pending, or no `dashboard.use`. |
| `busy` | A limit below was reached, or Discord rate-limited the sign-in. |
| `unavailable` | Discord failed or couldn't be reached. A client secret Discord refuses lands here too, logged at error. |
| `blocked` | Too many failed sign-ins from this address. |

A callback that didn't come from this browser's own sign-in changes nothing but the login cookie. So a page that sends its
visitors to `/auth/callback` can't sign them out or block them.

**Limits**: 10 sign-ins started a minute from one address and 600 overall; 30 codes exchanged with Discord a minute.

**Backoff**: 5 failures (`denied` or `expired`) from one address within 10 minutes block sign-in from it for 15 minutes. Each further
block within 24 hours lasts twice as long, up to 1 hour. A sign-in clears the count, and so does a restart. A block is logged
once, with a hash of the address. An address is an IPv4 address or an IPv6 /64. Someone with many addresses isn't slowed by
this and can keep new sign-ins `busy`; open sessions aren't affected.

**Behind a proxy** the backoff needs the visitors' addresses. With `DASHBOARD_TRUSTED_PROXIES` unset and an `https` base URL
every visitor has the proxy's address, so the backoff is off. The start logs a warning, and the health row is Degraded
(`Trusted proxies not set`). It is Degraded too when a trusted proxy doesn't send the header.

Codes, tokens, the state and cookies never appear in logs or responses.

## Sessions and access

A session is a random token in an HttpOnly cookie; the database holds only its hash. It ends after 24 hours without use,
7 days after sign-in, and at sign-out. A page refreshing itself isn't use, so a tab left alone is signed out.

Access goes by capability ([access.md](access.md)). Signing in and every request need `dashboard.use`, Staff by default.

- **Closed by default.** Each section names the capability that views it, and each route may need one more. A section the
  viewer can't open isn't in the navigation. A refusal is `403` `missing_capability`.
- **What the viewer holds** is worked out for each request from the member as last read from Discord. That is read again when it is more than 5
  minutes old, and before a change when it is more than 30 seconds old. A changed grant applies at the next request.
- **Someone who lost `dashboard.use`** loses every session (`401` `revoked`).
- **While Discord can't be reached** requests that need a new check are refused (`503` `discord_unavailable`), and the session stays.
- **A member who is timed out** can read but change nothing.

Every change must come from the dashboard's own origin and carry the session's token (`X-CSRF-Token`); otherwise it is
`403` `csrf`. The server sends no CORS headers.

**Rate limits** ([ADR 0013](adr/0013-dashboard-history-and-actions.md) §3): each member has 240 reads, 30 changes and 600 file downloads
a minute. Past that it is `429` with `Retry-After`. Sign-out isn't limited.

## The app

- **Navigation**: Overview; the features, each with its mode unless it is On; then General, Access, Shadow log and Audit. It
  lists only what the viewer can open. A page they can't open says "Page unavailable".
- **Overview** (`dashboard.health`): what needs attention first, each problem with where to fix it; then every feature with its
  mode, its state and its main figures; then the core services. A permission the bot lacks names the role to turn it on in,
  and the row goes by itself once it is. Without `dashboard.health` it shows
  the features with their modes only.
- **Lists** are newest first, with **Load more** at the end. Filters are in the address, so a filtered page can be shared and
  the back button works. A search that would read too much says "Too broad. Narrow the search."
- **Failures** show the server's message, with Retry.
- **Theme**: Dark, Light or Auto; dark by default, kept in the browser.
- **Phones** get the same pages. Tables become cards, and touch targets are at least 44 px.

### Search

One search for everything the dashboard opens ([ADR 0032](adr/0032-feature-pages.md) §10): the box in the menu, the icon in the
top bar where the menu isn't shown, **/** outside a field, or Ctrl or Cmd+**K** anywhere, but not over another dialog.

| Kind | What | For |
|---|---|---|
| Pages | the features and their tabs, General's tabs, Overview, Access, Shadow log, Audit | who can open them |
| Settings | settings and lists of members | `settings.view` |
| Access | groups and permissions | `dashboard.use` |
| Members | a name in the server, a person who left, a pasted ID (`/api/members`) | `dashboard.use` |

- Every word typed has to start a word of the entry: of its label, the other words for it, its choices, columns and key, its help, or,
  beside one of those, its place ("tags cooldown"). Case, accents and punctuation don't count, and small words ("how do I …") only
  alone. When nothing matches, a plural finds what its singular does. The best match is first in its kind.
- A result says where it is and, unless it is On, its feature's mode. A setting that is hidden names the choice that hides it, where
  the link lands.
- What tags, messages, cases or issues say isn't found here: their pages have their own search.
- **Other words**: `search` of a settings field, a feature and a scope, texts of the catalog; a tab's are in the dashboard's
  strings ([translating.md](translating.md#other-words-for-the-search)). A new setting is found by its texts without more work.

### Live pages

Every page refreshes itself ([ADR 0029](adr/0029-live-dashboard.md)). What is shown changes in place, without moving the
focus, closing a dialog or touching [unsaved edits](#changed-elsewhere). Most of it is asked for every 10 seconds, what seldom
changes less often ([development.md](development.md#polling)).

- A page in a hidden tab asks nothing until it is visible again.
- A failed refresh keeps what the page has. Only the overview says so: it never shows **All OK** from an old answer.
- **Lists newest first** never move what someone reads. New rows go in on top while nobody reads; else a button at the top says
  **3 new**. Tags and auto responses change in place.
- When the server has a newer build of the app, open pages say **New version** with **Reload** and stop refreshing.

## Settings API

Settings are saved through the same store as `kei-kun settings`, with the same rules
([configuration.md](configuration.md)):

- **A save applies at once**, from the module's next event. The exceptions are the modes, and a module that has been down since the start because its settings
  were invalid: those need a restart.
- **A save is a revision** with its author, kept in the [history](#settings-history). Saving what is already there saves nothing.
- **A change names the revision it was made on.** When someone saved since, it is `409` `conflict` and nothing is
  saved.
- **A group that wouldn't be valid** is `422`, with every problem at its field.
- **A change made with `kei-kun settings`** applies at once too ([configuration.md](configuration.md#settings-cli)).

Every viewer with `settings.view` sees the values. A change needs `settings.<group>`, and a **protected** setting
`settings.protected` too (the owner and Administrators by default). Protected are all of `shared` and
all of `modlog` but `message_cache_ttl` (so nobody can send the log elsewhere or turn it off), `antispam`'s
`duplicate_*` settings, `honeypot_channel`, `honeypot_action` and `honeypot_delete_messages`, `extensions.repositories` and `mod.saved_commands`. The last
also needs the capability of each action a saved command can take: `mod.warn`, `mod.timeout` and `mod.kick`.

The group `access` isn't served here, so a settings capability never changes who holds what.

**Channels the viewer can't see** are left out of every picker and shown as their bare ID, never by name. The owner and
Administrators see all. Others see a channel when they have View Channel on it. A public thread goes by its parent;
a private one is seen only by those who may also manage threads there.

## Settings history

Every save is kept as a revision, with who, when, how and each changed setting before and after. The Audit page's **Settings** tab
shows them (`settings.view`), and **History** over each form opens it for that group. The `access` group has its own history on the
[Access page](#access-page).

**Restore** on a revision fills its values into the form as unsaved changes. Nothing is saved until **Save**, an ordinary
change with the same checks.

- A setting the revision didn't hold goes back to its default. A value that is no longer valid is filled in, and Save names the problem.
- "Not restored" lists what can't come back: settings that no longer exist, and protected ones for a viewer who may
  not change them.
- It needs `settings.<group>`. The modes and issue filing have no Restore.

## Feature pages

Every feature has one page, `/m/<module>` ([ADR 0032](adr/0032-feature-pages.md) §1), for whoever may open one of its tabs
or has `settings.view`. The header has its name and mode. Under it is what the feature still needs, each with a link to where that is set.

| Feature | Tabs (besides Settings and Shadow log) |
|---|---|
| Moderation | Cases, Active, Channels |
| Anti-spam | Honeypot hits |
| Logging | Messages |
| GitHub | Issues, Filing, Fixes |
| Tags | Tags, Import |
| Auto responses | Rules, Import |
| Sticky messages | Stickies |
| Bot messages | Sent |
| Status updates | Up, Drafts, Ended |
| Levels | Leaderboard, Rewards, Cards, Import |
| Emoji | Emoji, Vote |
| Welcome, Extension lookup, Extension announcements, Reports, Quotes, Starboard | none |

**Settings** needs `settings.view`. **Shadow log** needs `shadowlog.view` and is there while the feature, or a part of it, is
in Shadow.

While a feature is Off, Tags, Auto responses, Sticky messages, Status updates and Levels keep their tabs, so their content can be prepared.
The others have only Settings, and besides it GitHub's Filing and Anti-spam's Honeypot hits. Settings that belong to a tab that isn't there
are on the Settings tab meanwhile.

### Modes and the restart

The header's switch offers Off, Shadow (where the feature has it) and On ([ADR 0020](adr/0020-module-modes.md) §5). It needs
`dashboard.features`, the owner's and Administrators' by default. A pick is saved at once and applies at the next restart.

**Restart required** lists each waiting change ("Anti-spam: Off → Shadow"), with **Restart** behind a confirmation. The bot
shuts down normally, exits with status 75, and Docker starts it again ([operations.md](operations.md#restart)). The button is
there only when `RESTART_POLICY` says that Docker will; otherwise it says "Restart the container to apply." A restart is refused in the first
minute after a start.

A saved mode that can't be read turns only its feature Off. The Overview lists it with **Reset**.

## Settings pages

A feature's settings are its page's Settings tab; those of no feature are under **General**. A few stand on the tab they are
about. The form is generated from the settings themselves, so the app has no rules of its own.

- **Each setting** shows its name, help, input, default, and **Reset** when it isn't at its default. **Show setting IDs** adds the
  keys the CLI uses.
- **Settings that depend on another** show only while it has the choice they count with. Hidden ones keep their value.
- **Protected** settings are marked. One the viewer can't change is shown without an input.
- **Lists of members** ([access.md](access.md#scopes-on-settings-pages)) stand beside the settings they go with, and are saved
  with them.
- **Saving**: changes collect in a bar at the bottom, with **Discard** and **Save**. Problems show at their field.
  [Leaving](#unsaved-changes) with unsaved changes asks first.
- **Conflict**: when the group was saved elsewhere, **Reload** shows the new revision with the unsaved changes still applied. A setting
  both changed offers **Use theirs**.
- **Previews**: the honeypot notice's card under its switch, following unsaved changes, and the bot's description as Discord has it now.

## Unsaved changes

Settings pages, the pages of a tag, an auto response, a sticky, a bot message and a status update, new ones included, and the level cards ask before they are
left with unsaved changes: by a link (**Cancel** of a page is one), the browser's Back or signing out. **Save** goes on once everything is
saved, **Discard** without the changes, **Stay** keeps both. Closing or reloading the tab gets the browser's own question. A change taken
back by hand is none.

While something is unsaved the page also stays when the viewer loses the right to change it ("Read-only", without Save) or the feature is
switched Off.

## Changed elsewhere

Every form keeps what was typed until it is saved or dropped; no refresh changes it. A save names the version it started
from, and the server refuses it when someone else saved since.

As soon as the page knows of a newer version, the form says "Changed elsewhere", and Save is off until **Discard and
reload**. Settings pages and the level cards keep the changes instead. Something deleted meanwhile says "Deleted".

On the Access page each grant and group counts on its own, on a settings page each list of members, and each feature's mode: only a change
to the one being edited stops its save. How a form is built on this is in [development.md](development.md#edit-forms).

## Access page

`/access` shows who may do what, for everyone with `dashboard.use` ([access.md](access.md#the-access-page)).

- A change to a list of members needs that list's editor. Everything else needs `access.manage`.
- A change is saved only if the whole result is valid and keeps every record. A record the bot would ignore is refused.
- Only roles the server has can be added.
- A save posts to the mod log. The page shows its own history.
- **Member check** says what one member may do and why, as Discord has them now.

## Member page

`/members/<id>` ([ADR 0013](adr/0013-dashboard-history-and-actions.md) §8) is one person's history, members and people who left alike. It
needs `dashboard.use`, and is made of the panels of the sections the viewer has: names and timeline and the newest messages
from Logging, cases, what is active and the actions from Moderation, honeypot hits, levels, and GitHub issues. Each loads and fails on its own.

In the timeline a kick or a ban hides the leave that goes with it. Its case is the nearest one within 60 seconds with that action
([logging.md](logging.md#member-history)).

### Delete data

**Delete data** in the header, for holders of `dashboard.member_data` (Administrators by default), deletes what the bot
keeps about the person: members, people who left, and anyone whose ID opens the page. It asks first, and can't be
undone. **Moderation history too**, off at first, also deletes the cases, kicks and bans, honeypot hits and filing block. It works whatever the features'
modes, and a second time does no harm.

| | What |
|---|---|
| Deleted | XP and its changes; the [quotes](quotes.md#privacy) of them from the last year, in Discord too (an older one goes with its *Remove* button); cached, deleted and edited messages, and the copies of their files; joins, leaves and names; shadow log entries that name them, whole, also those about others too; ended temporary bans' schedules; the emoji they [suggested](emoji.md#suggestions), but for one in a [vote](emoji.md#votes) that isn't over, which only loses their ID; their issue draft, and issues that weren't filed (one waiting is never sent); dashboard sessions and sign-ins |
| Emptied of them | the quotes they made of others; their messages and the quotes of them on the [starboard](starboard.md#privacy), whose posts are deleted within a minute (while it is Off, when it next runs); kicks, bans and unbans in the timeline (their names; who did it and why stays); issues they filed (the issue's number stays, **Deleted member**); whom an issue's notice pings; purges of their messages; their ID in the audit trail's summaries |
| With **Moderation history too** | cases, the timeline's kicks, bans and unbans, honeypot hits (the honeypot's ban count falls with them), filing block |
| Stays | that they refuse [quotes](quotes.md#privacy), or others could quote them again; a temporary ban in force, with its case and those of their other bans, until it ends: delete again after; what they did as staff; what others wrote about them; the audit row of the deletion, with their ID |
| Out of reach | the bot's posts in log channels and [reports](reports.md#privacy), issues on GitHub and the bot's list of them, [backups](operations.md#backups), the container's log (honeypot and spam hits quote the message); level roles in Discord |

Someone still in the server starts again from nothing with their next message. A file being copied during the deletion is
deleted by Logging's next hourly purge.

## Moderation

The pages of `mod`, for holders of `mod.cases.view`:

- **Cases** lists the cases, with filters for member, moderator, action, source, running timeouts and dates, and a search in
  the reasons. A search shorter than 3 letters needs a member, or a range of at most 90 days ([cases.md](cases.md#searching-cases)).
- **A case** shows everything it holds. **Edit reason** needs `mod.cases.edit`.
- **Active** lists what ends by itself: timeouts, temporary bans and locked channels.
- **Channels** lists the channels with their slowmode and lock, and what the viewer may do there: purge, slowmode, lock, and a lockdown for the
  whole server ([channels.md](channels.md)). **History** lists what was done.

**Actions** about a person are on the member page and on a case. Each has the capability of its command.

- **An action is its command.** It runs the same checks and the same steps ([commands.md](commands.md#moderation-actions)). Its case
  has the source `dashboard` and the viewer as its moderator.
- **The viewer and the person are read from Discord** for each action about a person, never from the session. If Discord
  can't answer, nothing is done.
- **An action sent twice is done once.** Each press has its own random ID, and the bot remembers the newest 256 until it
  restarts. The second request gets the first one's answer.
- **When Discord gives no clear answer** the dialog says so and can't be sent again: the action may have happened. Look first.
- **A channel the viewer can't see** is left out of every list, and `404` by its ID. A deleted channel's lock is shown to the owner
  and Administrators only.
- **Every action** is in the [audit trail](#audit-trail), with those Discord refused.

## Messages API

The Messages tab shows the recorded deletes and edits ([logging.md](logging.md#message-log)) of **every logged channel, private
ones included**, to every holder of `modlog.messages`.

- **To keep a channel out**, add it to `modlog.ignored_channels` ([ADR 0013](adr/0013-dashboard-history-and-actions.md) §4). It is
  then not recorded, and its older rows are hidden, its threads' too. If it is taken off the list they show again, until the
  retention deletes them. The log channels are hidden the same way.
- **Nothing older than `message_log_ttl`** is shown, also when it isn't deleted yet.
- **Range**: without dates the list covers 7 days. With a search it covers at most 31.
- **Files**: the bot's copy of a file is served only while the list would show an entry with it. Images and videos, told by their bytes,
  open in the page. Everything else is only a download. Holders of `modlog.files.remove` (Administrators by default) can
  delete a file for good: every copy goes, whoever posted it, and its content is never copied again.

## Other features

What each page shows, who may use it and its errors are on the feature's page: [anti-spam](antispam.md#hits-on-the-dashboard),
[shadow log](shadowlog.md), [tags](tags.md#dashboard), [auto responses](autoresp.md#dashboard), [sticky messages](sticky.md#dashboard),
[bot messages](botmsg.md#dashboard), [status updates](updates.md#dashboard), [levels](levels.md#dashboard), [emoji](emoji.md#dashboard), [issue filing](filing.md), [filed issues](filing.md#staff)
and [fixes](github.md#fixed-replies).

### Text fields

Every field whose text the bot posts works the same way.

- What is typed is what is stored. The limit counts all of it and never cuts it; the form refuses instead.
- **Emoji**: a button with a search, or `:` and two letters in the text. The server's own emoji are offered only where Discord
  shows them, so not in an embed's author and footer, nor in reasons or the bot's status.
- **`@` and `#`** with a letter list roles and channels. A role's mention never pings.
- **Placeholders**: the `{ }` button, or a typed `{`, lists those the field fills, with what each becomes. One that isn't known there is
  named under the field: "Sent as written: {usr}".

### Embeds

Tags, sticky messages and bot messages share an embed editor and a preview. The parts that are empty are folded. What a save would drop
can't be saved: an icon without its text, or a title link without a title. The preview is drawn from parsed text, never as HTML,
and its links are `http` or `https` only.

## Privacy page

`GET /privacy` is the bot's privacy policy for its members ([ADR 0036](adr/0036-privacy-page.md)): a public page without JavaScript,
in the reader's language, cached for 5 minutes. It is there once General has a contact (*Privacy page*,
[configuration.md](configuration.md#privacy-page)); until then it is `404`, as in setup mode. With it come a link on the sign-in page and under *Sign out*, and its address
under the contact, to copy for the Developer Portal ([setup.md](setup.md#discord-application)).

- **It says what is true now**: what each feature that is on reads, what is kept and why, and for how long, from the settings in force.
  A feature that is off is listed with what it still holds, and that it is then deleted only when asked for; public GitHub issues not even then.
- **It doesn't say** which channels or roles are set up, how many members there are, or who the staff are.
- **Who runs the bot** answers what comes in at the contact. [Delete data](#delete-data) deletes one member's data;
  there is no button to see it. How long
  [backups](operations.md#backups) and the container's log are kept is theirs to decide and to say.
- The database being slow or down is a `500`: the page never guesses.

## Audit trail

Every change made on the dashboard, every sign-in, refused sign-in and sign-out writes a row: the member, the route, the result and a
one-line summary. A change made over the CLI's socket ([ADR 0043](adr/0043-local-api.md)) is marked `CLI`. Refused changes count too, except those over the rate limit. Rows are kept, except as [Delete
data](#delete-data) says. A row that can't be written is logged and turns the health row Degraded for 5 minutes; the change
itself stands.

A summary is written in the server's language at that time and isn't translated later.

The Audit page has a tab for each kind, for who may see it: **Dashboard** (`dashboard.audit`), **Settings** (`settings.view`, the
[settings history](#settings-history)) and **Server link** (`dashboard.setup`: every server the bot was bound to). On the first, a row can fall just outside a date
filter when its time and its order in the log differ.

## Limits

| Limit | Default | Per route |
|---|---|---|
| Request body | 64 KB (`413` `too_large`) | `RawOpts.BodyLimit` |
| Request context | 15 s (`503` `timeout` when a handler returns the deadline, or a shutdown ended its work) | `Router.Within`, `RawOpts.Timeout` |
| Reading the request | 15 s (`http.Server` `ReadTimeout`; headers 5 s, at most 16 KB) | the same |
| Writing the response | 30 s (`http.Server` `WriteTimeout`) | the same, plus 5 s |
| Shutdown | 5 s for requests in flight, then their connections close | none |
| Requests per signed-in member | 240 reads and 30 changes a minute ([rate limits](#sessions-and-access)) | `RawOpts.Files`: 600 file downloads a minute instead of reads |

## Health and failures

The `dashboard` row in `/status` is OK or Degraded, never Down, so the dashboard never takes the
bot's health check down and moderation never depends on it. It is Degraded when:

- it isn't serving: the port is in use or the server failed (the bot retries with backoff);
- the app isn't built: `DASHBOARD_WEB_DIR` has no `index.html` (the log names the directory). The
  API still runs and every page answers `503` "Dashboard not built." A build placed there later is
  served without a restart;
- an audit row failed to write in the last 5 minutes;
- the CLI's socket isn't served: its directory isn't the bot's own, or another bot answers on it (the bot retries with backoff);
- a sign-in or access check failed on Discord's side in the last 5 minutes.

Without `DASHBOARD_BASE_URL` only the audit and the socket count, and there is no figure. Its figure is *Sessions*, the live ones (up to 1000, then `1000+`; not in setup mode). The listen
address and an error's text are in the log.

## Checking it by hand

Before a dashboard release, against a test server and a real application, once through
`make dev-web` and once through the built directory (`make web-build`,
`DASHBOARD_WEB_DIR=$PWD/web/dist`):

1. Sign in as staff, as an Administrator and as a member without `dashboard.use` ("No dashboard access"); cancel
   Discord's consent screen ("Sign-in canceled"); sign out.
2. Open the overview and a section on a phone-sized window and a desktop one; switch the theme.
3. On every screen the browser console shows no Content Security Policy violation.
4. `curl -I <base URL>/` and `curl -I <base URL>/api/me` show the headers above.
5. Unbound (an empty database), with Public Bot on: the screen shows "Public Bot on"; turned off:
   "Bot not added", whose Add to server binds the test server and the screen turns into the
   sign-in on its own.
6. With the bot removed from the test server: the sign-in screen shows "Bot not in the server";
   Add to server adds it and the screen turns into the sign-in on its own. Remove a permission
   from the bot's role: the overview names it and the role; turn it on again and the row goes on its own.
