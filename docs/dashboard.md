# Dashboard

The staff dashboard is a web app served by the bot's own process: a JSON API in Go and a
single-page app built into a directory of the image
([ADR 0006](adr/0006-dashboard-web-foundation.md)). It is being built in slices; this page grows
with them.

Status: the server runs (headers, host check, static files, the API's routing and error envelope),
with Discord sign-in, sessions, access rechecks, CSRF protection, the audit trail and the app's
shell (sign-in screen, navigation, overview), first-time setup (adding the bot to the server
from the sign-in screen) and the settings pages.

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

The bot can be added to its server from the dashboard; `kei-kun invite`
([setup.md](setup.md#permissions)) is the command-line alternative.

1. Start the bot with `DISCORD_TOKEN` and the dashboard configured (above). With no server bound
   it runs in setup mode ([setup.md](setup.md#first-start)) and serves the [setup
   variant](#setup-mode) on the same address; once a server binds, the full dashboard takes the
   address over. A bound bot that isn't in its server stays up: it logs one warning with the invite
   link and registers its commands once it is added.
2. Open the dashboard. Signed out, the screen shows the setup state ([The app](#the-app)):
   unbound, "Bot not added" with **Add to server**, or "Public Bot on" without it while Public Bot
   is on; bound, "Bot not in the server" with **Add to server**.
3. **Add to server** opens Discord's authorization page in a new tab, with the permissions the
   modules need: unbound, the setup link, where the server is picked (Public Bot must be off; only
   the application's owner or team can add it); bound, for that server only, as a member with
   *Manage Server*.
4. The screen checks every 5 seconds. Once the server binds it reads "Bot connecting" until the
   full dashboard answers, then turns into the sign-in, without a reload. Sign in.

Sign-in needs the bot in the server because the access check reads the member through the bot.
Whether the bot is in the server comes from its gateway caches. Until the gateway's first READY
it isn't known: the screen reads "Bot connecting" and checks every 5 seconds. While the server
is loading or unavailable in an outage the bot counts as in. A READY after a new connection
that no longer lists the server, or its removal, counts as out.

### Setup mode

While no server is bound the dashboard runs as its setup variant: the built app, `/favicon.png`,
`/api/setup` and `/api/brand` as below, with the same headers, host check and per-address limits. Every other
`/api/…` path is `401` `unauthenticated` (a session cookie the browser still sends is cleared);
`/auth/login` and `/auth/callback` clear the login cookie and redirect to `/`. No sessions, no
sweep, no Discord sign-in. Once a server binds, the setup server stops (up to 5 s) and the full
dashboard listens on the same address; a port still in use is retried with backoff. From the
bind until the setup server stops, `/api/setup` reports `known` false (no setup link) and the
screen reads "Bot connecting". A check in between fails, and the app keeps its last answer.

## What it serves

| Path | What |
|---|---|
| `/api/me` | The signed-in member (ID, name, avatar, whether they are an Administrator or the owner, for display), `caps` (the capabilities they hold, sorted; [access.md](access.md)), the session's CSRF token, and the sections they may view in navigation order (each with its title, rendered in the request's `Accept-Language`, and `cap`, its view capability), `features`, the features the viewer sees in the menu's order (each `name`, `title`, its running `mode` and `group`, its settings group, `""` none, and `search`, other words the [search](#search) finds it by), and `app`, a hash of the built `index.html` (`""` while the app isn't built; [Live pages](#live-pages)). Any live session. |
| `/api/status` | What `/status` shows (below); `dashboard.health`. |
| `/api/audit` | The audit trail, a list (below, [Audit trail](#audit-trail)); `dashboard.audit`. |
| `/api/binding` | The binding log, a list; `dashboard.setup`, the owner and Administrators by default. |
| `/api/members` | The member search (below); `dashboard.use`. |
| `/api/members/{user}/delete-data` | `POST`, `dashboard.member_data`: deletes what the bot keeps about a member ([below](#delete-data)). |
| `/api/emoji` | The server's emoji the bot can use, by name, for the [text fields](#text-fields): `emoji` (each `id`, `name`, `animated`), those available and not limited to roles the bot lacks; `dashboard.use`. Listed over Discord's REST API at most once a minute for everyone together, as the bot caches no emoji ([ADR 0022](adr/0022-emoji.md)); a failure answers with the last list, or `503` `discord_unavailable` without one. Works with the Emoji module Off. |
| `/api/logout` | `POST`: ends the session and clears its cookie. |
| `/api/setup`, `/api/brand` | The only API routes without a session (below). |
| `/api/modules` | `GET`, `settings.view`: what the [feature pages](#feature-pages) say about modes: `version` (the `modules` group's revision, for a save), `features` (each `name`, `label`, `modes`, `running`, `stored`, `problems` as in `/api/status`, `silent` (each `key`, `name`, `label`), and `offNote` and `onNote`: what Off leaves behind and what On does, in the request's locale, `""` none), `problems` (saved modes that don't read, each `key` and `text`) and `restart` (`available`, `startedAt`). |
| `/api/restart` | `POST`, `dashboard.features`: restarts the bot ([below](#modes-and-the-restart)). |
| `/api/access`, `/api/access/check/{user}`, `/api/access/history` | The [Access page](#access-page)'s, under `dashboard.use`. |
| `/api/m/<section>/…` | Each section's endpoints; `/api/m/settings/…` is the [settings API](#settings-api), `/api/m/modlog/…` the [Messages API](#messages-api), `/api/m/mod/…` the [Moderation](#moderation) section's, `/api/m/antispam/…` [Anti-spam](#anti-spam)'s. |
| `/api/…` | The JSON API: every route but `/api/setup` and `/api/brand` needs a session holding `dashboard.use`, and the capabilities of its section and route ([Sessions and access](#sessions-and-access)). Failures use one envelope, `{"error": {"code", "message", "fields": [{"field", "code", "message"}], "data"}}` (`data` only where a route says, such as a settings conflict): `code` is stable, `message` is text rendered by the server in the request's `Accept-Language` (its first shipped locale, else the server language `shared.locale`, else English; English is the only shipped locale for now), shown by the app as it is, and may be reworded. Internal errors add a request ID. |
| `/auth/login`, `/auth/callback` | Discord sign-in (below). |
| `/favicon.png` | `302` to the bot's avatar on Discord's CDN at 64 px; Discord's default avatar without one, or before the bot's user is known. Cached 5 minutes once known. |
| `/privacy` | The bot's [privacy page](#privacy-page): HTML, public. `404` without a contact. |
| anything else | The built app from `DASHBOARD_WEB_DIR`. Paths that aren't files get `index.html`, so the app's own router takes them. Refusals outside `/api` (not found, method not allowed, invalid path, not built, unknown host, an internal error with its request ID) are one line of plain text, rendered in the request's `Accept-Language` as the envelope's `message` is. |

**`/api/status`**: version, start time, the gateway's state and latency, and `modules`, each module's
health row ([ADR 0003](adr/0003-module-architecture.md)), every text rendered in the request's language and
every row whole for every viewer:

- `module`, `label`, `mode` (`off`, `shadow` or `on`; `""` for a core service), `group` (its settings
  group, `""` none), `state` (`ok`, `degraded`, `down`) and `host`, the host's counters;
- `problems`: `{"state", "subject", "text", "retry", "fix"}`: what it is about (a value, or `null`),
  the next try (a time, or `null`), and where to fix it: `{"invite", "join"}`, the invite link (`join`:
  it adds the bot to the server), or `{"group", "key", "title"}`, a settings group, its key (`""`: the
  group) and its title; `null` none;
- `silent`: the inner switches that keep a running feature silent, each `{"key", "label"}`: the setting
  key, `github.hints`, and its silent state as the settings name it, "Issue hints: Shadow";
- `groups`: its figures, `{"title", "state", "figures": [{"label", "value", "headline"}]}`; `title` is
  `null` for the module's own;
- `queues`: `{"label", "waiting", "max", "bytes", "oldestAt", "dropped", "droppedProtected", "failed",
  "expired"}`; `max` `0`: no single bound; the counters are since the start.

A **value** is `{"text"}`, with `at` for a time (`text` is then `""`), `url` for a link, and `n` and
`of` for a ratio. Channels, roles and members are named from the bot's caches; one the cache lacks reads
"Unknown channel 123".

**`/api/members?q=`**: finds people for the [search](#search) and every member filter, never a
full list: `{"items": [Person, …]}`, at most 25, each person once, in this order:

1. **an ID**: a `q` of 17 to 19 digits without a leading zero and at most 2⁶³−1, bare or as a
   pasted mention (`<@id>`, `<@!id>`), names that person, in the server or not: from the member
   cache, else the names the bot last recorded for them, else Discord (`GET /users/{id}`), else
   unnamed, so anyone a case names can be opened. An ID nobody knows still gives a row, named
   `""` and `left`: the app shows the bare ID, and its member page has no history;
2. **in the server**: members whose username, global name or nickname contains `q`, those where
   one starts with it first; within each, the shorter name first. Both sides are compared
   normalised: format characters dropped, NFKC (fullwidth and mathematical letters become plain
   ones), case folded, accents on Latin, Greek and Cyrillic letters stripped, punctuation and
   spaces reduced to single spaces. So `cafe` finds `Café` and `ＣＡＦＥ`; Cyrillic letters that
   look Latin stay Cyrillic. A `q` with no letters or digits finds no member. Any `q` length; the
   member cache is scanned in place;
3. **left**: people who left, by their last-known names, when `q` has three characters or more
   and, folded, a run of three letters or digits (`a b` searches no one: the trigram index would
   be read whole), minus anyone in the member cache. A search of them past the read timeout is
   logged at info and left out: the answer is the tiers before it.

`q` is trimmed and 1 to 100 characters without control characters; missing, empty, longer,
repeated, with a control character or with another parameter beside it is `400` `bad_request`.

A **`Person`** is `{"id", "name", "avatar", "left"}`: `name` the nickname, else the global name,
else the username, `""` when unknown (the app shows the ID); `avatar` the path on Discord's CDN
without the extension (a server avatar first), `""` for the default; `left` set when the person
isn't in the member cache. The `people` resolver behind the search (and, with the history pages,
the `people` map of each list page) names a person from the member cache, then a name the row
recorded, then earlier lookups, then Discord: at most 10 lookups a request, each person looked up
once at a time, and a request waits at most 1 s for them; anyone still unknown comes back
unnamed. Discord lookups go one at a time (disgo queues every `GET /users/{id}` on one rate-limit
bucket), so a burst of unknown people names a few per second; a lookup a request stopped waiting
for still finishes, within 10 s, and the next request finds its answer. At most 32 lookups wait
at once; past that, people come back unnamed at once. When Discord answers 429, or its bucket
won't reset within a lookup's 10 s, no lookup starts for 5 s. Lookups are remembered (5,000 people): a
found user and Discord's Unknown User for an hour, another failure for a minute.

**`/api/setup`**: `{"known": bool, "bound": bool, "publicBot": bool, "inServer": bool,
"inviteUrl"?: string}`.

| Mode | `known` | `bound` | `publicBot` | `inServer` | `inviteUrl` |
|---|---|---|---|---|---|
| setup | READY seen and an application check answered | false | the last check's Public Bot | false | the setup link, only while known and Public Bot off |
| bound | READY seen | true | false (not checked) | from the caches; false while not known | the server's link, only while known and out |

At most 60 requests a minute from one address (an IPv6 address counts as its /64), else `429`
`rate_limited` with `Retry-After`; no overall limit, as the route only reads state in memory. The
setup link holds the application ID and the permissions: with Public Bot off only the
application's owner or team can use it, and while Public Bot is on it isn't served. The bound
link adds the server ID; Discord lets only a member with *Manage Server* on that server use it.

**`/api/brand`**: the bot's own Discord user, `{"known", "id", "name", "avatar",
"discriminator", "privacy"}`: `name` is the global name, else the username; `avatar` the hash, `""` without
one. Read from the gateway's cache on every call, so a new name or avatar shows without a
restart; before READY from one `GET /users/@me` at start. `known` is false until either answers. `privacy` is whether there is a [privacy page](#privacy-page) to link to.
Limited like `/api/setup`, with its own count.

Every response the dashboard writes carries a Content Security Policy without inline script,
`nosniff`, frame and referrer restrictions, and HSTS with an `https` base URL (the HTTP server's
own answers to malformed requests don't). API, sign-in and error responses are never cached; hashed
files under `/assets/` are cached for a year; `index.html` and other files are revalidated by
`ETag`.

## Discord sign-in

Sign-in is Discord OAuth2 (authorization code with PKCE, scope `identify`) for the bot's own
application: the client ID is the application ID, the secret comes from
`DASHBOARD_CLIENT_SECRET`.

**Developer Portal**: under the application's *OAuth2* page, add each origin's callback as a
redirect URI, exactly `<DASHBOARD_BASE_URL>/auth/callback`:

| Run | Redirect URI |
|---|---|
| Built app, local | `http://localhost:8080/auth/callback` |
| Vite dev server (`make dev-web`) | `http://localhost:5173/auth/callback` |
| Published | `https://<public host>/auth/callback` |

The same page shows the client secret (*Reset Secret* issues a new one).

**Flow**: `/auth/login?next=<path>` redirects to Discord's consent screen (skipped for a user who
has authorized before); Discord redirects to `/auth/callback`, which reads who the user is, checks
access, and lands on `next` with a new session. `next` is kept only as a path on the dashboard
outside `/api` and `/auth` (else `/`). Nothing is stored before the callback: the login's state
travels in an encrypted HttpOnly cookie (`__Host-kei_login`, `kei_login` on `http`) for 10 minutes,
under a key the process draws at start. Discord's token is used once, to read the user ID, and
dropped. A callback that doesn't sign in lands on the app's sign-in screen, `/?signin=<outcome>`:

| Outcome | When |
|---|---|
| `cancelled` | The user cancelled on Discord. |
| `expired` | The login is older than 10 minutes, started before a restart or in another tab since, from another browser, altered, used once already, or Discord refused its code. |
| `denied` | No access (below): not a member, membership screening pending, or no `dashboard.use`. |
| `busy` | A sign-in limit was reached (below), or Discord rate-limited the sign-in. |
| `unavailable` | Discord failed, couldn't be reached, or answered with an error other than a cancel; the health row turns Degraded when it failed. A client secret Discord refuses lands here too, logged at error. |
| `blocked` | Too many failed sign-ins from this address (below). |

A callback that doesn't sign in also ends the session the browser still had, once its login
cookie opened and held the state (this browser started that sign-in). A callback without the
login cookie, with a tampered one or another state, or from a blocked address only clears the
login cookie: a page that sends its visitors to `/auth/callback` can't sign them out.

**Limits**: at most 10 sign-ins started per minute from one address and 60 overall, and at
most 30 codes exchanged with Discord per minute overall; each login cookie reaches Discord once.

**Backoff**: 5 failed callbacks from one address within 10 minutes block sign-in from it for 15
minutes: `/auth/login` and `/auth/callback` land on `blocked` without reaching Discord, counting
against the limits or ending the browser's session. Each further block within 24 hours of the
last one's end doubles, up to 1 hour. A failure is a callback whose login cookie opened and held
the state and that still ended `denied` or `expired` (a reused state, a missing code, a code
Discord refused). These never count:

- `cancelled`, `busy` and `unavailable`;
- callbacks without the login cookie, with a tampered one or another state, so a page that
  points images or links at `/auth/callback` can't block its visitors;
- requests whose `Sec-Fetch-Dest` is present and not `document` (images, scripts, frames);
- a loopback or private peer whose address no trusted proxy's header replaced: it stands for
  whoever is behind it;
- a trusted proxy's request with the header missing or malformed (it keeps the proxy's address);
  this is logged at warn at most every 5 minutes and turns the health row Degraded
  (`The proxy doesn't send visitors' addresses`) for 5 minutes.

A sign-in drops the address's failures; its block history stays for the doubling. Callbacks
already past the check when a block starts still finish, so a block can trail the requests in
flight. A block is logged once, at info, with a hash of the address (per process), never the
address itself. The state is kept in memory for up to 4096 addresses, so a restart clears it.

**Behind a proxy**: an https base URL means a TLS-terminating proxy in front (the server speaks
plain HTTP). With `DASHBOARD_TRUSTED_PROXIES` unset every client then has the proxy's address,
so the backoff is off: start logs a warning and the health row is Degraded (`Trusted proxies
not set`). The per-address start limit still holds for all clients together.

An address is an IPv4 address or an IPv6 /64; IPv4-mapped, IPv4-compatible and NAT64
(`64:ff9b::/96`) addresses count as their IPv4 address. Known limits: someone with many
addresses (several /64s, a botnet) isn't slowed by the backoff, and can keep new sign-ins `busy`
minute after minute through the overall limits; sessions already open are unaffected.

Codes, tokens, the state and cookies never appear in logs or responses.

## The app

- **Name and logo**: the bot's name and avatar from `/api/brand` on the sign-in and setup screens
  and in the sidebar (on phones also in the header), and as the page title; its initial while the
  image loads or fails, "Dashboard" until the bot is known. Checked every 5 seconds until then,
  then every 5 minutes; the last answer is kept in the browser and shown at once on the next load.
- **Setup state**, signed out, from `/api/setup`; the sign-in only in the last row:

  | `/api/setup` | Screen |
  |---|---|
  | not known | "Bot connecting" |
  | unbound, Public Bot on | "Public Bot on", "Turn off Public Bot in the Developer Portal."; no button |
  | unbound | "Bot not added" and **Add to server** (the setup link, in a new tab) |
  | bound, not in the server | "Bot not in the server" and **Add to server** (the invite link, in a new tab) |
  | bound, in the server | the sign-in screen |

  The link is never shown as text. The title is a polite live region, so a change is announced;
  on the swap to the sign-in, focus moves to the sign-in button when it was on Add to server, else
  to the title. Checked again every 5 seconds, also while the tab is in the
  background, until the server is bound and the bot is in, then every 30 seconds for a removal.
  From the bind until the full dashboard answers, the screen reads "Bot connecting": the setup
  server reports not known, then checks fail. A failed check keeps the last answer on screen,
  or the sign-in when there is none, and checks again in 5 seconds.
- **Sign-in screen**, whenever there is no session: a button to `/auth/login?next=<the page>`
  (path, query and fragment), and the outcome `/auth/login` or the callback reported in
  `?signin=`, which the app then drops from the address: `denied` "No dashboard access", `cancelled`
  "Sign-in canceled", `expired` "Sign-in expired", `busy` "Too many sign-ins", `unavailable`
  "Discord unavailable", `blocked` "Sign-in blocked. Try again later.". A session revoked while the app is open shows "Access revoked". Any
  `401` from the API returns here and drops every cached response; calls still in flight are
  cancelled.
- **Navigation**, in three groups: Overview; the features (`features` of `/api/me`), each with its
  mode unless it is On and the mode a restart brings; then General, Access, Shadow log and Audit,
  each for who may open it. A feature the viewer can open nothing of isn't listed. A page the
  viewer can't open (not listed, or without its capability) shows "Page unavailable", and a path a
  section doesn't define "Not found". On phones the navigation is a sheet behind the header's
  button and scrolls as a whole; on wider screens the sidebar collapses, and stays collapsed across
  visits.
- **Footer**: the member's avatar and name, an "Admin" badge for the owner and Administrators, the
  theme (Dark, Light, Auto; dark by default, kept in the browser's local storage and applied
  before the first paint), and Sign out.
- **Overview** (`/api/status`, for viewers with `dashboard.health`; others see the features with their
  modes, and what waits for a restart), top to bottom:
  - *Title line*: the gateway and its latency, the uptime, the version.
  - *[Restart required](#modes-and-the-restart)*, and saved modes that don't read, with **Reset**.
  - *Verdict*: what **needs attention** ("2 features need attention", "3 need attention" when it isn't
    features alone), with a row per running module that isn't OK, Down first, then
    what the invite link fixes, then the rest: each problem with what it is about and its next try,
    and where to fix it. **Grant permissions** opens the invite link in a new tab (**Add to server** when
    the bot isn't in it), with a copy button ("Copied" next to it; no button where the browser has no
    clipboard, as on plain `http` off localhost); **GitHub settings** opens the settings at the
    one that fixes it, for viewers with `settings.view`; else **Details** opens the module's details below. The
    invite link is never shown as text. For a bot already in the server, authorizing the link again
    may not update its role (untested, [ADR 0009](adr/0009-required-permissions.md)); a permission that
    still shows missing is granted by editing the bot's role in *Server Settings → Roles*. A gateway
    that isn't connected and a Moderators group without roles are rows here too. With nothing to
    do it says **In Shadow** and names the features, and parts of those that are On, that are only logged, each
    leading to its [shadow log](#shadow-log); else **All OK**, which it doesn't say while a mode waits
    for a restart.
  - *Features*: every feature module in the menu's order, whatever its state: **Off** or
    **Shadow** and the mode a restart brings, its state when not OK, its parts in Shadow ("Issue hints: Shadow"), its headline figures and what
    its queues dropped or failed. The row opens the feature's page; the button on its right opens the details.
  - *Services*: the core services, "10 / 11 OK"; closed at first on a phone.
  - *Details*: the problems, the figures, the queues ("Replies: Idle", or what waits, the oldest and
    the size). Counters show above zero only. Closed under them, *Technical* holds the figures nobody can act on
    here, the host's counters among them. A feature in Shadow, or with a
    part in Shadow, links to its [shadow log](#shadow-log) entries.
- **Search**: a page, a setting, a list of members, a permission or a member, from anywhere, [below](#search).
- **Member page** (`/members/<id>`): one person's history, [below](#member-page). Every person's
  name in the case list and a case, the Messages log and the audit opens it.
- **Moderation** (`/m/mod/cases`): the case list, a case, the locked channels and the channels, [below](#moderation).
- **Anti-spam** (`/m/antispam/hits`): who posted in the honeypot, [below](#anti-spam).
- **Shadow log** (`/m/shadowlog`): what features in Shadow would have done, [below](#shadow-log).
- **A feature** (`/m/<module>`): its mode, its settings and everything else of it in tabs, [below](#feature-pages).
- **General** (`/m/settings/<group>`): the settings of no feature, [below](#settings-pages).
- **Messages** (`/m/modlog/messages`; `/m/modlog` opens it): the [Messages API](#messages-api)
  as a chat log, newest first: a divider per day (again when recorded times run out of order,
  as a bulk delete across midnight can), one header (avatar, name) per run of an author's
  entries no more than 7 minutes apart, and per entry **Deleted** or **Edited**, **Bulk**,
  **Not kept** (once: an entry without an author says it in its header), the channel (a
  thread's under its channel, with the thread's name when the bot's cache holds it), and the
  time (sent and recorded on hover and tap). A deleted entry shows its text; an edit shows one
  word diff of before and after (removed words struck through in red, added ones underlined in
  green, announced as removed and added; a change of whitespace alone shows ↵, · and →), with
  **Before** and **After** to read either whole; over 4,000 characters a side it opens on After
  without a diff, and an uncached edit shows After only. The view an entry is on stays while
  the list grows around it. User, channel and custom emoji mentions the page can name read as
  Discord shows them. Long text starts collapsed (**More**), and open when the search matches
  it. Files: an image whose link is on `cdn.discordapp.com` previews from it, other files link;
  once `expiresAt` has passed, or the image fails to load, the file shows its name, size and
  **Expired**. Each entry has **Jump** (an edit's message) or **Channel** (a delete's), in a new
  tab, and **History** (`?message=`: that message's rows). The search field (`q`, sent on
  Enter), **Both**/**Deleted**/**Edited** and **Filters** (authors through the member picker the
  case list uses, at most 25; channels from the logged ones; From and To days) live in the
  address, the active ones as chips on the row below; an author's name opens their
  [member page](#member-page) and a channel filters the list by it. The search's matches are marked in the text, in any case;
  the server searches the stored text, so a mention matches its `<@id>` form, not the name
  shown. Without From and To the list says "Last 7 days" (the page's `from`: the retention when
  shorter). A search over a range longer than 31 days says "Search: at most 31 days." without
  asking the server; the server's `range_too_long` and `too_broad` messages show as one line,
  without Retry. Ranges are measured in hours on both sides, From's local midnight to the end
  of To's day (or now), so a 31-day range across a clock change is an hour longer or shorter,
  and may be refused.
- **Audit** (`/audit`, last in the navigation): the [audit trail](#audit-trail) in tabs,
  **Dashboard** (`dashboard.audit`), **Settings** (`settings.view`, the [settings
  history](#settings-history)) and **Server link** (`dashboard.setup`; its path goes to Dashboard
  otherwise). A tab the viewer may not open is absent; `/audit` opens the first they may.
- **Lists** (the audit's tabs, the case list, and the history pages to come): newest first,
  **Load more** at the end while there is a next page, a table from `md` up and one card per row
  on phones (Messages is a chat log on both). Filters live
  in the address (`/audit?member=…&failed=true`), so a filtered page can be shared and the back
  button works: **Filters** opens them inline on wide screens and in a sheet on phones, each active
  one shows as a removable chip, and **Clear** removes them all. A date filters once it has stayed
  unchanged for 0.4 s, replacing the address's history entry. Times are relative, the full time
  on hover and on tap. An empty list says "No results."; `422` `too_broad` shows the server's
  "Too broad. Narrow the search."; `429` "Too many requests." with the wait from `Retry-After`;
  anything else the error with Retry.
- **Failures**: the server's message as it is, with the request ID for internal errors, and Retry.
  When the access check can't reach Discord (`503` `discord_unavailable`) the app says "Discord
  unavailable" and keeps the session. A change refused with `403` `csrf` (the session's token
  changed) fetches `/api/me` once and is sent again.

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
- The browser puts it together (`web/src/app/search-index.ts`) from `/api/me`, the settings index and `/api/access`, read as it
  opens unless a page did in the last 30 s; results wait for them. "Search failed" over the others when one of the reads did.
- **Other words**: `search` of a settings field, a feature and a scope, texts of the catalog; a tab's are in the dashboard's
  strings ([translating.md](translating.md#other-words-for-the-search)). A new setting is found by its texts without more work.

### Live pages

Every page refreshes itself ([ADR 0029](adr/0029-live-dashboard.md)): what is shown is asked for again
and changes in place, without moving the focus, closing a dialog or a menu, or touching
[unsaved edits](#changed-elsewhere).

| Every | What |
|---|---|
| 10 s | everything not named below; of a list newest first, its first page |
| 10 s for each page loaded | tags, auto responses: every loaded page |
| 5 s | a lockdown while its channels are being locked or unlocked |
| 60 s | channels (10 s while one is being locked or unlocked), roles, the emoji, the Access page's member check, Messages while a text is searched |
| 30 s | `/api/me`, the settings groups, the member page's GitHub issues and honeypot hits, whether a member is blocked from filing |
| 5 s | the GitHub account while a token is being revoked, its forms until they were read once |
| 3 s | the rewards while role syncs are due, stickies being posted |
| 2 s | a restart under way, the purge of an open dialog while it runs |
| 5 minutes | the bot's name and avatar (every 5 s until known) |
| never | searches, previews, the members a resync would queue, people's names, a text field's emoji |

A page in a hidden tab asks nothing; once visible it asks for what is older than 10 s. A failed
refresh keeps what the page has and says nothing, except on the overview: its verdict is then the error
with the time of the last answer, never **All OK**, and what it last knew stays, dimmed. An answer that
takes over 16 s has failed; one more than 30 s old reads "Not updating" until the next arrives, as in a tab
that was hidden or after a new version of the app. New problems at the top of the overview don't move what someone reads further down:
the focused or selected line, or the first in view once scrolled, stays where it is. A page that never loaded isn't asked for again by itself: it has Retry. Relative times move on every 30 s.

**Lists newest first** (cases, messages, honeypot hits, the audit tabs, access history, a member's cases, messages and
history) never move what someone reads. A row on screen changes in place: an edited reason, a new name.
New rows go in on top while nobody reads; else a button at the top of the list, in view wherever it is
scrolled, says **3 new**, or **50+ new** when there may be more than the page the server sent. It shows
them, scrolls to the top and moves the focus to the list; its first label is announced. Someone reads while

- the top of the list is scrolled out of view, or
- a list on the page has the focus in it, a text selection or an open time or menu.

After **50+ new** the list starts over from the newest page, and **Load more** goes on from there. Rows
past the first page keep their content until the list is opened again.

**Tags and auto responses** change in place, a new one at its place in the order.

When the server's app is replaced by another build, the open pages say **New version** with **Reload**
and stop refreshing. They never reload by themselves.

## Sessions and access

Signing in creates a session: a random token in an HttpOnly cookie (`__Host-kei_session` with an
`https` base URL, `kei_session` on `http`), stored only as its SHA-256. A session ends after 24 hours
without use or 7 days after sign-in, whichever comes first, and at sign-out; each sign-in
gets a new token. Use is a change, or a request with `X-Active: 1`, which the app sends on the first
one after a click, a key, a touch, the mouse wheel or a page load; its own refreshing isn't, so a tab
left alone is signed out. Expired sessions are deleted hourly.

Access is by capability ([access.md](access.md)): signing in and every request need `dashboard.use`
(Staff by default); a member still pending membership screening is refused. The access check reads
the member and the server's roles over the bot's REST API, so it works while the gateway is down,
and stores the member's name, roles, server-wide permissions, timeout and whether they own the server
on the session. Each request computes the viewer's capabilities from that member and the access document
in force: a grant change applies at the next request, and a viewer who lost `dashboard.use` loses
every session then (`401` `revoked`). It runs at
sign-in and again during the session: before any request when the last
check is more than 5 minutes old, and before a change when it is more than 30 seconds old. A member
without `dashboard.use` at that check loses every session (`401` `revoked`); a role change reaches
the session's capabilities there; while Discord can't be
reached the dashboard refuses those requests (`503` `discord_unavailable`, for 10 seconds without
asking again) and keeps the session.
Sign-out needs no check.

A member who is timed out can read but not change anything until it ends: `403` `timed_out` ("You're
timed out."), as Discord refuses them its commands. Admins can't be timed out.

Each section names the capability that views it, required on every route of the section, and
each route may need one more: Moderation `mod.cases.view`, Messages `modlog.messages`, Settings
`settings.view`, Tags `dashboard.use` (changes and the export `tags.manage`, the import `tags.import`), Auto responses `dashboard.use` (changes and the test
`autoresp.manage`, the import `autoresp.import`), Sticky messages `dashboard.use` (changes `sticky.manage`), Emoji `dashboard.use` (adds
`emoji.add`). A viewer without one is refused
`403` `missing_capability` (`Needs <label>.`, `data` `{"capability": "<id>"}`), and `/api/me`
doesn't list a section they can't view. A required Discord permission is checked on the session's
member too, as of its last access check.

Every `POST`, `PUT`, `PATCH` and `DELETE` under `/api` must come from the dashboard's own origin
(`Sec-Fetch-Site`, else `Origin`), with `Content-Type: application/json` (or
`multipart/form-data` on a route registered with `RawOpts.Multipart`: the emoji upload), and carry the session's
token from `/api/me` in `X-CSRF-Token` (a `DELETE` without a body too); otherwise it is refused
with `403` `csrf`, before anything else about the request is looked at. The server sends
no CORS headers.

**Rate limits** ([ADR 0013](adr/0013-dashboard-history-and-actions.md) §3): each signed-in member
gets 240 reads (`GET`, `HEAD`, queries) and 30 changes a minute, and file downloads (`Raw` routes with
`RawOpts.Files`) 600 a minute apart from the reads, so a page of images doesn't starve the API
calls. Past one, `429` `rate_limited` with `Retry-After`. The windows are fixed: one starts at the
first request after the last one ended and holds every member's counts. They're counted in memory
after CSRF and before the access recheck, so a forged request isn't counted, and a refused one
moves no `seen_at`, asks Discord nothing and writes no audit row; the first refusal of a
member and bucket in a window is logged at info. A failed CSRF check is logged at most once per
member and window too. At most 1,024 members are counted
per window; past that, further members share one overflow counter with the same limits until the
window ends. Sign-out isn't limited; sign-in and the public routes keep their own limits.

## Settings API

The settings section (`internal/settingsapi`, section `settings`) reads and changes the settings
groups ([configuration.md](configuration.md)) through the same store as `kei-kun settings`: a save
is decoded and validated by the group's own rules, written as a new revision with its history row
(the member as author, `via` `dashboard`), and installed for the running bot at once, so modules use
it from their next event. A module that has been down since start because its stored group was
invalid stays down until a restart (`restart: true`); the fix is saved meanwhile. A write made with
`kei-kun settings` reaches the dashboard's view at the next restart, or at the next save attempt of
that group that gets as far as saving: one refused earlier (`400`, `403`) installs nothing. That
attempt puts the CLI's revision in use for the running bot whatever its answer, whether or not the
member saves again: a `409` when its `baseVersion` is older, a `422` when it doesn't validate,
and a `200` when its `baseVersion` already names the CLI's revision (the save builds on it).
The audit row of a refused attempt that did so ends `; installed revision 6 (cli)`.

| Route | What |
|---|---|
| `GET /api/m/settings/groups` | `{"groups": [group…]}`, in registration order. |
| `PATCH /api/m/settings/groups/{group}` | Changes one group: `{"baseVersion", "values": {key: value}, "reset": [key]}`. `200` with the group as it is now. |
| `GET /api/m/settings/history` | The revisions of every group, newest first ([Settings history](#settings-history)). |
| `GET /api/m/settings/groups/{group}/revisions/{revision}` | What restoring a revision fills in: `revision`, `values` by key (JSON as `value` below, still valid or not; in canonical form when valid) and `lost`, what it can't bring back: the keys of settings the group no longer has and of values of another kind than the setting's now, and `key.part` for a part a list setting's entries no longer have. A setting in neither followed its default. `404` `not_found` without such a revision. |
| `GET /api/m/settings/guild/channels` | `{"channels": [{"id", "name", "type", "position", "parentId"}]}`: the server's channels from the bot's cache that the viewer may see, threads aside, by position. `type` is Discord's channel type number; `parentId` is the category, `null` for none. |
| `GET /api/m/settings/guild/roles` | `{"roles": [{"id", "name", "color", "position", "managed"}]}`: the server's roles from the bot's cache, highest first, `@everyone` included. |
| `GET /api/m/settings/bot/description` | `{"description"}`: the bot's description as Discord has it now, `""` for none; asked of Discord on each request. `503` `discord_unavailable` when Discord doesn't answer or refuses. |

A **group** is `name`, `module`, `title`, `version` (its revision: a number each save raises),
`updatedAt` (`null` for a group never saved: version 0), `updatedBy` (a member ID, `""` for the first start or an anonymous CLI write), `via`
(how that revision was written: `seed`, `cli`, `dashboard` or `upgrade`, a migration; `""` for a revision with no
history row), `restart`, `problems` (the stored document's, as field errors below) and `sections`, each a `title`, its `fields` in the spec's order and its `scopes` (the lists of members placed there: `scope`, `label`, `after`, the key of the field it follows, `""` last, and `when`, as a field's; who is in one is `GET /api/access`'s; `[]` none). A section may hold only scopes. A
**field** is `key`, `kind`, `label`, `help`, `value` (in use: the stored value, or the default),
`default`, `stored` (false: it follows its default), `isDefault` (the value in use equals the
default), `optional`, `maxLen` (strings; `0` none), `multiline` (a string of several lines),
`placeholder` (what the empty input shows, rendered in the request's locale; `""` none), `search` (other words the [search](#search) finds it by; `""` none), `choices` (`[{"value", "label"}]`, enums),
`channelTypes` (Discord type numbers a channel picker offers; empty any), `unsetOff`
(unset turns its feature off, as a log channel: the form reads *Off* rather than "Not set"), `protected`,
`readOnly` (this viewer can't change it: no `settings.<group>`, a protected field without
`settings.protected`, or a field that takes further capabilities without those), and for a records field `items` (each item field's
`key`, `kind` (`enum`, `duration`, `string`, `channel` or `roles`), `label`, `help`, `choices`,
`optional`, `maxLen`, `channelTypes` and `naturalKey`: the field identifies its item, so no two
items hold the same value) and `maxItems`. Titles, section titles, labels, help and choice labels are rendered in
the request's locale, as field errors are; keys and values stay as they are.

**Values are JSON**, as the group's document stores them: `bool` a boolean, `int` a number,
`duration` a string in the CLI's syntax (`"90s"`, `"1h30m"`, `"1w2d"`), `string` a string, `enum`
a choice's value, `channel` and `role` an ID as a decimal string or `null`, `channels` and `roles`
an array of IDs (`[]` none), `records` an array of objects with one member per item field (`[]`
none). The app sends what `value` holds, changed; a duration may be written
in any form the CLI takes and is stored in its shortest one.

**`when`**, of a setting or of an item's field, is the choice it counts with: `key`, another setting
of the group (another field of the same item) listed before it, and `values`, the choices of an enum;
`[]` for another kind means any value (on, not empty). `null`: it always counts. It is for the form
only: values are sent, validated and written either way.

**A change** names the revision it was made on (`baseVersion`, the group's `version` when read):

- `values` replace their keys. `null` clears a channel, a role or a list of them; for records and
  every other kind it is a validation error, never a reset.
- `reset` lists keys to take their defaults again: the key leaves the document (`stored` false)
  and follows the default if a later release changes it. A key may not be both set and reset
  (`400` `bad_request`).
- A key the group doesn't have is `400` `unknown_setting`.
- Every route needs `settings.view`; a change needs `settings.<group>` (`settings.antispam`), and
  one naming a `protected` field, set or reset, `settings.protected` too (the owner and
  Administrators by default). Protected: every `shared` field (the `log_*` channels, so logged
  message content can't be sent elsewhere or the mod log turned off; the language; the bot's profile), `modlog`'s
  `ignored_channels`, retention and attachment copies, `extensions.repositories` and `mod.saved_commands`, which takes
  `mod.warn`, `mod.timeout` and `mod.kick` as well. Without the
  capability the change is `403` `missing_capability` and nothing is saved. Every viewer with
  `settings.view` sees the value. Capabilities come from the session's member, rechecked with the
  access check.
- The `access` group isn't served here: the index doesn't list it and
  `/api/m/settings/groups/access` is `404`, so a settings capability never changes who holds what
  ([access.md](access.md#the-access-settings-group)).
- A change to values the group already holds (in any form: `"60m"` for a stored `"1h"`) saves
  nothing: `200`, the same revision, no history row.
- Another save since `baseVersion` is `409` `conflict` ("Conflict."), with the group as it is now
  in the envelope's `data`; nothing is saved.
- A group that wouldn't validate is `422` `validation` with every problem in `fields`: `field`
  is the key (`""` for the group; inside a records value `key.n.field`, `n` from 1, or `key.n`
  for an item as a whole), `code` the message's catalog ID (`core.above_zero`; `invalid_value`
  for text from outside the catalog), stable like every code so the app may branch on it,
  `message` the sentence the form shows, with settings named by label, choices by label and roles and channels by
  name (`Delete messages: must be above 0 when Honeypot action is Softban.`), rendered in the locale the
  request's `Accept-Language` names (its first shipped one, else the server language, else English).

**Channels the viewer can't see.** The owner and Administrators see every channel. Other viewers
see a channel when they have View Channel on it, from the session member's roles (as of its last
access check), the cached roles' permissions and the channel's overwrites. A thread goes by its
parent: a public thread is seen with its parent, a private one only by those who may also manage
threads there (the bot doesn't cache thread membership). A channel they can't see is left out
of the picker and shown as its bare ID in values and messages, never by name.

The route is a change: CSRF-checked, access rechecked when older than 30 seconds, the default
body limit and timeout, and a `dashboard_audit` row whose summary names the group and the keys
(`settings antispam: revision 8: dup_window, shadow`, `settings antispam: no change`, `revision 9:
normalised` when only stored forms were rewritten); a refused change names its group and, once
the body decodes, the keys it tried (`settings shared: log_mod` on a `403`, `settings
antispam: bad request`, `settings "nope": no such group`). A body that isn't one JSON value (a
member given twice too) is refused before the group is read, with no summary.

## Settings history

Every save of a settings group is a revision (`guild_settings_audit`), kept. `GET
/api/m/settings/history` (`settings.view`) lists those of every group but `access`, whose history is on
the [Access page](#access-page): `items`, `next` and `people`. An item is `group`, `title`, `revision`,
`at`, `by` (a member ID; `""` for the first start, an upgrade or a CLI write naming nobody), `via` and `changes`:
each changed setting's `key` and `label` with `before` and `after`, a `text` list (`[]` not set) and
`default` (the revision didn't hold the setting; the text is today's default). Of a list setting only
the entries that went and came are sent, with `entries` true; a list only reordered is sent whole.
`unreadable` is true, without changes, where the stored row or the one before it isn't a settings
document (a JSON object).

- Values are worded for the viewer: choices and switches by label, roles and channels by name (the
  bare ID for one that is gone, or a channel the viewer can't see; name and ID where two in the change
  share a name), durations as written in the form.
- What the bot no longer knows still shows: a removed setting or group by its key, a removed choice
  and a value of an older form as stored.
- A revision that changed no value (stored forms rewritten) has no `changes`; nor has a group's first.
- Filters, each at most once: `group`, `user` (an ID), `from` (inclusive) and `to` (exclusive) as RFC
  3339 times; with `before` and `limit`. Keyset on time, group and revision.

The app shows it as the Audit page's **Settings** tab (`/audit/settings`), filtered by group, member
and days; **History** over each settings form opens it for that
group, whose link leads to where it is edited (Modes: the Overview). A long change starts collapsed (**More**).
A setting's name links to it on its page, while the group still has it.

**Restore** on a revision opens the group's form, with every setting it changes even where another tab holds one, with that revision's values filled in as unsaved
changes ("Revision 5: filled in, not saved"), each marked with the value in use. Nothing is saved until
**Save**, an ordinary change: the same validation, conflict check, capabilities and new revision.

- A value that is no longer valid is filled in as it was, and Save names the problem. A channel or
  role that no longer exists shows as its ID.
- A setting the revision didn't hold is reset to its default.
- "Not restored" names what stays as it is: settings the group no longer has or whose kind changed,
  protected ones for a viewer without `settings.protected`, those a later upgrade brought into the group
  (the log channels, for a revision from before they moved), and the parts a list setting's entries no
  longer have (`steps.level`).
- When the group is saved elsewhere meanwhile, **Reload** also fills in the settings changed there that
  the revision held otherwise, marked; those taken back by hand stay out. With nothing left to save the
  notice says "no changes".
- It is offered with `settings.<group>`, for every readable revision before the one in use. The modes and
  the issue filing group (edited on GitHub's Filing tab) have no Restore.

## Feature pages

Every feature module has one page, `/m/<module>` ([ADR 0032](adr/0032-feature-pages.md) §1), for
whoever may open at least one of its tabs or has `settings.view`:

- **Header**: its name and mode.
- **Notices**: [Restart required](#modes-and-the-restart); then a line for each thing it still needs
  (its health problems, "No log channel"), each leading to the setting or Discord's page that
  gives it, that it is in Shadow, and its parts in Shadow. On the Settings tab a need stands on the card
  it is about instead, and only what belongs to none above them.
- **Tabs**: the feature's first own tab, **Settings** (`settings.view`), **Shadow log** (`shadowlog.view`; while
  the feature or a part of it is in Shadow), then its other tabs. `/m/<module>` opens the first, and
  Settings while the feature is Off or isn't running after a problem. While Off, Tags, Auto responses,
  Sticky messages and Levels keep every tab, if their settings were valid at the start, so their content can be prepared: what needs the feature
  running says so or isn't there. The others, and any feature that isn't running after a problem, have no other tab
  but GitHub's Filing and, while Off, Anti-spam's Honeypot hits. A tab
  the viewer may not open is absent and its address says "Page unavailable"; those of tabs that
  aren't there meanwhile, and of what they lead to, open the feature's Settings (Sticky
  messages, which has none, its header alone). With a single tab there is no bar.
- **Settings of a tab that isn't there** (Rewards while Levels isn't running after a problem, say) are
  on the Settings tab meanwhile. A tab with unsaved changes stays open, and with it
  what was typed, when a restart elsewhere takes it away.

| Feature | Tabs (besides Settings and Shadow log) |
|---|---|
| Moderation | Cases, Active, Channels |
| Anti-spam | Honeypot hits |
| Logging | Messages |
| GitHub | Issues, Filing, Fixes |
| Tags | Tags, Import |
| Auto responses | Rules, Import |
| Sticky messages | Stickies |
| Levels | Leaderboard, Rewards, Cards, Import |
| Emoji | Emoji |
| Extension lookup, Extension announcements | none |

A page a tab leads to (a tag, a case, a new rule) has no header.

**Old addresses** open the page that has their content now, with their query: `/modules` and
`/m/settings/modules` the Overview, `/m/settings/<module>` the feature's Settings tab (a link to a
setting that another tab holds opens that tab at it), `/m/settings/filing` and
`/m/github/setup` GitHub's Filing tab, `/m/settings/access` the Access page, and `/m/tags`,
`/m/autoresp` and `/m/sticky` their lists.

### Modes and the restart

The header's switch offers Off, Shadow (where the module has it) and On ([ADR
0020](adr/0020-module-modes.md) §5). The filled one is what runs now. A pick is saved at once
(`PATCH /api/m/settings/groups/modules`, audited as any settings change), outlined with a restart mark
until the restart, and marked the same in the navigation and on the Overview. Picking what runs
takes it back. It needs `dashboard.features`, the owner's and Administrators' by default; others see the
modes without the switch.

- **Changed elsewhere**: another feature's mode saved meanwhile doesn't matter. This one's stops the
  save ("Not saved: Changed elsewhere"), and the switch shows theirs.
- **Restart required**, on every feature's page and the Overview, lists each waiting change
  ("Anti-spam: Off → Shadow") and what Off leaves behind or On does (`offNote`, `onNote`), with
  **Restart** behind a confirmation, for
  viewers with `dashboard.features` when the bot's `RESTART_POLICY` is `unless-stopped`, `always` or
  `on-failure`; otherwise "Restart the container to apply." `POST /api/restart` answers `202` and
  begins the normal shutdown (the dashboard drains like everything else); the bot then exits with
  status 75 and Docker starts it again ([operations.md](operations.md#restart)). It is refused
  with `409 restart_refused` while the bot has run for less than a minute, once it is shutting
  down, and under a policy that wouldn't start it again. Both outcomes are in the audit trail.
  Once a restart is taken the notice reads "Restarting" and the page polls `GET /api/modules`
  every 2 seconds until `restart.startedAt` (the process's start) changes, then reloads the
  page's data.
- **Saved modes that don't read** (that module is Off) are listed on the Overview. They would block
  every save of the group, so the next pick, or **Reset**, corrects them. Modes of modules this
  version doesn't have are ignored and kept; the Overview names them, and nothing needs doing.

## Settings pages

A feature's settings are its page's Settings tab, those of no feature are under **General**
(`/m/settings/<group>`, a tab per group; `/m/settings` opens the first). A few stand on the tab with
what they are about: whether and how reward roles are given on Levels' Rewards, issue filing on
GitHub's Filing. The form is generated from the field
descriptions: the app has no validation rules of its own.

- **Over the form**: "Read-only" when the viewer can change none of it; **Permissions**, the feature's part of
  the Access page, where it has one; **History**, the group's [revisions](#settings-history).
- **Under it**: **Show setting IDs** adds each setting's key under its label (kept in the browser where it allows
  storage); labels name settings everywhere else, problems included.
- **Banners**: "Restart required" (`restart`; on a feature's page its own notice says so), with **Restart** as [above](#modes-and-the-restart); "Invalid: not in use" with the stored document's
  problems; "Problems: N" after a refused save; "Conflict: revision N saved elsewhere".
- **What a card needs** stands on it ("No channel. Choose one"), with "Shadow: logged, not posted" for a part
  in Shadow (a link to its Shadow log for `shadowlog.view`), and links to settings it uses that are elsewhere (the extension list, the mod log).
- **Sections**: one card per `section`, its fields in order. Each field shows its label, help
  (one line), the input, its problems and its state: "Default: <value>" (checked when the value in
  use is the default), **Reset** where the value in use isn't the default, "Unsaved (was <value>)"
  for a change not yet saved ("Unsaved" for records), "Unsaved: reset to default" for a reset
  waiting for Save.
- **Inputs by kind**: `bool` a switch; `int` a number field (sent as a JSON number, or as typed
  when it isn't a whole number JavaScript holds exactly, so the server's problem names it);
  `duration` a text field with its units inside (`s/m/h/d/w`; screen readers get `e.g. 30s, 5m,
  1h, 2d, 1w`), trimmed when sent; `string` a text field, its length limit in the state line (a longer
  value is the server's to refuse), a growing text area for a `multiline` one, trimmed when sent
  (a trailing newline isn't refused as padding, and one typed onto the value in use is no
  change), and the field's `placeholder` in either while it is empty; `enum` a select over `choices`; `channel` and `role` a button
  opening a search box over a listbox (on the selected option; arrow keys, Home and End move,
  Enter picks, typing filters by name or category), with a clear button that returns focus to
  it; `channels` and `roles` chips with remove buttons and an add button opening a multi-select
  listbox. Channel pickers offer the channels `GET …/guild/channels` returns for the viewer,
  filtered by `channelTypes` and grouped by category, each marked by its type's icon; a value the
  list lacks (a channel the viewer can't see) shows as its bare ID, and "Loading" while the lists
  load. An unset `channel` reads "Not set", or *Off* for an `unsetOff` field.
- **Previews**: under anti-spam's Notice switch, while it is on, the honeypot notice's card as
  Discord shows it, following the form's unsaved changes ([ADR
  0021](adr/0021-honeypot-notice.md), amended). Its default texts (server language) and ban count
  come from `GET /api/m/antispam/notice`, its own picture from `GET
  /api/m/antispam/notice/picture`, both under `dashboard.use` and served whatever anti-spam's mode.
  A picture linked from another site than Discord's CDN shows as its link. Bold, italic, underline,
  strikethrough, code and escapes show as in Discord; other markdown shows as typed. Under the bot's
  Description ([configuration.md](configuration.md#bot-profile)), while it is empty, the text Discord
  has ("In Discord now"), read once each time it comes into view and not polled.
- **Settings that depend on another** (`when`) show only while it has a choice they count with, as
  picked in the form, saved or not; one that depends on a setting without effect has none either.
  A section with nothing left to show goes with its heading. Hidden settings keep their value. One
  with an unsaved change stays until Save, Discard or Reload, and one with a problem shows anyway.
  In a list setting's items the same goes per item; on wide screens the column stays.
  The control just used stays where it is on screen while others come and go.
- **Links** to a setting (`/m/<module>/settings#<key>`, from Health and the history) scroll
  to it and frame it. The focus goes to its name, not into its input (which would open a phone's
  keyboard); the frame goes with the focus. A link to a hidden setting lands on the one it depends on.
- **Records**: one row per item, in order, each item field its input; per row Move up, Move down
  and Remove; **Add item** below, disabled at `maxItems` ("Items: 3 / 10"). On wide screens the
  rows line up in columns under a header naming each item field once, with its help, "Unique"
  (`naturalKey`), "Optional" and the length limit; strings take the room left. On narrow screens
  each row stacks its inputs under their own labels. A text Discord shows (a saved command's or saved reason's Reason) is a growing
  [text field](#text-fields) below the row's others, over its whole width. A new item starts with an enum's first
  choice, a zero duration, an empty string, no channel and no roles. All buttons work from the keyboard;
  focus stays on a moved item, moves to the next item (or Add item) after a removal and to a new
  item's first input. Problems move with their items and go with a removed one. While a save is
  in flight items can't be moved or removed.
- **Protected** fields are marked "Protected". A field the viewer can't change (`readOnly`)
  shows the value (lists as chips) without an input, with "Read-only".
- **Lists of members** ([access](access.md#scopes-on-settings-pages)) stand among the settings, each after
  the one it goes with: groups and roles as chips, **Add role or group** with one list of both (a group says
  "Group"), its default with **Reset**, and why its stored record isn't in use. They come from `GET /api/access`,
  read every 30 s while the form has one. Who isn't the list's editor sees the chips, "Read-only".
- **Saving**: changes collect in a bar at the bottom ("Unsaved changes: N", **Discard**, **Save**).
  Save sends one `PATCH` with the revision the changes were made on as `baseVersion` (a refetch
  meanwhile doesn't move it; a newer revision it brings shows the conflict below at once), changed values in `values` and Reset fields in `reset`. A change
  typed back to the value in use is dropped, and with every change taken back the stored
  document's problems show again. The form stays editable while a save is in flight (Discard
  waits for it); changes made meanwhile stay unsaved on top of the saved revision, and a sent
  change taken back meanwhile becomes a change back to the value from before the save (a reset
  when that value wasn't stored). `200`: "Saved", or "No changes" when the revision
  didn't move. `422`: each problem shows at its field by path (`key`, `key.n` on every input of
  item n, `key.n.field` at that input), problems without a field (or with a path the group lacks,
  or the message alone when there are none) in the summary, and focus moves to the first field
  with a problem, else the summary; editing a field clears its problems. `409`: "Conflict:
  revision N saved elsewhere" with how and when it was written; Save stays off until **Reload**,
  which shows that revision (fetching it when the answer didn't carry it; "Reload failed" with
  **Retry** when that fails) with every change still applied. Reload never goes back to a revision
  older than the one the page already holds. A key the other writer changed too is marked
  "Changed elsewhere: <their value>" with **Use theirs**; Save then goes against the new revision.
  A save is sent again on its own (at most twice) only when the newer revision changed no setting of
  this form, as a save on another tab of the feature does. Any other refusal shows "Not saved" with the server's message.
- **Saving lists**: the same Save sends the changed lists as one `PATCH /api/access` once the settings'
  answer is there, whatever it was; without changed settings it is the only request. What one of the two
  refuses stays unsaved, a list with the reason at it, and what the other took is saved. The lists go as they are by then;
  one taken back while its own request runs stays as an unsaved change back. A list equal to its
  default is reset, so it follows the default. A newer `access` revision that left the lists of this form alone
  is no conflict: the save goes against it, at most twice. Otherwise "Conflict: lists of members changed
  elsewhere", with **Reload** and **Use theirs** as for settings.
- **Leaving** with unsaved changes (another group, another page, signing out) asks first: "Unsaved changes",
  **Stay**, **Discard** or **Save**. Save leaves once everything is saved; refused, the
  form stays, at the conflict, the error or the first problem; staying gives the focus back. Closing or reloading the tab gets the browser's own prompt.
- **Touch screens** (`pointer: coarse`) get controls of at least 44 px, set in the shared
  controls (`components/ui`); links in a text and times keep its height. With a mouse they stay compact.
- Inputs are labelled, help and problems are linked with `aria-describedby`, and inputs with a
  problem carry `aria-invalid`.

## Changed elsewhere

Every form that edits something keeps what was typed until it is saved or dropped: no refetch, failed
or not, changes or removes it. A save names the version the edit started from, and the server refuses
it (`409` `conflict`) when someone else saved since.

As soon as the page knows of a newer version, from a refetch or a refused save, the form says
"Changed elsewhere", by whom and when where that is known, and Save is off until **Discard and
reload**, which shows the newer version ("Reload failed" with **Retry** when it can't be fetched). A
settings group's **Reload** and the Level cards' keep the changes instead ([Settings pages](#settings-pages)). Something
deleted meanwhile says "Deleted".

On the Access page each grant and group counts on its own, on a settings page each list of members, as does each feature's mode: only a
change to the one being edited stops its save. How a form is built on this:
[development.md](development.md#edit-forms).

## Access page

`/access`, in the navigation for `dashboard.use` ([access.md](access.md#the-access-page), [ADR
0018](adr/0018-access-control.md) §8): the `access` group, which the settings API never serves. Its
routes are the dashboard's own, behind the session, CSRF, rate limit and audit like every other;
the PATCH decides what each change needs itself.

| Route | What |
|---|---|
| `GET /api/access` | `revision`, `updatedAt`, `updatedBy`, `via`, `restart` (the bot runs on the owner and Administrators only since start), `problems` (the stored document's, `[]` none), `everyone` (`@everyone`'s role ID), `manage` (the viewer holds `access.manage`), `roles` (the bot's cache, highest first) and `rolesKnown`, `groups` (Staff, Moderators, then custom: `id`, `name`, `builtin`, `roles`, `usedBy`), `declarers` (by module: `title`, `caps`, `scopes`, a scope with the other words the search finds it by (`search`), each with its default, what is in force, `changed`, the stored record, why it's `ignored`, the flags, `picker`, and a scope's `editor` and `editable`), `skipped` and `limits`. |
| `PATCH /api/access` | `{"baseRevision", "staffRoles"?, "moderatorRoles"?, "groups"?, "removeGroups"?, "grants"?, "resetGrants"?, "scopes"?, "resetScopes"?, "resetKeys"?}`: records set by ID, removed or reset, applied to the document at `baseRevision` and diffed by record (order is no difference; no difference saves nothing). A scope record needs its scope's editor; everything else, any change to a stale or ignored record and `resetKeys` need `access.manage`, judged on the session's member against the document at `baseRevision` (`403` `missing_capability` naming the first). Then the result must pass the document rules (`422` `validation`), add only roles the server has (`503` `discord_unavailable` while its roles aren't cached), and keep every record the bot would apply (`422` `access_refused`, one field per record: `staffRoles`, `moderatorRoles`, `groups.<id>`, `grants.<capability>`, `scopes.<scope>`). Another revision saved since is `409` `conflict` with the page as `data`. An invalid stored document takes only `resetKeys`. Answers the page; a save posts to the mod log. |
| `GET /api/access/check/{user}` | One member as Discord has them now: `person`, `owner`, `admin`, `roles`, `groups`, `fallback`, `caps` (`ok`, `missing`, and why: `owner`, `admin`, `groups`, `roles`, `everyone`, `hand`) and `scopes` (`in`). `404` for a user who isn't a member, `503` while Discord can't be asked. |
| `GET /api/access/history` | The group's revisions newest first: `items` (`revision`, `at`, `by`, `via`, `changes`: one line per record changed), `next` and `people`; `?before=` and `?limit=`. |

A custom group's row names the records that use it (`usedBy`). The built-in groups are what the defaults use, so
theirs counts what their members have, Staff's included for Moderators: "Permissions: 39, exceptions: 7".

The audit row's summary lists the changes (`access saved: revision 4: Staff: + @Mods`); a refused
or unchanged request says so.

## Member page

`/members/<id>` ([ADR 0013](adr/0013-dashboard-history-and-actions.md) §8), with `dashboard.use`: one
person's history, members and people who left alike, built from the panels of the sections the
viewer has. A section missing from `/api/me` adds nothing; each panel loads, fails and retries on
its own ("Panel failed" with Retry when one throws). An ID the API wouldn't take says "Not found".
**Check access** in the header opens the Access page's member check for the person.

| Panel | Section | What |
|---|---|---|
| Header | Messages | avatar, name, ID with **Copy ID**, **In server**, **Left** or **Not in server** (no history but bans and unbans), Joined (Discord's date, members only), Created (from the ID), **Open in Discord** (new tab) |
| Timeline | Messages | joined (with **Rejoin**, "Verification bypassed", "Screening pending"), left, kicked, banned, unbanned, renamed (before → after), newest first, each with when, moderator (opening their page), reason and case (a link while Moderation is listed); **Load more** |
| Cases | Moderation | the 10 newest cases of the person, and **All cases** (the list filtered by them) |
| Messages | Messages | the 10 newest deletes and edits of the last 7 days in the log's layout, and **All messages** (the log filtered by them) |
| Honeypot hits | Anti-spam | the person's 5 newest posts in the honeypot and what the bot did, and **All hits** (the list filtered by them); for holders of `antispam.hits` |

Without the Messages section the page's title is the person's name from the member search, else
the ID. On wide screens the header spans the top, the timeline sits in the left column and the
other panels in the right one; **Actions** (the Moderation section's, for holders of a member
action's capability) sits beside Check access; on phones the header comes first, then a tab per panel (arrow keys,
Home and End move between them), only the open one loaded; a turned
phone keeps the panel used last, with its open dialog.

The header and timeline read `GET /api/m/modlog/people/{id}` (`modlog.messages`): `person` (the member
cache, else the person's newest recorded names, else `people`; `left` when not in the server),
`inServer`, `left` (not in the server, and `member_events` holds a row of them other than a ban or
an unban; a member the cache hasn't loaded yet, after a start, reads as not in the server: nothing
says when the member request has finished), `joinedAt` (the cache's, `null` for someone not in the
server), `createdAt` (from the ID), `events` (`{"items", "next"}`: `member_events` newest first by
`(event_at, id)`, continued with `?before=` and `?limit=`, nothing else) and `people` (the
moderators of the page). An event is `id`, `kind`, `at`, `names` (`username`, `globalName`, `nick`
at the time), `before` (a rename's names before, else `null`), `moderatorId`, `reason`, `case` (the
bot's case number, else `null`), `rejoin`, `bypass` and `pending`. A kick or ban comes as itself,
and hides the person's leave nearest to it within 60 s, in either order and across page boundaries;
each kick or ban hides at most one leave, and every event is ordered, paged and shown at its own
time ([logging.md](logging.md#member-history)); its case is the nearest within 60 s whose action
matches (`kick`; `ban`, `tempban` or `softban`; `unban` or `softban` for an unban). An ID that isn't
one is `404` `not_found`; a person with no rows gets an empty `events`.

The member search (`/api/members`) finds people who left through the names their
rows recorded, folded as the search folds the query (case, accents, punctuation), from a run of
3 letters or digits; one result per person, the newest names. A common short name (`kai`) reads every
row containing it, about 190 ms at 750,000 rows (`TestScaleMemberEvents`).

## Moderation

The `mod` module's section, "Moderation", under `mod.cases.view` ([ADR 0013](adr/0013-dashboard-history-and-actions.md)
§5); listed while the module runs (not while it is down for invalid settings), with the tabs **Cases**, **Active** and **Channels**.

- **Cases** (`/m/mod/cases`): a search field (the reason, sent on Enter) and the [list
  conventions](#the-app): **Filters** holds Member and Moderator (each a set of people, added
  through the member search: a name in the server, a person who left, or a pasted ID; at most 25
  each, "Max: 25" once full), Action and Source (toggles, any number), Active (running timeouts)
  and From and To (local days, To through its end, applied once a day has stayed for 400 ms). Each filter value is a chip (`Member: ana`, `Timeout: Active`); **Clear**
  removes the chips and keeps the search. A row is the case number (opening the case), the action
  (with "Ends in …" or "Expired" for one that expires; a temporary ban says "Ending" until the bot has lifted it, then how it ended), the member and the moderator (avatar and
  name, the ID when nobody knows it; each opens that person's [member page](#member-page)), the reason's first
  line (or "No reason") and when; on phones a card holds number, action, member and when on its
  first line and the reason on its second, and a tap anywhere else on it opens the case. A chip's
  name comes from the people of the pages loaded so far, else from the member search (`GET
  /api/members?q=<id>`) for the first 5 unnamed chips once the list has answered; the rest show
  their ID. A short search the server
  would refuse (`query_short`) isn't sent: the page says "Short search: add a member or a range
  of 90 days at most.", as it does for the server's `query_short`; From after To says "From is
  after To.".
- **Case** (`/m/mod/cases/<n>`): the number and action; **Edit reason** (with `mod.cases.edit`),
  **Actions** about the member (below); **Jump** (the case's post in
  the mod log, in a new tab; absent without one) and **All cases** (the list filtered by the
  member); **Honeypot hit** (what the member posted, for holders of `antispam.hits`) on a case the
  honeypot opened; then Member and Moderator (each opening their [member page](#member-page); "Unknown" when the audit log names nobody), the whole Reason, Opened, Ends
  (or Expired), Ended (how a temporary ban did, with the case that ended it), Source (Command, Anti-spam, Audit log, Dashboard, Expiry), DM (Pending, Sent, Failed,
  Off, Skipped; "–" for an action that sends none) and, after a reason edit, Edited (who and
  when). Here, in the lists and on the member page a reason names its channels (`#rules`); one the viewer can't see stays as
  written (`<#…>`). The back link returns to the list with the filters it was opened from. A missing case
  or a path that isn't a number says "Not found".
- **Actions**, on a member page and a case, lists what the viewer may do about the person; it isn't
  there when there is nothing:

  | Action | Fields | Capability |
  |---|---|---|
  | **Warn** | Reason, DM | `mod.warn` |
  | **Note** | Text | `mod.warn` |
  | **Timeout** | Duration, Reason, DM | `mod.timeout` |
  | **Untimeout** | Reason | `mod.timeout` |
  | **Kick** | Reason, DM | `mod.kick` |
  | **Ban** | Reason, Delete messages, DM | `mod.ban` |
  | **Tempban** | Duration, Reason, Delete messages, DM | `mod.ban` |
  | **Softban** | Reason, Delete messages (one day at first), DM | `mod.ban` |
  | **Unban** | Reason | `mod.ban` |

  Each opens a dialog that stays open while the request runs and shows a refusal in the command's
  words (`No mod actions on this member.`). Done, the menu shows beside it the case (a link), the DM's fate and what
  the action did besides (`End changed`, `Was temporary`, `Ban not lifted`). When Discord gave no clear
  answer the dialog says so and can't be sent again: look, then open it anew.

  **Saved reasons**, at the Reason of these dialogs and of *Edit reason* when there are [any](commands.md#saved-reasons): a menu of
  them. A pick replaces the text, to be edited or sent as it is; one Ctrl+Z brings the old text back. A note has none.
- **Active** (`/m/mod/active`), what ends by itself:
  - **Timeouts**: everyone timed out, by whomever, the first to end first, at most 200 ("200 of 300").
    The case, moderator and reason are there when a case gave the timeout its end. **Untimeout** if
    the viewer may lift it.
  - **Temporary bans**: the first to end first, with the case, moderator and reason, and why the last
    check of the ban or the last try to lift it failed. **Unban** with `mod.ban`. One whose end has
    come says "Ending".
  - **Channels**: the locked channels the viewer can see, newest first, each with its state and end,
    who asked, when and why, what fails, and **Unlock** if the viewer may.
  - A [lockdown](channels.md#lockdown) is on top, as on the Channels page.

  The member page's **Active** panel has the person's own timeout and temporary ban.
- **Lockdown**, on top of the Channels page for `mod.lockdown`: the dialog says how many channels it would lock, how
  many are locked already and how many the bot may not lock, and takes how long (none: until ended) and a
  reason. If the channels changed since, **Lock** shows the new numbers and locks nothing. While it lasts everyone sees
  how many are locked, its end, who asked, when and why, and which channels failed (those they can't see as a
  number), and **End lockdown** ends it at once; "Unlocking: 12" goes down until all are open.
- **Channels** (`/m/mod/channels`): the channels the viewer can see, by category, each with its slowmode, its lock and
  what the viewer may do there ([channels.md](channels.md)); active threads open under "Threads: 2",
  and the search finds them too. **Slowmode** edits the delay. **Lock** takes how long (none: until unlocked) and a reason; in a locked channel it is
  **Lock again**, beside **Unlock**. **Purge** takes the filters, **Preview** shows how many
  messages with the times of the newest and the oldest, **Delete** (off for the first 0.6 s, as it stands where Preview was) deletes those; the dialog follows a purge
  still running, which goes on when it is closed. **History** below lists what was done, with Channel, Moderator
  and Action filters; with `modlog.messages` a purge links to the [Messages](#messages-api) of its channel on
  that day.

The API:

| Route | What |
|---|---|
| `GET /api/m/mod/cases` | The case list: `{"items": [row…], "next", "people": {id: Person}}`, newest first by number, keyset on the number (`next` is the following page's `before`, `""` on the last). A row is `number`, `action`, `targetId`, `moderatorId` (`null` when an audit log entry names nobody), `source`, `createdAt` (for an audit case its entry's time), `expiresAt` (`null` without one), `reason` (its first 200 characters on one line, `…` after a cut; `""` none) `dm` (`""` for an action that sends none) and `ended` (`{"how", "case"}`: how a temporary ban ended, `over`, `lifted`, `changed` or `permanent`, and the case that ended it, `null` without one; `null` while it lasts and for any other action). `people` names the page's members and moderators, as the member search does. |
| `GET /api/m/mod/cases/{n}` | Case `n` in full: the row's fields with the whole `reason`, `jumpUrl` (its post in the mod log, `""` without one), `reasonEditedBy` and `reasonEditedAt` (`null` until edited), `auditEntryId` (`null` but for an audit case), `extra` (what the acting feature recorded), `actions` (what the viewer may do from it: `reason`, `warn`, `note`, `timeout`, `untimeout`, `kick`, `ban`, `tempban`, `softban`, `unban`) and `people`. No `active` yet: nothing keeps the column up to date. `404` `not_found` without one. |
| `PATCH /api/m/mod/cases/{n}/reason` | `{"reason", "baseReason"}` (`mod.cases.edit`; the reason the edit started from): sets the reason and edits the case's post, like `/reason`; answers the case. `404` `not_found` without one, `409` `conflict` when the reason [changed elsewhere](#changed-elsewhere). |
| `POST /api/m/mod/members/{user}/warn` | `{"reason", "dm"?, "once"?}` (`mod.warn`; `dm` true by default): `/warn`. Answers an action result. |
| `POST /api/m/mod/members/{user}/note` | `{"text", "once"?}` (`mod.warn`): `/note`, about anyone, in the server or not. Answers an action result. |
| `POST /api/m/mod/members/{user}/tempban` | `{"duration", "reason"?, "deleteMessages"?, "dm"?, "once"?}` (`mod.ban`; `dm` true by default): `/tempban`, about anyone. Answers an action result, or `502` when Discord refused or didn't answer. |
| `POST /api/m/mod/members/{user}/timeout` | `{"duration", "reason"?, "dm"?, "once"?}` (`mod.timeout`; `dm` true by default): `/timeout`. Answers an action result, or `502` as above, as do the five below. |
| `POST /api/m/mod/members/{user}/untimeout` | `{"reason"?, "once"?}` (`mod.timeout`): `/untimeout`. |
| `POST /api/m/mod/members/{user}/kick` | `{"reason"?, "dm"?, "once"?}` (`mod.kick`; `dm` true by default): `/kick`. |
| `POST /api/m/mod/members/{user}/ban` | `{"reason"?, "deleteMessages"?, "dm"?, "once"?}` (`mod.ban`; `dm` true by default): `/ban`, about anyone. |
| `POST /api/m/mod/members/{user}/softban` | the same (`mod.ban`; `deleteMessages` `1d` by default): `/softban`. |
| `POST /api/m/mod/members/{user}/unban` | `{"reason"?, "once"?}` (`mod.ban`): `/unban`, about anyone. |
| `GET /api/m/mod/reasons` | `{"items": [{"name", "reason"}]}`: the saved reasons, in the settings' order. |
| `GET /api/m/mod/active/timeouts` | `{"items", "total", "people"}`: who is timed out by the member cache, the first to end first, at most 200 of `total`: `userId`, `endsAt`, `case`, `moderatorId`, `reason` (those of the newest timeout case with that end, to the second, else `null`, `null` and `""`) and `canLift`. `member` asks for one person. |
| `GET /api/m/mod/active/bans` | `{"items", "next", "people"}`: the temporary bans that haven't ended, by `(end, id)`: `userId`, `endsAt`, `case` (`null` until it is opened), `moderatorId`, `reason`, `cause` (why the last check or unban failed: `permissions`, `rate_limited`, `no_answer`, `other`, else `""`) and `canUnban`. `member` asks for one person; `before`, `limit`. |
| `GET /api/m/mod/channels` | `{"channels": [{"id", "name", "type", "parentId", "delay", "actions", "lock"}]}`: the channels, categories and active threads the viewer can see, by position; `delay` is the slowmode in seconds, `actions` what they may do there (`purge`, `slowmode`, `lock`, `unlock`), `lock` its lock (`{"state", "endsAt", "lockdown"}`, `state` being `applying`, `active` or `lifting`, `lockdown` whether a lockdown holds it) or `null`. |
| `POST /api/m/mod/channels/{id}/purge/preview` | `{"count"?, "member"?, "only"?, "contains"?, "before"?, "after"?}` (`mod.purge`; `only` is `bots`, `links` or `attachments`): `{"token", "count", "from", "to", "kept", "scanned"}`, `kept` being what ended the search early (`age`, `scan`, `""`). Deletes nothing. |
| `POST /api/m/mod/channels/{id}/purge` | `{"token"}` (`mod.purge`): deletes the preview's messages, once, and answers the channel action; its `state` is `running` when that takes over 10 s. |
| `POST /api/m/mod/channels/{id}/slowmode` | `{"delay"}` (`mod.channels`; `0` to `6h`): `/slowmode`. Answers the channel action. |
| `POST /api/m/mod/channels/{id}/lock` | `{"for"?, "reason"?}` (`mod.channels`; `1m` to `4w`, absent: until unlocked): `/lock`. Answers the channel action; its `state` is `running` when that takes over 10 s, or with a `cause` when it failed and is tried again; the cause stays on the row until it ends. |
| `POST /api/m/mod/channels/{id}/unlock` | `{}` (`mod.channels`): `/unlock`, the same way; `409` `refused` without a lock. Takes archived threads and deleted channels too. |
| `GET /api/m/mod/active/channels` | `{"items", "people"}`: the locks that haven't ended, newest first, at most 500: `channelId`, `channelName`, `type`, `lock`, `moderatorId`, `reason`, `lockedAt`, `cause` (why the last attempt failed) and `canUnlock`. |
| `GET /api/m/mod/lockdown` | `{"lockdown", "unlocking", "people"}`: the one that lasts, or `null`: `id`, `moderatorId`, `reason`, `startedAt`, `endsAt`, `channels` (that it locks), `locked`, `locking`, `failed` (`channelId`, `channelName`, `type`, `cause`; those the viewer can see) and `hiddenFailed`; `unlocking` is how many channels an ended one still unlocks. |
| `POST /api/m/mod/lockdown/preview` | `{}` (`mod.lockdown`): `{"count", "held", "lacking", "silenced", "version"}`, what a lockdown would lock now, what is locked already, what the bot may not lock and (`silenced`) whether the viewer couldn't write either; `409` `refused` when that is nothing, no staff role exists or one is running. Locks nothing. |
| `POST /api/m/mod/lockdown` | `{"for"?, "reason"?, "version"}` (`mod.lockdown`; the preview's version): starts it. Answers the channel action, `running` while it lasts; `409` `conflict` when it would lock other channels than previewed, `409` `refused` while one is running. |
| `POST /api/m/mod/lockdown/end` | `{"id"?}` (`mod.lockdown`; the lockdown's): ends it. Answers the end's channel action, `running` until all are unlocked; `409` `conflict` while another runs. Without one, tries the channels an ended one still unlocks again at once; `409` `refused` when there are none. |
| `GET /api/m/mod/channel-actions` | The history, newest first: `{"items", "next", "people"}`. Filters `channel`, `moderator` (at most 25 each) and `action`, each repeatable; `before`, `limit`. |
| `GET /api/m/mod/channel-actions/{id}` | One channel action: `id`, `channelId`, `channelName`, `action`, `moderatorId`, `source`, `state` (`running`, `done`, `partial`, `failed`, `interrupted`), `cause`, `unclear` (Discord gave no clear answer), `createdAt`, `finishedAt`, `delay` (a slowmode's), a lock's `reason`, `endsAt` and `endChanged` (it only gave the lock being made another end), `kept` (permissions left as someone else set them), `lockdown` (`channels`, `done`, `null` until all were tried, and `failed`; a lockdown and its end have no channel) and `purge` (`asked`, `deleted`, `from`, `to` and the filters). |

A channel the viewer can't see, and a history row of one, is left out of the lists and `404` `not_found` by
its ID. A purge that stopped or failed on Discord's side still answers `200` with its row, which says so, and so does a lock. A deleted channel's lock is
shown to the owner and Administrators only.

An action runs the same checks and the same steps as its command
([architecture.md](architecture.md#moderation-actions)); its case has the source `dashboard`, and the
viewer as its moderator. For an action about a person the viewer and the person are read from Discord
for each request, never from the session or the bot's cache. The viewer's capability, Discord
permission, roles and timeout count as they are then: without the capability, or gone from the server,
it is `403` `missing_capability`, timed out `403` `timed_out`. A person who isn't in the server is
refused or taken as the command does, an ID no account has is `404` `not_found`, and while Discord
can't answer the request is `503` `discord_unavailable` and nothing is done; the same goes for a ban
that can't be looked up. A page closed halfway doesn't stop an action.

An action about a person whose answer got lost can be sent again: its dialog gives each press the same
random ID (`once`, at most 64 characters), and the bot does one action per viewer and ID. The next
request gets the first one's result, after waiting for it if it still runs; with another text or DM it
is `409` `refused` (`Already done: case 44.`). `discord_no_answer` is a result too, whatever the next
request asks for: the action may have been done. After `discord_failed` a later request tries again,
while those that waited get the same failure; any other failure did nothing and doesn't count. The
newest 256 IDs are kept in memory, so a restart in between forgets them. A request without `once` is
an action of its own.

An action result is `{"case", "dm", "problem", "change"}`: the case's number (`null` if it couldn't be opened),
the DM's fate (`sent`, `failed`, `off`, `skipped`, `""` for none) and what couldn't be recorded
(`case_not_recorded`, `dm_not_recorded`, else `""`), and what it did beside or instead of what it says:
`end_changed` (a temporary ban whose end was moved), `was_temporary` (one a ban made permanent),
`not_lifted` (a softban whose ban couldn't be lifted: its case is a ban) and `lift_unknown` (Discord
gave the lift no clear answer), else `""`. An action that wasn't done is an error:

| Error | Meaning |
|---|---|
| `409` `refused` | A check refused it; the message is the command's answer. |
| `502` `discord_failed` | Discord refused it; the message says why. |
| `502` `discord_no_answer` | Discord gave no clear answer: it may have happened. The message says so, and whether the DM was sent. |

Neither `502` can come from a warning, a note or a reason, whose only Discord call is the DM. Each
action done is a row in the [audit trail](#audit-trail) (`warning: 123, case 44`), and so is one with a
`502` (`kick: 123, failed`, `kick: 123, no answer from Discord`).

The list's filters: `member` and `moderator` (IDs), `action` and `source`, each repeatable for a
set; `active` (`true`: timeouts still running, opened in the last 29 days; `false`); `from` (inclusive) and `to` (exclusive) as
RFC 3339 times, `from` before `to`; `q`, what the reason contains (1 to 100 characters, `%` and `_`
literal), without 3 letters or digits in a row (`ab`, `---`) only with a `member` or with `from` and
`to` at most 90 days apart, else `400` `query_short`; with `before` and `limit`. `member` and
`moderator` take at most 25 people each (`MaxFilterIDs`; repeats count once, and at most 100
values are read), else `400` `bad_request` "At most 25 values of member.". An unknown parameter, a single one given
twice or a value that doesn't parse is `400` `bad_request` naming it. A search past the 2 s
statement timeout is `422` `too_broad`. How each filter is answered: [cases.md](cases.md#searching-cases).

## Anti-spam

The `antispam` module's section, "Anti-spam", with **Honeypot hits** under it in the navigation for holders of
`antispam.hits`: the messages posted in the honeypot and what the bot did about them, by member and date,
in every mode of the module. Page and API: [antispam.md](antispam.md#hits-on-the-dashboard).

## Shadow log

The `shadowlog` service's section, for holders of `shadowlog.view`: what each feature in Shadow, or a part of it that is
silent, would have done, by feature, member and date. What is stored, page and API:
[shadowlog.md](shadowlog.md).

## Tags

The `tags` module's section, "Tags", under `dashboard.use`: the list with search and Export, a new tag,
a tag's page, where holders of `tags.manage` edit the body, embed and options, add and remove aliases
and delete it, and the import (dry run, then import) for holders of `tags.import`. Pages, API and errors:
[tags.md](tags.md#dashboard).

### Text fields

Every field whose text the bot posts is one component (`web/src/components/post-text/`): the text of
tags, auto responses and stickies, an embed's texts, moderation reasons, the reason and closing
comment of GitHub filings, and the bot's status text and description. What is put in is what is stored,
so a limit counts it whole; the limit never cuts it, the form refuses. One Ctrl+Z takes it back, and
typing goes on behind what is back. A pasted text is never changed, but for its line breaks in a saved command's or saved reason's Reason,
which holds one line: they become spaces, as Enter does.

- **Emoji button**: a search over what this browser used last, the server's emoji and the standard ones
  in Discord's groups; on a narrow screen and for fingers a sheet. The pick replaces the selection, and
  the focus returns to the text.
- **`:` and two characters** list up to ten emoji at the caret: the one of that name, then names starting
  with it, then names holding it, the server's first in each. Up and Down choose, Enter or Tab puts it in,
  Escape closes the list for that word. A finished `:name:` becomes its emoji by itself. Never within a
  word, a time, a link, code or a `<:name:id>`, nor while an input method composes (a phone's keyboard,
  which composes every word, aside).
- **The server's emoji** are offered where Discord shows them: not in an embed's author and footer, nor in
  reasons, GitHub's texts and the bot's profile, which are plain. While they are slow, or can't be read,
  the standard ones still work.
- **`@` and `#`** with a letter list up to ten of the server's roles and channels, without @everyone and
  the categories, and put in the mention; `#123` stays an issue. They come from the lists the pages read
  anyway: the section's own, else the settings pages' for a viewer who sees those. A role's mention never
  pings, which the list says. A case's reason, a saved one or a saved command's included, takes channels only. Neither in the reason of a lock,
  GitHub's texts, or an embed's author and footer, where Discord shows the code; an embed's title and field names take channels only.
- **Placeholders**: the `{ }` button, or a typed `{`, lists every one the field fills, each with what it
  becomes and what the preview shows for it; Enter puts it in with the part to write (`text`, `a|b|c`)
  selected. A [date](tags.md#dates)'s formats show what each gives now, and stay listed while one is typed: the names
  (`{date:long}` aside, which is `{date}`) and two patterns to change; in an embed's author and footer the plain
  text they become, in UTC; in its links only the pattern without a space. With a pattern in the text its parts are
  explained under the field, and in a link a date that becomes a timestamp is named: "Shows as code: {date}". A tag's and an auto
  response's sets are in `web/src/components/fill-ins.ts`, a regex's groups among them; an embed's links have
  theirs too; a sticky fills none. `{mention}` and `{channel}` are filled everywhere, but listed only where Discord
  shows them: neither in an embed's author, footer and links, `{mention}` not in its title and field names either.
  What reads like a placeholder but isn't one there is named under the field: "Sent as written: {usr}".

### Embeds

Tags and sticky messages share an embed editor, and with the Test of an auto response one preview
(`web/src/components/embed.tsx`).

- **Editor**: title, title link and description always show. Color, author, fields, images and footer
  fold: folded while empty, open when filled, and open for as long as something in them is wrong (a text
  over its limit, a field without its name or value, a color that doesn't read, a refused save).
  A folded part says what it holds. What a save would drop can't be saved: an author or footer icon asks
  for its text, a title link or color alone for a title (`Required`).
- **Preview**: Discord's Markdown in the title and the field names (marks, code, links, times and channel mentions) and in
  the description and field values (also code blocks, headings, subtext, lists, quotes and mentions).
  Author and footer show as typed, as in Discord. A spoiler opens when pressed. Times are in the viewer's zone.
- **Mentions** show names: the viewer, the people the page names, at most five more members through the
  member search, and the roles (in their color) and channels a [text field](#text-fields) there offers.
  Others show their ID.
- The text is parsed into a tree (`discord-markdown-model.ts`) and drawn as elements, never as HTML; a
  link is `http` or `https` only.

## Auto responses

The `autoresp` module's section, "Auto responses", under `dashboard.use`: the rules with search, and
for holders of `autoresp.manage` a switch per rule, a new rule, editing with a **Test** box the bot
answers, on a sample message or an image, and deleting, and the import of Carl-bot's triggers (dry run, then import) for holders of
`autoresp.import`. Pages, API and errors: [autoresp.md](autoresp.md#dashboard).

## Sticky messages

The `sticky` module's section, "Sticky messages", under `dashboard.use`: the stickies of the channels
the viewer can see with their state and last post, and for holders of `sticky.manage` a switch per
sticky, a new sticky, editing and deleting. Pages, API and errors: [sticky.md](sticky.md#dashboard).

## Levels

The `levels` module's section, "Levels", under `dashboard.use`, with **Leaderboard** and
**Rewards** under it in the navigation: the members by XP, searchable by name or ID; the role rewards by level with each role's state and the role syncs waiting, and for
holders of `levels.rewards` (Manage Roles required) adding and removing rewards and **Sync roles**, the
dashboard's `kei-kun levels resync`; on the member page, unless Levels is Off, a **Levels** panel with the member's level,
rank, XP and messages, for holders of `levels.xp` the last changes to their XP and **Adjust XP**, for
those of `levels.rewards` **Sync roles**; for holders of `levels.cards`, **Cards**: the colour and
background of the rank and leaderboard images with a live preview
([levels.md](levels.md#cards)); for holders of `levels.import` (owner and Administrators),
**Import**: Amari's leaderboard export uploaded to a dry run with its report, then imported
([levels.md](levels.md#importing-from-amari)). Pages, API and errors:
[levels.md](levels.md#dashboard).

## Emoji

The `emoji` module's section, "Emoji", under `dashboard.use`: the server's emoji and slots, and for
holders of `emoji.add` adding by **Search** (7TV, previews through the bot), **Paste** and
**Upload**. Pages, API and errors:
[emoji.md](emoji.md#dashboard).

## GitHub

The `github` module's section, "GitHub", under `dashboard.use`. **Filing**: the account
issues are filed as and its repositories, for holders of `settings.view`, connected, tested and
disconnected by holders of `github.connect` (owner and Administrators until granted), and the
repositories' issue forms, each with a switch and, while it is on, how far back closed issues are shown
as possible duplicates, for holders of `settings.filing`. It replaces the
generated page of the `filing` group. Steps, API and refusals: [filing.md](filing.md).

*Filing* also has *Post button* (`settings.filing`) and the *Blocked members* (`github.filing`).

**Issues**, for holders of `github.filing` (Staff), lists what members filed from Discord, by state, member
and form; an issue's page has its text and history with **Retry**, **Close issue**, **Remove text** and
**Block**. The member page's panel *GitHub issues* has the member's latest and the block:
[filing.md](filing.md#staff).

**Fixes**, for holders of `settings.view`, lists the closed issues channels asked about and what each channel was
told, newest closing first, filtered by state: [github.md](github.md#fixed-replies).

### Delete data

**Delete data** in the header, for holders of `dashboard.member_data` (Administrators by default), deletes what the bot
keeps about the person: members, people who left, and anyone whose ID opens the page. It asks first, and can't be
undone. **Moderation history too**, off at first, also deletes the cases, kicks and bans, honeypot hits and filing block. It works whatever the features'
modes, and a second time does no harm. `POST /api/members/{user}/delete-data` takes `{"moderation": false}`.

| | What |
|---|---|
| Deleted | XP and its changes; cached, deleted and edited messages, and the copies of their files; joins, leaves and names; shadow log entries that name them, whole, also those about others too; ended temporary bans' schedules; their issue draft, and issues that weren't filed (one waiting is never sent); dashboard sessions and sign-ins |
| Emptied of them | kicks, bans and unbans in the timeline (their names; who did it and why stays); issues they filed (the issue's number stays, **Deleted member**); whom an issue's notice pings; purges of their messages; their ID in the audit trail's summaries |
| With **Moderation history too** | cases, the timeline's kicks, bans and unbans, honeypot hits (the honeypot's ban count falls with them), filing block |
| Stays | a temporary ban in force, with its case and those of their other bans, until it ends: delete again after; what they did as staff; what others wrote about them; the audit row of the deletion, with their ID |
| Out of reach | the bot's posts in log channels, issues on GitHub and the bot's list of them, [backups](operations.md#backups), the container's log (honeypot and spam hits quote the message); level roles in Discord |

Someone still in the server starts again from nothing with their next message. A file being copied during the deletion is
deleted by Logging's next hourly purge. If some of their files can't be deleted, the dialog and the audit row say
so (`problem` in the answer, `""` otherwise); the rest is deleted. Logging tries again every hour, or when it next starts.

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

Every change made through the dashboard (sections' `Post`, `Patch`, `Delete` and state-changing
`Raw` routes), every sign-out, sign-in and refused sign-in writes a row to `dashboard_audit`: the
member, method, route pattern, section, the final status (refusals included, but not a `429`
from the rate limit; `499` when the client left before an answer) and a one-line summary the section sets. A revocation found while reading
gets a row of its own. Rows are kept, except as [Delete data](#delete-data) says. A summary is written in the server's language (`shared.locale`)
at the time and kept as written: a later change of `shared.locale` doesn't rewrite older rows, and
rows written before summaries were translated stay English. Group names, setting keys and
revisions in it read the same in every language. A row that can't be written is logged at error and turns the health
row Degraded for 5 minutes; the change itself stands. Settings keep their own
[history](#settings-history) as well.

The Audit page's **Dashboard** tab reads it through `GET /api/audit`, under `dashboard.audit`: rows (`id`,
`userId`, `method`, `route`, `section`, `status`, `summary`, `at`) in `items`, newest first, keyset
on `id`, with `next` and `people` (the page's members, named as the member search names them). Filters, each at most once: `user` (an ID), `section` (a section's
name), `failed` (`true`: status `400` and above; `false`), `from` (inclusive) and `to`
(exclusive) as RFC 3339 times, `from` before `to`; with `before` and `limit`. Anything else is
`400` `bad_request` naming the parameter. A date range becomes id bounds first (the earliest and
latest rows of the range through the `(guild_id, at)` index), so a row whose time is out of step
with its id (two requests finishing together, or written after the clock stepped back) may fall on
the wrong side of a bound. The app shows each row's member (avatar and
name, the ID when nobody knows it, opening their [member page](#member-page)), its summary or else
its method and route, its section ("–" for the dashboard's own), its status and when; Filters
takes a member's ID, and offers the sections the app has pages for. The app's
**To** day includes that whole day.

The **Server link** tab reads `GET /api/binding` (`dashboard.setup`, the owner and Administrators by default): every bind, adoption and
unbind of the bound server in `binding_log` (`id`, `at`, `action`: `bound`, `adopted` or
`unbound`, `guildId`), newest first, keyset on `id`, with `before` and `limit`. A server bound
before keeps its rows, unread while another is bound.

## Messages API

The Messages section (`modlog`) serves the recorded deletes and edits ([logging.md](logging.md#message-log))
to every holder of `modlog.messages`, for every logged channel, private ones included. The control is
`modlog.ignored_channels` ([ADR 0013](adr/0013-dashboard-history-and-actions.md) §4): an ignored
channel is never recorded, and its rows recorded before it was ignored are hidden from every list
while it stays ignored (threads and forum posts with it), as are the rows of a channel made a log
channel; un-ignoring it shows them again until `message_log_ttl` purges them.

| Route | What |
|---|---|
| `GET /api/m/modlog/messages` | `{"items": [entry…], "next", "people": {id: person}, "from", "threads": {id: name}}`, newest first, keyset on the row's `id`. |
| `GET /api/m/modlog/channels` | `{"channels": [{"id", "name", "type", "position", "parentId"}]}`: the server's channels that hold messages (text, announcement, forum, media, and voice and stage channels for their text chat) from the bot's cache, minus the log channels and the ignored ones, by position. |
| `GET /api/m/modlog/files/{attachment}` | The bytes of the bot's copy of a file, with ranges ([attachment copies](logging.md#attachment-copies)). `404` unless the list above would show an entry with the file now: not for a message that is still up and unedited, a hidden channel's, or one past the retention. Counts in the file limit; `no-store`. |
| `POST /api/m/modlog/files/{attachment}/remove` | Needs `modlog.files.remove` too (Administrators by default). `{}` in; `{"copies"}`: the file's copies are deleted, whoever posted it, and its content is never copied again. `404` as above. Audited as `file <id>: removed (<n> copies)`. |

An entry is `id`, `kind` (`deleted`, `edited`), `messageId`, `channelId` (the thread for a message
in one), `parentId` (the thread's channel, else `null`), `authorId` (`null` for a delete of a
message that wasn't cached), `cached`, `bulk`, `content` (the deleted text, or an edit's before),
`after` (an edit's text after, else `null`), `attachments` and `afterAttachments` (`null` for a
delete), each `{"id", "filename", "url", "size", "contentType", "expiresAt", "copy"}` with `expiresAt`
read from the CDN link's `ex` (`null` without one, or past a year ahead: a hint, Discord may
remove a file sooner)
and `copy` as below, `sentAt`, `at` (when it was recorded) and `jump` (the message for an edit, the channel for a
delete). `people` names every author on the page, the newest row's name and avatar as the hint;
`from` is where the list's range starts (`from` as given, else the default before `to` or now,
never before the retention); `threads` names the page's threads and forum posts the bot's cache
holds.

`copy` is `{"state", "url", "size", "kind"}`, or `null` for a file the bot never tried to copy. `state` is `stored`,
`too_large`, `skipped` (over its author's hourly limit), `failed`, `gone` (Discord had dropped it) or `removed`;
`url` is the route above, `""` unless stored. `kind` comes from the bytes, never from the name or Discord's type:
`image` (PNG, JPEG, GIF, WebP) and `video` (MP4, WebM) open in the page; everything else, HTML, SVG and PDF
included, is `other` and only ever a download. The answers carry `nosniff`, a sandboxing CSP and
`Cross-Origin-Resource-Policy: same-origin`. The page loads an image over 2 MB, and any video, only on a tap; what the browser can't show
it offers as a download. In an edit's diff, and in its text after when that is too long to diff, a file taken off is
struck through and marked *Taken off*.

Filters: `author` and `channel` (IDs, repeatable, at most 25 each, 100 values with repeats; a
channel or forum includes its threads and posts, and a thread's own ID matches nothing; a hidden
channel's ID is dropped, so asking only for hidden channels gives an empty page), `kind`, `from` (inclusive) and `to` (exclusive) as RFC 3339 times on `at`,
`q` (text in the old or new text, any case, 1 to 100 characters), `message` (one message's rows),
`before` and `limit`; each but `author` and `channel` at most once. Without `from` the list covers
the 7 days before `to` (or now), or the retention if shorter; `message` has no default and finds a
message's rows at any date within the retention. A range is at most `message_log_ttl` long, and at
most 31 days with `q`, else `400` `range_too_long`; without `to` it runs to now. Every list starts
no earlier than now minus `message_log_ttl`, so rows past it that the hourly purge hasn't reached
yet are never shown. A cursor at or below id 0 is `400` `bad_cursor`. The range becomes id bounds first
(the first rows recorded at or after each end, on the `at` index), so a text search reads at most
the range's rows (`TestScaleMessagesList`); a search the 2 s statement timeout stops is `422`
`too_broad`.

## Limits

| Limit | Default | Per route |
|---|---|---|
| Request body | 64 KB (`413` `too_large`) | `RawOpts.BodyLimit` |
| Request context | 15 s (`503` `timeout` when a handler returns the deadline) | `RawOpts.Timeout` |
| Reading the request | 15 s (`http.Server` `ReadTimeout`; headers 5 s, at most 16 KB) | `RawOpts.Timeout` |
| Writing the response | 30 s (`http.Server` `WriteTimeout`) | `RawOpts.Timeout` plus 5 s |
| Shutdown | 5 s for requests in flight, then their connections close | none |
| Requests per signed-in member | 240 reads and 30 changes a minute ([rate limits](#sessions-and-access)) | `RawOpts.Files`: 600 file downloads a minute instead of reads |

A `Raw` route with its own timeout gets its connection's read and write deadlines moved through
`http.ResponseController`, so a long download or import isn't cut at the server's limits. Its
handler may stream: the writer it gets supports `Flush` (`http.Flusher` or
`http.ResponseController`). A panic after part of a response is out drops the connection, so a
client never takes a truncated response for a complete one.

## Health and failures

The `dashboard` row in `/status` is OK or Degraded, never Down, so the dashboard never takes the
bot's health check down and moderation never depends on it. It is Degraded when:

- it isn't serving: the port is in use or the server failed (the bot retries with backoff);
- the app isn't built: `DASHBOARD_WEB_DIR` has no `index.html` (the log names the directory). The
  API still runs and every page answers `503` "Dashboard not built." A build placed there later is
  served without a restart;
- an audit row failed to write in the last 5 minutes;
- a sign-in or access check failed on Discord's side in the last 5 minutes.

Its figure is *Sessions*, the live ones (up to 1000, then `1000+`; not in setup mode). The listen
address and an error's text are in the log.

## Adding a section

A section is a `webapi.Provider` (`internal/webapi`): a name (`[a-z0-9-]`), a title, `Cap()` (the
capability that views it, required on every route of the section; `webapi.CapUse` when every staff
member may view it), and `API`, which registers endpoints with `webapi.Get`, `Query`, `Post`,
`Patch`, `Delete` or `Raw`, each on `r.Need(cap)`, the capability the route needs besides the
section's (the section's own when it needs no more). A route outside `Need`, or a capability nobody
declared, fails `dashboard.New`; the module declares its capabilities (`core.Capable`,
[access.md](access.md)). A check that depends on data (what a row offers this viewer) uses
`Viewer.Can`. A handler that changes
something calls `webapi.SetAuditSummary` with a one-line summary for its audit row. They mount under
`/api/m/<name>/`. Handlers return a value (sent as JSON) or an error: a `*webapi.Error` is shown as
it is (status, code, message, per-field problems), anything else is a logged `500` (a `502` or `503` of a section, Discord failing, is logged at warn). `Get` routes
answer `HEAD` too. Request bodies
are decoded refusing unknown fields; responses write empty lists as `[]`, never `null`. Providers
are listed in `buildHost` (`cmd/kei-kun/main.go`), in navigation order.

**Lists** ([ADR 0013](adr/0013-dashboard-history-and-actions.md) §3) answer a `webapi.Page[T]`
(`{"items": [...], "next": "..."}`, newest first, `next` empty on the last page) and page by
keyset, never by offset: `?before=` is a cursor `webapi.Cursor` made from the last row's sort key,
read back with `webapi.DecodeCursor` (anything it didn't make is `400` `bad_cursor`); every filter
is applied again on each page. `webapi.Limit` reads `?limit=`: 50 by default, 1 to 100, else `400`
`bad_request`. A text filter is `q`, read with `webapi.Text` (trimmed, 1 to 100 characters, no control characters, once,
else `400`); `webapi.Params` refuses any parameter a list doesn't take (`400` `bad_request`). A
list names people with the `people` resolver it is given (`Resolve`, with the names its rows
recorded as hints) and answers them in a `people` map beside its items. Queries run inside `db.Read`: a `READ ONLY` transaction (a guard against a query
that writes by mistake, not a sandbox) with a 2 s statement timeout and custom plans (`plan_cache_mode`), so a reused statement is planned for its values. A statement Postgres cancels
(SQLSTATE `57014`: the timeout, or an operator's `pg_cancel_backend`) makes the request `422`
`too_broad` ("Too broad. Narrow the search."), logged at info with the real reason; the request
deadline stays `503` `timeout`. Reads aren't audited.

The wire types a section declares go in its package's `api.go`, listed in `tygo.yaml`; `make
generate` writes their TypeScript declarations to `web/src/api/gen/`.

Its pages are a folder `web/src/sections/<name>/` whose `routes.ts` (or `routes.tsx`) exports
`section`: `name` (the provider's), `routes` (React Router routes relative to `/m/<name>/`) and
optionally a `cap` (a capability all its pages need besides the section's, for a section whose API also
serves viewers without it: they see neither the entry nor the pages), a navigation `icon`,
`tabs` (a feature module's: each a `path`, `label`, `page`, and optionally other words for the [search](#search) (`search`), a `cap`, `was` (its old paths), `alone` (the tab
is there while the feature isn't running too), `groups` and `settings` (settings edited there instead of on the Settings tab); with them
the section is a [feature page](#feature-pages), and `routes` holds what the tabs lead to; `[]` for
one of settings alone), `featureTab` (a tab on every feature's page: Settings and Shadow log are the settings' and the shadow log's) and
`memberPanels`, the section's panels on the [member page](#member-page): each an `id`, a `title`
(a catalog message), a `place` (`header`, `side`, `main` or `actions`, beside the page's buttons without a heading; by default `main`), an `order` (lower
first, by default 100; then by section name), an optional `cap` (shown only to viewers holding that
capability; the panel's routes still check it), an optional `running` (left out while the feature is Off, where its section is there then) and a `component` given `userId`, `hasSection(name)`
(whether the viewer has that section, for links into it) and `can(cap)`. A panel calls its own section's endpoints;
the page adds its heading, card, phone tab and error boundary. `auditTab` (`title`, `component`) is a
tab of the section's own on the [Audit page](#audit-trail), at `/audit/<name>`. The navigation title is the provider's `Title()`, a catalog message (`core.Msg`) the server renders per request in `/api/me`. Pages call the API
through `useApi()` (`get`, `send`) inside TanStack Query; the client adds the CSRF header and turns
failures into `ApiError`.

Handlers are tested directly: `httptest.NewRequestWithContext` with `webapi.WithViewer` for the
signed-in member, no server or Discord.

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
   from the bot's role: the overview names it.
