# Dashboard

The staff dashboard is a web app served by the bot's own process: a JSON API in Go and a
single-page app built into a directory of the image
([ADR 0006](adr/0006-dashboard-web-foundation.md)). It is being built in slices; this page grows
with them.

Status: the server runs (headers, host check, static files, the API's routing and error envelope),
with sessions, access rechecks, CSRF protection and the audit trail. Discord sign-in comes next;
until then no session can be created, so every API route answers `401`.

## Turning it on

Set `DASHBOARD_BASE_URL` to the origin users open ([configuration.md](configuration.md#dashboard)).
Unset, the bot opens no port. Locally:

```sh
DASHBOARD_BASE_URL=http://localhost:8080 DASHBOARD_WEB_DIR=$PWD/web/dist ./kei-kun
```

Published, the bot listens on the compose network (`DASHBOARD_LISTEN=:8080`) behind a
TLS-terminating reverse proxy, with an `https` base URL. The proxy must pass the public `Host`
through: any other host is refused with `421`. The server reads no `X-Forwarded-*` headers.

## What it serves

| Path | What |
|---|---|
| `/api/me` | The signed-in member (ID, name, avatar, whether they are an Administrator or the owner), the session's CSRF token, and the sections in navigation order (each with `adminOnly`). |
| `/api/status` | What `/status` shows: version, start time, the gateway's state and latency, and each module's health row (the dashboard's listen address, web directory and listen error only for the owner and Administrators). |
| `/api/logout` | `POST`: ends the session and clears its cookie. |
| `/api/m/<section>/…` | Each section's endpoints. |
| `/api/…` | The JSON API: every route needs a signed-in staff member. Failures use one envelope, `{"error": {"code", "message", "fields": [{"field", "code", "message"}]}}`: `code` is stable, `message` is text rendered by the server (English for now), shown by the app as it is. Internal errors add a request ID. |
| `/auth/login`, `/auth/callback` | Discord sign-in (not available yet). |
| anything else | The built app from `DASHBOARD_WEB_DIR`. Paths that aren't files get `index.html`, so the app's own router takes them. |

Every response the dashboard writes carries a Content Security Policy without inline script,
`nosniff`, frame and referrer restrictions, and HSTS with an `https` base URL (the HTTP server's
own answers to malformed requests don't). API, sign-in and error responses are never cached; hashed
files under `/assets/` are cached for a year; `index.html` and other files are revalidated by
`ETag`.

## Sessions and access

Signing in creates a session: a random token in an HttpOnly cookie (`__Host-kei_session` with an
`https` base URL, `kei_session` on `http`), stored only as its SHA-256. A session ends after 24 hours
without a request or 7 days after sign-in, whichever comes first, and at sign-out; each sign-in
gets a new token. Expired sessions are deleted hourly.

Access is staff only: the server owner, members with Administrator, and members with a role in
`shared.staff_roles`. It is checked again during the session: before any request when the last
check is more than 5 minutes old, and before a change when it is more than 30 seconds old. A member
who is no longer staff loses every session at that check (`401` `revoked`); while Discord can't be
reached the dashboard refuses those requests (`503` `discord_unavailable`, for 10 seconds without
asking again) and keeps the session.
Sign-out needs no check. Some routes are for the owner and Administrators only (`403`
`admin_only`).

Every `POST`, `PUT`, `PATCH` and `DELETE` under `/api` must come from the dashboard's own origin
(`Sec-Fetch-Site`, else `Origin`), with `Content-Type: application/json`, and carry the session's
token from `/api/me` in `X-CSRF-Token` (a `DELETE` without a body too); otherwise it is refused
with `403` `csrf`, before anything else about the request is looked at. The server sends
no CORS headers.

## Audit trail

Every change made through the dashboard (sections' `Post`, `Patch`, `Delete` and state-changing
`Raw` routes), every sign-out, sign-in and refused sign-in writes a row to `dashboard_audit`: the
member, method, route pattern, section, the final status (refusals included; `499` when the client
left before an answer) and a one-line summary the section sets. A revocation found while reading
gets a row of its own. Rows are kept. A row that can't be written is logged at error and turns the health
row Degraded for 5 minutes; the change itself stands. Settings keep their own history as well.

## Limits

| Limit | Default | Per route |
|---|---|---|
| Request body | 64 KB (`413` `too_large`) | `RawOpts.BodyLimit` |
| Request context | 15 s (`503` `timeout` when a handler returns the deadline) | `RawOpts.Timeout` |
| Reading the request | 15 s (`http.Server` `ReadTimeout`; headers 5 s, at most 16 KB) | `RawOpts.Timeout` |
| Writing the response | 30 s (`http.Server` `WriteTimeout`) | `RawOpts.Timeout` plus 5 s |
| Shutdown | 5 s for requests in flight, then their connections close | none |

A `Raw` route with its own timeout gets its connection's read and write deadlines moved through
`http.ResponseController`, so a long download or import isn't cut at the server's limits. Its
handler may stream: the writer it gets supports `Flush` (`http.Flusher` or
`http.ResponseController`). A panic after part of a response is out drops the connection, so a
client never takes a truncated response for a complete one.

## Health and failures

The `dashboard` row in `/status` is OK or Degraded, never Down, so the dashboard never takes the
bot's health check down and moderation never depends on it. It is Degraded when:

- it isn't serving: the port is in use or the server failed (the bot retries with backoff);
- the app isn't built: `DASHBOARD_WEB_DIR` has no `index.html` (the row names the directory). The
  API still runs and every page answers `503` "Dashboard not built." A build placed there later is
  served without a restart;
- an audit row failed to write in the last 5 minutes;
- an access check failed on Discord's side in the last 5 minutes.

Its fields are the listen address, the web directory and the live sessions (up to 1000, then
`1000+`).

## Adding a section

A section is a `webapi.Provider` (`internal/webapi`): a name (`[a-z0-9-]`), a title, and `API`,
which registers endpoints with `webapi.Get`, `Query`, `Post`, `Patch`, `Delete` or `Raw`, on
`r.Admin()` for those only the server owner and Administrators may use. A handler that changes
something calls `webapi.SetAuditSummary` with a one-line summary for its audit row. They mount under
`/api/m/<name>/`. Handlers return a value (sent as JSON) or an error: a `*webapi.Error` is shown as
it is (status, code, message, per-field problems), anything else is a logged `500`. `Get` routes
answer `HEAD` too. Request bodies
are decoded refusing unknown fields; responses write empty lists as `[]`, never `null`. Providers
are listed in `buildHost` (`cmd/kei-kun/main.go`), in navigation order.

The wire types a section declares go in its package's `api.go`, listed in `tygo.yaml`; `make
generate` writes their TypeScript declarations to `web/src/api/gen/`.

Handlers are tested directly: `httptest.NewRequestWithContext` with `webapi.WithViewer` for the
signed-in member, no server or Discord.
