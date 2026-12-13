# 0014. A shared action queue, and event handlers never wait on Discord

- Status: Accepted (2026-12-13)
- Date: 2026-12-13
- Deciders: the maintainer

## Context

kei-kun is sized for a server of about 50 000 members: a design load of 100 000 messages a day,
raids of hundreds of joins or messages a minute, and ban waves. It runs in 512 MB (`GOMEMLIMIT`
400 MiB) with Postgres on a mini PC, and compose gives it a 25 s `stop_grace_period`.

The host ([ADR 0003](0003-module-architecture.md) §2) gives every module sharded, ordered event
handling: disgo runs listeners on the gateway loop, `host.OnEvent` only enqueues, and each module's
shards run its handlers one key at a time. ADR 0003 chose hash sharding over a ready-list scheduler
(B3b over B3a) on the premise that "once log posting is off the module workers (F2), handlers are
short (a DB write, an enqueue)". Nothing writes that premise down as a rule, and nothing gives a
module a shared way to keep it once its side effects are slow. Four modules have answered on their
own:

| Code | What it built | Shape |
|---|---|---|
| `internal/logpost` (`logpost.go`, 660 lines) | One sender per log channel, a FIFO of 1000 posts and 16 MiB per channel, embed-only posts coalesced at send time, edits built when sent, `OnPosted` follow-ups accepted while closing, a job whose dispatcher outlives it, `Close` after the host, drop counting and a once-a-minute warning, health. | In-memory per-key FIFO, one worker per key. |
| `internal/modlog` (`pending.go`, `settleLoop`) | A ban or kick whose target's leave hasn't arrived is parked (one per target, at most 1024, the oldest evicted and posted at once) for up to 5 s, then posted without a name; at shutdown everything parked is posted. | A correlation buffer with a deadline. No Discord call, no worker. |
| `internal/antispam` (`queue.go`, 459 lines, merged in 14195c7) | Per-member FIFOs over a ready list, 4 workers taking members round-robin, at most 3 on bans, 1000 actions in all, a drop callback that releases the burst claim, a claim kept only on a definite refusal (`refused`), delete batches coalesced per member, bookkeeping on a detached context of 5 s capped at `close`'s deadline, workers outliving the job, `close` after the host, health from depth, oldest age, drops and failures. | In-memory per-key FIFO over a shared worker pool with a class cap. |
| `internal/extrepos` (`send.go`, 376 lines) | A durable outbox in `extrepo_posts`: oldest first per channel, a waiting channel holding back only its own rows, 5 messages and 60 s per run, nonces with `enforce_nonce` and in-window retries of an ambiguous outcome, a per-channel backoff kept on the row, the minimal-form retry for `50035`, its own failure classification (`classifySend`). | A Postgres queue drained by a job. |

Reviews keep finding the same classes of bug across them:

- **Bounds**: a count without a byte bound (`logpost` until `logpost-byte-budget`); a bound one key
  can fill (anti-spam has no per-member cap; its delete batches are the workaround).
- **Shutdown order and budgets**: who drains after whom, and what a detached context does to the
  deadline. Anti-spam's `close` was reworked in review so that it cuts running actions at
  `deadline − min(5 s, remaining/2)` and returns by the deadline; `main` grew a per-module
  `actionsCloser` beside `postsCloser` to call it.
- **Failure classification**: `antispam.refused` and `extrepos.classifySend` each read
  `*rest.Error` for 4xx, 429 and 5xx and treat everything else as ambiguous; `logpost` doesn't
  classify (a 5xx and a missing permission are both "failed").
- **Claims and retries**: when a failed side effect may be tried again, and what it holds meanwhile.

The operator asked whether the architecture is wrong. It isn't wrong; it is missing a part. The host
is right to keep handlers short and ordered; what it lacks is the written rule, a test that holds
modules to it, and one tested component for the slow part, so the next module doesn't write a fifth
queue.

### disgo v0.20.0 facts this relies on

Checked against the module source (`rest/rest_client.go`, `rest/rest_rate_limiter.go`,
`rest/request_config.go`, `rest/rest_client_config.go`):

- **429** is retried inside the call: `MaxRetries` is 10 attempts, so at most 9 retries, each
  waiting out `Retry-After` through the bucket; only the last 429 comes back as a `*rest.Error`.
- **A global or Cloudflare 429** (header `X-RateLimit-Global`, or no `via` header) sets the limiter's
  unexported global reset, and every bucket's `Wait` then waits for it, **but only if the response
  carries `X-RateLimit-Bucket`**: `Unlock` returns before its 429 handling when that header is
  missing (`rest_rate_limiter.go`, lines 201–206). A Cloudflare block page, and probably a global
  429, carry none. Then no reset is recorded and the client retries the call at once, back to back,
  up to its 10 attempts. A backlog of a thousand calls can send about 10 000 invalid requests, which
  is Cloudflare's threshold for blocking the IP for an hour. **This risk is live on `main` today for
  every caller** (anti-spam, `logpost`, the outbox, interactions), not only for queues.
- **The bucket wait counts against the caller's context**, and `Wait` returns
  `context.DeadlineExceeded` at once when the reset (the bucket's or the global one) lies past the
  context's deadline. Such a call was never sent, but its error looks like a timeout during the
  request.
- **5xx is not retried**: it comes back at once as a `*rest.Error` with the status.
- **`rest.WithCheck`** runs its checks after the bucket is taken and before each attempt is sent,
  so on every retry again; a check returning false fails the call with `discord.ErrCheckFailed`.
- **The rate limiter is replaceable**: `rest.WithRateLimiter` takes any `rest.RateLimiter`
  (`MaxRetries`, `Close`, `Reset`, `Wait`, `Unlock`), whose `Unlock(endpoint, rs)` sees every
  response and whose `Wait` runs before every attempt, retries included.
- The HTTP client's timeout is 20 s. Transport failures come back wrapped with `%w`.
- One bucket is strictly serial (ADR 0003): all of a server's bans share one, so in a raid every
  ban waits on it, whichever goroutine runs it. Discord doesn't document that bucket's rate.
- **A 429 with `X-RateLimit-Bucket` and a fractional or missing `Retry-After`** fails disgo's
  `Unlock` (`strconv.Atoi`): that call returns an error at once, without its retries. Left as is;
  `restlimit` records the reset before delegating, so the other callers are still held.
- **`Close` locks `bucketsMu` and never unlocks it**: any call after `Close` blocks for good.
  Harmless while `Close` is the last thing shutdown does with the client; left as is.
- The limiter's cleanup goroutine never stops (nothing ends its ticker), and building the client
  sends `GET /gateway` without a context.

## Options

1. **A shared component, one instance per module** (`internal/actionq`), extracted from anti-spam's
   queue, plus a leaf failure classifier (`internal/discorderr`), a host capability for draining,
   and the written rule with a test seam. Pros: fixes the bug classes at their source; modules stay
   independent (no shared key space, no shared bound one module can exhaust); the extraction can be
   a pure move because anti-spam's queue already has this shape. Cons: a new shared package and a
   capability; a cap spans only one module's queue (a moderator's `/ban` and anti-spam's bans still
   meet only in disgo's bucket).
2. **One process-wide action service**, built in `main` and injected like `logpost`. Pros: one
   memory bound, one drain step, caps across modules. Cons: modules contend for one bound, so a raid
   in anti-spam drops another module's work; fairness across modules becomes its own scheduler;
   health and keys need a module dimension. Cross-module caps buy little: Discord's bucket already
   serialises bans, and the cap exists to keep one of anti-spam's own workers free (§4).
3. **One abstraction for every side effect**, `logpost` and the outbox included. Pros: one code
   path. Cons: `logpost` coalesces at send time and builds edits when sent; the outbox is durable
   with backoffs of minutes to an hour. Forcing them in means hooks only one user needs, or behaviour
   changes to two modules that work (§5).
4. **A durable queue in Postgres for everything**, the outbox generalised. Pros: survives restarts.
   Cons: every anti-spam action becomes a write and a claim on the mini PC's database in the middle
   of a raid, when it is busiest; most actions (a timeout for a burst, a delete) are worthless after
   a restart. Right for announcements, wrong for moderation reflexes.
5. **Keep per-module queues, with a written checklist only** (bounds, byte budget, per-key exposure,
   drop accounting, drain order, detached contexts, classification, health). Pros: no new code.
   Cons: the checklist describes the bugs reviews already find; each coming module (tags, auto
   responses, sticky, levels) re-implements and re-reviews ~450 lines of concurrency. The checklist
   is kept anyway (§9) for what the component doesn't cover.
6. **Do nothing**: the next module with slow side effects calls Discord inline, which brings back
   the raid failure anti-spam was redesigned for, or writes a fifth queue.

## Decision

Option 1, landed cheapest first (§10): the rule and its test seam, then the classifier and its two
consumers, then the budget and memory tables with database bounds for handlers, a rate limiter that
honours every global and Cloudflare 429 (moved early: it closes a live risk for every caller), then
the component as a **strict line-for-line move of anti-spam's queue** and the host's drain step,
then the one new queue behaviour decided here (the global rate-limit pause). The sections below are what code is
checked against.

### 1. The rule

**Event handlers and chain steps never wait on Discord, outbound HTTP or another component's slow
work.** A handler registered with `core.On` and a `Trigger.OnMessage` may:

- read the event, the gateway caches and its own in-memory state;
- take a mutex held for the shortest span, never across I/O;
- run database statements, reads and writes, on a context from **`db.Bound(ctx)`**: one deadline of
  `db.HandlerTimeout` (2 s) for **all** of one handler call's statements together (§3, slice 3);
- hand work off without blocking: `logpost.Enqueue`/`EnqueueEdit`, `actionq.Queue.Enqueue`, a
  non-blocking send on a 1-buffered wake channel (`cmdsync`, `binding.Guard`).

It may not call Discord REST (any method whose last parameter is `...rest.RequestOpt`), make an
outbound HTTP request, sleep, wait on a channel, semaphore or lock held across I/O, or wait for
queued work to finish. Side effects that need any of those go on a bounded queue: an
`actionq.Queue` (§4), `logpost` for log posts, or a durable outbox read by a job (§5).

- **Interactions** are outside the rule: each runs on its own goroutine under its command's timeout,
  answers the user with its own REST calls and defers first (ADR 0003 §2). A command whose side
  effects are many (a future mass ban or purge) queues them like a handler.
- **Jobs** are where slow I/O belongs; they take their job context and return when it ends.
- **The one exception today** is anti-spam's `sender`, which fetches the installing member of a
  user-installed app's message when the member cache lacks them (`GetMember` on the chain). It is
  allowed by name in the seam test (§2) until G2 moves it: moving it changes when the chain can
  decide `Drop`, so it needs its own design.

The database is allowed and Discord isn't because a handler's own statements are the ordered state
the shard exists to protect (a message's create, edit and delete), they share no server-wide rate
limit, and a 2 s bound turns a hung database into fast errors rather than a stalled shard. Discord
calls share buckets across the process and can wait a minute on a rate limit. A timed-out statement
may still commit (pgx returns at the deadline by closing the connection; Postgres may finish the
statement anyway), so a timed-out create or edit could in theory commit after the channel's next
event: per-channel ordering in the cache is best-effort while the database stalls.

### 2. Checking the rule

- **Review** (code-standard, Concurrency): the rule above, word for word; a branch that adds a
  handler states which queue its side effects use.
- **The seam test, required for every module with handlers or a chain step** (slice 1).
  `discordtest.Rest` gains a time-window guard:

  ```go
  // Forbid fails tb on any REST call made until the returned func runs, except the allowed ones.
  func (r *Rest) Forbid(tb testing.TB, allow ...Allowed) (done func())

  // Allow permits method during a Forbid window; why names the exception and its ADR.
  func Allow(method, why string) Allowed
  ```

  The window, not the goroutine, decides: the tests run **with no jobs started**, so `logpost`
  sends nothing and a queue runs nothing (anti-spam's runs only on `close` or its job; `actionq`
  likewise, §4), and any REST call inside the window comes from a handler. After `done()` the test
  runs the queued work (`close`, `Flush`) and checks it as today. An allowed call is recorded like
  any other, so the test also pins that the exception still happens only where it says.
  Anti-spam's allowance: `discordtest.Allow(discordtest.MethodGetMember, "app owner not cached,
  ADR 0014 G2")`.
- **Each module's seam test covers every event type it subscribes to, and the cache-miss variants**
  that reach different code (§10 lists them per module).
- **forbidigo bans `time.Sleep`** outside tests. It is a tripwire, not enforcement: nothing uses it
  today, and every other way to block (a channel, a lock, a REST call) is invisible to it.
- **A static check is feasible but comes later** (G7): a `go/analysis` pass, `cmd/handlercheck`, run
  by `make lint`. Its roots are the function literals and method values passed to `core.On` and
  every `OnMessage` of a type implementing `core.Trigger`; it walks static calls inside the module
  and flags a method whose last parameter is `...rest.RequestOpt` (every disgo REST method and every
  consumer-side interface over one), an `http.Client` method, or `time.Sleep`. A function value
  handed to `Enqueue` is not a call, so queued work passes; an allow-list names the exceptions the
  seam test allows. depguard can't do this: it sees imports per file, not what a handler reaches.

### 3. Failure classification (`internal/discorderr`) and database bounds

**`discorderr`**, a new leaf package: the standard library and `disgo/rest` only (depguard
`discorderr-leaf`).

```go
// Kind is what a failed Discord call tells about its effect.
type Kind int

const (
	Refused     Kind = iota + 1 // a 4xx other than 429: Discord said no; the same call fails again
	RateLimited                 // a 429 after disgo's own retries
	ServerError                 // a 5xx (any status from 500 up): may have taken effect
	Network                     // transport failure: may have taken effect
	Timeout                     // ctx deadline: sent or not unknown (a bucket wait past ctx included)
	Cancelled                   // ctx cancelled (shutdown)
	Other                       // anything else, a *rest.Error without a response or an unreadable
	                            // 2xx body included: may have taken effect
)

type Failure struct {
	Kind   Kind
	Status int                // HTTP status, 0 without a response
	Code   rest.JSONErrorCode // Discord's JSON code, 0 without one
}

func Classify(err error) Failure // the zero Failure for nil
func (f Failure) Definite() bool  // took no effect for certain: Refused, RateLimited
func (f Failure) Transient() bool // may succeed later: RateLimited, ServerError, Network, Timeout
```

- `Classify` reads `*rest.Error` first, then `context.Canceled`, `context.DeadlineExceeded`, then
  transport errors; it never matches strings. `Kind` comes from the status; `Code` is passed
  through, and a consumer that branches on codes checks **`Code` before `Kind`**, as `classifySend`
  does today (unknown channel, missing access, missing permissions and `50035` before the 5xx and
  status rows). `Classify` classifies one call's error; never pass a join of several attempts'
  errors (a join of a 429 and a deadline reads as `RateLimited`, definite, though the timed-out
  attempt may have landed).
- `Network` includes every `*url.Error` that isn't a cancel or a deadline, ones never sent included
  (a bad URL, a refused dial), so `Transient` doesn't promise the call will ever succeed: a consumer
  that retries bounds its retries rather than relying on `Transient` turning false.
- Consumers in slice 2: `antispam.refused` becomes `Classify(err).Kind == Refused`;
  `extrepos.classifySend` keeps its reasons and flags and its order, reading codes, status and
  `ambiguous` through `Classify`; its `timeout` stays `errors.Is(err, context.DeadlineExceeded)`, so
  an error both cancelled and past its deadline stays a timeout. Neither changes behaviour; their existing tests are the guard.
- **Not in slice 2, each with its own gate** (§10): `Track` (below) and a `NotSent` kind, which have
  no adopter yet; counting invalid responses (401, 403, 429, the ones Cloudflare counts towards its
  10 000 in 10 minutes) per queue; `discorderr` in `logpost`'s health.
- **`Track`, when gated**, is a counter, not a flag:

  ```go
  // Track returns a RequestOpt (a rest.WithCheck) and the number of attempts it saw sent.
  func Track() (opt rest.RequestOpt, attempts func() int)
  ```

  `attempts() == 0` means the call never left: `NotSent`, definite, whatever the error says.
  `attempts() > 0` with a timeout is still ambiguous, and that is its limit: after a 429 and a retry
  whose bucket wait outlives the context, the count is 1 and nothing took effect (the one attempt
  sent was refused with 429), but a timeout during a sent attempt looks the same, so `Classify` must
  call it `Timeout`.

The global rate limit is not `discorderr`'s: it has its own package (§3a).

### 3a. The global rate limit (`internal/restlimit`, slice 5a)

A small shared package, the standard library and `disgo/rest` only (depguard `restlimit-leaf`). Its
`Limiter` wraps disgo's limiter for the whole process, so that no caller sends while Discord or
Cloudflare has said to stop.

```go
// New wraps inner, built in main with rest.NewRateLimiter(rest.WithRateLimiterLogger(log)).
func New(inner rest.RateLimiter, now func() time.Time, log *slog.Logger) *Limiter

func (l *Limiter) Unlock(endpoint *rest.CompiledEndpoint, rs *http.Response) error // records, then delegates
func (l *Limiter) Wait(ctx context.Context, endpoint *rest.CompiledEndpoint) error // enforces, then delegates
func (l *Limiter) MaxRetries() int                                                // delegates
func (l *Limiter) Close(ctx context.Context)                                      // delegates
func (l *Limiter) Reset()                                                         // delegates, clears the reset
func (l *Limiter) Until() time.Time                                               // the pending reset; zero once passed
```

- **Recording.** `Unlock` looks at the response before delegating: any 429 with
  `X-RateLimit-Global`, or without a `via` header (disgo's own Cloudflare test), records a global
  reset, **whether or not it carries `X-RateLimit-Bucket`**. The wait is `Retry-After` (seconds,
  fractions allowed), else `X-RateLimit-Reset-After`, else 5 s; clamped to at least 1 s and at most
  10 minutes, so a missing or absurd header neither lets the client hammer nor silences it for good
  (after 10 minutes each caller waiting at that moment probes once, and a new 429 records again). A later reset only extends the
  pending one. The first record of each pending reset is logged at warn with the rate-limit headers'
  names and values (never the request's headers).
- **Enforcing.** `Wait` checks the pending reset before delegating: if it lies past `ctx`'s deadline
  it returns `context.DeadlineExceeded` at once (as disgo does for its own resets: not sent);
  otherwise it waits for the reset or `ctx`, then delegates. After the inner `Wait` has taken the
  bucket it checks again, and if a reset was recorded meanwhile it releases the bucket
  (`inner.Unlock(endpoint, nil)`) and waits again; a reset past the deadline on that re-check returns
  `DeadlineExceeded` after releasing it. **Release invariant**: every error return after the inner
  `Wait` succeeded has already released the bucket, including `ctx` ending during the re-wait and a
  reset past the deadline on the re-check, so no failed `Wait` leaves an endpoint locked. Because disgo calls `Wait` before every attempt,
  its own retries stop too, and so does every caller: anti-spam, `logpost`, the outbox,
  interactions, `actionq`.
- **Wiring.** `main` builds `rest.NewRateLimiter(rest.WithRateLimiterLogger(log))`, wraps it in
  `restlimit.New`, installs it with `bot.WithRestClientConfigOpts(rest.WithRateLimiter(l))`, and,
  from slice 5b, hands it to every `actionq.Queue` as `Config.Global`.
- **Route 429s without a bucket header** are not covered: disgo still retries those back to back.
  They are per route and don't stop the whole client. `Unlock` logs any 429 that carries `via` but
  no `X-RateLimit-Bucket` at warn, at most once a minute (with the count since the last warning and
  the endpoint's route), and that warning is G14's trigger: a per-endpoint reset follows if it
  appears.
- **Wait headers.** A `Retry-After` that isn't a number counts as missing the wait altogether
  (5 s), not as a cue to read `X-RateLimit-Reset-After`, which belongs to the route's bucket; one
  out of float range clamps like any other.
- **Interaction replies are held too.** A reply held by a reset that ends inside its context's
  deadline but after Discord's 3 s acknowledgement window is sent late and refused with 404 Unknown
  interaction. Discord's docs say interaction callbacks and webhooks may not count towards the
  bot's global limit, so holding them on `X-RateLimit-Global` (unlike a Cloudflare block, which
  covers every request) may be stricter than needed: G16. Unchanged here.
- **Not held**: the binding's application check (`internal/binding/appcheck.go`) calls
  `discord.com/api` through its own `net/http` client. It runs only while the bot is unbound
  (setup mode): when the guard's job starts, once a minute, and once per server it decides on a
  join, each with a 5 s timeout and no retry; a 429 fails the check.
- **Tests** (deviation from slice 5a's Done list): the client talks to an in-memory
  `http.RoundTripper` (`rest.WithHTTPClient`) instead of an `httptest` server, inside a synctest
  bubble, so every wait, disgo's included, runs on the bubble's clock; a socket isn't durably
  blocking, so time in a bubble wouldn't advance past one. disgo's limiter is built outside the
  bubble because its cleanup goroutine never ends.

**`db.Bound(ctx)`** (slice 3): `context.WithTimeout(ctx, db.HandlerTimeout)`, 2 s, called **once per
handler call** and used for every statement of that call, reads included (the message cache lookup
an edit or delete needs is a read). A handler that needs two statements shares the 2 s. A statement
cut by it is the handler's error, counted by the host as today.

### 4. The component (`internal/actionq`)

A shared package (depguard `actionq-imports`, strict: the standard library, `snowflake`, `core`;
`discorderr` joins the list when something in `actionq` uses it). It is anti-spam's `queue.go` moved, its constants turned into `Config` fields with
anti-spam's values, its `action` exported as `Item`. Slice 4a adds nothing else; this section states
what the moved code does, and marks the two later additions.

```go
type Config struct {
	Workers      int           // anti-spam: 4
	MaxItems     int           // waiting items over all keys; anti-spam: 1000
	Caps         map[Class]int // running items per class, each below Workers; anti-spam: {"ban": 3}
	Timeout      time.Duration // each item, from when a worker takes it; anti-spam: 1 min
	Bookkeeping  time.Duration // Bookkeeping's bound; anti-spam: 5 s
	BacklogDepth int           // Degraded at this many waiting; anti-spam: 500
	BacklogAge   time.Duration // or the oldest waiting this long; anti-spam: 2 min
	Global       GlobalLimit   // slice 5b: the pause; nil before
}

type Class string // "" is uncapped

type Item struct {
	Key   snowflake.ID // one key's items run in enqueue order, one at a time
	Name  string       // logs: "honeypot", "duplicates", "deletes"
	Class Class
	Run   func(ctx context.Context) error
	// Drop undoes what the item holds when it never runs (a claim, a batch) and returns how many
	// units it gives up; nil counts one. Called without the queue's lock; must not block.
	Drop func() int
}

// GlobalLimit is the consumer side of restlimit.Limiter.
type GlobalLimit interface{ Until() time.Time }

func New(cfg Config, now func() time.Time, log *slog.Logger) *Queue
func (q *Queue) Enqueue(ctx context.Context, it Item)       // never blocks
func (q *Queue) Job() core.Job                              // starts the workers, named "actions"
func (q *Queue) Close(ctx context.Context) error            // Drain from slice 4b
func (q *Queue) Bookkeeping(ctx context.Context) (context.Context, context.CancelFunc)
func (q *Queue) Health(ctx context.Context) (core.State, string, []core.Field)
func (q *Queue) Settled() <-chan struct{}                   // tests
```

What it does (as anti-spam's queue does today):

- **Per-key FIFO.** Items with the same key run in enqueue order, one at a time.
- **Workers and fairness.** `Workers` goroutines take from a list of ready keys (an item waiting,
  none running), oldest first; a key that ran goes to the back. This is ADR 0003's B3a, right here
  because side effects are the slow calls that made hash sharding acceptable only for handlers.
- **Class caps.** A ready key whose head item's class is at its cap is skipped, not reordered, and
  stays ready; the oldest such key runs first when a slot frees. Caps are below `Workers`, so a
  worker always serves other classes.
- **Bound with drop-and-count.** An item is refused when the queue is closed (reason `shutdown`) or
  `MaxItems` wait (`queue full`); its `Drop` runs on the caller's goroutine, the units are counted,
  a warning (`actions dropped`, `dropped`, `reason`) is logged at most once a minute, drops not yet
  warned about are logged by the next `Health` or at `Close`, and health is Degraded for a minute.
- **Each run** gets `Timeout` from when a worker takes it, runs under `recover`, and an error is
  logged once (`action failed`, `action`, `key`, `err`) and counted; a panic likewise
  (`action panicked`).
- **Health**: `Queued actions`, `Oldest queued action`, `Dropped actions`, `Failed actions`;
  Degraded for a minute after a drop (`dropping actions: <reason>`) or at the backlog thresholds
  (`action backlog: <n> queued, oldest <d>`).
- **Detached bookkeeping.** `Bookkeeping(ctx)` returns `ctx`'s values without its cancellation,
  ending after `Config.Bookkeeping` or at `Close`'s deadline, whichever is first.
- **Workers outlive the job.** `Job()` starts them on the job's context without its cancellation;
  they keep running while the host's shards, which enqueue, drain after the jobs' context ends.
  Without the job (tests), nothing runs until `Close`.
- **`Close(ctx)`** refuses new items and runs what waits. If `ctx` has a deadline, running items
  are cut at `deadline − min(Bookkeeping, remaining/2)`: they are cancelled, what still waits is
  dropped (`Drop`, reason `shutdown`, counted, warned), and their bookkeeping runs until the
  deadline. `Close` returns by the deadline.

Added later, each in its own slice:

- **The global pause (slice 5b, decided by the maintainer).** Before taking an item, a worker reads
  `Config.Global.Until()`. While that lies in the future, the worker takes nothing and waits until
  the reset passes or `Drain` begins, whichever is first; items keep their place and their order.
  Items already running are not interrupted: they wait in `restlimit`'s `Wait` or return
  `DeadlineExceeded`. Health is Degraded while paused (`paused: global rate limit until <time>`),
  with a `Paused` field. **If a reset is still pending when `Drain` begins**, the waiting items are
  dropped at once with reason `shutdown` (claims released, counted, warned) instead of run: they
  would only fail against the reset. With no reset pending, `Drain` runs them as usual. Only global
  resets pause: a route reset (the ban bucket's) is seconds, under the one-minute budget, so its
  calls wait inside disgo, and the class cap already keeps a worker for other routes.
- **`Drainer` (slice 4b)**: `Close` becomes `Drain`, called by the host (§6).

What it deliberately does not do:

- **No retries, no delays, no persistence.** Anti-spam and `logpost` never retry (a failed action
  releases its claim, so the member's next offence acts again); the outbox retries durably over
  minutes, which memory can't. An item that wants another try enqueues a new one.
- **No merging.** Anti-spam keeps its open delete batch per member and the batch's `Run` takes it.
  A merge hook comes only when a second module needs one.
- **No byte bound, no per-key cap, no expiry yet.** Anti-spam's items are bounded per member by
  claims and batches, and its memory is in §7's estimate. `MaxBytes` is G9c (gated, right after G9
  and G9b); `MaxPerKey` and `MaxAge` are gated follow-ups (G3, G4).
- **No settings.** An item reads its module's settings when it runs (§8).
- **No cross-module coordination.** Each module has its own instance.

### 5. What uses it, and what doesn't

| Code | Fit | Why |
|---|---|---|
| `antispam` queue | **Moves into `actionq`**, line for line (slice 4a). | It is the component. What stays in `antispam`: the burst claims (`recent.go`) and when to keep or release one (through `discorderr` from slice 2), the delete batches, reading settings at run time, the alerts. |
| `modlog` parking | **Doesn't fit; stays.** | Parking waits for a correlated *event* (the target's leave), not for slow I/O: its output is a `logpost.Enqueue`, which never blocks, and it has no worker to schedule. Its bound evicts by posting early without a name, a degraded post rather than a drop. Its handlers get the seam test (slice 1) and `db.Bound` (slice 3). |
| `extrepos` outbox | **Doesn't fit the queue; adopts `discorderr`** (slice 2). | It is durable: rows survive restarts, order is per channel in SQL, a channel's backoff lasts up to an hour, and a nonce makes an ambiguous send safe to repeat within Discord's window. It already runs off the event path (the `poll` job). |
| `logpost` | **Doesn't fit; stays.** | One sender per channel is already a per-key FIFO with a worker per key, which suits a handful of channels. Its coalescing happens at send time, its edits are built when sent, and its close accepts `OnPosted` follow-ups from running senders; on `actionq` each needs a hook only it uses, and its 800 lines of tests guard the busiest path. Moving it saves roughly 150 lines. Revisit if a second send-time coalescer appears. |
| `cases` DM limit | **Not a queue.** | A token bucket that skips (`dm = skipped`), never waits. |
| `github` fetch client | **Not in scope.** | GitHub, not Discord, with its own priorities and reserves, run from jobs and interactions, never handlers. |

Later modules: the scheduler is a durable runner like the outbox (`scheduled_actions`,
`FOR UPDATE SKIP LOCKED`), not an `actionq`; tags and auto responses answer from a chain step
through an `actionq` keyed by channel; sticky reposts through one keyed by channel.

### 6. Draining and shutdown order (`core.Drainer`, slice 4b)

```go
// Drainer is a module with work queued past its handlers. The host calls Drain after its shards,
// interactions and jobs have returned, within Shutdown's deadline.
type Drainer interface{ Drain(ctx context.Context) error }
```

- `host.Shutdown(ctx)`: stop intake and cancel the jobs (as today); wait for shards, interactions
  and jobs; then call every registered `Drainer`'s `Drain` **concurrently** with the same `ctx`,
  and return their errors joined with its own. Queues run throughout (their workers don't stop when
  jobs are cancelled); `Drain` comes after the shards only so nothing enqueues once it has closed. A
  `Drainer` may post to `logpost` but never enqueue into another `Drainer`.
- **`Drain` also runs when the host missed its deadline** (shards still busy at `ctx`'s end): the
  host discards its queued events as today, then calls `Drain` with the ended `ctx`. With no time
  left, the cut is immediate: running items are cancelled, waiting items dropped with their claims
  released, counted and warned, and their bookkeeping has no time (no hit row, case or alert for
  them). That is still better than skipping it: the drops are counted and logged, and nothing runs
  past the budget.
- `Drain` cuts at `deadline − min(5 s, remaining/2)` and returns by the deadline (§4), so the host
  returns by its deadline too, apart from a stuck call that ignores its cancelled context, which the
  host already reports by name.
- `logpost` is not a `Drainer`: `main` closes it after the host, as today, because every `Drainer`
  posts to it.
- `main` loses `actionsCloser` and its `close antispam actions` log line; the host's shutdown error
  carries a `Drain` failure instead.

**Budgets**, inside compose's 25 s:

| Step | Budget |
|---|---|
| Gateway close | 5 s |
| Host: shards, interactions and jobs, then queues (`Drain`, cut by `deadline − min(5 s, remaining/2)`) | 10 s |
| `logpost.Close` | 5 s |
| REST client close | 2 s |
| **Total** | **22 s** (3 s margin) |

A new shutdown step takes its budget from this table in an amendment and keeps the total at or under
22 s. Slice 3 puts the table in `architecture.md`.

### 7. Memory at the bounds (an estimate)

The table below is **an estimate, not a measurement**: sizes per item are guesses from Discord's
limits, and the total is a worst case that needs every bound full at once. Slice 3 puts it in
`architecture.md` as the memory budget; a new bounded structure adds its row in the branch that adds
it. Slice 4a's *Done* measures the anti-spam row.

| Structure | Bound | Worst case (estimate) |
|---|---|---|
| Host: `modlog`'s shard queues | 10 000 events per module, over all its subscriptions; message events shared by pointer with the chain | ~80 MiB (~8 KiB per message event) |
| Host: the chain's shard queues | 10 000 | shares `modlog`'s message events; ~0 extra |
| Host: other modules' shard queues (`cmdsync`) | 10 000 | small events, except `GuildReady` carrying the guild; < 5 MiB |
| Host: in flight | 8 shards per subscriber and the chain, each one event; interactions | < 5 MiB |
| Anti-spam: the action queue | 1000 items, each a closure over one message (content, embeds, attachments' metadata, member) | ~16 MiB; **count only** |
| Anti-spam: in flight | 4 running actions | < 1 MiB |
| Anti-spam: `recent` claims and the duplicate `Detector` | time-bounded (claims 10 min after the outcome; the detector's window), **no count bound** | ~1 MiB normally; a raid of 10 000 messages inside the window at ~4 KiB of keys each, ~40 MiB |
| `logpost` | 1000 posts and 16 MiB per channel; 4 log channels, plus one draining after a channel change | 80 MiB |
| `modlog`: recently left and parked | 1024 each | < 1 MiB |
| `extrepos`: one index fetch | body capped at 32 MiB decompressed, then parsed as a stream into ≤ 20 000 packages | ~32 MiB body + ~20 MiB model while a poll runs |
| `github`: one response | 16 MiB decompressed | 16 MiB |
| disgo caches (guilds, channels, roles, 50 000 members) | the server's size | ~50–100 MiB |
| `people`: lookup LRU (ADR 0013 `hist-people`) | 5000 people | ~1 MiB |
| `people`: normalised member names | 8 MiB, key + value + 64 B per entry | 8 MiB |
| **Total** | | **~330–430 MiB** |

That total is past `GOMEMLIMIT` at its top end, and honestly so: three rows have no byte bound (the
host's shard queues, the action queue, anti-spam's time-bounded state), and two (the fetches) are
transient. The realistic raid peak is lower (the fetches run every few minutes, not during every
raid; the shard queues fill only if a handler stalls), but nothing enforces that. The risk is
garbage-collector thrash near `GOMEMLIMIT` and, past `mem_limit`, an OOM kill mid-raid. The two
largest unbounded rows are the host's shard queues and anti-spam's detector, so both bounds move up
to run right after slice 3, each with its gate first: G9 (a byte bound on the host's shard queues)
and G9b (a count bound on the duplicate `Detector` and `recent`).

**Constraint: no new module or queue that adds a row to this table lands before G9, G9b and G9c.** Moving
existing code (slice 4a) adds no row. The two `people` rows (ADR 0013 `hist-people`) were judged
outside it: `people` is neither a host module nor a queue, and both rows are bounded.

### 8. The hard cases

Expected behaviour after slice 4b unless another slice is named.

**A raid of 300 distinct members with bans plus duplicate spam.** 300 members join within a minute;
each posts in the honeypot (`ban`) and the same text in five channels.

- The gateway loop only enqueues. `modlog` caches every message on its shards (one bounded insert
  each); the chain runs anti-spam's step, which decides in memory and enqueues, returning `Drop` in
  microseconds.
- Per member the queue holds at most three items: the ban (class `ban`), a duplicate run's timeout
  behind it (same key), and a delete batch for repeats and late copies (up to 100 messages).
  **Drops begin at about 334 members** whose items are all waiting at once (1000 ÷ 3); members whose
  ban has already run free their slots, so a raid spread over a minute holds more.
- **Rate and time to clear.** Discord doesn't document the ban bucket; this ADR plans with **1 ban
  per second** and slice 4a's live test records the real `X-RateLimit-Limit`/`Reset-After`. Three
  workers on bans don't speed the bucket up; they keep the bucket busy while one worker is free.
  At 1 ban/s, 300 bans take **about 5 minutes**; at 0.5/s, 10 minutes. Health is Degraded from 500
  queued (not reached here: at most ~900) or the oldest item waiting 2 minutes (reached after about
  2 minutes). Pre-action DMs don't slow it: the DM bucket's 10 shared tokens go in the first seconds
  and later DMs are `skipped` at once (ADR 0008 §5).
- The fourth worker serves members with no ban at their head: duplicate-only spammers get their
  timeouts and deletes during the ban backlog.
- While a member's ban waits, their claim holds, so further messages are repeats, deleted in their
  batch; no second action, case or alert.
- **A drop's consequence**: the dropped item does nothing (a dropped ban: no ban, case, hit row or
  alert, the message stays up), its claim is released, and the member is acted on again only if they
  post again (a honeypot message, or a duplicate run that re-triggers). A raider who posted once and
  stopped stays in the server until staff act, and nothing tells staff which ones beyond the
  `Dropped actions` count, the warning and the Degraded row: that is what G4's per-member cap and
  pending decision 2 address.
- Each ban's case and alert go to `logpost`, whose mod-log channel coalesces embed-only alerts ten
  to a message.
- A timeout queued behind a member's successful ban finds the member gone and fails as refused (the
  ban's message deletion covered the copies); skipping such moot items is G8.

**A Discord 5xx outage for 5 minutes.**

- disgo doesn't retry a 5xx, so each call fails fast (or after 20 s if Discord hangs the
  connection). An action's failure is `ServerError` or `Network`: transient, so its claim is
  released and the member's next offence enqueues again. The queue holds at most one action per
  member and burst, so it grows with the number of active spammers, not their message rate, up to
  its bound.
- Failed alerts go to `logpost`, which fails on the same outage and counts it; its bounds hold
  memory. When Discord returns, `logpost` sends what is still queued in order, and new actions
  succeed.
- Health: `Failed actions` climbs; Degraded on backlog or drops. `/status` is an interaction and may
  fail to answer; the dashboard's `/api/status` reads the same health.
- A pause on consecutive transient failures, which would spare the doomed calls and the failed
  alerts, is not part of this ADR (G3, gated).

**A 429 storm.** Two branches, by where the reset lands.

- **Route 429s, or a global reset inside the action's remaining budget.** disgo retries inside the
  call (up to 9 retries), each waiting out `Retry-After`; the action holds its worker meanwhile and
  usually succeeds. With a global reset (recorded by `restlimit` from slice 5a), every call waits,
  so all four workers sit in `Wait`; from slice 5b the idle workers also stop taking items, so no new
  item starts a doomed wait. Items queue
  in order; the backlog ages (Degraded at 2 minutes) and the bound drops new items. The chain and
  `modlog`'s shards are untouched: they make no REST calls.
- **A global or Cloudflare 429 without `X-RateLimit-Bucket`** (a Cloudflare block page, likely a
  global 429), the case disgo misses.
  - **Today (before slice 5a)**: disgo records nothing and retries each call back to back, 10
    attempts; every worker then takes the next item and does the same, and so do `logpost`'s senders
    and the outbox. A backlog of 1000 actions is about 10 000 invalid requests in seconds, which is
    Cloudflare's threshold: the bot's IP is blocked for an hour, every call fails, and anti-spam is
    blind for that hour.
  - **From slice 5a**: `restlimit` records the reset from the first such response (`Retry-After`,
    clamped to 1 s – 10 min) and every caller's next `Wait` honours it: disgo's retry of that call
    waits or returns `DeadlineExceeded` without sending, and no other call is sent until the reset
    passes. The burst is one invalid request per call already in flight, not ten per call queued.
    Without slice 5b, anti-spam's workers still take items, each failing at once with `Timeout` if
    the reset lies past its deadline: the backlog burns locally in seconds (claims released, alerts
    `failed`), but sends nothing.
  - **From slice 5b**: at most the items already running (four) fail with `Timeout`, their claims
    released; every worker then waits without taking items until the reset passes or `Drain`
    begins; the queue keeps its items and order; health is Degraded `paused: global rate limit until
    <time>`. When the reset passes, workers resume in the queue's order. A pause that outlasts the
    backlog thresholds drops new items at the bound as usual, so memory holds. A shutdown during the
    pause drops the waiting items with reason `shutdown` (§4).
- **Interactions during a global reset** (slice 5a): a command's deferral or reply waits like every
  call. A reset past the interaction's context deadline fails it at once, unsent; one that ends
  inside the deadline but after Discord's 3 s acknowledgement window sends the reply late, and
  Discord refuses it with 404 Unknown interaction. Whether interaction callbacks should skip a
  global (not Cloudflare) reset is G16.

**Shutdown mid-backlog.** SIGTERM with 400 actions queued.

- Gateway closed (5 s). The host stops intake and cancels jobs; the shards finish what they hold,
  each chain step enqueueing in microseconds; the action workers have been running throughout.
- The host calls `Drain` on anti-spam's queue with what is left of its 10 s, say 9 s. The queue
  refuses new items and runs on until the cut at `deadline − min(5 s, 9 s ÷ 2)`, 4.5 s from now.
  At the cut, running actions are cancelled (their Discord calls return `Cancelled`, their claims
  are released) and the waiting ones are dropped with reason `shutdown`, counted, one warning. The
  cancelled actions' hit rows, cases and alerts run on their bookkeeping contexts until the
  deadline; `Drain`, and with it `Shutdown`, returns by the deadline.
- If a global reset is pending when `Drain` begins (slice 5b), the waiting items are dropped with
  reason `shutdown` at once rather than run against it.
- If the shards used the whole 10 s, `Drain` runs with no time: everything waiting is dropped and
  counted at once, with no bookkeeping for the running ones (§6).
- `logpost` then sends what was queued, the cancelled actions' alerts included, within its 5 s.
  Total at most 22 s.
- Whether staff should also see a mod-log post listing the members left unhandled is pending
  decision 2 (G5).

**A hung database.**

- Handlers: from slice 3 each handler call's statements share `db.Bound`'s 2 s, so a `modlog`
  handler returns within 2 s instead of the 30 s handler timeout; its shards slow to that pace and
  drop past their bound, counted, Degraded. Before slice 3 they wait up to 30 s per event and drop
  the same way, later. A handler's wait for a pool connection counts against its 2 s; the pool is
  sized explicitly (`db.MaxConns`, 16, not pgx's `max(4, NumCPU)`) for the shards, the action
  workers, the jobs and dashboard reads, with no connections reserved. Dashboard reads (2 s each)
  are capped only by the per-member rate limit, so a burst of them can still make handlers wait.
  Each timeout closes its connection, so a stall also costs reconnects.
- Anti-spam's chain step does no database work, so detection, claims and enqueueing go on.
- Actions: the bookkeeping context (5 s) bounds an action's hit row, case and alert; following ADR
  0008 §10, a failed case insert leaves the action standing and the alert going alone with
  *Errors*. Bans still happen, but each action then holds its worker up to 5 s longer: at 3 ban
  workers, a 300-member raid adds about 300 × 5 s ÷ 3 ≈ 8 minutes on the database's account,
  Degraded on backlog age throughout. Once the ladder lands, its strike count needs its own short
  bound (its slice's concern; ADR 0008 §10 already takes step 1 on a failed count).
- A fast-fail breaker (skip the database for a while after a timeout) would restore raid speed; it
  is a `db` decision with users beyond the queue, so it is G10, designed only if slice 4a's
  hung-database test shows the 8 minutes matter.

**A settings change mid-backlog.** An item reads its module's settings when it runs:

- **Changes that make an item do less apply** to queued items: shadow mode switched on stops queued
  bans, timeouts and deletes (recorded as shadow, the alert says so); an action set to `none`, a
  channel no longer the honeypot, a member now exempt or staff, a log channel unset. An item left
  with nothing to do releases its claim.
- **Changes that make an item do more** are pending decision 1: today, shadow mode switched *off* turns
  actions queued under shadow into live bans, and their class was fixed as non-ban when queued, so
  they also bypass the ban cap.
- Bounds and caps are constants; changing them needs a restart.

**Memory at the bounds.** Every queue is full at once.

- New work is dropped at each bound and counted where it is dropped; nothing blocks the gateway loop,
  which only does non-blocking sends.
- §7's estimate tops out above `GOMEMLIMIT`; near it the garbage collector works harder, and past
  `mem_limit` (512 MB) the container is killed and restarts, losing queued actions as a shutdown
  without the drain would. G9 is moved up for that reason, and slice 4a measures the anti-spam row:
  a `make test-scale` test fills the queue with maximum-size messages and records the heap's growth.

### 9. Process

- **Behaviour changes to existing modules get a design gate first.** A slice that changes what a
  module does gets an amendment to this ADR or to the module's ADR, reviewed and approved, before its
  code. A migration slice that turns out not to be behaviour-preserving stops and goes back to the
  gate instead of landing with "small" changes. The changes this ADR itself decides, and so gates
  by its acceptance: `db.Bound` in handlers (slice 3), `Drainer` and the removal of `actionsCloser`
  (slice 4b), the global rate limit (slice 5a, which changes every caller's behaviour under a global
  429) and the queue pause (slice 5b).
- **The checklist** (Option 5) goes into `development.md` as the review guide for any side effect,
  queued or not: count and byte bound, per-key exposure, drop accounting and its warning, health,
  failure classification through `discorderr`, detached contexts capped by the drain's deadline, the
  shutdown budget row, the memory budget row, the seam test.

### 10. Migration

Slices, one or two commits each, cheapest first.

- **1. `handler-rule`**: the rule (§1) in `code-standard.md` and `development.md`;
  `discordtest.Rest.Forbid` and `Allow` (§2); forbidigo `time.Sleep`; a seam test per module.
  *Done*: seam tests, each under `Forbid` with no jobs started, sending every subscribed event type
  and its cache-miss variants:
  - `modlog`: `GuildMessageCreate`, `GuildMessageUpdate`, `GuildMessageDelete`,
    `gwext.GuildMessageDeleteBulk`, `GuildMemberJoin`, `GuildMemberLeave` (with and without a parked
    action), `GuildMemberUpdate`, `GuildAuditLogEntryCreate` (ban and kick with the target cached,
    in the recently left list, in neither so it parks); a thread whose parent isn't cached;
  - `antispam` (chain step): a honeypot hit, a duplicate run, a repeat, a late copy, an app's message
    with the owner cached and not cached (the allowed `GetMember`), a member whose roles aren't
    cached, a thread whose parent isn't cached;
  - `cmdsync`: `GuildJoin`, `GuildReady`, `GuildLeave`;
  - `binding.Guard` (client listener): `Ready`, `GuildJoin`, `GuildReady`, `GuildAvailable` (bound
    server and another), `GuildLeave`;
  - a `discordtest` test that a call inside the window fails the test, an allowed one doesn't, and a
    call after `done()` doesn't;
  
  docs; CI green.
- **2. `discorderr`**: the package (§3) with `Classify`, `Definite`, `Transient`, and its two
  consumers: `antispam.refused` and `extrepos.classifySend` (reasons, flags and code-before-status
  order unchanged). *Done*: table tests covering every row of anti-spam's `TestRefused` and every
  `classifySend` case, wrapped errors through `errors.Is`/`As`, a `*rest.Error` without a response;
  anti-spam's and extrepos' existing tests pass unchanged; `architecture.md` row; CI green.
- **5a. `restlimit`**, right after slice 2 because it closes a live risk (§3a): the package, built and
  installed in `main`. **Header assumption**: a global or Cloudflare 429 carries `Retry-After` and may
  lack `X-RateLimit-Bucket`; provoking a real one against Discord would risk the block this prevents,
  so the tests use recorded shapes and the warn log records the headers of the first real one in
  production, to be checked against this assumption. *Done*: tests against a real disgo client on an
  `httptest` server: a global 429 with and without a bucket header, a Cloudflare 429 without `via`
  and without a bucket header, a route 429 that records nothing, `Retry-After` missing, fractional,
  zero and huge (the floor and the cap), a reset that passes; disgo's retries of the refused call
  waiting or returning `DeadlineExceeded` without a second request reaching the server; a second
  caller blocked by the first's reset; a reset recorded while a caller holds the inner bucket, the bucket released, and a later call on
  the same endpoint not blocked once the reset passes, also after `ctx` ended during the re-wait and
  after a reset past the deadline on the re-check (the release invariant); a route 429 with `via`
  and no bucket header logged at warn once a minute with its count, recording no reset;
  `MaxRetries`, `Close` and `Reset` delegated; `main` wiring; `architecture.md` row; CI green.
- **3. `budgets`**: the shutdown budget table (§6, as today's code gives it) and the memory estimate
  (§7) in `architecture.md`; `db.Bound` and `db.HandlerTimeout`, used by every handler (`modlog`'s
  are the only ones with statements). *Done*: a `db` test that `Bound` ends at 2 s on an injected
  context; a `modlog` test per handler with a pool that never answers, each returning within the
  bound with its error counted, reads included (an edit's cache lookup); `logging.md` failure
  behaviour; the rule text in `code-standard.md` and `development.md` names `db.Bound`; CI green.
- **G9 `shard-bytes`** and **G9b `detector-bound`**, each gate first, right after slice 3: a byte
  bound on the host's shard queues, and a count bound on anti-spam's duplicate `Detector` and
  `recent`. Their designs are in the Amendments below.
- **G9c `action-bytes`**, gate first, right after G9 and G9b: a byte bound on anti-spam's action
  queue, sized with G9's walker, carried into `actionq` as `Config.MaxBytes` by slice 4a's move.
  Without it, 1000 raiders posting 175–300 KiB messages in the honeypot, banned at 1 a second, hold
  170–300 MiB for about 16 minutes. Its gate states its own memory total and keeps the top end
  under about 375 MiB; otherwise `logpost`'s 80 MiB or raising `GOMEMLIMIT` is a separate decision.
  No new module or queue with a memory row lands before G9, G9b
  and G9c (§7).
- **4a. `actionq`**: anti-spam's `queue.go` moved line for line into `internal/actionq`, its
  constants into `Config` with anti-spam's values, anti-spam calling it; `refused` already in
  `discorderr`. The goal is that the next module with slow side effects uses it instead of writing
  its own; no behaviour change. **Visible changes**, the complete list: the failure and panic logs'
  attribute `user` becomes `key`; nothing else. The drop warning (`actions dropped`), its reasons
  (`queue full`, and `shutdown` for an enqueue after close as well as for abandoned items), the
  health fields and Degraded texts, the job name `actions`, `close`'s cut and the bookkeeping cap
  are unchanged. *Done*: every antispam test outside the `TestQueue*` tests passes unchanged:
  `TestBiggestCase`, `TestAlertWithCaseFits`, `TestParseHoneypotAction`, `TestAuthorSkipped`,
  `TestHoneypotDecision`, `TestNormalize`, `TestAttachmentKey`, `TestMessageKeys`,
  `TestDetectorTriggersOnThirdChannel`, `TestDetectorTriggerClearsOtherKeysToo`,
  `TestDetectorWindow`, `TestDetectorWindowBoundaryIsInclusive`, `TestDetectorSeparatesUsersAndKeys`,
  `TestDetectorAttachmentKey`, `TestDetectorOutOfOrder`, `TestDetectorConfigEdges`,
  `TestDetectorSweepsIdleUsers`, `TestDetectorConcurrentUse`, `TestUserInstalledApps`,
  `TestUserInstalledAppDeleteFails`, `TestUserInstalledAppDuplicates`, `TestVerdict`,
  `TestPermissions`, `TestHealthShadow`, `TestHoneypot`, `TestHoneypotAttachmentsAndEmptyText`,
  `TestHoneypotBurstActsOnce`, `TestHoneypotRepeats`, `TestHoneypotConcurrentBurstActsOnce`,
  `TestHoneypotThreads`, `TestForwardedMessages`, `TestAlertEscapesNames`, `TestExemptAuthors`,
  `TestCheckedMembers`, `TestCacheMissNotChecked`, `TestMemberWithoutMemberDataIsChecked`,
  `TestHoneypotOff`, `TestHoneypotMessageSkipsDuplicateDetector`, `TestQueryRecordHoneypotHit`,
  `TestChainDoesNotWaitOnREST`, `TestTimeoutsFlowDuringBanRaid`, `TestShadowSwitchedDuringBacklog`,
  `TestClaimRelease`, `TestHitAfterBanTimeout`, `TestMemberOrderAcrossRules`,
  `TestShutdownWithHeldBan`, `TestDeleteFloodCoalesced`, `TestDeleteAll`, `TestDeleteAllChunks`,
  `TestBulkDeleteFails`, `TestDeleteAllRechecks`, `TestNoOpReleasesClaim`, `TestRecentForgets`,
  `TestRecentClaims`, `TestRecentRunsKept`, `TestSettingsValidate`, `TestSettingsMessages`,
  `TestSettingsSpec`, `TestDuplicates`, `TestDuplicateKeys`, `TestDuplicateRepeatsAndReset`,
  `TestLateCopies` (and `TestRefused`, whose rows slice 2 copied into `discorderr`); the
  `TestQueue*` tests (`MemberOrder`, `BanCap`, `Overflow`, `BacklogAge`, `Failures`,
  `ShutdownDrains`, `CloseWithoutJob`, `ShutdownAbandons`, `CloseBudget`, `RoundRobin`) move to
  `actionq` with only the renames and the `key` attribute changed; a hung-database test (a pool that
  never answers) bounding each action's database wait by the bookkeeping context; the
  `make test-scale` heap test of §8; the ban bucket's headers recorded in a live test on the test
  server; `antispam.md` points to `actionq`, `architecture.md` row, ADR 0008 amendment; the rule
  text in `code-standard.md` and `development.md` names `actionq.Queue.Enqueue`; CI green.
- **4b. `drainer`**: `core.Drainer`; the host calling `Drain` after its shards, concurrently, also
  after a missed deadline (§6); `actionq.Close` renamed `Drain`; anti-spam implementing `Drainer`;
  `main`'s `actionsCloser` removed. **Visible changes**: the `close antispam actions` error line
  becomes part of the host's `shut down host` error. *Done*: host tests that `Drain` runs after the
  shards, concurrently, with the shutdown context, also when the shards missed the deadline, and that
  `Shutdown` returns by its deadline with a `Drainer` that has work left; `main`'s shutdown tests
  updated for the removed closer; ADR 0003 amendment; `architecture.md` host section; the §9
  checklist in `development.md`; CI green.
- **5b. `global-pause`**, after 4b: `Config.Global` from `restlimit`, the pause and the drop at
  `Drain` while paused (§4). *Done*: `actionq` tests with an injected clock and a fake
  `GlobalLimit`: workers take nothing while a reset is pending, resume in order when it passes, and
  at `Drain` with a reset pending drop the waiting items with reason `shutdown` (claims released,
  counted) while with none pending they run; health Degraded `paused`; an anti-spam test where a
  global reset past the deadline costs at most the running items and keeps the rest queued;
  `antispam.md`; CI green.

Order: 1, 2, 5a, 3, G9 and G9b, G9c, 4a, 4b, 5b.

`logpost` is not migrated (§5). Gated follow-ups, each with its own amendment first:

- **G2** move anti-spam's app-member fetch off the chain (and drop the seam test's allowance); G9 raises its priority (about 13 large app messages fill a chain shard while `GetMember`
  stalls).
- **G3** a pause on consecutive transient failures (5xx, network) and `MaxAge` expiry.
- **G4** a per-member cap (`MaxPerKey`) for anti-spam.
- **G5** a mod-log summary of actions abandoned at shutdown (pending decision 2).
- **G6** settings at run time only lessen an item; class read at run (pending decision 1).
- **G7** `cmd/handlercheck` in `make lint` (§2).
- **G8** skip a member's queued items made moot by their ban.
- **G9**, **G9b**, **G9c** moved up, after slice 3 (above).
- **G10** a database breaker for the action path, if slice 4a's measurement calls for it.
- **G11** `Track` and `NotSent` in `discorderr`, with a first adopter (the outbox's ambiguous-timeout
  retry). *Done* includes: an attempt counter of 0 for a call whose bucket reset is past its
  deadline (`NotSent`), 2 for a 429 then a successful retry, and 1 with `Timeout` for a 429 then a
  retry whose wait outlives the context (the documented limit).
- **G12** counting invalid responses (401, 403, 429) per queue, Degraded at 1 000 in 10 minutes.
- **G13** `discorderr` in `logpost`'s health (refused versus transient failures).
- **G14** a per-endpoint reset for route 429s without a bucket header, if the warn log shows them.
- **G15** a typed-nil `*rest.Error` in an error chain panics in `discorderr.Classify` (and did in
  `refused` and `classifySend` before it); handling it changes behaviour, so it waits for its own gate.
- **G16** interaction callbacks (and webhooks) not held by a reset recorded from
  `X-RateLimit-Global`: Discord's docs say they may be exempt from the bot's global limit, so
  holding them may be stricter than needed and costs late replies their interaction (§3a, §8). A
  Cloudflare block still holds them.
- **G17** a mod-log notice when the host drops protected events (G9): one post per Degraded period,
  sharing G5's mechanism. Decided yes; its own gated slice, which doesn't block G9.

## Consequences

- A module with slow side effects gets ordering, fairness, a class cap, a bound, health, drain and a
  bounded shutdown by building an `actionq.Queue` and implementing `Drainer`; reviews check its
  policy (keys, classes, `Drop`, what it records) instead of its concurrency.
- The rule ADR 0003 assumed is written, tested per module from slice 1, and later linted; `main`
  stops growing a closer per queue, and the shutdown budget is one table.
- `core` gains one capability (`Drainer`); the host gains a drain step. ADR 0003's §2 shutdown and
  `architecture.md`'s host section change in slice 4b.
- Three new shared packages: `discorderr` and `restlimit` (leaves) and `actionq`, each with a
  depguard rule; `db` gains `Bound`; every Discord call goes through `restlimit`'s `Wait`.
- `logpost` and the outbox keep their own machinery; three queue shapes remain (in-memory per key
  over a worker pool, in-memory per-channel senders, durable outbox), each for a reason in §5,
  sharing the classifier and the checklist.

### Risks

- **The memory estimate may be wrong, and its top is past `GOMEMLIMIT`.** Slice 4a measures the
  action queue; G9 and G9b bound the two largest rows and are moved up.
- **A line-for-line move inherits the queue's limits** (no byte bound, no per-key cap). Intended:
  the move stays reviewable and the guard tests stay meaningful; the limits are G4 and G9.
- **`restlimit` rests on an assumption about real global 429s' headers** that can't be tested
  safely against Discord. It records on more responses than disgo does (any global or no-`via` 429),
  so a wrong guess errs towards pausing, bounded by the 10-minute cap; the first real one's headers
  are logged to check it.
- **Per-module caps don't coordinate across modules**: a moderator's `/ban` during a raid competes
  with anti-spam's three bans in disgo's bucket. Accepted: the bucket's order is Discord's.
- **The static check may be noisy**; it comes after the seam tests, with an allow-list.

### Pending decisions for the operator

Both are pending with the operator. Until he answers, each stands as the recommended decision below,
and neither is implemented before his answer: they are G5 and G6, each gated.

1. **Shadow mode switched off while actions wait**: should actions detected under shadow mode act
   live? Today they do, and they bypass the ban cap.
   - **Pending; recommended decision: no.** They finish as shadow records; only messages after the switch
     act live. Staff who turn shadow off are judging the bot's future decisions, not approving a
     batch of past ones they haven't reviewed.
2. **Actions abandoned at shutdown**: besides the process log, should staff get one mod-log post
   listing the members whose actions were dropped (IDs as text, no pings, at most 100)?
   - **Pending; recommended decision: yes.** Otherwise a restart during a raid silently leaves raiders
     unbanned, and staff never learn which ones.

## Amendments

### G9 `shard-bytes`: a byte bound on the host's shard queues (Accepted 2026-12-13)

**Today.** Every owner (each module with subscriptions, and the chain) has `Shards` goroutines (8),
each reading a `chan task` of `MaxQueue / Shards` = 1250 slots; a full channel drops the incoming
event (`counters.drop`, `queue full, events dropped` once a minute, Degraded for a minute). A task
is a closure over the event pointer, so a `GuildMessageCreate` queued for `modlog` and the chain is
one object held by both. Nothing counts bytes. Measured on disgo v0.20.0 (decoded copies of each
shape, `HeapAlloc` delta after GC):

| Message shape | Heap per message |
|---|---|
| 80 characters, author, member with 3 roles | 1.0 KiB |
| 2000 ASCII characters | 3.0 KiB |
| 4000 emoji (Nitro limit, 4 bytes each) | 17 KiB |
| 10 attachments | 9.4 KiB |
| 100 mentions, short text | 22 KiB |
| a member's reply, 10 attachments and 90 mentions on both sides, the rest of the text emoji | **~94 KiB** |
| the same with 1024-character alt text on every attachment | **~175 KiB** |
| a member's reply to a bot message with 10 embeds | **~303 KiB** |

(Mentions take ~22 characters of the text each, so 90 mentions leave room for fewer emoji; the
shapes above count both from one text.) §7's ~8 KiB per event is a typical mix, not a bound: 10 000
slots of the 94 KiB shape are ~920 MiB, past `mem_limit`. Updates carry the full message too and
aren't shared with the chain. One brake exists: the gateway goroutine decodes only about **600
messages a second** of the 94 KiB shape (1.6 ms each), so large messages can't arrive faster than
that; 1 KiB messages arrive at thousands a second.

**Decision.** Each shard gets a byte budget beside its slot count, split from the owner's budget the
way the count is split today:

- `host.Config.MaxQueueBytes`, default **24 MiB** per owner, so **3 MiB per shard** at 8 shards;
  `core.Limits.QueueBytes` overrides it per module, as `Shards` does. `cmdsync` declares 4 MiB
  (**512 KiB per shard**; its guild events are ~1 KiB, since `GuildJoin`, `GuildReady` and
  `GuildLeave` carry `discord.CacheGuild`, without channels, roles or members). The chain uses the
  default.
- **Per shard, not per owner**, for the reason the count is: one hot key (a channel for `modlog`, an
  app's author for the chain) can fill only its own shard.
- **Charged at push, released when the task returns** (or is discarded), so the event a shard is
  running counts too and the old "in flight" row folds into the bound. A shared message event is
  charged to each owner that queues it: the sum over owners bounds the union.
- **Admission is add-then-check**: the push adds the size to the shard's `atomic.Int64` and, if
  that passes the limit, subtracts it again and drops. Correct with any number of pushers; it doesn't
  rely on disgo's single gateway goroutine. The round-robin path for zero keys tries each shard the
  same way.
- **Size estimate: a reflective walker** over the event, type information cached per
  `reflect.Type` (which fields hold strings, slices, maps, pointers or interfaces), adding the
  struct sizes, string lengths and slice capacities it reaches, interfaces (components, thread
  channels, interaction metadata) followed to their dynamic type. Measured by the reviewer: 1 µs for
  a 2000-character message, 35 µs for the 94 KiB shape, against 56 µs and 1.6 ms to decode them;
  0.93–1.15× the measured heap on nine shapes. It runs once per event in `enqueue`, not per
  subscriber, and only for an event of the bound server with at least one subscriber. Rejected:
  disgo's raw events (an extra copy of every payload; JSON size is not heap size) and a hand-written
  estimator (silently wrong when disgo adds a field). The walker also sizes G9c's items.
- **The estimate's error is part of the bound.** The Done test allows 0.9×, so an owner's real
  memory is at most 24 MiB ÷ 0.9 ≈ **26.7 MiB**; §7 uses that.
- **A reserve for small ordered events.** Each row of `supportedEvents` gets a class: **content**
  (`GuildMessageCreate`, `GuildMessageUpdate`) or **protected** (every other row: deletes, bulk
  deletes, member join, leave and update, audit entries, guild events). For an owner subscribed to
  both classes, a content event is admitted only while its shard holds fewer than ⌊¾ × slots⌋
  events (937 of 1250) and its bytes plus the event's stay within ¾ of its budget (2.25 MiB); a
  protected event may use every slot and byte. An owner with one class (the chain, `cmdsync`) uses
  all of it.
- **At the bound the incoming event is dropped**, never a queued one: a shard's queue is the key's
  ordered history, and evicting from its middle would reorder what the handler sees. An event larger
  than what is left is dropped like any other; every supported event's worst size fits the smallest
  shard budget (Done), so no event is too big for an empty shard. A content drop costs `modlog` a
  cache row (the message's later edit or delete is posted as uncached, as for a message older than
  the bot) or costs the chain one message anti-spam never sees. A protected drop costs a delete log,
  a member history row or a parked action's name, the losses worst for moderation, which is why big
  content events can never take the reserve.
- **Not blocking.** `OnEvent` stays a non-blocking send on the gateway loop.

**Drop accounting.**

- `counters` gains `droppedProtected`. `core.HostStats` gains `QueuedBytes` (the estimate) and
  `DroppedProtected`; `/status` shows them in the module's stats line when nonzero (`Queued MiB`,
  `Dropped protected`), and the dashboard API's `HostStats` gains `queuedBytes` and
  `droppedProtected`, shown beside Queued and Dropped.
- The warning keeps its text and rate (`queue full, events dropped`, first drop then once a minute)
  and gains `protected` (protected drops since the last warning) beside `dropped`.
- Health: Degraded for a minute after any drop, as today. After a protected drop the detail reads
  `queue full, dropping deletes and member events` for that minute instead of `queue full, dropping
  events`. Staff get a mod-log notice of protected drops from G17 (decided, its own slice).

**Hard cases.**

- **A raid at full speed.** Large messages arrive at most ~600 a second (the decode). `modlog`
  writes a row in 1–2 ms at a healthy database, 4000–8000 a second over 8 shards, so it keeps up; it
  backs up only when it is slower than arrivals, and then each shard holds at most 2.25 MiB of content
  (~24 messages of 94 KiB) and drops the rest, counted, Degraded, memory flat at ≤ 26.7 MiB. Typical
  1 KiB raid messages arrive faster but bind on the count first (937 slots, ~1 MiB a shard).
  Anti-spam's deletes of the raid arrive as protected events and use the reserve. The chain decides
  in at most ~0.4 ms per message (G9b's normaliser bound) and its shards stay near empty.
- **A gateway resume burst.** Discord replays what was missed, in order, as fast as disgo decodes
  it. After a 5-minute drop at peak (10 a second) that is ~3000 events: at 1 KiB, 3 MiB over all
  shards, admitted whole; during a raid of 94 KiB messages they take ~5 s to decode while the shards
  drain, and content past a shard's 2.25 MiB is dropped and counted while the replayed deletes, leaves
  and audit entries are kept. A new session brings one ~1 KiB `GuildReady` to `cmdsync`.
- **A database outage.** Each `modlog` handler returns at `db.Bound`'s 2 s, so 8 shards drain 4
  events a second. At the design load (1.2 a second on average, peaks of 10) the backlog grows by up
  to 6 a second and the count binds first (content stops at 937 slots per shard, 7496 in all, after
  ~21 minutes at peak, ~7.5 MiB at 1 KiB); in a raid the bytes bind within seconds. Memory stays
  ≤ 26.7 MiB for `modlog`; the chain, a separate owner with no database work, is untouched and
  anti-spam keeps acting. Protected events drop only once a shard's reserve is full too, and then
  their loss is mostly moot: the handler would have failed against the database anyway.
- **Shutdown with full queues.** Unchanged: intake stops, the shards run what they hold within the
  host's 10 s; at a healthy database a full `modlog` shard (1250 events at 1–2 ms) drains in
  1.3–2.5 s, at a hung one the rest is discarded at the deadline, counted and logged per owner.
  Discarding releases the bytes. Memory only falls once intake has stopped.
- **One hot channel against many.** `modlog` keys messages by channel, so a channel taking a whole
  raid fills one shard: that shard drops content past 2.25 MiB or 937 slots, and so do the other
  channels that hash to it (one in eight), while the other seven admit everything. Spread over many
  channels, the whole 24 MiB is usable. The chain keys by author, so a hot channel of many authors
  spreads. **G2 gets cheaper to exploit**: a user-installed app (one author ID, one chain shard)
  whose owners aren't cached holds its shard in `GetMember`, and about 10 messages of 303 KiB now
  fill that shard's 3 MiB, so later messages from every author on that shard drop unchecked, not
  only the app's. Other shards are unaffected; G2's
  priority rises (§10).

**Memory rows for §7** (replacing the four host rows):

| Structure | Bound | Worst case (estimate) |
|---|---|---|
| Host: `modlog`'s shard queues, running events included | 10 000 events and 24 MiB estimated (3 MiB per shard, ¼ kept for protected events) | ≤ 26.7 MiB (estimate at 0.9×) |
| Host: the chain's shard queues, running events included | 10 000 events and 24 MiB estimated | ≤ 26.7 MiB beyond `modlog`'s (shares its creates) |
| Host: `cmdsync`'s shard queues | 10 000 events and 4 MiB (512 KiB per shard) | ≤ 4.5 MiB |
| Host: interactions in flight | one goroutine each, under their command's timeout | < 5 MiB |

The total with G9b's rows is under G9b.

**What it changes, per module.**

- `host`: the byte budget, the reserve, the walker and the class column, the release after the
  task, the new counters, warning attribute and Degraded detail. The count bound is unchanged.
- `core`: `Limits.QueueBytes`; `HostStats.QueuedBytes` and `DroppedProtected`.
- `modlog`: no code change. Under byte pressure it now loses creates and edits before deletes,
  member events and audit entries; today it loses whatever arrives when a shard is full.
- `cmdsync`: declares `Limits{QueueBytes: 4 << 20}`.
- `antispam`: no code change; its chain messages can now also be dropped at the byte bound.
- `status`, `dashboard` (API, generated types, the module row): the two new stats.

**Done.**

- An estimator test over a corpus (each shape of the table above, a forward with a snapshot, a bot
  message with Components V2 at 4000 characters, a poll, and the worst instance of each event type
  of `supportedEvents`): the estimate lies between 0.9× and 1.5× the measured heap per event
  (decoded copies, `HeapAlloc` after GC); a benchmark keeps the 94 KiB shape under 100 µs.
- Each owner's subscribed events, at their worst corpus size, fit that owner's limit for their
  class: `cmdsync`'s guild events its 512 KiB per shard; the chain's creates its 3 MiB; `modlog`'s
  creates and updates its 2.25 MiB content limit, the real constraint (a worst message event is
  about 450 KiB in the corpus).
- Host tests on an injected clock with a handler that blocks: content stops at 937 slots and 2.25 MiB,
  protected events fill to 1250 and 3 MiB, a one-class owner uses everything, an event larger than
  what is left is dropped, bytes are released after the task and on discard (`QueuedBytes` back to
  0), the zero-key round-robin path admits by bytes and drops when every shard is full, no size is
  computed for another guild's event or an unsubscribed type, the warning's `protected` count, the
  Degraded detail, the new stats in `/status` and the API.
- Scale tests (`make test-scale`, in a synctest bubble with handlers that sleep their simulated
  duration): **raid**, 36 000 creates of the 94 KiB shape (600 a second for a minute) and 180 000 of
  1 KiB (3000 a second) plus 20 000 deletes into a `modlog`-shaped owner whose handler takes 10 ms:
  heap growth ≤ 30 MiB, no protected drop, content drops counted, at most one warning a minute; the
  chain owner beside it admits every create; **resume**, 3000 typical events in one burst with no
  handler progress: none dropped, then 3000 of the 94 KiB shape: content dropped past 2.25 MiB a
  shard, protected none; **outage**, a handler that blocks 2 s, 10 events a second for an hour of
  bubble time: memory flat, the chain unaffected; **shutdown**, full queues and a hung handler:
  `Shutdown` returns by its deadline with every discard counted and `QueuedBytes` 0; **hot key**,
  20 000 events on one channel and 20 000 over 500 others: drops only on the hot channel's shard.
- `architecture.md` memory table and host section, ADR 0003 amendment (§2: the queue bound is a
  count and bytes, with the reserve), `logging.md` (the `protected` attribute), `status.md`;
  CI green.

### G9b `detector-bound`: bounds on the duplicate `Detector` and `recent` (Accepted 2026-12-13)

**Today.** The `Detector` keeps every checked post of the last `duplicate_window` per user
(`map[user][]Post`), each with its keys as strings: `"text:"` plus the whole normalised content,
plus one key per attachment. Old posts go only when their user posts again or by the sweep once per
window. `recent` keeps a claim per user and per run, each run holding its key string, until 10
minutes after the outcome, swept every 10 minutes. Neither has a count bound, and `duplicate_window`
has no maximum. Measured (heap per post, one user each, after GC):

| Content | Bytes | Text key | Heap per post |
|---|---|---|---|
| 80 characters | 80 | 84 B | 274 B |
| 4000 emoji | 16 000 | 16 KiB | 16.2 KiB |
| 2000 × U+FDFA (a member's limit) | 6000 | 66 KiB (NFKC expands it 18 times) | 72 KiB |
| 4000 × U+FDFA (Nitro) | 12 000 | 132 KiB | 136 KiB |

A settled run with an 84-byte key costs 340 B in `recent`. So a raid of 3000 members posting
U+FDFA text five times within the default 30 s window holds 15 000 × 72 KiB ≈ **1 GiB** in the
detector, and if each triggers, 3000 run keys of 66 KiB (~190 MiB) stay in `recent` for 10
minutes. §7's 40 MiB assumed 4 KiB of keys. The same text also costs the chain **5.6 ms of CPU and
1 MiB of garbage per message** to normalise (4000 × U+FDFA; 0.2 ms for 4000 emoji, under 1 µs for
80 characters): 3000 such messages a second is 17 CPU-seconds a second, so the chain falls behind,
its shards fill and drop (G9), and the raid goes unchecked.

**Decision.** Exact detection kept, keys hashed, the text bounded, one count bound each, and one
removal path each:

1. **Keys are stored as 64-bit hashes.** `Observe` still takes `Post.Keys []string` and still
   returns the triggering key's string in `Verdict.Key` (it always comes from the post being
   observed); internally it stores `maphash.String(seed, key)`. Each `Detector` and the `recent`
   make their own seed (`maphash.MakeSeed` in the constructor: the code standard allows no
   package-level state), so attackers can't precompute collisions. `recent` hashes run keys and the
   post's keys with its own seed, once per post, so a detector rebuilt after a settings change still
   finds late copies. The run `recent` stores holds the hash; what `observe` returns carries the key
   string from the current post, which the logs print.
2. **The text key covers at most 1024 runes of normalised text.** `Normalize` runs over
   `norm.NFKC`'s iterator and stops before its output would pass 1024 runes. A text cut that way
   gets the key `"text:" + prefix + ":" + hex(fnv1a64(raw tail))`, the tail being the original
   content from the start of the normalisation segment being cut, and the prefix the output of the
   whole segments before it (so the cut segment is in the tail only, not lost and not split). The
   tail hash is unseeded FNV-1a, so the key is the same on every call; a crafted collision only
   merges one member's own texts. A cut text counts as long enough for `duplicate_min_text_length`. Texts
   whose normalised form is at most 1024 runes (trailing ignorables included) get exactly today's
   key. The cut bounds output, not work: inputs that produce little output (U+3000, Hangul jamo,
   ZWJ, tag characters, long combining runs) are read to the end, so the worst cost per message is
   about that of `norm.NFKC.String` over 12 000 bytes of U+3000 (0.4–0.6 ms measured on the
   development host), with allocations under **16 KiB** (the Done's limit).
3. **The detector holds at most 100 000 posts** (`dupMaxPosts`). Posts enter a ring of
   `(user, seq)` in arrival order; the bound counts its slots, stale ones (below) included, so the
   ring is bounded as well and the detector can be full with fewer posts tracked. **The ring's head is the only removal path**: each `Observe`
   pops head slots whose post has left the window (expiry) and, at the bound, the oldest post
   whoever posted it (eviction); a pop that empties a user's list deletes their map entry. A
   trigger deletes the user's list; slots whose post is gone (seq
   not found in the user's list) are skipped when they reach the head. Both sweeps go. A post that
   arrived out of order and is older than the window stays until its slot reaches the head, and is
   ignored meanwhile: `copiesOf`, which today checks keys only (the window was applied by `prune`,
   which this design removes), gains the cutoff check, for both the channel count and the delete
   list.
4. **`recent` holds at most 16 384 settled claims** (honeypot claims and runs). Settled claims enter
   a FIFO of `(user, token)` in settle order, which is `until` order (`recentFor` is fixed). **The
   FIFO's head is the only removal path for settled claims**: expiry once `until` has passed, and at
   the bound the claim that settled earliest is forgotten. An entry whose token no longer matches
   (released, re-claimed or re-settled) is skipped. **Pending claims are never forgotten** and need
   no bound of their own: a claim is pending only while its action is queued or running, so there
   are about 1013 at most (the action queue's 1000 waiting and 4 running, plus claims taken on
   the chain's shards whose enqueue hasn't happened yet); a dropped action releases its claim. A user entry is
   deleted when it holds no claim. The 10-minute sweep goes.

**Why exact and not a sketch.** A count-min or similar sketch can't give what a trigger needs: the
distinct channels and the message IDs to delete, per user. Its false positives would be timeouts of
members who did nothing, the worst failure for moderation. Hashing keeps detection exact apart from
a 64-bit collision between two of one user's keys in the window: with `k` keys live for that user,
a new key collides with probability about `k / 2⁶⁴`. At the bound with every key one user's
(`k` = 1.1 million, 11 per post) that is 6 × 10⁻¹⁴ per observation, ~10⁻⁸ over a day of 100 000
messages; with a typical `k` of 3, ~10⁻¹⁴ a day. A collision still triggers only if the two keys
together reach `duplicate_channels` channels. Hashing adds no false negatives.

**False negatives from the bound.** Eviction shortens the effective window to
`E = 100 000 / (posts per second)`, whatever their attachments:

| Load | Posts a second | `E` |
|---|---|---|
| Design load: 100 000 messages a day | 1.2 | ~24 hours |
| Raid: 3000 members, one message a second each | 3000 | ~33 s (≥ the 30 s default) |
| Above ~3300 posts a second | > 3300 | < 30 s |

**The residual, plainly**: above about 3300 posts a second the effective window falls below the 30 s
default, and a run whose copies span longer than `E` is missed until its next copies. That state is
surfaced as Degraded (below). The newest posts are always admitted, so a raid is detected while the
detector is full: its own copies are the youngest posts, and a scripted raid posts them within a
second or two. The honeypot doesn't use the detector. `duplicate_window` needs no maximum: a long
window only means the bound, not the window, decides under load.

**At the bound and accounting.**

- Detector: a post evicted while still inside the configured window is counted (`Detector
  evictions`), warned at most once a minute (`duplicate detector full, oldest posts forgotten`,
  `evicted`, `window`: the age of the oldest post kept), and makes health Degraded for a minute
  (`detector full: window cut to <d>`). Expiry counts nothing.
- `recent`: a settled claim forgotten before its 10 minutes is counted (`Claims forgotten`),
  warned once a minute (`burst claims forgotten early`, `forgotten`), Degraded for a minute. Its
  consequence: a late copy from that member starts a new run (a second timeout, case and alert for
  the same spam), noise rather than a miss. A forgotten honeypot claim matters only for a softban,
  whose member could post again anyway.
- Anti-spam's health gains `Tracked posts` and, when nonzero, `Detector evictions` and `Claims
  forgotten`.

**Hard cases.**

- **A raid at full speed.** 5000 members each post the same text in 3 channels within 5 s: 15 000
  posts, under the bound; every member triggers on their third copy, which deletes their list. Each
  run takes a claim; with the action queue full the drop releases it (pending stays ≤ ~1013). Each
  key is 8 bytes stored and each message costs about 0.4–0.6 ms at worst to normalise, so the chain's 8 shards check
  ~20 000 messages a second on 8 cores, 10 000 on 4, above the gateway's decode rate for any but the
  smallest messages.
- **A gateway resume burst.** Up to a few thousand replayed creates at once, in order, with their
  original timestamps: under the bound; the window is judged by message time as today, eviction by
  arrival. In order holds per shard only: head expiry is driven by whichever user's post arrives, so
  a replay spread over the chain's shards can expire a lagging user's copy early, as the old sweep
  could.
- **A database outage.** The detector and `recent` do no database work. Actions take longer
  (bookkeeping, §8), so claims stay pending longer, still ≤ ~1013.
- **Shutdown with full structures.** Nothing to drain: both are memory only and lost at exit, as
  today. `Drain` drops waiting actions, releasing their claims.
- **One hot channel against many.** The detector is keyed by user, not channel: a hot channel of
  many posters is the raid case; one member's repeats in one channel never trigger and cost one post
  each (at Discord's per-channel rate, about 30 per 30 s window).
- **A sustained flood of settles.** Reaching 16 384 settled claims takes 27 actions settling a
  second for 10 minutes; the ban bucket runs about 1 a second and timeouts and deletes a few times
  that, so a real raid holds a few thousand.

**`duplicate_min_text_length` above 1024.** No cap: a cut text (more than 1024 normalised runes)
always counts as long enough, so with a minimum above 1024, texts between 1024 runes and the minimum
now count where today they don't. The setting's help text says so.

**Memory rows for §7** (replacing the anti-spam `recent` and `Detector` row):

| Structure | Bound | Worst case (estimate) |
|---|---|---|
| Anti-spam: the duplicate `Detector` | 100 000 posts, keys as 8-byte hashes | ~22 MiB (per post with 11 keys: ring slot 16 B, post 56 B, keys 96 B, user entry ~72 B); ~1 MiB normally |
| Anti-spam: `recent` | 16 384 settled claims, plus pending ≤ ~1013 (the action queue's bound) | ~6 MiB (~380 B per claim, its own user, reason string included); ~2 MiB in a real raid |

**The total with G9 and G9b**: the rows they don't touch sum to 225–275 MiB (the action queue 16,
anti-spam in flight 1, `logpost` 80, `modlog`'s lists 1, `extrepos` 52, `github` 16, disgo caches
50–100, `people` 9); G9's host rows add ~63 MiB and G9b's ~28 MiB: **~316–366 MiB**, under
`GOMEMLIMIT` (400 MiB) by 34–84 MiB. That keeps the action queue at its 16 MiB row, which is not yet
a bound: at the measured worst items (175–300 KiB) its 1000 items are 170–300 MiB. G9c closes it,
gated, right after G9 and G9b (§10). G9c's gate states its own total and keeps the top end
under about 375 MiB; if it can't, trimming `logpost`'s 80 MiB or raising `GOMEMLIMIT` is a
separate decision.

**What it changes, per module.**

- `antispam` (`decide.go`): `Detector` stores hashes, holds the ring, the bound and the head-only
  removal (no sweep), counts evictions; `MessageKeys`/`Normalize` stop at 1024 output runes and key
  longer texts by prefix and a hash of the raw tail. Visible: past the first 1024 normalised
  characters, copies match only if byte-identical (trivial variations count only in the prefix), and
  such a text always passes the minimum length.
- `antispam` (`recent.go`): run keys as hashes, the settled-claim FIFO with head-only expiry and
  the bound (no sweep), eager entry removal.
- `antispam` (`antispam.go`): the health fields and the two warnings. The chain step's verdicts,
  the actions, the cases, the alerts and their texts are unchanged.
- `antispam` settings: the help text of `duplicate_min_text_length` (above).

**Done.**

- Every `TestDetector*` (`TestDetectorSweepsIdleUsers` adapted to head expiry, the only change),
  `TestRecent*`, `TestNormalize`, `TestMessageKeys`, `TestDuplicates`, `TestDuplicateKeys`,
  `TestDuplicateRepeatsAndReset` and `TestLateCopies` passes.
- A collision test with a stub hash that maps two keys to one value: the merge happens only past
  `duplicate_channels` channels (the stub proves the seam, not the odds).
- A late copy is recognised after the detector is rebuilt by a settings change (`recent` hashes with its own seed).
- Text bound: a benchmark over an adversarial corpus (4000 × U+FDFA, U+3000, Hangul jamo, ZWJ, tag
  characters, long combining runs, at the member and Nitro lengths) keeps each message within 3×
  the cost of `norm.NFKC.String` over 12 000 bytes of U+3000 (measured interleaved in the same
  process; 2 ms absolute) and 16 KiB allocated; two copies of a cut text match, copies differing only after the cut don't,
  copies differing only in the prefix's case or invisible characters do; texts of exactly 1024
  normalised runes, and of 1024 followed by trailing ignorables, get today's key; every text under
  1024 runes gets today's key.
- Detector bound: 1 000 000 posts from distinct users never hold more than 100 000 posts, heap
  growth ≤ 25 MiB; with the detector full of bystanders and 10 000 bystander posts a second, 3000
  raiders posting the same text in 3 channels within 2 s all trigger; a run whose copies span more
  than `E` is missed, its eviction counted, the warning logged once, health Degraded; expiry from
  the head frees posts with no sweep, and a pop that empties a user's list deletes their entry; a
  stale slot (cleared by a trigger) is skipped; an expired post behind an unexpired head (it arrived
  out of order) neither counts towards a run nor is deleted with one.
- `recent` bound: 100 000 settles hold at most 16 384 settled claims, the earliest-settled
  forgotten first; 1000 pending claims taken before the flood are all still held after it; a late
  copy of a forgotten run starts a new run; a stale FIFO entry for a honeypot claim released and
  re-claimed is skipped and doesn't forget the new claim.
- Scale (`make test-scale`): the detector filled to its bound with 11-key posts of U+FDFA text and
  then with one-key posts by distinct users, heap measured against the ~22 MiB row; `recent` filled
  to its bound, against ~6 MiB.
- `antispam.md`: the text key's definition (its only home, the *Cross-channel duplicates* list) with
  a one-line note on the 1024-rune cut, and the memory bounds; `architecture.md` memory table;
  CI green.
