# 0014. A shared action queue, and event handlers never wait on Discord

- Status: Accepted
- Date: 2026-12-13
- Deciders: the maintainer

## Context

The bot is sized for a server of 50,000 members and 100,000 messages a day, with raids of hundreds of joins or messages a
minute. The host ([ADR 0003](0003-module-architecture.md) §2) runs a module's handlers in order per key on a few shards.
That only works while handlers are short: one that waits on Discord holds its shard, and the events behind it are dropped.

A side effect that calls Discord is slow. All of a server's bans share one rate limit, so in a raid each ban waits for the
one before it. Every module with such work needs the same parts: order per member or channel, a bound, a count of what was
dropped, a drain at shutdown, a reading of Discord's errors. Written per module, each had its own bugs in them.

## Options

| | Option | Why not |
|---|---|---|
| **1** | **One shared component, an instance per module** | chosen |
| 2 | One action service for the whole process | One bound for all: a raid in anti-spam drops another module's work. Fairness across modules would be a scheduler of its own |
| 3 | One abstraction for every side effect, log posts and announcements included | `logpost` merges posts when it sends, the announcements are durable with waits up to an hour: each needs hooks only it uses |
| 4 | A durable queue in Postgres for everything | A write and a claim per action in the middle of a raid, for work that is worthless after a restart |
| 5 | A queue per module and a written checklist | The checklist names the bugs, and every module still writes them. It is kept beside the component (§9) |

## Decision

### 1. The rule

**Event handlers and chain steps never wait on Discord, outbound HTTP or another component's slow work.** This covers every
handler of `core.On`, `Trigger.OnMessage`, `DropObserver.EventsDropped` and the `Drop` of a queue's item. They may:

- read the event, the gateway caches and their own memory, and take a lock that is never held across I/O;
- run database statements on one context of `db.Bound` (§3);
- hand work off without blocking: `logpost`'s `Enqueue` and `EnqueueEdit`, `actionq.Queue.Enqueue`, a send on a buffered
  wake channel with a default.

Interactions are outside the rule: each runs on its own goroutine and answers with its own calls. Jobs are where slow I/O
belongs.

The database is allowed and Discord isn't, because a handler's statements are the ordered state its shard protects, share no
server-wide limit, and end after 2 s. A statement that timed out may still commit, so while the database stalls the order of
one channel's rows is best effort.

### 2. Checking the rule

- **The seam test**, one per module with handlers or a chain step: every event it subscribes to, and the cache misses that
  reach other code, sent under `discordtest.Rest.Forbid` with no jobs started. Any REST call in that window fails the test.
  The window decides, not the goroutine. An exception would be a `discordtest.Allow` with its reason; none exists.
- **The static check** (G7): `internal/handlercheck`, run by `make lint` through `cmd/handlercheck`. It follows calls from
  the roots of §1 across the module's packages and reports REST and HTTP calls, sleeps, waits on groups, channel operations
  without a default and `Queue.Drain`. A handler that isn't a function literal, a declared function or a method value is
  reported as unchecked. It can't see calls through interfaces, fields and returned functions: review and the seam test do.
- `time.Sleep` is banned outside tests (forbidigo). It is a tripwire, not enforcement.

### 3. Reading failures, and the database's bound

`internal/discorderr` reads one call's error into a kind: refused, rate limited, server error, network, timeout, cancelled,
other. It never matches strings.

- **Refused** (a 4xx but 429) and **rate limited** took no effect for certain. A server error, a transport failure and a
  timeout may have: the caller must not assume either way.
- A caller that branches on Discord's JSON codes reads the code before the kind.
- It takes one call's error, never several joined: a 429 joined with a timeout would read as a certain no.
- `Transient` doesn't promise that a call will ever succeed. A caller that retries bounds its tries.

`db.Bound` gives all statements of one handler call 2 s together (`db.HandlerTimeout`), the wait for a connection included.
A database that hangs then costs a handler 2 s, not the 30 s of its timeout.

### 3a. The global rate limit

`internal/restlimit` wraps disgo's rate limiter for the whole process. After a 429 that is global, or Cloudflare's (it has
no `Via` header), no caller sends until the reset has passed.

- **Why not disgo's own**: it fails the call when `Retry-After` isn't a whole number, as on a Cloudflare page without one,
  and it trusts any wait. Discord blocks an address after 10,000 refused requests in 10 minutes.
- The wait is `Retry-After`, else `X-RateLimit-Reset-After`, else 5 s, between 1 s and 10 minutes: a wrong header neither
  lets callers hammer nor silences the bot for good. A later reset only extends the pending one.
- A call whose deadline lies before the reset fails at once with `DeadlineExceeded`, unsent. Every other one waits, and
  checks again after it has taken its route's bucket. A failed `Wait` always leaves the bucket free.
- disgo's limiter never sees a global 429. A route's 429 with a fractional wait is rounded up, since disgo would fail the
  call over it.
- An interaction's answer without a bucket header gets one that ends at once: each interaction token has a bucket of its
  own, which disgo would otherwise keep for good.
- **Interaction answers are held too.** One held past Discord's 3 s window is refused. Discord says that they may not count
  towards the global limit, so this may be stricter than needed.
- The application check of an unbound bot (`internal/binding`) doesn't go through it: it has its own HTTP client.

### 4. The component

`internal/actionq` is a bounded queue in memory with its own workers.

- **Order and fairness.** Items with one key run in the order they came, one at a time. Workers take the keys in turn.
- **Classes.** `Caps` limits the running items of a class, always below the number of workers. Anti-spam runs at most three
  bans on its four workers: more wouldn't make the ban limit faster, and the fourth keeps serving timeouts and deletes.
- **Bounds.** Both items and estimated bytes, since an item may hold a whole message (G9c). At a bound the incoming item is
  dropped, never a queued one: the oldest are next to run, and one member's items are an ordered history.
- **A drop** runs the item's `Drop`, which gives back what it held (a claim, a batch). It is counted, warned about at most
  once a minute and makes health Degraded for a minute. **Low** items get only half of the slots and bytes; the others are
  *protected*.
- **Detached bookkeeping.** `Bookkeeping` gives an action's database writes and alert their own short context: a ban that
  took effect is still recorded when its time ran out or the bot stops. It never outlives the drain's deadline.
- **The global pause.** While a global reset (§3a) is pending, workers take nothing: each item would only wait or fail
  against it. Items keep their place. Draining with a reset pending drops them.
- **Expiry and pauses per route**: G3.
- **Health** (`Queue.Report`) is a typed `core.QueueHealth` and one problem: a pause, a drop or a backlog, in that order.

What it doesn't do: no retries, no delays, no persistence, no merging, no settings, nothing across modules. A failed action
gives its claim back, so the member's next offence acts again. An item reads its module's settings when it runs, so a change
that makes it do less applies to what already waits.

### 5. What uses it, and what doesn't

In use for anti-spam's actions, `mod`'s purges, locks and saved commands, the replies of `github`, `tags` and `autoresp`,
`sticky`'s posts, `levels`' announcements and role changes.

| Not on it | Why |
|---|---|
| `logpost` | One sender per channel already keeps order. It merges embeds when it sends, builds edits when sent, and takes follow-ups while closing |
| `extannounce`'s posts | Durable rows: they survive a restart, wait up to an hour, and a nonce makes a second try safe |
| `mod`'s ends of temporary bans | Durable rows run by a loop |
| `modlog`'s parked actions | They wait for another event, not for slow I/O |
| The limit on DMs (`cases`) | It skips a DM, it never waits |

### 6. Draining and the shutdown budget

A module with a queue implements `core.Drainer`. After the shards, interactions and jobs have returned, the host calls every
`Drain` at once, each with what is left of its 10 s. It does so too when the shards missed the deadline: then everything
waiting is dropped and counted at once.

- `Drain` refuses new items and runs what waits until `deadline − min(5 s, half of what is left)`. Then it cancels what runs
  and drops the rest; the time that remains is for bookkeeping. It returns by the deadline.
- One that ignores its deadline is given up on after another 0.5 s and named in the error, so that `logpost`, the REST
  client and the pool still close.
- A `Drainer` may post to `logpost`, which closes after the host. It never enqueues into another one.

The steps are the gateway (5 s), the host (10 s), the shadow log and `logpost` (5 s, of which the shadow log takes at most
1), the REST client (2 s): **22 s**, inside the 25 s compose gives the container. A new step takes its time from these ([the
table](../architecture.md#shutdown-budget)).

### 7. Memory at the bounds

Every structure in memory has a bound and a row in the [memory budget](../architecture.md#memory-budget), an estimate of its
size when full. The sum of all rows has to fit `GOMEMLIMIT`. A branch that adds a structure adds its row.

### 8. The hard cases

- **A raid.** Anti-spam's chain step decides in memory and enqueues, so detection never waits. Bans run at the pace of
  Discord's ban limit, planned at one a second: 300 raiders take about five minutes, and the queue holds a thousand actions.
  A raider whose ban was dropped is acted on again only when they post again, so staff get their IDs (G5).
- **Discord failing with 5xx.** disgo doesn't retry these. The routes pause (G3) and the actions wait.
- **A 429 storm.** A route's 429 is waited out inside the call. A global one stops every caller (§3a) and every queue (§4):
  only what was already running can fail.
- **A hung database.** Handlers end after 2 s and their shards drop events past their bounds. Anti-spam's step uses no
  database, so it still decides. An action's ban still lands, but its case and its hit row each wait out their 5 s: a worker
  is held for 10 s, and 300 raiders take about 17 minutes. Accepted: a breaker for the database would cost more than it
  saves.
- **Shutdown with a backlog.** What doesn't finish is dropped, given back, counted and named to staff (G5).
- **Every bound full at once.** New work is dropped where its bound is. Nothing blocks the gateway loop.

### 9. Process

A change to what a module does with its side effects is decided before its code. A branch that adds one answers the
[checklist](../development.md#writing-a-module): bounds, what one key can take, drops, health, failures, routes, shutdown,
memory, seam test.

### G2. The owner of a user-installed app

A message posted by a user-installed app counts as its owner's. When the member cache lacks the owner, the chain step still
decides at once under the owner's ID, and the **action** fetches the member before it acts, in at most 5 s.

- **Why not in the step**: one app's messages share a shard, so a slow fetch would leave everyone else's messages on it
  unchecked. A second queue for lookups would decide late and out of order with the owner's own messages.
- **Not in the server** (code 10007): the action goes ahead. The owner can't be staff, and is banned by ID; only a timeout
  isn't possible.
- **Any other failure**: nothing is done and the claim is given back. A fetched member isn't kept: the check must read the
  roles of the moment.
- **Accepted risk**: someone else's click on an old message of the app can get an owner who has left banned. The ban can be
  lifted, and has a case and an alert naming the app.

### G3. Pauses per route, and expiry

Without them a Discord outage burns the backlog: every queued ban fails within seconds and is gone.

- **G3a, expiry.** An item that waited `MaxAge` is never run; it is counted as expired, not as dropped. Replies and
  announcements expire: the conversation has moved on. Anti-spam's actions never do (**decision 5**): a ban is as right when
  Discord returns, and the bounds hold the memory.
- **G3b, pauses.** A *route* is a group of a module's Discord calls that fail together. Every call is observed under its
  route (`actionq.Observe`), and an item lists the routes its outcome depends on.
  - Five transient failures in a row, each within a minute of the last, pause the route for 5 s. Then one item tries: an
    answer opens the route, another failure doubles the pause, up to a minute. The items of a paused route keep their place,
    claims and bytes; others run.
  - Server errors, network failures and timeouts count. A refusal or a 429 is an answer: Discord is up. Calls that fail
    while a global reset is pending, or after the item's own time ended, count for nothing.
  - Five, so that a partial outage rarely pauses: at 30 % failures a busy route pauses about every ten minutes. A minute at
    most, so that a raid resumes soon after Discord does, at the price of about one item a minute for the tries.
  - Draining drops the items of a paused route.
- **G3c, anti-spam's routes** are bans, timeouts, message deletes, member fetches and the honeypot notice. A secondary call,
  such as deleting an app's message after the ban, is observed but not listed: failing deletes must not hold bans. Reading a
  ban counts only when it fails: an answer there doesn't say that bans go through, and must not end a row of failed ones.

One pause for the whole queue was rejected: working bans between stuck fetches would keep resetting it, or the fetches would
stop the bans. So was a pause in `restlimit`, which can't see network failures and would hold interactions.

**The trade-off**: held items still take slots and bytes, so a long pause in a raid fills the queue, and then items of
working routes are dropped too. Evicting held items would lose the work the pause is there to keep.

### G5 and G17. Notices of dropped work

Dropped protected work is told to staff in the mod log, with the members it was about: otherwise a restart during a raid
leaves raiders in the server and nobody knows which. IDs as text, at most 100, and no pings (**decision 2**).

- **Periods** (`internal/dropnote`). Drops collect into a period, which closes after a quiet minute or ten minutes, and at
  least ten minutes after the last notice. It holds 10,000 members at most.
- **G5b, the queues.** An item names its member in `Item.Subject`; `Config.Report` gets the members of dropped or expired
  protected items when a period closes, and once at the end of `Drain`. A member whose later item was admitted is taken off.
  The notice says that an action was dropped, not that the member is unhandled: they may have left, or been banned by hand.
  While a reset or a route pauses the queue the report waits, for a route at most ten minutes, since its post would fail too
  and members may still be admitted.
- **G17, the host.** A shard that drops *protected* events (G9) tells the module, if it is a `core.DropObserver`. `modlog`
  posts how many of which kind were missed and when. No IDs: these are events, not members, and Discord's audit log has the
  moderation of that time. At shutdown it also gets the number of events discarded unhandled.
- **The first lane.** Such a post jumps its channel's queue in `logpost` and passes its bounds, up to four of them and 32
  KiB each: at shutdown it comes last and would otherwise be cut. Only the notices use it, which a test checks.
- With REST down or the process killed, the notice is lost. The log has the IDs unless it was killed.

### G9. A byte bound on the host's shards

An owner's shards (a module's, or the chain's) hold at most 10,000 events and 24 MiB, both split evenly over its 8 shards.
The count alone bounds nothing: a typical message takes about 2 KiB, the largest half a MiB.

- **Per shard**, so that one busy channel fills only its own.
- `internal/memsize` estimates an event by walking it. The estimate is at least 0.9 of the heap, so 24 MiB are at most 26.7.
  The size of the JSON says little about the heap, and an estimator written by hand would go wrong when disgo adds a field.
- **A reserve.** *Content* events (messages created and edited, reactions) take at most three quarters of a shard. The rest is
  for *protected* ones: deletes, members, audit entries, the server. A lost message costs a row in the cache, a lost delete or
  ban its log.
- A module with small events sets its own bound (`Limits.QueueBytes`): `cmdsync`, `levels` and `shadowlog` take 4 MiB.
- **Reactions** are small but many: on a server of 50,000, a post people like can bring dozens a second. One takes 1 KiB, and
  3.5 KiB from a member with 250 roles, whom Discord sends along. A module that listens to them sets a bound of its own.

### G9b. Bounds on duplicate detection

The detector holds 100,000 posts, `recent` 16,384 settled claims. Past that the oldest are forgotten, counted and shown in
health.

- A post keeps 64-bit hashes of its keys, not the text: 4,000 characters can normalise to 132 KiB. The hashes are seeded per
  process, so collisions can't be prepared.
- Normalised text is cut at 1,024 characters, with a hash of the rest, which bounds what one message costs.
- Detection stays exact. A sketch such as count-min can't name the channels and messages to delete, and its errors would be
  timeouts of members who did nothing.
- **Accepted**: above about 3,300 posts a second the window falls under its default of 30 s, and a slower run is missed
  until its next copies.
- Claims of actions still waiting are never forgotten: the queue bounds them.

### G9c. A byte bound on the queues

Every queue has a byte bound (`Config.MaxBytes`); each item brings its estimate, made by the module with `memsize`, since a
queue can't look into a closure.

- **Anti-spam's is 512 MiB**: 1,000 bans, each holding the largest message there is, just fit, so for bans the count binds
  first.
- **Delete batches are low** and grow while they wait: each delete is charged as it joins (`Charge`), and all of it is given
  back once, by the run or the drop. They stop at half, because a ban usually removes the messages anyway, while a dropped
  ban leaves the raider.
- The container's defaults follow from it (**operator decision 3**): `GOMEMLIMIT` 1200 MiB and `mem_limit` 1536 MiB, so that
  the garbage collector has room above the worst case.

### G15 and G20. Typed nil errors

A nil `*rest.Error` inside an `error` is a bug of ours; disgo never returns one. `discorderr` reads it as *other*, which
assumes nothing: such a value is most often a success. Recovering instead would hide every other bug. One of a type that has
`Unwrap`, such as `*url.Error`, still panics in the standard library.

So the source is closed (**G20**), by the code standard and its review: a function returns `error`, never a concrete error
pointer, and nobody converts one to an interface without a nil check. The dashboard's access gate is the exception to the
first: its callers compare the refusal with nil.

### 10. The gateway and disgo

- **A lost gateway ends the process** (`internal/gwwatch`). After a message it can't read while connecting, a close code
  that forbids it, or a server that never answers, disgo doesn't reconnect. After five minutes off *Ready* the bot restarts
  itself, unless its restart policy wouldn't start it again, Discord can't be reached, or it has logged in too often: logins
  stay under 500 a day over all restarts, as Discord resets the token at 1,000.
- **The cached roles and channels never look empty.** disgo clears them at every new session and adds them one by one.
  `gwext` replaces them in one step first, so a role or channel missing from a cached server is deleted.

## Consequences

- A module gets order, fairness, bounds, pauses, health and a clean stop by filling in `actionq.Config` and `Item`. Its
  review is about policy: keys, classes, routes, what a drop gives back.
- Three kinds of queue remain, each for a reason (§5). They share the classifier and the checklist.
- Queues in memory lose their work at a restart. That is right for moderation reflexes and replies; what must survive is a
  row.
- Caps don't reach across modules: a moderator's `/ban` waits in Discord's limit beside anti-spam's.
- What a real global 429 of Discord's looks like can't be tested safely. `restlimit` errs towards pausing and logs the
  headers of the first.
