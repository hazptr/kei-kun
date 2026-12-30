# 0003. Module architecture and event dispatch

- Status: Accepted
- Date: 2026-12-11
- Deciders: the maintainer

## Context

The bot is many features in one process. Each needs some of: commands, buttons, gateway events, a say in who answers a
message, jobs, health. None may know the others, and `main` may not know what each one wants.

- disgo can start a goroutine per listener and event, and nothing waits for them: events of one message or member overtake
  each other, a burst of spam bans the same member several times, and a shutdown cuts handlers off.
- Without that, listeners run on the goroutine that reads the gateway, heartbeat answers included: one that blocks costs the
  connection.
- Discord's rate limit serves the calls of one bucket strictly one after another, and the wait counts against the caller's
  time. A busy log channel or a raid's bans would hold up everything behind them.

## Options

- **Shape of a module**: `Name()` and optional capability interfaces. Rejected: one big interface: each new capability
  changes every module. Registering into a builder in `New`: side effects at construction, hard to list or test.
- **Dispatch**: disgo synchronous, into a dispatcher that only queues. Rejected: disgo's goroutines with locks in each
  module: each invents its own ordering. Handling on the gateway loop: a slow call stalls it.
- **Order within a module**: shards by a hash of the key. Rejected: a list of ready keys shared by workers: no key waits for
  another's slow call, but more code for fairness and accounting. Handlers are short, so it buys little.
- **Discord in modules**: each declares the methods it calls. Rejected: `rest.Rest`: some 200 methods to fake. One narrow
  client in `core`: grows into the same.
- **Queries** in the package that owns the tables, not in one `store` package, which every feature imports. **Migrations** in
  one sequence, not a set per module: keys and order across modules get fragile.
- **Log posts**: a queue and a sender per channel, in `logpost`. Rejected: posting from the handler: one busy channel parks
  every worker of the module.

## Decision

### 1. Modules and capabilities (`internal/core`)

`core` is the contract between modules and the host. A module is anything with a stable, unique `Name()`: its logger tag, its
health row, the start of its custom IDs. The rest is optional interfaces the host finds by type assertion: `Commander`,
`MessageCommander`, `Interactive`, `Listener`, `Trigger`, `Worker`, `Drainer`, `DropObserver`, `Limited`, `Reporter`,
`Permissioned`, `Capable`, `Scoped`.

- **A new capability is a new optional interface with its own ADR**; the existing ones don't change for it.
- **A wrong signature would drop a capability silently**, so each module asserts its own at compile time and
  the host logs what it found at the start.
- **Settings** come as a `core.Source[T]`. A module calls `Current()` for each use, or rebuilds what depends on a value when
  it changed. It never copies a setting into a field at construction ([ADR 0004](0004-settings-in-database.md)).
- **State comes from the event.** A handler runs after later events may have changed disgo's cache. It takes what it needs
  from the event, its own store or REST, and reads the cache only for what later events don't change in a way that matters.
- **The bot's own ID** is read per use (`ID()`): it is 0 until the gateway is ready.
- **Permission and hierarchy checks** live in `core` (`EffectivePermissions`, `HighestRole`, `BotCanAct`), as several
  features need them and can't import each other. They fail when a role or member isn't cached, and callers then don't act.
- **Field errors** (`FieldError`) live there too: every `Validate` builds them and every editor renders them.
- **Health** is typed, not strings: problems, figures and queues.
  - It has no state of its own. The host takes the worst of the problems, so a state always has its reason.
  - A `Problem` says what it is about, when the next try is and where to fix it (a settings group and key, or the invite
    link).
  - Values are a sealed set of types (`Count`, `At`, `ChannelID`, …): each comes with its rendering in `/status` and on the
    dashboard. Times are points, never ages, so the reader's side counts and formats them. Text is raw; the readers escape
    it.
  - Lists are cut at ten, then *and N more*. A report that can't be read says only that; the error goes to the log, as a
    database's can name its host, user and database.

`core` imports the standard library, disgo and its snowflakes, `duration` and `msgfmt`, nothing else (depguard
`core-imports`).

### 2. Event dispatch (`internal/host`)

Only `cmd/kei-kun` and tests import `host`. It serves one guild, fixed for its life, and drops every other guild's events and
interactions, those in DMs included.

- **`OnEvent` never blocks.** It runs on the gateway loop and hands each subscriber's handler to a shard with a non-blocking
  send. Handlers in turn never wait on Discord ([ADR 0014](0014-action-queue.md) §1).
- **Shards.** A module has 8 goroutines, each with its own queue. A subscription names a key (channel, member); events with
  the same key run in gateway order, one at a time. No key: any shard. The key is mixed first: a snowflake's low bits hardly
  vary, and would crowd two shards. Order across modules isn't guaranteed, only within the chain.
- **Bounds.** A module's shards hold 10,000 events, far above a raid, and 24 MiB by estimate; a module may set its shards and
  bytes, not the count. A module with both kinds keeps a quarter free of message creates and edits and of reactions, for deletes,
  member events and the like, whose loss is worse. A full shard drops the new event, never a queued one, which would reorder a key's
  history.
- **A drop is seen**: counted, warned about once a minute, a problem in health. A `DropObserver` is told what it missed, once
  per period and at shutdown.
- **Time.** A handler, chain step or component has 30 s unless its module sets another limit (`Limited`), a command its own.
  It counts from the start of the call; waiting in the queue costs none.
- **Errors and panics** end that call only. The host logs each once, with the module and the event, and counts it.
- **Registration fails** rather than leave a gap: an event the host doesn't know or whose intent is missing, a command path
  that another route would take (patterns match by prefix), a path or component that names neither a declared capability nor
  `Public` ([ADR 0018](0018-access-control.md) §1), a shard too small for the largest event it subscribes to. A `Trigger`
  without a chain fails the start.

**The message chain** decides who answers a message. `main` gives its order. The steps run one after another for a message,
sharded by author.

- A step answers `Pass`, `Claim` (answered), `ClaimText` or `Drop` (spam: the chain stops). The first claim wins. Later steps
  still run and see who claimed it: auto responses then keep quiet, levels still count the message.
- **`ClaimText`** (amended 2026-12-30) is a claim by a step that answered the message's text and nothing more. Later steps see
  that too, and may still read its image ([ADR 0028](0028-text-in-images.md)). To a step that asks only who claimed it, both are the same.
- An error keeps the step's verdict; a panic is `Pass`. A module in Shadow always passes.
- A plain listener on message creates sees every message, dropped ones too: the message log needs them.

**Interactions** skip the shards: each runs on its own goroutine, under its command's time limit (autocomplete 2 s).

- A handler defers before any Discord call or unbounded work, as Discord waits 3 s for the first answer. A short database
  read before answering is fine, and needed before a modal, which can't follow a defer.
- After an error or a panic the host answers, on 5 s of its own: a private message if nothing was sent, an edit of a deferred
  answer, else a private follow-up, as an edit would overwrite the component's message. An unknown button gets an answer too.

**Jobs** run until shutdown. One that fails starts again after 1 s, doubling to a minute.

**Shutdown** has one deadline: stop intake and cancel the jobs; wait for shards, interactions and jobs; at the deadline
cancel them, discard what is queued and name what still runs; tell each `DropObserver`; then call every `Drainer`. A
`Drainer` runs or drops its own queue in time. It may post to `logpost`, never queue into another `Drainer`.

### 3. Discord behind small interfaces, log posts through `logpost`

- A module declares the REST and cache methods it calls and gets the client through `New`. Handlers don't call `e.Client()`
  (forbidigo); the interaction helpers may. Tests use the one fake in `discordtest`.
- **`logpost` posts to the log channels.** `Enqueue` returns at once. Each channel has its own queue and sender, and posts of
  embeds alone that need no message of their own share one, up to ten embeds and Discord's 6,000 characters.
- A channel's queue holds 1,000 posts and 16 MiB, since posts carry files; past either the new one is dropped and counted.
- Its context only decides whether a post is taken: one whose time ran out is, so a ban that waited too long still gets its
  alert; one cancelled by shutdown isn't.
- **`Post.First`** goes ahead of the waiting posts and past the bounds, for notices of dropped work alone: they must get
  through a raid's backlog. At most four wait per channel, without files, 32 KiB each. A test lists the files that may set
  it.
- An edit (`EnqueueEdit`) is built when it is sent, so the last of several shows the latest state.
- `logpost` closes after the host, because modules still post while they drain.

### 4. Packages, tables and transactions

- **Features depend on `core`, the infrastructure and shared services, never on each other, data included.** No import
  (depguard `features-independent`), and no reading another's tables, settings or state. What two features need belongs to a
  shared package that owns its tables and never imports a feature. Consumers of changes read its log with a cursor of their
  own ([ADR 0017](0017-extension-index-service.md) §1).
- **Exceptions**, each a narrow interface or function `main` hands over:
  - `modlog` asks `mod` whether it opens cases for what is done outside the bot (`core.NativeCases`);
  - `autoresp` reads tag texts through `tagtext`;
  - `tags` leaves the names of the saved commands alone;
  - anti-spam, among others, learns which channels are log channels;
  - `levels` counts a member's fixed issues for their card through a function of `github`'s;
  - `starboard` asks which message a quote is of through a function of `quotes`';
  - the dashboard's member search finds people who left by the names `modlog` recorded.
- **A table belongs to the package on the `-- owner:` line of its migration**, or to the one its code moved to since, which
  the test lists. Only that package's SQL names it; a test reads
  every query and SQL string. A foreign key may point at another owner's table. SQL built by concatenation is out of its
  reach.
- **The caller owns the transaction.** Shared services take a `db.DBTX`, a pool or a transaction, for each call and never
  begin one, so a temporary ban's case and its scheduled end commit together.
- **One case per action.** The module that acts opens the case. An audit log entry of the bot's own action opens none, and a
  case from the audit log carries the entry's ID.
- **The case's post is the alert**: `cases.Post` puts the case before the feature's embeds, so one message says what was
  detected and what was done. It reads the case again outside the transaction, so an uncommitted case is never shown.

### 5. Wiring in `cmd/kei-kun`

- `main` builds services and modules with their dependencies, registers them and gives the chain. It holds no commands or
  handlers and doesn't know which events a module wants.
- **The guild comes from the stored binding** ([ADR 0012](0012-server-binding.md)). Without one a setup host runs first, for
  no guild: it refuses modules with commands, components, listeners or chain steps. It shuts down before the full host
  starts, on the same client. One host is live at a time.
- The client's listeners are the binding guard, the bot's presence and the host. None of them blocks.
- **Order of the start**: the host, then the gateway (unless the setup host opened it), so wrong wiring fails before any
  command is registered. The commands are `cmdsync`'s job's, which registers them once the server's roles are cached and
  tries again until Discord takes them ([ADR 0009](0009-required-permissions.md)).
- **Order of the stop**: gateway, host, `logpost`, REST client, pool, each with its own budget
  ([ADR 0014](0014-action-queue.md) §6).

## Consequences

- A slow call delays the other keys of its shard. That is accepted because slow work goes on a queue (ADR 0014).
- `host` holds the hard parts, so it has the most careful tests. A test of the whole path builds a real host with `Inline`;
  there is no second dispatcher.
- What the host relies on in disgo isn't promised by it: listeners run in order without async events, one bucket is serial,
  `handler.Mux` has no `recover` and matches by prefix. Check these on every upgrade.
