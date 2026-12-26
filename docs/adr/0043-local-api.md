# 0043. The CLI goes through the running bot

- Status: Accepted
- Date: 2026-12-26
- Deciders: the maintainer

## Context

Most of what the dashboard changes can't be done from a shell. A command that writes the database from its own process doesn't
help: rules, tags, stickies and settings are held in the bot's memory, and each feature would need its checks and its audit a second
time. The dashboard's API has all of it, but only behind a browser's session, and only when the dashboard is on.

The CLI is for the maintainer and scripts of theirs. It needs no stable interface, but it must be as safe as the dashboard.

## Decision

1. **A Unix socket in the container.** The bot serves its API on `kei-kun/cli.sock` in the temporary directory, in a directory of
   mode `0700`; both ends check that it is their own user's. `CLI_SOCKET` moves it and has to be an absolute path: Go opens `@name` as an
   abstract socket, which belongs to the network namespace, and the tunnel's container shares the bot's. A path isn't
   reachable from there.
2. **A mux and a gate of its own.** The routes are mounted twice: for the web server behind the dashboard's gate, for the socket
   behind the local one. Which gate a request meets is decided by the listener it came in on, never by something in the
   request. The local mux keeps panic recovery, the request log, limits, timeouts, the check of each route's capability, the error envelope and
   the audit. It has no host check, browser headers, session, CSRF token or rate limit, and no route that is about a
   session or a visitor's address.
3. **The API is always there**, with the module `dashboard`. The web server, sign-in and their health rows come only with
   `DASHBOARD_BASE_URL`. Without a server bound there is no API and no socket.
4. **A socket that fails never stops the bot.** The health row is Degraded and the job tries again. A file left by a crash is removed
   once a connect to it is refused; if it answers, another bot runs, and this one serves none.
5. **Who acts.** Without a name it is the bot, with its roles from the cache and as an administrator: no call to Discord, so it works while Discord
   doesn't. `Kei-Kun-By` names a member (an empty one is refused, so a lost name never gets the bot's rights): Discord is asked about them, they need `dashboard.use`, and they can do what they
   could on the dashboard. The check touches neither their sessions nor the web's back-off. It keeps rights apart and proves nobody:
   whoever can run a command in the container has the bot's token and database anyway.
6. **The audit says how**: `dashboard_audit.via` is `dashboard` or `cli`, and the Audit page shows `CLI`. Cases and the other histories
   go on saying `dashboard`.
7. **`kei-kun settings` still writes the database itself**, so it works without the bot. Then it asks the bot to put the group in use:
   `Group.Set` with an empty change on version 0, which always conflicts, installs the stored row and writes nothing. The
   answer is the settings page's: applied, or a restart is needed. The history says `cli`; there is no audit row.
8. **Commands come from the routes.** The running bot makes a table of commands of the sections it mounted, their request and
   answer types and the comments in `api.go`, and serves it on the socket only. The command line knows no feature: it reads the
   table, sends the request as raw JSON and prints the answer. A feature gives at most the path its section is about
   (`Router.Home`) and the defaults of a new record (`default:` tags), and a test fails for a route without a command. An edit
   reads the record first and sends every field back with the version it read, so nothing is lost and a stale one is refused. A
   number, ID or time that isn't given is refused instead of becoming 0, and deleting takes `--yes`. After a change the answer is
   compared with what was sent: a value that is gone is named and the exit status 1. An empty value clears a text only, never a list.
   A file comes through standard input, is read whole before anything is sent, and goes out as the web's form. An import says in its
   answer what it left out, and then the command fails; without a dry run it takes `--yes`. An export is written as it came. A change that reaches
   many people or is hard to undo takes `--yes` too (`Router.Confirm`). A secret comes through standard input only and is never
   printed. When it isn't known whether a change was made, the command says so, and names the ID that makes a repeat harmless where
   the route takes one.

This amends [ADR 0004](0004-settings-in-database.md) §8 (a CLI write applied at the next start), [ADR
0006](0006-dashboard-web-foundation.md) (one gate, and an API only with the dashboard on) and [ADR 0019](0019-dashboard-first.md) §1 (the CLI is for
emergencies and scripts). The dashboard stays first: a feature is done when its page is.

## Turned down

- **Loopback TCP with a secret**: a way in from the network, for the tunnel's container first of all.
- **The public address with a session made up in the database**: a forged session, however good the reason.
- **Features that write the database from the command's process**: nothing applies until a restart, and checks and audit exist twice.
- **A command written for each feature**: a second editor to keep level with every page.
- **The types compiled into the command**: it would need the modules' setup to know the routes, and could disagree with the bot
  that runs.
- **Full rights, with the member's name as a label**: it blames people for what they couldn't have done.

## Consequences

- A feature's routes are open to the CLI as soon as they exist, with the same checks and audit.
- A command needs the bot's container (`docker compose exec`). One in a container of its own (`run`) finds no bot.
- Whoever gets a shell in the container as the bot's user can do everything the bot can. That was so before.
