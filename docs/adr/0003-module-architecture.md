# 0003. Module architecture, event dispatch and the rename to kei-kun

- Status: Accepted (2026-12-11)
- Date: 2026-12-11
- Deciders: the maintainer

## Context

Slice 1 works, but its shape won't carry the plan:

- `cmd/kei-kun` (then `cmd/bot`) knows every feature's config, listener, job and command; `/status`
  lives there.
- Listeners call `e.Client().Rest` and `e.Client().Caches`, so side effects are untested.
- disgo runs listeners asynchronously, so events for one message or user race: a honeypot burst bans
  N times (review item 1); a message's create, edit and delete overtake each other (item 3).
- Listeners build contexts from `context.Background()`; at shutdown only the purge job is waited for.
- `antispam` imports `modlog` (the depguard exception); `internal/store` holds every feature's queries.

Coming next, and what each needs:

| Coming | Needs |
|---|---|
| mod commands (2–4) | commands; cases and a persistent scheduler shared with antispam, written atomically together |
| tags (5–6) | `/tag`, autocomplete, modals, `!name` message triggers |
| auto responses (7) | triggers after tags, skipping what a tag answered |
| sticky (8) | per-channel ordered handling, a debounce job |
| levels (10–11) | every non-spam message, jobs, commands |
| dashboard (D1–D7) | per-module pages in the same binary, module health |
| settings in DB (D0) | settings edited live, found by module |

### disgo v0.20.0 facts this relies on

Checked against the module source:

- `DispatchEvent` with `WithAsyncEventsEnabled` starts **one goroutine per listener per event**
  (with `recover`); nothing waits for them. Without it, listeners run on the gateway read goroutine in
  sequence order. Heartbeat ACKs are read by that loop, so a blocking listener makes the connection
  zombie and forces a reconnect.
- REST rate limits: `Wait` takes the bucket's mutex (`b.mu.CLock(ctx)`) and `Unlock` releases it after
  the response, so **one bucket is strictly serial**, and time waiting for it counts against the
  caller's context.
- `bot.Client` is a plain struct with exported `Rest` and `Caches`; `Client.ID()` reads the self user
  from the cache and is 0 until READY.
- `handler.Mux` is a `bot.EventListener` with **no `recover`**. `Handle` returns nil when nothing
  matches and no `NotFound` is set, so the user sees "did not respond". Patterns match by prefix.
  `Group(fn)` adds a sub-router with its own `Use(…)`; `Route(prefix, fn)` one under a prefix; `With`
  returns a detached router in this version (don't use it).
- The Mux's default error handler and the `CommandEvent` interaction helpers
  (`UpdateInteractionResponse`, `CreateFollowupMessage`, …) go through `e.Client()`.
- `Respond` reads `e.Ctx` through a pointer (`wrapRespond`), so middleware can swap the context of the
  interaction's own REST calls; `Respond` is a field middleware can wrap.
- Interaction data types have unexported fields (`SlashCommandInteractionData.name`); tests build
  them with `discord.UnmarshalInteraction` from JSON.
- `rest.Rest` embeds per-area interfaces, so a small consumer-side interface is satisfied by
  `client.Rest` as is; likewise `cache.Caches` and `*bot.Client` for `ID()`.

## Options

**A. Module shape.** (1) One big interface: every module stubs what it doesn't use; each new
capability changes every module. (2) Required `Name()` plus optional capability interfaces found by
type assertion (the `http.Flusher` pattern): additive; a signature slip silently drops a capability
unless asserted at compile time. (3) Registration into a builder inside `New`: side effects at
construction, hard to list or test.

**B. Dispatch.** (1) disgo async, locks in each module: every module reinvents ordering; item 3 needs
a retry-after-delay hack. (2) disgo sync, handle inline: total order, but a slow REST call stalls the
gateway loop. (3) disgo sync into a dispatcher that only enqueues, with bounded per-module
concurrency and per-key order. Two ways to do (3):
- *(3a) ready-list scheduler*: per-key FIFOs and a list of ready keys shared by N workers. No
  head-of-line blocking between keys, but more code (re-queueing, fairness, accounting).
- *(3b) hash sharding*: N goroutines per module, each with a bounded FIFO; an event goes to shard
  `hash(key) % N` (a mixer: a snowflake's low bits barely vary), zero-key events round-robin. Same order guarantee, a few dozen lines; a slow call delays
  the other keys on its shard.

**C. Discord REST seams.** (1) Pass `rest.Rest`: ~200 methods to fake. (2) One shared narrow client in
core: grows into the mega-interface the code standard bans. (3) Consumer-side interfaces per module,
satisfied by `client.Rest`, with one shared recording fake.

**D. Storage.** (1) One `store` with per-module query files: still a package every feature imports.
(2) Queries in the owning package; shared tables in small shared packages; `db` keeps the pool,
migrations, transactions and snowflake conversion.

**E. Schema.** (1) Per-module migration sets (goose `WithTableName`): real ownership, but cross-module
keys and ordering get fragile and `00001` must be split. (2) One sequence, each file naming its owner.

**F. Log posting.** (1) Modules post inline: with buckets strictly serial, a log channel under load
parks every worker of the module behind one in-flight request, and its cache writes queue behind them.
(2) `logpost` owns a queue and sender per channel; modules enqueue and return.

**Do nothing:** every slice adds wiring to `main`, a depguard exception and its own locking.

## Decision

A2, B3b, C3, D2, E2, F2. B3b over B3a: once log posting is off the module workers (F2), handlers are
short (a DB write, an enqueue), so head-of-line blocking costs little and sharding is the simpler code.
The slow paths left (antispam's bans) serialise on Discord's bucket whichever scheduler runs them.

### 1. Modules and capabilities (`internal/core`)

`core` is the contract between modules and the host: interfaces, the types they use, settings
sources. No other logic.

```go
// Module is one feature. Name is the only required method.
type Module interface {
	// Name is stable and unique, [a-z0-9-]: logger tag,
	// settings key, health row, custom-ID prefix.
	Name() string
}

// Commander owns top-level slash commands.
type Commander interface{ Commands() []Command }

type Command struct {
	Create discord.SlashCommandCreate
	// Timeout for each interaction; 0 means 30 s.
	Timeout time.Duration
	// Mount registers handlers for Create's full paths
	// ("/tag", "/tag/create", …) and its autocomplete.
	Mount func(r handler.Router)
}

// Interactive owns components and modals. The host
// mounts it under r.Route("/"+Name(), …), so custom IDs
// are "/<name>/…" by construction.
type Interactive interface {
	Components(r handler.Router)
}

// Listener subscribes to gateway events.
type Listener interface{ Listen(s *Subscriptions) }

// Trigger is a step in the message chain.
type Trigger interface {
	OnMessage(ctx context.Context, m *Message) (Verdict, error)
}

// Worker runs background jobs for the process lifetime.
type Worker interface{ Jobs() []Job }

// Reporter contributes to /status and the dashboard.
type Reporter interface{ Health(ctx context.Context) Health }
```

**Route check.** The host mounts each `Command` in its own group, enumerates every full path from
`Create` (subcommands and groups), and fails `Register` unless each path matches in that group and in
no earlier one. Because patterns match by prefix, this also catches a route shadowing another
module's.

**Subscriptions** use a generic function (methods can't take type parameters):

```go
// On subscribes h to events of type E. Events with the
// same non-zero key reach h in gateway order, one at a
// time; a nil key spreads them over the shards.
func On[E bot.Event](s *Subscriptions,
	key func(E) snowflake.ID,
	h func(ctx context.Context, e E) error)

```

Limits are one optional capability for any module kind (amended in `0b-host`):

```go
// Limited sets a module's dispatch limits.
type Limited interface{ Limits() Limits }

type Limits struct {
	// Timeout bounds each handler, step and component
	// call, from when it starts (default 30 s).
	Timeout time.Duration
	// Shards overrides host.Config.Shards.
	Shards int
}
```

Keys are snowflakes, unique across kinds, so a module can key some events by channel and others by
user.

**State comes from the event.** A handler runs after later events may have changed disgo's cache,
so it takes what it needs from the event, from its own store, or by REST; it reads the cache only for
data that later events don't change in ways it cares about (guild owner, role permissions). Example:
`onAudit` names a kicked member by fetching the user, not from the member cache the kick emptied.

**The message chain** decides who answers a message. `main` declares it:

```go
h.Chain(antispam, tags, autoresp, levels)
```

```go
type Message struct {
	Event   *events.GuildMessageCreate
	Claimed string // module that claimed it; "" if none
}

type Verdict int

const (
	Pass  Verdict = iota
	Claim         // answered; later steps see Claimed
	Drop          // spam; the chain stops
)
```

- Steps run in order per message, sharded by author like a module (default shards and queue
  limit). Each step's timeout is its module's `Timeout`; there is no whole-chain timeout.
- First claim wins (a later one is logged and ignored); an error or panic is logged and counted
  under the step's module, and the chain goes on with that step's verdict (`Pass` after a panic).
- **Shadow mode never drops**: a detection in shadow mode returns `Pass`.
- A `Trigger` left out of the chain fails at start. Auto responses skip claimed messages; levels count
  them.
- Plain listeners on `GuildMessageCreate` are observers: they see every message, dropped ones too
  (the cache needs them for delete logs).
- Chain drops past the queue limit are counted in its own health row, `chain`.

**Jobs and health:**

```go
type Job struct {
	Name string
	// Run works until ctx ends. An error or panic earlier
	// restarts it with backoff (1 s doubling to 1 min);
	// nil earlier means done.
	Run func(ctx context.Context) error
}

// Every runs fn now, then waits interval() between runs.
func Every(name string, interval func() time.Duration,
	fn func(ctx context.Context) error) Job

type Health struct {
	State  State   // StateOK, StateDegraded, StateDown
	Detail string  // one line; "" when OK
	Fields []Field // name/value pairs
}

// ModuleHealth is the module's report plus what the host
// measured: handled, errors, panics, queued, dropped,
// job restarts.
type ModuleHealth struct {
	Module string
	Health Health
	Host   HostStats
}
```

Each module asserts its capabilities (`var _ core.Commander = (*Module)(nil)`); the host logs each
module's capabilities at start.

**Bot identity.** Modules take an `ID() snowflake.ID` interface (the client) and call it per use,
never a snapshot: it is 0 until READY.

**Settings.**

```go
type Settings interface{ Validate() error }

type Source[T Settings] interface{ Current() T }

// Fixed never changes (env, until D0).
func Fixed[T Settings](v T) Source[T]
```

- Each module defines its `Settings` struct; validation in `cmd/kei-kun/config.go` moves into its
  `Validate`.
- Rule: derive from `Current()` per use, or rebuild what depends on it when the snapshot changes
  (the duplicate `Detector`'s window, a job's interval via `Every`). Never copy settings into a
  field at construction.
- **Shared settings** (staff roles, log channels including mod-log) are one group,
  `core.Shared`, owned by core and injected as `Source[core.Shared]` into the services and modules
  that use them. The guild ID is bootstrap (`host.Config`), not a setting.
- Shadow mode is in each acting module's settings (one env value until D0, per module after).
- Live settings (`Live[T]`, validation on set) and the registry the dashboard needs (type-erased
  encode, decode, describe per module) are the D0 ADR's.

**How the coming work fits:**

- *Mod commands*: `Commander`; `/case /reason /history` live in `mod`. `cases` is a service built in
  `main` and injected into `antispam` and `mod` through their consumer interfaces. The scheduler
  (slice 3) is a shared package whose runner is a `Worker`.
- *Tags*: `Commander` + `Interactive` + chain step. *Auto responses*: chain step.
- *Sticky*: `Listener` keyed by channel + `Worker`. *Levels*: chain step + `Worker` + `Commander`.
- *D0*: `main` passes live sources instead of `Fixed`; modules don't change.
- *D1+*: dashboard pages are a new optional interface declared by the web package, under
  `/m/<name>/`; health comes from `ModuleHealth`.

A new capability is a new optional interface with its own ADR; existing ones don't change.

### 2. Event dispatch (`internal/host`)

`host` runs modules: registration, the one disgo listener, the command router, shards, the chain,
jobs, health. Only `cmd/kei-kun` and tests import it.

```go
type Config struct {
	GuildID  snowflake.ID
	Intents  gateway.Intents
	Shards   int  // per module, default 8
	MaxQueue int  // per module, default 10 000
	Inline   bool // tests only: run each event in OnEvent
}

func New(cfg Config, log *slog.Logger) *Host
func (h *Host) Register(mods ...core.Module) error
func (h *Host) Chain(steps ...core.Trigger) error
func (h *Host) Commands() []discord.ApplicationCommandCreate
func (h *Host) OnEvent(ev bot.Event) // never blocks
func (h *Host) Start(ctx context.Context) error
func (h *Host) Shutdown(ctx context.Context) error
func (h *Host) Health(ctx context.Context) []core.ModuleHealth
```

- **disgo in sync mode.** `OnEvent` runs on the gateway loop in order: it drops other guilds, hands
  the event to each subscriber's shard with a non-blocking send, and returns.
- **Supported events** are a table in `host`: event type → guild accessor → intent. `Register` fails
  for a type not in it, or one whose intent isn't in `Config.Intents`.
- **Shards.** Each module has `Shards` goroutines, each with a FIFO bounded at
  `MaxQueue / Shards`. A key picks its shard through a mixing hash, so real snowflakes spread.
  Same key, same shard: in order, one at a time. The timeout starts when the shard
  picks the event up; time queued costs none.
- **Full queue**: the event is dropped for that module only and counted; one warning per minute with
  the count; the module is Degraded while it drops. The gateway never waits.
- **Interactions** go to the router on a goroutine each (counted for shutdown), never through shards.
- **Contexts**: `Start(ctx)` derives module contexts from `context.WithoutCancel(ctx)` (values kept,
  signal ignored); `Shutdown` cancels them. Per call: `WithTimeout` from the module context.
- **Panics**: every handler, step, command and job call runs under `recover`: logged once with module,
  event type and stack, counted, that call dropped, the rest carry on.
- **Errors**: handlers return them; the host logs once with module and event type.

**Interactions and the 3-second deadline:**

- Defer (`DeferCreateMessage` / `DeferUpdateMessage`) before any Discord call or unbounded work. A
  bounded DB read (well under 2 s) before answering directly or opening a modal is fine; a modal
  can't follow a defer.
- Per `Command`, a middleware sets `e.Ctx` (module context, the command's `Timeout`), wraps
  `Respond` to record the acknowledgement (none, deferred create, deferred update, answered), and
  recovers panics.
- **Error reply** (error or panic), on a fresh 5 s context derived with `WithoutCancel` (swapped into
  `e.Ctx`, which may have expired): not acknowledged → ephemeral message; deferred create → edit the
  original response; deferred update or answered → ephemeral follow-up (editing would overwrite the
  component's message).
- **Autocomplete**: 2 s timeout; an error answers no choices and is logged.
- The root Mux gets `Error(…)` with the host's logger and `NotFound(…)` answering "This no longer
  works" ephemerally (stale buttons), so disgo's defaults never run.

**Shutdown** has one deadline, the `ctx` passed to `Shutdown` (10 s from `main`):

1. stop intake; cancel job contexts;
2. wait for shards, interactions and jobs until `ctx` ends;
3. if `ctx` ends first: cancel module contexts, discard what is still queued (counted and logged per
   module), and return an error naming the handlers still running (module, event type).

`main` closes the gateway before and the REST client, `logpost` and pool after. Compose sets
`stop_grace_period: 25s` (drain + 15 s).

### 3. Discord REST seams

- Each module declares the methods it calls and gets `client.Rest`, `client.Caches` and the client
  (for `ID()`) through `New`. No adapter types.
- Handlers don't call `e.Client()`; forbidigo bans it in feature packages. The `CommandEvent`
  interaction helpers are allowed (they use the client internally).
- Errors through these interfaces are wrapped at the call site. Packages that wrap everything go on
  wrapcheck's `ignore-package-globs`: `db`, `cases`, `logpost`.

**`logpost`** owns posting to log channels. Modules call `Enqueue(ctx, channelID, post)` and return.
`ctx` bounds only the enqueue: waiting for queue space, and cancellation before the post is accepted;
once accepted, the post is sent on `logpost`'s own worker context. (While `logpost` is staged in
`0b-seams`, the enqueue is the synchronous send, so there `ctx` bounds the send.) One
sender per channel, a queue of 1000 posts per channel (beyond: dropped, counted, warned; superseded
by the 2026-12-12 `logpost-byte-budget` amendment), embeds of
consecutive embed-only posts coalesced up to 10 per message, no pings unless the post sets
`AllowedMentions`, zero channel = off. A post that needs its message ID (a case's log message) gives
an `OnPosted(ctx, id)` callback. It is a `Worker` and `Reporter` registered in `main`, and drains
after the host at shutdown.

**`discordtest`** (test-only):

- `Rest`: embeds `rest.Rest` (nil, so a method it doesn't implement panics, loudly), implements and
  records the methods modules use, with injectable errors per method.
- `Caches`: a fake seeded with a self user, so `ID()` works.
- `Client(rest)`: a real `&bot.Client{Rest: …, Caches: …}`, so events, today's `e.Client().Rest`
  handlers and the interaction helpers all work.
- Event builders, and interaction builders built from JSON with a recording responder:

```go
func Slash(c *bot.Client, json string) (*events.InteractionCreate, *Responses)

ev, got := discordtest.Slash(c, `{"type":2,"id":"1",
  "application_id":"2","token":"t","guild_id":"3",
  "data":{"type":1,"id":"4","name":"ping"}}`)
```

### 4. Shared packages and schema

| Package | Holds | From |
|---|---|---|
| `core` | interfaces, types, settings sources, `Shared` | new |
| `host` | registration, dispatch, chain, jobs, health, interaction policy | new; `main` |
| `discordfmt` | `Escape`, `Quote`, `Truncate` (rune- and mention-safe), `UserLine`, timestamps, colours | `modlog/embeds.go` |
| `logpost` | per-channel queues, coalescing, posting | `modlog.Post`, `modlog.post` |
| `cases` | case service: create, record log message, later the case embed | `store/queries.go` |
| `db` | `Open`, `Migrate`, migrations, `DBTX`, `InTx`, `ID64`/`FromDB` | `store/store.go` |
| `gwext` | bulk-delete event | unchanged |
| `testdb` | `Pool(tb)`, `URL(tb)` | `testdb` |
| `discordtest` | fakes, client, event and interaction builders | new |

**Transactions**, decided now so a tempban's case and its `scheduled_actions` row commit together:

```go
// DBTX is a pool or a transaction.
type DBTX interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// InTx runs fn in a transaction: commit on nil,
// rollback on error or panic.
func InTx(ctx context.Context, pool *pgxpool.Pool,
	fn func(tx pgx.Tx) error) error

// cases
func (s *Service) Create(ctx context.Context, q db.DBTX,
	c New) (Case, error)
```

Shared services take a `db.DBTX` per call and never begin a transaction on the pool themselves; the
caller decides. `cases.Create` numbers the case inside whatever `q` it is given.

- Feature queries move into the feature (`modlog/queries.go`, `antispam/queries.go`) with their
  integration tests; `internal/store` goes away.
- **Schema**: one migration sequence in `internal/db/migrations`; each file starts with
  `-- owner: <package>` and creates only that owner's tables. A test in `db` reads the owner lines
  and the SQL string literals (those with an upper-case SQL keyword) in the non-test Go files of every
  package (`internal/…` and `cmd/…`), and fails if one names, as a whole word, a table its package
  doesn't own (quoted or schema-qualified too). Migration bodies are checked the same way, except
  for `REFERENCES` to another owner's table. SQL assembled by concatenation is out of its reach and
  left to review. The never-deployed `00001` is split into one file per owner; tables of packages that don't
  exist yet name their planned package (`settings`, `scheduler`, `tags`, `autoresp`, `sticky`,
  `levels`). Files stay editable until the first deployment.
- depguard: `features-independent` lists every feature; `host` is denied to `internal/` except in tests
  (`!$test`); `discordtest` and `testdb` are denied outside tests; the antispam→modlog exception goes.

**Tests.** Handlers are tested directly (`m.onDelete(ctx, ev)`) with `discordtest`. Dispatch is
covered once, by `host` tests. A test that wants the whole path builds a real host with
`Inline: true`; there is no second dispatcher.

### 5. Wiring in `cmd/kei-kun`

1. Read bootstrap env (token, database URL, guild, logging) and settings from env (`core.Shared` and
   each module's), each validated by its owner.
2. Logger; open and migrate the database.
3. disgo client: intents, caches, `gwext` handlers, sync events, no listeners yet.
4. Build services (`logpost`, `cases`) and modules with explicit dependencies.
5. `host.New`; `Register(…)`; `Chain(antispam)`; `client.AddEventListeners(h)`.
6. Sync `h.Commands()`; `h.Start(ctx)`; open the gateway.
7. On SIGINT/SIGTERM: close the gateway; `h.Shutdown` (10 s); close `logpost`, the client, the pool.

`main` holds no commands or handlers (`/status` becomes a `status` module reading `h.Health`), starts
no goroutines of its own, and doesn't know which events a module wants.

### 6. Rename to kei-kun

Done 2026-12-11, on its own branch before this refactor: the repo is `hazptr/kei-kun` (GitHub
redirects old URLs; the private-docs submodule URL is relative), module `github.com/hazptr/kei-kun`,
`cmd/kei-kun`, binary, image and compose service `kei-kun`, Postgres role and database `keikun`, test
variables `KEIKUN_TEST_*`.

### 7. Moving antispam and modlog over

Behaviour-preserving: same embeds, Discord calls and rows. Three branches, one or two commits each:

1. **`0b-seams`**
   - Commit 1, **characterisation tests against today's code**, unmodified: `discordtest.Client(fake)`
     drives the existing `e.Client().Rest` handlers through `OnEvent`, `testdb` the store. Honeypot
     live/shadow/softban/ban failure; duplicates live/shadow/partial failure; modlog
     edit/delete/bulk/join/leave/member update/audit; purge.
   - Commit 2, **extraction**, with those tests unchanged: `discordfmt`, `logpost`, `cases`, `db`
     (with `DBTX`, `InTx`, the owner test, migrations split by owner); queries into features.
     `logpost` gets its final API (`Post`, `Enqueue(ctx, channelID, Post)`, `OnPosted`); for now
     `Enqueue` sends synchronously, bounded by its `ctx` (§3), with today's behaviour: chunks of 10
     embeds, no pings unless the post sets `AllowedMentions`, zero channel = off, failures logged by
     `logpost`. Handlers take their final shape,
     `func(ctx, *events.X) error`, with consumer-side interfaces and `ID()` instead of `e.Client()`.
     Failures are collected and joined, keeping today's continue-after-failure flow (a failed ban
     still records the hit and alerts). The tests keep calling `OnEvent`, which stays the entry point
     and logs the joined error once; only their harness constructors change.
   - The `db`/`discordfmt` moves stay in commit 2: they are mechanical, and the unchanged tests prove
     them; a separate branch would break the one-or-two-commits rule for little review gain.
2. **`0b-host`**: `core` and `host`, tested under `-race`: same-key order over 1000 events; shard
   bounds and drop counting; `OnEvent` returns while every shard is blocked; panic isolation; chain
   claim, drop, late claim, error and panic; shutdown deadline, discard counts and the still-running
   error; job backoff (injected sleep); interaction error replies in each acknowledgement state,
   autocomplete errors, `NotFound`; registration errors (names, routes, shadowed routes, unknown
   events, missing intents, triggers outside the chain).
3. **`0b-modules`**: modlog becomes `Listener` (message events keyed by channel, member events by
   user, audit unordered; amended 2026-12-12, `modlog-left-cache`: audit entries keyed by target) +
   `Worker` (purge) + `Reporter` (cached rows via `reltuples`); antispam becomes the chain's
   first step; `status` module; `main` slimmed; disgo sync. `logpost` gets its
   queues, coalescing, the 1000-post cap, `Worker`/`Reporter` and draining, plus a test-only inline
   or `Flush` mode the test harnesses call. An injected clock replaces the handlers' `time.Now()`
   (the step-1 tests bracket timestamps with the wall clock until then), and the tests' error-log
   assertions tighten from "any error-level record" to exact counts. Those three are the planned test
   changes (coalescing being the one intended behaviour difference); the step-1 and moved table tests
   otherwise keep their expectations, and any other changed expectation stops the step.
   Shutdown cancels job contexts before the shards drain, so `logpost` and the scheduler keep
   accepting work (enqueues, scheduled actions) after their job's context ends, and drain it after
   the host.

Intended differences: events for one key no longer overtake each other; log posts are coalesced
(up to 10 embeds per message); shutdown drains; `/status` gains a line per module. A live smoke test
on the test server needs a bot token.

**The slice-1 fixes afterwards:**

| Item | After 0b |
|---|---|
| 1 honeypot burst | per-author order; a "recently actioned" TTL set suffices |
| 2 softban half-failure | testable with injected `DeleteBan` errors; retry needs the scheduler (slice 3) or a stopgap |
| 3 cache race | delete retry obsolete (per-channel order); keep the `edited_at` guard only against gateway replays |
| 4 backtick escape | one fix in `discordfmt.Quote` |
| 8 log flood | `logpost` coalesces and queues per channel |
| 9 later copies | same TTL set as item 1 |
| 11 config bounds | each module's `Validate` |
| 13 `/status` count | `modlog`'s `Health` |
| 15 healthcheck | data from `h.Health`; the probe is its own decision |
| 17 own audit entries | `ID()` is a dependency |
| nits: `Truncate` panic, mention cuts, unescaped names, `(nil, nil)`, unused `SetCaseLogMessage` | `discordfmt`, `logpost`, `cases` |

Items 5–7, 10, 12, 14, 16, 18–20 are local to one module or the schema.

### Example: a minimal module

```go
// Package ping answers /ping, "!ping" and its button,
// and counts joins.
package ping

type Settings struct {
	Shadow bool
	Reply  string
}

func (s Settings) Validate() error {
	if s.Reply == "" {
		return errors.New("reply is empty")
	}
	return nil
}

type sender interface {
	CreateMessage(channelID snowflake.ID,
		mc discord.MessageCreate,
		opts ...rest.RequestOpt) (*discord.Message, error)
}

type Module struct {
	rest     sender
	settings core.Source[Settings]
	log      *slog.Logger
	joins    atomic.Int64
}

var (
	_ core.Commander   = (*Module)(nil)
	_ core.Interactive = (*Module)(nil)
	_ core.Listener    = (*Module)(nil)
	_ core.Trigger     = (*Module)(nil)
)

func New(r sender, s core.Source[Settings],
	log *slog.Logger,
) *Module {
	return &Module{rest: r, settings: s,
		log: log.With(slog.String("module", "ping"))}
}

func (m *Module) Name() string { return "ping" }

func (m *Module) Commands() []core.Command {
	return []core.Command{{
		Create: discord.SlashCommandCreate{
			Name: "ping", Description: "Check the bot answers"},
		Mount: func(r handler.Router) {
			r.SlashCommand("/ping", m.slash)
		},
	}}
}

// Answers at once: no I/O, so no defer.
func (m *Module) slash(_ discord.SlashCommandInteractionData,
	e *handler.CommandEvent,
) error {
	mc := discord.NewMessageCreate().
		WithContent(m.settings.Current().Reply).
		AddActionRow(discord.NewPrimaryButton(
			"Again", "/ping/again")) // under /<name>/
	if err := e.CreateMessage(mc); err != nil {
		return fmt.Errorf("answer /ping: %w", err)
	}
	return nil
}

// Mounted under "/ping": this matches "/ping/again".
func (m *Module) Components(r handler.Router) {
	r.ButtonComponent("/again", func(
		_ discord.ButtonInteractionData,
		e *handler.ComponentEvent,
	) error {
		mu := discord.NewMessageUpdate().
			WithContent(m.settings.Current().Reply)
		if err := e.UpdateMessage(mu); err != nil {
			return fmt.Errorf("answer again: %w", err)
		}
		return nil
	})
}

func (m *Module) Listen(s *core.Subscriptions) {
	core.On(s,
		func(e *events.GuildMemberJoin) snowflake.ID {
			return e.Member.User.ID
		},
		func(_ context.Context, _ *events.GuildMemberJoin) error {
			m.joins.Add(1)
			return nil
		})
}

func (m *Module) OnMessage(ctx context.Context,
	msg *core.Message,
) (core.Verdict, error) {
	cfg := m.settings.Current() // one snapshot per use
	if msg.Claimed != "" || msg.Event.Message.Content != "!ping" {
		return core.Pass, nil
	}
	if cfg.Shadow {
		m.log.InfoContext(ctx, "would reply")
		return core.Pass, nil // shadow never claims or drops
	}
	_, err := m.rest.CreateMessage(msg.Event.ChannelID,
		discord.NewMessageCreate().WithContent(cfg.Reply),
		rest.WithCtx(ctx))
	if err != nil {
		return core.Claim, fmt.Errorf("reply !ping: %w", err)
	}
	return core.Claim, nil
}
```

Wiring and a test:

```go
// cmd/kei-kun
p := ping.New(client.Rest, core.Fixed(cfg.Ping), log)
err := h.Register(p) // and h.Chain(antispam, p, …)

// ping_test.go
func TestOnMessage(t *testing.T) {
	t.Parallel()
	r := &discordtest.Rest{}
	ev := discordtest.GuildMessage(discordtest.Client(r),
		discord.Message{Content: "!ping"})
	m := ping.New(r, core.Fixed(ping.Settings{Reply: "pong"}),
		slog.New(slog.DiscardHandler))

	v, err := m.OnMessage(t.Context(), &core.Message{Event: ev})

	if err != nil || v != core.Claim {
		t.Errorf("got %v, %v; want Claim, nil", v, err)
	}
	if len(r.Created) != 1 || r.Created[0].Content != "pong" {
		t.Errorf("created = %+v, want one pong", r.Created)
	}
}
```

### Known future contract changes

Not decided here; each needs its own ADR when it is wanted:

- **Context-menu commands** (user and message commands): `Command` holds a `SlashCommandCreate`, so
  they need a new field or capability, and the route check its own path rules.
- **A change signal on `Source`**: D0's live settings will want modules to rebuild what depends on a
  snapshot (the duplicate `Detector`'s window, a job's interval) when it changes, rather than polling
  `Current()`.

## Consequences

- A feature is one package that `main` builds and registers; it touches no other feature, no
  depguard exception, no lifecycle code. Side effects are unit-tested with one shared fake.
- Ordering is declared (`key`), concurrency is bounded by the host, log posting can't stall a module,
  and shutdown is complete.
- `host` concentrates the tricky parts (shards, chain, interaction policy, shutdown), so it carries
  the most careful tests in the repository.
- On acceptance, update `architecture.md` (packages, layers, event flow, table owners),
  `code-standard.md` (capability assertions, defer rule, state from the event, no `e.Client()`,
  `DBTX`), `development.md` (testing), `.golangci.yml` (depguard, forbidigo, wrapcheck), compose
  (`stop_grace_period`).
- Follow-ups: the scheduler (slice 3); the D0 ADR (live settings, registry); dashboard pages (D1).

### Risks

- **A blocking `OnEvent` stalls the gateway.** It only does non-blocking sends; a test asserts it
  returns while every shard is blocked.
- **Dropped events past the queue limit.** Visible (count, warning, Degraded); the limit is far above
  a raid.
- **Head-of-line blocking within a shard**: a slow call (a ban waiting on its bucket) delays the other
  keys on that shard. Accepted: handlers are short once posting is queued, and `Shards` is per module.
- **Coalesced log posts** change how logs look under load (several embeds in one message). Intended;
  ordering within a channel is kept.
- **Cross-module order isn't guaranteed** (antispam deleting vs modlog caching), only within the
  chain. Documented.
- **A capability with a wrong signature is skipped.** The `var _ core.X` assertions and the startup
  capability log catch it.
- **disgo upgrades** may change sync dispatch, the rate limiter, the Mux or the interaction helpers.
  The facts above are re-checked on every bump; host tests cover what we rely on.

### Decided with the maintainer (2026-12-11)

- Rename first, on its own branch (done 2026-12-11).
- Three refactor branches: `0b-seams`, `0b-host`, `0b-modules`.
- A tag-claimed message fires no auto response but earns XP.
- Shadow mode becomes per module once settings are in the database (D0).
- 10 s shutdown drain.

## Amendments

- 2026-12-11, during `0b-seams`: **`logpost` is staged and `00001` is split by owner.** The decision
  put the queued `logpost` in `0b-seams`, whose tests must stay unchanged; queued posts happen after
  the handler returns and coalescing makes the message count depend on timing, and its
  `Worker`/`Reporter` registration needs `core` from `0b-host`. So `0b-seams` gives `logpost` its
  final API with synchronous sending, and the queue, coalescing, cap, health and draining move to
  `0b-modules` with a test flush mode (§7). The owner test needs one owner per migration file, which
  `00001` (every table of the plan) didn't have; it is split into one file per owner, with planned
  package names for tables whose package doesn't exist yet (§4).
- 2026-12-11, `0b-seams` review: `Enqueue` takes a `ctx` that bounds only the enqueue (§3); the
  `0b-modules` list gains the injected clock and exact error-log counts (§7).
- 2026-12-11, `0b-host` review:
  - **Sharding hashes the key.** `key % N` crowded real snowflakes onto a couple of shards (their low
    bits are a per-process increment, nearly always 0 or 1); the host mixes the key first (§2).
  - **`Start` returns an error**: a registered `Trigger` without a chain, a second `Start`, or
    `Start` after `Shutdown`. This is how "a Trigger left out of the chain fails at start" is kept.
  - **Limits are `core.Limited`** (`Limits() core.Limits`: `Timeout`, `Shards`), one optional
    capability for any module kind, instead of `Subscriptions.Timeout`/`Shards`, which only a
    `Listener` could set (§1). Component and modal calls use the module's `Timeout` too.
  - **Registration also fails** for a command path that reaches the handler of a shorter path in
    its own `Mount` (patterns match by prefix), for an earlier route taking a path's autocomplete,
    and for a command route that would take a module's components or modals (`/<name>/…`, or a
    catch-all). `Mount` registers command and autocomplete handlers only.
  - **Health** gains a `router` row (interactions nobody handles, counted), a field for a call
    running 10 s or more, and a 2 s bound on each `Reporter`; `chain` and `router` are reserved
    names. Drops not yet warned about are logged a minute after the last warning (by the next
    successful enqueue or `Health`) and at `Shutdown`.
- 2026-12-11, during `0b-modules`:
  - **`Start` before the command sync** (§5 step 6): `h.Start(ctx)`, then sync `h.Commands()`, then
    open the gateway. `Start`'s failures are configuration errors and come before any Discord call; a
    failed sync or gateway open then takes the full shutdown path. A signal while connecting is a clean
    stop. Shutdown budgets: gateway 5 s, host 10 s, `logpost` 5 s, REST client 2 s, inside the 25 s.
  - **`logpost` details.** `Enqueue` never waits (a full queue drops), so its `ctx` only decides whether
    the post is accepted: one offered after `ctx` was cancelled (shutdown) is dropped and counted, while
    one whose `ctx` only passed its deadline is accepted, so a ban that waited out its timeout on a rate
    limit still gets its "FAILED" alert. A panic while sending counts as a failed message. Coalescing merges only
    embed-only posts (no content, files, mentions or `OnPosted`) of at most 10 embeds, never splits a
    post, and also keeps each message under Discord's 6000-character embed total. A dispatcher started
    on the job's context without its cancellation (or on `Close`'s, if the job never ran) runs the
    per-channel senders; `Close(ctx)` drains after the host and discards what `ctx` leaves. `Flush`
    sends synchronously for tests, which run without the job.
  - **Settings validation messages** name the environment variables until D0 gives settings their own
    keys, so the moved checks report exactly what they did in `config.go`.
  - **`STAFF_ROLE_IDS` is now validated** (deliberate change): `core.Shared.Validate` rejects a zero or
    repeated role ID, naming the variable.
  - **Purge failures** are logged and retried at the next hourly run, as in slice 1, rather than returned
    for the host's 1 s backoff.
  - **`/status`** defers (each `Reporter` may take 2 s). Its mode, database and cached-messages fields
    become rows: `antispam` reports its mode, `modlog` the estimated cache size (Down when the cache
    can't be read).
  - **Anti-spam's verdict** is `Drop` whenever it acts in live mode, also when the action failed: the
    message is spam either way.
- 2026-12-11, `fix-schema`: **one case per action.** The acting module opens its case; cases from the
  audit log skip entries by the bot (`ID()`) and must carry `audit_entry_id` (a CHECK ties it to
  `source = 'audit'`).
- 2026-12-12, `generic-staff`: **The staff rule lives in `core`.** Besides the contract, `core`
  holds the bot's one staff rule, since every module and the dashboard need it and a shared
  package elsewhere would only wrap `Shared`: `Member`, `Shared.IsStaff` (the guild's owner,
  Administrators, members with a role in `shared.staff_roles`), `MemberCache` and
  `MemberFromCache` (the `Member` from the gateway caches; an error when the guild or a role isn't
  cached, so callers fail closed), and `HasAnyRole` and `CheckRoles` for role-list settings
  (staff and exempt roles). Users today: `antispam` and `status`.
- 2026-12-12, `cases-core`: **The case post is the alert; posts live in `cases`, edits in `logpost`.**
  One mod-log message per live action. `cases.Post(ctx, caseID, alert)` puts the case embed in front
  of the feature's alert (a `logpost.Post`) and queues them as one message; shadow runs and failed
  actions have no case and queue the plain alert. `Post` takes the case's ID and reads it again on the
  pool `cases` is built with, so post-after-commit is enforced rather than a convention: an
  uncommitted case is skipped (the alert goes alone, with a warning); `Create` stays on the `db.DBTX`
  it is given. When sent, the message, its channel and the alert's embeds (`log_extra`) are stored in
  one update; a reason edit resends the case embed plus those embeds. `logpost` gains `EnqueueEdit`,
  queued with the channel's posts and built when sent, so the last edit shows the latest state; an
  edit that finds the message deleted (*Unknown Message*) calls the edit's `OnGone` (the case forgets
  its post) and isn't a health failure. While draining at `Close`, a channel whose sender is running
  still accepts follow-ups, so a reason edit's catch-up edit isn't lost at shutdown. The bookkeeping
  runs on the pool with its own short timeout. `/case` and `/history` live in `mod`, as planned.
- 2026-12-12, `settings-polish`: **`core` holds field errors and their English text.** Besides the
  contract and the staff rule, `core` has `FieldError` (`{Field, ID, Args}`: a settings problem as
  a message ID and named arguments), its `Err…` constructors, the `MsgID`s and their English
  catalog, and `FieldError.Render`, which fills a catalog text's `{name}` placeholders. Every
  group's `Validate` builds them and every editor renders them, so they sit with `Settings`; the
  rendering is plain substitution, no parsing beyond `{name}`. `core` imports **`duration`**, a
  new leaf shared package (standard library only) for duration text (`Parse`, `Format`), to render
  duration arguments; settings, the CLI, env seeds and anti-spam's alerts use it directly. ADR 0007
  moves rendering for other locales to `internal/i18n`; English stays in `core`.
- 2026-12-12, `i18n-core-catalog` (ADR 0007): **`core` renders a message's English through
  `msgfmt`.** The field error catalog moves to `locales/en/core.json` with generated accessors
  (`messages_gen.go`); `FieldError` is a key and a `Msg`, both unexported, the key changed only by
  `WithField`, and `core` gains `Msg`, `Arg`, `Literal`, `Namer` and `Msg.English`. `Render`'s
  plain `{name}` substitution goes: `core` imports **`msgfmt`** (a leaf: the standard library and
  `x/text`), its one call `msgfmt.FormatEnglish`. Its imports are an allow-list (depguard
  `core-imports`): the standard library, disgo, snowflake, `duration`, `msgfmt`.
- 2026-12-12, `perms-invite`: **`core` owns permission and hierarchy checks.** The bot's effective
  server permissions and the role hierarchy were private to `mod`; anti-spam needs them next and
  can't import `mod`, and the permissions report (ADR 0009) needs them now. Like the staff rule,
  they move into `core` (`permissions.go`): `PermissionName` and `PermissionNames` (Discord's display
  names in a fixed order), `RoleCache`, `CachedMember` (fails unless the member, its roles and
  `@everyone` are cached), `EffectivePermissions`, `RoleRank` with `Below` (position, then the older
  ID above) and `HighestRole`, and `BotCanAct(c, guild, bot, perm, ActTarget)`: the bot holds `perm`
  (0 for the hierarchy alone), the target isn't the owner, a member target's highest role is below
  the bot's; `ActAllowed` or the refusal, an error when something isn't cached. `mod` calls
  `BotCanAct` for the bot half of its checks (the hierarchy with its other target rules, the
  permission last), so its refusal order and messages are unchanged.
- 2026-12-12, `perms-invite`: **`core.Permissioned`, a new optional capability.**
  `Permissions() discord.Permissions` declares the server permissions a module needs; each feature
  package exports the set as a constant and pins it in its own test. `host.Permissions` is the union
  over the registered modules (`settings.Unavailable` declares its module's set too, so a module
  down for its settings still counts); the invite link and the `permissions` module's report use it
  (ADR 0009). Like `Limited`, the host only reads it.
- 2026-12-12, `perms-invite`: **The `cmdsync` module registers the commands, not `main`.** §5's
  step "sync `h.Commands()`" moves into a module, so it can run again on gateway events: at start
  `main` calls `cmdsync.Sync` before opening the gateway. A Missing Access or Unknown Guild refusal
  there is not fatal (a warning with the invite link; the gateway opens and the bot runs Degraded);
  any other start error is still fatal. `cmdsync` is a `Listener`, a `Worker` and a `Reporter`: the
  host's event table gains `GuildJoin`, `GuildReady` and `GuildLeave` (intent Guilds, keyed by
  guild); the first two only wake its job `sync` (a 1-buffered channel), which registers again with
  three tries over a minute, so the waits run on the job's context, cancelled at the start of
  shutdown, never on a handler's; `GuildLeave` marks the bot not in the server. Its health row is
  Degraded while the commands aren't registered, with the invite link when the bot isn't in the
  server (ADR 0009). It sets no `Limits`. `main` starts the host (the job idles until a wake),
  calls `Sync`, then opens the gateway, so no wake comes before the start's try.
- 2026-12-12, `bind-setup` ([ADR 0012](0012-server-binding.md)): **The guild comes from the
  binding, not the environment** (§1 Settings, §5). `main` reads the stored binding, or waits for
  it in setup mode, before building anything that takes the guild. `host.Config.GuildID` stays and
  stays fixed for the host's life. **Two hosts in sequence** (§5): unbound, a setup host
  (`GuildID` 0) runs the guard, `healthcheck` and the setup dashboard (from `bind-dashboard`) until
  bound, then shuts down;
  the full host follows on the same client. `Register` refuses `Listener`, `Commander`,
  `Interactive` and `Trigger` on a host whose `GuildID` is 0. Shutdown handles exactly one live
  host. **Two client listeners** (§2, "the host as the client's only listener"): `binding.Guard`,
  added first, records guild lifecycle events of every guild without blocking; then the host.
  **One module on two hosts**: `binding.Guard` is registered on the setup host and then the full
  host, never both at once; its state outlives each job.
- 2026-12-12, `logpost-byte-budget`: **`logpost` queues are bounded by size too** (supersedes the
  1000-post queue of §3): each channel's waiting posts are capped at 16 MiB of approximate size as
  well as 1000 posts, past either the new post is dropped and counted (an empty queue still takes
  one oversize post), and `modlog` caps a bulk-delete transcript at 1 MiB, marked in the file and
  the post ([logging.md](../logging.md#posting)).
- 2026-12-12, `modlog-left-cache`: **Audit entries are keyed by their target** (§7), no longer
  unordered: a ban or kick entry and its target's leave run on one shard in gateway order. The mod
  log names a target gone from the member cache from a bounded in-memory list of recent leaves
  instead of fetching the user, and parks a ban or kick whose leave hasn't come yet for up to 5 s
  (a `settle` job), so no REST call holds up the shard.
- 2026-12-13, ADR 0014 G9 `shard-bytes`: **The queue bound is a count and bytes, with a reserve**
  (§2). Each shard is bounded by `MaxQueue / Shards` events and by `MaxQueueBytes / Shards` of
  estimated event size (`host.Config.MaxQueueBytes`, default 24 MiB per module;
  `core.Limits.QueueBytes` per module, `cmdsync` 4 MiB), the running event included: the size is
  charged at push and released when the task returns or is discarded. The host estimates it once per
  event with a reflective walker. Each supported event has a class, content (message creates and
  edits) or protected (the rest); for a module subscribed to both, content stops at ¾ of a shard's
  slots and bytes, keeping the rest for protected events. A full shard drops the incoming event,
  never a queued one. `Register` refuses a module whose shards can't admit, empty, the largest
  estimate of an event it subscribes to. `HostStats` gains `QueuedBytes` and `DroppedProtected`, the drop warning a
  `protected` count, and after a protected drop the Degraded detail names deletes and member
  events.
- 2026-12-13, ADR 0014 slice 4b `drainer`: **`core.Drainer`, a new optional capability** (§1), for a
  module with work queued past its handlers (an `actionq.Queue`): `Drain(ctx) error`. **Shutdown
  gains a step 4** (§2): after the shards, interactions and jobs have returned, or after the host
  gave up on them at the deadline (queued events discarded, the calls still running named), the
  host calls every registered `Drainer`'s `Drain` concurrently with `Shutdown`'s `ctx`, ended in the
  second case, and returns their errors (`drain <module>: …`; a panic is logged with its stack and
  returned as `panicked: …`) joined with its own. `Drain` runs or drops what is queued and returns
  by the deadline, so `Shutdown` does too; one still running 0.5 s past the deadline is given up on
  and named (`drain <module>: still running`), so the steps after the host still run. A `Drainer` may post to
  `logpost` but never enqueue into another `Drainer`; `logpost` isn't one and still closes after
  the host. Anti-spam is the first `Drainer`; `main` no longer closes its action queue itself.
- 2026-12-13, ADR 0014 G5a `drop-notes`: **`logpost` gains a `First` lane** (§3). A post with
  `Post.First` set waits ahead of its channel's other posts, behind the message being sent and
  earlier `First` posts (FIFO among them), and is never coalesced. It is admitted past the
  channel's 1000-post and 16 MiB bounds, up to 4 waiting `First` posts per channel; a fifth is
  dropped with reason `first lane full`, counted and warned like any drop. Each is text only and
  at most 32 KiB (one message of embeds at 6000 characters of up to 4 bytes); one with files or
  larger is dropped (`first post with files`, `first post too large`), so the lane holds at most
  128 KiB a channel. A cancelled context or a closed `Poster` still drops it. Only the notices of dropped protected work set it
  (anti-spam's, G5b; `modlog`'s, G17), so they reach the mod log ahead of a raid's backlog and
  inside `Close`'s 5 s; a test in `logpost` fails for `First:` or `.First =` in any other file,
  so a new writer is a reviewed change to its allow-list.
- 2026-12-13, ADR 0014 G17 `drop-notices`: **`core.DropObserver`, a new optional capability** (§1):
  `EventsDropped(ctx, core.EventDrops)`, with `EventDrops{Since, Last, Events, Discarded}`.
  **The drop accounting of §2 gains a notice**: for an owner whose module implements it, the host
  keeps a `dropnote` period and notes each protected drop by event name after counting it (content
  drops aren't noted; other owners, the chain and `cmdsync` record nothing). When the period closes
  (a minute after its last drop or 10 minutes after its first, at least 10 minutes after the previous
  notice) the host calls `EventsDropped` with the counts per type and the span, on the period's timer
  goroutine, never the gateway loop. **Shutdown gains a step between the calls and `Drain`**: once
  the shards have returned or been discarded at the deadline, the host closes each observer's
  period and calls it synchronously with what the period held and the owner's discard count, if
  either is nonzero, so the notice is in `logpost` before `Close`; a notice the period's timer took
  just before is delivered first, since `dropnote.Period.Close` waits for a timer's `OnClose` in
  progress. Every call runs under `recover`
  (`drop notice panicked`, counted as a panic) on the module context without its cancellation. Like
  a handler, an observer may only hand work off: a blocking one stalls `Shutdown` before every
  `Drain`. The host stays infrastructure: it neither reads settings nor imports `logpost`. `modlog`
  is the first observer: it logs the notice at warn and posts it to the mod log through the `First`
  lane; its `dropnotice.go` is on `logpost`'s allow-list.
- 2026-12-13, `extindex-split` ([ADR 0017](0017-extension-index-service.md) §1): **features depend
  only on core, the infrastructure (`host`, `settings`, `db`, `logpost`, …) and shared services,
  never on each other, data included** (§4). A feature doesn't import another (depguard
  `features-independent`, unchanged). It doesn't take another feature as a dependency through a
  consumer interface that `main` satisfies with that feature's module or one of its readers. It
  doesn't read another feature's tables, outbox, settings or in-memory state. Data that two features
  need belongs to a shared service: a non-feature package that owns its tables (and its settings
  group, if it has one) and exports typed calls; features declare consumer interfaces over those
  calls. A shared service never imports a feature and never calls one (the extension index:
  depguard `extindex-no-features`). When consumers need to learn about changes, they pull: the
  service keeps a log and each consumer keeps its own cursor. Infrastructure that shows every
  module (`status`, `healthcheck`, the dashboard's overview) reads module health through the host,
  and that is not a dependency on a feature. Review enforces the wiring part; `development.md`'s
  architecture check asks "does this module read anything another feature owns?".
  **Known exceptions, tracked** (ADR 0017's audit, rows 3 and 4), each removed by its follow-up:
  the dashboard's member search reads the names `modlog`
  records (follow-up: the names move into `people`); the dashboard's overview reads
  `cmdsync.Module.State()` (follow-up: `cmdsync` reclassified as infrastructure). No new exception
  is added without a row there.
- 2026-12-13, `access-core` ([ADR 0018](0018-access-control.md) slice 1): **the host gates every
  interaction.** `core` gains the access declarations and two optional capabilities, `core.Capable`
  and `core.Scoped`; `Command.Caps` and `Interactive.ComponentCaps` name a capability or
  `core.Public` for every command path and component pattern, and the host's gate middleware checks
  them at dispatch, closed by default (`Register` fails for an ungated path or pattern, an
  undeclared capability, overlapping keys with different capabilities, or `Mount`/`With` under a
  module's router). `Shared.IsStaff` and the staff roles leave `core`.
- 2026-12-22, [ADR 0026](0026-filing-issues-from-discord.md): **`internal/secrets` joins the shared
  packages** (§4): it owns the table `secrets` and stores credentials an administrator connects at run
  time, encrypted. It imports `core` and `db`, never a feature.
- 2026-12-22, `overview-design`, **Accepted** after its gate review: **health is typed problems, figures
  and queues, not strings** (§1). The page and `/status` that read it:
  [ADR 0006](0006-dashboard-web-foundation.md), same date.

  ```go
  type Health struct {
  	Problems []Problem // nil when OK
  	Silent   []string
  	Groups   []Group // the module's figures
  	Queues   []QueueHealth
  }

  type Problem struct {
  	State   State     // StateDegraded or StateDown
  	Subject Value     // what it is about: a setting, repository, channel, role; nil: the module
  	Text    Msg       // "HTTP 404", "Missing permissions"
  	Retry   time.Time // the next try or the end of a pause; zero: none
  	Fix     *Fix      // where to fix it; nil: nowhere
  }

  type Fix struct {
  	Invite     string // the invite link, or:
  	Join       bool   // with Invite: the bot isn't in the server, so the link adds it
  	Group, Key string // a settings group and, optionally, its key
  }

  type Group struct {
  	Title   Value // nil: the module's own figures, no heading
  	State   State // a badge when not OK
  	Figures []Figure
  }

  type Figure struct {
  	Label    Msg
  	Value    Value
  	Headline bool // on the module's row too
  }

  type QueueHealth struct {
  	Label                                      Msg // "Role changes"
  	Waiting, Max                               int // Max 0: no single bound
  	Bytes                                      Size
  	OldestAt                                   time.Time // when the oldest waiting item was queued
  	Dropped, DroppedProtected, Failed, Expired int64     // since start
  }
  ```

  - **`Health` has no `State`.** The host sets `ModuleHealth.State` to the worst of `Problems`, OK with
    none, so a state always has its reason. A `Group`'s own state is a badge: it shows a repository
    failing before that counts as a problem.
  - **`Value` is a sealed interface** (an unexported method) of these types, all in `core`: `Count`
    (int64), `Ratio{N, Of int64}`, `At` (a `time.Time`; zero is never), `Msg` (a word or a name;
    `Literal` for text from outside), `Link{Text Msg; URL string}`, `ChannelID`, `RoleID`, `UserID`
    and `List []Value` (not nested). A new type comes with its rendering on both surfaces.
  - **Text is raw.** Modules escape nothing; `/status` escapes every rendered `Msg` once. Mentions,
    times and links are values, never message arguments.
  - **Times are points, never ages.** "Synced 2 min ago" is `At`, a queue's age is `OldestAt`; the
    reader's side counts, so a time ticks and follows the reader's locale.
  - **Headlines** are on the module's row, at most three, the most telling first. A counter of losses
    (`Not recorded`) is a headline the module leaves out at zero; so is any figure without a meaning
    at zero.
  - **Helpers, and an author's cost.** `h.Headline(label, value)` and `h.Figure(label, value)` append to
    the untitled group, `h.Add(Problem)` appends a problem, `h.AddAll(problems)` a list of them: 10,
    then one *and N more*; `h.AddGroups(groups)` does the same for groups. One figure costs a catalog
    entry with its description, `make generate` and one line:

    ```go
    h.Headline(msgHealthTotal(), core.Count(n))
    ```

  - **`(*actionq.Queue).Report(ctx, h *core.Health, label core.Msg)`** appends the queue's
    `QueueHealth` and, under the conditions and in the priority of the old `Queue.Health`, its problem,
    with the label as subject ("Actions: 612 waiting"), `Retry` for a pause: a module's queue block is
    that one line. `logpost` fills a `QueueHealth` itself. Counters since start aren't problems.
  - **A report that can't be read is one problem**, `core.NoStatus()` (`Status not available`); the
    error is logged, never shown: a database's can name the host, user and database. The host gives
    a panicked report the same text, Down.
  - **`ModuleHealth` gains `State`, `Label Msg` and `Group string`**, from `host.Config.Modules
    map[string]core.ModuleInfo` (`{Label Msg, Group string, Mode Mode}`), which replaces
    `Config.Modes` and which `main` builds: a feature's label is the `modules` group's, `Group` its
    settings group (`""`: none); `extensions` and `access` take their group's title; the other services
    get `host.service_<name>` messages (`host.Services()`). `Register` fails for a module without an
    entry; with no map at all, as in tests, a module is On and labelled by its name. A row is a
    feature's when its `Mode` isn't `""`.
  - **The host's own parts are typed**: a drop in the last minute is a Problem beside the module's,
    a call running for 10 s or more a group *Running* (the call: `At` its start). `HostStats` is
    unchanged.
  - **No old form.** `Detail`, `Fields`, `core.Field`, `Queue.Health`, `extindex.BoundFields`,
    `github`'s `maxDetail`, the dashboard's `redact` and `permissions.FieldInvite` are deleted in this
    slice; every module moves in it. A branch in flight moves its own report when it rebases.
  - **This replaces** ADR 0007's `Detail Msg` and `Field{Key, Name, Value Msg}` (labels and texts are
    `Msg` from the start; code picks nothing by key) and ADR 0017 §7's `Health.Fix *SettingsRef`
    (`Problem.Fix`, so each problem has its own). ADR 0014 §4's `Health` becomes `Report`. The
    overview no longer reads `cmdsync.Module.State()`: that known exception (`extindex-split`) goes.

  **Every module.** H: headline; H>0: headline, left out at zero; the rest is detail. "Shadow" figures
  only while silent.

  | Module | Figures | Queues | Problems (fix) |
  |---|---|---|---|
  | `mod` | H *Temporary bans*; H>0 *Locked channels* | Purges and locks | bans whose end keeps failing; channels whose lock or unlock keeps failing |
  | `modlog` | H *Cached messages* (`~12` or `Not counted yet`, a `Msg`) | – | Down: message cache unreadable |
  | `antispam` | H *Honeypot notice* (`Link` when posted, else its state); *Notice error*, *Notice next try*; *Old notice*; *Tracked posts*; H>0 *Posts forgotten*, *Bursts forgotten* | Actions | detector full, claims forgotten early; notice failed, channel deleted, log channel (`antispam`/`honeypot_channel`) |
  | `tags` | H *Tags*; *Prefix* when off; *Paused channels*, *Access cache misses*; H>0 *Calls not deleted* | Replies | not loaded |
  | `autoresp` | H *Active rules* `Ratio` (active of all); *Paused channels*, *Access cache misses*, *Rules reading images*; H>0 *Messages not deleted* | Replies | not loaded; outdated; one per invalid rule (the rule); rules read images and no reader runs |
  | `sticky` | H *Active stickies* `Ratio`; *Posted* | Posts | not loaded; outdated; per failing channel |
  | `levels` | H *Last save*; *Unsaved members*, *Parent unknown*, *Scope cache misses*; H>0 *Not recorded*, *Role changes refused*, *Announcements dropped*. Group *Since start*: *Roles changed*, *Announced*. Group *Shadow*: *Would sync roles*, *Last members* (`List`), *Would announce* | Role changes; Announcements | XP not saved; buffer full; reconcile skipped; per reward role (fixed in Discord or on the Levels page); announcement channel missing (`levels`/`announce_channel`); channel without permissions |
  | `github` | H *Items* (all repositories), *Last sync* (the oldest), *Calls left* `Ratio`; *Limit resets*, *Extensions used* while the catalog is cut, *Scope cache misses*; H>0 *Lookups given up*. A group per repository, with its state: *Items*, *Last sync*, *Backfill page* or *Backfill* `Capped`, *Error*, *Failures in a row*, *Next try*, and the same of the *Full check* (the resync); one never checked: *Last sync* `Never`. Group *Hints*: *Sent*, *From images*, *Dismissed*. Group *Shadow*: *Would reply*, *Would hint* (`List`, 5 at most). No repositories: H *Repositories* `None` | Replies | no token; token rejected; per repository, a resync failing for 24 h included (`github`/`repositories`); hints without extensions (`extensions`/`repositories`); channel without permissions |
  | `github`, filing | *Filing account*, *Account token expires*, *Filing repositories* `Ratio`; its problems after the index's | – | settings invalid; account rejected, unreadable, expiring or its check failing; previous token not revoked; per target unavailable or whose forms can't be read; per form not offered (all: the GitHub page, `filing`) |
  | `extannounce` | H *Would announce* in Shadow, *Posts* `Off` while disabled; *Unsent posts* (*being deleted* while disabled). A group per waiting channel: *Unsent posts*, *Error*, *Attempts*, *Next try*. *Unused routes* (`List`) | – | per waiting channel; per repository without a channel (`extannounce`/`routes`); posts dropped; changes expired |
  | `extlookup` | none: no `Reporter` | – | – |
  | `emoji` | H *Static*, *Animated* `Ratio` (once listed); *Last listed*; *Changes paused until* | – | 7TV unreachable, 7TV search paused, each with `Retry` |
  | `binding` | H *Servers left*; no server ID: the dashboard is that server's | – | as before, one each |
  | `logpost` | H *Sent* | Posts | dropping; last message failed |
  | `access` | none | – | Down: invalid document (`access`); per skipped record (`access`), *Stale records* as one |
  | `imagetext` | H *Reader* (its state), H *Images read*; *Median time*, *Too late*, *Several images*, *Reader version* | Images (*Dropped*: too many waiting; *Failed*) | slow |
  | `extensions` | H *Repositories*, *Extensions*; H>0 *Bad entries*. A group per failing repository: *Error*, *Failures in a row*, *Next try*, *Bad entries* | – | per failing repository (`extensions`/`repositories`); Down, one per invalid setting |
  | `permissions` | none | – | *Missing*: the names (`Invite`); not in the server (`Invite`, `Join`); not cached |
  | `cmdsync` | none | – | commands not registered (`Invite` when Discord refuses for want of access, `Join` when not in the server), with the cause |
  | `dashboard` | H *Sessions* | – | `Not serving`, `Web files missing`, audit write failed, Discord check failed, address header unusable, trusted proxies not set. The address, directory and cause go to the log |
  | `status`, `healthcheck` | none: no `Reporter` | – | – |
  | `chain`, `router` | none; H>0 *Not found* | – | the host's drop problem |
  | stand-in (`settings`) | none | – | Down, one per `FieldError`: no subject, the text is the field error rendered with its label; fix its group and key |

  Lists of problems, groups and values are bounded by count, never by characters. `healthcheck` writes a
  Down row as `<module>: <Text in English>`, the subject before it only when it is a `Msg`.

  **Slice `health-typed`**, one of two (`overview-page`, the redesigned page, is ADR 0006's): `core`,
  `actionq`, `host`, all modules above, `/status`, the health file and the wire; the present
  overview and Modules page are mapped to the new shape. After `filing-connect`, `honeypot-card`,
  `level-cards` and `mod-core`. *Done*: `core` tests for the helpers and bounds; a golden of every
  module's report, OK and in each problem (`healthtest.Golden`: `testdata/health.golden` in the module's
  package, rendered in English, and in `en-XA` with `NoEnglish`); `actionq`'s health tests ported to
  `Report`; a registered module without `ModuleInfo` fails; and over the full host in `cmd/kei-kun`:
  every module has its golden or is on a short "no report" list, every `actionq` queue of a module
  is in it, and every `Fix` names a settings group and key that exist; `make i18n-check`.
