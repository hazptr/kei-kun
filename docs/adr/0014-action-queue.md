# 0014. A shared action queue, and event handlers never wait on Discord

- Status: Accepted (2026-12-13)
- Date: 2026-12-13
- Deciders: the maintainer

## Context

kei-kun is sized for a server of about 50 000 members: a design load of 100 000 messages a day,
raids of hundreds of joins or messages a minute, and ban waves. It runs in 512 MiB (`GOMEMLIMIT`
400 MiB; raised to 1536 MiB and 1200 MiB by operator decision 3 below) with Postgres on a mini PC,
and compose gives it a 25 s `stop_grace_period`.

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

Some changed with v0.21.0: see [the amendment](#disgo-v0210-2026-12-23).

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
- **No exception** since G2. Until then anti-spam's `sender` fetched the installing member of a
  user-installed app's message when the member cache lacked them (`GetMember` on the chain), allowed
  by name in the seam test (§2); G2 moved the fetch into the action.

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
  No module has an allowance since G2 (anti-spam's, `discordtest.Allow(discordtest.MethodGetMember,
  "app owner not cached, ADR 0014 G2")`, was removed with the fetch); `Allow` stays for a future
  exception, which needs its own gate.
- **Each module's seam test covers every event type it subscribes to, and the cache-miss variants**
  that reach different code (§10 lists them per module).
- **forbidigo bans `time.Sleep`** outside tests. It is a tripwire, not enforcement: nothing uses it
  today, and every other way to block (a channel, a lock, a REST call) is invisible to it.
- **The static check** (G7, built): a `go/analysis` pass, `internal/handlercheck`, run by
  `cmd/handlercheck` as a `go vet` tool in `make lint` (so in CI's lint job). depguard can't do
  this: it sees imports per file, not what a handler reaches.
  - **Roots**, outside test files: the handler and key function passed to `core.On`; every
    `OnMessage` of a type implementing `core.Trigger`; every `EventsDropped` of a
    `core.DropObserver` (it may only hand work off, `core`'s contract); every function value
    assigned to `actionq.Item`'s `Drop`, which `Enqueue` runs on the handler's goroutine when it
    drops the item. `Config.Report` is not a root: it runs from the queue's timer or `Drain`.
    Interactions (components, modals, autocomplete) are outside the rule (§1) and not roots. A
    root given as anything but a function literal, a declared function or a concrete method
    value (a variable, a call's result, a field, an interface method, a helper's parameter) is
    reported as unchecked, and so is any use of `core.On` other than a direct call.
  - **Followed**, within the module and across its packages through facts: static calls of
    declared functions and concrete methods (method expressions and generic instantiations
    included), `defer` and `go` calls, literals called in place, function values passed to another
    call (which may call them), and calls through a variable, local or package-level, of every
    literal, function, method value and other variable assigned to it in the package. A function
    value passed to a queue's `Enqueue` (`actionq.Queue.Enqueue`, `logpost.Poster`'s `Enqueue` and
    `EnqueueEdit`, one list in `cmd/handlercheck`) is queued work, not a call, and a handler passed
    to `core.On` is registered, not called.
  - **Flagged**: a method whose last parameter is `...rest.RequestOpt` (every disgo REST method
    and every consumer-side interface over one); an `http.Client` method, `(*http.Transport).RoundTrip`
    and any interface method shaped like `Do(*http.Request) (*http.Response, error)`, which
    `http.RoundTripper.RoundTrip` also is; `net/http`'s `Get`, `Head`, `Post`, `PostForm`;
    `net.Dial…` and `net.Dialer`'s `Dial…`; `exec.Cmd`'s `Run`, `Output`, `CombinedOutput`, `Wait`;
    `sync.WaitGroup.Wait`, `sync.Cond.Wait`; `time.Sleep`; `actionq.Queue.Drain`; a channel
    receive (`<-ctx.Done()`, `time.After`, a timer's `C` included) or send outside a select with
    a default, a range over a channel, a select without a default.
  - **Not checked** (review covers them): calls through an interface, a struct field or a
    function's result; closures returned or stored in a struct (a queued `Run`, `logpost`'s
    callbacks); a lock held across I/O behind an interface; statements on a context not from
    `db.Bound` (review only).
  - **Allow-list**: `handlerAllow` in `cmd/handlercheck`, empty since G2, names the exceptions the
    seam test allows, each by the function making the call. The binary runs a list of passes;
    G20's `typednil` is the second.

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
	Other                       // anything else, a *rest.Error without a response (a nil *rest.Error
	                            // included, G15) or an unreadable 2xx body included: may have taken effect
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

A shared package (depguard `actionq-imports`, strict: the standard library, `snowflake`, `core`,
and `duration`, a leaf, for the health text; `dropnote` since G5b and `discorderr` since G3b,
which classifies the calls a route's pause counts). It is anti-spam's `queue.go` moved, its constants turned into `Config` fields with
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
	MaxBytes     int64         // G9c: estimated bytes of waiting and running items, above 0; anti-spam: 512 MiB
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
	// Size is the module's estimate of the bytes the item holds (G9c), charged at Enqueue and
	// released when it finishes or is dropped while waiting; 0 costs only a slot.
	Size int64
	// Low marks a low-priority item: admitted only within ½ of MaxItems and of MaxBytes (G9c).
	Low bool
}

// GlobalLimit is the consumer side of restlimit.Limiter.
type GlobalLimit interface{ Until() time.Time }

func New(cfg Config, now func() time.Time, log *slog.Logger) *Queue
func (q *Queue) Enqueue(ctx context.Context, it Item)       // never blocks
func (q *Queue) Charge(ctx context.Context, n int64, low bool) bool // G9c: bytes an item gains while waiting
func (q *Queue) Release(n int64)                                    // G9c: gives charged bytes back
func (q *Queue) Job() core.Job                              // starts the workers, named "actions"
func (q *Queue) Close(ctx context.Context) error            // Drain from slice 4b
func (q *Queue) Bookkeeping(ctx context.Context) (context.Context, context.CancelFunc)
func (q *Queue) Health(ctx context.Context) (core.State, string, []core.Field)
func (q *Queue) Settled() <-chan struct{}                   // tests
func (q *Queue) Stats() Stats                               // tests: bytes, drops and their reasons
```

What it does (as anti-spam's queue does today):

- **Per-key FIFO.** Items with the same key run in enqueue order, one at a time.
- **Workers and fairness.** `Workers` goroutines take from a list of ready keys (an item waiting,
  none running), oldest first; a key that ran goes to the back. This is ADR 0003's B3a, right here
  because side effects are the slow calls that made hash sharding acceptable only for handlers.
- **Class caps.** A ready key whose head item's class is at its cap is skipped, not reordered, and
  stays ready; the oldest such key runs first when a slot frees. Caps are below `Workers`, so a
  worker always serves other classes.
- **Bound with drop-and-count.** An item is refused when the queue is closed (reason `shutdown`),
  `MaxItems` wait (`queue full`), its `Size` would take the queued bytes past `MaxBytes`
  (`queue bytes full`), or it is `Low` and the queue holds ½ of `MaxItems` or its bytes would pass ½
  of `MaxBytes` (`low-priority share full`); a refused `Charge` counts one unit the same way. The
  incoming item is dropped, never a queued one. Its `Drop` runs on the caller's goroutine, the units
  are counted (those of items not `Low` also as **protected**), a warning (`actions dropped`,
  `dropped`, `protected`, `reason`, `protected_reason`) is logged at most once a minute, drops not yet warned about are
  logged by the next `Health` or at `Close`, and health is Degraded for a minute. The byte parts
  (`MaxBytes`, `Size`, `Low`, `Charge`, `Release`) are G9c's, in anti-spam's queue before this move.
- **Each run** gets `Timeout` from when a worker takes it, runs under `recover`, and an error is
  logged once (`action failed`, `action`, `key`, `err`) and counted; a panic likewise
  (`action panicked`).
- **Health**: `Queued actions`, `Queued size` (KiB under 1 MiB, else MiB, as G9's), `Oldest queued
  action`, `Dropped actions`, `Dropped protected actions` (when nonzero), `Failed actions`; Degraded
  for a minute after a drop (`dropping actions: <reason>`, or after a protected drop `dropping
  protected actions: <reason>` with the last protected drop's reason) or at the backlog thresholds, which include ½ of `MaxBytes` (`action backlog: <n> queued,
  <size>, oldest <d>`, the size in `Queued size`'s format).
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
  As built: a reset recorded after `Drain` began drops what still waits the same way, once a worker
  comes back for it; `Drain`'s error is then `global rate limit; <n> actions dropped`; `paused`
  comes before the drop and backlog texts in `Health`; `main` hands the limiter to `buildHost`, which
  passes it to anti-spam's `New` and to github's reply queue (`github.Discord.Global`, into
  `replyConfig`); a reply held past `replyMaxAge` by the pause is skipped when it resumes.
- **`Drainer` (slice 4b)**: `Close` becomes `Drain`, called by the host (§6).
- **Expiry and per-route pauses (G3 amendment).** `Config.MaxAge` (G3a) expires an item waiting
  that long rather than run it. `Config.Pause`, `Item.Routes` and `Observe` (G3b): each Discord
  call an item makes is observed under a route the module names; a route whose calls fail
  transiently 5 times in a row is paused, its items held in place with their claims and bytes
  until one item probes it and gets an answer (5, 10, 20, 40, then 60 s between probes), with the
  `Paused routes` field, a Degraded text and three log lines; `Drain` drops the items of an open
  route. `github`'s `send` is the first route; anti-spam's come in G3c.

What it deliberately does not do:

- **No retries, no delays, no persistence.** Anti-spam and `logpost` never retry (a failed action
  releases its claim, so the member's next offence acts again); the outbox retries durably over
  minutes, which memory can't. An item that wants another try enqueues a new one.
- **No merging.** Anti-spam keeps its open delete batch per member and the batch's `Run` takes it.
  A merge hook comes only when a second module needs one.
- **No per-key cap.** Anti-spam's items are bounded per member by claims and
  batches; expiry (`MaxAge`) came with G3a. The byte bound (`MaxBytes`, `Item.Size`, `Item.Low`, `Charge`/`Release`) is G9c's,
  which lands in anti-spam's queue before slice 4a and moves with it (G9c amendment);
  `MaxPerKey` and `MaxAge` are gated follow-ups (G3, G4).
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
  host already reports by name. A `Drainer` that ignores its deadline is given up on 500 ms past it
  and named in the error (`drain <name>: still running`), so `logpost`, REST and the pool still
  close (amended in the slice 4b review, 2026-12-13).
- `logpost` is not a `Drainer`: `main` closes it after the host, as today, because every `Drainer`
  posts to it.
- `main` loses `actionsCloser` and its `close antispam actions` log line; the host's shutdown error
  carries a `Drain` failure instead.

**Budgets**, inside compose's 25 s:

| Step | Budget |
|---|---|
| Gateway close | 5 s |
| Host: shards, interactions and jobs, then queues (`Drain`, cut by `deadline − min(5 s, remaining/2)`) | 10 s (10.5 s with a stuck `Drainer`) |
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

The rows and totals after G9, G9b and G9c are in the G9c amendment: **~868–918 MiB** at every bound
full, under the raised `GOMEMLIMIT` of 1200 MiB (operator decision 3) by 282–332 MiB.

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
  decision 2 address.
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
- A pause on consecutive transient failures, which spares the doomed calls and the failed
  alerts, is the G3 amendment: once a queue observes its calls under routes (`github`'s `send`
  since G3b, anti-spam's from G3c), each route stops after 5 transient failures in a row (at most
  8 items lost at the onset per route, with up to 3 already running), and its queued items wait
  with their claims instead of failing, so no failed alerts pile up; a probe every 5 s at first,
  then every minute, lets the backlog run in order within a minute of Discord's return. Held
  items take the queue's slots and bytes, so a long outage during a raid drops new items at the
  bound (G3, *G9c's bounds*).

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
- Staff also get a mod-log post listing the members left unhandled (decision 2, G5): enqueued by
  `Drain` before it returns and sent first by `logpost.Close` (the G5 and G17 amendment).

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
  *Errors*. Bans still happen, but each statement waits out its bookkeeping context: a honeypot
  action's case (`createCase`) and hit row each get their own 5 s, so it holds its worker 10 s
  (a duplicate run's case 5 s), measured by slice 4a's `TestHungDatabase`. The ban bucket then
  stops being the bottleneck: 3 ban workers at one ban per ~10 s clear a 300-member raid in about
  **17 minutes in total**, against the 5-minute baseline (~12 minutes more), Degraded on backlog
  age throughout. Once the ladder lands, its strike count needs its own short
  bound (its slice's concern; ADR 0008 §10 already takes step 1 on a failed count).
- A fast-fail breaker (skip the database for a while after a timeout) would restore raid speed; it
  is a `db` decision with users beyond the queue, so it is G10, designed only if the measured
  17 minutes (against 5) matter; G19 halves the hold first.

**A settings change mid-backlog.** An item reads its module's settings when it runs:

- **Changes that make an item do less apply** to queued items: shadow mode switched on stops queued
  bans, timeouts and deletes (recorded as shadow, the alert says so); an action set to `none`, a
  channel no longer the honeypot, a member now exempt or staff, a log channel unset. An item left
  with nothing to do releases its claim.
- **Changes that make an item do more** don't apply (decision 1, G6): today, shadow mode switched *off* turns
  actions queued under shadow into live bans, and their class was fixed as non-ban when queued, so
  they also bypass the ban cap.
- Bounds and caps are constants; changing them needs a restart.

**Memory at the bounds.** Every queue is full at once.

- New work is dropped at each bound and counted where it is dropped; nothing blocks the gateway loop,
  which only does non-blocking sends.
- §7's estimate tops out above `GOMEMLIMIT`; near it the garbage collector works harder, and past
  `mem_limit` (512 MiB; 1536 MiB from operator decision 3) the container is killed and restarts, losing queued actions as a shutdown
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
    with the owner cached and not cached (the allowed `GetMember` until G2; since G2 no call, the
    action fetching the owner after the window), a member whose roles aren't cached, a thread whose
    parent isn't cached;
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
- **G9c `action-bytes`**, gate first, right after G9 and G9b (its implementation needs G9's walker
  on `main`): a byte bound of 512 MiB estimated on anti-spam's action queue, running items included,
  with ½ of slots and bytes (500, 256 MiB) for low-priority items (delete batches); the walker moved
  into a leaf package `memsize`. The memory raise (`mem_limit` 1536 MiB, `GOMEMLIMIT` 1200 MiB,
  operator decision 3) ships first, on its own; G9c's bound never ships without it. Carried into `actionq` as `Config.MaxBytes`, `Item.Size`, `Item.Low` and
  `Charge`/`Release` by slice 4a's move, unchanged. Design in the G9c amendment. No new module or
  queue with a memory row lands before G9, G9b and G9c (§7).
- **4a. `actionq`**: anti-spam's `queue.go` moved line for line into `internal/actionq`, its
  constants into `Config` with anti-spam's values, anti-spam calling it; `refused` already in
  `discorderr`. The goal is that the next module with slow side effects uses it instead of writing
  its own; no behaviour change. **Visible changes**, the complete list: the failure and panic logs'
  attribute `user` becomes `key`; nothing else. The drop warning (`actions dropped`), its reasons
  (`queue full`, G9c's `queue bytes full` and `low-priority share full`, and `shutdown` for an
  enqueue after close as well as for abandoned items), the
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
  `ShutdownDrains`, `CloseWithoutJob`, `ShutdownAbandons`, `CloseBudget`, `RoundRobin`, and G9c's
  byte tests) move to `actionq` with only the renames and the `key` attribute changed; a hung-database test (a pool that
  never answers) bounding each action's database wait by the bookkeeping context; the
  `make test-scale` heap test of §8; the ban bucket's headers recorded in a live test on the test
  server (**pending**: `TestLiveBanBucketHeaders` is written and skips without its variables; the
  lead runs it on the test server); `antispam.md` points to `actionq`, `architecture.md` row, ADR 0008 amendment; the rule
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
- **G5a `drop-notes`**, gate first, after 5b, behaviour-neutral: `internal/dropnote` (a period of
  drops closed after a quiet minute or 10 minutes, reports at least 10 minutes apart, an optional
  hold, deduplicated subjects with `Forget`, 100 listed of up to 10 000 held) and `logpost`'s
  `Post.First` lane (4 per channel, `first lane full`, an allow-list test), with the ADR 0003 §3
  amendment. Nothing uses either yet.
- **G5b `unhandled-members`**, after G5a: `actionq.Item.Subject`, `Config.Report` and `DropReport`
  (subjects forgotten on admission, no report while a global reset is pending, both periods closed
  at the end of `Drain`); anti-spam's subjects, warn line and mod-log post, for its protected items
  dropped at shutdown (G5) and at `queue full` and `queue bytes full` (G17's queue half).
- **G17 `drop-notices`**, after G5a: `core.DropObserver`, a `dropnote` period per observing owner in
  the host, closed at shutdown before `Drain` with the owner's discard count, and `modlog`'s post of
  the protected events missed per type and span.

Design and *Done* of all three in the G5 and G17 amendment.

- **G2 `app-member`**, gate first, after 5b: anti-spam's chain step stops fetching the member behind
  a user-installed app's message; it claims and feeds the detector under the owner's ID at arrival
  as today and queues the action keyed by owner, and the action fetches the member when it runs
  (cache first, `GetMember` within 5 s), applying the run-time staff and exemption check it already
  has; a 404 with code 10007 acts on the owner (operator decision 4: yes); the seam test loses its
  allowance. No new queue, memory row or shutdown step. *Done* and docs in the G2 amendment.
- **G3a `max-age`**, **G3b `route-pause`**, **G3c `antispam-pause`**, after G5b, in that order:
  `Config.MaxAge` with expiry in the queue (`github`'s `replyMaxAge` moved into it); per-route pauses
  on transient Discord failures with probes (`Item.Routes`, `actionq.Observe`, `Config.Pause`),
  `github` first; anti-spam's routes. Anti-spam's `MaxAge` waits on operator decision 5 (default
  0). *Done* and docs in the G3 amendment.

Order: 1, 2, 5a, 3, G9 and G9b, G9c, 4a, 4b, 5b, G2, G5a, then G5b and G17 in either order, then
G3a, G3b, G3c.

`logpost` is not migrated (§5). Gated follow-ups, each with its own amendment first:

- **G2** moved up, after 5b (above): G9 raised its priority (5 of the worst app messages fill a
  chain shard while `GetMember` stalls, measured at implementation).
- **G3** a pause on consecutive transient failures (5xx, network, G2's member-fetch timeouts) and `MaxAge` expiry:
  per-route pauses with probes, and expiry in the queue; design (Accepted) and slices G3a–G3c in the
  G3 `transient-pause` amendment.
- **G4** a per-member cap (`MaxPerKey`) for anti-spam.
- **G5** a mod-log summary of actions abandoned at shutdown (decision 2); slices G5a and G5b above,
  design in the G5 and G17 amendment.
- **G6** settings at run time only lessen an item; class read at run (decision 1).
- **G7** `cmd/handlercheck` in `make lint` (§2), done.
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
- **G15** `typed-nil`, accepted 2026-12-13, done: a typed-nil `*rest.Error` in an error chain, which
  panicked in `discorderr.Classify` and `UnknownReference` (and through them in `refused`,
  `classifySend`, `MissingPermissions` and `UnknownMember`), reads as an empty `*rest.Error`
  (`Other`, status 0, code 0); `UnknownReference` false. Tests for each caller pin it, and the
  remaining limits (a bare typed nil's own `Error()` in anti-spam's ban and timeout, the standard
  library's typed nils with `Unwrap`) are pinned as G20's. `discordtest`'s `notFound` and
  `msgfmt`'s `errorf` and `unsupported` return `error`; the code standard forbids building a typed
  nil. Design and *Done* in the G15 amendment.
- **G16** interaction callbacks (and webhooks) not held by a reset recorded from
  `X-RateLimit-Global`: Discord's docs say they may be exempt from the bot's global limit, so
  holding them may be stricter than needed and costs late replies their interaction (§3a, §8). A
  Cloudflare block still holds them.
- **G17** a mod-log notice when the host drops protected events (G9): one post per Degraded period,
  sharing G5's mechanism. Decided yes; its own gated slice, which doesn't block G9. It also
  covers the action queue's protected drops (G9c), at both `queue full` and `queue bytes full`: one
  post per Degraded period listing the members left unhandled in G5's format (IDs as text, at most
  100, no pings). G9c only counts those drops; G17 adds capturing the dropped members' IDs. The
  queue half ships in slice G5b, the host half in slice G17 (above; the G5 and G17 amendment).
- **G18** anti-spam items keep only what their run reads (IDs, channel, author, member, content and
  attachment metadata) instead of the whole `discord.Message`: about 30–50 KiB at worst instead of
  ~520 KiB, so the same bound holds about ten times the items. A behaviour-preserving refactor of
  what anti-spam captures; gated because the alert and the delete recheck read the message.
- **G19** one shared `Bookkeeping` context per anti-spam action (case, hit row, alert) instead of
  one per statement, halving a honeypot action's hold on a hung database from 10 s to 5 s (§8).
  Trade-off for its gate: a hung case insert then always costs the hit row too, which today gets
  its own 5 s and is usually written.
- **G20** `typed-nil-source`, done: `internal/typednil`, a `go/analysis` pass in `cmd/handlercheck`
  (G7's wiring), flags, outside test files, a value of a concrete pointer type implementing `error`
  converted to an interface unless it is known non-nil (the address of a literal or variable, a
  sentinel `var ErrX = &T{…}` never reassigned, or checked against nil on every path, on SSA), and
  functions whose result is such a type; development.md lists what it doesn't see.
  It closes, at the source, what the ten `errors.As` sites, `rest.IsJSONErrorCode`, the
  standard-library typed nils and `modlog`'s `Timeout()` would read. Of the 20 functions returning
  `*webapi.Error` (`dashboard` 14, `modlog/pages.go` 3, `mod/section.go` 3), the 8 leaf constructors
  whose results were returned as `error` (`badParam` in each package, `tooManyIDs` in `mod` and
  `modlog`, `rangeTooLong`, `badRequest`, `rateLimited`) now return `error`; the 12 of the
  dashboard's access gate (`signedIn`, `sessionOnly`, `public`, `lookup`, `checkCSRF`, `takeUser`,
  `recheck` and the refusals `errCSRF`, `errRateLimited`, `notSignedIn`, `discordUnavailable`,
  `storeFailed`, with the `gate` type), whose callers compare the refusal with nil and never convert
  it, are exempt from the result rule by `cmd/handlercheck`'s one-entry list (`*webapi.Error`); the
  conversion rule still covers them.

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

- **The memory estimate may be wrong.** G9, G9b and G9c bound every large row, and the raised
  budget (operator decision 3) puts the top of the total under `GOMEMLIMIT`; slice 4a and G9c's
  scale tests measure the action queue.
- **A line-for-line move inherits the queue's limits** (no per-key cap, no expiry; the byte bound is
  G9c's, landed before the move). Intended: the move stays reviewable and the guard tests stay
  meaningful; the limits are G3 and G4.
- **`restlimit` rests on an assumption about real global 429s' headers** that can't be tested
  safely against Discord. It records on more responses than disgo does (any global or no-`via` 429),
  so a wrong guess errs towards pausing, bounded by the 10-minute cap; the first real one's headers
  are logged to check it.
- **Per-module caps don't coordinate across modules**: a moderator's `/ban` during a raid competes
  with anti-spam's three bans in disgo's bucket. Accepted: the bucket's order is Discord's.
- **The static check may be noisy**; it comes after the seam tests, with an allow-list.

### Operator decisions (2026-12-13)

Both were answered by the operator on 2026-12-13, as recommended. They are G5 and G6, each still gated
before its code.

1. **Shadow mode switched off while actions wait**: should actions detected under shadow mode act
   live? Today they do, and they bypass the ban cap.
   - **Decided: no.** They finish as shadow records; only messages after the switch act live. Staff
     who turn shadow off are judging the bot's future decisions, not approving a batch of past ones
     they haven't reviewed.
2. **Actions abandoned at shutdown**: besides the process log, staff get one mod-log post listing
   the members whose actions were dropped (IDs as text, no pings, at most 100).
   - **Decided: yes.** Otherwise a restart during a raid silently leaves raiders unbanned, and staff
     never learn which ones.

### Operator decision (2026-12-13): memory budget raised

3. **The memory budget may grow.** The constraint that G9c keep §7's top end under about 375 MiB
   is replaced. The documented defaults become `mem_limit: 1536m` and `GOMEMLIMIT=1200MiB` in
   `compose.yaml`, and the documented minimum host RAM 3 GiB (4 GiB recommended); the numbers and
   their reasons are in the G9c amendment. **The raise ships first**, in its own change ahead of G9c:
   today's queue has no byte bound and the design raid can pass 512 MiB with it alone, and G9c's
   512 MiB bound only fits the raised budget, so it never ships without the raise.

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
| a member's reply, 10 attachments and 90 mentions on both sides, the rest of the text emoji (the **raid reply**) | **~94 KiB** |
| the same with 1024-character alt text on every attachment | **~175 KiB** |
| a member's reply to a bot message with 10 embeds | **~303 KiB** |

(Mentions take ~22 characters of the text each, so 90 mentions leave room for fewer emoji; the
shapes above count both from one text.)

**Measured at implementation (2026-12-13).** The corpus test (`TestEstimateAgainstHeap`, same
method) puts the larger shapes well above the table: per message, heap / estimate, the raid reply
**166 / 174 KiB**, with alt text **186 / 194 KiB**, the reply to a bot message with 10 embeds
**500 / 523 KiB**, a typical message **1.8 / 2.4 KiB**, 2000 ASCII characters 3.7 / 4.3 KiB. The
bounds below are unchanged; what they hold is: a `modlog` shard's 2.25 MiB of content holds ~13
raid replies (not ~24) or 4 of the worst; a chain shard's 3 MiB fills with 5 of the worst (not
~10), so G2's exploit is twice as cheap; typical messages meet the count and the byte bound at
nearly the same point (937 slots against ~981 messages); 2000-character ASCII messages stop at
~540 a shard, on the bytes. The figures below are the measured ones.

§7's ~8 KiB per event is a typical mix, not a bound: 10 000
slots of the raid reply are ~1.6 GiB, past `mem_limit`. Updates carry the full message too and
aren't shared with the chain. One brake exists: the gateway goroutine decodes only about **600
messages a second** of the raid reply (1.6 ms each), so large messages can't arrive faster than
that; typical messages arrive at thousands a second.

**Decision.** Each shard gets a byte budget beside its slot count, split from the owner's budget the
way the count is split today:

- `host.Config.MaxQueueBytes`, default **24 MiB** per owner, so **3 MiB per shard** at 8 shards;
  `core.Limits.QueueBytes` overrides it per module, as `Shards` does. `cmdsync` declares 4 MiB
  (**512 KiB per shard**; its guild events are ~5 KiB, since `GuildJoin`, `GuildReady` and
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
  a 2000-character message, 35 µs for the raid reply, against 56 µs and 1.6 ms to decode them;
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
  `DroppedProtected`; `/status` shows them in the module's stats line when nonzero (`Queued size`,
  `Dropped protected`), and the dashboard API's `HostStats` gains `queuedBytes` and
  `droppedProtected`, shown beside Queued and Dropped.
- The warning keeps its text and rate (`queue full, events dropped`, first drop then once a minute)
  and gains `protected` (protected drops since the last warning) beside `dropped`.
- Health: Degraded for a minute after any drop, as today. After a protected drop the detail reads
  `queue full, dropping deletes and member events` for that minute instead of `queue full, dropping
  events` (`queue full, dropping protected events` for an owner of protected events alone, such as
  `cmdsync`; added at implementation). Staff get a mod-log notice of protected drops from G17 (decided, its own slice).

**Hard cases.**

- **A raid at full speed.** Large messages arrive at most ~600 a second (the decode). `modlog`
  writes a row in 1–2 ms at a healthy database, 4000–8000 a second over 8 shards, so it keeps up; it
  backs up only when it is slower than arrivals, and then each shard holds at most 2.25 MiB of content
  (~13 raid replies, or 4 of the worst message) and drops the rest, counted, Degraded, memory flat at
  ≤ 26.7 MiB. Typical raid messages arrive faster and meet the count and the bytes at nearly the same
  point (937 slots, ~981 messages of 2.4 KiB estimated); 2000-character ones stop at ~540 a shard.
  Anti-spam's deletes of the raid arrive as protected events and use the reserve. The chain decides
  in at most ~0.4 ms per message (G9b's normaliser bound) and its shards stay near empty.
- **A gateway resume burst.** Discord replays what was missed, in order, as fast as disgo decodes
  it. After a 5-minute drop at peak (10 a second) that is ~3000 events: typical ones, at most ~7 MiB over all
  shards, admitted whole; during a raid of raid replies they take ~5 s to decode while the shards
  drain, and content past a shard's 2.25 MiB is dropped and counted while the replayed deletes, leaves
  and audit entries are kept. A new session brings one ~5 KiB `GuildReady` to `cmdsync`.
- **A database outage.** Each `modlog` handler returns at `db.Bound`'s 2 s, so 8 shards drain 4
  events a second. At the design load (1.2 a second on average, peaks of 10) the backlog grows by up
  to 6 a second and the count binds first (content stops at 937 slots per shard, 7496 in all, after
  ~21 minutes at peak, ~17 MiB of typical messages); in a raid the bytes bind within seconds. Memory stays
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
  whose owners aren't cached holds its shard in `GetMember`, and 5 of the worst messages (523 KiB
  estimated, measured at implementation; the gate's ~10 of 303 KiB) now fill that shard's 3 MiB, so later messages from every author on that shard drop unchecked, not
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
  (decoded copies, `HeapAlloc` after GC); a benchmark keeps the raid reply under 100 µs.
- Each owner's subscribed events, at their worst corpus size, fit that owner's limit for their
  class: `cmdsync`'s guild events its 512 KiB per shard; the chain's creates its 3 MiB; `modlog`'s
  creates and updates its 2.25 MiB content limit, the real constraint (a worst message event is
  about 523 KiB estimated in the corpus, 500 KiB of heap). Implemented as a largest estimate per
  supported event, above its worst corpus instance, which `Register` and `Chain` check every owner
  against, so the real registrations are what is checked.
- Host tests on an injected clock with a handler that blocks: content stops at 937 slots and 2.25 MiB,
  protected events fill to 1250 and 3 MiB, a one-class owner uses everything, an event larger than
  what is left is dropped, bytes are released after the task and on discard (`QueuedBytes` back to
  0), the zero-key round-robin path admits by bytes and drops when every shard is full, no size is
  computed for another guild's event or an unsubscribed type, the warning's `protected` count, the
  Degraded detail, the new stats in `/status` and the API.
- Scale tests (`make test-scale`, in a synctest bubble with handlers that sleep their simulated
  duration): **raid**, 36 000 creates of the raid reply (600 a second for a minute) and 180 000
  typical ones (3000 a second) plus 20 000 deletes into a `modlog`-shaped owner whose handler takes 10 ms:
  heap growth ≤ 30 MiB, no protected drop, content drops counted, at most one warning a minute; the
  chain owner beside it admits every create; **resume**, 3000 typical events in one burst with no
  handler progress: none dropped, then 3000 raid replies: content dropped past 2.25 MiB a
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
a bound: at the measured worst items (175–300 KiB) its 1000 items are 170–300 MiB (G9's
implementation later measured up to ~500 KiB; G9c uses those numbers). G9c closes it,
gated, right after G9 and G9b (§10). G9c's gate states its own total and keeps the top end
under about 375 MiB; if it can't, trimming `logpost`'s 80 MiB or raising `GOMEMLIMIT` is a
separate decision. (Superseded by operator decision 3: the budget was raised; G9c states the new
total.)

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

### G9c `action-bytes`: a byte bound on anti-spam's action queue (Accepted 2026-12-13)

**Today.** The queue (`internal/antispam/queue.go`) counts items: at most 1000 wait, over all
members, and an item past that is refused (`queue full`), its `drop` releasing what it holds.
Nothing counts bytes. Each item is a closure over what its run reads:

| Item | Queued by | Holds | Holds a claim |
|---|---|---|---|
| `honeypot` (class `ban`) | a honeypot hit | the whole `discord.Message`, the `sender` (user, member) | yes, the member's honeypot claim |
| `duplicates` | a duplicate run | the triggering message, the sender, the `Verdict` (key string, channel IDs, message refs) | yes, the run's claim |
| `deletes` | a honeypot repeat or a late copy | a batch of up to 100 `pendingDelete`, each a whole message and its sender, **filled while it waits** | no |

So an item is as large as the message it closes over. Measured at G9's implementation (heap /
walker estimate; the estimate is 1.01–1.29× the heap, erring high):

| Message shape | Heap | Estimate |
|---|---|---|
| typical | 1.8 KiB | 2.4 KiB |
| a member's reply, 10 attachments and 90 mentions on both sides, the rest emoji (the raid reply) | 166 KiB | 174 KiB |
| the same with 1024-character alt text on every attachment | 186 KiB | 194 KiB |
| a member's reply to a bot message with 10 embeds | 500 KiB | 523 KiB |

(These replace the 94, 175 and 303 KiB of G9's gate.) A delete batch is up to 100 of them. A raid
of 1000 members posting such messages in the honeypot, banned at 1 a second, holds 170–511 MiB
estimated for about 16 minutes; batches of repeats can hold far more (1000 slots of 100 messages
is past any host). The count is no memory bound.

**Decision.** The queue gets a byte bound beside its count, charged the way G9 charges the host's
shards, with half of it kept from low-priority items.

- **The bound: 512 MiB estimated** (`actionQueueBytes`; `Config.MaxBytes` from slice 4a), over
  waiting and running items. Real memory is at most 512 ÷ 0.9 ≈ **569 MiB** under G9's contract
  (estimate ≥ 0.9× heap); at the measured 1.01× floor, ~507 MiB. No setting: like the count, it is a constant, and changing it needs a new build.
- **Why 512 MiB.** It holds the design raid whole at the worst measured shape: 1000 honeypot items
  of the 523 KiB estimate (plus 512 B each) are ~511 MiB. For any item averaging under 524 KiB
  (512 MiB ÷ 1000) the count binds first. The bytes also cover the running items (up to 1004 items
  in all), so the real threshold is ~522 KiB: at the worst shape (523.5 KiB with its 512 B) the two
  bounds coincide, and the last 2–3 bans of a full queue drop at bytes instead of the count. For
  claim items the byte bound otherwise changes nothing at the measured shapes; it binds on delete batches and on messages past them. A smaller bound (384 MiB,
  the first draft) would drop about a fifth of the bans in a raid of the 523 KiB shape. Under the
  raised budget (operator decision 3) it fits with 282–332 MiB to spare (totals below).
- **What is counted.** Each item carries `size`, estimated once by the module when it builds the
  item: the walker's size of what the closure captures (the message, the sender, the verdict or the
  `pendingDelete`) plus a fixed 512 B for the closure, the `action` and its share of the member's
  entry. The queue never walks anything: `actionq` keeps its strict imports, and a closure can't be
  walked anyway.
- **The walker's limits, for items.** G9's fix round gives the walker a visit budget per call (a
  cycle and diamond guard). An item's parts may share pointers (the sender's member is reached from
  the sender and from the message's member; a member's items each hold their own copy of the
  sender): every path is counted, so sharing errs high, and the budget is never reached by an item
  at Discord's limits (Done). G9's fix round also reworks the walker's map sizing; the scale test
  measures the ratio on real items rather than on events.
- **The walker moves into a leaf package, `internal/memsize`** (the standard library only, depguard
  `memsize-leaf`): `memsize.New(skip ...reflect.Type) *Sizer` and `(*Sizer).Of(v any) int64`, its
  type cache per `Sizer`. `*time.Location` is always skipped as shared; the host passes
  `*bot.Client`. The walker's unit tests (`size_test.go`) move with it; the corpus tests against the
  heap (`corpus_test.go`: `TestEstimateAgainstHeap`, `TestWorstEventsFitTheirOwners`) and the
  benchmark stay in `host`, which owns the gateway events, and pass unchanged. The walker
  is on G9's branch (`internal/host/size.go`), not on `main`, so **G9c's implementation lands after
  G9 merges**.
- **Zero values.** `MaxBytes` ≤ 0 is a programming error: `New` panics, since the §9 checklist
  asks every queue for a byte bound. `Size` 0 is allowed and costs only a slot (anti-spam never
  builds one: every item carries at least its 512 B); a negative `Size` or `Charge` panics.
- **When.** Charged at enqueue, under the queue's lock, with the count check: check, then add, so no
  atomics. Released when the item **finishes** (in `finish`, after its run returns, panics
  included; the shutdown-dropped path in `runOne` also reaches `finish`) or when it is **dropped
  while waiting** (`abandon`). A refused item is never charged. The running items stay charged, so
  the old "in flight" row folds into the bound, as in G9.
- **Delete batches grow while waiting**, so the queue gains `charge(ctx, n, low) bool` and
  `release(n)` (`Charge`/`Release` from slice 4a). `queueDelete`, holding `delMu`, charges a delete
  before appending it to the member's open batch; if the charge is refused, that one delete is
  dropped (counted, one unit) and the batch keeps what it has. A delete's charge is the walker's
  size of its `pendingDelete` (768 B of struct plus the message and sender it reaches) plus 1536 B (1552 B since G2)
  for the `refs` array, since `append` keeps its capacity at most twice its length; the batch's first
  delete is in the item's `Size` the same way. The batch keeps the sum of its charges; `take`
  returns it and zeroes it. The deletes run **defers** the release right after `take`, so it runs
  when `deleteAll` returns or panics (`runOne` recovers a panic, and `finish` releases only the
  item's own `Size`); `drop` releases at once. Lock order stays `delMu` before the queue's lock, never the reverse
  (`drop` already runs without the queue's lock).
- **Low-priority items: delete batches.** An item has `low` (`Item.Low`); anti-spam sets it on
  `deletes`. A low item, and a charge for one, is admitted only while the queue holds fewer than
  ½ of its slots (500) and its bytes plus the item's stay within ½ of the bound (256 MiB);
  `honeypot` and `duplicates` items (**protected**: each holds a claim) may use every slot and byte.
  The share is judged on the whole queue's occupancy, protected items included, so while bans fill
  more than half the queue every low item is refused, for members not being banned too: in the
  design raid late copies of an unrelated duplicate run are dropped for about 8 minutes, until the
  ban backlog falls under 500 items. Such a refusal has its own reason, `low-priority share full`,
  so a drop at 500 of 1000 items doesn't read as `queue full`.
  Why half, where G9 keeps a quarter: G9's content events are most of its traffic and their loss
  costs a log row, while here a lost delete is mostly moot (a ban removes an hour of the member's
  messages by default, `honeypot_delete_messages`) and a lost ban leaves a raider in the server. The
  share is a constant of the queue; a `Config` field comes only when a second module needs another.
- **At the bound the incoming item is dropped**, never a queued one, as for the count: the oldest
  items are next to run and a member's items are an ordered history (a ban, then the deletes behind
  it). Its `drop` runs, the units are counted, reason **`queue bytes full`** (the count keeps
  `queue full`).
- **An item larger than what is left** is dropped like any other. No item can exceed a whole limit:
  the worst measured item (the 523 KiB message and its sender) is about 1/500 of the low limit, and
  a full batch (100 of them, ~52 MiB) is about a fifth of it. The Done pins that every item shape's worst
  size stays under 1/100 of the low limit, so no special case exists for an item that could never be
  admitted.

**What staff and members see.**

- A dropped **ban** (or softban): no ban, case, hit row or alert; the claim is released, so the
  raider is acted on again only if they post again (§8). The raider stays in the server.
- A dropped **duplicate run**: no timeout, no deletion of the run, no case or alert; the spam stays
  up and the member keeps posting until they trigger again.
- A dropped **delete**: that message stays up. For a honeypot repeat the ban, when it runs, usually
  removes it with the member's last hour; not when the ban failed, nor when
  `honeypot_delete_messages` is 0 with a ban, nor for a user-installed app's message, which the ban of its owner doesn't remove (`antispam.md`, step
  2a): those stay up. A late copy of a duplicate run stays until staff remove it. `modlog` still
  logs it as cached.
- Staff see the drop warning, `/status` and the dashboard (fields and Degraded detail below). G17
  (decided) adds a mod-log post per Degraded period listing the members whose protected items were
  dropped at `queue full` or `queue bytes full`; G9c only counts those drops, and capturing the IDs
  is G17's.
- G5's shutdown post lists the members of protected items dropped at shutdown; G9c adds nothing
  there. G6 is unaffected: whether an item is low is fixed when it is queued, like its class.

**Metrics and logs.**

- The drop warning keeps its text and rate (`actions dropped`, `dropped`, `reason`, first drop then
  once a minute) and gains `protected`: the protected units dropped since the last warning. Its
  `reason` is the last drop's: `shutdown`, `queue full`, `queue bytes full` or `low-priority share
  full`. When `protected` is nonzero it also carries `protected_reason`, the last protected drop's
  reason (`shutdown`, `queue full` or `queue bytes full`; never `low-priority share full`), which
  the queue keeps apart from the last drop's.
- Health fields: `Queued size` (the estimate, running items included; KiB under 1 MiB, else MiB,
  G9's format) always; `Dropped protected actions` when nonzero.
- Degraded for a minute after a drop, as today; after a protected drop the detail reads
  `dropping protected actions: <reason>`, with the last protected drop's reason, instead of
  `dropping actions: <reason>` (generic, as the
  text moves into `actionq`; `antispam.md` says protected means bans, softbans and duplicate runs). The backlog
  threshold also trips at ½ the bound (256 MiB), and its detail gains the size:
  `action backlog: <n> queued, <size>, oldest <d>` (KiB under 1 MiB, else MiB, as `Queued size`).
- A release that would take the counter below zero is a bug: the counter is clamped at 0 and
  `action queue bytes released twice` logged at error once per queue (one per process in production). Tests fail on it.

**Hard cases.**

- **The design raid, one message each.** 1000 raiders join and each posts one message of the
  measured raid shapes (174–523 KiB estimated) in the honeypot within a minute; bans run at ~1 a
  second. After the minute about 940 items are held (937 waiting, 3 running, the ban cap):
  940 × 174–523 KiB ≈ 160–480 MiB, under 512 MiB and 1000 items, so **no ban is dropped**. Low items
  are refused meanwhile (above). The bytes fall by ~0.2–0.5 MiB a second as bans finish; the queue
  is empty after about 1000 s (~16.7 minutes). Health is Degraded on backlog depth and age
  throughout, and on size while above 256 MiB.
- **The same raid with two repeats each.** Each raider's repeats go into a delete batch (low)
  behind their ban, and later repeats are dropped (`low-priority share full`, not protected), which
  the ban's delete span mostly covers. At the 194 KiB shape a raider holds ~0.57 MiB; the low share
  stops at 500 items after about 16 s (~265 raiders), every later ban fits the bytes, and the
  **count** binds near the end of the minute: about 150 bans dropped at `queue full`. At the
  523 KiB shape a raider holds ~1.53 MiB (ban 0.51, batch 1.02); low items stop at 256 MiB after
  about 11 s (~180 raiders), bans then bring ~8.5 MiB a second against ~1.5 MiB released, the bytes
  fill at about 47 s, and about 180 bans are dropped at `queue bytes full`. Today's queue drops
  about 450 there (each raider's batch takes a slot, so 1000 slots fill at ~530 raiders) and has no
  memory bound doing it. Peak with G9c ≤ 512 MiB estimated.
- **Discord outage under a global 429.** `restlimit` (slice 5a, on `main`) holds every call until
  the reset passes, at most 10 minutes. Before slice 5b, a worker taking an item whose reset lies
  past its 1-minute deadline fails it at once (`Timeout`): claim and bytes released, so the backlog
  burns locally and holds nothing. A reset inside the deadline keeps the running items (at most 4,
  at most 3 of them bans) waiting in `Wait`; arrivals fill the queue to its count or bytes and further ones are dropped, low ones
  first. From slice 5b the workers pause and items keep their place for up to the 10 minutes: memory
  stays flat at ≤ 569 MiB, new protected items are admitted while slots and bytes remain, and the
  backlog drains at the ban rate once the reset passes. A 5xx outage fails each item fast and
  releases it.
- **Shutdown (22 s budget).** No new step and no new budget. `close` refuses new items (an enqueue
  after close is dropped before it is charged), runs what waits until the cut, then `abandon`
  releases every waiting item's bytes and its batch's charges through `drop`. After `close`
  returns, the counter is 0. Sizing costs the chain step at most ~0.2 ms per item (the walker's
  benchmark: 35 µs for the raid reply), only for messages that produce an item, and bounded by the
  gateway's decode rate; it adds nothing measurable to the host's 10 s.
- **An item larger than the bound.** Impossible at Discord's limits (above); were one built, it is
  refused like any other at `queue bytes full`, counted, and never blocks the queue.
- **Counting drift.** Bytes released twice or never would drift the bound down or up for the rest
  of the process. Each path releases exactly once: an item's own size in `finish` or `abandon`
  (never in `drop`, which `runOne` calls before `finish`), a batch's charges by whichever of
  run and `drop` called `take`, which zeroes them. The invariant test below checks every path, and
  the clamp-and-log catches a second release in production.
- **Shared bytes.** A honeypot item closes over the same message the host's shards hold for
  `modlog` (G9 charges it per owner). Both count it until the shards release it: the sum
  overstates the union, which errs safe, as in G9.

**Memory rows for §7** (replacing the action queue and its in-flight row):

| Structure | Bound | Worst case (estimate) |
|---|---|---|
| Anti-spam: the action queue, running actions included | 1000 items and 512 MiB estimated (½ of each for delete batches) | ≤ 569 MiB (estimate at 0.9×; ~507 MiB at the measured 1.01×); < 1 MiB normally |

**The total with G9, G9b and G9c**: the rows none of them touch sum to 208–258 MiB (`logpost` 80,
`modlog`'s lists 1, `extrepos` 52, `github` 16, disgo caches 50–100, `people` 9); G9's host rows
add ~63 MiB, G9b's ~28 MiB and G9c's ≤ 569 MiB: **~868–918 MiB** with every bound full at once
(~806–856 MiB at the walker's measured 1.01× floor). Under the raised `GOMEMLIMIT` of 1200 MiB that
leaves 282–332 MiB. A realistic raid peak is lower: the fetches rarely coincide with a raid, and the
design raid of typical-size messages holds a few MiB in the action queue.

**The new defaults** (operator decision 3), shipped first in their own change, before G9c:

- `GOMEMLIMIT=1200MiB`. At the worst total (918 MiB live) Go's default heap goal of twice the
  live heap would be 1836 MiB; the limit caps it at 1200. The limit also counts the runtime's
  non-heap memory (stacks, metadata), so the real gap between cycles is nearer 230–280 MiB, about
  four times as many cycles as unconstrained. During a raid the gateway's decode makes ~100–200 MiB
  of garbage a second (estimate), so the collector would run every 1–3 s, each cycle marking ~0.9
  GiB. Go caps the collector's CPU at about 50 % and past that lets the heap grow beyond the soft
  limit rather than thrash; the 336 MiB up to `mem_limit` is for that overshoot. At a normal load
  (~150–250 MiB live) the limit never acts. Only the worst case, every bound full at once, comes
  near this; a scale test records it (Done).
- `mem_limit: 1536m`. 336 MiB above `GOMEMLIMIT`, the same 78 % ratio as before (400 of 512).
  `GOMEMLIMIT` already counts all of Go's memory (stacks, runtime metadata, heap not yet returned
  to the kernel); the extra 336 MiB covers what it can't hold: a live heap that overshoots the soft
  limit, memory outside Go, and kernel memory charged to the container (the `/tmp` tmpfs, page
  cache of the attachment copies), before the kernel kills the process. The `operations.md` rule
  becomes "keep `GOMEMLIMIT` about a fifth below `mem_limit`".
- **Host RAM.** Postgres runs in the same compose file without a limit: at its defaults
  (`shared_buffers` 128 MB, the bot's 16 connections) it needs a few hundred MiB plus page cache.
  With the tunnel's 256 MiB and the operating system, the documented **minimum is 3 GiB** of host
  RAM, **4 GiB recommended** so the page cache holds the database's working set. Postgres gets no
  `mem_limit`.

**Measured at implementation (2026-12-13).** The raid tests (fake REST, bans at one a second,
sizes stubbed): once each at 523 KiB, no drop, peak 481 MiB, empty after 1000 s; two repeats each at
194 KiB, 438 protected drops at `queue full` (146 raiders, each of whose three messages retries the
ban once its claim is released) and the low drops at the low share; at 523 KiB, 526 protected drops
at `queue bytes full` (~175 raiders), peak 511 MiB. Real items of the corpus's worst message:
honeypot 524.7 KiB, duplicates 527.8 KiB, a batch's first delete 526.3 KiB, a full batch 51.3 MiB.
The full-bound fill (5 batches, 501 honeypot actions) estimates 511.9 MiB against 510.2 MiB of heap
(1.00×). Under `GOMEMLIMIT=1200MiB` with the 350 MiB ballast and 150 MiB/s of garbage: 40 cycles in
the minute (one every ~1.5 s) and a collector cost of about 0.06–0.07 cores, far from Go's 50 %
limiter. Caveats: the ballast is pointer-free, while the rows it stands for are scannable, so the
real marking cost is somewhat higher; the garbage is pointer-free 64 KiB chunks, cheaper than the
decoder's garbage; and the ~1260 MiB peak is `/memory/classes/total:bytes`, which includes memory
already released to the OS, so it overstates RSS and is no real overshoot of the 1200 MiB limit. A low action refused for any capacity reason reads
`low-priority share full` (the share is the tighter bound), so `queue full` and `queue bytes full`
name protected drops only. The message corpus's builders moved to `discordtest` so anti-spam's
tests size the same worst message as the host's.

**Carried into slice 4a.** G9c lands in anti-spam's `queue.go`, so slice 4a moves it line for line:
`actionQueueBytes` becomes `Config.MaxBytes` (anti-spam: 512 MiB), the item's `size` and `low`
become `Item.Size` and `Item.Low`, `charge` and `release` become `Queue.Charge` and
`Queue.Release`, the ½ share stays a constant. Anti-spam keeps the `memsize.Sizer` and computes the
sizes, so `actionq` needs no `memsize`; its imports are §4's (`duration` for the health text). The warning's `protected` and `protected_reason`
attributes, the reasons `queue bytes full` and `low-priority share full`, the health fields and the
Degraded texts move unchanged; 4a's visible changes
stay the one listed (`user` becomes `key`). G9c's `TestQueue*` tests move with the others.

**What it changes, per module.**

- `memsize` (new): the walker, moved from `host` with its unit tests.
- `host`: uses `memsize`; no behaviour change.
- `antispam` (`queue.go`): the byte counter, the low share, `charge`/`release`, the new reason,
  warning attribute, health fields and Degraded texts.
- `antispam` (`antispam.go`): sizes each item (`honeypot`, `duplicates`, `deletes`) with its
  `Sizer`, marks `deletes` low, charges batch growth under `delMu`, releases a batch's charges on
  run and drop.
- `compose.yaml`: nothing; the raise has already shipped (decision 3).

**Done.**

- `memsize`: `size_test.go` passes after the move; `host`'s corpus tests (0.9–1.5×) and the
  100 µs benchmark pass unchanged.
- Admission (queue tests on the injected clock, synthetic sizes, the bound shrunk by the test like
  `timeout`): protected items fill to the count and the bytes; low items and charges stop at ½ of
  each; at the bound the incoming item is dropped, never a queued one, with `queue bytes full` or
  `queue full`; the warning's `protected`; the Degraded details; a protected drop followed by a low
  drop within the minute keeps the protected detail and `protected_reason` at the protected drop's
  reason, never `low-priority share full`; the backlog trip at ½ the bound;
  the two health fields; a low item refused at 500 items with `low-priority share full`.
- **The accounting invariant**: a seeded random sequence of enqueues (protected and low), charges,
  runs that succeed, fail and panic, refusals, `close` with and without a deadline, the cut, and
  `abandon`, checking after every step that the counter equals the sizes of the waiting and running
  items plus the unreleased charges; 0 once settled and after `close`; never negative; the
  released-twice error never logged.
- Batches: growth charged, `refs` capacity included; a refused charge drops only that delete (one low
  unit); a batch's charges released once on the run path (after `deleteAll`), once when `deleteAll`
  panics, and once on the drop path; a charge after close refused with reason `shutdown` (moot in
  production, where the host has stopped the chain before `close`).
- Zero values: `New` panics on `MaxBytes` 0; an item of `Size` 0 costs a slot and no bytes.
- **The raid scenario** (anti-spam, in a synctest bubble, the fake REST's ban taking 1 s of bubble
  time, the `Sizer` stubbed per case): at 523 KiB, 1000 raiders posting once within a minute, no
  drop, the counter peaking under 512 MiB and back to 0 after ~1000 s of bubble time, Degraded on
  backlog meanwhile; two repeats each at **194 KiB** (the count binds): low drops counted at
  `low-priority share full`, protected drops only at `queue full`, none at `queue bytes full`; two
  repeats each at **523 KiB** (the bytes bind): low drops counted, protected drops at `queue bytes
  full`, the counter never past 512 MiB.
- Outage: a REST stub returning `DeadlineExceeded` at once (5a's held call) releases every item;
  a REST stub that blocks keeps memory at the bound with incoming items dropped.
- Shutdown: `close` with the bytes full and a hung run returns by its deadline, every drop counted,
  the counter 0.
- Worst items: every item shape built from G9's corpus worst message event, and a full batch, sized
  under 1/100 and under 1/4 of the low limit respectively, neither reaching the walker's visit
  budget.
- Scale (`make test-scale`): a full-bound fill, honeypot items of the 523 KiB corpus shape and full
  delete batches (100 deletes of that shape each) until the bound refuses: the counter within
  0.9–1.5× the heap growth (G9's contract), heap growth ≤ 569 MiB.
- Scale, collector: the same fill with `GOMEMLIMIT=1200MiB` set in the test process, the other rows
  simulated by a held 350 MiB ballast, and garbage made at 150 MiB a second for a minute: records the
  GC cycle count and the collector's CPU share (`runtime/metrics`), and the peak of the runtime's
  total memory, which stays under 1536 MiB.
- Every existing antispam test passes; any that changes is named in the branch with its reason.
- Docs: `architecture.md` memory table (the row above, the total) and the package table
  (`memsize`); `antispam.md` *Action queue* (the byte bound, low items, what a drop costs,
  the health fields); `logging.md` (the `protected` and `protected_reason` attributes and both new reasons); an ADR 0008
  amendment; `configuration.md` unchanged (no setting); CI green.

### G2 `app-member`: the app owner's member fetched by the action, not the chain (Accepted 2026-12-13)

**Today.** A message a user-installed app posts counts as its installing member's (the
`AuthorizingIntegrationOwners` user-install owner, `antispam.md` *Who is checked*). Such a message
carries no member, so `sender` reads the owner from the member cache and, on a miss, calls
`GetMember` on the chain step's context (the host's handler timeout, 30 s). The member decides two
things: whether the owner is skipped (staff by the staff rule, or exempt), and the name the alert and
the hit row show when the owner isn't the one who clicked. A fetch that fails, a 404 included, makes
the message unchecked with a warning (`app message sender unknown, not checked`). The seam test
(`TestChainStepNeverCallsDiscord`) allows the call by name (§2).

**When the cache misses.** Only app messages are affected: a member's own message carries their
member. The bound server is chunked (`binding.Guard.Chunk`), so every member is in the cache once
chunking has finished, and a joining member is cached from their join event before their first
message. A miss therefore means one of two things:

- the owner **isn't a member**: they left, and someone clicks a button on an older message of their
  app, whose answer Discord still authorises by them; free to set up (post an app message with
  buttons, leave, have other accounts click);
- **chunking hasn't finished**: the cache starts empty at every process start, and the member chunks
  of 50 000 members take seconds to about a minute (an estimate, not measured). A reconnect keeps
  the cache: disgo v0.20.0's `READY` handler only marks guilds unready and its `GUILD_CREATE`
  handler adds members without clearing any (`bot/handlers`), so only a restart, or a `GUILD_DELETE`
  for an unavailable guild (which removes the guild's members until it returns and is chunked
  again), opens the window.

**What a 404 says** (checked live on the test server, 2026-12-13): `GET /guilds/{g}/members/{u}`
for a real user not in the server answers 404 with JSON code **10007** (`Unknown Member`); for a user
ID that doesn't exist, 404 with code **10013** (`Unknown User`).

**What it costs.** The chain is keyed by author, and an app's messages are authored by the app, so
all of one app's messages share a chain shard. Each miss holds that shard for the fetch: ~0.1 s
healthy, so ≤ 10 such messages a second for the app and for the one author in eight who hashes with
it; up to the 30 s handler timeout while `restlimit` holds a global reset; up to the HTTP client's
20 s if Discord hangs. G9's measurement puts the shard's 3 MiB at 5 of the worst messages (523 KiB
estimated), so during a stall the next 5 large messages on that shard fill it and every later
message there, from any author, is dropped unchecked. A non-member owner also costs a 404 per
message, whether or not anything would be acted on.

**Options.**

1. **Defer the whole check to a lookup queue.** The step parks an uncached owner's message on a
   second `actionq.Queue` keyed by owner (a coalescing entry per owner, like the delete batches);
   its item fetches and then runs the check (staff and exemptions, claims, the detector) and
   enqueues the action. Pros: staff are never observed or claimed, exactly as today. Cons: the
   decision happens late, so the detector sees the app's copies after the owner's own (a run spread
   over both is missed once the lookup waits longer than `duplicate_window`, 30 s by default, which a
   global pause or a stalled route easily exceeds); claims are taken late, so the owner's own
   messages and the app's race for the honeypot claim; the action is enqueued behind whatever the
   owner queued meanwhile, out of order; a second queue needs its own `Config`, `Global`, byte bound
   (it holds whole messages, up to ~523 KiB each), memory row and a drain step ahead of the action
   queue's inside the 10 s (§6: a `Drainer` never enqueues into another, so the lookups must finish
   before the action queue closes, or their actions are refused as `shutdown`).
2. **The same lookup item on anti-spam's own action queue**, keyed by owner. Pros: one queue, in
   order with the owner's earlier actions. Cons: option 1's late decision and window; an item that
   enqueues into its own queue is refused once `Drain` has begun; the lookup's class is fixed at
   enqueue, so a honeypot decided inside it either bypasses the ban cap (if it bans inline) or waits
   behind every later item (if it re-enqueues).
3. **Decide in the step as if the owner were checkable, fetch in the action (chosen).** The step
   takes the claims and feeds the detector under the owner's ID at arrival, as it does after a fetch
   today, and queues the action keyed by owner; the action fetches the member when it runs, if the
   cache still lacks them, and applies the staff and exemption check it already repeats at run time
   (§8 *A settings change mid-backlog*: "a member now exempt or staff" makes an item do less). Pros:
   no REST on the chain; the claim, the detector and the per-member order are exactly today's; no
   new queue, memory row or shutdown step; and a message that triggers nothing costs no fetch at
   all. Cons: an uncached owner who turns out to be staff or exempt has been observed and claimed
   (invisible to them, below); the fetch happens when the action runs, possibly minutes later in a
   backlog (covered by decision 4); and an unresolved honeypot item holds a ban slot while it
   fetches (the stalled-fetch hard case).
4. **Ask over the gateway** (`RequestMembers` with the owner's ID) instead of REST. Rejected: it is a
   wait on a chunk response, so it still can't run on the chain, and inside an action it trades one
   REST call for a gateway rate limit (120 sends a minute shared with presence and chunking) and a
   correlation wait.
5. **Never fetch**: an uncached owner is unchecked. Rejected: it turns both miss cases into a hole,
   app spam from a departed owner and from anyone during the chunking window after a restart.

**Decision: option 3.**

- **`sender` stops fetching.** It returns the owner with the cached member, or with `Member` nil and
  a new flag `Unresolved` when the cache lacks them; it no longer takes a context or returns an error.
  The `discordREST` call moves to the action path; the step makes no REST call on any path.
- **The step on an unresolved owner.** `author` builds a provisional `Author` without
  `core.MemberFromCache`, which needs the member: bot, webhook and system flags as today; staff if
  the cached guild's `OwnerID` is the owner (the one staff test that needs no member); otherwise not
  staff and not exempt. Everything after is today's code: the honeypot decision and claim, the
  repeat path, the detector's `observe` under the owner's ID, the late-copy path, the enqueue keyed
  by owner (an unresolved honeypot item is class `ban`, like any), and the verdict (`Drop` once an
  action is queued, live mode). A message that triggers nothing returns `Pass` and costs nothing.
- **The action resolves the member when it runs.** `liveSender` becomes `memberNow(ctx, guildID,
  who) (sender, error)`: the cache now; else the member the message carried; else, for an
  unresolved owner only, `GetMember` on a context of **`memberFetchTimeout` = 5 s** cut from the
  action's minute, so a hung member route holds a worker 5 s, not 20 s or the minute. Whichever
  member it resolves, from the cache or the fetch, fills `who.Member` and, when the owner didn't
  click (no username yet), `who.User` from the member's user, so the alert and the hit row name the
  owner either way. A 404 with code 10007 is not an error: `memberNow` returns the sender marked
  `Gone` (not in the server). `honeypot` and `duplicates` call it where they call `liveSender` now;
  on an error they **return before `author`** (fail closed: nothing done, claim released).
- **A delete batch resolves once.** All of a batch's deletes are one member's (the batch is keyed by
  member), so `deleteAll` calls `memberNow` once, before its loop, if any delete's sender is
  unresolved, and gives the result to every unresolved delete's `stillDeleted`; deletes whose sender
  carried a member are checked as today. On an error the unresolved deletes are skipped before
  `author` (fail closed) and the captured ones still run; one warning per failed batch fetch, naming
  the first skipped message (`message`) and how many were skipped (`skipped`). In shadow mode a
  batch deletes nothing, so `deleteAll` returns before resolving anyone: no fetch.
- **What a fetch result does.**
  - 200: the member's roles decide. Staff or exempt: the item does nothing and gives its claim back
    (today's "no longer acted on" path, logged at info); otherwise it acts, unchanged.
  - **404, code 10007** (`Unknown Member`): the owner isn't in the server. The staff rule (owner of
    the server, Administrator from roles, a staff role) and the exempt roles all need membership, so
    the owner is neither, and the item **acts** (operator decision 4): the honeypot bans by ID
    (Discord bans non-members), lifts the ban again for a softban, and deletes the app's message; a
    duplicate run **skips the timeout** (a non-member can't be timed out), keeps its claim (settled
    as after a refused timeout), deletes its copies and alerts with the title `Duplicate spam: copies
    deleted (not in the server)` and no case (no timeout was made), pinging the alert role as any
    live run does; a batch's deletes go ahead.
  - **Any other failure**, other 404s included (10013 `Unknown User`, 10004 `Unknown Guild`), and
    5xx, network, the 5 s timeout, a bucket wait past it, cancelled at shutdown, a 429 after disgo's
    retries: the member is unknown, so nothing is done, as today: the claim is released (so the
    owner's next message acts again), a batch's unresolved deletes are skipped, and the warning
    `app message sender unknown, not checked` is logged with `message`, `user`, `err` and new
    `action`. **A fetch cut because the action's own context ended** (`Drain`'s cut at shutdown, or
    the action's minute) is the action's failure instead (decided at review): returned to the queue
    and counted in `Failed actions` with an `action failed` error, as a cancelled ban is today, so
    G5's shutdown count sees a ban-class item cut while it fetched; no warning then.
- **No memo of fetched members.** Each item that needs the member fetches it; one owner's items run
  one at a time and hold at most one claim per rule, so an owner costs at most a fetch per action and
  per batch, and a member who arrives in the cache meanwhile costs none. A cache of fetched members
  would answer staff checks from roles Discord may have changed since, which the run-time re-check
  exists to avoid.
- **The seam test drops its allowance.** `TestChainStepNeverCallsDiscord` opens `Forbid` with no
  `Allow` and expects no call inside the window; after `Drain`, the `GetMember` of the uncached owner
  comes before their ban (its post-`Drain` loop admits `GetMember`, in shadow mode too, where the
  honeypot action still runs and fetches to decide its shadow alert). `discordtest.Allow` stays (its
  own test covers it) for a future exception, which would need its own gate.
- **The member route's bucket is shared** with the dashboard's sign-in staff check
  (`dashboard/access.go`, `GetMember` on the same route): during a raid of departed owners the two
  wait on each other's bucket. Both are small; noted so neither is read as the other's slowness.

**What staff and members see.**

- **A cached owner** (every member of the server once chunked, the usual case): nothing changes.
- **An uncached member owner** (the chunking window): the ban, timeout or delete lands as quickly as
  today in a healthy state: the fetch moves from before the enqueue to the start of the action
  (~0.1 s either way). In a backlog the fetch happens when the action reaches a worker, by which
  time chunking has usually finished and the cache answers. Alerts are unchanged.
- **An owner not in the server** (10007): today nothing happens and the app's message stays up; with
  G2 the honeypot bans them by ID and deletes the app's message, and a duplicate run deletes its
  copies under its own title. The alert names them by mention and ID, with a username only if they
  clicked themselves (Discord's interaction metadata carries the clicker's user, and a departed
  owner has no member to read it from); the hit row's `user_tag` is empty then.
- **An uncached owner who is staff or exempt**: as today, nothing is done and no alert is posted, a
  late copy or repeat included (its batch finds them staff and deletes nothing). Unlike today their
  app message took a claim and, if it fired, an action slot until the action ran, and the step
  returned `Drop` for it in live mode. No later chain step reads bot-authored messages (`refs` skips
  them), so the verdict changes nothing today; a future step that reads app messages must not treat
  anti-spam's `Pass` or `Drop` as final for them (written into `antispam.md`, below).
- **Every other member**: a stalled member route no longer stops the chain shard their messages
  share with an app, so their messages are checked on time.

**Accepted risk: a clicker can get a departed owner banned.** An app message with buttons that
survives in the honeypot, posted there while its owner was staff or exempt, or while shadow mode was
on, lets anyone who clicks it after the owner left make the app answer under the owner's
authorisation; the answer is a honeypot message from a non-member, so the owner is banned by ID.
Accepted: the owner is no longer in the server, the ban is reversible, and it comes with a case and
an alert naming the app, so staff see it and can lift it. The same click today, while the owner is
still a member, already bans them (attribution to the installer, whoever clicked).

**Logs and health.**

- `app message sender unknown, not checked` moves from the chain to the action worker, gains
  `action` (`honeypot`, `duplicates`, `deletes`; a batch's adds `skipped`), and fires only for
  messages anti-spam would act on (today: every uncached app message whose fetch fails), never for
  a 10007.
- No health field changes. The chain's queue stats stop rising when Discord stalls; a stalled member
  route shows instead in the action queue's `Oldest queued action` and backlog, where it belongs,
  and in the warnings.
- `Failed actions` counts a fetch only when it was cut by the action's context ending (shutdown or
  the minute), like any cancelled action; every other failed fetch is the warning only.

**Hard cases.**

- **A raid of 1000 posting through user-installed apps, 50 000 members.** Raiders who are members
  are cached from their join, so the step decides at once and no fetch is made: §8's raid, unchanged
  (bans at the bucket's ~1 a second, ~16 minutes, drops past the bound). Owners who left (the button
  trick): the step claims and queues one action per owner at arrival (further messages are repeats,
  batched); each action makes one `GetMember` (10007, ~0.1 s) and then bans. The member route's
  bucket is undocumented; at 4 workers its fetches add ~0.1 s to each ban, under the ban bucket's
  second. If it proves slower than the ban bucket it becomes the bottleneck, and past 5 s of bucket
  wait its fetches give up (next case); the live test records its headers (Done). Today the same
  raid holds the app's chain shard for every message.
- **The same raid with `GetMember` stalled** (Discord hangs the route). The chain is untouched: every
  message is decided in microseconds, claims and the detector at arrival, no host drop on the app's
  shard. The cost moves to the ban slots: an unresolved honeypot item is class `ban`, so each
  stalled fetch holds one of the 3 ban slots for its 5 s and then **gives up** (nothing done, claim
  released, warning); the 3-per-5 s are give-ups, not bans. Cached raiders' bans share those slots:
  with heads mixed at random, a slot spends 5 s on an unresolved item and ~1 s on a cached ban, so
  cached bans run at about **0.5 a second at a 50/50 mix** (3 slots ÷ 3 s average, half of them
  bans) and **about 0.06 a second at 90 % unresolved** (3 ÷ 4.6 s, a tenth bans), against ~1 a second
  without the stall. A give-up releases the claim, so the departed owner's next message queues
  another 5 s hold: while the stall lasts, a posting owner keeps one hold queued. The fourth worker
  keeps serving non-ban items (unresolved duplicates and batches also take up to 5 s each).
  **With repeats** (measured at implementation, `TestRaidStalledFetch`, 20 cached raiders and 20
  departed owners alternating, 30 s of stall): each departed owner's further messages form a delete
  batch that fetches again after their honeypot action gave up, a second 5 s hold and a second
  warning (19 give-ups against 14 with one message each). The batches run on the fourth worker, so
  the cached raiders' bans stay at **0.53 a second** with 3 messages per departed owner, the same as
  with one; G3's pause would end the repeated holds either way.
  **Whether 5 s covers the bucket wait**: the bucket wait counts against the fetch's context (disgo
  facts above), so a reset past the 5 s returns `DeadlineExceeded` at once, unsent, and a slow
  bucket turns into give-ups too, not only a hung route; ~0.1 s fetches on a healthy bucket are far
  inside it. Accepted for G2 because the alternative (no fetch bound, or a longer one) lets a hung
  route hold the ban slots for the minute. **Follow-ups**: G3's pause on consecutive transient
  failures counts fetch timeouts with the other transient failures, so a stalled route pauses
  instead of cycling holds; and `memberFetchTimeout` is revisited once the live test has captured
  the member route's headers.
- **A Discord outage or a global 429 held by `restlimit`.** The chain makes no call, so it neither
  waits in `restlimit`'s `Wait` (up to the 30 s handler timeout today) nor fills a shard. From slice
  5b the action workers pause with every item, claim and unresolved sender in place; when the reset
  passes, each item fetches then acts, in the queue's order. A reset recorded while a fetch runs and
  lying past its 5 s ends that fetch at once: a give-up. A 5xx outage fails each fetch fast: the item
  does nothing, releases its claim and warns, as the step does today.
- **A 404 for a member who left.** 10007 acts (above). A successful ban settles the claim as any ban
  does, so the owner's further app messages within ten minutes are repeats, deleted in one batch
  whose single fetch gets the same 10007. Because the action acts on 10007, an owner uncached at
  arrival (the chunking window) who leaves while the action waits is still banned, as today's fetch
  at arrival would have done. Any other 404 (a user ID that doesn't exist, 10013) is a failure:
  nothing done, claim released. Declining decision 4 would instead have cost, per departed-owner
  message that fires, a claim, a ban-class action and a 404 fetch for nothing, and would have lost
  that chunking-window case.
- **The member arriving in the cache later.** `memberNow` reads the cache first, so an owner chunked
  between arrival and run costs no fetch and is checked with their cached roles, and named from
  their cached user. An owner who was cached at arrival and left before the run is checked with the
  member captured at arrival, as today.
- **Shutdown at the 22 s budget.** No new step and no new budget (§6 table unchanged). An unresolved
  item's fetch is one of its calls, cut like any other at `Drain`'s cut: it returns `Cancelled`, the
  item does nothing, its claim is released and it is counted as today's cancelled actions are;
  waiting items are dropped with reason `shutdown`, their claims released (G5 lists the members of
  protected ones). The 5 s fetch bound keeps a hung route from eating the drain's running time.
- **Ordering against the same member's other messages and claims.** Unchanged from today's
  post-fetch behaviour: the claim is taken when the app's message reaches the chain, and the action
  is keyed by owner, so it runs in enqueue order with the owner's own actions (ADR 0008's dispatch
  note: the app's shard and the owner's run concurrently, as today). What changes is only that the
  app's shard no longer waits before taking the claim, so the order of claims follows arrival on the
  chain more closely than today.
- **The duplicate detector's window.** Unchanged: the app's copies are observed at arrival under the
  owner's ID, judged by message time, so a run spread over the owner's own messages and the app's
  triggers on its third copy as today, however long the action then waits. This is the main reason
  for option 3 over options 1 and 2. The detector now also holds an uncached staff or exempt owner's
  app posts (today skipped): bounded by G9b's 100 000 posts, and a run among them triggers an action
  that does nothing.

**Memory.** No new structure and no §7 row. An unresolved item's `Size` is computed at enqueue as
today, without the member; the member fetched at run (1–2 KiB) is held only while the item runs,
uncharged, at most 4 at once. The sender's two flags (`Unresolved`, `Gone`) add 8 B to a
`pendingDelete` (776 B), so a delete's `refs` share is 1552 B, not G9c's 1536 B (measured at
implementation, `TestWorstItems`).

**What it changes, per module.**

- `antispam` (`antispam.go`): `sender` without the fetch and with `Unresolved`; the provisional
  `Author` (the guild-owner check by ID) in `author`; `memberNow` with `memberFetchTimeout` and the
  `Gone` result replacing `liveSender` in `honeypot`, `duplicates` and (once per batch) `deleteAll`,
  each returning before `author` on its error; the 10007 rule, the duplicate run's skipped timeout
  and title; the warning's move and its `action` and `skipped` attributes.
- `antispam` (tests): the seam test without its allowance; `TestUserInstalledApps`'s rows (below).
- No change to `actionq`, `host`, `restlimit`, `discordtest`, `dashboard` or `main`.

**Done.**

- `TestChainStepNeverCallsDiscord` with no `Allow`: no call in the window, live and shadow; after
  `Drain`, `GetMember` of the uncached owner before their ban and delete in live mode, and in shadow
  mode `GetMember` and the shadow alert only (the post-`Drain` loop admits `GetMember`); warnings
  unchanged (1, the uncached role).
- `TestUserInstalledApps`: every existing row keeps its calls in order (the `GetMember` now made by
  the action); "uncached, fetch fails" with a 5xx instead of the harness's 404; new rows:
  - "uncached, not a member" (10007): `GetMember`, `AddBan`, `DeleteMessage`, `CreateMessage`, the
    alert naming the owner by mention and ID;
  - "uncached, unknown user" (10013) and "uncached, other 404" (10004): `GetMember` only, nothing
    done, claim released, one warning each;
  - "not a member, softban": `GetMember`, `AddBan`, `DeleteBan`, `DeleteMessage`, `CreateMessage`;
  - "uncached staff": no action or alert, the claim released, and the step returned `Drop`;
  - "cached by the time it runs", `by: clicker`: the owner added to the cache before `flush`; no
    `GetMember`, and the alert's description carries the owner's cached username.
- `TestUserInstalledAppDuplicates` with the owner uncached: the run triggers on the third copy, one
  `GetMember`, the owner timed out, the three copies deleted; with the owner not a member (10007):
  no `UpdateMember`, the copies deleted, the claim kept, the alert titled `Duplicate spam: copies
  deleted (not in the server)` with no case; with a 5xx from `GetMember`: nothing done (no
  `author` reached), claim released, one warning.
- **Uncached staff, duplicates**: an uncached staff owner's app copies trigger a run, then a late
  copy arrives: no timeout, nothing deleted, the run's claim released, no alert.
- **Batches**: an uncached owner's two further app messages in the honeypot while their ban waits:
  one batch, one `GetMember`, both deleted after the ban; a batch mixing a captured delete (the
  owner's own message) and unresolved ones: one `GetMember`, all deleted; the same batch with a 5xx
  from `GetMember`: the captured delete runs, the unresolved ones are skipped, one warning naming the
  first skipped message and the count.
- **Raid with a stalled fetch** (synctest bubble, the host and the chain built as in the seam test,
  workers started): cached raiders and departed owners (10007) mixed 50/50, each posting in the
  honeypot through apps, `GetMember` held at a gate: every message leaves the chain without waiting
  (chain queue stats back to 0, no host drop); every action queued with its claim; at most 3
  unresolved honeypot items in flight; each fetch cut at 5 s of bubble time with its claim released
  and one warning each; the cached raiders' bans over a stretch of bubble time stay within the
  ~0.5 a second bound (and above zero); a released owner's next message queues a new honeypot
  action; with the gate opened, every remaining owner banned and their app messages deleted.
- **Outage**: a fake `GlobalLimit` with a reset pending: the chain unaffected, no `GetMember` until
  it passes, then fetch then ban per item in order; a 5xx from `GetMember`: nothing done, claim
  released, warning, the owner's next message acting again.
- **Shutdown**: `Drain` with an unresolved item whose `GetMember` never answers returns by its
  deadline; the item does nothing and its claim is released.
- The live test (`TestLiveBanBucketHeaders`) also records `GetMember`'s rate-limit headers
  (pending on the test server like the ban's).
- Docs: `antispam.md` (*Who is checked*: the member read from the cache, else fetched by the action;
  an owner not in the server acted on, the duplicate title; *Action queue*: the step makes no Discord
  call, and the chain verdict for an app message isn't final for later steps; *Settings at run
  time*; *Failure behaviour*: the warning); `code-standard.md` and `development.md` without the
  exception and with a neutral `Allow` example; this ADR's §1 (no exception since G2), §2 (no
  allowance) and slice 1's anti-spam list; ADR 0008 amendment (the owner's staff check at run time,
  the 10007 rule); CI green.

**Operator decision 4 (2026-12-13).** When the owner of a user-installed app's message turns out not
to be in the server (404, code 10007 `Unknown Member`), anti-spam acts on them: the honeypot bans by
ID and deletes the app's message, a duplicate run deletes its copies without a timeout. **Decided:
yes** (the lead's answer, the operator informed), on 10007 only; every other 404 and failure does
nothing. Today it doesn't act, because a failed fetch can't tell staff apart; 10007 can, since staff
and exempt members are members. It closes the button trick and keeps the chunking-window owner who
leaves while their action waits from going unchecked.

### G5 `unhandled-at-shutdown` and G17 `drop-notices`: mod-log notices of dropped protected work (Accepted 2026-12-13)

Both are decided yes (decision 2 for G5; the G17 entry of §10). They share one mechanism, so they
are one amendment in three parts: the mechanism (A), the action queues' notices, which are G5 and
the queue half of G17 (B), and the host's notice of protected events it dropped or discarded, the
other half of G17 (C). Round 2 folds in the gate's decisions: members admitted again are taken off
the list and the text says what is known (an action was dropped, the member may still be in the
server); reports at least 10 minutes apart; no report while a global reset pauses the queue; both
periods closed at the end of `Drain`; G5 split into G5a and G5b.

**Today.** Every drop of protected work is counted, logged at warn once a minute and makes health
Degraded for a minute, but nothing says *who* was left unhandled. `actionq` calls the item's `Drop`
(which releases a claim and returns units) and counts the units, protected apart; the warning carries
counts and reasons only. The member an anti-spam item acts on is its `Key`, but that is the
ordering key, and `github`'s reply queue keys by channel. The host's `counters.drop` counts protected
events per owner with no record of which event types. In G9c's measured raid staff learn from
`/status` that 526 protected actions were dropped, not which ~175 raiders they belonged to.

#### A. The mechanism: `internal/dropnote`

A new leaf package (the standard library and `snowflake` only; depguard `dropnote-leaf`), so that
the period, the dedupe, the spacing and the bounds are written and tested once and `actionq` stays
generic.

```go
type Options struct {
	Now     func() time.Time
	OnClose func(Report)      // nil: no timer, only Close ends a period
	Hold    func() time.Time  // optional: no close before this (actionq: the pending global reset)
	Log     *slog.Logger      // a panic in OnClose
}

func NewPeriod(o Options) *Period

// Note records units dropped of kind (an event name, a drop reason), for subject (0: none).
// It takes the period's own lock and never blocks; the first Note of a period arms its timer.
func (p *Period) Note(kind string, units int64, subject snowflake.ID)

// Forget takes subject off the open period: a later item for it was admitted.
func (p *Period) Forget(subject snowflake.ID)

// Close ends an open period now, whatever the spacing or Hold, and returns its report, false
// if none was open. A timer armed for it then reports nothing. For shutdown.
func (p *Period) Close() (Report, bool)

type Report struct {
	Since, Last time.Time        // the period's first and last drop
	Subjects    []snowflake.ID   // the first 100 subjects still held, in the order first dropped
	Distinct    int              // subjects still held, at most 10 000
	Capped      bool             // a subject went unstored at the cap: Distinct is a lower bound
	Units       map[string]int64 // units dropped per kind, subjects or not, forgotten ones included
}
```

- **When a period closes.** It opens at the first `Note` with none open. Its close time is the
  latest of three: **one minute after its last `Note`** (`dropWarnEvery`, the minute health stays
  Degraded after a drop) or **10 minutes after it opened**, whichever is earlier; **10 minutes after
  the previous report** of this `Period` (none for the first); and `Hold()`, when set and in the
  future. Until then it stays open and keeps collecting. So **reports are at least 10 minutes
  apart**, at most 6 in any hour, however the drops are spaced: drops 61 s apart give a report at
  the first quiet minute, then one every 10 minutes holding everything since. `Close` ignores all
  three. A `Note` after a close opens the next period.
- **The timer.** Armed once at open for the close time as then known; when it fires it recomputes
  the close time under the lock and closes the period if that has passed, else re-arms for it. A
  drop costs no timer reset, only the lock and a map write. Each period carries a sequence number
  and the timer is armed for one; a timer that fires for a period already closed (by `Close`, or a
  previous firing) and finds a newer period open does nothing to it, so a stale timer never closes
  a reopened period early. Times come from `Now`; the timer from the runtime, as `actionq`'s pause
  does (synctest makes both one clock in tests).
- **Dedupe and bounds.** Subjects are held in a map from ID to the order first dropped, at most
  **10 000**; a report sorts them by that order and lists the first **100**. Past 10 000 a new
  subject is not stored and `Capped` is set (for the rest of the period, since a forgotten slot
  doesn't tell whether the unstored one came back). `Forget` deletes a held subject; a period
  whose subjects were all forgotten still reports, with none (the module posts nothing for it, B).
  Why distinct members rather than units: in G9c's measured raid, 526 protected units were dropped
  for about 175 raiders (each raider's later messages retry the ban once its claim is released);
  "and 426 more" would be wrong by a factor of five. A subject dropped in two periods is listed in
  both.
- **Memory.** One open period holds at most 10 000 entries in a `map[snowflake.ID]uint32`, about
  300 KiB in Go's maps, plus a few kinds; the Done caps it at 512 KiB. A closed period's map is
  handed to the report and replaced, not kept.
- `OnClose` runs on the timer's goroutine without the lock; it must not block (§1's rule: it may
  only enqueue). A panic in it is recovered and logged (`drop report panicked`), so a module's bug
  can't kill the process from a timer.

**`logpost` gains `Post.First`** (G5a; an ADR 0003 §3 amendment and the package doc). A drop
notice at shutdown is enqueued last of all: after the cut, after the cancelled items' bookkeeping has
posted their alerts. In a ban raid the mod-log channel runs near its rate (case posts carry
`OnPosted`, so each is its own message, at the ban bucket's ~1 a second), and `logpost.Close`'s 5 s
sends only a handful of messages at a channel's rate limit (about 5 per 5 s in practice; Discord
doesn't document it): behind even a short backlog the notice would be discarded, in exactly the
case it exists for.

- `First` queues the post **ahead of the channel's waiting posts**, behind the message being sent
  and behind earlier `First` posts (FIFO among them). It is never coalesced (`coalescable` is false
  for it).
- It is admitted **past the count and byte bounds**, up to **4** waiting `First` posts per channel;
  a fifth is dropped with its own reason, **`first lane full`** (counted, warned), so it doesn't
  read as an ordinary full queue. The lane's extra memory is at most 4 posts of ~5 KiB per channel.
  Four covers today's writers to the mod-log channel at shutdown (anti-spam's notice, `modlog`'s);
  a coming queue that reports to the same channel (tags, sticky) revisits the number in its slice.
- **Only drop-notice code sets it**, enforced by a test that scans the module's Go files for
  `First:` and `.First =` outside `logpost` and an allow-list (anti-spam's and `modlog`'s notice
  files); a new writer is a reviewed change to that list.
- Trade-off, stated: at shutdown the notice goes before the cancelled items' alerts, which may be
  discarded at `logpost`'s deadline in its place. The notice names every member left; an alert
  gives one action's detail. `Enqueue` still never blocks.

#### B. The action queues (G5b: G5, and G17 for `queue full` and `queue bytes full`)

**Who is captured, and where.** `actionq.Item` gains

```go
	// Subject is whom the item acts for, reported to Config.Report when the item is dropped and
	// not Low; 0 is not reported.
	Subject snowflake.ID
```

and `Config` gains

```go
	// Report, if set, gets the subjects of protected items the queue dropped: when a period of
	// drops at a bound closes, and once at the end of Drain. Called without the queue's lock; it
	// must not block (Drain calls it synchronously). nil records nothing.
	Report func(ctx context.Context, r DropReport)
```

```go
// DropReport is one notice: Full for drops at queue full or queue bytes full, Shutdown for
// drops by Drain. Outside Drain only Full is set.
type DropReport struct {
	Full, Shutdown dropnote.Report
}
```

- **Why a field and not the module's `Drop`.** `Drop` doesn't know why it runs (a full queue or
  shutdown), runs for low items too, and returns units, not members; capturing there would mean
  every module writing its own bounded set, period and timer. **Why not `Key`**: it is the ordering
  key, a channel for `github` and for the coming tags and sticky queues; `Subject` is explicit and
  opt-in, and for anti-spam it equals `Key`. `actionq` gains the `dropnote` import (depguard
  `actionq-imports`), nothing Discord-specific.
- **What is recorded.** When `Report` is set, an item that is **not `Low`** with a nonzero
  `Subject` is noted where it is dropped, after its `Drop` ran: at `Enqueue` with reason `queue full`
  or `queue bytes full` into the queue's **full** period (kind = the reason; its `Hold` is
  `Config.Global.Until`, below, and unset when `Global` is nil); at `Enqueue` after close, in `runOne` for an item whose context
  ended before it started, and in `dropShutdown` (the cut and the pause at `Drain`) into its
  **shutdown** period (kind `shutdown`, no `OnClose`: only `Drain` closes it). `low-priority share
  full` never reaches a protected item; a refused `Charge` has no item and so no subject (anti-spam's
  charges are all low).
- **Members admitted again are taken off.** When `Enqueue` admits a non-`Low` item with a nonzero
  `Subject`, the queue calls the full period's `Forget(subject)`: a later offence by the same member
  was queued, so the dropped action is no longer the only one for them. No cache read: admission is
  the queue's own fact. The admitted item may still fail or be dropped at shutdown (then it is in
  the shutdown list), so the post never claims the members are unhandled, only that an action for
  each was dropped (below). The shutdown period is not touched: nothing is admitted after close.
- **No report while a global reset pauses the queue.** The full period's `Hold` returns
  `Config.Global.Until()`, so a period whose quiet minute passes during a pause stays open until
  the reset passes, and the timer re-arms for it. During the pause the items that do get in are
  waiting, not acting, and the post's own send would wait on the same reset in `logpost`; after it,
  members who offend again are admitted and forgotten. Bounded: `restlimit` clamps a reset to 10
  minutes, and a period's memory to its 10 000 entries however long it stays open.
- **When it is reported.** A full period that closes while the queue runs calls `Report` with
  `Full` set, on the period's goroutine, with the job's context without its cancellation
  (`context.Background()` before the job started). **`Drain` closes both periods at its end**,
  after its last drop and after its workers have returned, and calls `Report` once with whatever
  they hold, on `context.WithoutCancel(ctx)`, **before it returns**: `logpost.Enqueue` refuses a
  cancelled context, and `Drain`'s own may have ended. Closing the full period at the end, not when
  `Drain` begins, catches a bound drop whose refusal was decided before `closed` was set but noted
  after (`Enqueue` releases the lock between `refusedLocked` and `dropLocked`). A full period that
  the timer closes during `Drain` reports on its own, and `Drain`'s report holds only what came
  after: each drop is in exactly one report. Nothing recorded, no call. A blocking `Report` stalls
  `Drain`, which the host gives up on 500 ms past its deadline, naming it.
- **A drop after `Drain` reported** (an `Enqueue` after `Drain` returned: a handler the host gave up on
  after a missed deadline can still enqueue) is not noted: the queue logs it at warn, `action dropped after
  drop report`, with `key`, `subject` and `reason`, besides counting it as today.
- **Items cancelled at the cut are not listed.** They ran: their Discord call may or may not have
  landed, and each already gets its own alert from its bookkeeping (`failed`, the error). At most
  `Workers` (4) of them.
- **`github`'s reply queue sets no `Subject` and no `Report`.** Its items aren't `Low`, so `actionq`
  counts their drops as protected (the queue's admission sense) and Health reads `dropping protected
  actions` for it; but a dropped reply is one unanswered `#123`, nothing staff should act on. No
  notice. (The wording quirk is not this amendment's.)

**Anti-spam.** `queueHoneypot` and `queueDuplicates` set `Subject: user` (the same member as `Key`);
`deletes` sets none (low, and a dropped delete leaves one message, mostly removed by the ban).
`Config.Report` is the module's `reportDropped`, which:

- logs at warn, every time and first, a line per part with subjects: `members with dropped
  actions`, `reason` (`queue full`/`queue bytes full`, or `shutdown`), `members` (`Distinct`, with
  `+` when `Capped`), `ids` (the listed IDs, space-separated), `since`, `last`. The operator log is
  the record that survives every failure below;
- reads `shared.Logs.Mod` **at post time**; zero posts nothing;
- enqueues **one post** with one embed per part that still has subjects (`Full`, then
  `Shutdown`; none, no post), `Content` empty, `AllowedMentions` set to the empty value, and
  `First` set.

**The post.**

- Title, per embed: `msgDroppedTitle(n)`, `{n, plural, one {Actions dropped for # member} other
  {Actions dropped for # members}}` (n = `Distinct`).
- First line, per part: `msgDroppedFull(since, last)`, `Anti-spam's queue was full from {since} to
  {last}. An action for each member below was dropped; they may still be in the server.`, or
  `msgDroppedShutdown()`, `The bot shut down with these actions waiting. An action for each member
  below was dropped; they may still be in the server.` `{since}` and `{last}` are Discord timestamp
  markup (`<t:…:f>`) passed as strings (ADR 0007 §4: `<…>` is literal text, and times are never
  formatted inside a message).
- The wording is true in every case: a member who was banned by hand, left, or was acted on by a
  later item that failed is still a member an action was dropped for; and in shadow mode, where a
  dropped item would only have recorded the detection, "an action was dropped" stays right. The post
  doesn't name the action (ban, softban, timeout): an action reads its settings when it runs (§8).
- The IDs, as text, one per line, in a code block built in code (no message: IDs and markup aren't
  translated). Never `<@id>`: a mention would render a name but is what decision 2 rules out.
- When `Distinct` exceeds the listed: `msgDroppedMore(n)`, `{n, plural, one {…and # more} other
  {…and # more}}`, or with `Capped` `msgDroppedMoreThan(n)`, `{n, plural, one {…and more than #
  more} other {…and more than # more}}`.
- Size: 100 IDs of at most 20 digits and their newlines are 2100 characters; an embed's text stays
  under ~2500 of the description's 4096, two embeds under ~5000 of a message's 6000 (Done, also in
  `en-XA`).
- i18n: the messages go into `locales/en/antispam.json` (a new namespace file, owner
  `internal/antispam`) with `i18ngen` accessors, rendered with `.English()` until `i18n-bot` gives
  the module `ForServer()`; then the server locale, like every mod-log post (ADR 0007 §2).

**Hard cases.**

- **A raid of 1000 at 50 000 members** (G9c's measured shape: two repeats each at 523 KiB). Bans
  drop at `queue bytes full` from about 47 s for ~175 raiders, 526 units. A raider whose later
  message is admitted (a slot freed by a finished ban) is forgotten; the rest stay. About a minute
  after the last drop the period closes and one post lists up to 100 of those left with `…and N
  more` (measured at implementation, `TestRaidBytes`: 175 raiders left of 525 units), sent as the mod-log channel's next message, ahead of any alerts waiting there, while the
  ban backlog runs on for its ~16 minutes. The warn line carries the IDs and the count. A raid of
  20 000 distinct raiders caps the map at 10 000 (~300 KiB) and reads `…and more than N more`.
- **A raid that keeps dropping for half an hour.** The first report comes after the first quiet
  minute or 10 minutes of drops; later ones every 10 minutes at the soonest, each with the members
  dropped since and not admitted again. At most 6 an hour.
- **A Discord outage holding REST.** A 5xx outage fails items fast and frees slots only until the
  routes pause (G3b): after 5 transient failures in a row on a route its items are held, filling
  the queue, and later items drop at the bound; the period's hold then also covers an open route
  and a running probe, at most 10 minutes after the route first opened, so the post goes out once
  Discord answers again or by that tenth minute (corrected by G3b; this read "few or no bound
  drops"). A hung REST (each call up to the 20 s HTTP timeout) fills the queue, bound drops open a
  period, its post is queued `First` and fails when `logpost` sends it (`Failed messages`); the
  warn line has the IDs. **A global reset** (slice 5b's pause) fills the queue too, but the period
  holds until the reset passes (at most 10 minutes per reset), so the post is made when its send
  can go out; members who offend again after the pause are admitted and forgotten first. No retry:
  `logpost` doesn't retry (§4).
- **Shutdown at the 22 s budget.** No new step and no new budget (§6's table is unchanged):
  building the report and the post is microseconds inside `Drain`, which already returns by the
  deadline. The gateway closes (5 s); the host's 10 s run the shards, then `Drain` cuts at `deadline
  − min(5 s, remaining/2)`, drops what waits (noted), lets bookkeeping run to the deadline, closes
  both periods, calls `Report` and returns; `logpost.Close` (5 s) sends the `First` notice right after
  the message in flight, so it goes out unless REST fails or the channel's bucket reset lies past
  `Close`'s deadline (then `restlimit` or disgo returns `DeadlineExceeded` unsent and it is
  discarded, counted). The 10-minute spacing doesn't apply: `Close` ignores it. **With the host's
  deadline missed** (shards stuck on a hung database), `Drain` runs with no time: everything waiting
  is dropped at once, and the notice is still enqueued (on a context without cancellation) and sent
  in `logpost`'s 5 s, since REST is usually fine when the database hangs. **With a global reset
  pending at `Drain`**, the waiting items are dropped and listed, but the notice's send waits on the
  same reset and is discarded unless the reset ends inside `Close`'s 5 s: lost, the warn line only.
  A `Drainer` given up on as stuck never reaches `Report`: no notice, and the host's error names it.
- **Shutdown because the gateway or REST is down.** The bot stops only on a signal; an orchestrator
  restarting it during an outage gets the same path. A gateway-only outage leaves REST working: the
  notice goes out. With REST or the network down, **the notice is lost**: `logpost` fails or
  discards it, counted, and only the warn line keeps the IDs. An OOM kill or SIGKILL runs no
  `Drain`: no notice and no warn line, and the queue's contents are gone (§8).
- **The mod-log channel unset or unwritable.** Unset: no post, the warn line only. Unwritable
  (deleted, or Send Messages or Embed Links missing): `logpost` fails the send, counted in `Failed
  messages` and Degraded `last message failed`; ADR 0009's permissions row names a missing
  permission. The channel is read at post time, so a channel set during the period gets the post.
- **`logpost` full or dropping.** `First` posts pass the channel's bounds (up to 4 waiting), so a
  full mod-log queue doesn't drop the notice. A fifth waiting `First` post (`first lane full`), a
  cancelled context or a closed `Poster` drops it, counted in `Dropped posts` and warned; none
  happens on these paths (the report's context is never cancelled, and `Drain` runs before `Close`).
- **A restart loop.** Queues live in memory: each process reports only what it dropped itself, so a
  restart posts at most one shutdown notice, and none when nothing was dropped (the common case: the
  queue drains within the budget). A loop during a raid posts once per restart, each listing the
  members that process dropped; the same IDs recur only if those members offended again and were
  dropped again, which staff should hear. The 10-minute spacing is per process, so it doesn't hold
  across restarts; compose's restart backoff bounds the rate. Deduping across restarts would need a
  database row and would hide new drops; rejected.

#### C. The host's protected events (G17)

**What the notice lists.** The host's protected drops are events, not members: message deletes,
bulk deletes, member joins, leaves and updates, audit-log entries (and `cmdsync`'s guild events). A
dropped delete costs a delete log, a dropped leave a leave log and a member history row, a dropped
audit entry a mod action's log and name. The keys don't make a member list: `modlog` keys deletes by
channel and member and audit events by user, so a list of keys would mix channels and users, and an
audit entry's target isn't always a member. What staff can act on is **what was missed and when**:
Discord's own audit log for that span has the bans, kicks and role changes, and `/status` shows the
counts. So the notice lists **the dropped protected events per type, with the span**, and no IDs.

- **Recording.** Each owner whose module implements the new capability gets one `dropnote.Period`
  (subjects 0, kind = the event's name from `supportedEvents`, no `Hold`); `push`, on a protected
  drop, calls `Note(name, 1, 0)` after `counters.drop`. Content drops are not noted (they cost a
  cache row, not moderation). That puts one more lock and map increment on the gateway loop, only
  on the drop path; the Done benchmarks it under 1 µs. Owners without the capability (the chain,
  which takes only content; `cmdsync`, whose guild events matter to nobody in the mod log) record
  nothing. Reports are spaced 10 minutes apart like the queue's.
- **Events discarded at shutdown**, consistent with B listing what shutdown dropped: when the host
  misses its deadline it discards what its shards still hold, counted per owner (`discarded`). A
  shard item is a closure and its size, with no class or type, so the discard can't say which were
  protected or what they were, and adding both to every queued event would cost a field per event
  for a case that needs a handler hung past the host's 10 s. So the shutdown notice carries the
  owner's discard count as one untyped line.
- **The capability** (`core`; an ADR 0003 amendment):

  ```go
  // DropObserver is told when the host dropped protected events meant for it (ADR 0014 G17):
  // once per period of drops, from a goroutine of the host's, never the gateway loop, and once
  // at shutdown. Like a handler it may only hand work off (§1).
  type DropObserver interface {
  	EventsDropped(ctx context.Context, d EventDrops)
  }

  type EventDrops struct {
  	Since, Last time.Time
  	Events      map[string]int64 // supportedEvents name → protected events dropped
  	Discarded   int64            // at shutdown only: events of any type discarded unhandled
  }
  ```

  The host calls it under `recover` (a panic logged, `drop notice panicked`) on
  `context.WithoutCancel(h.base)`. The host stays infrastructure: it neither reads settings nor
  imports `logpost` (ADR 0003).
- **Shutdown.** After its shards have returned (or been discarded at the deadline) and **before**
  `Drain`, `Shutdown` closes each observing owner's period and calls the observer synchronously
  with what it holds and the discard count, if either is nonzero, so the notice is in `logpost`
  before it closes. Microseconds; no budget row. **A blocking observer stalls `Shutdown` before
  `Drain`** and so every queue's drain: the rule above forbids it, `modlog`'s seam test pins that
  `EventsDropped` makes no REST call, and its body is a settings read and an enqueue.
- **`modlog` implements it.** `EventsDropped` reads `shared.Logs.Mod` and enqueues one `First`
  post: title `msgMissedTitle(n)`, `{n, plural, one {# event missed} other {# events missed}}`,
  n being the sum of the per-type counts only (held at the largest int64; `Discarded` is untyped
  and a lower bound, so it stays on its own line), or with no typed count (a discard-only
  notice) `msgMissedTitleShutdown()`, `Events missed at shutdown` (settled at implementation);
  first line, omitted when only `Discarded` is set (no span), `msgMissedSpan(since, last)`, `The bot couldn't keep up from {since} to {last}: these
  events are not in the logs. The server's audit log has the moderation actions of that time.`
  (`<t:…:f>` markup); then a line per type with a nonzero count, `msgMissedEvent(event, n)`, a
  `select` over the event names (`GuildMessageDelete` → `Message deletions`,
  `GuildMessageDeleteBulk` → `Bulk deletions`, `GuildMemberJoin` → `Member joins`,
  `GuildMemberLeave` → `Member leaves`, `GuildMemberUpdate` → `Member updates`,
  `GuildAuditLogEntryCreate` → `Audit log entries`, other → the name) and the count; at shutdown,
  `msgMissedDiscarded(n)`, `{n, plural, one {at least # event of any kind not handled at shutdown}
  other {at least # events of any kind not handled at shutdown}}` (a lower bound: shards coming free
  after the call keep discarding). The G17 Done covers a discard-only notice. Messages in `locales/en/modlog.json` (a new
  namespace file), English until `i18n-bot`. `AllowedMentions` empty, `Content` empty. It also logs
  at warn: `events missed`, `since`, `last`, `discarded`, and one attribute per event name with its
  count, grouped under `events` so a name can't collide with the others (settled at implementation).

**Hard cases.**

- **A raid at full speed.** G9 keeps protected events in the reserve, so `modlog` drops them only
  when a shard's reserve is full too: in practice under a database outage. When it happens, one post
  per period, at least 10 minutes apart, with at most six lines.
- **A database outage.** Handlers return at `db.Bound`'s 2 s, shards fill, and past the reserve
  protected events drop. The notice goes out (REST is up) and says which logs are missing for the
  span; the logs themselves are lost, as G9 states. A shutdown during it may also discard events,
  counted in the shutdown notice's untyped line.
- **A Discord outage.** No events arrive while the gateway is down; after a resume burst, any
  protected drops are noticed as above. Under a REST outage the post fails like any other, counted;
  the warn line keeps the counts.
- **The mod-log channel unset or unwritable, `logpost` full, a restart loop**: as in B.

#### Memory rows for §7

| Structure | Bound | Worst case (estimate) |
|---|---|---|
| Drop notices (`dropnote`): anti-spam's full and shutdown periods; one per observing owner in the host (`modlog`) | 10 000 subjects a period (100 listed), counts per kind; the host's periods hold counts only | ≤ 1 MiB (two periods ≤ 512 KiB each, measured in Done); ~0 normally |
| `logpost`: the `First` lane | 4 waiting posts per channel past its bounds, ~5 KiB each | < 128 KiB over 5 channels |

The total rises by about 1 MiB: **~994–1044 MiB** at every bound full, under `GOMEMLIMIT`
(1200 MiB) by 156–206 MiB.

#### What it changes, per module

- `dropnote` (new, G5a): `Period`, `Options`, `Report`.
- `logpost` (G5a): `Post.First`, its lane and the `first lane full` reason. No behaviour change for
  posts without it.
- `actionq` (G5b): `Item.Subject`, `Config.Report`, `DropReport`; the two periods, `Forget` on
  admission, `Hold` from `Config.Global`; `Drain` closes them and calls `Report` before returning;
  the warn line for a drop after the report. Admission, counts, warnings, health and the cut are
  unchanged.
- `antispam` (G5b): `Subject` on `honeypot` and `duplicates`; `reportDropped` (the warn line and the
  post); `locales/en/antispam.json`.
- `core` (G17): `DropObserver`, `EventDrops`.
- `host` (G17): a period per observing owner, `Note` on protected drops, the observer called at
  shutdown before `Drain` with the discard count.
- `modlog` (G17): `EventsDropped`, its post and warn line; `locales/en/modlog.json`.
- `github`, `cmdsync`, the chain: nothing.

#### Done

Slice G5a (`dropnote`, `logpost`), behaviour-neutral (nothing sets `First` or builds a `Period`
yet):

- `dropnote`, in a synctest bubble: a period opens on the first `Note` and reports once a minute
  after the last; drops 50 s apart keep it open until the 10-minute cap; **drops 61 s apart for an
  hour give a report at the first quiet minute and then at least 10 minutes apart, at most 6 in the
  hour, every drop in exactly one report**; a `Hold` in the future keeps a period open past its
  quiet minute and the timer re-arms for it; subjects deduplicated, listed in first-drop order, the
  first 100 kept, `Distinct` exact to 10 000 and `Capped` past it; `Forget` removes a held subject
  (the 101st then listed), a period whose subjects were all forgotten reports none with its units;
  `Units` per kind, subject 0 counted there only; `Close` returns the open report regardless of
  spacing and `Hold`, and its timer then reports nothing; **after `Close` and a new `Note`, the old
  period's timer firing doesn't close the new period early**; `Close` with none open returns false;
  a race test of `Note`, `Forget`, the timer and `Close` reporting each period exactly once
  (`-race`); a panicking `OnClose` recovered and logged; heap of a period at 10 000 subjects
  ≤ 512 KiB.
- `logpost`: a `First` post goes ahead of waiting posts, behind the one in flight and behind earlier
  `First` posts; never coalesced; admitted with the channel at 1000 posts and at 16 MiB, up to 4
  waiting, the fifth dropped with reason `first lane full`; the allow-list test (only `logpost` and
  the listed notice files set `First`); every existing `logpost` test passes unchanged.
- Docs: the `logpost` package doc and an ADR 0003 §3 amendment (`First`, its bound, who may set it);
  `architecture.md` (the `dropnote` row, `logpost`'s row, the memory table and total); CI green.

Slice G5b (`actionq`, `antispam`), after G5a:

- `actionq`, in a synctest bubble (the period timers run on the runtime clock): a protected item
  with a `Subject` dropped at `queue full` and at `queue bytes full` is reported in `Full` once its
  period closes; a `Low` item, a refused `Charge`, an item without `Subject`, and any item with
  `Report` nil are not; a dropped subject whose later item is admitted is not reported; with a fake
  `GlobalLimit` pending, the full period stays open past its quiet minute and reports after the
  reset passes; `shutdown` drops from the cut, from the pause at `Drain`, from `runOne` after the
  context ended and from `Enqueue` after close are reported in `Shutdown`; `Drain` closes both
  periods at its end and calls `Report` once, after its last drop and before it returns, on a
  context that isn't cancelled even when `Drain`'s has ended; a bound drop whose refusal raced
  `Drain`'s start (refusal decided, lock released, `closed` set, then noted) is in `Drain`'s report;
  **the full period's timer firing during `Drain` reports each subject once**, in either the timer's
  report or `Drain`'s; no call when nothing was recorded; a drop after `Drain` reported logs `action
  dropped after drop report` and calls nothing; items cancelled at the cut are not listed; `Drain`
  still returns by its deadline; every existing `actionq` test passes unchanged.
- `antispam`: `honeypot` and `duplicates` items carry the member as `Subject`, `deletes` none; a
  report posts one `First` message to `shared.Logs.Mod` read at post time, embeds only, `Content`
  empty, `AllowedMentions` empty, no `<@` anywhere, the IDs one per line in a code block, at most
  100, `…and N more` and the capped form; both parts as two embeds at shutdown, a part with no
  subjects left omitted and no post when neither has any; `Logs.Mod` zero posts nothing and still
  logs the warn line with the IDs; the worst case (100 IDs of 20 digits, both parts, also rendered
  in `en-XA`) under 4096 characters an embed and 6000 a message; G9c's raid test at 523 KiB with two
  repeats extended: one post after the period closes, `Distinct` equal to the raiders dropped and
  not admitted again (not the 526 units); `TestShutdownAbandons` extended: the notice is in
  `logpost` when `Drain` returns, and with a fake channel sending one message a second and 50 posts
  waiting, `logpost.Close` sends it as the first message after the one in flight; the seam test
  unchanged (the report path makes no REST call).
- Docs: `antispam.md` *Action queue* (what staff get, when, and when it is lost) and *Failure
  behaviour*; `logging.md` (the post's shape, the `members with dropped actions` and `action dropped
  after drop report` warn lines); `architecture.md` (`actionq`'s row); an ADR 0008 amendment
  (anti-spam's notices); the §9 checklist in `development.md` gains "a drop that leaves moderation
  undone names its subject (`Item.Subject`)"; `configuration.md` unchanged (no setting); CI green.

Slice G17 (`core`, `host`, `modlog`), after G5a:

- `host`, in a synctest bubble with a blocking handler: protected drops for an owner implementing
  `DropObserver` are reported per period with per-type counts and the span, at least 10 minutes
  apart; content drops are not; an owner without the capability records nothing; the observer runs
  on a goroutine other than the gateway loop; `Shutdown` closes open periods and calls observers
  after the shards and before `Drain` (ordering checked against a `Drainer`), with the discard count
  after a missed deadline and not at all when there is nothing; a panicking observer is recovered
  and logged; a benchmark of the protected drop path with the period stays under 1 µs; every
  existing host test passes unchanged.
- `modlog`: `EventsDropped` posts one `First` message to `shared.Logs.Mod`, embeds only, no
  mentions, a line per nonzero type, the span, the discard line at shutdown; `Logs.Mod` zero posts
  nothing and still logs; its seam test covers `EventsDropped` under `Forbid` (no REST).
- Docs: `logging.md` (the notice, the `events missed` warn line), `architecture.md` (host and `core`
  rows), an ADR 0003 amendment (`core.DropObserver`; §2's drop accounting); CI green.

### G15 `typed-nil`: a nil `*rest.Error` in a chain read as an empty one (Accepted 2026-12-13)

**Today.** `Classify` and `UnknownReference` take a `*rest.Error` with `errors.As` and read its
fields. `errors.As` matches an error interface holding a nil `*rest.Error` (a typed nil): it
returns true and sets the target to nil, so the next field read panics. `MissingPermissions` and
`UnknownMember` go through `Classify` and panic with it. Checked with a throwaway test
(2026-12-13): all four panic on a bare typed nil, one wrapped by `fmt.Errorf("%w")`, one inside
`errors.Join`, and one returned through an `error` result.

**Where one comes from.** Never from disgo v0.20.0: `rest.Client.Do` returns `newError(...)`, always
a non-nil pointer, or a fresh `fmt.Errorf`. A real disgo client against an `httptest` server gave a
non-nil `*rest.Error` for 400, an empty 404, an HTML 403, a 429 after its retries and a 502, and no
`*rest.Error` for a bad 2xx body, a timeout, a dropped connection or a cancel. `restlimit` wraps only
the rate limiter, and its errors are fresh. The only source is our own code: a variable of type
`*rest.Error` (or a helper typed `*rest.Error`, like `discordtest`'s `notFound`) returned or wrapped
as an `error` while it is nil. No linter we run catches this: `nilnil` and `nilerr` look for other
patterns, and staticcheck SA4023 flags only a comparison with nil. So a typed nil is a programmer
error. Today none exists on `main`.

**Other typed nils.** It isn't just `*rest.Error`. The standard library's own chain walk panics on a
typed nil whose type has `Unwrap`: `Classify` on a nil `*url.Error`, `*net.OpError` or
`*json.UnmarshalTypeError` panics inside the chain walk of `Classify`'s first `errors.As`, before
reaching any field of ours; bare or wrapped. A nil `*json.SyntaxError` (no `Unwrap`) reads as
`Other` without a panic. A nil `net.Error` matches `errors.As` without a panic, but calling
`Timeout()` on it would panic (`modlog`'s attachment fetch calls it). `discorderr` can't make those
safe without recovering, and neither can any other `errors.Is` or `errors.As` caller.

**Options.**

1. **Read a typed nil as an empty `*rest.Error` (chosen):** `Kind` `Other`, status 0, code 0, the
   same as today's row for a `*rest.Error` without a response; `UnknownReference` false. It is one
   nil check in each of the two functions.
2. **Skip it and classify the rest of the chain.** `errors.As` stops at the first match, so this
   needs a hand-written walk of `Unwrap() error` and `Unwrap() []error`. That is more code than the
   fix, it duplicates the standard library, and it buys nothing: a typed nil carries no information.
3. **Recover in `Classify`** and return `Other`. It would cover the standard-library typed nils too,
   but it also hides every other bug inside `Classify` and its helpers. Recovering is the runners'
   job (the host, `actionq`, `logpost`), not a leaf classifier's.
4. **Leave the panic** as the signal for a programmer error. Each caller already runs under a
   recover (`host.run`, `actionq.runOne`), so the process survives, but the panic skips the caller's
   bookkeeping. Anti-spam then writes no hit row, sends no alert and doesn't delete the app's message
   (the deferred `release` does give the claim back). Extrepos doesn't record the attempt, so the row
   gets no backoff and panics again on every send run. A reply is lost without its warning.

**Decision: option 1, `Other`.** It is a programmer error, and `Other` is the class that assumes
nothing. A typed nil is most often a success returned through a nil pointer, so the call probably
took effect; `Other` says so.

- Not `Refused`: that class keeps anti-spam's claim and says that the same call would fail again.
  Nothing of the kind is known.
- Not `Transient`: a bug doesn't go away; `Transient` would have the G3 pause and retries treat it
  as an outage.
- `Other` is "may have taken effect; don't count on a retry". Every caller already handles it,
  because a `*rest.Error` without a response reads the same way today.

`discorderr` then panics on no chain that the standard library's walk itself survives. That is the
most a classifier can promise. The standard-library typed nils above stay as they are (G20).

```go
var re *rest.Error
if errors.As(err, &re) {
	if re == nil { // a typed nil: our bug, read as an empty *rest.Error
		return Failure{Kind: Other}
	}
	…
}
```

**What it changes, per caller** (each of these panics today). A *bare* typed nil is the error itself;
a *wrapped* one sits under a `fmt.Errorf("…: %w")`, whose `Error()` prints `<nil>` because fmt
recovers.

| Caller | With a typed nil, after G15 |
|---|---|
| `antispam.refused`, honeypot ban | A wrapper returning a typed nil from `AddBan` most likely returns it bare, so the bare shape is the realistic one. Bare: `refused` reads false, then `honeypotOutcome.errText`'s `banErr.Error()` panics one line later, with the claim given back by the deferred release and no hit row, as today. Wrapped: false, the claim is given back as for a 5xx, the item fails and is counted, and the hit row and alert are written as for any failed ban |
| `antispam.refused`, duplicates timeout | Bare: a typed nil from `UpdateMember` panics in `dupTimeout`'s `err.Error()` before `refused` is reached, as today. Wrapped: false, and the claim is given back |
| `antispam.deleteChunk`: bulk delete | not refused: the chunk's error is returned, with no fallback to single deletes |
| `antispam.memberNow`: `UnknownMember` | false: the fetch error is returned and the action does nothing (fail closed), not `Gone` |
| `extrepos.classifySend` | `errors.As(err, new(*rest.Error))` still matches, then `Classify` gives `Other`: reason `HTTP 0`, not ambiguous, not invalid. The row waits on the channel backoff (1 min doubling to 1 h) with a `post waiting` warning, like a `*rest.Error` without a response today. If the typed nil hid a success, the post exists and the row is sent again after 1 min, possibly past the nonce window: a duplicate post. Accepted: the same as the existing row for a `*rest.Error` without a response; changing `HTTP 0` to ambiguous is `classifySend`'s own gate |
| `github` replies' `send`: `UnknownReference`, `MissingPermissions` | both false: no retry without the reference and no pause. The error is returned (`send reply in …: <nil>`) and the worker logs it |

For anti-spam's ban and timeout, G15 changes only the wrapped shape; the bare shape is G20's.

Classification of real errors is unchanged: every existing row keeps its result.

**Not covered here: G20.** There are ten `errors.As(err, &re)` sites outside `discorderr` that read
the `*rest.Error`'s fields: `mod/members.go` (two), `logpost`, `cmdsync` (two), `cases/dm.go`,
`github/dismiss.go`, `antispam.go`'s unknown-message check, `people` and `dashboard/access.go`. Our
two calls of disgo's `rest.IsJSONErrorCode` (`people.go:300`, `binding/job.go:326`) and disgo's
`(*rest.Error).Is` panic on a typed nil too. Per-site nil checks can't close the class (`Error()`,
disgo's helpers and the standard library's walk stay unsafe). G20 does, at the source (done:
`internal/typednil`, §10). Nor are the 20 non-test functions returning `*webapi.Error`
(`dashboard` 14, `modlog/pages.go` 3, `mod/section.go` 3). G20 found 8 of them, leaf constructors,
returned as `error`: they now return `error`. The 12 of the dashboard's access gate, whose
callers compare the refusal with nil and never convert it, are exempt from G20's result rule
(enforced by `cmd/handlercheck`'s list); converting an unchecked one is still flagged.

**Hard cases.**

- *A raid* (bans at about one a second, thousands queued). disgo produces no typed nil, so nothing
  changes. A wrapper of ours returning a bare typed nil on every ban still panics per item in
  `errText` (claim given back, no hit row, `action panicked`), as today; only a wrapped one fails as
  `Other` with its rows written.
- *An outage* (5xx, timeouts, dropped connections). These are never typed nils, and their rows are
  unchanged: `ServerError`, `Timeout` and `Network` keep their meaning for the G3 pause.
- *Shutdown.* `Cancelled` is unchanged. A chain holding both a typed nil and `context.Canceled`
  reads as `Other`, not `Cancelled`, because the `*rest.Error` is read first. That is today's order
  for a real `*rest.Error`, and `actionq` decides `shutdown` drops from the context, not from the
  class. No step of the 10 s budget changes.
- *50 000 members, 100 000 messages a day.* `Classify` runs only on a failed call, never per message,
  and the change adds one pointer comparison to it. No difference.

**Memory.** None: no structure, no §7 row.

**Done.** One commit:

- `discorderr`: `TestClassify` gains rows for a bare typed nil, one wrapped with `%w` and one joined
  with `context.DeadlineExceeded`, all `{Other, 0, 0}`; a new `TestTypedNilFailure` checks
  `Definite` and `Transient` false for each, and `MissingPermissions` and `UnknownMember` false;
  `TestUnknownReference` gains the same three rows, false. A new `TestTypedNilStdlibLimit` asserts,
  with `recover`, that `Classify` on a wrapped nil `*url.Error` still panics (the documented limit,
  G20's). Every existing row is unchanged.
- `antispam`: `TestRefused` gains a row for a wrapped typed nil, false. New tests in
  `honeypot_test.go`, `duplicates_test.go` and `queue_test.go`:
  - `TestHoneypotBanTypedNil`: `AddBan` failing with a wrapped typed nil gives the claim back,
    writes the hit row with error text `…<nil>`, counts the failure, and logs no `action panicked`;
  - `TestHoneypotBanBareTypedNil` (the limit): `AddBan` failing with a bare typed nil gives the
    claim back, logs `action panicked` and writes no hit row;
  - `TestDuplicatesTimeoutTypedNil`: `UpdateMember` failing with a wrapped typed nil gives the
    claim back and counts the failure;
  - `TestDuplicatesTimeoutBareTypedNil` (the limit): `UpdateMember` failing with a bare typed nil
    gives the claim back and logs `action panicked`;
  - `TestBulkDeleteTypedNil`: `BulkDeleteMessages` failing with a wrapped typed nil returns one
    error and makes no single deletes.

  `TestUserInstalledApps` gains a case where `GetMember` fails with a wrapped typed nil: the action
  does nothing and the owner is not `Gone`.
- `extrepos`: `TestClassifySend` gains a row (reason `HTTP 0`, every flag false); a new
  `TestSendTypedNil` checks that the row is delayed by `chanWait(1)`, not resent at once.
- `github`: a new `TestReferencesTypedNil`: a reply send failing with a wrapped typed nil makes one
  `CreateMessage` call, no pause, and returns the error.
- `discordtest`: `notFound` returns `error`, not `*rest.Error`. `TestRestNotFound` passes unchanged.
- `msgfmt`: `parser.errorf` and `unsupported` return `error`, not `*Error`. Every call returns them
  straight into an `error` result, and `errors.As(err, &*msgfmt.Error)` keeps working, so no
  exemption is needed. The `msgfmt` tests pass unchanged.
- Docs:
  - the `discorderr` package doc and the `Other` comment ("a nil `*rest.Error` included");
  - §3's `Other` line;
  - the `discorderr` row in `architecture.md`;
  - a rule in `code-standard.md`: "never return, store or wrap a nil concrete error pointer as an
    `error`; functions return `error`, not `*T`; return a literal `nil`" (review; G20);
  - the *Failure classification* line of the checklist in `development.md` gains "a typed-nil
    `*rest.Error` reads as `Other`; never build one (code standard)";
  - §10's G15 entry rewritten to Accepted.

  CI green.

### G3 `transient-pause`: per-route pauses on transient Discord failures, and `MaxAge` expiry (Accepted 2026-12-13)

**Today.** A queue stops only for a global reset (slice 5b). Every other failure is the item's own:
a 5xx, a transport failure or a timeout fails the item, which logs it (`action failed`, or for a
member fetch the warning `app message sender unknown, not checked`), releases its claim and is gone,
and the next worker takes the next item and fails the same way. So a Discord outage burns the
backlog: every queued ban fails within seconds, each with its failed alert in `logpost`, and a
raider is acted on again only if they post again (§8 *A Discord 5xx outage for 5 minutes*). G2's
stalled member route cycles: each unresolved honeypot item holds a ban slot for its 5 s fetch and
gives up, its owner's next message queues another, and cached raiders' bans fall to ~0.53 a second
(`TestRaidStalledFetch`). Expiry exists only inside `github`'s items: `reply` and `hint` skip a job
older than `replyMaxAge` (1 min) when a worker reaches it, so a stale reply sits in its slot until
then, through a whole global pause.

The queue can't see why an item failed. `Run` returns a join of every call's error and the database
errors of its bookkeeping (`honeypot`, `deleteAll`), which `discorderr.Classify` must not be given
(§3); handled failures return nil (`unknownSender`, a refused delete); `github`'s items also make
GitHub lookups, which are not Discord's.

#### What counts as transient

A failure is counted per **Discord call**, not per item, by `discorderr.Classify` of that call's
error:

| Kind | Counts as | Why |
|---|---|---|
| `ServerError` (any status ≥ 500) | **transient failure** | Discord is failing; disgo doesn't retry it. |
| `Network` | **transient failure** | The connection failed (a refused dial, a reset, an unexpected EOF). |
| `Timeout` | **transient failure**, unless a global reset is pending when it is observed | A hung call (the HTTP client's 20 s timeout classifies as `Timeout`, not `Network`), or a route bucket's wait past the call's deadline (G2's 5 s fetch on a slow member bucket). A global reset's hold also ends in `DeadlineExceeded` (§3a); that one is `restlimit`'s, and the queue is paused for it anyway. |
| `RateLimited` (429 after disgo's retries) | **an answer**: resets the count | 429s are disgo's retries and `restlimit`'s resets (§3a); a 429 proves Discord is up. |
| `Refused` (any other 4xx) | **an answer**: resets the count | Discord said no; the same call fails again, but the route works. |
| `Cancelled` | ignored | Shutdown (`Drain`'s cut). |
| `Other` | ignored | Nothing known; neither proves Discord down nor up. |
| nil | **a success**: resets the count, closes a pause | |

Every observation made while `Config.Global.Until()` is pending is ignored: the queue is paused for
it, and what fails then fails against the reset. An observation made after the item's own context
(the one `Run` received) has ended is ignored: the item's minute or `Drain`'s cut ended it, and what
failed then says nothing about the route; a sub-deadline such as `memberNow`'s 5 s still counts.
Database errors, GitHub calls and anything else an item does are never observed.

#### Options

1. **One breaker per queue**, any Discord call's failure counting. Pros: one counter, no new item
   field. Cons: the failure domain is wrong both ways. During G2's member stall the cached bans
   between the fetches succeed and reset the count, so it never trips and the holds go on; when only
   unresolved items happen to run (3 ban slots on fetches, the fourth on an unresolved batch), it
   trips and stops the healthy ban route too.
2. **One breaker per `Class`** (the caps' classes). Cons: classes group by concurrency, not by what
   fails: an unresolved honeypot item is class `ban` (G2), and its fetch is the call that stalls.
3. **One breaker per route, named by the module (chosen).** A route is a group of the module's
   Discord calls that fail together (anti-spam: bans, timeouts, deletes, member fetches). Each call
   is observed under its route; an item lists the routes its outcome depends on and is held while
   any of them is paused. Pros: a member stall holds only items that fetch, a ban-route failure only
   bans; a Discord-wide outage trips every route an item uses. Cons: a new item field and one
   `Observe` per call site; a full outage loses `After` items per route instead of per queue
   (numbers below).
4. **A process-wide breaker in `restlimit`**, from the responses `Unlock` sees. Rejected: disgo
   calls `Unlock(endpoint, nil)` for a transport failure and a failed check alike, so `Network` and
   `Timeout` are invisible there; it would hold interactions and `logpost` too, whose failures are
   cheap and immediate; and a single stalled route would hold every call.
5. **Classify `Run`'s returned error** in `actionq`. Rejected: joins, database errors, GitHub
   errors and handled failures returning nil (above).
6. **Fail fast while a route is open** (calls refused at once) instead of holding. Rejected: the
   item is lost anyway and releases its claim; holding keeps it, which is the point.
7. **A failure rate over a window** (say half of the last 20 calls in a minute) instead of a run.
   Rejected: a partial outage of 30 % should not pause (70 % of bans land), and a run of `After`
   detects "nothing works" with one counter; a rate needs a sample floor, a window and a threshold
   to tune, and still trips on the same full outages.
8. **Synthetic probes** (a module-supplied cheap call per route) instead of item probes. Rejected
   for now: a call on another endpoint doesn't prove the route (a `GET` proves nothing about
   `PUT /bans`), and an idle paused route would send one forever; an item probe costs one item per
   failed probe (~62 an hour per route at the cap, below). Revisit if that cost shows.
9. **Retry the failed probe item.** Rejected: no retries (§4); an item's side effects may be
   partial (banned, then the case insert failed).

#### Decision: option 3

```go
// Route names a group of a module's Discord calls that fail together (one endpoint family).
type Route string

type PauseConfig struct {
	After  int           // transient failures in a row on one route that pause it; 0 never pauses
	Window time.Duration // a failure more than this after the route's previous one counts afresh
	First  time.Duration // the first pause of a route; doubled after each failed probe
	Max    time.Duration // the longest pause
}

type Config struct {
	// ...
	Pause  PauseConfig   // G3; the zero value never pauses
	MaxAge time.Duration // G3; an item waiting at least this long is expired, not run; 0 never expires
}

type Item struct {
	// ...
	// Routes are the routes Run's outcome depends on; the item is held while any is paused (G3).
	// Share one slice per combination: the queue never writes it.
	Routes []Route
}

// Observe records one Discord call's result under route, for the queue running the item ctx
// belongs to (ctx or one derived from it); a no-op outside an item. Never blocks.
func Observe(ctx context.Context, route Route, err error)
```

`actionq` gains `discorderr` in `actionq-imports` (§4 anticipated it). `Run`'s context carries the
queue and the running item as a context value; `Bookkeeping` keeps values, but nothing on it calls
Discord directly (alerts go through `logpost`). An `Observe` after its item finished is ignored. A
queue tracks at most 16 routes; a 17th name is logged at error once and ignored (routes are module
constants: anti-spam 4, `github` 1).

**Per route, three states.**

- **Closed.** Each transient failure adds one to the route's run; a failure more than `Window` after
  the route's previous failure starts a new run at 1; an answer or a success resets it to 0. The run
  reaching `After` **opens** the route for `First`. Observations come from concurrent workers, so
  "in a row" is the order they reach the queue's lock.
- **Open** until its pause ends: a waiting item whose `Routes` include the route is **held**: skipped
  and left ready, as a head of a class at its cap is (§4), so it keeps its place, its order within
  its key, its claim and its bytes. Other items run. Items already running are not interrupted.
  Workers with nothing to take wait until the earliest pause end, a change, or an expiry.
- **Probing** once the pause ends: the next item taken whose `Routes` include the route, held by no
  other open route and allowed by the caps, runs as the route's **probe**; one probe per route at a
  time, the route's other items held meanwhile. The probe's first non-ignored observation on the
  route decides: a success or an answer **closes** it (run 0, the pause back to `First`); a transient
  failure **reopens** it for twice the last pause, at most `Max`. A probe that finishes without a
  non-ignored observation on the route (it found nothing to do: shadow mode, the member cached since,
  the settings changed; or only ignored ones, such as `Other`) frees the probe; so does a probe that
  panics. The next such item then probes. An item may probe several routes at once.
- An observation on an open or probing route **from an item that isn't its probe** (a call outside
  its `Routes`: a duplicate run's deletes, a batch's unresolved delete, below) closes it on a success
  or an answer and changes nothing on a failure.
- **A late probe observation**, made after another item already closed the route, counts as an
  ordinary closed-state observation (a failure adds to the run, a success resets it); the probe slot
  was freed when the route closed.
- **After its probe failure reopened the route**, the item is no longer its probe: a later call of
  the same item that succeeds or is answered closes the route as any other item's would (a failure
  changes nothing). As built (G3b), `github`'s send relies on the related order: its first call
  refused for an unknown reference is an answer (closing a probing route, or resetting the run),
  and the retry is observed after it like any other call; so a run of such refusals with failing
  retries never pauses the route on its own, each refusal resetting the run.
- A global reset pending stops probes like everything else; route timers run on.

**The pause length.** `First` 5 s, doubling after each failed probe: 5, 10, 20, 40, then `Max` 60 s.
5 s lets a blip pass with one probe; the cap bounds both the delay after Discord returns (≤ 60 s,
plus the probe's own call) and the items probes cost in a long outage (~62 an hour per route). A
longer cap (5 min) costs 12 items an hour but up to 5 minutes of raid time after recovery, about 300
bans at the bucket's rate; a raid matters more than a dozen items.

**`After` and `Window`.** `After` 5, `Window` 1 min. At a partial 5xx rate *p*, a run of 5 starts
at a given call with probability (1 − *p*)·*p*⁵: at 30 %, one in ~590 calls, so a route busy at the
ban bucket's ~1 call a second trips about every 10 minutes and loses ~11 s to it (the 5 s pause and
a probe, 30 % of probes failing into 10 s and so on: 5 + 0.3·10 + 0.09·20 + 0.027·40 ≈ 11 s), ~2 %
of its time. `After` 3 would trip every ~53 calls and hold ~20 % of the time; `After` 8 loses three
more items per route at an outage's onset. `Window` keeps sporadic failures hours apart (a quiet
server's few actions a day) from adding up to a pause.

**`MaxAge` expiry.** A waiting item that has waited at least `MaxAge` (from `Enqueue`) is **expired**: never run,
its `Drop` called without the queue's lock, its bytes released.

- **When**: a worker taking an item checks the head first and expires stale heads until a fresh one
  (a key's items are in enqueue order, so its stale ones are a prefix); and while the workers wait
  (a global pause, every ready head held, or nothing to take), their wait also ends at the oldest
  waiting item's expiry, and a worker then expires every stale item. So a held or paused item frees
  its slot at `MaxAge`, not when the pause ends. `Drain` expires stale items too, before it drops
  the items a pause holds.
- **Counted apart from drops**: `Expired actions` (shown when `MaxAge` > 0), logged at info at most
  once a minute (`actions expired`, `expired`, `action` (the last one's name)), **not Degraded**:
  expiry is the module's chosen policy, and a pause that causes it already shows.
- **Noted for G5b**: an expired item that is not `Low` and has a `Subject` is noted into the full
  period with kind **`expired`**, so staff are told whose action expired, as for a drop at the bound.
  Anti-spam (`MaxAge` 0) never expires anything today; if decision 5 sets one, its notice gains a
  line for the `expired` part (`msgDroppedExpired`) in G3c. `github` sets no `Subject`.

**Health and logs.**

- Field `Paused routes` (when `Pause.After` > 0): `none`, or per paused route `<route> until <time>`
  or `<route> probing`, comma-separated, routes in name order.
- Degraded while any route is **open**, or **probing with items held or a probe running**:
  `paused: <routes> failing, <n> held, next try <time>` (`probing` instead of the time while every
  such route probes); after the global `paused: …` and before the drop and backlog texts. A probing
  route with no item waiting for it and no probe running (nothing has needed it since the pause
  ended) shows only in `Paused routes`, and the queue reads OK on its account.
- A route opening logs at warn `actions paused: transient failures`, `route`, `failures` (the run),
  `err` (the last error), `until`; a failed probe at info, `actions pause extended`, `route`,
  `tries`, `until`; closing at info, `actions resumed`, `route`, `paused_for`, `tries`, `held` (items
  held when it closed). At the 60 s cap an hour's outage is ~62 info lines per route, one warn.
- `Stats` gains `Expired` and `Routes` (each route's state and its observation counts per class),
  for tests.

**`Drain`.** As for the global pause, items held by an **open** route when `Drain` begins are
dropped at once, reason `shutdown` (claims released, counted, warned, in G5b's shutdown period):
they would only fail against a route that failed `After` times in a row. "Held by an open route"
means every waiting item whose `Routes` include an open route, wherever it stands in its key, not
only keys' heads; a later item of the same key that needs no open route stays and then runs in
order. A probing route's items probe and run as usual. A route opening during `Drain`, a failed probe
reopening it included, drops its held items once a worker comes back for them. `Drain`'s error names the causes: `routes paused (<routes>); <n> actions dropped`, joined
with `global rate limit` when both. No new step and no budget change (§6).

**G5b's notices.** The full period's `Hold` (G5b: `Config.Global.Until`) becomes the later of that
and the routes' hold. A route holds **while it is open, while items are held on it (open, or
probing with items waiting for the probe), and while its probe item is running**; an idle probing
route (no item waiting on it, no probe running) doesn't hold, so nothing holds forever, and a failed
probe holds again. A route's hold is the 10-minute cap below while items are held on it, so it runs
on unbroken from the pause's end until a worker takes the probe; otherwise its pause end while open
and the probe's start plus `Config.Timeout` while a probe runs (so a probe that closes the route
early can leave the report up to one item timeout late); **never later than 10 minutes after the
route first opened** (from closed), as
`restlimit` clamps a reset: a route open for an hour still lets the period report by its tenth
minute, and again every 10 minutes (dropnote's spacing).

- **No deadlock.** dropnote calls `Hold` under its period lock, and `noteLocked` calls `Period.Note`
  under `q.mu`, so `Hold` must never take `q.mu`. The latest open-route pause end is kept in an
  atomic the queue writes under its lock; `Hold` reads only that and `Global.Until()`, never `q.mu`.
  The atomic holds the computed hold (the later of the routes' holds, each already clamped), written
  at every route state change and whenever a paused route's waiting items go from none to some or
  back (a count per route the queue keeps under its lock). A hold that moved earlier (the route
  closed, its probe finished, its held items left) calls `Period.Recheck`, which re-arms the
  period's timer set for the later hold (a timer that has already fired is left alone: it reads
  the hold again and re-arms itself); `q.mu` before the period's lock, as `Note`.
- **Fixed in G3c: a G3b race.** As built in G3b, an open route's hold was its pause end and a
  probing route held only while its probe ran, so the hold lapsed at the pause's end until a worker
  took the probe; the period's timer, set for that same instant, then reported, and with every
  worker busy past the pause's end the gap was as long as their items. With anti-spam's short
  pauses the notice came at some pause end after its quiet minute (5 or 6 minutes into an outage,
  `TestRouteQueueFull`), not by the tenth. Since G3c, held items keep the hold to the cap, with no
  timestamp margin (`TestRouteHoldBusyWorkers`).
- **Why hold.** While a route is open the queue fills with held items and drops at its bound;
  holding the period lets members who offend again after recovery be admitted and forgotten first,
  as for the global pause, and in a Discord-wide outage the post's own send would fail.
- **The hold covers every drop in the full period**, also drops of items that don't use the paused
  route: the queue has one full period, not one per route. Accepted: during a pause most drops are
  caused by the held items filling the queue, the delay is bounded at 10 minutes, and per-route
  periods would split one raid's members over several posts.

**G9c's bounds.** The bounds are unchanged: held items stay charged and counted, so a long pause
fills the queue to its count or bytes and new items are dropped at the bound, as during a global
pause. Expired items release their bytes at `MaxAge`.

- **A new failure mode, accepted as a trade-off.** A global pause holds everything, so a full queue
  loses nothing that could have run. A route pause holds only one route's items, but they still
  take the shared slots and bytes: one paused route during a raid fills the queue with held items,
  after which `Low` deletes are refused from 500 items (`low-priority share full`) and every item
  from 1000 (`queue full`, or `queue bytes full`), items of healthy routes included. A raider's
  duplicate run is then dropped though its `timeout` route works. The alternatives were worse:
  expiring or evicting held items loses the work the pause keeps, and a share per route splits a
  bound sized for one raid. Dropped protected items are counted, warned and noted (G5b), so staff
  hear of them.

**Per queue.**

| | anti-spam | `github` (references, hints) |
|---|---|---|
| Routes, and the calls observed under each | `ban` (`AddBan`, `DeleteBan`), `timeout` (`UpdateMember`), `messages` (`DeleteMessage`, `BulkDeleteMessages`), `member` (`GetMember`) | `send` (`CreateMessage`, its retry without the reference included) |
| `Item.Routes` | `honeypot` [`ban`], `duplicates` [`timeout`], `deletes` [`messages`], each with `member` first when the sender (a batch: its first delete's) is unresolved | [`send`] |
| `Pause` | `After` 5, `Window` 1 min, `First` 5 s, `Max` 1 min | the same |
| `MaxAge` | **0 by default: nothing expires** (decision 5, pending the operator) | `replyMaxAge`, 1 min, moved from `reply` and `hint` into the queue |

- **Anti-spam's `MaxAge` is decision 5**, pending the operator, defaulting to 0 (never expire);
  the trade-offs are in the decision below. G3a and G3b don't depend on it: they give `actionq` the
  mechanism and `github` its 1 minute; G3c sets anti-spam's value.
- **Secondary calls are observed, not listed**: a honeypot item's delete of an app's message, a
  duplicate run's deletes. Listing them would hold a ban because deletes fail; observing them lets a
  success close the `messages` route early. A batch whose first delete was resolved but which later
  gained an unresolved one runs during a `member` pause and fetches: one extra probe, bounded by one
  batch per member.
- **Shadow mode**: items are held like any other although a shadow item makes no call (except an
  unresolved fetch); their shadow alerts come after the route recovers. Accepted: shadow mode is a
  trial, and the settings are read when the item runs (§8).
- `github` observes only `CreateMessage`; its GitHub lookups never. A held reply makes no GitHub
  lookup either (it isn't run), and expires at 1 min like today, now also while held or paused.

#### What staff and members see

- **Healthy Discord**: nothing changes. No route trips without 5 failures in a row; `github`'s
  replies run within seconds and never expire.
- **A Discord outage**: after a handful of failures per route, anti-spam stops sending. Queued bans,
  timeouts and deletes wait with their claims, so a raider's further honeypot messages are repeats
  (batched behind the ban), not new actions; no failed alerts pile up in the mod log. When Discord
  returns, within a minute the backlog runs in order. `/status` and the dashboard show Degraded
  `paused: ban, messages failing, 412 held, next try <time>`. References and hints stop sending and
  expire after a minute.
- **One route failing** (member fetches stall): only the items that need it wait; cached raiders are
  banned at the bucket's rate.
- **Shutdown during a pause**: held actions are dropped and their members listed in G5b's shutdown
  notice.

#### Hard cases

- **50 000 members, 100 000 messages a day** (~1.2 a second, peaks of 10). Anti-spam acts a few
  times an hour, `github` replies a few times a minute: each Discord call costs one `Observe` (a
  lock, a map lookup, under 1 µs). A sporadic 5xx is one failure followed by successes: no pause.
  `Window` keeps failures an hour apart from adding up.
- **A raid filling the queue, Discord healthy.** No transient failure, no pause: §8 unchanged. The
  ban bucket's wait (3 ban workers at ~1 a second, ~3 s) never reaches an item's minute, so no
  `Timeout` is observed; route 429s are answers.
- **A full Discord outage of 1 h, 5xx at once.** Per route, at most `After` + `Workers` − 1 = 8
  items fail at the onset (5 to trip, up to 3 already running), then probes at 5, 15, 35 and 75 s
  and every 60 s after: **~62 probe items an hour per route**. Anti-spam with items on all four
  routes loses at most ~280 items in the hour; in a raid, where items are bans, ~70. Without G3
  every item queued in that hour fails (each releasing its claim, so a raider is acted on again only
  if they post again), with a failed alert each. With G3 a raid of 1000 during the outage is held
  (at most 1000 items, 512 MiB; later ones dropped at the bound, the G5b notice held until the route
  closes or 10 minutes after it opened), and when Discord returns the next probe (≤ 60 s) succeeds and the backlog runs at the
  ban rate, ~17 minutes for 1000. **With hung connections** (the 20 s HTTP timeout, a `Timeout`) the
  onset takes ~40 s (5 bans × 20 s over 3 ban slots, two rounds) and each probe holds its worker 20 s, so probes come every
  ~80 s (~45 an hour). `github`: at most 5 failed replies (its replies are rare, so likely fewer
  before the run's `Window` lapses), then replies held and expired at 1 min, unsent and their limits
  given back.
- **A partial 5xx rate of 30 %.** Each failed item is lost as today (30 % of attempts). A busy route
  trips about every 10 minutes and spends ~11 s paused (above): ~2 % of its throughput, against
  the ~2–8 failed items per trip the pause doesn't save. At 50 % it trips every ~64 calls and holds
  ~30 % of the time; past ~80 % it behaves as a full outage, as it should. A rate trigger would never
  pause at 30 %, the same result, with more to tune.
- **Member-fetch stalls** (G2's raid: cached raiders and departed owners 50/50, `GetMember` hung).
  About 2.5 of the 3 ban slots are on 5 s fetches, so 5 timeouts arrive within ~10 s and the
  `member` route opens; up to 3 more fetches are in flight (the other ban slots, and an unresolved
  batch on the fourth worker): **≤ 8 give-ups** before the pause. Then
  unresolved items (and their batches, also listing `member`) are held with their claims, so a
  departed owner's further messages are repeats, not fresh 5 s holds; cached raiders' bans run on
  all 3 ban slots at the bucket's **~1 a second**, against G2's measured 0.53. Probes take one slot
  for 5 s at 5, 20, 45 s…, then once a minute. In G2's 30 s stall that is ~10 give-ups against the
  19 measured (with repeats); in an hour, ~62 more. When the route answers, the probe closes it and
  the held items fetch (10007) and ban in queue order.
- **One route paused during a raid** (G9c's trade-off). The `ban` route is open and 1000 honeypot
  items are held (or 512 MiB of them). A raider's duplicate run is refused at `queue full` though the
  `timeout` route works, its claim released, counted as a protected drop, noted into the full period
  (held until the `ban` route stops holding, at most 10 minutes after it opened); deletes were
  already refused from 500 items at `low-priority share full`. The queue frees slots only as the
  `ban` route recovers or `Drain` drops the held items. Before G3 the same outage would have failed
  the 1000 bans within seconds, freeing the slots and losing the bans.
- **A slow member bucket**, not a hung route: fetches whose bucket wait passes 5 s return `Timeout`
  unsent, so the same pause holds the unresolved items until a probe gets through: the right outcome,
  since a fetch past 5 s is a give-up anyway.
- **A global reset during a route pause.** The global pause wins (workers take nothing);
  observations of calls held by it are ignored; route timers run on, so a route may be probing when
  the reset passes, and its probe goes first.
- **Shutdown mid-pause.** SIGTERM with 400 bans held on an open `ban` route and 50 deletes queued:
  gateway 5 s; the host's shards; `Drain` with ~9 s left drops the 400 at once (reason `shutdown`,
  claims released, G5b's shutdown notice listing their members, sent first by `logpost.Close` if the
  channel route works), runs the 50 deletes until the cut at 4.5 s and returns `drain antispam:
  routes paused (ban); 400 actions dropped`. With the route probing instead, the probe runs and the
  rest run if it succeeds. Total within 22 s.
- **A restart during a long outage.** The new process starts with every route closed: up to 8 items
  per route fail before it pauses again. Persisting route state was rejected (a restart is rare, and
  a stale "open" after Discord recovered would hold a healthy queue).

#### Memory

No new §7 row; the total is unchanged. Route state is at most 16 entries of ~100 B per queue. An
item's `Routes` is a slice header in the `Item` (24 B, inside anti-spam's 512 B `actionOverhead`)
pointing at a package-level slice per combination, so no allocation per item: 24 KiB at anti-spam's
1000 items, 2.4 KiB at `github`'s 100. Held items are already charged; expired ones release theirs.

As built (G3b): each `Item` also carries an 8 B pointer to its run record, set when a worker takes
it, and each taken item allocates that record (~40 B: the queue, `Run`'s context, a done flag) and
one `context.WithValue` (~48 B) for `Observe`; both live only while the item runs, at most
`Workers` at a time. A route's state keeps the last failure's error only until the opening line
logs it.

As built (G3c): anti-spam's six `Routes` slices are package-level, one per combination, so its
items allocate nothing for them. The seam check runs in every anti-spam harness test, not only
the four named in the Done list: each harness compares, at cleanup, the module's REST calls per
route with the queue's observations, and the direct `deleteAll` tests now run it as an action.
`actionq` exports the expired kind (`KindExpired`) for the notice's wording. With `MaxAge` 0 the
G3a review's notes on forgetting an expired subject and on `Drop` running beside a later `Run`
stay open, to settle before anti-spam gets a `MaxAge`.

#### What it changes, per module

- `actionq`: `Route`, `PauseConfig`, `Config.Pause`, `Config.MaxAge`, `Item.Routes`, `Observe`; the
  route states, holding in `nextLocked`, probes, expiry at take and in `wait`; `Health`'s `Paused
  routes` and `Expired actions` fields and the Degraded text; the logs above; `Drain` dropping items
  of open routes; the full period's `Hold` (after G5b); `Stats` fields; `invalid` (with `After` > 0:
  `Window` and `First` above 0, `Max` ≥ `First`; `MaxAge` ≥ 0). `discorderr` in `actionq-imports`.
- `github`: `MaxAge: replyMaxAge`; `reply` and `hint` lose their own age check; `Routes` on both
  items; `send` observes each `CreateMessage`; `Pause` set.
- `antispam`: the four routes and the six `Routes` slices; `Observe` after each of its eight REST call
  sites (`AddBan`, `DeleteBan`, `UpdateMember`, two `DeleteMessage`s in the actions, `deleteOne`,
  `BulkDeleteMessages`, `GetMember`); `Pause` set, `MaxAge` 0.
- No change to `restlimit`, `discorderr`, `host`, `logpost` or `main`; `dropnote` gains `Recheck`
  in G3c (the fix under *G5b's notices*).

**Visible changes**, the complete list: queues pause per route on transient failures, with the new
field, Degraded text and logs; held items keep their claims; `Drain` drops items of open routes;
`github`'s stale replies expire while paused or held instead of when a worker reaches them, counted
in `Expired actions` and logged; an expired protected item with a `Subject` is noted (kind
`expired`); G5b's notice also waits, at most 10 minutes from a route's opening, for open routes,
routes with items held on them (open or probing; G3c) and running probes.

#### Slices

- **G3a `max-age`** (`actionq`, `github`), after G5b: `Config.MaxAge`, expiry at take and on the
  workers' wait, `Expired actions`, `actions expired`; `github` moves `replyMaxAge` into its config.
- **G3b `route-pause`** (`actionq`, `github` as its first user), after G3a: everything else in
  `actionq`; `github`'s route.
- **G3c `antispam-pause`**, after G3b: anti-spam's routes, `Routes` and observations.

#### Done

Slice G3a:

- `actionq`, synctest bubble: an item that has waited at least `MaxAge` at take is expired (its `Drop` run once,
  bytes released, `Expired actions` 1, not run, not Degraded), the key's next fresh item runs; stale
  items behind a running one expire when reached; with a fake `GlobalLimit` pending for 10 minutes,
  items expire at their `MaxAge` while paused (slots and bytes freed before the reset passes); with
  every ready head at its cap, a waiting item still expires on time; `actions expired` at most once
  a minute with the count; `MaxAge` 0 never expires; `Drain` expires stale items rather than run
  them; an expired item not `Low` with a `Subject` is noted into the full period with kind
  `expired` (and reported with it), a `Low` one or one without a `Subject` is not; the G9c accounting invariant extended with
  expiry; every existing `actionq` test passes unchanged.
- `github`: a reply and a hint queued a minute or more are not sent, their limits given back, now via
  `Drop`; a reply held by a 10-minute global pause is given back at its minute, not at the reset;
  the existing tests of the age check updated, each change named.
- Docs: `github.md` (*References*: expiry by the queue, also while paused; health `Expired
  actions`), `logging.md` (`actions expired`), `architecture.md` (`actionq` row); CI green.

Slice G3b:

- `actionq`, synctest bubble, a fake `Observe`-ing `Run`:
  - classification: 5 `ServerError`s in a row open the route; so do `Network` and `Timeout`; 4 then
    a success, a `Refused` or a `RateLimited` don't (and the run restarts); `Cancelled` and `Other`
    change nothing; a failure more than `Window` after the previous starts at 1; observations while a
    fake `GlobalLimit` is pending are ignored, a `Timeout` included; `Observe` on a context outside
    an item, or after its item finished, does nothing; an observation after the item's own context
    ended (its `Timeout` passed, or `Drain`'s cut) is ignored, while a `Timeout` from a 5 s
    sub-deadline derived from it counts;
  - holding: with route A open, items listing A wait in order (per key and across keys) while items
    listing only B run; an item listing A and B waits while either is open; a running item is not
    interrupted; held items keep their bytes and their `Drop` never runs;
  - probing: at the pause's end exactly one item listing A runs; its success closes A and the held
    items run in order; its failure reopens A for 10, 20, 40, then 60 s, never more; a probe with no
    observation on A (or only an `Other` one) frees the probe and the next item probes; **a probe
    that panics frees the probe** and the next item probes; **a late probe observation** after a
    non-probe item closed A counts as a closed-state observation (a failure adds 1 to the run, A
    stays closed); a `Refused` or `RateLimited` result closes it; a non-probe item's success on A closes it, its failure changes nothing; the caps
    still apply to a probe; a global reset pending starts no probe;
  - health: `Paused routes` (`none`, `until`, `probing`), the Degraded text with the held count and
    its order after the global text; Degraded while A is open, and while A probes with an item held
    or its probe running; **OK with A probing and nothing waiting for it** (A shown only in `Paused
    routes`); the three log lines with their attributes, one warn per opening;
  - `Drain`: items of an open route dropped at once with reason `shutdown` and in the shutdown
    period, the others run; an item listing an open route behind a key's head is dropped too, and
    the same key's later item listing none runs in order; a probing route's items run; a route
    opening during `Drain` drops its held items when a worker returns, also when a failed probe
    reopens it; the error names the routes, joined with the global cause;
    `Drain` returns by its deadline;
  - G5b: the full period stays open while a route is open, and while its probe runs, and reports
    after it closes; a probing route with no probe running (and, since G3c, no item held on it) doesn't hold; **a route open for an hour
    lets the period report by 10 minutes after it opened** (then every 10 minutes); **a drop at the
    bound while a route is open neither deadlocks nor races** (`Hold` reading the atomic while the
    period's `Note` runs under `q.mu`, `-race`, with the timer firing concurrently);
  - the 17th route logged once and ignored; `invalid` rows; a race test of `Observe` from many
    goroutines with workers, probes and `Drain` (`-race`);
  - **partial outage**: a fake call failing 30 % at random (a fixed seed) for 1000 calls on one route at
    one a second: pauses at most 1 in 200 calls, time held under 5 %; at 100 % for an hour of
    bubble time: ≤ 8 items failed at the onset, probes at 5, 15, 35, 75 s then every 60 s ± the
    probe's call (≤ 63 in the hour), the queue's items kept, all run in order within 61 s of the
    fake recovering;
  - every existing `actionq` test passes unchanged.
- `github`: 5 failed sends (5xx) pause `send`; a reply queued then waits, makes no GitHub lookup and
  expires at its minute; a successful probe resumes; GitHub lookup failures never pause.
- Docs: `github.md` (*References*: the pause, `Paused routes`), `logging.md` (the three pause
  lines), `architecture.md` (`actionq` row; `actionq-imports` gains `discorderr`), `development.md`
  §9 checklist ("every Discord call an item makes is observed under a route, and the item lists the
  routes its outcome depends on; `MaxAge` set or 0 with a reason"); this ADR's §4 (*No expiry yet*,
  the pause in *Added later*) and §8 (*A Discord 5xx outage*); the G5/G17 amendment's hard case *A
  Discord outage holding REST*, corrected: its "A 5xx outage fails items fast and frees slots" holds
  only until the routes pause, after which held items fill the queue and drop at the bound; CI green.

Slice G3c:

- A seam test that every REST call an anti-spam item makes is observed: the fake REST counts calls
  per method inside items, `Stats().Routes` counts observations per route, equal per route over
  `TestHoneypot`, `TestDuplicates`, `TestDeleteAll*` and `TestUserInstalledApps`.
- **Outage** (synctest, the host and chain as in the seam test): bans failing with 5xx: ≤ 8 bans
  fail, the rest held with their claims (a raider's further honeypot messages batched, no new
  action), no further `AddBan` until the probe, alerts only for the failed ones; recovery: every
  held ban runs in order within 61 s of bubble time; `Drain` during the pause drops the held bans
  (G5b's shutdown notice lists them) and runs the deletes.
- **Stalled fetch** (`TestRaidStalledFetch` extended, 30 s stall, with repeats): ≤ 8 give-ups before
  the pause, ≤ 11 in all; cached raiders' bans ≥ 0.8 a second once paused; departed owners' repeats batched and
  held, not re-fetched; with the gate opened, every remaining owner banned in order.
- **One route paused, queue full**: the `ban` route open with 1000 honeypot items held: a duplicate
  run's item is dropped at `queue full` (its claim released, a protected drop) and noted into the
  full period, reported once the `ban` route stops holding (at most 10 minutes after it opened); a
  delete is refused at `low-priority share full`.
- **Partial**: 30 % random 5xx on `AddBan` (a fixed seed) for a 300-member raid: bans ≥ 65 % of the raid's members
  (the 30 % lost as today, under 5 % more to pauses).
- Shadow mode: held during a pause and alerted after it. `MaxAge` as decision 5 sets it: with the
  default 0, no item expires after an hour of bubble-time pause; with an expiry, held items expire at
  it, their claims released and their members in the notice's `expired` part.
- Docs: `antispam.md` (*Action queue*: a new *Discord failing* bullet: routes, claims held, the
  probe, health; *Failure behaviour*: a claim kept while its action is held; *Shutdown*), an ADR 0008
  amendment (actions held per route while Discord fails, claims kept, and decision 5's expiry);
  CI green.
- Notes from the G3a review, to settle before anti-spam gets a `MaxAge` (not fixed in G3a):
  - an `expired` note for a subject whose later fresh item is still queued must be forgotten
    (`Forget`), as `Enqueue` does for a drop at the bound;
  - the wording of `msgDroppedExpired`;
  - an expired item's `Drop` runs without the lock and can run concurrently with a later `Run` on
    the same key, so anti-spam's claim and batch `Drop`s must be checked for that first.

**Operator decision 5 (pending the operator; default: never expire).** Should anti-spam's queued
actions expire? G3c ships the default, `MaxAge` 0, unless the operator decides otherwise; G3a and
G3b don't depend on the answer.

- **Never expire (the default).** A ban, timeout or delete queued while Discord fails still runs when
  it is back, however late. For: a ban for a honeypot message is as right after an hour as after a
  second, the raider and their message are still there, and the pause exists to keep this work.
  Against:
  - **late timeouts**: a duplicate-spam timeout can run an hour after the offence, when the member
    may have calmed down, and its alert reads as if it were new;
  - **double action**: a member staff already banned by hand meanwhile gets a second ban call
    (Discord accepts it) and a second case and alert (G8's concern, as after any backlog);
  - **oldest kept, newest dropped**: at the bound the queue keeps the oldest items and drops the new
    ones, so in a long outage with a raid the latest offences are the ones lost.
- **Expire after a `MaxAge`** (say 1 h). For: no stale actions; a re-posting raider is acted on
  again, because the expired item releases its claim and their next message queues a fresh action;
  staff are told whose action expired (the notice's `expired` part, from G3a). Against: a raider who
  posted once and stopped stays in the server, and an hour's outage during a raid expires every held
  ban.
- **No per-class middle option in this design**: `MaxAge` is per queue, so "bans never, timeouts
  10 minutes" isn't available. A per-item override (`Item.MaxAge`, 0 meaning the queue's) would be a
  small extension: the expiry check already looks at each head and the wait already takes the
  oldest expiry, so it is one field, the per-item value in both places, and their tests; it would
  join G3c if the operator wants it.

**Recommended: never expire**, the default: the bounds already bound memory, and expiring the items
a pause holds undoes what the pause keeps; the late timeout and the double case are the costs.

### `mod`'s channel queue and unban loop (2026-12-22)

[ADR 0025](0025-moderation-tools.md).

- **§5, the scheduler** is a loop in `mod`, for temporary bans only. It stays a durable runner, not
  an `actionq`, but without `FOR UPDATE SKIP LOCKED`: one goroutine, a per-member lock in memory, and
  writes conditional on the row still being pending. No transaction is open during a Discord call.
- **§5 gains `mod`'s channel queue** (purge, lock, unlock), keyed by channel: 4 workers, 64 items,
  1 MiB, 2 minutes an item, a `Drainer` inside the host's existing 10 s. Locks are durable rows fed to
  it at most 16 at a time, so a dropped one is fed again; a purge it refuses is recorded as failed.
- **§7** gains about 2 MiB with every bound full (ADR 0025 §12).

### Typed queue health (2026-12-22, Accepted)

§4's `Queue.Health` becomes `Queue.Report(ctx, *core.Health, label core.Msg)`: a typed
`core.QueueHealth` instead of string fields, and a problem under the same conditions in the same
priority ([ADR 0003](0003-module-architecture.md), same date). A pause is the problem's `Retry`; which
routes are paused, and a drop's exact reason, are in the log.

### The shadow log's close (2026-12-23, Accepted)

§6 gains a step within `logpost`'s: once the host has stopped, `shadowlog.Close` writes what still
waits ([ADR 0031](0031-shadow-log.md)), in at most 1 of the 5 seconds, then `logpost` closes in what is
left. The total stays 22 s.

### disgo v0.21.0 (2026-12-23)

What changed in the facts above, checked against the module source:

- `Unlock` reads a 429 with or without `X-RateLimit-Bucket`, so a route 429 without one now holds its
  route (G14 is done by disgo), and a global one sets disgo's own global reset. It still fails the
  call when `Retry-After` isn't a whole number, now also without a bucket header: a Cloudflare block
  page without `Retry-After` would end the call at once. It also trusts any wait, past §3a's 10 minutes.
- `RateLimiter.Reset` is gone, and `restlimit`'s with it; nothing called it.
- `Close` waits for the calls in flight, and a call after it fails with `rest.ErrRateLimiterClosed`
  instead of blocking.
- The limiter's cleanup keeps every bucket whose reset it never learned. An interaction's callback has
  a bucket of its own per token, so one without rate limit headers would stay for good.
- Listeners run outside the event manager's lock.

So `restlimit.Unlock` changes what it hands on (§3a): nothing of a global or Cloudflare 429, whose
reset is its own; a route 429's `Retry-After` rounded up to whole seconds when disgo couldn't read
it; for an interaction's answer without a bucket header, one whose reset has passed.

`GUILD_CREATE` now clears the server's channels, roles and emoji before it adds the event's, one by
one; members stay, as before. So after every new session a cached server's roles and channels would look
deleted for a moment. `gwext` puts the event's roles and channels into the cache in one step before
disgo's handler runs (`CacheOpts`). A reader may conclude, as before v0.21.0: a role or channel missing
from a cached server is deleted, or was never there. Roles and channels change one after the other, so
one read may see the new roles beside the old channels. Emoji aren't cached.

While the gateway connects or resumes, a message disgo can't read ends it for good; v0.20.0 skipped
it. A resume replays what was missed, so one such event is enough. Like the close codes that forbid a
reconnect, and a connection that never says hello (which hangs in both versions), it leaves the
gateway's status off Ready. `gwwatch` restarts the process after 5 minutes of that, through the
restarter of [ADR 0020](0020-module-modes.md) §4. It does so for any reason but three: the restart
policy wouldn't start the bot again; Discord can't be reached; or the process has logged in more often
than once per 3 minutes of its life. The last keeps the logins of all restarts together under 500 a
day; Discord resets the token after 1,000. Within a process, logins past a burst of 5 are 3 minutes apart
(disgo's own wait ends at 1 minute, 1,440 a day). A first open that fails is treated the same: it no
longer ends the process at once.

A message has one more field (8 B), so a `pendingDelete` is 784 B and a delete's `refs` share 1568 B.
