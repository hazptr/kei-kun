# 0012. Server binding: first-time setup without GUILD_ID

- Status: Accepted
- Date: 2026-12-12
- Deciders: the maintainer

## Context

The bot serves one server. Which one should be picked in Discord's own invite screen, not copied as an ID into a file.

So the bot starts without knowing its server, and everybody can see the setup page with the invite link. Whoever adds the bot
first must not be able to take it over.

- With **Public Bot** off, Discord lets only the application's owner, or a member of its team, add the bot. With it on,
  anyone can.
- Adding the bot again to a server it is already in sends no event.

The mechanics of the guard are in [architecture.md](../architecture.md#server-binding), the steps for an operator in
[setup.md](../setup.md).

## Options

- **Where the server comes from**: the environment, or the database with the environment as an override. Both need the ID
  typed by hand, and the override wins silently. Chosen: the database only, written by the first eligible join, or by a
  command on the host for a server the bot is already in. `GUILD_ID` is left as a guard for the start (§3).
- **From setup to running**: a restart was ruled out; replacing the process is a restart in all but name. One host that
  registers modules later loses the checks at the start. Modules that ask for the server at each use all have to handle "no
  server". Chosen: two hosts, one after the other.
- **The dashboard during setup**: the full one with server 0 needs a mode check on every route. Chosen: a small variant.
- **Who may bind the bot**:
  - The application is private at the moment of the join: a join made while it was public can arrive after it was turned off.
  - The server's owner must be the application's owner: this refuses administrators who don't own their server, and catches
    nobody Discord lets through.
  - The one who added it, from the audit log: repeats Discord's own rule and needs a permission more.
  - A sign-in on the invite that names the chosen server: useless with the dashboard off.
  - Chosen: the application is private, and the bot joined after it was seen to be private.
- **A join that isn't bound**: ignored, the bot would stay in a stranger's server and receive its messages. Chosen: leave.
- **Changing the server**: a command that names the new one skips the check above, and a route on the dashboard must not move
  the bot. Chosen: remove the binding on the host and add the bot anew.
- **The old server's data**: moving it makes no sense, its settings name that server's channels and roles. Deleting it can't
  be undone. Chosen: it stays.

## Decision

### 1. The binding

One row at most, in a table of `internal/binding`, and a log of every bind and unbind. **The server never changes while the
process runs**, so modules get its ID at construction. 0 is never a server; it means unbound everywhere.

Servers the bot leaves aren't in that log: they are strangers' servers, and only lines in the technical log. The values `adopt`
and `adopted` are from versions that took the server from the environment. Nothing writes them any more.

### 2. The guard

`binding.Guard` listens to the gateway before the host does and decides about every server the bot is in or added to. The
listener only takes notes and wakes a job; the job calls Discord.

**Unbound**, it asks Discord every minute whether the application is private. A server is bound if, in this order:

1. the bot joined it after the first private answer in an unbroken run of answers;
2. a fresh check says that the application is private;
3. the binding could be stored.

Otherwise the bot leaves, and the log says why. The time of the private answer is Discord's own, from the answer's `Date`,
because a clock that is off would let an earlier join in. Three seconds are added, since `Date` has whole seconds and
rounding up never admits an earlier join. A failed check ends the run, and so does a gap between two answers. If the database
fails, nothing is decided and the bot leaves no server.

**Every server the bot was in before the setup is left too.** Kept, it could never be bound, since adding the bot to it again
sends no event. For a server the bot must stay in, `kei-kun bind <server ID>` on the host stores the binding before the bot
starts, for example after its database was lost. It skips the check above, which is why it takes the host. It is refused while
another server is bound, or while the stored settings are another server's.

**Bound**, it leaves every other server. If the bound server removes the bot, the binding stays, and the invite link names
that server again.

**It requests the members of the bound server** at every new session, after a live join and after an outage. It then
drops the cached members a complete list lacks, which disgo doesn't do by itself. Such a request must never be cancelled
midway: disgo closes a channel that its gateway loop may be sending on.

### 3. The start

Without a binding, `main` runs a setup host with the guard, the health check and the setup dashboard. Once a server is bound
it shuts that host down and builds the full one. The client and its gateway live across both; one host is live at a time.

- **A host without a server refuses modules with commands, components, listeners or triggers**, because it would drop
  everything they wait for.
- **No module may rely on the bound server's first join event.** It comes before the full host exists. The commands are
  registered and the members requested explicitly.
- **`GUILD_ID` chooses no server, but says that there is one.** Set while none is bound, it refuses the start, before the bot
  can leave its server over an empty or wrong database. With one bound it is ignored with a warning, whatever it names.
- A signal while the setup runs is a clean stop. A failure after the bind ends the process, and the next start finds the
  binding.

A new server starts with every setting at its default ([ADR 0004](0004-settings-in-database.md)).

### 4. The dashboard during setup

It serves the app, the bot's name and avatar, and the state of the setup. Every other API route answers as if signed out, and
nobody can sign in. The app shows whether the bot is connecting, still public, not added yet, or ready for the sign-in. The
full dashboard then takes over the same address.

### 6. The invite links

- Bound, the link names the server and Discord offers no other.
- Unbound, it names none. It is served only while the application is private.

Both may be public: they name the application and the permissions it asks for, and a private application can be added by its
owner and team only.

### 7. Moving to another server

It takes access to the host, never a web route ([ADR 0019](0019-dashboard-first.md) §2). `kei-kun unbind <server ID>` removes
the binding if it names the bound server, and applies at the next start. That start is a setup, and the old server is left like
any other. The command works with `GUILD_ID` set, but the variable has to go before that start, which it refuses.

The old server's rows stay, keyed by its ID, and are unread while another server is bound. Binding it again brings them back.
So every query on a table with a `guild_id` filters by it, or says why it needn't.

## Consequences

- First-time setup needs the bot's token and the database, and nothing about the server.
- The bot is in one server at most. A new deployment leaves every server its application is in, so it needs an application of
  its own.
- **An empty or wrong database looks like a new deployment**: the bot leaves its server. Restore the database before
  starting, or with nothing to restore, bind the server with the command ([operations.md](../operations.md#running)). `GUILD_ID`
  guards against it, if it is set.
- Any member of the application's team can bind an unbound bot to a server they manage. Being on the team is trust in the
  deployment.
- A gap remains: if the application is made public and private again between two checks, a stranger's join in that minute can
  be bound if its event is delayed as well. The owner would have to do that while the stranger is waiting.
