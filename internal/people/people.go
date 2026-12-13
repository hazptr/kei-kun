// Package people names users for the dashboard (ADR 0013 §3): Resolver turns user IDs into a
// Person from the member cache, a name the caller's rows recorded, earlier lookups, and at last
// Discord's GET /users/{id}, within fixed bounds; Members finds members of the server by name.
// A shared package: main builds one Resolver and hands it to the dashboard and the sections.
package people

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
)

// Bounds on Discord lookups and the cache of their answers (ADR 0013 §3, §15).
const (
	// MaxLookups is how many users one Resolve call asks Discord about; the rest come back
	// unnamed.
	MaxLookups = 10
	// maxInFlight is how many lookups send at once across all calls: one, because disgo
	// serialises every GET /users/{id} on one rate-limit bucket anyway, and a lookup that waits
	// here (not at disgo's lock) checks the backoff just before it sends.
	maxInFlight = 1
	// maxPending is how many lookups may be in progress at once (waiting for the slot or
	// sending); past it a call starts none and returns those users unnamed.
	maxPending = 32
	// Budget is how long one Resolve call waits for its lookups.
	Budget = time.Second
	// lookupTimeout bounds one lookup, the waits for a slot and for disgo's bucket included. A
	// lookup runs apart from the calls waiting for it, so one cut off by a budget still lands
	// in the cache for the next call.
	lookupTimeout = 10 * time.Second
	// bucketBackoff is how long no lookup is started after Discord said to stop: a 429 disgo
	// gave up retrying, or disgo refusing at once because a reset lies past the lookup's
	// deadline (a full bucket, or a lookup that already spent most of lookupTimeout waiting for
	// the slot). Demand that continues past it starts another, logged again.
	bucketBackoff = 5 * time.Second
	// cacheSize is how many lookup answers are kept (about 1 MB).
	cacheSize = 5000
	// foundTTL keeps a found user, unknownTTL Discord's Unknown User (10013), failedTTL any
	// other failure.
	foundTTL   = time.Hour
	unknownTTL = time.Hour
	failedTTL  = time.Minute
)

// errBackingOff is a lookup not made while the bucket backoff runs.
var errBackingOff = errors.New("user lookups backing off")

// memberCache is the gateway's member cache (the client's Caches).
type memberCache interface {
	Member(guildID, userID snowflake.ID) (discord.Member, bool)
	Members(guildID snowflake.ID) iter.Seq[discord.Member]
}

// userREST is Discord's GET /users/{id} (the client's Rest).
type userREST interface {
	GetUser(userID snowflake.ID, opts ...rest.RequestOpt) (*discord.User, error)
}

// Deps are what a Resolver uses.
type Deps struct {
	Log     *slog.Logger     // required
	Now     func() time.Time // nil: time.Now
	GuildID snowflake.ID     // required: the bound server, whose member cache is read
	Members memberCache      // required: the client's Caches
	REST    userREST         // required: the client's Rest
}

// Resolver names users. Create it with New; it is safe for concurrent use.
type Resolver struct {
	log     *slog.Logger
	now     func() time.Time
	guildID snowflake.ID
	members memberCache
	rest    userREST
	cache   *lru
	norms   *norms
	// sem bounds lookups sending across calls.
	sem chan struct{}
	// withTimeout starts a call's budget; tests replace it with a context they end.
	withTimeout func(context.Context, time.Duration) (context.Context, context.CancelFunc)
	// joined and answered, when set (tests), are called once a call has joined the lookup of a
	// user and once it has taken the lookup's answer; fetched once a lookup has ended and left
	// the lookups in progress.
	joined, answered, fetched func(snowflake.ID)

	mu           sync.Mutex
	backoffUntil time.Time                    // no lookup starts before it
	pending      map[snowflake.ID]*inProgress // lookups in progress, at most maxPending
}

// New returns a Resolver, failing for a missing dependency.
func New(deps Deps) (*Resolver, error) {
	switch {
	case deps.Log == nil:
		return nil, errors.New("no logger")
	case deps.GuildID == 0:
		return nil, errors.New("no guild ID")
	case deps.Members == nil:
		return nil, errors.New("no member cache")
	case deps.REST == nil:
		return nil, errors.New("no REST client")
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &Resolver{
		log:         deps.Log.With(slog.String("module", "people")),
		now:         deps.Now,
		guildID:     deps.GuildID,
		members:     deps.Members,
		rest:        deps.REST,
		cache:       newLRU(cacheSize),
		norms:       newNorms(),
		sem:         make(chan struct{}, maxInFlight),
		pending:     make(map[snowflake.ID]*inProgress),
		withTimeout: context.WithTimeout,
	}, nil
}

// Member returns id as a member of the server, if the member cache has them.
func (r *Resolver) Member(id snowflake.ID) (Person, bool) {
	m, ok := r.members.Member(r.guildID, id)
	if !ok {
		return Person{}, false
	}
	return fromMember(r.guildID, m), true
}

// Resolve names ids (0 and repeats skipped): the member cache first, then hints (a name a row
// recorded; a hint without a name is no hint), then the cache of earlier lookups, then GET
// /users/{id} for what is left: at most MaxLookups of them, in the order given, at most
// maxInFlight sending across all calls, one in progress per user, none during a backoff and none
// past maxPending in progress. The call waits for them at most Budget; a lookup it stops waiting
// for runs on and caches its answer. Everyone not named comes back with Name "" and Left set.
// Every id is in the map.
//
// It may wait up to Budget: never call it from a gateway handler or chain step (ADR 0014 §1).
func (r *Resolver) Resolve(ctx context.Context, ids []snowflake.ID, hints map[snowflake.ID]Person) map[snowflake.ID]Person {
	out := make(map[snowflake.ID]Person, len(ids))
	var missing []snowflake.ID
	now := r.now()
	for _, id := range ids {
		if _, done := out[id]; done || id == 0 {
			continue
		}
		if p, ok := r.Member(id); ok {
			out[id] = p
			continue
		}
		if h, ok := hints[id]; ok && h.Name != "" {
			h.ID, h.Left = id, true
			out[id] = h
			continue
		}
		if p, ok := r.cache.get(id, now); ok {
			out[id] = p
			continue
		}
		out[id] = Person{ID: id, Left: true}
		missing = append(missing, id)
	}
	if len(missing) > MaxLookups {
		missing = missing[:MaxLookups]
	}
	if len(missing) == 0 || r.backingOff(now) {
		return out
	}
	for id, p := range r.lookup(ctx, missing) {
		out[id] = p
	}
	return out
}

// inProgress is one user's lookup: done closes once p and err are set.
type inProgress struct {
	done chan struct{}
	p    Person
	err  error
}

// lookup asks Discord about ids and returns those answered within Budget. Each lookup runs on a
// context detached from the caller (its own lookupTimeout), shared with every call asking about
// the same user meanwhile; a call stops waiting at its own budget, the lookup doesn't.
func (r *Resolver) lookup(ctx context.Context, ids []snowflake.ID) map[snowflake.ID]Person {
	budget, cancel := r.withTimeout(ctx, Budget)
	defer cancel()
	var (
		mu    sync.Mutex
		found = make(map[snowflake.ID]Person, len(ids))
		wg    sync.WaitGroup
	)
	for _, id := range ids {
		lp, ok := r.start(ctx, id)
		if !ok {
			continue // maxPending in progress: unnamed, no goroutine
		}
		if r.joined != nil {
			r.joined(id)
		}
		wg.Go(func() {
			select {
			case <-lp.done:
			case <-budget.Done():
				// An answer already there still counts: select picks at random.
				select {
				case <-lp.done:
				default:
					return
				}
			}
			if lp.err != nil {
				return
			}
			mu.Lock()
			found[id] = lp.p
			mu.Unlock()
			if r.answered != nil {
				r.answered(id)
			}
		})
	}
	wg.Wait()
	return found
}

// start returns id's lookup in progress, starting one (its goroutine ends with fetch, within
// lookupTimeout) unless maxPending are in progress; false then.
func (r *Resolver) start(ctx context.Context, id snowflake.ID) (*inProgress, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if lp, ok := r.pending[id]; ok {
		return lp, true
	}
	if len(r.pending) >= maxPending {
		return nil, false
	}
	lp := &inProgress{done: make(chan struct{})}
	r.pending[id] = lp
	go func() {
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lookupTimeout)
		defer cancel()
		lp.p, lp.err = r.fetch(lctx, id)
		r.mu.Lock()
		delete(r.pending, id)
		r.mu.Unlock()
		close(lp.done)
		if r.fetched != nil {
			r.fetched(id)
		}
	}()
	return lp, true
}

// fetch looks id up once a lookup slot is free and caches the answer: a found user for
// foundTTL, Unknown User as a negative entry for unknownTTL, any other failure for failedTTL.
// Discord saying to stop (a 429 disgo gave up on, or disgo refusing at once for a reset past
// ctx's deadline) starts the backoff and caches nothing; ctx ending and a panic cache nothing
// either; each is returned as an error.
func (r *Resolver) fetch(ctx context.Context, id snowflake.ID) (p Person, err error) {
	defer func() {
		if v := recover(); v != nil {
			r.log.ErrorContext(ctx, "look up user panicked", slog.String("user_id", id.String()), slog.Any("panic", v))
			p, err = Person{}, fmt.Errorf("look up user %d: panic: %v", id, v)
		}
	}()
	select {
	case r.sem <- struct{}{}:
	case <-ctx.Done():
		return Person{}, fmt.Errorf("wait to look up user %d: %w", id, ctx.Err())
	}
	defer func() { <-r.sem }()
	// Another lookup may have answered, or the bucket filled, while this one waited for a slot.
	if p, ok := r.cache.get(id, r.now()); ok {
		return p, nil
	}
	if r.backingOff(r.now()) {
		return Person{}, fmt.Errorf("look up user %d: %w", id, errBackingOff)
	}
	u, err := r.rest.GetUser(id, rest.WithCtx(ctx))
	return r.answer(ctx, id, u, err)
}

// answer caches and returns the outcome of GET /users/{id}.
func (r *Resolver) answer(ctx context.Context, id snowflake.ID, u *discord.User, err error) (Person, error) {
	now := r.now()
	switch {
	case err == nil && u != nil:
		p := fromUser(*u)
		r.cache.put(id, p, now.Add(foundTTL))
		return p, nil
	case rest.IsJSONErrorCode(err, rest.JSONErrorCodeUnknownUser):
		p := Person{ID: id, Left: true}
		r.cache.put(id, p, now.Add(unknownTTL))
		return p, nil
	case ctx.Err() != nil:
		return Person{}, fmt.Errorf("look up user %d: %w", id, errors.Join(ctx.Err(), err))
	case errors.Is(err, context.DeadlineExceeded) || tooManyRequests(err):
		// disgo's limiter answers at once when a reset lies past ctx's deadline, and gives up on
		// a 429 without a bucket header after retrying it back to back: every lookup would fail
		// the same way, so none starts for a while; one record per backoff, not one per ID.
		if r.startBackoff(now) {
			r.log.InfoContext(ctx, "user lookups backing off", slog.Duration("for", bucketBackoff), slog.Any("err", err))
		}
		return Person{}, fmt.Errorf("look up user %d: %w", id, err)
	default:
		if err == nil {
			err = errors.New("no user in the answer")
		}
		r.log.WarnContext(ctx, "look up user", slog.String("user_id", id.String()), slog.Any("err", err))
		p := Person{ID: id, Left: true}
		r.cache.put(id, p, now.Add(failedTTL))
		return p, nil
	}
}

// tooManyRequests reports a 429 from Discord that disgo returned after its retries.
func tooManyRequests(err error) bool {
	var re *rest.Error
	return errors.As(err, &re) && re.Response != nil && re.Response.StatusCode == http.StatusTooManyRequests
}

// backingOff reports whether the bucket backoff runs at now.
func (r *Resolver) backingOff(now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return now.Before(r.backoffUntil)
}

// startBackoff starts the bucket backoff at now, reporting whether none ran.
func (r *Resolver) startBackoff(now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	started := !now.Before(r.backoffUntil)
	r.backoffUntil = now.Add(bucketBackoff)
	return started
}

// fromMember names a member: nickname, else global name, else username; the server avatar,
// else the user's.
func fromMember(guildID snowflake.ID, m discord.Member) Person {
	p := fromUser(m.User)
	p.Left = false
	if m.Nick != nil && *m.Nick != "" {
		p.Name = *m.Nick
	}
	if m.Avatar != nil && *m.Avatar != "" {
		p.Avatar = "guilds/" + guildID.String() + "/users/" + m.User.ID.String() + "/avatars/" + *m.Avatar
	}
	return p
}

// fromUser names a user who isn't a member: global name, else username.
func fromUser(u discord.User) Person {
	p := Person{ID: u.ID, Name: u.Username, Left: true}
	if u.GlobalName != nil && *u.GlobalName != "" {
		p.Name = *u.GlobalName
	}
	if u.Avatar != nil && *u.Avatar != "" {
		p.Avatar = "avatars/" + u.ID.String() + "/" + *u.Avatar
	}
	return p
}
