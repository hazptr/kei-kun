# 0006. Dashboard web foundation: Go JSON API and a React SPA

- Status: Accepted
- Date: 2026-12-12
- Deciders: the maintainer

## Context

Staff need a web dashboard: settings, history, actions. It is the only part of the bot that faces the internet and the only
one that isn't Go, so sign-in, access, HTTP security, the audit trail and the front-end toolchain are decided here, once, for
every page.

The bot is one process with one database, serving one server. Moderation must not depend on the dashboard. A feature's data
may be queried only by the package that owns it ([ADR 0003](0003-module-architecture.md)), and settings are validated in Go
([ADR 0004](0004-settings-in-database.md)).

## Options

| Question | Chosen | Rejected |
|---|---|---|
| Pages | A single-page app on a JSON API | *Go templates with htmx* |
| Packages | A server, and a contract that sections implement | *One package with every endpoint*: it would query other features' data |
| Router | `http.ServeMux` | *chi*: a dependency for a few wrappers. *huma*: takes over routing, validation and errors |
| The member's roles | Scope `identify`, then the bot's REST client | *Scope `guilds.members.read`*: no permissions or owner, and a user token to keep. *The gateway's cache*: empty at start, stale while disconnected |
| Sessions | A random token, its hash in Postgres | *Signed cookies*: a key to configure, no revocation |
| Sign-in state | A sealed cookie | *A table row*: strangers can fill it |
| CSRF | A header with a token bound to the session | *Double-submit cookie*: a sibling subdomain can write it. *A constant header*: not tied to the session |
| Built app | A directory in the image | *`go:embed`*: every Go build and test needs Node or a placeholder that can ship by mistake |
| Inline styles | Allowed | *A nonce*: rewrites `index.html` per response, and each library inserts styles its own way |
| API types | tygo, from Go | *OpenAPI*: needs huma, and Node to check a Go change. *guts*: a generator to maintain. *By hand*: drift |
| Tools | pnpm and Biome | *npm*: phantom dependencies, build scripts run. *ESLint and Prettier*: several packages to keep in step |

## Decision

### 1. Layout

- **`internal/webapi`** is the contract. Any feature may import it; it has no server, sign-in or SQL.
- **`internal/dashboard`** is the server, **`internal/settingsapi`** the settings section, **`web/`** the app.
- Only `cmd/kei-kun` builds the editors (`dashboard`, `settingsapi` and the settings CLI); no other package may import them.

### 2. Sections

- **A section is a `webapi.Provider`**: endpoints under `/api/m/<name>/`, pages under `/m/<name>/`. `main` lists them in menu
  order; the host doesn't know them.
- **Every route names the capability it needs** ([ADR 0018](0018-access-control.md)), and the section names the one that
  views it. A route without one, a duplicate or a conflicting pattern is an error at start, never a panic.
- **The method carries the rules.** `Get` and `Query` (a `POST` that changes nothing) aren't audited and force no access
  check. `Post`, `Patch` and `Delete` are audited (§4) and force one (§7). `Raw` is for what JSON can't carry.
- **Wire types are declared per section**, in its `api.go`: no internal type goes on the wire. An empty list is `[]`, never
  `null`; unknown members in a request are refused.
- **One envelope for failures**: `code`, `message`, `fields`, and a request ID for internal errors, whose cause is only
  logged. Clients branch on `code` alone ([ADR 0007](0007-internationalisation.md) §6).
- **A section changes data through its owner**, with the viewer as the author.
- **In the app, a section is a folder** under `web/src/sections/`, found at build time, so adding one edits no shell file.
  The menu has the sections `/api/me` lists, which are the ones the viewer may open.

### 3. Routes

- **`/api/` never reaches the app**: an unknown path or a wrong method gets the envelope. Everything that isn't a route is
  the app, which is public because it holds no data.
- **Two API routes are public**, and no section can add one. `/api/setup` says whether the bot is in its server, with the
  invite link: signing in needs the bot in the server. `/api/brand` is the bot's name and avatar, which anyone can see on
  Discord. They read only memory and allow 60 requests a minute per address. There is no overall limit: strangers could use
  it up and starve the setup screen.
- `/privacy` is [ADR 0036](0036-privacy-page.md)'s. All routes: [dashboard.md](../dashboard.md#what-it-serves).

### 4. Sessions and the audit trail

- **The token** is 32 random bytes, new at every sign-in; the database has its SHA-256, so a leak yields no usable token. The
  CSRF token is derived from it: no column, no key.
- **A session ends** after 24 hours without use or after 7 days. A change counts as use, and a request the app marks as
  caused by the viewer (`X-Active`). Polling doesn't, or an open tab would never sign out.
- **Every change writes one audit row**: who, the route, the status, a summary. Refusals are in it too, once they passed CSRF
  and the rate limit, so forged requests can't fill it. Reads aren't audited, except one that finds the viewer's access gone.
- **The row is written after the status is known.** If that fails, the change stands, the error is logged and the health row
  is Degraded for 5 minutes. Rows are kept; only deleting a member's data removes or redacts them.

### 5. Cookies

- `HttpOnly`, `Path=/`, and with an `https` base URL `Secure` and named `__Host-…`. The scheme comes from the configuration:
  behind a proxy the server sees plain HTTP. One constructor makes them all.
- **`SameSite=Lax`, not Strict**: Strict drops the cookies on the way back from Discord and on links posted in Discord.

### 6. Signing in

- **OAuth2 authorization code with PKCE**, scope `identify`, no consent screen for a returning user.
- **Nothing is stored before the callback.** The state, the verifier and where to land are in a cookie sealed with AES-GCM
  for 10 minutes, which also binds the sign-in to the browser that started it. The key is drawn at start: nothing to
  configure, and a restart only makes someone click again.
- **Discord's token reads who the user is and is dropped.** The code exchange and that read have an HTTP client of
  their own and 10 seconds together, so they never touch the bot's rate limits.
- **`iss` isn't checked**: it protects clients of several providers, and there is one.
- **Where to land** (`next`) must be a path on the dashboard outside `/api` and `/auth`, after decoding and cleaning; else
  `/`.
- **Limits**: 30 code exchanges a minute overall, 10 sign-ins started a minute per address and 600 overall. Each cookie
  reaches Discord once.
- **Failures block an address**: 5 within 10 minutes for 15 minutes, doubling up to an hour. Only a sign-in this browser
  really started counts, and only when it ended refused or expired. So a page that points its visitors at the callback can't
  block them, nor sign them out. The state is in memory, for 4,096 addresses.
- **The block is off behind a proxy that isn't configured** (§10), where every visitor would share one address.
- Codes, tokens, states and cookies are never logged; a blocked address is logged as a hash.
- Outcomes and exact rules: [dashboard.md](../dashboard.md#discord-sign-in).

### 7. Access

- **The rule is the capability `dashboard.use`**, asked of the member as Discord's REST API gives them. So the dashboard
  works while the gateway is down. A member still in screening is refused.
- **The member is read again** before any request when the last check is over 5 minutes old, and before a change when it is
  over 30 seconds old. Someone who lost a role reads for 5 minutes at most and changes things for 30 seconds. One check
  serves all of a viewer's concurrent requests. A changed grant applies at the next request.
- **Refused**: all sessions of the user are deleted. **Discord failing**, which is any error but its *unknown member* or
  *unknown user*: nothing is served, the session is kept, and Discord isn't asked again about that user for 10 seconds.
- **Signing out asks only for the session and CSRF**, so an outage or a lost role never keeps anyone signed in.
- **A timed-out member** reads but changes nothing ([ADR 0025](0025-moderation-tools.md) §10).

### 8. The settings API

- **Forms are generated from the Go specs.** The app has no rules of its own and shows the server's verdict per field, so
  there is one validator for the dashboard and the CLI.
- **Values are JSON as the document has them.** A save sends only the changed and the reset keys, with the revision it was
  based on. If another save came first, the answer is `409` with the current group, and nothing is overwritten. That stored
  group is also put in use, or the bot would run behind what the page shows.
- **A group needs its own capability**, and a protected setting one more. Channels the viewer can't see are left out of the
  pickers and shown as a bare ID. Routes and shapes: [dashboard.md](../dashboard.md#settings-api).

### 9. Static files

- **The directory is opened for each request**, through `os.Root`, which refuses paths and links that lead out of it. A build
  placed or replaced later is served without a restart.
- **Files under `/assets/`** have their hash in the name and are cached for a year. A missing one is `404`, never
  `index.html`, so that a stale page doesn't load HTML as a script. Everything else is revalidated by `ETag`, without
  `Last-Modified`: after a rollback the older file must not count as unchanged.
- **`index.html` is served as built**, so a static host could serve the directory. Without a build the API still runs and
  pages answer `503`, naming no path; the log does.

### 10. Configuration

- It is **process configuration**, in environment variables ([configuration.md](../configuration.md#dashboard)): the
  dashboard can't configure how it is reached. Without `DASHBOARD_BASE_URL` it is off, and the API serves
  only the CLI, behind a gate of its own ([ADR 0043](0043-local-api.md)). No key is configured (§4, §6).
- **The public scheme and host come only from the base URL**, never from a header.
- **A client's address is read from a header only when the peer is a trusted proxy.** Ranges wider than `/8` (`/16` for IPv6)
  are refused as mistakes. An IPv6 client counts as its `/64`, as one user has that many addresses.
- **The optional tunnel shares the bot's network namespace**, so its peer address is always loopback. A network of its own
  with a fixed subnet can overlap with others on the host, and then even a plain start fails.

### 11. The request path

- **Order**: recover, headers, host check, log, timeout (15 seconds), body limit (64 KB); under `/api` then session, CSRF,
  rate limit ([ADR 0013](0013-dashboard-history-and-actions.md) §3), access, capability. CSRF comes right after the session,
  so a forged request changes nothing, costs no limit and asks Discord nothing.
- **CSRF is three checks** on everything but `GET` and `HEAD`: Go's `http.CrossOriginProtection`, the content type
  `application/json` (`multipart/form-data` only on a route that says so), and the session's token in `X-CSRF-Token`. There
  are no CORS headers. A `GET` never changes state.
- **Another `Host` gets `421`**, against DNS rebinding. The request log never has query strings, cookies or bodies.
- **Scripts are strict**: only our own files, no inline script, nonce or `eval`. Even the theme is set by a file,
  `/theme.js`, before the first paint. **Inline styles are allowed**, a known gap: an injected style could restyle a page or
  leak attribute values to Discord's CDN, the one foreign image origin. It can't run code. Media are our own origin's.

### 12. Front-end toolchain

- **Node stays in `web/`.** Go builds, tests, lint and the check of the generated types don't need it.
- **Node and pnpm are pinned**; CI checks that the image uses the same Node. Dependencies run no build scripts, and a version
  must be 7 days old, so that a hijacked release is likely found first. Dependabot, not Renovate: there is no app to install.
- **TypeScript is strict; Biome formats and lints.** The rules are in [code-standard.md](../code-standard.md#web).
- **A runtime dependency needs the maintainer's yes.** There is no form, state or CSS-in-JS library: the forms are generated,
  and the server validates.
- **Every request goes through one API client**, handed down by context, so tests pass a fake. The app and the binary are
  built from one commit into one image, so they can't drift apart.

### 13. Lifecycle and health

- **The dashboard is a module**: if it can't listen, the host retries with its backoff. At shutdown, requests in flight have
  5 seconds. Its health row is Degraded at worst,
  never Down, so a broken dashboard doesn't fail the container's health check.
- **It doesn't need the gateway.** Before the bot has its server ([ADR 0012](0012-server-binding.md) §4) it serves the app
  and the two public routes, and nobody can sign in.

### 16. The overview

- **It answers one question: does anything need me?** `All OK`, the features in Shadow, or what needs attention, the broken
  ones first and then those a new invite fixes. A feature that is Off needs nothing.
- **It never says `All OK` on old data**: when loading fails or the last answer is too old, it says so instead.
- **Features keep one order** whatever their state, so rows don't jump. Technical figures are folded.
- **It shows what `/status` shows**, from the same report. Names come from caches, never from a call to Discord. Every reader
  with `dashboard.health` sees every problem; others see only the modes.

## Consequences

- A new section gets sign-in, access, CSRF, headers, errors, audit and logging without touching the server or the shell.
- While Discord's API is down nobody can sign in, and open sessions stop at their next check. Moderation goes on.
- Someone with many addresses can keep new sign-ins busy through the overall limits. Open sessions aren't affected.
- A restart forgets blocks and limits, and fails the sign-ins in flight.
